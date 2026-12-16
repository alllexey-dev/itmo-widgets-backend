package summary

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The work lease of the runs. A run renews it every LeaseRenewal; another instance takes it over only once it has
// expired. A row a Kotlin process claimed carries no holder: it is free when it was claimed more than kotlinStale
// ago, the Kotlin stale rule.
const (
	LeaseTTL     = 10 * time.Minute
	LeaseRenewal = 2 * time.Minute
	kotlinStale  = 6 * time.Hour
	errorLength  = 100
	planChunk    = 1000
)

// errLeaseLost is a write refused because this holder no longer holds the lease: nothing was written.
var errLeaseLost = errors.New("summary: the summaries lease is lost")

// Store keeps teacher_summaries and teacher_summary_state. Writes to existing summary rows touch only their own
// columns, so an admin action and a run never overwrite each other. Statuses are computed: HIDDEN when hidden, READY
// when the content matches the input, FAILED after a rejected attempt and PENDING otherwise; rows without input that
// are not hidden have no status.
type Store struct {
	db          *db.DB
	maxAttempts int
	budget      int
	budgetZone  *time.Location
}

// Claim takes the lease for holder when it is free or expired and records the start; exactly one caller wins.
// Joins the caller's tx.
func (s *Store) Claim(ctx context.Context, holder string, trigger wire.SummaryRunTrigger, now time.Time) (bool, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE teacher_summary_state
		SET running_since = $2, last_started_at = $2, last_trigger = $3, lease_holder = $1, lease_expires_at = $4
		WHERE id = 1 AND (
			(lease_holder IS NULL AND (running_since IS NULL OR running_since < $5))
			OR (lease_holder IS NOT NULL AND (lease_expires_at IS NULL OR lease_expires_at < $2)))`,
		holder, now, string(trigger), now.Add(LeaseTTL), now.Add(-kotlinStale))
	if err != nil {
		return false, persistence(err)
	}
	return tag.RowsAffected() == 1, nil
}

// Renew extends the lease while holder still holds it; false when it is lost.
func (s *Store) Renew(ctx context.Context, holder string, now time.Time) (bool, error) {
	ctx = db.NoTx(ctx)
	tag, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE teacher_summary_state SET lease_expires_at = $2
		WHERE id = 1 AND lease_holder = $1 AND lease_expires_at >= $3`, holder, now.Add(LeaseTTL), now)
	if err != nil {
		return false, persistence(err)
	}
	return tag.RowsAffected() == 1, nil
}

// Release gives the lease up if holder still holds it.
func (s *Store) Release(ctx context.Context, holder string) error {
	ctx = db.NoTx(ctx)
	_, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE teacher_summary_state SET running_since = NULL, lease_holder = NULL, lease_expires_at = NULL
		WHERE id = 1 AND lease_holder = $1`, holder)
	return persistence(err)
}

// fenced runs fn in a transaction of its own that holds the state row while holder holds an unexpired lease, so
// nobody takes the lease before it commits; errLeaseLost otherwise.
func (s *Store) fenced(ctx context.Context, holder string, now time.Time, fn func(ctx context.Context) error) error {
	return s.db.InNewTx(ctx, func(ctx context.Context) error {
		var current *string
		var expires *time.Time
		err := s.db.Q(ctx).QueryRow(ctx,
			`SELECT lease_holder, lease_expires_at FROM teacher_summary_state WHERE id = 1 FOR UPDATE`).Scan(&current, &expires)
		if err != nil {
			return persistence(err)
		}
		if current == nil || *current != holder || expires == nil || expires.Before(now) {
			return errLeaseLost
		}
		return fn(ctx)
	})
}

// State is the run state row. Joins the caller's tx.
func (s *Store) State(ctx context.Context) (ports.SummaryRunState, error) {
	var st ports.SummaryRunState
	var trigger, outcome *string
	var day *time.Time
	err := s.db.Q(ctx).QueryRow(ctx, `
		SELECT running_since, last_started_at, last_finished_at, last_trigger, last_outcome, last_error,
			last_generated, last_failed, last_requests, budget_day, budget_used
		FROM teacher_summary_state WHERE id = 1`).Scan(&st.RunningSince, &st.LastStartedAt, &st.LastFinishedAt,
		&trigger, &outcome, &st.LastError, &st.LastGenerated, &st.LastFailed, &st.LastRequests, &day, &st.BudgetUsed)
	if err != nil {
		return st, persistence(err)
	}
	if trigger != nil {
		t := wire.SummaryRunTrigger(*trigger)
		st.LastTrigger = &t
	}
	if outcome != nil {
		o := wire.SummaryRunOutcome(*outcome)
		st.LastOutcome = &o
	}
	if day != nil {
		d := jsonx.DateOf(*day)
		st.BudgetDay = &d
	}
	return st, nil
}

type inputRow struct {
	isu         int
	inputHash   *string
	inputCount  int
	contentHash *string
}

// plan brings every row in line with inputs, the eligible teachers; rows of other teachers lose input and content.
// Joins the caller's tx.
func (s *Store) plan(ctx context.Context, inputs map[int]Input, now time.Time) error {
	q := s.db.Q(ctx)
	rows, err := q.Query(ctx, `SELECT teacher_isu, input_hash, input_count, content_hash FROM teacher_summaries`)
	if err != nil {
		return persistence(err)
	}
	existing, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (inputRow, error) {
		var r inputRow
		err := row.Scan(&r.isu, &r.inputHash, &r.inputCount, &r.contentHash)
		return r, err
	})
	if err != nil {
		return persistence(err)
	}
	known := map[int]bool{}
	var ineligible []int
	for _, r := range existing {
		known[r.isu] = true
		input, ok := inputs[r.isu]
		switch {
		case ok && (r.inputHash == nil || *r.inputHash != input.Hash || r.inputCount != input.Count()):
			if err := s.updateInput(ctx, r.isu, input, now); err != nil {
				return err
			}
		case !ok && (r.inputHash != nil || r.contentHash != nil):
			ineligible = append(ineligible, r.isu)
		}
	}
	for isu, input := range inputs {
		if !known[isu] {
			if err := s.insert(ctx, input, now); err != nil {
				return err
			}
		}
	}
	for start := 0; start < len(ineligible); start += planChunk {
		end := min(start+planChunk, len(ineligible))
		if err := s.clearInput(ctx, ineligible[start:end], now); err != nil {
			return err
		}
	}
	return nil
}

// planTeacher is plan for one teacher whose input changed during a run; nil means no longer eligible.
func (s *Store) planTeacher(ctx context.Context, isu int, input *Input, now time.Time) error {
	if input == nil {
		return s.clearInput(ctx, []int{isu}, now)
	}
	var exists bool
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM teacher_summaries WHERE teacher_isu = $1)`, isu).Scan(&exists); err != nil {
		return persistence(err)
	}
	if exists {
		return s.updateInput(ctx, isu, *input, now)
	}
	return s.insert(ctx, *input, now)
}

