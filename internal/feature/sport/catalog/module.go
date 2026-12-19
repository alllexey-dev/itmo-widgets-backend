// Package catalog is the sport module. It ports the catalog part of the Kotlin feature/sport: the My ITMO refresh of
// the lessons and their dictionaries (sections, teachers, time slots, buildings) with its jobs J1, J2 and J3, the
// users' confirmed bookings, the update logs and their retention (J6), and SportController. The queues are the
// sport_automation module (internal/feature/sport/queue): the catalog jobs drive its passes through
// ports.SportQueueRuns and the bookings routes read its entries through ports.SportQueueEntries.
package catalog

import (
	"context"
	"log/slog"
	"sync/atomic"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// Name is the module name and the switch name.
const Name = "sport"

// Lease is the leader lease as the jobs use it (leader.Lease): Held before every action in the world, Fence inside
// the transactions the queue passes act on.
type Lease interface {
	Held() bool
	Fence(ctx context.Context) error
}

// Deps are what the module is built from.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
	Log   *slog.Logger
	// Lease guards the jobs; nil acts as always held (tests).
	Lease Lease
	// Term is the fencing token of the current lease term and whether the lease is held (leader.Lease.Token): the
	// startup run happens once per term. Nil is one term for the life of the process.
	Term func() (int64, bool)

	// UpdateLogDays is SPORT_UPDATE_LOG_RETENTION_DAYS.
	UpdateLogDays int
	// RetentionBatchSize is TECHNICAL_LOG_RETENTION_BATCH_SIZE.
	RetentionBatchSize int

	MyItmo       ports.MyItmo
	AuthFailures ports.MyItmoAuthFailures
	Users        ports.UserReader
	Locker       ports.UserLocker
	Privacy      ports.Privacy
	Friends      ports.FriendReader
	// Runs and Entries belong to sport_automation, which is built after this module: pass ports that look the
	// provider up at the call.
	Runs    ports.SportQueueRuns
	Entries ports.SportQueueEntries
}

// service is the catalog: the refresh, the jobs and the bookings.
type service struct {
	db     *db.DB
	st     store
	clock  clock.Clock
	log    *slog.Logger
	rep    *reporter
	lease  Lease
	term   func() (int64, bool)
	boot   startupState
	limits limitsState
	// credential is what the jobs last saw of the My ITMO credential: credentialUnknown, credentialStored or
	// credentialMissing; a change is logged once.
	credential atomic.Int32

	logDays int
	batch   int

	myItmo       ports.MyItmo
	authFailures ports.MyItmoAuthFailures
	users        ports.UserReader
	locker       ports.UserLocker
	privacy      ports.Privacy
	friends      ports.FriendReader
	runs         ports.SportQueueRuns
	entries      ports.SportQueueEntries
}

// Module is the sport feature.
type Module struct {
	s   *service
	api api
}

// New builds the module.
func New(d Deps) *Module {
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	s := &service{
		db: d.DB, st: store{db: d.DB}, clock: d.Clock, log: log, rep: newReporter(log), lease: d.Lease, term: d.Term,
		logDays: d.UpdateLogDays, batch: d.RetentionBatchSize,
		myItmo: d.MyItmo, authFailures: d.AuthFailures, users: d.Users, locker: d.Locker, privacy: d.Privacy,
		friends: d.Friends, runs: d.Runs, entries: d.Entries,
	}
	if s.logDays <= 0 {
		s.logDays = 90
	}
	if s.batch <= 0 {
		s.batch = 1000
	}
	return &Module{s: s, api: s}
}

// Name is the switch name: FEATURE_SPORT_ENABLED.
func (m *Module) Name() string { return Name }

// Routes registers SportController.
func (m *Module) Routes(r *httpx.Router) { routes(r, m.api) }

// Jobs are J1, J2, J3, J6 and the startup run of J1 and J2.
func (m *Module) Jobs() []sched.Job { return m.s.jobs() }

// Lessons is the catalog the queues read.
func (m *Module) Lessons() ports.SportLessons { return lessons{m.s.st} }

// Coaches tells reviews who coaches in the catalog.
func (m *Module) Coaches() ports.SportCoaches { return coaches{m.s.st} }

// Admin is what admin reads on the catalog refreshes.
func (m *Module) Admin() ports.SportCatalogAdmin { return catalogAdmin{m.s.st} }
