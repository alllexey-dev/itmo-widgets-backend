package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Provider: sportqueue (internal/feature/sport/queue; U5 in features.md): the auto and free queues, sections and
// occurrences, queue rules and order, transitions, notifications, attempts and their controllers. The expiry jobs
// J4 and J5 (SportUpdateService.cleanupExpired*) and the attempt retention J7
// (TechnicalLogRetentionService.cleanupSportAttempts) touch only queue tables and move here, so they need no port.

// SportQueueRuns are the queue passes the catalog jobs run after a refresh. The catalog keeps the My ITMO calls and
// its own writes; each pass is the queue's. Every method runs with no tx and opens its own per entry or step:
// reservations commit before their pushes and agent events (FCM, the event log). A failure of one entry or step is
// logged and skipped inside the pass; an error means the pass itself could not run. Each pass checks the job lease
// before every action in the world (README, multi-node requirement 1).
//
// Consumer: sportcatalog (SportUpdateService J2 checkLessonUpdates and J3 processSportLimits).
type SportQueueRuns interface {
	// ProcessSections runs every pending section step: opens occurrences of the refreshed catalog and queues them.
	// Mirrors SportSectionService.pendingSteps then process for each (J2, after the catalog commit).
	ProcessSections(ctx context.Context) error

	// ReconcileForecasts revisits the unresolved auto-sign forecasts of known lessons, zero-capacity ones included;
	// capacities are the places by lesson id. May reserve attempts and send pushes or agent events. Mirrors
	// SportAutoSignNotificationService.reconcileUnresolvedForecasts (J2 with the snapshot's capacities, J3 with the
	// available places).
	ReconcileForecasts(ctx context.Context, capacities map[int64]int64) error

	// NotifyAutoQueue spends the available places on bound auto-sign entries in queue order. Mirrors
	// SportAutoSignNotificationService.sendNotificationsForAvailableLessons (J3, odd phase).
	NotifyAutoQueue(ctx context.Context, limits map[int64]MyItmoSportSignLimit) error

	// NotifyFreeQueue spends the available places on free-sign entries. Mirrors
	// SportFreeSignNotificationService.sendNotificationsForFreeLessons (J3, even phase). The Kotlin per-process
	// phase flag becomes the parity of the tick's minute (jobs-and-integrations.md, section 3).
	NotifyFreeQueue(ctx context.Context, limits map[int64]MyItmoSportSignLimit) error
}

// SportQueueEntries are a user's queue entries as the bookings routes show them.
//
// Consumer: sportcatalog (UserSportLessonService behind SportController).
type SportQueueEntries interface {
	// SyncBookings applies the caller's confirmed My ITMO sign-ups to their free and auto entries (satisfies the
	// ones booked). Requires the caller's tx, which already holds the user's row lock. Mirrors
	// SportFreeSignService.sync then SportAutoSignService.sync.
	SyncBookings(ctx context.Context, userID uuid.UUID, lessonIDs []int64) error

	// FreeEntries are the user's recent free-sign entries. Joins the caller's tx (read). Mirrors
	// SportFreeSignService.getUserEntries.
	FreeEntries(ctx context.Context, userID uuid.UUID) ([]wire.SportFreeSignEntry, error)

	// AutoEntries are the user's recent auto-sign entries. Joins the caller's tx (read). Mirrors
	// SportAutoSignService.getUserEntries.
	AutoEntries(ctx context.Context, userID uuid.UUID) ([]wire.SportAutoSignEntry, error)
}

// Admin and statistics (consumed by admin in wave 2). The sport statistics read the queue tables, so sportqueue
// provides them (features.md lists statistics under U4).

// SportDayEntries is the entries of one kind created on a day and how many ended SATISFIED.
type SportDayEntries struct {
	Created   int64
	Satisfied int64
}

// SportStatsDay is one Europe/Moscow day: entries created on it and SignUps, entries of both kinds satisfied on it.
type SportStatsDay struct {
	Day      jsonx.LocalDate
	AutoSign SportDayEntries
	FreeSign SportDayEntries
	SignUps  int64
}

// SportWaitTimes is Timed satisfied entries with both times, their median and 90th percentile in whole seconds; nil
// when Timed is 0.
type SportWaitTimes struct {
	Timed         int64
	MedianSeconds *int64
	P90Seconds    *int64
}

// SportEntryStats is the entries of one kind created in the period; Outcomes has every SportEntryOutcome.
type SportEntryStats struct {
	Created  int64
	Outcomes map[wire.SportEntryOutcome]int64
	Waits    SportWaitTimes
}

// SportSubscriptionStats: Stopped has every SportSectionStopReason, Occurrences every SportSectionOccurrenceState.
type SportSubscriptionStats struct {
	Active      int64
	Stopped     map[wire.SportSectionStopReason]int64
	Created     int64
	Occurrences map[wire.SportSectionOccurrenceState]int64
}

// SportSectionStats is the entries of one section.
type SportSectionStats struct {
	SectionName       string
	AutoSignEntries   int64
	FreeSignEntries   int64
	Satisfied         int64
	MedianWaitSeconds *int64
}

// SportSlotStats is the auto-sign entries by the weekday and start time of the lesson they target, Europe/Moscow.
type SportSlotStats struct {
	Weekday   time.Weekday
	TimeStart jsonx.LocalTime
	Entries   int64
	Satisfied int64
}

// SportStats is the sport figures of one period (Kotlin SportStats).
type SportStats struct {
	Days          []SportStatsDay
	AutoSign      SportEntryStats
	FreeSign      SportEntryStats
	Subscriptions SportSubscriptionStats
	Sections      []SportSectionStats
	Slots         []SportSlotStats
}

// AutoSignLimit is the auto-sign limit for everybody; Overridden once an admin stored it, UpdatedAt is when (Kotlin
// SportAutoSignSettings.Limit).
type AutoSignLimit struct {
	Limit      int
	Overridden bool
	UpdatedAt  *time.Time
}

// SportQueueAdmin is what admin reads and changes on the queues.
//
// Consumer: admin (AdminSportStatsService, AdminSystemService, AdminDashboardService).
type SportQueueAdmin interface {
	// Stats mirrors SportStatistics.stats; the caller holds a read-only tx.
	Stats(ctx context.Context, period stats.Period) (SportStats, error)
	// CountActiveAuto mirrors SportAutoSignEntryRepository.countActive; joins the caller's tx (read).
	CountActiveAuto(ctx context.Context) (int64, error)
	// CountActiveFree mirrors SportFreeSignEntryRepository.countActive; joins the caller's tx (read).
	CountActiveFree(ctx context.Context) (int64, error)
	// AutoSignLimit mirrors SportAutoSignSettings.current; joins the caller's tx (read).
	AutoSignLimit(ctx context.Context) (AutoSignLimit, error)
	// StoreAutoSignLimit stores limit for everybody (400 invalid_request_data outside the allowed range); the caller
	// authorizes and audits. Joins the caller's tx. Mirrors SportAutoSignSettings.store.
	StoreAutoSignLimit(ctx context.Context, limit int, actorID uuid.UUID, at time.Time) error
}

// SportQueueAccountDeletion is sport automation's part of deleting an account (docs/ops/account-deletion.md).
//
// Consumer: users (account deletion, Kotlin AccountDeletionService). Requires the caller's tx.
type SportQueueAccountDeletion interface {
	// DeleteAccount deletes the account's sign-up attempts with their reports, its slot subscriptions with their
	// occurrences and its auto and free queue entries.
	DeleteAccount(ctx context.Context, userID uuid.UUID) error
}
