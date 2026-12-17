// Package reviewsync is the reviews_sync module: the Reviews project sync of the Kotlin feature/reviews
// (ReviewsApiClient, ReviewsSyncService, ReviewsSyncStore) and the copies it keeps in external_teacher_reviews, which
// reviews and the AI summaries read through ports.ExternalReviews. See docs/ops/reviews-sync.md.
//
// Its switch is REVIEWS_SYNC_ENABLED, which predates FEATURE_<NAME>_ENABLED and keeps its Kotlin meaning: when it is
// off the module stays registered, a manual start is refused with 409 and the job does nothing.
//
// The run holds a work lease on the provider's state row (lease_holder, lease_expires_at): it renews it while it goes,
// another instance takes it over only once it has expired, and it is released only by its holder. Nothing clears it
// at startup.
package reviewsync

import (
	"context"
	"log/slog"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// Name is the module name.
const Name = "reviews_sync"

// Job is the daily sync (J16).
const Job = "reviews.sync"

// Deps are what the module is built from.
type Deps struct {
	DB     *db.DB
	Clock  clock.Clock
	Log    *slog.Logger
	Config config.ReviewsSync
	// Holder names this process in the work lease (the leader lease holder).
	Holder string
	// Trigger runs a job of the module now unless it runs (sched.Scheduler.Trigger); a manual start goes through it.
	// Nil runs a manual start inline (tests).
	Trigger func(name string) (bool, error)
	// Client replaces the Reviews project client (tests); nil is the real one.
	Client Client
}

// Module is the reviews_sync feature.
type Module struct {
	syncer *Syncer
	copies *Copies
}

// New builds the module.
func New(deps Deps) *Module {
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	client := deps.Client
	if client == nil {
		c, err := NewHTTPClient(deps.Config)
		if err != nil {
			panic(err) // the base URL is validated configuration
		}
		client = c
	}
	s := &Syncer{
		db: deps.DB, store: NewStore(deps.DB), client: client, clock: deps.Clock,
		log: deps.Log.With("module", Name), audit: audit.New(deps.DB, deps.Clock),
		enabled: deps.Config.Enabled, delay: deps.Config.RequestDelay, holder: deps.Holder,
	}
	if deps.Trigger != nil {
		s.trigger = func() (bool, error) { return deps.Trigger(Job) }
	}
	return &Module{syncer: s, copies: &Copies{db: deps.DB}}
}

// Name is the module name.
func (m *Module) Name() string { return Name }

// Switch is the module's own switch (module.OwnSwitch).
func (m *Module) Switch() string { return "REVIEWS_SYNC_ENABLED" }

// Idle says why the module does no work (module.Idler): its switch is off.
func (m *Module) Idle() string {
	if !m.syncer.enabled {
		return m.Switch() + "=false"
	}
	return ""
}

// Routes registers nothing: the admin page of the sync is admin's.
func (m *Module) Routes(r *httpx.Router) {}

// Jobs is the daily sync at 05:00 Moscow time.
func (m *Module) Jobs() []sched.Job {
	return []sched.Job{{Name: Job, Cron: "0 0 5 * * *", Run: m.syncer.Run}}
}

// Copies are the review copies reviews and the AI summaries read.
func (m *Module) Copies() ports.ExternalReviews { return m.copies }

// Admin is the admin side of the sync.
func (m *Module) Admin() ports.ReviewsSyncAdmin { return m.syncer }

// Run runs the sync now, as the job does.
func (m *Module) Run(ctx context.Context) error { return m.syncer.Run(ctx) }
