package moderation

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The moderation figures of a statistics period (Kotlin ModerationStatistics and ModerationStatisticsRepository):
// aggregate queries in plain SQL, counts only, never rows of users. Cases belong to a period by their opening,
// decisions and reports by their creation.

// moderationStats runs the five queries in the read transaction of ctx or its own.
func (s *service) moderationStats(ctx context.Context, period stats.Period) (ports.ModerationStats, error) {
	var out ports.ModerationStats
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		days, err := casesPerDay(ctx, q, period)
		if err != nil {
			return err
		}
		periodDays := period.Days()
		if len(days) != len(periodDays) {
			return errors.New("moderation: the case series must have every day of the period")
		}
		for i := range days {
			if days[i].Day != periodDays[i] {
				return errors.New("moderation: the case series must have every day of the period")
			}
		}
		reportDays, err := stats.QueryDays(ctx, q, `
			SELECT CAST(created_at AT TIME ZONE @zone AS date) AS day, COUNT(*) AS count FROM moderation_reports
			WHERE created_at >= @start AND created_at < @end
			GROUP BY 1`, period)
		if err != nil {
			return err
		}
		reports, err := period.ZeroFilled(reportDays)
		if err != nil {
			return err
		}
		for i := range days {
			days[i].Reports = reports[i].Count
		}
		out.Days = days
		if out.Cases, err = caseStats(ctx, q, period); err != nil {
			return err
		}
		if out.Decisions, err = decisionCounts(ctx, q, period); err != nil {
			return err
		}
		out.Reports, err = reportStats(ctx, q, period)
		return err
	})
	return out, err
}

// casesFirstClosed are the cases with closed_at, when each was closed first: a HIDE or RESTORE appended to a resolved
// case moves its resolved_at, and that must neither reopen the days before it nor count as the time to a decision.
const casesFirstClosed = `cases AS (
			SELECT c.target_type, c.reason, c.status, c.opened_at, CASE WHEN c.resolved_at IS NOT NULL THEN
				LEAST(c.resolved_at, (SELECT MIN(d.prior_case_resolved_at) FROM moderation_decisions d WHERE d.case_id = c.id))
				END AS closed_at
			FROM moderation_cases c
		)`

// casesPerDay is every day of the period, oldest first: cases opened on it, resolved and withdrawn on it, and the
// backlog at its end. The backlog is the cases open before the period plus a running sum of the days' changes, so
// the whole series is one query.
func casesPerDay(ctx context.Context, q db.Querier, period stats.Period) ([]ports.ModerationStatsDay, error) {
	rows, err := q.Query(ctx, `
		WITH `+casesFirstClosed+`,
		days AS (
			SELECT CAST(d AS date) AS day
			FROM generate_series(CAST(@from AS timestamp), CAST(@to AS timestamp), interval '1 day') d
		),
		opened AS (
			SELECT CAST(opened_at AT TIME ZONE @zone AS date) AS day, COUNT(*) AS opened FROM cases
			WHERE opened_at >= @start AND opened_at < @end
			GROUP BY 1
		),
		closed AS (
			SELECT CAST(closed_at AT TIME ZONE @zone AS date) AS day,
				COUNT(*) FILTER (WHERE status = 'RESOLVED') AS resolved,
				COUNT(*) FILTER (WHERE status = 'WITHDRAWN') AS withdrawn
			FROM cases
			WHERE closed_at >= @start AND closed_at < @end
			GROUP BY 1
		),
		open_before AS (
			SELECT COUNT(*) AS backlog FROM cases
			WHERE opened_at < @start AND (closed_at IS NULL OR closed_at >= @start)
		)
		SELECT d.day, COALESCE(o.opened, 0) AS opened, COALESCE(c.resolved, 0) AS resolved,
			COALESCE(c.withdrawn, 0) AS withdrawn,
			CAST((SELECT backlog FROM open_before)
				+ SUM(COALESCE(o.opened, 0) - COALESCE(c.resolved, 0) - COALESCE(c.withdrawn, 0)) OVER (ORDER BY d.day)
				AS bigint) AS backlog
		FROM days d
		LEFT JOIN opened o ON o.day = d.day
		LEFT JOIN closed c ON c.day = d.day
		ORDER BY d.day`, period.NamedArgs())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.ModerationStatsDay, error) {
		var d ports.ModerationStatsDay
		var day time.Time
		err := row.Scan(&day, &d.CasesOpened, &d.CasesResolved, &d.CasesWithdrawn, &d.Backlog)
		d.Day = jsonx.DateOf(day)
		return d, err
	})
}

// caseStats are the cases opened in the period by target type and reason, how they ended and how long the resolved
// ones took.
func caseStats(ctx context.Context, q db.Querier, period stats.Period) ([]ports.ModerationCaseStats, error) {
	rows, err := q.Query(ctx, `
		WITH `+casesFirstClosed+`
		SELECT target_type, reason, COUNT(*) AS opened,
			COUNT(*) FILTER (WHERE status = 'RESOLVED') AS resolved,
			COUNT(*) FILTER (WHERE status = 'WITHDRAWN') AS withdrawn,
			percentile_cont(0.5) WITHIN GROUP (ORDER BY CAST(EXTRACT(EPOCH FROM closed_at - opened_at) AS double precision))
				FILTER (WHERE status = 'RESOLVED') AS median,
			MAX(CAST(EXTRACT(EPOCH FROM closed_at - opened_at) AS double precision)) FILTER (WHERE status = 'RESOLVED') AS longest
		FROM cases
		WHERE opened_at >= @start AND opened_at < @end
		GROUP BY target_type, reason
		ORDER BY target_type, reason`, period.NamedArgs())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.ModerationCaseStats, error) {
		var c ports.ModerationCaseStats
		var median, longest *float64
		err := row.Scan(&c.TargetType, &c.Reason, &c.Opened, &c.Resolved, &c.Withdrawn, &median, &longest)
		c.MedianSecondsToDecision, c.MaxSecondsToDecision = stats.Seconds(median), stats.Seconds(longest)
		return c, err
	})
}

