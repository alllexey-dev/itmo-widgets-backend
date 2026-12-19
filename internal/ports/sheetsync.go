package ports

import (
	"context"

	"github.com/google/uuid"
)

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
// lock after the caller has checked the agent and live watch:marks grant.
type SheetWatchSource interface {
	WatchSheets(ctx context.Context, owner uuid.UUID) ([]WatchedSheet, error)
}
