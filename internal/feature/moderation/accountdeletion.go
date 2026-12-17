package moderation

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// AccountDeletion is moderation's part of deleting an account (ports.ModerationAccountDeletion): the statements of
// docs/ops/account-deletion.sql on the moderation tables, in its order.
func (m *Module) AccountDeletion() ports.ModerationAccountDeletion { return accountDeletion{m.svc} }

type accountDeletion struct{ s *service }

// historyMoves keep the history whole: it names the placeholder ($2) instead of the account ($1).
var historyMoves = []string{
	`UPDATE moderation_reports SET reporter_id = $2 WHERE reporter_id = $1`,
	`UPDATE moderation_decisions SET moderator_id = $2 WHERE moderator_id = $1`,
	`UPDATE moderation_decision_reverts SET reverted_by = $2 WHERE reverted_by = $1`,
	`UPDATE user_restrictions SET revoked_by = $2 WHERE revoked_by = $1`,
	`UPDATE moderation_settings SET updated_by = $2 WHERE updated_by = $1`,
}

// ownRows are what was the account's own ($1): the notices it was told of and the restrictions put on it.
var ownRows = []string{
	`DELETE FROM moderation_notices WHERE recipient_id = $1`,
	`DELETE FROM user_restrictions WHERE user_id = $1`,
}

func (a accountDeletion) DeleteAccount(ctx context.Context, userID, placeholderID uuid.UUID) error {
	if err := db.MustTx(ctx); err != nil {
		return err
	}
	q := a.s.db.Q(ctx)
	for _, sql := range historyMoves {
		if _, err := q.Exec(ctx, sql, userID, placeholderID); err != nil {
			return err
		}
	}
	for _, sql := range ownRows {
		if _, err := q.Exec(ctx, sql, userID); err != nil {
			return err
		}
	}
	return nil
}
