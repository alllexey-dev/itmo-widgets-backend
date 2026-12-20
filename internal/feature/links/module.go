// Package links is the links module. It ports the Kotlin package feature/links: subject links with their revisions,
// votes, pins and reports, the SUBJECT_RESOURCE moderation target and the ISU check queue of FLOW revisions.
package links

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/ratelimit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Name is the module name and the switch name.
const Name = "links"

// Deps are what the module is built from.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
	Log   *slog.Logger

	Users   Users
	Locker  Locker
	Privacy Privacy
	// Flows are the viewer's schedule flows; Readers are the flow members by ISU, the audience of a FLOW link.
	Flows   ports.FlowMembership
	Readers ports.IsuFlowMembers
	// Kick queues the ISU check of a new FLOW revision after its commit; nil skips it.
	Kick ports.IsuVerificationKick

	Cases        ports.ModerationCases
	Reports      ports.Reports
	Restrictions ports.Restrictions
	Policies     ports.ModerationPolicies

	// Fence proves the leader lease in the tx of a sheet match or an ISU approval; nil skips it.
	Fence func(ctx context.Context) error
	// Trigger kicks the match job after commit; nil leaves queued revisions to the tick.
	Trigger func(name string) (bool, error)
}

// Users is the part of ports.UserReader links reads.
type Users interface {
	FindByID(ctx context.Context, id uuid.UUID) (*ports.User, error)
}

// Locker is the part of ports.UserLocker links takes: the owner's row lock serializes their writes.
type Locker interface {
	LockByID(ctx context.Context, id uuid.UUID) (bool, error)
}

// Privacy is the part of ports.Privacy links applies to authors.
type Privacy interface {
	UserDataFor(ctx context.Context, viewer, owner ports.User) (wire.UserData, error)
}

// Module is the links feature.
type Module struct {
	s *service
}

// New builds the module.
func New(deps Deps) *Module {
	log := deps.Log
	if log == nil {
		log = slog.Default()
	}
	s := &service{
		db: deps.DB, st: &store{db: deps.DB}, clock: deps.Clock, log: log.With("module", Name),
		users: deps.Users, locker: deps.Locker, privacy: deps.Privacy, flows: deps.Flows, readers: deps.Readers,
		kick: deps.Kick, cases: deps.Cases, reports: deps.Reports, restrictions: deps.Restrictions,
		policies: deps.Policies, fence: deps.Fence, trigger: deps.Trigger,
		matchLimit: ratelimit.NewWindow(matchesPerHour, time.Hour, deps.Clock),
		matchSlots: make(chan struct{}, maxConcurrentMatches),
		fetchMatch: fetchSheetMatch,
	}
	return &Module{s: s}
}

// Name is the switch name: FEATURE_LINKS_ENABLED.
func (m *Module) Name() string { return Name }

// Routes registers the subject link routes.
func (m *Module) Routes(r *httpx.Router) { routes(r, m.s) }

// Jobs checks shared sheets. The separate ISU verification job still runs the ISU check queue.
func (m *Module) Jobs() []sched.Job {
	return []sched.Job{{Name: matchJob, Every: 30 * time.Second, Run: m.s.runMatches}}
}

// Target is the SUBJECT_RESOURCE moderation target.
func (m *Module) Target() ports.ModerationTarget { return target{m.s} }

// IsuQueue is the ISU check queue of pending FLOW revisions.
func (m *Module) IsuQueue() ports.FlowLinkIsuQueue { return isuQueue{s: m.s} }

// Shared tells sheets which links are shared.
func (m *Module) Shared() ports.SharedLinks { return shared{m.s} }

// Admin is what admin reads on links.
func (m *Module) Admin() ports.LinksAdmin { return admin{m.s.st} }

// UsageSources are the LINKS and LINK_VOTES rows of the feature-use statistics.
func (m *Module) UsageSources() []stats.UsageSource { return usageSources(m.s.st) }

// shared is ports.SharedLinks over the service.
type shared struct{ s *service }

func (s shared) SharedContent(ctx context.Context, viewerID, id uuid.UUID) (*ports.SharedLinkContent, error) {
	return s.s.sharedContent(ctx, viewerID, id)
}

func (s shared) IsShared(ctx context.Context, normalizedURL string) (bool, error) {
	return s.s.isShared(ctx, normalizedURL)
}
