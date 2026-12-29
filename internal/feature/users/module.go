// Package users is the users module. It ports the Kotlin package feature/users: who a caller is (the security port
// auth.UserIdentity and the enrollment), the users other features read and lock, the privacy audiences and the
// viewer's capabilities, profiles and the friendship actions that answer with one, roles, the ID-token profile and
// groups, the account statistics (docs/contracts/privacy.md, docs/contracts/friendships.md) and the deletion of an
// account (docs/ops/account-deletion.md).
//
// Friendships themselves are social's: users reads them through ports.FriendReader, changes them through
// ports.FriendshipMutator and hands the pushes a change owes to ports.FriendshipNotifier once it commits.
package users

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/ratelimit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Name is the module name and the switch name.
const Name = "users"

// Deps are what the module is built from.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
	// Log is nil for slog.Default().
	Log *slog.Logger
	// IDTokens verifies the ID token of `PUT /api/users/me/id-token` (the app's *auth.Verifier).
	IDTokens IDTokens

	Friends      ports.FriendReader
	Friendships  ports.FriendshipMutator
	Notifier     ports.FriendshipNotifier
	Restrictions ports.Restrictions
	Sessions     ports.ItmoSessionRecorder

	// RecentAuth is ACCOUNT_RECENT_AUTH: how recent a sign-in must be to delete the account; zero is
	// DefaultRecentAuth.
	RecentAuth time.Duration
	// Deletion are the other features' parts of an account deletion.
	Deletion AccountDeleters
}

// Module is the users feature.
type Module struct {
	service    *Service
	statistics *Statistics
	api        api
	recentAuth time.Duration
	lookups    *ratelimit.Window
	reads      *ratelimit.Window
}

// Reading people one by one is what the app is for; copying everybody is not. In December 2026 the busiest client made
// 90 lookups of a search page and 90 reads of profiles and friends in an hour.
const (
	lookupNumbersPerHour = 5000 // ISU numbers, 50 at most in a request
	peopleReadsPerHour   = 600  // profiles and friends lists
)

// New builds the module.
func New(deps Deps) *Module {
	log := deps.Log
	if log == nil {
		log = slog.Default()
	}
	s := &Service{
		db:           deps.DB,
		store:        &store{db: deps.DB},
		clock:        deps.Clock,
		log:          log,
		idTokens:     deps.IDTokens,
		friends:      deps.Friends,
		friendships:  deps.Friendships,
		notifier:     deps.Notifier,
		restrictions: deps.Restrictions,
		sessions:     deps.Sessions,
		deleters:     deps.Deletion,
		audit:        audit.New(deps.DB, deps.Clock),
	}
	recentAuth := deps.RecentAuth
	if recentAuth <= 0 {
		recentAuth = DefaultRecentAuth
	}
	return &Module{service: s, statistics: &Statistics{db: deps.DB}, api: s, recentAuth: recentAuth,
		lookups: ratelimit.NewWindow(lookupNumbersPerHour, time.Hour, deps.Clock),
		reads:   ratelimit.NewWindow(peopleReadsPerHour, time.Hour, deps.Clock)}
}

// BindDeletion sets the other features' parts of an account deletion, most of them built after users. Call it before
// the first request.
func (m *Module) BindDeletion(d AccountDeleters) { m.service.deleters = d }

// Name is the switch name: FEATURE_USERS_ENABLED.
func (m *Module) Name() string { return Name }

// Service implements auth.UserIdentity and the users ports UserReader, UserLocker, Enrollment, Privacy, Profiles and
// Roles.
func (m *Module) Service() *Service { return m.service }

// Statistics implements UserStatistics, UserAccounts and UserAdmin.
func (m *Module) Statistics() *Statistics { return m.statistics }

// Jobs are none: users has no schedule.
func (m *Module) Jobs() []sched.Job { return nil }

// api is what the routes call; golden tests replace it with the contract samples.
type api interface {
	Profile(ctx context.Context, viewerID uuid.UUID, isu int) (wire.UserProfile, error)
	UserFriends(ctx context.Context, viewerID uuid.UUID, isu int) ([]wire.UserProfile, error)
	Lookup(ctx context.Context, viewerID uuid.UUID, isus []int) (wire.UserLookupResponse, error)
	Restrictions(ctx context.Context, userID uuid.UUID) ([]wire.UserRestriction, error)
	RolesOf(ctx context.Context, userID uuid.UUID) ([]wire.UserRole, error)
	PrivacySettings(ctx context.Context, userID uuid.UUID) (wire.UserPrivacySettings, error)
	UpdatePrivacy(ctx context.Context, userID uuid.UUID, update wire.UserPrivacyUpdate) (wire.UserPrivacySettings, error)
	UpdateFromIDToken(ctx context.Context, userID uuid.UUID, raw string) (*string, error)
	RecordItmoSession(ctx context.Context, userID uuid.UUID, header *client.ClientHeader, sid string) error
	Enroll(ctx context.Context, userID uuid.UUID, consentVersion *int) error
	MyData(ctx context.Context, userID uuid.UUID) (wire.UserData, error)
	ISUOf(ctx context.Context, id uuid.UUID) (int, error)
	DeleteAccount(ctx context.Context, isu int) error
}

