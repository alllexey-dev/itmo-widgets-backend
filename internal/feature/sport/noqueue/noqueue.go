// Package noqueue is the sport_automation module of a build without the closed sport queues
// (docs/development.md, "Sport queues"). It registers no routes and no jobs, so the queue routes answer as unknown
// ones, and its ports answer that there are no queues. The queue tables exist in every build: AccountDeletion deletes
// an account's rows from them and is used by both builds.
package noqueue

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Name is the module name, the same in both builds.
const Name = "sport_automation"

// Module has nothing to run.
type Module struct{}

func (Module) Name() string         { return Name }
func (Module) Routes(*httpx.Router) {}
func (Module) Jobs() []sched.Job    { return nil }

// Runs is ports.SportQueueRuns: no pass does anything.
type Runs struct{}

func (Runs) ProcessSections(context.Context) error                     { return nil }
func (Runs) ReconcileForecasts(context.Context, map[int64]int64) error { return nil }
func (Runs) NotifyAutoQueue(context.Context, map[int64]ports.MyItmoSportSignLimit) error {
	return nil
}
func (Runs) NotifyFreeQueue(context.Context, map[int64]ports.MyItmoSportSignLimit) error {
	return nil
}

// Entries is ports.SportQueueEntries: nobody waits in a queue.
type Entries struct{}

func (Entries) SyncBookings(context.Context, uuid.UUID, []int64) error { return nil }

func (Entries) FreeEntries(context.Context, uuid.UUID) ([]wire.SportFreeSignEntry, error) {
	return []wire.SportFreeSignEntry{}, nil
}

func (Entries) AutoEntries(context.Context, uuid.UUID) ([]wire.SportAutoSignEntry, error) {
	return []wire.SportAutoSignEntry{}, nil
}

// Admin is ports.SportQueueAdmin: every figure is zero and the limit cannot be stored.
type Admin struct{}

func (Admin) Stats(_ context.Context, period stats.Period) (ports.SportStats, error) {
	days, err := period.ZeroFilled(nil)
	if err != nil {
		return ports.SportStats{}, err
	}
	out := ports.SportStats{
		Days:     make([]ports.SportStatsDay, len(days)),
		AutoSign: noEntries(),
		FreeSign: noEntries(),
		Subscriptions: ports.SportSubscriptionStats{
			Stopped:     zeros[wire.SportSectionStopReason](wire.SportSectionStopReason("").EnumValues()),
			Occurrences: zeros[wire.SportSectionOccurrenceState](wire.SportSectionOccurrenceState("").EnumValues()),
		},
		Sections: []ports.SportSectionStats{},
		Slots:    []ports.SportSlotStats{},
	}
	for i, d := range days {
		out.Days[i].Day = d.Day
	}
	return out, nil
}

func (Admin) CountActiveAuto(context.Context) (int64, error) { return 0, nil }
func (Admin) CountActiveFree(context.Context) (int64, error) { return 0, nil }

func (Admin) AutoSignLimit(context.Context) (ports.AutoSignLimit, error) {
	return ports.AutoSignLimit{}, nil
}

func (Admin) StoreAutoSignLimit(context.Context, int, uuid.UUID, time.Time) error {
	return apierr.BusinessRulef("This build has no sport queues")
}

func noEntries() ports.SportEntryStats {
	return ports.SportEntryStats{Outcomes: zeros[wire.SportEntryOutcome](wire.SportEntryOutcome("").EnumValues())}
}

// zeros is every value of an enum with a zero count.
func zeros[E ~string](values []string) map[E]int64 {
	out := make(map[E]int64, len(values))
	for _, v := range values {
		out[E(v)] = 0
	}
	return out
}

// Recap is ports.RecapSport: nobody got a place through a queue.
type Recap struct{}

func (Recap) SignUpsOf(context.Context, uuid.UUID, stats.Period) ([]ports.SectionSignUps, error) {
	return nil, nil
}

func (Recap) SignUps(context.Context, stats.Period) (int64, error) { return 0, nil }

// AccountDeletion is ports.SportQueueAccountDeletion: the statements of docs/ops/account-deletion.sql on the queue
// tables, in its order.
type AccountDeletion struct{ DB *db.DB }

// accountStatements delete the rows of the account $1.
var accountStatements = []string{
	`DELETE FROM sport_attempt_reports WHERE attempt_id IN (SELECT id FROM sport_attempts WHERE user_id = $1)`,
	`DELETE FROM sport_attempts WHERE user_id = $1`,
	`DELETE FROM sport_slot_subscriptions WHERE user_id = $1`,
	`DELETE FROM sport_auto_sign_entries WHERE user_id = $1`,
	`DELETE FROM sport_free_sign_entries WHERE user_id = $1`,
}

func (a AccountDeletion) DeleteAccount(ctx context.Context, userID uuid.UUID) error {
	if err := db.MustTx(ctx); err != nil {
		return err
	}
	q := a.DB.Q(ctx)
	for _, sql := range accountStatements {
		if _, err := q.Exec(ctx, sql, userID); err != nil {
			return err
		}
	}
	return nil
}

var (
	_ ports.SportQueueRuns            = Runs{}
	_ ports.SportQueueEntries         = Entries{}
	_ ports.SportQueueAdmin           = Admin{}
	_ ports.RecapSport                = Recap{}
	_ ports.SportQueueAccountDeletion = AccountDeletion{}
)
