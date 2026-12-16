package queue

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The sport figures of a statistics period (Kotlin SportStatistics and SportStatisticsRepository): eight aggregate
// queries in the caller's read-only transaction, no entries loaded. Entries of both kinds are read through
// entriesCTE, the one place that says which entries belong to a period and what their outcome is.

// maxStatsSections is the most popular sections an answer lists.
const maxStatsSections = 50

// entriesCTE is the entries of both kinds created in [@start, @end), with their queue as kind and their
// SportEntryOutcome as outcome. A free entry has no target start; its section is its lesson's.
const entriesCTE = `
	WITH entries AS (
		SELECT 'AUTO' AS kind, e.user_id, e.created_at, e.first_notified_at, e.satisfied_at,
			e.target_section_name AS section_name, e.target_starts_at,
			CASE WHEN e.is_cancelled THEN 'CANCELLED' ELSE e.status END AS outcome
		FROM sport_auto_sign_entries e
		WHERE e.created_at >= @start AND e.created_at < @end
		UNION ALL
		SELECT 'FREE', e.user_id, e.created_at, e.first_notified_at, e.satisfied_at,
			trim(l.section_name), CAST(NULL AS timestamptz),
			CASE WHEN e.is_cancelled THEN 'CANCELLED' ELSE e.status END
		FROM sport_free_sign_entries e JOIN sport_lessons l ON l.id = e.lesson_id
		WHERE e.created_at >= @start AND e.created_at < @end
	)`

func (s *service) stats(ctx context.Context, period stats.Period) (ports.SportStats, error) {
	q := s.db.Q(ctx)
	args := period.NamedArgs()

	// Outcomes by kind.
	outcomes := map[queueKind]map[wire.SportEntryOutcome]int64{kindAuto: {}, kindFree: {}}
	rows, err := q.Query(ctx, entriesCTE+` SELECT kind, outcome, COUNT(*) FROM entries GROUP BY kind, outcome`, args)
	if err != nil {
		return ports.SportStats{}, err
	}
	for rows.Next() {
		var kind, outcome string
		var n int64
		if err := rows.Scan(&kind, &outcome, &n); err != nil {
			rows.Close()
			return ports.SportStats{}, err
		}
		outcomes[queueKind(kind)][wire.SportEntryOutcome(outcome)] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ports.SportStats{}, err
	}

	// Entries created per Europe/Moscow day; days without entries have no row.
	perDay := map[queueKind][2][]stats.DayCount{}
	rows, err = q.Query(ctx, entriesCTE+`
		SELECT kind, CAST(created_at AT TIME ZONE @zone AS date) AS day, COUNT(*) AS created,
			COUNT(*) FILTER (WHERE outcome = 'SATISFIED') AS satisfied
		FROM entries GROUP BY 1, 2`, args)
	if err != nil {
		return ports.SportStats{}, err
	}
	for rows.Next() {
		var kind string
		var day time.Time
		var created, satisfied int64
		if err := rows.Scan(&kind, &day, &created, &satisfied); err != nil {
			rows.Close()
			return ports.SportStats{}, err
		}
		series := perDay[queueKind(kind)]
		d := jsonx.DateOf(day)
		series[0] = append(series[0], stats.DayCount{Day: d, Count: created})
		series[1] = append(series[1], stats.DayCount{Day: d, Count: satisfied})
		perDay[queueKind(kind)] = series
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ports.SportStats{}, err
	}

	// Entries of both kinds satisfied per day of the period, whenever they were created.
	signUpRows, err := stats.QueryDays(ctx, q, `
		SELECT CAST(satisfied_at AT TIME ZONE @zone AS date) AS day, COUNT(*) AS count
		FROM (
			SELECT satisfied_at FROM sport_auto_sign_entries WHERE satisfied_at >= @start AND satisfied_at < @end
			UNION ALL
			SELECT satisfied_at FROM sport_free_sign_entries WHERE satisfied_at >= @start AND satisfied_at < @end
		) satisfied
		GROUP BY 1`, period)
	if err != nil {
		return ports.SportStats{}, err
	}
	signUps, err := period.ZeroFilled(signUpRows)
	if err != nil {
		return ports.SportStats{}, err
	}

	// Wait times of satisfied entries per kind: auto-sign from the first notification, free-sign from the creation.
	waits := map[queueKind]ports.SportWaitTimes{}
	rows, err = q.Query(ctx, entriesCTE+`
		SELECT kind, COUNT(*) AS timed,
			percentile_cont(0.5) WITHIN GROUP (ORDER BY seconds) AS median,
			percentile_cont(0.9) WITHIN GROUP (ORDER BY seconds) AS p90
		FROM (
			SELECT kind,
				CAST(EXTRACT(EPOCH FROM satisfied_at - CASE WHEN kind = 'AUTO' THEN first_notified_at ELSE created_at END)
					AS double precision) AS seconds
			FROM entries WHERE outcome = 'SATISFIED'
		) waits
		WHERE seconds IS NOT NULL
		GROUP BY kind`, args)
	if err != nil {
		return ports.SportStats{}, err
	}
	for rows.Next() {
		var kind string
		var timed int64
		var median, p90 *float64
		if err := rows.Scan(&kind, &timed, &median, &p90); err != nil {
			rows.Close()
			return ports.SportStats{}, err
		}
		waits[queueKind(kind)] = ports.SportWaitTimes{Timed: timed, MedianSeconds: stats.Seconds(median),
			P90Seconds: stats.Seconds(p90)}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ports.SportStats{}, err
	}

	subs, err := s.subscriptionStats(ctx, period)
	if err != nil {
		return ports.SportStats{}, err
	}
	sections, err := s.sectionStats(ctx, period)
	if err != nil {
		return ports.SportStats{}, err
	}
	slots, err := s.slotStats(ctx, period)
	if err != nil {
		return ports.SportStats{}, err
	}

	autoDays, err := dailyEntries(period, perDay[kindAuto])
	if err != nil {
		return ports.SportStats{}, err
	}
	freeDays, err := dailyEntries(period, perDay[kindFree])
	if err != nil {
		return ports.SportStats{}, err
	}
	days := make([]ports.SportStatsDay, len(signUps))
	for i, su := range signUps {
		days[i] = ports.SportStatsDay{Day: su.Day, AutoSign: autoDays[i], FreeSign: freeDays[i], SignUps: su.Count}
	}
	return ports.SportStats{
		Days:          days,
		AutoSign:      entryStats(outcomes[kindAuto], waits[kindAuto]),
		FreeSign:      entryStats(outcomes[kindFree], waits[kindFree]),
		Subscriptions: subs,
		Sections:      sections,
		Slots:         slots,
	}, nil
}

