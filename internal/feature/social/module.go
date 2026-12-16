// Package social is the social module. It ports the Kotlin package feature/social: friendships, their pushes and
// statistics, and the `/api/friends/**` routes, which answer with the users module's viewer-scoped profiles.
package social

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Name is the module name and the switch name.
const Name = "social"

// Deps are what the module is built from.
type Deps struct {
	DB       *db.DB
	Clock    clock.Clock
	Counters *metrics.DailyCounters
	// Locker serializes the changes of a pair on its users.
	Locker ports.UserLocker
	// Users, Privacy and Profiles are the users module's: the notifier reads the recipient's view of the actor, the
	// routes answer the users' profiles.
	Users    ports.UserReader
	Privacy  ports.Privacy
	Profiles ports.Profiles
	Push     ports.PushSender
	Agents   ports.AgentReachability
	Events   ports.AgentEvents
}

// Module is the social feature.
type Module struct {
	service    *Service
	notifier   *Notifier
	statistics *Statistics
	usage      FriendUsage
	profiles   ports.Profiles
}

// New builds the module.
func New(deps Deps) *Module {
	s := &Service{
		db:      deps.DB,
		store:   &store{db: deps.DB},
		clock:   deps.Clock,
		locker:  deps.Locker,
		actions: deps.Counters.Counter(Metric),
	}
	return &Module{
		service: s,
		notifier: &Notifier{db: deps.DB, users: deps.Users, privacy: deps.Privacy, friends: s, push: deps.Push,
			agents: deps.Agents, events: deps.Events},
		statistics: &Statistics{db: deps.DB},
		usage:      FriendUsage{db: deps.DB},
		profiles:   deps.Profiles,
	}
}

// Name is the switch name: FEATURE_SOCIAL_ENABLED.
func (m *Module) Name() string { return Name }

// Service is FriendReader and FriendshipMutator.
func (m *Module) Service() *Service { return m.service }

// Notifier is FriendshipNotifier.
func (m *Module) Notifier() *Notifier { return m.notifier }

// Statistics is SocialAdmin.
func (m *Module) Statistics() *Statistics { return m.statistics }

// UsageSources are the module's rows of the feature-use statistics, for admin.
func (m *Module) UsageSources() []stats.UsageSource { return []stats.UsageSource{m.usage} }

// Jobs are none: the pushes are delivered in the request, after the commit.
func (m *Module) Jobs() []sched.Job { return nil }

// Routes registers the friend routes; every one answers the users module's profiles.
func (m *Module) Routes(r *httpx.Router) {
	r.Handle("POST /api/friends/{isu}/request", m.act(ports.ProfileActionRequest))
	r.Handle("POST /api/friends/{isu}/accept", m.act(ports.ProfileActionAccept))
	r.Handle("POST /api/friends/{isu}/reject", m.act(ports.ProfileActionReject))
	r.Handle("POST /api/friends/{isu}/cancel", m.act(ports.ProfileActionCancel))
	r.Handle("DELETE /api/friends/{isu}", m.act(ports.ProfileActionRemove))
	r.Handle("GET /api/friends", m.list(func(p ports.Profiles) listFunc { return p.Friends }))
	r.Handle("GET /api/friends/requests/incoming", m.list(func(p ports.Profiles) listFunc { return p.Incoming }))
	r.Handle("GET /api/friends/requests/outgoing", m.list(func(p ports.Profiles) listFunc { return p.Outgoing }))
}

type listFunc func(ctx context.Context, viewerID uuid.UUID) ([]wire.UserProfile, error)

func (m *Module) act(action ports.ProfileAction) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		p, err := auth.Require(r.Context())
		if err != nil {
			return err
		}
		isu, err := httpx.PathInt(r, "isu")
		if err != nil {
			return err
		}
		out, err := m.profiles.Act(r.Context(), p.UserID, isu, action)
		if err != nil {
			return err
		}
		return httpx.OK(w, out)
	}
}

func (m *Module) list(of func(ports.Profiles) listFunc) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		p, err := auth.Require(r.Context())
		if err != nil {
			return err
		}
		out, err := of(m.profiles)(r.Context(), p.UserID)
		if err != nil {
			return err
		}
		if out == nil {
			out = []wire.UserProfile{}
		}
		return httpx.OK(w, out)
	}
}