func (s *Store) insert(ctx context.Context, input Input, now time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx, `
		INSERT INTO teacher_summaries (teacher_isu, input_hash, input_count, attempts, updated_at) VALUES ($1, $2, $3, 0, $4)`,
		input.TeacherISU, input.Hash, input.Count(), now)
	return persistence(err)
}

// updateInput sets a new input; a new hash restarts the attempts.
func (s *Store) updateInput(ctx context.Context, isu int, input Input, now time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE teacher_summaries
		SET attempts = CASE WHEN input_hash = $2 THEN attempts ELSE 0 END,
			input_hash = $2, input_count = $3, updated_at = $4
		WHERE teacher_isu = $1 AND (input_hash IS NULL OR input_hash <> $2 OR input_count <> $3)`,
		isu, input.Hash, input.Count(), now)
	return persistence(err)
}

// clearInput: teachers that are no longer eligible lose their input and content at once; hiding stays.
func (s *Store) clearInput(ctx context.Context, isus []int, now time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE teacher_summaries
		SET input_hash = NULL, input_count = 0, content = NULL, content_hash = NULL, content_count = NULL,
			level = NULL, confidence = NULL, model = NULL, generated_at = NULL, requested_at = NULL,
			attempts = 0, updated_at = $2
		WHERE teacher_isu = ANY($1) AND (input_hash IS NOT NULL OR content IS NOT NULL)`, isus, now)
	return persistence(err)
}

// queued is the part of a queue row the run uses.
type queued struct {
	isu        int
	inputHash  string
	inputCount int
}

