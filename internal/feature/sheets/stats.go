package sheets

import (
	"context"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// maxErrors is how many of the most frequent failure codes the statistics list.
const maxErrors = 10

// statistics is ports.SheetRuleStatistics: three queries in one read transaction, no sheet id or rule loaded.
type statistics struct {
	st          *store
	clock       clock.Clock
	enabled     bool
	dailyBudget int
}

func (s statistics) Stats(ctx context.Context) (ports.SheetRuleStats, error) {
	out := ports.SheetRuleStats{
		Enabled:     s.enabled,
		Statuses:    map[wire.SheetRuleStatus]int64{},
		Errors:      []ports.SheetRuleErrorCount{},
		DailyBudget: s.dailyBudget,
	}
	for _, status := range (wire.SheetRuleStatus("")).EnumValues() {
		out.Statuses[wire.SheetRuleStatus(status)] = 0
	}
	err := s.st.db.InReadTx(ctx, func(ctx context.Context) error {
		q := s.st.db.Q(ctx)
		rows, err := q.Query(ctx, `SELECT status, COUNT(*), SUM(attempts), MAX(analyzed_at) FROM sheet_rules GROUP BY status`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var status wire.SheetRuleStatus
			var sheets, attempts int64
			var last *time.Time
			if err := rows.Scan(&status, &sheets, &attempts, &last); err != nil {
				return err
			}
			out.Statuses[status] = sheets
			out.Attempts += attempts
			if last != nil && (out.LastAnalyzedAt == nil || last.After(*out.LastAnalyzedAt)) {
				out.LastAnalyzedAt = last
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = q.Query(ctx, `SELECT last_error, COUNT(*) AS sheets FROM sheet_rules
			WHERE status = 'FAILED' AND last_error IS NOT NULL
			GROUP BY last_error ORDER BY sheets DESC, last_error LIMIT $1`, maxErrors)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e ports.SheetRuleErrorCount
			if err := rows.Scan(&e.Error, &e.Sheets); err != nil {
				return err
			}
			out.Errors = append(out.Errors, e)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		var day *time.Time
		var used int
		if err := q.QueryRow(ctx, `SELECT running_since, budget_day, budget_used FROM sheet_rule_state WHERE id = 1`).
			Scan(&out.RunningSince, &day, &used); err != nil {
			return err
		}
		out.BudgetDay = jsonx.DateOf(s.clock.Now().In(clock.Moscow))
		if day != nil && jsonx.DateOf(*day) == out.BudgetDay {
			out.BudgetUsed = used
		}
		return nil
	})
	return out, err
}
