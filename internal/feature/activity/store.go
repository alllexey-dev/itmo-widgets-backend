package activity

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// store is the SQL of stats_user_active_weeks and stats_people_daily.
type store struct {
	db *db.DB
}

// recordWeek records that userID was active in the week of Monday w; true when the row is new.
func (s *store) recordWeek(ctx context.Context, userID uuid.UUID, w jsonx.LocalDate) (bool, error) {
	tag, err := s.db.Q(ctx).Exec(ctx,
		`INSERT INTO stats_user_active_weeks (user_id, week_start) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		userID, dateValue(w))
	return tag.RowsAffected() == 1, err
}

// usersIn are the accounts already recorded for the week of Monday w.
func (s *store) usersIn(ctx context.Context, w jsonx.LocalDate) ([]uuid.UUID, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT user_id FROM stats_user_active_weeks WHERE week_start = $1`, dateValue(w))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// firstWeek is the first week any existing account has a row for: when the collection started, as far as the rows
// tell; false without rows.
func (s *store) firstWeek(ctx context.Context) (jsonx.LocalDate, bool, error) {
	var first *time.Time
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT min(week_start) FROM stats_user_active_weeks`).Scan(&first); err != nil || first == nil {
		return jsonx.LocalDate{}, false, err
	}
	return dateOfColumn(*first), true, nil
}

// cohortWeek is how many accounts of the cohort week have an activity row for a week.
type cohortWeek struct {
	cohort, week jsonx.LocalDate
}

// countByCohort is, for accounts mapped to the Monday of their registration week, how many of each cohort have a row
// for each week from their cohort week on. Weeks without a row of the cohort are left out.
func (s *store) countByCohort(ctx context.Context, cohorts map[uuid.UUID]jsonx.LocalDate) (map[cohortWeek]int64, error) {
	out := map[cohortWeek]int64{}
	if len(cohorts) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, 0, len(cohorts))
	weeks := make([]time.Time, 0, len(cohorts))
	for id, w := range cohorts {
		ids = append(ids, id)
		weeks = append(weeks, dateValue(w))
	}
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT c.cohort, w.week_start, count(*) AS users
		FROM unnest(CAST($1 AS uuid[]), CAST($2 AS date[])) AS c (user_id, cohort)
		JOIN stats_user_active_weeks w ON w.user_id = c.user_id AND w.week_start >= c.cohort
		GROUP BY 1, 2`, ids, weeks)
	if err != nil {
		return nil, err
	}
	var cohort, w time.Time
	var users int64
	_, err = pgx.ForEachRow(rows, []any{&cohort, &w, &users}, func() error {
		out[cohortWeek{dateOfColumn(cohort), dateOfColumn(w)}] = users
		return nil
	})
	return out, err
}

// insertDay writes the row of d unless it exists: the first count of a day stays. True when the row is new.
func (s *store) insertDay(ctx context.Context, d jsonx.LocalDate, active ports.ActivePeople) (bool, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `
		INSERT INTO stats_people_daily (day, active_1d, active_7d, active_30d) VALUES ($1, $2, $3, $4)
		ON CONFLICT (day) DO NOTHING`,
		dateValue(d), active.Active1d, active.Active7d, active.Active30d)
	return tag.RowsAffected() == 1, err
}

// daysSince are the rows from from on, oldest first.
func (s *store) daysSince(ctx context.Context, from jsonx.LocalDate) ([]ports.PeopleDay, error) {
	rows, err := s.db.Q(ctx).Query(ctx,
		`SELECT day, active_1d, active_7d, active_30d FROM stats_people_daily WHERE day >= $1 ORDER BY day`, dateValue(from))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.PeopleDay, error) {
		var d time.Time
		var p ports.PeopleDay
		err := row.Scan(&d, &p.Active.Active1d, &p.Active.Active7d, &p.Active.Active30d)
		p.Day = dateOfColumn(d)
		return p, err
	})
}