// dailyEntries zero-fills the created and satisfied series of one kind.
func dailyEntries(period stats.Period, series [2][]stats.DayCount) ([]ports.SportDayEntries, error) {
	created, err := period.ZeroFilled(series[0])
	if err != nil {
		return nil, err
	}
	satisfied, err := period.ZeroFilled(series[1])
	if err != nil {
		return nil, err
	}
	out := make([]ports.SportDayEntries, len(created))
	for i := range created {
		out[i] = ports.SportDayEntries{Created: created[i].Count, Satisfied: satisfied[i].Count}
	}
	return out, nil
}

// entryStats has every outcome; a kind without satisfied timed entries has zero waits.
func entryStats(byOutcome map[wire.SportEntryOutcome]int64, waits ports.SportWaitTimes) ports.SportEntryStats {
	out := ports.SportEntryStats{Outcomes: map[wire.SportEntryOutcome]int64{}, Waits: waits}
	for _, name := range wire.SportEntryOutcome("").EnumValues() {
		n := byOutcome[wire.SportEntryOutcome(name)]
		out.Outcomes[wire.SportEntryOutcome(name)] = n
		out.Created += n
	}
	return out
}

func (s *service) subscriptionStats(ctx context.Context, period stats.Period) (ports.SportSubscriptionStats, error) {
	q := s.db.Q(ctx)
	out := ports.SportSubscriptionStats{
		Stopped:     map[wire.SportSectionStopReason]int64{},
		Occurrences: map[wire.SportSectionOccurrenceState]int64{},
	}
	for _, r := range wire.SportSectionStopReason("").EnumValues() {
		out.Stopped[wire.SportSectionStopReason(r)] = 0
	}
	for _, st := range wire.SportSectionOccurrenceState("").EnumValues() {
		out.Occurrences[wire.SportSectionOccurrenceState(st)] = 0
	}
	// Every section subscription by status and stop reason, with those created in the period.
	rows, err := q.Query(ctx, `
		SELECT status, stop_reason, COUNT(*) AS total,
			COUNT(*) FILTER (WHERE created_at >= @start AND created_at < @end) AS created
		FROM sport_slot_subscriptions
		GROUP BY status, stop_reason`, period.NamedArgs())
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var status string
		var reason *string
		var total, created int64
		if err := rows.Scan(&status, &reason, &total, &created); err != nil {
			rows.Close()
			return out, err
		}
		out.Created += created
		switch {
		case subscriptionStatus(status) == subscriptionActive:
			out.Active += total
		case subscriptionStatus(status) == subscriptionStopped && reason != nil:
			if _, ok := out.Stopped[wire.SportSectionStopReason(*reason)]; ok {
				out.Stopped[wire.SportSectionStopReason(*reason)] += total
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	// Section occurrences starting in the period, by state.
	rows, err = q.Query(ctx, `
		SELECT state, COUNT(*) AS count FROM sport_slot_occurrences
		WHERE starts_at >= @start AND starts_at < @end
		GROUP BY state`, period.NamedArgs())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var n int64
		if err := rows.Scan(&state, &n); err != nil {
			return out, err
		}
		out.Occurrences[wire.SportSectionOccurrenceState(state)] = n
	}
	return out, rows.Err()
}

// sectionStats are the sections by entries of both kinds, most first, at most maxStatsSections: an auto entry under
// the section it targets, a free entry under its lesson's. Ties go by name.
func (s *service) sectionStats(ctx context.Context, period stats.Period) ([]ports.SportSectionStats, error) {
	args := period.NamedArgs()
	args["limit"] = maxStatsSections
	rows, err := s.db.Q(ctx).Query(ctx, entriesCTE+`
		SELECT section_name,
			COUNT(*) FILTER (WHERE kind = 'AUTO') AS auto_sign,
			COUNT(*) FILTER (WHERE kind = 'FREE') AS free_sign,
			COUNT(*) FILTER (WHERE outcome = 'SATISFIED') AS satisfied,
			percentile_cont(0.5) WITHIN GROUP (ORDER BY CAST(EXTRACT(EPOCH FROM satisfied_at - created_at) AS double precision))
				FILTER (WHERE outcome = 'SATISFIED') AS median_wait
		FROM entries
		GROUP BY section_name
		ORDER BY COUNT(*) DESC, section_name
		LIMIT @limit`, args)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ports.SportSectionStats{}
	for rows.Next() {
		var r ports.SportSectionStats
		var median *float64
		if err := rows.Scan(&r.SectionName, &r.AutoSignEntries, &r.FreeSignEntries, &r.Satisfied, &median); err != nil {
			return nil, err
		}
		r.MedianWaitSeconds = stats.Seconds(median)
		out = append(out, r)
	}
	return out, rows.Err()
}

// slotStats are the auto entries by the Europe/Moscow weekday and start minute of the lesson they target; only slots
// with an entry.
func (s *service) slotStats(ctx context.Context, period stats.Period) ([]ports.SportSlotStats, error) {
	rows, err := s.db.Q(ctx).Query(ctx, entriesCTE+`
		SELECT CAST(EXTRACT(ISODOW FROM target_starts_at AT TIME ZONE @zone) AS int) AS weekday,
			CAST(date_trunc('minute', target_starts_at AT TIME ZONE @zone) AS time) AS time_start,
			COUNT(*) AS entries, COUNT(*) FILTER (WHERE outcome = 'SATISFIED') AS satisfied
		FROM entries WHERE kind = 'AUTO'
		GROUP BY 1, 2 ORDER BY 1, 2`, period.NamedArgs())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ports.SportSlotStats{}
	for rows.Next() {
		var isoDay int
		var start pgtype.Time
		var r ports.SportSlotStats
		if err := rows.Scan(&isoDay, &start, &r.Entries, &r.Satisfied); err != nil {
			return nil, err
		}
		r.Weekday = time.Weekday(isoDay % 7)
		r.TimeStart = localTimeOf(start)
		out = append(out, r)
	}
	return out, rows.Err()
}

// Usage sources: what was created in the period and by whom.

type usageSource struct {
	stats.OwnActions
	s       *service
	feature string
	sql     string
}

func (u usageSource) Feature() string { return u.feature }

func (u usageSource) Usage(ctx context.Context, period stats.Period) (stats.FeatureUsage, error) {
	return stats.QueryUsage(ctx, u.s.db.Q(ctx), u.sql, period)
}

func (s *service) usageSources() []stats.UsageSource {
	return []stats.UsageSource{
		// SPORT_AUTO_SIGN: auto-sign entries created.
		usageSource{s: s, feature: "SPORT_AUTO_SIGN", sql: `SELECT user_id, COUNT(*) AS events FROM sport_auto_sign_entries
			WHERE created_at >= @start AND created_at < @end GROUP BY user_id`},
		// SPORT_FREE_SIGN: free-sign (queue) entries created.
		usageSource{s: s, feature: "SPORT_FREE_SIGN", sql: `SELECT user_id, COUNT(*) AS events FROM sport_free_sign_entries
			WHERE created_at >= @start AND created_at < @end GROUP BY user_id`},
		// SPORT_SECTIONS: section subscriptions created.
		usageSource{s: s, feature: "SPORT_SECTIONS", sql: `SELECT user_id, COUNT(*) AS events FROM sport_slot_subscriptions
			WHERE created_at >= @start AND created_at < @end GROUP BY user_id`},
	}
}

// admin is ports.SportQueueAdmin over the service.
type admin struct{ s *service }

func (a admin) Stats(ctx context.Context, period stats.Period) (ports.SportStats, error) {
	return a.s.stats(ctx, period)
}

func (a admin) CountActiveAuto(ctx context.Context) (int64, error) {
	return a.s.st.countActiveAuto(ctx)
}

func (a admin) CountActiveFree(ctx context.Context) (int64, error) {
	return a.s.st.countActiveFree(ctx)
}

func (a admin) AutoSignLimit(ctx context.Context) (ports.AutoSignLimit, error) {
	return a.s.autoSignLimit(ctx)
}

func (a admin) StoreAutoSignLimit(ctx context.Context, limit int, actorID uuid.UUID, at time.Time) error {
	return a.s.storeAutoSignLimit(ctx, limit, actorID, at)
}

// localTimeOf is a PostgreSQL time as the LocalTime JDBC reads.
func localTimeOf(t pgtype.Time) jsonx.LocalTime {
	us := t.Microseconds
	return jsonx.LocalTime{Hour: int(us / 3_600_000_000), Minute: int(us / 60_000_000 % 60), Second: int(us / 1_000_000 % 60),
		Nano: int(us%1_000_000) * 1000}
}
