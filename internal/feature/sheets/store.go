package sheets

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The work lease of the analysis job on the only sheet_rule_state row. A run renews it before each sheet; another
// instance takes it over only once it has expired. A row that a Kotlin process claimed carries no holder: it is free
// once its running_since is older than leaseTTL, the Kotlin stale rule. Longer than one sheet's fingerprint and
// analysis together.
const leaseTTL = 30 * time.Minute

// row is a row of sheet_rules. Rule is the stored rule as JSON text; Fingerprint, Model and AnalyzedAt belong to the
// stored verdict (a rule, or none for INSUFFICIENT).
type row struct {
	SheetID     string
	Status      wire.SheetRuleStatus
	Rule        *string
	Fingerprint *string
	Model       *string
	Attempts    int
	LastError   *string
	RequestedAt *time.Time
	CheckedAt   *time.Time
	AnalyzedAt  *time.Time
	UpdatedAt   time.Time
}

// isDue: a request queues this sheet again when its verdict was checked before staleBefore or its failure is older
// than that; requeue applies the same rule atomically.
func (r *row) isDue(staleBefore time.Time) bool {
	switch r.Status {
	case wire.SheetRuleStatusReady, wire.SheetRuleStatusInsufficient:
		return r.CheckedAt != nil && r.CheckedAt.Before(staleBefore)
	case wire.SheetRuleStatusFailed:
		return r.UpdatedAt.Before(staleBefore)
	}
	return false
}

// store is the SQL of sheet_rules and sheet_rule_state. Every write touches only its own columns and checks the status
// it expects, so a request and the job never overwrite each other. Each method commits on its own; the job calls the
// analyzer outside any transaction.
type store struct {
	db    *db.DB
	model string
	// maxAttempts fails a sheet for good at that many failed attempts; dailyBudget counts analyses per Moscow day.
	maxAttempts int
	dailyBudget int
}

const rowColumns = `sheet_id, status, rule::text, fingerprint, model, attempts, last_error, requested_at, checked_at,
	analyzed_at, updated_at`

