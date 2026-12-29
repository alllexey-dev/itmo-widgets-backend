package connections

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/ratelimit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	eventsPerMinute = 120
	routesPerMinute = 60
	// lastUsedStep: the last use is written at most this often.
	lastUsedStep = 5 * time.Minute
)

// access tells whether a client type is on for a user: agents and MCP for everyone while AGENT_ENABLED and
// MCP_ENABLED hold; the web and registered apps always (a suspended app cannot pair at all). The stored per-user
// agent grant of the closed beta decides nothing.
type access struct {
	cfg config.Connections
}

func (a access) enabled(client wire.ClientType) bool {
	switch client {
	case wire.ClientTypeAgent:
		return a.cfg.AgentEnabled
	case wire.ClientTypeMcp:
		return a.cfg.MCPEnabled
	}
	return true
}

// resolver is auth.ConnectionResolver and auth.ClientSessions: connection tokens per request (only SHA-256 hashes
// are stored), the route policy, access and rate limits, and the client_session rule of the ITMO.ID filter.
type resolver struct {
	db     *db.DB
	store  *store
	access access
	cfg    config.Connections
	clock  clock.Clock
	log    *slog.Logger
	events *ratelimit.Window
	routes *ratelimit.Window
}

func newResolver(d *db.DB, s *store, cfg config.Connections, c clock.Clock, log *slog.Logger) *resolver {
	return &resolver{
		db: d, store: s, access: access{cfg}, cfg: cfg, clock: c, log: log,
		events: ratelimit.NewWindow(eventsPerMinute, time.Minute, c),
		routes: ratelimit.NewWindow(routesPerMinute, time.Minute, c),
	}
}

// Resolve is the token's caller, nil when the token is unknown, revoked or idle. An idle web connection is revoked on
// the spot; the last use is touched at most every five minutes.
func (r *resolver) Resolve(ctx context.Context, token string) (*auth.Connection, error) {
	secret, ok := strings.CutPrefix(token, auth.TokenPrefix)
	if !ok || !wellFormedSecret(secret) {
		return nil, nil
	}
	var out *auth.Connection
	err := r.db.InTx(ctx, func(ctx context.Context) error {
		c, err := r.store.activeByHash(ctx, sha256Hex(token))
		if err != nil || c == nil {
			return err
		}
		now := r.clock.Now()
		if c.Client == wire.ClientTypeWeb {
			last := c.ApprovedAt
			if c.LastUsedAt != nil {
				last = *c.LastUsedAt
			}
			if !last.Add(r.cfg.WebIdle).After(now) {
				r.log.Info("idle web connection revoked", "connection", c.ID, "user", c.UserID, "idle", r.cfg.WebIdle.String())
				return r.store.revoke(ctx, c.ID, now)
			}
		}
		if err := r.store.touch(ctx, c.ID, now, now.Add(-lastUsedStep)); err != nil {
			return err
		}
		scopes := []string{}
		for _, s := range c.scopeSet() {
			scopes = append(scopes, string(s))
		}
		out = &auth.Connection{
			UserID: c.UserID, ConnectionID: c.ID, Client: string(c.Client), Name: c.Name, Scopes: scopes,
			ApprovedAt: c.ApprovedAt, FreshForAdmin: c.ApprovedAt.Add(r.cfg.AdminMaxAge).After(now),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Decide applies access, the route policy and the rate limit: a client type that is off is refused before the route
// is looked at, except for the connection ending itself; the web has no rate limit.
func (r *resolver) Decide(_ context.Context, c *auth.Connection, method, path string) (auth.Decision, error) {
	client := wire.ClientType(c.Client)
	var scopes []wire.ConnectionScope
	for _, s := range c.Scopes {
		if scope, ok := scopeOf(s); ok {
			scopes = append(scopes, scope)
		}
	}
	rt := permitted(client, scopes, method, path)
	if (rt == nil || !rt.selfRevoke) && !r.access.enabled(client) {
		return auth.Disabled, nil
	}
	if rt == nil {
		return auth.Denied, nil
	}
	if client == wire.ClientTypeWeb {
		return auth.Allowed, nil
	}
	limiter := r.routes
	if rt.events {
		limiter = r.events
	}
	if !limiter.Allow(c.ConnectionID.String()) {
		return auth.RateLimited, nil
	}
	return auth.Allowed, nil
}

// IsClientSession tells whether sid is an ITMO.ID session of a client of the person with this ISU number. The answer
// stays yes after a disconnect, a renewal or the deletion of the account, until the session's tokens are over.
func (r *resolver) IsClientSession(ctx context.Context, sid string, isu int) (bool, error) {
	var ok bool
	err := r.db.InReadTx(ctx, func(ctx context.Context) error {
		var err error
		ok, err = r.store.existsSession(ctx, sid, isu, r.clock.Now())
		return err
	})
	return ok, err
}