// decisionCounts are the decisions made in the period and not reverted, by the target type of their case, action
// and actor.
func decisionCounts(ctx context.Context, q db.Querier, period stats.Period) ([]ports.ModerationDecisionCount, error) {
	rows, err := q.Query(ctx, `
		SELECT c.target_type, d.action, d.actor, COUNT(*) AS count
		FROM moderation_decisions d JOIN moderation_cases c ON c.id = d.case_id
		WHERE d.created_at >= @start AND d.created_at < @end AND `+decisionNotReverted+`
		GROUP BY 1, 2, 3
		ORDER BY 1, 2, 3`, period.NamedArgs())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.ModerationDecisionCount, error) {
		var d ports.ModerationDecisionCount
		err := row.Scan(&d.TargetType, &d.Action, &d.Actor, &d.Count)
		return d, err
	})
}

// reportStats are the reports created in the period by target type and reason, with those dismissed now.
func reportStats(ctx context.Context, q db.Querier, period stats.Period) ([]ports.ModerationReportStats, error) {
	rows, err := q.Query(ctx, `
		SELECT target_type, reason, COUNT(*) AS total, COUNT(*) FILTER (WHERE dismissed_at IS NOT NULL) AS dismissed
		FROM moderation_reports
		WHERE created_at >= @start AND created_at < @end
		GROUP BY target_type, reason
		ORDER BY target_type, reason`, period.NamedArgs())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.ModerationReportStats, error) {
		var r ports.ModerationReportStats
		err := row.Scan(&r.TargetType, &r.Reason, &r.Total, &r.Dismissed)
		return r, err
	})
}

// reportUsage is REPORTS, the moderation row of the feature-use statistics: reports created in the period and their
// reporters.
type reportUsage struct {
	stats.OwnActions
	db *db.DB
}

func (reportUsage) Feature() string { return "REPORTS" }

func (u reportUsage) Usage(ctx context.Context, period stats.Period) (stats.FeatureUsage, error) {
	return stats.QueryUsage(ctx, u.db.Q(ctx), `SELECT reporter_id AS user_id, COUNT(*) AS events FROM moderation_reports
		WHERE created_at >= @start AND created_at < @end GROUP BY reporter_id`, period)
}

// readsPort is ports.ModerationReads.
type readsPort struct{ s *service }

func (p readsPort) Stats(ctx context.Context, period stats.Period) (ports.ModerationStats, error) {
	return p.s.moderationStats(ctx, period)
}

func (p readsPort) CountCasesByStatus(ctx context.Context, status wire.ModerationCaseStatus) (int64, error) {
	return p.s.store.countCasesByStatus(ctx, status)
}

func (p readsPort) CountActiveRestrictionsByUsers(ctx context.Context, userIDs []uuid.UUID,
	now time.Time) ([]ports.UserCountRow, error) {
	if len(userIDs) == 0 {
		return []ports.UserCountRow{}, nil
	}
	return p.s.store.countActiveRestrictions(ctx, userIDs, now)
}

func (p readsPort) RestrictedUserIDs(ctx context.Context, now time.Time) ([]uuid.UUID, error) {
	return p.s.store.restrictedUserIDs(ctx, now)
}

func (p readsPort) RestrictionRows(ctx context.Context, isu *int, activeOnly bool, now time.Time, page, size int,
	pattern *string, isuPrefix string) ([]ports.AdminRestrictionRow, int64, error) {
	return p.s.store.restrictionRows(ctx, isu, activeOnly, now, page, size, pattern, isuPrefix)
}

// casesPort is ports.ModerationCases.
type casesPort struct{ s *service }

func (p casesPort) Lock(ctx context.Context, targetType wire.ModerationTargetType) error {
	return p.s.store.lockType(ctx, targetType)
}

func (p casesPort) OpenCase(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID,
	reason wire.ModerationCaseReason) (uuid.UUID, error) {
	return p.s.openCase(ctx, targetType, targetID, reason)
}

func (p casesPort) ApproveByPolicy(ctx context.Context, targetType wire.ModerationTargetType,
	targetID uuid.UUID) (ports.ModerationDecision, error) {
	return p.s.approveByPolicy(ctx, targetType, targetID)
}

func (p casesPort) ApproveOpenByPolicy(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID,
	note string) (bool, error) {
	return p.s.approveOpenByPolicy(ctx, targetType, targetID, note)
}

func (p casesPort) Withdraw(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID,
	by *ports.ModerationDecision) error {
	return p.s.withdraw(ctx, targetType, targetID, by)
}

func (p casesPort) DecidableCases(ctx context.Context, targetType wire.ModerationTargetType,
	targetIDs []uuid.UUID) (map[uuid.UUID]uuid.UUID, error) {
	return p.s.store.decidableCases(ctx, targetType, targetIDs)
}