func scanRow(r pgx.Row) (*row, error) {
	var x row
	err := r.Scan(&x.SheetID, &x.Status, &x.Rule, &x.Fingerprint, &x.Model, &x.Attempts, &x.LastError, &x.RequestedAt,
		&x.CheckedAt, &x.AnalyzedAt, &x.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &x, nil
}

func (s *store) exec(ctx context.Context, sql string, args ...any) (int64, error) {
	var n int64
	err := s.db.InNewTx(ctx, func(ctx context.Context) error {
		tag, err := s.db.Q(ctx).Exec(ctx, sql, args...)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

func (s *store) find(ctx context.Context, sheetID string) (*row, error) {
	var out *row
	err := s.db.InNewReadTx(ctx, func(ctx context.Context) error {
		var err error
		out, err = scanRow(s.db.Q(ctx).QueryRow(ctx, `SELECT `+rowColumns+` FROM sheet_rules WHERE sheet_id = $1`, sheetID))
		return err
	})
	return out, err
}

// request queues sheetID when it has no row or its row is due; true when it was queued.
func (s *store) request(ctx context.Context, sheetID string, now, staleBefore time.Time) (bool, error) {
	var queued bool
	err := s.db.InNewTx(ctx, func(ctx context.Context) error {
		tag, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO sheet_rules (sheet_id, status, requested_at, updated_at)
			VALUES ($1, 'PENDING', $2, $2) ON CONFLICT (sheet_id) DO NOTHING`, sheetID, now)
		if err != nil || tag.RowsAffected() == 1 {
			queued = err == nil
			return err
		}
		// A verdict checked before staleBefore or a failure older than it is asked again; a failure with fresh attempts.
		tag, err = s.db.Q(ctx).Exec(ctx, `UPDATE sheet_rules
			SET status = 'PENDING', requested_at = $3, last_error = NULL, updated_at = $3,
			    attempts = CASE WHEN status = 'FAILED' THEN 0 ELSE attempts END
			WHERE sheet_id = $1
			  AND ((status IN ('READY', 'INSUFFICIENT') AND checked_at < $2)
			      OR (status = 'FAILED' AND updated_at < $2))`, sheetID, staleBefore, now)
		queued = tag.RowsAffected() == 1
		return err
	})
	return queued, err
}

// claim takes the lease for holder when it is free or expired; exactly one caller wins. The RUNNING rows a run left
// behind wait again: only the lease holder marks rows RUNNING, so a taken lease means their run is gone.
func (s *store) claim(ctx context.Context, holder string, now time.Time) (bool, error) {
	var ok bool
	err := s.db.InNewTx(ctx, func(ctx context.Context) error {
		tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE sheet_rule_state
			SET running_since = $2, lease_holder = $1, lease_expires_at = $3
			WHERE id = 1 AND (
				(lease_holder IS NULL AND (running_since IS NULL OR running_since < $4))
				OR (lease_holder IS NOT NULL AND (lease_expires_at IS NULL OR lease_expires_at < $2)))`,
			holder, now, now.Add(leaseTTL), now.Add(-leaseTTL))
		if err != nil || tag.RowsAffected() != 1 {
			return err
		}
		ok = true
		_, err = s.db.Q(ctx).Exec(ctx, `UPDATE sheet_rules SET status = 'PENDING', updated_at = $1 WHERE status = 'RUNNING'`, now)
		return err
	})
	return ok, err
}

// renew extends holder's lease in the caller's tx; false when it is lost.
func (s *store) renew(ctx context.Context, holder string, now time.Time) (bool, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE sheet_rule_state SET running_since = $2, lease_expires_at = $3
		WHERE id = 1 AND lease_holder = $1 AND lease_expires_at >= $2`, holder, now, now.Add(leaseTTL))
	return tag.RowsAffected() == 1, err
}

// release gives the lease up if holder still holds it.
func (s *store) release(ctx context.Context, holder string) error {
	_, err := s.exec(ctx, `UPDATE sheet_rule_state SET running_since = NULL, lease_holder = NULL, lease_expires_at = NULL
		WHERE id = 1 AND lease_holder = $1`, holder)
	return err
}

// next is the oldest request the run has not tried yet: an attempt sets checked_at to its time.
func (s *store) next(ctx context.Context, runStartedAt time.Time) (*row, error) {
	var out *row
	err := s.db.InNewReadTx(ctx, func(ctx context.Context) error {
		var err error
		out, err = scanRow(s.db.Q(ctx).QueryRow(ctx, `SELECT `+rowColumns+` FROM sheet_rules
			WHERE status = 'PENDING' AND (checked_at IS NULL OR checked_at < $1)
			ORDER BY requested_at, sheet_id LIMIT 1`, runStartedAt))
		return err
	})
	return out, err
}

// markRunning in the caller's tx.
func (s *store) markRunning(ctx context.Context, sheetID string, now time.Time) (bool, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE sheet_rules SET status = 'RUNNING', updated_at = $2
		WHERE sheet_id = $1 AND status = 'PENDING'`, sheetID, now)
	return tag.RowsAffected() == 1, err
}

// budgetDay is the Moscow day of now, as a date parameter.
func budgetDay(now time.Time) time.Time { return jsonx.DateOf(now.In(clock.Moscow)).In(time.UTC) }

func (s *store) hasBudget(ctx context.Context, now time.Time) (bool, error) {
	var ok bool
	err := s.db.InNewReadTx(ctx, func(ctx context.Context) error {
		return s.db.Q(ctx).QueryRow(ctx, `SELECT budget_day IS DISTINCT FROM $1 OR budget_used < $2
			FROM sheet_rule_state WHERE id = 1`, budgetDay(now), s.dailyBudget).Scan(&ok)
	})
	return ok, err
}

// takeBudget takes one analysis of the day's budget in the caller's tx; a new day starts over at one. False when the
// budget is spent.
func (s *store) takeBudget(ctx context.Context, now time.Time) (bool, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE sheet_rule_state
		SET budget_used = CASE WHEN budget_day = $1 THEN budget_used + 1 ELSE 1 END, budget_day = $1
		WHERE id = 1 AND (budget_day IS DISTINCT FROM $1 OR budget_used < $2)`, budgetDay(now), s.dailyBudget)
	return tag.RowsAffected() == 1, err
}

// confirm: the structure did not change, so the stored verdict stands and counts as checked now.
func (s *store) confirm(ctx context.Context, sheetID string, now time.Time) error {
	_, err := s.exec(ctx, `UPDATE sheet_rules
		SET status = CASE WHEN rule IS NULL THEN 'INSUFFICIENT' ELSE 'READY' END,
		    last_error = CASE WHEN rule IS NULL THEN 'insufficient' END,
		    checked_at = $2, attempts = 0, updated_at = $2
		WHERE sheet_id = $1 AND status = 'RUNNING' AND fingerprint IS NOT NULL`, sheetID, now)
	return err
}

// restore: a check of a stored verdict failed for a passing reason; the verdict stays, still stale, and a rule notes
// the reason.
func (s *store) restore(ctx context.Context, sheetID, code string, now time.Time) error {
	_, err := s.exec(ctx, `UPDATE sheet_rules
		SET status = CASE WHEN rule IS NULL THEN 'INSUFFICIENT' ELSE 'READY' END,
		    last_error = CASE WHEN rule IS NULL THEN 'insufficient' ELSE $2 END, updated_at = $3
		WHERE sheet_id = $1 AND status = 'RUNNING' AND fingerprint IS NOT NULL`, sheetID, code, now)
	return err
}

// clearVerdict: the structure changed, so the old verdict no longer applies, even if the new analysis fails.
func (s *store) clearVerdict(ctx context.Context, sheetID string, now time.Time) error {
	_, err := s.exec(ctx, `UPDATE sheet_rules SET rule = NULL, fingerprint = NULL, model = NULL, analyzed_at = NULL,
		updated_at = $2 WHERE sheet_id = $1 AND status = 'RUNNING'`, sheetID, now)
	return err
}

func (s *store) recordReady(ctx context.Context, sheetID, rule, fingerprint string, now time.Time) error {
	_, err := s.exec(ctx, `UPDATE sheet_rules
		SET status = 'READY', rule = CAST($2 AS jsonb), fingerprint = $3, model = $4, analyzed_at = $5,
		    checked_at = $5, attempts = 0, last_error = NULL, updated_at = $5
		WHERE sheet_id = $1 AND status = 'RUNNING'`, sheetID, rule, fingerprint, s.model, now)
	return err
}

func (s *store) recordInsufficient(ctx context.Context, sheetID, fingerprint string, now time.Time) error {
	_, err := s.exec(ctx, `UPDATE sheet_rules
		SET status = 'INSUFFICIENT', rule = NULL, fingerprint = $2, model = $3, analyzed_at = $4,
		    checked_at = $4, attempts = 0, last_error = 'insufficient', updated_at = $4
		WHERE sheet_id = $1 AND status = 'RUNNING'`, sheetID, fingerprint, s.model, now)
	return err
}

// recordAttempt: a failed attempt; the row waits for another one, or fails for good at maxAttempts. It has no verdict.
func (s *store) recordAttempt(ctx context.Context, sheetID, code string, now time.Time) error {
	_, err := s.exec(ctx, `UPDATE sheet_rules
		SET status = CASE WHEN attempts + 1 >= $3 THEN 'FAILED' ELSE 'PENDING' END,
		    attempts = attempts + 1, last_error = $2, rule = NULL, fingerprint = NULL, model = NULL,
		    analyzed_at = NULL, checked_at = $4, updated_at = $4
		WHERE sheet_id = $1 AND status = 'RUNNING'`, sheetID, code, s.maxAttempts, now)
	return err
}

// recordFailed: a failure no retry fixes now (the sheet is closed, gone or too large); the verdict goes too.
func (s *store) recordFailed(ctx context.Context, sheetID, code string, now time.Time) error {
	_, err := s.exec(ctx, `UPDATE sheet_rules
		SET status = 'FAILED', attempts = attempts + 1, last_error = $2, rule = NULL, fingerprint = NULL, model = NULL,
		    analyzed_at = NULL, checked_at = $3, updated_at = $3
		WHERE sheet_id = $1 AND status = 'RUNNING'`, sheetID, code, now)
	return err
}

// deferRow: the analyzer could not take the row now (busy, unavailable, no budget); it waits without spending an
// attempt.
func (s *store) deferRow(ctx context.Context, sheetID, code string, now time.Time) error {
	_, err := s.exec(ctx, `UPDATE sheet_rules SET status = 'PENDING', last_error = $2, updated_at = $3
		WHERE sheet_id = $1 AND status = 'RUNNING'`, sheetID, code, now)
	return err
}

func (s *store) deferAllPending(ctx context.Context, code string, now time.Time) error {
	_, err := s.exec(ctx, `UPDATE sheet_rules SET last_error = $1, updated_at = $2
		WHERE status = 'PENDING' AND last_error IS DISTINCT FROM $1`, code, now)
	return err
}

// hasWork: some sheet waits, or a run that is gone left one RUNNING (claim puts it back).
func (s *store) hasWork(ctx context.Context) (bool, error) {
	var ok bool
	err := s.db.InNewReadTx(ctx, func(ctx context.Context) error {
		return s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sheet_rules WHERE status IN ('PENDING', 'RUNNING'))`).Scan(&ok)
	})
	return ok, err
}

// unmark puts a RUNNING row back to PENDING as it is, without an attempt or a reason.
func (s *store) unmark(ctx context.Context, sheetID string, now time.Time) error {
	_, err := s.exec(ctx, `UPDATE sheet_rules SET status = 'PENDING', updated_at = $2 WHERE sheet_id = $1 AND status = 'RUNNING'`,
		sheetID, now)
	return err
}