// RecordItmoSession stores the calling app install's ITMO.ID session id through clients.
func (s *Service) RecordItmoSession(ctx context.Context, userID uuid.UUID, header *client.ClientHeader, sid string) error {
	return s.sessions.RecordItmoSession(ctx, userID, header, sid)
}

// Routes registers `/api/users/**` but the routes of connections and moderation under `/api/users/me/`.
func (m *Module) Routes(r *httpx.Router) {
	r.Handle("GET /api/users/{isu}", m.profile)
	r.Handle("GET /api/users/{isu}/friends", m.userFriends)
	r.Handle("POST /api/users/lookup", m.lookup)
	r.Handle("GET /api/users/me/restrictions", m.myRestrictions)
	r.Handle("GET /api/users/me/roles", m.myRoles)
	r.Handle("GET /api/users/me/privacy", m.myPrivacy)
	r.Handle("PUT /api/users/me/privacy", m.updateMyPrivacy)
	r.Handle("PUT /api/users/me/id-token", m.updateIDToken)
	r.Handle("PUT /api/users/me/consent", m.consent)
	r.Handle("GET /api/users/me/data", m.myData)
	r.Handle("DELETE /api/users/me", m.deleteMe)
}

func tooManyPeople() error {
	return apierr.TooManyRequestsf("Too many people looked up, try again later")
}

func (m *Module) profile(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	isu, err := httpx.PathInt(r, "isu")
	if err != nil {
		return err
	}
	if !m.reads.Allow(p.UserID.String()) {
		return tooManyPeople()
	}
	out, err := m.api.Profile(r.Context(), p.UserID, isu)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) userFriends(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	isu, err := httpx.PathInt(r, "isu")
	if err != nil {
		return err
	}
	if !m.reads.Allow(p.UserID.String()) {
		return tooManyPeople()
	}
	out, err := m.api.UserFriends(r.Context(), p.UserID, isu)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) lookup(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	var req wire.UserLookupRequest
	if err := httpx.ReadJSON(r, &req); err != nil {
		return err
	}
	if err := req.Validate(); err != nil {
		return err
	}
	if !m.lookups.AllowN(p.UserID.String(), len(req.ISUs)) {
		return tooManyPeople()
	}
	out, err := m.api.Lookup(r.Context(), p.UserID, req.ISUs)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) myRestrictions(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	out, err := m.api.Restrictions(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	if out == nil {
		out = []wire.UserRestriction{}
	}
	return httpx.OK(w, out)
}

func (m *Module) myRoles(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	roles, err := m.api.RolesOf(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	if roles == nil {
		roles = []wire.UserRole{}
	}
	return httpx.OK(w, roles)
}

func (m *Module) myPrivacy(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	out, err := m.api.PrivacySettings(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) updateMyPrivacy(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	var req wire.UserPrivacyUpdate
	if err := httpx.ReadJSON(r, &req); err != nil {
		return err
	}
	out, err := m.api.UpdatePrivacy(r.Context(), p.UserID, req)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

// updateIDToken also records the calling install's ITMO.ID session (X-Client `install`) for «Устройства».
func (m *Module) updateIDToken(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.RequirePhone(r.Context())
	if err != nil {
		return err
	}
	var req wire.IdTokenRequest
	if err := httpx.ReadJSON(r, &req); err != nil {
		return err
	}
	sid, err := m.api.UpdateFromIDToken(r.Context(), p.UserID, req.IDToken)
	if err != nil {
		return err
	}
	if sid != nil {
		header := client.ParseClientHeader(r.Header.Get(client.HeaderXClient))
		if err := m.api.RecordItmoSession(r.Context(), p.UserID, header, *sid); err != nil {
			return err
		}
	}
	return httpx.OK(w, "Successfully updated")
}

// consent turns the services on (docs/contracts/connections.md#enrollment): the first request of a new user.
func (m *Module) consent(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.RequirePhone(r.Context())
	if err != nil {
		return err
	}
	var req wire.ConsentRequest
	if err := httpx.ReadJSON(r, &req); err != nil {
		return err
	}
	if req.Version < 1 {
		return apierr.InvalidRequestDataf("version must be positive")
	}
	version := req.Version
	if err := m.api.Enroll(r.Context(), p.UserID, &version); err != nil {
		return err
	}
	return httpx.OK(w, httpx.Unit)
}

func (m *Module) myData(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	out, err := m.api.MyData(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}