// next is the next teacher of a run: admin requests first, then the most reviewed. A teacher is tried at most once
// per run unless an admin asks again after the attempt.
func (s *Store) next(ctx context.Context, runStartedAt time.Time) (*queued, error) {
	list, err := s.queue(ctx, runStartedAt, 1)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// queue is the first limit teachers of the queue, in order.
func (s *Store) queue(ctx context.Context, runStartedAt time.Time, limit int) ([]queued, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT teacher_isu, input_hash, input_count FROM teacher_summaries
		WHERE input_hash IS NOT NULL AND hidden_at IS NULL
			AND (requested_at IS NOT NULL OR content_hash IS NULL OR content_hash <> input_hash)
			AND attempts < $1
			AND (last_attempt_at IS NULL OR last_attempt_at < $2
				OR (requested_at IS NOT NULL AND last_attempt_at < requested_at))
		ORDER BY requested_at ASC NULLS LAST, input_count DESC, teacher_isu
		LIMIT $3`, s.maxAttempts, runStartedAt, limit)
	if err != nil {
		return nil, persistence(err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (queued, error) {
		var q queued
		err := row.Scan(&q.isu, &q.inputHash, &q.inputCount)
		return q, err
	})
	return list, persistence(err)
}

// takeBudget takes one request of the budget of the day of now in the budget zone, as Google resets the quota; a new
// day starts over at one. False when the budget is spent. Joins the caller's tx.
func (s *Store) takeBudget(ctx context.Context, now time.Time) (bool, error) {
	day := jsonx.DateOf(now.In(s.budgetZone)).In(time.UTC)
	tag, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE teacher_summary_state
		SET budget_used = CASE WHEN budget_day = $1 THEN budget_used + 1 ELSE 1 END, budget_day = $1
		WHERE id = 1 AND (budget_day IS DISTINCT FROM $1 OR budget_used < $2)`, day, s.budget)
	if err != nil {
		return false, persistence(err)
	}
	return tag.RowsAffected() == 1, nil
}

// markAttempt records that the teacher is about to be asked. Joins the caller's tx.
func (s *Store) markAttempt(ctx context.Context, isu int, now time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE teacher_summaries SET last_attempt_at = $2, updated_at = $2 WHERE teacher_isu = $1`, isu, now)
	return persistence(err)
}

// recordSuccess stores the content while the teacher is eligible; false when it stopped being eligible meanwhile
// (the content is then dropped). Hiding is left as it is. Joins the caller's tx.
func (s *Store) recordSuccess(ctx context.Context, isu int, v Verdict, input Input, model string, now time.Time) (bool, error) {
	content, err := jsonx.Marshal(v.Summary)
	if err != nil {
		return false, fmt.Errorf("summary: content: %w", err)
	}
	tag, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE teacher_summaries
		SET content = $2, content_hash = $3, content_count = $4, level = $5, confidence = $6, model = $7,
			generated_at = $8, attempts = 0, requested_at = NULL, last_error = NULL, updated_at = $8
		WHERE teacher_isu = $1 AND input_hash IS NOT NULL`,
		isu, string(content), input.Hash, input.Count(), string(v.Level), string(v.Confidence), model, now)
	if err != nil {
		return false, persistence(err)
	}
	return tag.RowsAffected() == 1, nil
}

// recordRejected counts a failed attempt; the previous content stays shown. Joins the caller's tx.
func (s *Store) recordRejected(ctx context.Context, isu int, code string, now time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE teacher_summaries SET attempts = attempts + 1, last_error = $2, requested_at = NULL, updated_at = $3
		WHERE teacher_isu = $1`, isu, takeRunes(code, errorLength), now)
	return persistence(err)
}

// resetFailedAttempts gives every failed teacher fresh attempts. Joins the caller's tx.
func (s *Store) resetFailedAttempts(ctx context.Context, now time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE teacher_summaries SET attempts = 0, updated_at = $1 WHERE attempts > 0`, now)
	return persistence(err)
}

