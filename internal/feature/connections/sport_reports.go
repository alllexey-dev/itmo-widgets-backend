package connections

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// CanReportSport implements ports.AgentSportReports. Events are addressed to the
// owner, not to one of their agents. Only a still-authorised agent approved by
// reservation time may act. Lock it until the queue transaction finishes.
func (m *Module) CanReportSport(ctx context.Context, owner, connection uuid.UUID, approvedAt, reservedAt time.Time, eventID, eventType string) (bool, error) {
	if err := db.MustTx(ctx); err != nil {
		return false, err
	}
	if !m.service.access.enabled(wire.ClientTypeAgent) || approvedAt.After(reservedAt) {
		return false, nil
	}
	id, _ := legacyClientID(wire.ClientTypeAgent)
	now := m.deps.Clock.Now()
	var allowed bool
	err := m.store.q(ctx).QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM connections c
		JOIN connection_clients a ON a.id=c.client_id
		JOIN connection_events e ON e.user_id=c.user_id
		WHERE c.id=$1 AND c.user_id=$2 AND c.approved_at=$3 AND c.client='AGENT'
		  AND c.revoked_at IS NULL AND c.token_hash IS NOT NULL AND c.last_poll_at > $4
		  AND a.id=$5 AND a.kind='agent' AND a.status='active' AND a.deployment='self_hosted'
		  AND 'sport'=ANY(string_to_array(c.scopes, ',')) AND $6=ANY(c.itmo_grants)
		  AND c.itmo_status='OK' AND c.itmo_sid IS NOT NULL AND c.itmo_ended_at IS NULL AND c.itmo_expires_at > $7
		  AND ARRAY(SELECT grant_id FROM connection_client_grants WHERE client_id=a.id) @> $8::text[]
		  AND e.dedup_key=$9 AND e.type=$10 AND e.created_at >= $11 AND e.expires_at > $7
		FOR SHARE OF c
	)`, connection, owner, approvedAt, now.Add(-m.deps.Config.Liveness), id, grantItmoRefresh, now,
		[]string{widgetsGrant(wire.ConnectionScopeSport), grantItmoRefresh}, eventID, eventType, reservedAt).Scan(&allowed)
	return allowed, err
}
