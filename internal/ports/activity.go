package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
)

// Provider: activity (internal/feature/activity). Only admin consumes it.

// ActivePeople is distinct people whose last activity is within the last day, 7 days and 30 days.
type ActivePeople struct {
	Active1d  int64
	Active7d  int64
	Active30d int64
}

// PeopleDay is a `stats_people_daily` row: Active as the nightly job counted it right after Day ended.
type PeopleDay struct {
	Day    jsonx.LocalDate
	Active ActivePeople
}

// RetentionCohort is the unbounded retention of the accounts registered in the week of WeekStart: Retained[n-1] of
// the Size accounts have a last activity at least n weeks after their registration (n from 1 to 12, lived through).
type RetentionCohort struct {
	WeekStart jsonx.LocalDate
	Size      int64
	Retained  []int64
}

// ClassicCohort is the classic retention: Active[n] made a request in the n-th calendar week after WeekStart
// (Active[0] is the registration week); nil for a week before activity weeks were collected.
type ClassicCohort struct {
	WeekStart jsonx.LocalDate
	Size      int64
	Active    []*int64
}

// PeopleStats is everything the people statistics know for one request (Kotlin PeopleStats). ActiveIn30Days are the
// accounts counted in Active.Active30d.
type PeopleStats struct {
	Active           ActivePeople
	History          []PeopleDay
	Retention        []RetentionCohort
	ClassicRetention []ClassicCohort
	ActiveIn30Days   map[uuid.UUID]struct{}
}

// PeopleStatistics is the audience part of the admin statistics.
//
// Consumer: admin (AdminAudienceStatsService). The caller holds a read-only tx. Mirrors PeopleStatistics.people.
type PeopleStatistics interface {
	People(ctx context.Context, period stats.Period) (PeopleStats, error)
}

// UserLastSeen is the one definition of a user's last activity: the latest of client requests (clients), device
// registrations (push) and connection use (connections).
//
// Consumer: admin (AdminUsersService). Joins the caller's tx (read). Mirrors UserLastSeen.of.
type UserLastSeen interface {
	// LastSeen is false when nothing was ever recorded.
	LastSeen(ctx context.Context, userID uuid.UUID) (time.Time, bool, error)
}

// ActivityAccountDeletion is activity's part of deleting an account (docs/ops/account-deletion.md).
//
// Consumer: users (account deletion, Kotlin AccountDeletionService). Requires the caller's tx.
type ActivityAccountDeletion interface {
	// DeleteAccount deletes the weeks in which the account made a request; the daily counts hold no account data
	// and stay.
	DeleteAccount(ctx context.Context, userID uuid.UUID) error
}
