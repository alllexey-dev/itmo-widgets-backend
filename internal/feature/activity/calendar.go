package activity

import (
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// Days and weeks of activity are Europe/Moscow calendar days, weeks from Monday, named by their Monday.

const (
	day   = 24 * time.Hour
	week  = 7 * day
	month = 30 * day
)

// dayOf is the Moscow day of at.
func dayOf(at time.Time) jsonx.LocalDate { return jsonx.DateOf(at.In(clock.Moscow)) }

// weekOfDay is the Monday of the week d is in.
func weekOfDay(d jsonx.LocalDate) jsonx.LocalDate {
	back := (int(d.In(time.UTC).Weekday()) + 6) % 7 // days since Monday
	return d.AddDays(-back)
}

// weekOf is the Monday of the Moscow week at is in.
func weekOf(at time.Time) jsonx.LocalDate { return weekOfDay(dayOf(at)) }

// firstWeekFrom is the first Monday on or after d.
func firstWeekFrom(d jsonx.LocalDate) jsonx.LocalDate {
	ahead := (8 - int(d.In(time.UTC).Weekday())) % 7
	return d.AddDays(ahead)
}

// startOf is the instant d starts in Moscow.
func startOf(d jsonx.LocalDate) time.Time { return d.In(clock.Moscow) }

// daysBetween is the whole days from a to b (b - a); both are dates, so no zone is involved.
func daysBetween(a, b jsonx.LocalDate) int {
	return int(b.In(time.UTC).Sub(a.In(time.UTC)) / day)
}

// dateValue is d as a value pgx writes into a date column: midnight UTC of the same calendar date.
func dateValue(d jsonx.LocalDate) time.Time { return d.In(time.UTC) }

// dateOfColumn is the calendar date of a date column pgx read.
func dateOfColumn(t time.Time) jsonx.LocalDate { return jsonx.DateOf(t.UTC()) }
