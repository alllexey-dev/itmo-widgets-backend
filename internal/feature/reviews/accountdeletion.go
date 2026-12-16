package reviews

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// AccountDeletion is reviews' part of deleting an account (ports.ReviewsAccountDeletion): the statements of
// docs/ops/account-deletion.sql on the review tables, in its order.
func (m *Module) AccountDeletion() ports.ReviewsAccountDeletion { return accountDeletion{m.svc} }

type accountDeletion struct{ s *service }

func (a accountDeletion) DeleteAccount(ctx context.Context, userID, placeholderID uuid.UUID, now time.Time) error {
	if err := db.MustTx(ctx); err != nil {
		return err
	}
	q := a.s.db.Q(ctx)
	ids := func(sql string, args ...any) ([]uuid.UUID, error) {
		rows, err := q.Query(ctx, sql, args...)
		if err != nil {
			return nil, err
		}
		found, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if found == nil {
			// A nil slice is bound as NULL, and NOT (x = ANY (NULL)) matches nothing.
			found = []uuid.UUID{}
		}
		return found, err
	}

	// Votes of the account, with the scores of the voted reviews and copies recalculated (as a vote does).
	voted, err := ids(`SELECT review_id FROM teacher_review_votes WHERE user_id = $1`, userID)
	if err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `DELETE FROM teacher_review_votes WHERE user_id = $1`, userID); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `UPDATE teacher_reviews t
		SET score = coalesce((SELECT sum(v.value) FROM teacher_review_votes v WHERE v.review_id = t.id), 0)
		WHERE t.id = ANY ($1)`, voted); err != nil {
		return err
	}
	voted, err = ids(`SELECT review_id FROM external_teacher_review_votes WHERE user_id = $1`, userID)
	if err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `DELETE FROM external_teacher_review_votes WHERE user_id = $1`, userID); err != nil {
		return err
	}
	// The copies are reviewssync's rows: their score goes through it.
	for _, id := range voted {
		score, err := a.s.store.voteSum(ctx, copyVotes, id)
		if err != nil {
			return err
		}
		if err := a.s.deps.Copies.SetScore(ctx, id, score); err != nil {
			return err
		}
	}

	// What others see now (views.go shown) stays, the rest goes.
	keep, err := ids(`SELECT t.id FROM teacher_reviews t
		WHERE t.author_id = $1 AND t.hidden_at IS NULL
		  AND EXISTS (SELECT 1 FROM teacher_review_revisions r WHERE r.review_id = t.id AND r.status = 'APPROVED')`, userID)
	if err != nil {
		return err
	}
	drop, err := ids(`SELECT t.id FROM teacher_reviews t WHERE t.author_id = $1 AND NOT (t.id = ANY ($2))`, userID, keep)
	if err != nil {
		return err
	}

	// As an author's delete: the open cases of every revision withdrawn, the reports on them removed; revisions,
	// votes and flows cascade.
	dropped, err := ids(`SELECT r.id FROM teacher_review_revisions r WHERE r.review_id = ANY ($1)`, drop)
	if err != nil {
		return err
	}
	for _, id := range dropped {
		if err := a.s.deps.Cases.Withdraw(ctx, targetType, id, nil); err != nil {
			return err
		}
	}
	for _, id := range dropped {
		if err := a.s.deps.Reports.DeleteAllFor(ctx, targetType, id); err != nil {
			return err
		}
	}
	if _, err := q.Exec(ctx, `DELETE FROM teacher_reviews WHERE id = ANY ($1)`, drop); err != nil {
		return err
	}

	// Kept reviews: as kept links, plus anonymous. The ISU check needs the author's ISU, so a pending check ends as
	// unverified and its candidate flows go.
	pending, err := ids(`SELECT r.id FROM teacher_review_revisions r
		WHERE r.review_id = ANY ($1) AND r.status = 'PENDING'`, keep)
	if err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `UPDATE teacher_review_revisions SET status = 'WITHDRAWN', decided_at = $1
		WHERE id = ANY ($2)`, now, pending); err != nil {
		return err
	}
	for _, id := range pending {
		if err := a.s.deps.Cases.Withdraw(ctx, targetType, id, nil); err != nil {
			return err
		}
	}
	if _, err := q.Exec(ctx, `UPDATE teacher_reviews t
		SET author_id = $1, anonymous = true, subject_title = a.subject_title, text = a.text,
		    verification = CASE WHEN t.verification = 'PENDING' THEN 'UNVERIFIED' ELSE t.verification END,
		    verification_due_at = NULL, updated_at = $2
		FROM (
		    SELECT DISTINCT ON (r.review_id) r.review_id, r.subject_title, r.text
		    FROM teacher_review_revisions r
		    WHERE r.review_id = ANY ($3) AND r.status = 'APPROVED'
		    ORDER BY r.review_id, r.number DESC
		) a
		WHERE t.id = a.review_id`, placeholderID, now, keep); err != nil {
		return err
	}
	_, err = q.Exec(ctx, `DELETE FROM teacher_review_flows WHERE review_id = ANY ($1)`, keep)
	return err
}
