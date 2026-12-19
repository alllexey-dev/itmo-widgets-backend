// Package queue is the sport_automation module. It ports the automation part of the Kotlin feature/sport: auto and free
// queues, sections and occurrences, queue rules and order, transitions, notifications, attempts, their expiry and
// retention jobs and their statistics. The catalog (lessons, bookings, the My ITMO passes) is the sport module
// (internal/feature/sport/catalog), reached through ports.SportLessons; it drives the notification passes through
// ports.SportQueueRuns.
package queue

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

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
const Name = "sport_automation"

// Lease is the leader lease as the passes use it (leader.Lease): Held before every action in the world, Fence inside
// the transaction that records a reservation.
type Lease interface {
	Held() bool
	Fence(ctx context.Context) error
}

// Deps are what the module is built from.
type Deps struct {
	DB       *db.DB
	Clock    clock.Clock
	Log      *slog.Logger
	Counters *metrics.DailyCounters
	// Lease guards the job passes; nil acts as always held (tests).
	Lease Lease

	// QueueOrder is SPORT_SECTION_QUEUE_ORDER: ALTERNATING or FIFO.
	QueueOrder QueueOrder
	// CapShare is SPORT_SECTION_CAP_SHARE, in (0, 1].
	CapShare float64
	// RetentionBatchSize is TECHNICAL_LOG_RETENTION_BATCH_SIZE.
	RetentionBatchSize int
	// AttemptRetentionDays is SPORT_ATTEMPT_RETENTION_DAYS.
	AttemptRetentionDays int

	Lessons      ports.SportLessons
	Users        ports.UserReader
	Locker       ports.UserLocker
	Settings     ports.AppSettingStore
	Devices      ports.Deliverability
	Agents       ports.AgentReachability
	AgentReports ports.AgentSportReports
	Push         ports.PushSender
	Events       ports.AgentEvents
}

// Module is the sport_automation feature.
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
	counters := d.Counters
	if counters == nil {
		counters = metrics.NewDailyCounters(d.Clock)
	}
	order := d.QueueOrder
	if order == "" {
		order = QueueOrderAlternating
	}
	s := &service{
		db: d.DB, st: &store{db: d.DB}, clock: d.Clock, log: log, lease: d.Lease, order: order, capShare: d.CapShare,
		retentionBatch: d.RetentionBatchSize, attemptDays: d.AttemptRetentionDays,
		lessons: d.Lessons, users: d.Users, locker: d.Locker, settings: d.Settings, devices: d.Devices,
		agents: d.Agents, agentReports: d.AgentReports, push: d.Push, events: d.Events,
		reserved:     counters.Counter(metricAttempt),
		reports:      counters.Counter(metricReport),
		firstReports: counters.Counter(metricFirstReport),
		priorities:   counters.Counter(metricAttemptPriority),
	}
	return &Module{s: s, api: s}
}

// Name is the switch name: FEATURE_SPORT_AUTOMATION_ENABLED.
func (m *Module) Name() string { return Name }

// Routes registers the four controllers of the queues.
func (m *Module) Routes(r *httpx.Router) { routes(r, m.api) }

// Jobs are J4, J5, J7 and the unanswered-push check.
func (m *Module) Jobs() []sched.Job { return m.s.jobs() }

// Runs are the passes the catalog jobs drive.
func (m *Module) Runs() ports.SportQueueRuns { return runs{m.s} }

// Entries are the queue entries the catalog reads and mirrors bookings into.
func (m *Module) Entries() ports.SportQueueEntries { return entries{m.s} }

// Admin is what admin reads and changes on the queues.
func (m *Module) Admin() ports.SportQueueAdmin { return admin{m.s} }

// UsageSources are the SPORT_AUTO_SIGN, SPORT_FREE_SIGN and SPORT_SECTIONS rows of the feature-use statistics.
func (m *Module) UsageSources() []stats.UsageSource { return m.s.usageSources() }

// runs is ports.SportQueueRuns: each pass runs outside any transaction, every reservation commits on its own.
type runs struct{ s *service }

func (r runs) ProcessSections(ctx context.Context) error { return r.s.processSections(db.NoTx(ctx)) }

func (r runs) ReconcileForecasts(ctx context.Context, capacities map[int64]int64) error {
	return r.s.reconcileForecasts(db.NoTx(ctx), capacities)
}

func (r runs) NotifyAutoQueue(ctx context.Context, limits map[int64]ports.MyItmoSportSignLimit) error {
	return r.s.notifyAuto(db.NoTx(ctx), limits)
}

func (r runs) NotifyFreeQueue(ctx context.Context, limits map[int64]ports.MyItmoSportSignLimit) error {
	return r.s.notifyFree(db.NoTx(ctx), limits)
}

// entries is ports.SportQueueEntries.
type entries struct{ s *service }

// SyncBookings mirrors the user's confirmed sign-ups: the free entries first, then the auto ones, as Kotlin
// UserSportLessonService did. Requires the caller's tx.
func (e entries) SyncBookings(ctx context.Context, userID uuid.UUID, lessonIDs []int64) error {
	if err := db.MustTx(ctx); err != nil {
		return err
	}
	if err := e.s.syncFree(ctx, userID, lessonIDs); err != nil {
		return err
	}
	return e.s.syncAuto(ctx, userID, lessonIDs)
}

func (e entries) FreeEntries(ctx context.Context, userID uuid.UUID) ([]wire.SportFreeSignEntry, error) {
	return e.s.freeEntries(ctx, userID)
}

func (e entries) AutoEntries(ctx context.Context, userID uuid.UUID) ([]wire.SportAutoSignEntry, error) {
	return e.s.autoEntries(ctx, userID)
}
