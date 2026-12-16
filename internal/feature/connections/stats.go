package connections

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// admin is ports.ConnectionsAdmin, ports.ConnectionLastUsed and ports.AgentReachability: the reads and writes other
// features make on connections.
type admin struct {
	db       *db.DB
	store    *store
	registry *registry
	service  *service
	counters *metrics.DailyCounterReader
	clock    clock.Clock
}

// Stats is connections created and revoked per client and Europe/Moscow day, every day and client present.
func (a *admin) Stats(ctx context.Context, period stats.Period) (ports.ConnectionStats, error) {
	rows, err := a.db.Q(ctx).Query(ctx, `SELECT client, day, SUM(created), SUM(revoked) FROM (
			SELECT client, CAST(created_at AT TIME ZONE @zone AS date) AS day, 1 AS created, 0 AS revoked FROM connections
			WHERE created_at >= @start AND created_at < @end
			UNION ALL
			SELECT client, CAST(revoked_at AT TIME ZONE @zone AS date), 0, 1 FROM connections
			WHERE revoked_at >= @start AND revoked_at < @end
		) changes
		GROUP BY client, day`, period.NamedArgs())
	if err != nil {
		return ports.ConnectionStats{}, err
	}
	defer rows.Close()
	type key struct {
		client wire.ClientType
		day    jsonx.LocalDate
	}
	created, revoked := map[key]int64{}, map[key]int64{}
	for rows.Next() {
		var name string
		var day time.Time
		var c, r int64
		if err := rows.Scan(&name, &day, &c, &r); err != nil {
			return ports.ConnectionStats{}, err
		}
		client, ok := clientOfName(name)
		if !ok {
			continue
		}
		k := key{client, jsonx.DateOf(day)}
		created[k] += c
		revoked[k] += r
	}
	if err := rows.Err(); err != nil {
		return ports.ConnectionStats{}, err
	}
	out := ports.ConnectionStats{Days: []ports.ConnectionStatsDay{}}
	for _, day := range period.Days() {
		d := ports.ConnectionStatsDay{Day: day, Created: map[wire.ClientType]int64{}, Revoked: map[wire.ClientType]int64{}}
		for _, c := range clientTypes {
			d.Created[c] = created[key{c, day}]
			d.Revoked[c] = revoked[key{c, day}]
		}
		out.Days = append(out.Days, d)
	}
	return out, nil
}

// Pairing is one funnel per client in their order; a client or a step without a count is 0.
func (a *admin) Pairing(ctx context.Context, period stats.Period) ([]ports.PairingFunnel, error) {
	byStep, err := a.counters.ByDim1AndDim2(ctx, pairingStepMetric, period)
	if err != nil {
		return nil, err
	}
	out := make([]ports.PairingFunnel, 0, len(clientTypes))
	for _, c := range clientTypes {
		f := ports.PairingFunnel{Client: c, Steps: map[ports.PairingStep]int64{}}
		for _, step := range pairingSteps {
			f.Steps[step] = byStep[string(step)][clientName(c)]
		}
		out = append(out, f)
	}
	return out, nil
}

func (a *admin) CountCreatedSince(ctx context.Context, client wire.ClientType, since time.Time) (int64, error) {
	return a.store.countCreatedSince(ctx, client, since)
}

func (a *admin) NamesOf(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	if len(ids) == 0 {
		return out, nil
	}
	found, err := a.store.connectionsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, c := range found {
		out[c.ID] = c.Name
	}
	return out, nil
}

func (a *admin) IsAgentGranted(ctx context.Context, userID uuid.UUID) (bool, error) {
	return a.store.hasAgentAccess(ctx, userID)
}

func (a *admin) SetAgentGranted(ctx context.Context, userID uuid.UUID, granted bool) (bool, error) {
	var changed bool
	err := a.db.InTx(ctx, func(ctx context.Context) error {
		var err error
		if granted {
			changed, err = a.store.grantAgentAccess(ctx, userID, a.clock.Now())
		} else {
			changed, err = a.store.revokeAgentAccess(ctx, userID)
		}
		return err
	})
	return changed, err
}

func (a *admin) Clients(ctx context.Context) ([]ports.ConnectionClient, error) {
	return a.registry.all(ctx)
}

func (a *admin) Client(ctx context.Context, id string) (*ports.ConnectionClient, error) {
	return a.registry.find(ctx, id)
}

func (a *admin) SaveClient(ctx context.Context, client ports.ConnectionClient) (ports.SavedClient, error) {
	return a.registry.save(ctx, client)
}

// LastUsed is the latest request of any connection of the user, live or revoked.
func (a *admin) LastUsed(ctx context.Context, userID uuid.UUID) (time.Time, bool, error) {
	t, err := a.store.lastUsed(ctx, userID)
	if err != nil || t == nil {
		return time.Time{}, false, err
	}
	return *t, true, nil
}

func (a *admin) LastUsedByUser(ctx context.Context) (map[uuid.UUID]time.Time, error) {
	return a.store.lastUsedByUser(ctx)
}

func (a *admin) IsLive(ctx context.Context, userID uuid.UUID, scope wire.ConnectionScope) (bool, error) {
	return a.service.isLive(ctx, userID, scope)
}

// usage is CONNECTIONS, the connection row of the feature-use statistics: connections of every client created in
// the period and their users.
type usage struct {
	stats.OwnActions
	db *db.DB
}

func (usage) Feature() string { return "CONNECTIONS" }

func (u usage) Usage(ctx context.Context, period stats.Period) (stats.FeatureUsage, error) {
	return stats.QueryUsage(ctx, u.db.Q(ctx), `SELECT user_id, COUNT(*) AS events FROM connections
		WHERE created_at >= @start AND created_at < @end GROUP BY user_id`, period)
}
