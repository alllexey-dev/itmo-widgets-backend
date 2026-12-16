package queue

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// AccountDeletion is sport automation's part of deleting an account (ports.SportQueueAccountDeletion): the statements
// of docs/ops/account-deletion.sql on its tables, in its order.
func (m *Module) AccountDeletion() ports.SportQueueAccountDeletion { return accountDeletion{m.s.db} }

type accountDeletion struct{ db *db.DB }

// accountStatements delete the rows of the account $1.
var accountStatements = []string{
	`DELETE FROM sport_attempt_reports WHERE attempt_id IN (SELECT id FROM sport_attempts WHERE user_id = $1)`,
	`DELETE FROM sport_attempts WHERE user_id = $1`,
	`DELETE FROM sport_slot_subscriptions WHERE user_id = $1`,
	`DELETE FROM sport_auto_sign_entries WHERE user_id = $1`,
	`DELETE FROM sport_free_sign_entries WHERE user_id = $1`,
}

func (a accountDeletion) DeleteAccount(ctx context.Context, userID uuid.UUID) error {
	if err := db.MustTx(ctx); err != nil {
		return err
	}
	q := a.db.Q(ctx)
	for _, sql := range accountStatements {
		if _, err := q.Exec(ctx, sql, userID); err != nil {
			return err
		}
	}
	return nil
}
