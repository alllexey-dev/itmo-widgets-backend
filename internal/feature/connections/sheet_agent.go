package connections

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// LockSheetAgent checks the live registry, not the display cache. Take the registry
// lock first, as suspension does. Neither a recent poll nor an ITMO session nor a
// watch grant is needed to keep the account's settings.
func (m *Module) LockSheetAgent(ctx context.Context, owner uuid.UUID) (bool, error) {
	if err := db.MustTx(ctx); err != nil {
		return false, err
	}
	id, _ := legacyClientID(wire.ClientTypeAgent)
	q := m.store.q(ctx)
	var active bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM connection_clients
		WHERE id=$1 AND kind='agent' AND status='active' AND deployment='self_hosted' FOR SHARE)`, id).Scan(&active)
	if err != nil || !active {
		return false, err
	}
	var connected bool
	err = q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sheet_sync_agents WHERE user_id=$1 FOR SHARE)`, owner).Scan(&connected)
	return connected, err
}
