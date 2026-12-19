package ports

import (
	"context"

	"github.com/google/uuid"
)

// SheetAgentPresence checks connection membership only, never a watch permission.
// The caller locks the owner first. A successful check holds the registry and one
// claimed connection until the end of that transaction.
type SheetAgentPresence interface {
	LockSheetAgent(ctx context.Context, owner uuid.UUID) (bool, error)
}
