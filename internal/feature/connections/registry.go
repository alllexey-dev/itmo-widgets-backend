package connections

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"sync"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// registry is the registry of client apps (docs/contracts/connections.md#registry), cached in process memory: loaded
// on first use, again after every write commits and every minute (J10, a Local job), so another instance sees an
// admin change within a minute. Only the owner writes it, through the admin routes; pairing and the devices page
// read it.
type registry struct {
	store *store
	db    *db.DB
	clock clock.Clock
	log   *slog.Logger

	mu    sync.Mutex
	cache map[string]ports.ConnectionClient
	order []string
}

const (
	maxClientName    = 60
	maxClientURL     = 200
	maxClientPurpose = 200
	maxClientPerUser = 100
)

var (
	clientIDPattern = whole(`[a-z0-9][a-z0-9-]{0,63}`)
	kidPattern      = whole(`[A-Za-z0-9._-]{1,64}`)
)

// reload reads the registry again. It reads outside the caller's transaction, so a rolled-back write never lands
// in the cache.
func (r *registry) reload(ctx context.Context) error {
	var all []ports.ConnectionClient
	err := r.db.InNewReadTx(db.NoTx(ctx), func(ctx context.Context) error {
		var err error
		all, err = r.store.allClients(ctx)
		return err
	})
	if err != nil {
		return err
	}
	cache := make(map[string]ports.ConnectionClient, len(all))
	order := make([]string, 0, len(all))
	for _, c := range all {
		cache[c.ID] = c
		order = append(order, c.ID)
	}
	r.mu.Lock()
	r.cache, r.order = cache, order
	r.mu.Unlock()
	return nil
}

// loaded reads the registry on the first use. Whoever will ask for a client inside a transaction calls it before that
// transaction begins: the read takes a connection of its own, and enough transactions that each hold one and wait for
// a second leave the pool with none.
func (r *registry) loaded(ctx context.Context) error {
	r.mu.Lock()
	ready := r.cache != nil
	r.mu.Unlock()
	if ready {
		return nil
	}
	return r.reload(ctx)
}

// all is every entry, oldest first.
func (r *registry) all(ctx context.Context) ([]ports.ConnectionClient, error) {
	if err := r.loaded(ctx); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ports.ConnectionClient, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, cloneClient(r.cache[id]))
	}
	return out, nil
}

// find is the entry of id, nil when there is none.
func (r *registry) find(ctx context.Context, id string) (*ports.ConnectionClient, error) {
	if err := r.loaded(ctx); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.cache[id]
	if !ok {
		return nil, nil
	}
	clone := cloneClient(c)
	return &clone, nil
}

// get is the entry a stored row names; the foreign key keeps it present. A miss reloads once: another instance may
// have registered it within the last minute.
func (r *registry) get(ctx context.Context, id string) (*ports.ConnectionClient, error) {
	c, err := r.find(ctx, id)
	if err != nil || c != nil {
		return c, err
	}
	if err := r.reload(ctx); err != nil {
		return nil, err
	}
	if c, err = r.find(ctx, id); err != nil {
		return nil, err
	}
	if c == nil {
		return nil, fmt.Errorf("connections: client %s is not registered", id)
	}
	return c, nil
}

func cloneClient(c ports.ConnectionClient) ports.ConnectionClient {
	c.Grants = slices.Clone(c.Grants)
	c.Keys = slices.Clone(c.Keys)
	return c
}

// save inserts or replaces client with its grants as a whole, after validateClient. The kind of an existing entry
// never changes: its connections are counted and routed by it. Suspending revokes every live connection of the
// client and ends its pending challenges in the same transaction. The cache reloads after the commit.
func (r *registry) save(ctx context.Context, client ports.ConnectionClient) (ports.SavedClient, error) {
	var saved ports.SavedClient
	err := r.db.InTx(ctx, func(ctx context.Context) error {
		if err := validateClient(&client); err != nil {
			return err
		}
		locked, err := r.store.lockClient(ctx, client.ID)
		if err != nil {
			return err
		}
		var existing *ports.ConnectionClient
		if locked {
			all, err := r.store.allClients(ctx)
			if err != nil {
				return err
			}
			for i := range all {
				if all[i].ID == client.ID {
					existing = &all[i]
				}
			}
		}
		if existing != nil && existing.Kind != client.Kind {
			return apierr.InvalidRequestDataf("The kind of a registered client never changes")
		}
		now := r.clock.Now()
		if err := r.store.upsertClient(ctx, &client, now); err != nil {
			return err
		}
		var revoked int64
		if client.Status == wire.ClientStatusSuspended {
			legacy := legacyKindName(client.ID)
			if revoked, err = r.store.revokeLiveOfClient(ctx, client.ID, legacy, now); err != nil {
				return err
			}
			if err := r.store.expireForClient(ctx, client.ID, legacy); err != nil {
				return err
			}
		}
		if client.ID == deliveryClient {
			if err := r.store.cancelDisallowedDeliveries(ctx); err != nil {
				return err
			}
		}
		db.AfterCommit(ctx, func() {
			if err := r.reload(context.WithoutCancel(ctx)); err != nil {
				r.log.Error("connection client registry reload failed", "error", apierr.Describe(err))
			}
		})
		created := now
		if existing != nil {
			created = existing.CreatedAt
		}
		action := "created"
		if existing != nil {
			action = "updated"
		}
		r.log.Info("connection client saved", "client", client.ID, "action", action, "revoked", revoked)
		client.CreatedAt, client.UpdatedAt = created, now
		saved = ports.SavedClient{Client: client, Created: existing == nil, RevokedConnections: int(revoked)}
		return nil
	})
	return saved, err
}

