package reviews

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// maxCandidates bounds the flows one ISU check tries.
const maxCandidates = 40

// queue is the verification queue in `teacher_reviews` that the ISU job works through. Every method commits on its
// own, whatever ctx carries (Kotlin REQUIRES_NEW on ReviewVerificationStore).
type queue struct{ s *service }

var _ ports.ReviewVerificationQueue = queue{}

// Due are pending reviews whose check is due, the longest waiting first.
func (q queue) Due(ctx context.Context, now time.Time, limit int) ([]ports.VerificationTask, error) {
	var out []ports.VerificationTask
	err := q.s.db.InNewReadTx(ctx, func(ctx context.Context) error {
		found, err := q.s.store.reviews(ctx, `WHERE r.verification = 'PENDING' AND r.verification_due_at <= $1
			ORDER BY r.verification_due_at, r.id LIMIT $2`, now, limit)
		if err != nil {
			return err
		}
		out = make([]ports.VerificationTask, 0, len(found))
		for _, r := range found {
			out = append(out, ports.VerificationTask{ReviewID: r.ID, AuthorID: r.AuthorID, AuthorISU: r.AuthorISU,
				TeacherISU: r.TeacherISU, DueAt: *r.VerificationDueAt, Attempts: r.VerificationAttempts})
		}
		return nil
	})
	return out, err
}

// Candidates are the flows to check, without repeats and at most maxCandidates: the author's loaded lessons with the
// teacher, then the flows sent with the latest save, then the author's schedule flows, the most recently seen first.
func (q queue) Candidates(ctx context.Context, task ports.VerificationTask) ([]int64, error) {
	var out []int64
	err := q.s.db.InNewReadTx(ctx, func(ctx context.Context) error {
		taught, err := q.s.deps.Lessons.TeacherFlows(ctx, task.AuthorISU, int64(task.TeacherISU))
		if err != nil {
			return err
		}
		sent, err := q.s.store.flowIDs(ctx, task.ReviewID)
		if err != nil {
			return err
		}
		recent, err := q.s.deps.Lessons.RecentFlowIDs(ctx, task.AuthorID, maxCandidates)
		if err != nil {
			return err
		}
		all := distinct(append(append(append([]int64{}, taught...), sent...), recent...))
		if len(all) > maxCandidates {
			all = all[:maxCandidates]
		}
		out = all
		return nil
	})
	return out, err
}

// IsSportTeacher: a coach needs no ISU check, lessons in the sport catalog are enough (ADR 0037).
func (q queue) IsSportTeacher(ctx context.Context, task ports.VerificationTask) (bool, error) {
	var out bool
	err := q.s.db.InNewReadTx(ctx, func(ctx context.Context) error {
		var err error
		out, err = q.s.deps.Coaches.IsCoach(ctx, int64(task.TeacherISU))
		return err
	})
	return out, err
}

func (q queue) MarkVerified(ctx context.Context, task ports.VerificationTask, flowID int64, now time.Time) (bool, error) {
	return q.markVerified(ctx, task, wire.ReviewVerificationBasisISUFlow, &flowID, now)
}

func (q queue) MarkSportTeacher(ctx context.Context, task ports.VerificationTask, now time.Time) (bool, error) {
	return q.markVerified(ctx, task, wire.ReviewVerificationBasisSportTeacher, nil, now)
}

// The conditions of every update apply a result only to the check that was started: a save meanwhile moves the due
// time or leaves PENDING.

func (q queue) markVerified(ctx context.Context, task ports.VerificationTask, basis wire.ReviewVerificationBasis, flowID *int64, now time.Time) (bool, error) {
	return q.update(ctx, `UPDATE teacher_reviews SET verification = 'VERIFIED', verified_basis = $3, verified_flow_id = $4,
		verification_due_at = NULL, verification_checked_at = $5
		WHERE id = $1 AND verification = 'PENDING' AND verification_due_at = $2`, task.ReviewID, task.DueAt, basis, flowID, now)
}

func (q queue) MarkUnverified(ctx context.Context, task ports.VerificationTask, now time.Time) (bool, error) {
	return q.update(ctx, `UPDATE teacher_reviews SET verification = 'UNVERIFIED', verification_due_at = NULL,
		verification_checked_at = $3
		WHERE id = $1 AND verification = 'PENDING' AND verification_due_at = $2`, task.ReviewID, task.DueAt, now)
}

func (q queue) Postpone(ctx context.Context, task ports.VerificationTask, until time.Time, countAttempt bool) (bool, error) {
	attempts := 0
	if countAttempt {
		attempts = 1
	}
	return q.update(ctx, `UPDATE teacher_reviews SET verification_due_at = $3, verification_attempts = verification_attempts + $4
		WHERE id = $1 AND verification = 'PENDING' AND verification_due_at = $2`, task.ReviewID, task.DueAt, until, attempts)
}

func (q queue) update(ctx context.Context, sql string, args ...any) (bool, error) {
	n, err := q.exec(ctx, sql, args...)
	return n == 1, err
}

func (q queue) exec(ctx context.Context, sql string, args ...any) (int, error) {
	var n int64
	err := q.s.db.InNewTx(ctx, func(ctx context.Context) error {
		tag, err := q.s.db.Q(ctx).Exec(ctx, sql, args...)
		n = tag.RowsAffected()
		return err
	})
	return int(n), err
}

// PostponeAllDue moves every task due at now to until (no ISU session).
func (q queue) PostponeAllDue(ctx context.Context, now, until time.Time) (int, error) {
	return q.exec(ctx, `UPDATE teacher_reviews SET verification_due_at = $2
		WHERE verification = 'PENDING' AND verification_due_at <= $1`, now, until)
}

// RescheduleAllPending makes every pending task due now with fresh attempts (a new ISU cookie).
func (q queue) RescheduleAllPending(ctx context.Context, now time.Time) (int, error) {
	return q.exec(ctx, `UPDATE teacher_reviews SET verification_due_at = $1, verification_attempts = 0
		WHERE verification = 'PENDING'`, now)
}

// candidates are the own reviews the AI summaries read: verified, not hidden, with the content of their latest
// approved revision instead of the author's current one. They join the caller's transaction.
type candidates struct{ s *service }

var _ ports.SummaryCandidates = candidates{}

func (c candidates) All(ctx context.Context) ([]ports.SummaryCandidate, error) {
	return c.query(ctx, ``)
}

func (c candidates) ForTeacher(ctx context.Context, teacherISU int) ([]ports.SummaryCandidate, error) {
	return c.query(ctx, ` AND r.teacher_isu = $1`, teacherISU)
}

func (c candidates) query(ctx context.Context, filter string, args ...any) ([]ports.SummaryCandidate, error) {
	rows, err := c.s.db.Q(ctx).Query(ctx, `SELECT r.id, r.teacher_isu, x.subject_title, x.text, x.submitted_at
		FROM teacher_reviews r
		JOIN teacher_review_revisions x ON x.review_id = r.id AND x.status = 'APPROVED'
		 AND x.number = (SELECT MAX(y.number) FROM teacher_review_revisions y WHERE y.review_id = r.id AND y.status = 'APPROVED')
		WHERE r.hidden_at IS NULL AND r.verification = 'VERIFIED'`+filter+`
		ORDER BY r.teacher_isu, r.id`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.SummaryCandidate, error) {
		var out ports.SummaryCandidate
		err := row.Scan(&out.ReviewID, &out.TeacherISU, &out.SubjectTitle, &out.Text, &out.SubmittedAt)
		return out, err
	})
}
