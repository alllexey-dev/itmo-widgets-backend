package social

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// AccountDeletion is social's part of deleting an account (ports.SocialAccountDeletion): the statements of
// docs/ops/account-deletion.sql on its tables, in its order.
func (m *Module) AccountDeletion() ports.SocialAccountDeletion { return accountDeletion{m.service.db} }

type accountDeletion struct{ db *db.DB }

// accountStatements delete the rows of the account $1.
var accountStatements = []string{
	`DELETE FROM friendships WHERE requester_id = $1 OR addressee_id = $1`,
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
