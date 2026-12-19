package ports

import (
	"context"

	"github.com/google/uuid"
)

// SheetSyncConsent is the owner's current, separate opt-in to syncing connected
// sheets. A missing provider means no consent. Reads join the caller's transaction.
type SheetSyncConsent interface {
	Enabled(ctx context.Context, owner uuid.UUID) (bool, error)
}

// SheetSyncRevoker is provided by connections. Call it when turning off or
// deleting sync, inside the same transaction with the owner locked.
type SheetSyncRevoker interface {
	RevokeSheetWatch(ctx context.Context, owner uuid.UUID) error
}
