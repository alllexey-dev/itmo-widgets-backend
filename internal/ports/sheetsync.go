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

// WatchedCell selects one input of the user's chosen total. The header hash
// is scoped to the sheet and tab. A moved or missing header must be checked.
type WatchedCell struct {
	GID        int64
	Column     int
	HeaderHash string
}

// WatchedSheet is the same minimal plan for every authorised agent of an owner.
// No row selector, subject, links, formula, constants, grades or other text.
type WatchedSheet struct {
	SheetID string
	Cells   []WatchedCell
}

// SheetWatchSource is the private sheets module. Read only under the owner
// lock after the caller has checked the agent and live watch:sheets grant.
type SheetWatchSource interface {
	WatchSheets(ctx context.Context, owner uuid.UUID) ([]WatchedSheet, error)
}
