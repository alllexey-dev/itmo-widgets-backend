package stats

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// The SQL side of a statistics period, shared by the statistics stores of the features (Kotlin StatsQueries.kt).

// NamedArgs is the named parameters of a statistics query over the period: @start and @end, the instants of Start
// and EndExclusive as timestamptz; @from and @to, the days as date; @zone, the zone id for AT TIME ZONE. A query
// names the ones it needs (the Kotlin SQL writes :start, pgx writes @start).
func (p Period) NamedArgs() pgx.NamedArgs {
	return pgx.NamedArgs{
		"start": p.Start().UTC(),
		"end":   p.EndExclusive().UTC(),
		"from":  p.from.In(time.UTC),
		"to":    p.to.In(time.UTC),
		"zone":  Zone.String(),
	}
}

// QueryDays runs a daily series query: a `day` (date) and a `count` column per row, any day at most once. A day
// without rows is absent; ZeroFilled adds it.
func QueryDays(ctx context.Context, q db.Querier, sql string, period Period) ([]DayCount, error) {
	rows, err := q.Query(ctx, sql, period.NamedArgs())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	at, err := columns(rows, "day", "count")
	if err != nil {
		return nil, err
	}
	series := []DayCount{}
	for rows.Next() {
		var day time.Time
		var count *int64 // a NULL count reads as 0, as ResultSet.getLong does
		if err := scan(rows, at, &day, &count); err != nil {
			return nil, err
		}
		row := DayCount{Day: jsonx.DateOf(day)}
		if count != nil {
			row.Count = *count
		}
		series = append(series, row)
	}
	return series, rows.Err()
}

// QueryUsage runs a feature-use query: one row per user with a `user_id` and the `events` that user caused. Events
// of the result is their sum (0 over no rows, never nil), Users the distinct ids.
func QueryUsage(ctx context.Context, q db.Querier, sql string, period Period) (FeatureUsage, error) {
	rows, err := q.Query(ctx, sql, period.NamedArgs())
	if err != nil {
		return FeatureUsage{}, err
	}
	defer rows.Close()
	at, err := columns(rows, "user_id", "events")
	if err != nil {
		return FeatureUsage{}, err
	}
	var total int64
	users := map[uuid.UUID]struct{}{}
	for rows.Next() {
		var user uuid.UUID
		var events *int64
		if err := scan(rows, at, &user, &events); err != nil {
			return FeatureUsage{}, err
		}
		if events != nil {
			total += *events
		}
		users[user] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return FeatureUsage{}, err
	}
	return FeatureUsage{Events: &total, Users: users}, nil
}

// Seconds is a duration in seconds such as a percentile_cont or an EXTRACT(EPOCH ...), rounded to whole seconds
// (half up, as Kotlin roundToLong); nil over no rows.
func Seconds(value *float64) *int64 {
	if value == nil {
		return nil
	}
	rounded := int64(math.Floor(*value + 0.5))
	return &rounded
}

// columns finds the named columns of a result, which the Kotlin code reads by name: a query may select them in any
// order and next to others.
func columns(rows pgx.Rows, names ...string) ([]int, error) {
	if err := rows.Err(); err != nil {
		return nil, err
	}
	fields := rows.FieldDescriptions()
	at := make([]int, len(names))
	for i, name := range names {
		at[i] = -1
		for j, field := range fields {
			if field.Name == name {
				at[i] = j
				break
			}
		}
		if at[i] < 0 {
			return nil, fmt.Errorf("stats: the query has no %q column", name)
		}
	}
	return at, nil
}

// scan reads the columns found by columns into dest and skips the rest.
func scan(rows pgx.Rows, at []int, dest ...any) error {
	targets := make([]any, len(rows.FieldDescriptions()))
	for i, column := range at {
		targets[column] = dest[i]
	}
	return rows.Scan(targets...)
}