// validateClient holds the rules of an entry (400 invalid_request_data): a slug id, a name of 1-60 characters,
// https links, a positive cap, known grant ids each at most once, at least one widgets grant or identity, the grant
// policy, and keys only for a confidential client, each a distinct kid with a raw 32-byte Ed25519 public key. A
// confidential client without keys is stored but cannot pair.
func validateClient(c *ports.ConnectionClient) error {
	if !clientIDPattern.MatchString(c.ID) {
		return apierr.InvalidRequestDataf("id is 1-64 characters of a-z, 0-9 and -, not starting with -")
	}
	if c.ReturnURL != nil {
		if err := httpsURL(*c.ReturnURL, "returnUrl"); err != nil {
			return err
		}
	}
	if c.Auth == wire.ClientAuthPublic && len(c.Keys) > 0 {
		return apierr.InvalidRequestDataf("A public client has no keys")
	}
	kids := make([]string, 0, len(c.Keys))
	for _, k := range c.Keys {
		kids = append(kids, k.Kid)
	}
	if len(distinct(kids)) != len(kids) {
		return apierr.InvalidRequestDataf("Each key kid at most once")
	}
	for _, k := range c.Keys {
		if !kidPattern.MatchString(k.Kid) {
			return apierr.InvalidRequestDataf("kid is 1-64 characters of A-Z, a-z, 0-9, ., _ and -")
		}
		if _, ok := publicKeyOf(k.PublicKey); !ok {
			return apierr.InvalidRequestDataf("publicKey is base64url without padding of a raw 32-byte Ed25519 key")
		}
	}
	if name, err := cleanText(c.Name, maxClientName, "name"); err != nil {
		return err
	} else if name == nil || *name != c.Name {
		return apierr.InvalidRequestDataf("name must be 1-%d characters, trimmed", maxClientName)
	}
	if c.Homepage != nil {
		if err := httpsURL(*c.Homepage, "homepage"); err != nil {
			return err
		}
	}
	if c.IconURL != nil {
		if err := httpsURL(*c.IconURL, "iconUrl"); err != nil {
			return err
		}
	}
	if c.MaxPerUser != nil && (*c.MaxPerUser < 1 || *c.MaxPerUser > maxClientPerUser) {
		return apierr.InvalidRequestDataf("maxPerUser must be 1 to %d or null", maxClientPerUser)
	}
	ids := make([]string, 0, len(c.Grants))
	for _, g := range c.Grants {
		ids = append(ids, g.ID)
		if mustBeOptional(g.ID) && g.Required {
			return apierr.InvalidRequestDataf("Watch grants and itmo:sso must be optional")
		}
		if g.RequestedByDefault && (g.ID == widgetsGrant(wire.ConnectionScopeWatchBars) || g.ID == grantItmoSSO) {
			return apierr.InvalidRequestDataf("SSO and BARS require an explicit choice")
		}
	}
	if len(distinct(ids)) != len(ids) {
		return apierr.InvalidRequestDataf("Each grant at most once")
	}
	for _, id := range ids {
		if !isKnownGrant(id) {
			return apierr.InvalidRequestDataf("Unknown grant id")
		}
	}
	if !slices.ContainsFunc(ids, isWidgetsGrant) {
		return apierr.InvalidRequestDataf("A client needs at least one widgets grant or identity")
	}
	for _, g := range c.Grants {
		if g.Purpose == nil {
			continue
		}
		if purpose, err := cleanText(*g.Purpose, maxClientPurpose, "purpose"); err != nil {
			return err
		} else if purpose == nil || *purpose != *g.Purpose {
			return apierr.InvalidRequestDataf("purpose must be 1-%d characters, trimmed, or null", maxClientPurpose)
		}
	}
	if v := policyViolation(c, ids); v != "" {
		return apierr.InvalidRequestDataf("%s", v)
	}
	return nil
}

// httpsURL: an https URL with a host, at most maxClientURL characters.
func httpsURL(value, field string) error {
	u, err := url.Parse(value)
	if utf16Len(value) > maxClientURL || err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return apierr.InvalidRequestDataf("%s must be an https URL of at most %d characters", field, maxClientURL)
	}
	return nil
}
