package links

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// AccountDeletion is links' part of deleting an account (ports.LinksAccountDeletion): the statements of
// docs/ops/account-deletion.sql on the links tables, in its order.
func (m *Module) AccountDeletion() ports.LinksAccountDeletion { return accountDeletion{m.s} }

type accountDeletion struct{ s *service }

func (a accountDeletion) DeleteAccount(ctx context.Context, userID, placeholderID uuid.UUID,
	now time.Time) ([]ports.ScheduleFlowKey, error) {
	if err := db.MustTx(ctx); err != nil {
		return nil, err
	}
	q := a.s.db.Q(ctx)
	ids := func(sql string, args ...any) ([]uuid.UUID, error) {
		rows, err := q.Query(ctx, sql, args...)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	}

	// Votes of the account, with the scores of the voted links recalculated (as a vote does).
	voted, err := ids(`SELECT link_id FROM subject_link_votes WHERE user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	if _, err := q.Exec(ctx, `DELETE FROM subject_link_votes WHERE user_id = $1`, userID); err != nil {
		return nil, err
	}
	if _, err := q.Exec(ctx, `UPDATE subject_links l
		SET score = coalesce((SELECT sum(v.value) FROM subject_link_votes v WHERE v.link_id = l.id), 0)
		WHERE l.id = ANY ($1)`, voted); err != nil {
		return nil, err
	}

	// What others see now (views.go shown) stays, the rest goes.
	keep, err := ids(`SELECT l.id FROM subject_links l
		WHERE l.owner_id = $1 AND l.visibility <> 'PRIVATE' AND l.hidden_at IS NULL
		  AND EXISTS (SELECT 1 FROM subject_link_revisions r WHERE r.link_id = l.id AND r.status = 'APPROVED')`, userID)
	if err != nil {
		return nil, err
	}
	keep = nonNil(keep)
	drop, err := ids(`SELECT l.id FROM subject_links l WHERE l.owner_id = $1 AND NOT (l.id = ANY ($2))`, userID, keep)
	if err != nil {
		return nil, err
	}

	// As an owner's delete: the open cases of every revision withdrawn, the reports on them removed; revisions, votes
	// and pins cascade.
	dropped, err := ids(`SELECT r.id FROM subject_link_revisions r WHERE r.link_id = ANY ($1)`, nonNil(drop))
	if err != nil {
		return nil, err
	}
	for _, id := range dropped {
		if err := a.s.cases.Withdraw(ctx, targetType, id, nil); err != nil {
			return nil, err
		}
	}
	for _, id := range dropped {
		if err := a.s.reports.DeleteAllFor(ctx, targetType, id); err != nil {
			return nil, err
		}
	}
	if _, err := q.Exec(ctx, `DELETE FROM subject_links WHERE id = ANY ($1)`, nonNil(drop)); err != nil {
		return nil, err
	}

	// Kept links: a pending revision is withdrawn with its case, the row takes the shown content instead of an
	// unpublished draft, and the owner becomes the placeholder. updated_at moves with the content, so a moderation
	// decision taken before can no longer be reverted onto the row.
	pending, err := ids(`SELECT r.id FROM subject_link_revisions r
		WHERE r.link_id = ANY ($1) AND r.status = 'PENDING'`, keep)
	if err != nil {
		return nil, err
	}
	if _, err := q.Exec(ctx, `UPDATE subject_link_revisions SET status = 'WITHDRAWN', decided_at = $1 WHERE id = ANY ($2)`,
		now, nonNil(pending)); err != nil {
		return nil, err
	}
	for _, id := range pending {
		if err := a.s.cases.Withdraw(ctx, targetType, id, nil); err != nil {
			return nil, err
		}
	}
	if _, err := q.Exec(ctx, `UPDATE subject_links l
		SET owner_id = $1, category = a.category, url = a.url, normalized_url = a.normalized_url,
		    title = a.title, visibility = a.visibility, flow_id = a.flow_id, updated_at = $2
		FROM (
		    SELECT DISTINCT ON (r.link_id) r.link_id, r.category, r.url, r.normalized_url, r.title, r.visibility, r.flow_id
		    FROM subject_link_revisions r
		    WHERE r.link_id = ANY ($3) AND r.status = 'APPROVED'
		    ORDER BY r.link_id, r.number DESC
		) a
		WHERE l.id = a.link_id`, placeholderID, now, keep); err != nil {
		return nil, err
	}
	// Both the options and the match can name the owner's other flows. The placeholder keeps neither.
	if _, err := q.Exec(ctx, `UPDATE subject_link_revisions SET flow_options = NULL, sheet_match = NULL
		WHERE link_id = ANY ($1) AND (flow_options IS NOT NULL OR sheet_match IS NOT NULL)`, keep); err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT DISTINCT subject_id, period_key, flow_id FROM subject_links
		WHERE id = ANY ($1) AND flow_id IS NOT NULL ORDER BY 1, 2, 3`, keep)
	if err != nil {
		return nil, err
	}
	flows, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.ScheduleFlowKey, error) {
		var k ports.ScheduleFlowKey
		err := row.Scan(&k.SubjectID, &k.PeriodKey, &k.FlowID)
		return k, err
	})
	if err != nil {
		return nil, err
	}

	if _, err := q.Exec(ctx, `DELETE FROM subject_link_pins WHERE user_id = $1`, userID); err != nil {
		return nil, err
	}
	return flows, nil
}

// nonNil is ids, or an empty array for none: a nil slice is bound as NULL, and NOT (x = ANY (NULL)) matches nothing.
func nonNil(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}