// finish records the result of a run and frees the lease. Joins the caller's tx.
func (s *Store) finish(ctx context.Context, outcome wire.SummaryRunOutcome, errorLine *string, generated, failed, requests int, now time.Time) error {
	var cut *string
	if errorLine != nil {
		c := takeRunes(*errorLine, errorLength)
		cut = &c
	}
	_, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE teacher_summary_state
		SET last_finished_at = $1, last_outcome = $2, last_error = $3, last_generated = $4, last_failed = $5,
			last_requests = $6, running_since = NULL, lease_holder = NULL, lease_expires_at = NULL
		WHERE id = 1`, now, string(outcome), cut, generated, failed, requests)
	return persistence(err)
}

// Admin side (ports.SummariesAdmin's readers and writers); all join the caller's tx.

const rowColumns = `teacher_isu, input_hash, input_count, content, content_hash, content_count, level, confidence,
	model, generated_at, hidden_at, hidden_by, requested_at, attempts, last_attempt_at, last_error, updated_at`

// summaryRow is a teacher_summaries row with its raw content.
type summaryRow struct {
	ports.TeacherSummaryRow
	content *string
}

func scanRow(row pgx.CollectableRow) (summaryRow, error) {
	var r summaryRow
	var level, confidence *string
	err := row.Scan(&r.TeacherISU, &r.InputHash, &r.InputCount, &r.content, &r.ContentHash, &r.ContentCount, &level,
		&confidence, &r.Model, &r.GeneratedAt, &r.HiddenAt, &r.HiddenBy, &r.RequestedAt, &r.Attempts, &r.LastAttemptAt,
		&r.LastError, &r.UpdatedAt)
	if level != nil {
		l := wire.SummaryLevel(*level)
		r.Level = &l
	}
	if confidence != nil {
		c := wire.SummaryConfidence(*confidence)
		r.Confidence = &c
	}
	return r, err
}

func (s *Store) find(ctx context.Context, isu int) (*summaryRow, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+rowColumns+` FROM teacher_summaries WHERE teacher_isu = $1`, isu)
	if err != nil {
		return nil, persistence(err)
	}
	list, err := pgx.CollectRows(rows, scanRow)
	if err != nil {
		return nil, persistence(err)
	}
	if len(list) == 0 {
		return nil, nil
	}
	return &list[0], nil
}

const statusFilter = `(input_hash IS NOT NULL OR hidden_at IS NOT NULL)
	AND ($1::text IS NULL
		OR ($1 = 'HIDDEN' AND hidden_at IS NOT NULL)
		OR ($1 = 'READY' AND hidden_at IS NULL AND content_hash = input_hash)
		OR ($1 = 'FAILED' AND hidden_at IS NULL AND (content_hash IS NULL OR content_hash <> input_hash) AND attempts > 0)
		OR ($1 = 'PENDING' AND hidden_at IS NULL AND (content_hash IS NULL OR content_hash <> input_hash) AND attempts = 0))`

func (s *Store) page(ctx context.Context, status *string, page, size int) ([]summaryRow, int64, error) {
	q := s.db.Q(ctx)
	var total int64
	if err := q.QueryRow(ctx, `SELECT count(*) FROM teacher_summaries WHERE `+statusFilter, status).Scan(&total); err != nil {
		return nil, 0, persistence(err)
	}
	rows, err := q.Query(ctx, `SELECT `+rowColumns+` FROM teacher_summaries WHERE `+statusFilter+`
		ORDER BY input_count DESC, teacher_isu LIMIT $2 OFFSET $3`, status, size, int64(page)*int64(size))
	if err != nil {
		return nil, 0, persistence(err)
	}
	list, err := pgx.CollectRows(rows, scanRow)
	return list, total, persistence(err)
}

func (s *Store) countByStatus(ctx context.Context) ([]ports.LabelCount, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT CASE WHEN hidden_at IS NOT NULL THEN 'HIDDEN'
				WHEN content_hash = input_hash THEN 'READY'
				WHEN attempts > 0 THEN 'FAILED'
				ELSE 'PENDING' END AS label,
			count(*) AS total
		FROM teacher_summaries
		WHERE input_hash IS NOT NULL OR hidden_at IS NOT NULL
		GROUP BY 1`)
	if err != nil {
		return nil, persistence(err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.LabelCount, error) {
		var c ports.LabelCount
		err := row.Scan(&c.Label, &c.Total)
		return c, err
	})
	return list, persistence(err)
}

func (s *Store) request(ctx context.Context, isu int, now time.Time) (int, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE teacher_summaries SET requested_at = $2, attempts = 0, updated_at = $2 WHERE teacher_isu = $1`, isu, now)
	if err != nil {
		return 0, persistence(err)
	}
	return int(tag.RowsAffected()), nil
}

func (s *Store) setHidden(ctx context.Context, isu int, hiddenAt *time.Time, hiddenBy *uuid.UUID, now time.Time) (int, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE teacher_summaries SET hidden_at = $2, hidden_by = $3, updated_at = $4 WHERE teacher_isu = $1`,
		isu, hiddenAt, hiddenBy, now)
	if err != nil {
		return 0, persistence(err)
	}
	return int(tag.RowsAffected()), nil
}

// shownLevels are the levels of shown summaries the model was confident about.
func (s *Store) shownLevels(ctx context.Context, isus []int) (map[int]wire.SummaryLevel, error) {
	out := map[int]wire.SummaryLevel{}
	if len(isus) == 0 {
		return out, nil
	}
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT teacher_isu, level FROM teacher_summaries
		WHERE teacher_isu = ANY($1) AND content IS NOT NULL AND hidden_at IS NULL AND input_hash IS NOT NULL
			AND confidence IN ('MEDIUM', 'HIGH')`, isus)
	if err != nil {
		return nil, persistence(err)
	}
	defer rows.Close()
	for rows.Next() {
		var isu int
		var level string
		if err := rows.Scan(&isu, &level); err != nil {
			return nil, persistence(err)
		}
		out[isu] = wire.SummaryLevel(level)
	}
	return out, persistence(rows.Err())
}

// persistenceError marks a database failure: the run records it as PERSISTENCE.
type persistenceError struct{ err error }

func (e *persistenceError) Error() string { return "summary: " + e.err.Error() }
func (e *persistenceError) Unwrap() error { return e.err }

func persistence(err error) error {
	if err == nil {
		return nil
	}
	var p *persistenceError
	if errors.As(err, &p) || errors.Is(err, errLeaseLost) {
		return err
	}
	return &persistenceError{err: err}
}
