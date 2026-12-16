// Package moderation is the moderation module. It ports the Kotlin package feature/moderation and the moderator part of
// AdminModerationService: cases and their decisions, reverts, reports, restrictions, the per-type policies, the
// authors' notices and the moderation statistics (docs/contracts/admin.md, docs/ops/moderation.md, ADR 0008).
//
// Links and reviews own the targets. They plug in through ports.ModerationTarget, which they register in the
// registry this module provides (ports.ModerationTargetRegistry); moderation looks a target up only at the call.
package moderation

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// Name is the module name and the switch name.
const Name = "moderation"

// Lease is the leader lease as the notice job uses it: Held before acting, Fence in the transaction that acts.
type Lease interface {
	Held() bool
	Fence(ctx context.Context) error
}

// Users finds users (ports.UserReader).
type Users interface {
	FindByID(ctx context.Context, id uuid.UUID) (*ports.User, error)
	FindByISU(ctx context.Context, isu int) (*ports.User, error)
}

// Locker takes the row lock of a user (ports.UserLocker).
type Locker interface {
	LockByID(ctx context.Context, id uuid.UUID) (bool, error)
}

// UserRows are the rows of the admin user summaries (ports.UserAdmin).
type UserRows interface {
	SummaryRows(ctx context.Context, ids []uuid.UUID) ([]ports.UserSummaryRow, error)
	GroupRows(ctx context.Context, ids []uuid.UUID) ([]ports.UserGroupRow, error)
}

// Deps are what the module is built from.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
	Log   *slog.Logger
	// Lease guards the notice job: checked before it acts and fenced in the transaction that claims notices. Nil runs
	// it unguarded (tests).
	Lease Lease
	// RevertWindow is how long after a decision its moderator or an admin may still revert it.
	RevertWindow time.Duration

	// Users, Locker and UserAdmin are the parts of ports.UserReader, ports.UserLocker and ports.UserAdmin moderation
	// reads; the users module's implementations of those ports satisfy them.
	Users     Users
	Locker    Locker
	Roles     ports.Roles
	UserAdmin UserRows
	Push      ports.PushSender
	// TeacherNames names the teachers of review targets after the transactions; nil leaves every name unknown.
	TeacherNames ports.TeacherNames
}

// Module is the moderation feature.
type Module struct {
	svc      *service
	handlers *handlers
}

// New builds the module.
func New(deps Deps) *Module {
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	if deps.RevertWindow <= 0 {
		deps.RevertWindow = 10 * time.Minute
	}
	s := &service{
		db:           deps.DB,
		store:        &store{db: deps.DB},
		clock:        deps.Clock,
		log:          deps.Log.With("module", Name),
		lease:        deps.Lease,
		window:       deps.RevertWindow,
		targets:      newRegistry(),
		users:        deps.Users,
		locker:       deps.Locker,
		roles:        deps.Roles,
		userAdmin:    deps.UserAdmin,
		push:         deps.Push,
		teacherNames: deps.TeacherNames,
		audit:        audit.New(deps.DB, deps.Clock),
		policies:     newPolicyCache(),
	}
	return &Module{svc: s, handlers: &handlers{svc: s, admin: adminPort{s}}}
}

// Name is the switch name: FEATURE_MODERATION_ENABLED.
func (m *Module) Name() string { return Name }

// Routes registers the moderator routes under /api/moderation and the author's notices.
func (m *Module) Routes(r *httpx.Router) { m.handlers.routes(r) }

// Jobs is the notice push (J11), Leader.
func (m *Module) Jobs() []sched.Job { return []sched.Job{m.svc.noticeJob()} }

// Registry is where links and reviews register their targets.
func (m *Module) Registry() ports.ModerationTargetRegistry { return m.svc.targets }

// Cases opens and closes the cases of targets.
func (m *Module) Cases() ports.ModerationCases { return casesPort{m.svc} }

// Reports are the user reports on targets.
func (m *Module) Reports() ports.Reports { return reportsPort{m.svc} }

// Restrictions are the restrictions moderators put on users.
func (m *Module) Restrictions() ports.Restrictions { return restrictionsPort{m.svc} }

// Policies are the per-type moderation settings.
func (m *Module) Policies() ports.ModerationPolicies { return policiesPort{m.svc} }

// Admin is the moderator and admin page of moderation.
func (m *Module) Admin() ports.ModerationAdmin { return adminPort{m.svc} }

// Reads are what other admin pages read on moderation.
func (m *Module) Reads() ports.ModerationReads { return readsPort{m.svc} }

// Usage is REPORTS, the moderation row of the feature-use statistics.
func (m *Module) Usage() stats.UsageSource { return reportUsage{db: m.svc.db} }
