package connections

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// AccountDeletion is connections' part of deleting an account (ports.ConnectionsAccountDeletion): the statements of
// docs/ops/account-deletion.sql on its tables, in its order.
func (m *Module) AccountDeletion() ports.ConnectionsAccountDeletion {
	return accountDeletion{m.deps.DB}
}

type accountDeletion struct{ db *db.DB }

// accountStatements delete the rows of the account $1.
var accountStatements = []string{
	`DELETE FROM connection_pair_challenges WHERE opened_by = $1`,
	`DELETE FROM connection_session_deliveries WHERE connection_id IN (SELECT id FROM connections WHERE user_id = $1)`,
	`DELETE FROM connections WHERE user_id = $1`,
	`DELETE FROM connection_events WHERE user_id = $1`,
	`DELETE FROM connection_users WHERE user_id = $1`,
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
