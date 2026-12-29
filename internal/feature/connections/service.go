package connections

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// service is the devices page (docs/contracts/connections.md#devices): the caller's connections and app installs,
// scopes, revocation, the phone's report that it ended a revoked client's ITMO.ID session or took a live client's
// ITMO access back, an install's sign-out and a client's own status. Logs carry ids only.
type service struct {
	db          *db.DB
	store       *store
	registry    *registry
	access      access
	cfg         config.Connections
	clock       clock.Clock
	log         *slog.Logger
	pushDevices ports.InstallDevices
	installs    ports.ClientInstalls
	locker      ports.UserLocker
}

func connectionNotFound() error { return apierr.NotFoundf("Connection not found") }

// devices is the devices page; currentInstall is the calling app install (X-Client install), nil for the web.
func (s *service) devices(ctx context.Context, userID uuid.UUID, currentInstall *uuid.UUID) (wire.UserDevices, error) {
	var out wire.UserDevices
	if err := s.registry.loaded(ctx); err != nil {
		return out, err
	}
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		pushDevices, err := s.pushDevices.DevicesByInstall(ctx, userID)
		if err != nil {
			return err
		}
		instances, err := s.installs.Installs(ctx, userID)
		if err != nil {
			return err
		}
		out.Installs = []wire.InstallInfo{}
		for _, in := range instances {
			info := wire.InstallInfo{
				InstanceID: in.InstanceID, Platform: wire.AppPlatform(in.Kind), OS: in.OS, Version: in.Version,
				FirstSeenAt: jsonx.NewInstant(in.FirstSeenAt), LastSeenAt: jsonx.NewInstant(in.LastSeenAt),
				SignedOutAt: jsonx.InstantPtr(in.PushSignedOutAt), Sid: in.ItmoSid,
				Current: currentInstall != nil && in.InstanceID == *currentInstall,
			}
			if d, ok := pushDevices[in.InstanceID]; ok {
				name := d.DeviceName
				info.DeviceName = &name
				info.PushEnabled = d.PushProvider == ports.PushProviderFCM && d.AlertsAllowed
			}
			out.Installs = append(out.Installs, info)
		}
		listed, err := s.store.listed(ctx, userID)
		if err != nil {
			return err
		}
		out.Connections = []wire.ConnectionInfo{}
		for _, c := range listed {
			info, err := s.info(ctx, c, false)
			if err != nil {
				return err
			}
			out.Connections = append(out.Connections, info)
		}
		slices.SortStableFunc(out.Connections, func(a, b wire.ConnectionInfo) int {
			return seenAt(b).Compare(seenAt(a))
		})
		return nil
	})
	return out, err
}

func seenAt(c wire.ConnectionInfo) time.Time {
	if c.LastUsedAt != nil {
		return c.LastUsedAt.Time
	}
	return c.ApprovedAt.Time
}

// get is the connection of id as the client reads it.
func (s *service) get(ctx context.Context, id uuid.UUID) (wire.ConnectionInfo, error) {
	var out wire.ConnectionInfo
	if err := s.registry.loaded(ctx); err != nil {
		return out, err
	}
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		c, err := s.store.connection(ctx, id)
		if err != nil {
			return err
		}
		if c == nil {
			return connectionNotFound()
		}
		out, err = s.info(ctx, c, true)
		return err
	})
	return out, err
}

// live is the caller's live connection locked for a change; 404 for anything not the caller's or already ended.
func (s *service) live(ctx context.Context, userID, id uuid.UUID) (*connection, error) {
	c, err := s.store.connectionForUpdate(ctx, id)
	if err != nil {
		return nil, err
	}
	if c == nil || c.UserID != userID || c.RevokedAt != nil {
		return nil, connectionNotFound()
	}
	return c, nil
}

// owned is the caller's connection, live or not, locked for a change.
func (s *service) owned(ctx context.Context, userID, id uuid.UUID) (*connection, error) {
	c, err := s.store.connectionForUpdate(ctx, id)
	if err != nil {
		return nil, err
	}
	if c == nil || c.UserID != userID {
		return nil, connectionNotFound()
	}
	return c, nil
}

// updateScopes: narrowing applies to any caller, widening only for mayWiden (the app); always within the client's
// registry scopes or ones the connection already holds. A connection that holds no scope (identity alone) has
// nothing to change.
func (s *service) updateScopes(ctx context.Context, userID, id uuid.UUID, scopes []wire.ConnectionScope, mayWiden bool) (wire.ConnectionInfo, error) {
	var out wire.ConnectionInfo
	if err := s.registry.loaded(ctx); err != nil {
		return out, err
	}
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if slices.ContainsFunc(scopes, isWatch) && !knowsWatch(ctx) {
			return apierr.UpdateRequiredf("Update the app to manage watch access")
		}
		// Serialize grade access changes with an agent reading the current sheet plan.
		if knowsWatch(ctx) {
			found, err := s.locker.LockByID(ctx, userID)
			if err != nil {
				return err
			}
			if !found {
				return connectionNotFound()
			}
		}
		// Owner -> registry -> connection, as for approval. Even while the
		// feature is paused the owner may keep or revoke an existing grant.
		var active bool
		if slices.ContainsFunc(scopes, isWatch) {
			agentID, _ := legacyClientID(wire.ClientTypeAgent)
			var err error
			active, err = s.store.lockWatchClient(ctx, agentID)
			if err != nil {
				return err
			}
		}
		c, err := s.live(ctx, userID, id)
		if err != nil {
			return err
		}
		held := c.scopeSet()
		if len(held) == 0 {
			return apierr.InvalidRequestDataf("This connection holds no scope to change")
		}
		client, err := s.registry.get(ctx, c.registryID())
		if err != nil {
			return err
		}
		allowed := append(clientScopes(client), held...)
		if len(scopes) == 0 || !containsAll(allowed, scopes) {
			return apierr.InvalidRequestDataf("scopes must be non-empty and within %s's allowed scopes", c.Client)
		}
		if !mayWiden && !containsAll(held, scopes) {
			return apierr.PermissionDeniedf("Scopes are widened from the app")
		}
		var added []wire.ConnectionScope
		for _, sc := range scopes {
			if isWatch(sc) && !slices.Contains(held, sc) {
				added = append(added, sc)
			}
		}
		if len(added) != 0 && !active {
			return apierr.PermissionDeniedf("This agent is unavailable")
		}
		if err := s.requireWatch(ctx, c, added, true); err != nil {
			return err
		}
		c.Scopes = updatedScopes(c.Scopes, scopes, knowsWatch(ctx))
		if utf16Len(c.Scopes) > maxStoredScopes {
			return apierr.InvalidRequestDataf("Too many scopes")
		}
		if err := s.store.saveConnection(ctx, c); err != nil {
			return err
		}
		s.log.Info("connection scopes changed", "connection", id, "user", userID)
		out, err = s.info(ctx, c, false)
		return err
	})
	return out, err
}

// revoke ends Backend access at once and the connection's pending renewals; 404 for anything not the caller's or
// already ended.
func (s *service) revoke(ctx context.Context, userID, id uuid.UUID) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		c, err := s.live(ctx, userID, id)
		if err != nil {
			return err
		}
		return s.end(ctx, c)
	})
}

// end revokes a live, locked connection.
func (s *service) end(ctx context.Context, c *connection) error {
	now := s.clock.Now()
	c.RevokedAt = &now
	if err := s.store.saveConnection(ctx, c); err != nil {
		return err
	}
	if err := s.store.expireForConnection(ctx, c.ID); err != nil {
		return err
	}
	if err := s.store.cancelDelivery(ctx, c.ID); err != nil {
		return err
	}
	s.log.Info("connection revoked", "connection", c.ID, "user", c.UserID)
	return nil
}

// RevokeOfClient is ports.ClientConnections.
func (s *service) RevokeOfClient(ctx context.Context, userID uuid.UUID, clientID string) (int, error) {
	if err := db.MustTx(ctx); err != nil {
		return 0, err
	}
	live, err := s.store.liveOfClientForUpdate(ctx, userID, clientID, legacyKindName(clientID))
	if err != nil {
		return 0, err
	}
	for _, c := range live {
		if err := s.end(ctx, c); err != nil {
			return 0, err
		}
	}
	return len(live), nil
}

// itmoEnded: the phone ended a revoked connection's ITMO.ID session; Backend forgets its id. Repeating it is a no-op.
func (s *service) itmoEnded(ctx context.Context, userID, id uuid.UUID) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		c, err := s.owned(ctx, userID, id)
		if err != nil {
			return err
		}
		if c.RevokedAt == nil {
			return apierr.BusinessRulef("Disconnect the client before ending its ITMO.ID session")
		}
		if c.ItmoEndedAt == nil {
			now := s.clock.Now()
			c.ItmoEndedAt = &now
		}
		c.ItmoSid = nil
		if err := s.store.saveConnection(ctx, c); err != nil {
			return err
		}
		s.log.Info("connection ITMO.ID session ended", "connection", id, "user", userID)
		return nil
	})
}

// itmoClosed: the phone ended a live connection's ITMO.ID session; the connection stays, with no ITMO grant and no
// session until a renewal brings them back. 409 for a revoked connection. Repeating it is a no-op.
func (s *service) itmoClosed(ctx context.Context, userID, id uuid.UUID) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		c, err := s.owned(ctx, userID, id)
		if err != nil {
			return err
		}
		if c.RevokedAt != nil {
			return apierr.BusinessRulef("The client is disconnected; report the ended session instead")
		}
		if c.DeliveryPairingID != nil {
			return ErrDeliveryExactSession
		}
		return s.closeSession(ctx, c)
	})
}

func (s *service) closeSession(ctx context.Context, c *connection) error {
	if err := s.store.cancelDelivery(ctx, c.ID); err != nil {
		return err
	}
	c.ItmoStatus = wire.ItmoStatusClosed
	c.ItmoGrants = []string{}
	if c.ItmoSid != nil {
		now := s.clock.Now()
		c.ItmoEndedAt = &now
	}
	c.ItmoSid, c.ItmoExpiresAt = nil, nil
	if err := s.store.saveConnection(ctx, c); err != nil {
		return err
	}
	s.log.Info("connection ITMO access taken back", "connection", c.ID, "user", c.UserID)
	return nil
}

// reportStatus is PUT /api/client/status: the ITMO session state at once, the version when it is sent.
func (s *service) reportStatus(ctx context.Context, id uuid.UUID, itmo wire.ItmoStatus, version *string) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		c, err := s.store.connectionForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if c == nil {
			return connectionNotFound()
		}
		c.ItmoStatus = itmo
		if version != nil {
			v, err := cleanText(*version, maxVersion, "version")
			if err != nil {
				return err
			}
			c.Version = v
		}
		return s.store.saveConnection(ctx, c)
	})
}

// signOutInstall signs another install of the caller out of pushes; its ITMO.ID session is the phone's to end. An
// install whose registration this dropped is marked until it registers again; one that had no registration keeps
// its state, so the mark always means "turned off from another device".
func (s *service) signOutInstall(ctx context.Context, userID, instanceID uuid.UUID, currentInstall *uuid.UUID) error {
	if currentInstall != nil && instanceID == *currentInstall {
		return apierr.InvalidRequestDataf("Sign this install out in the app instead")
	}
	return s.db.InTx(ctx, func(ctx context.Context) error {
		instances, err := s.installs.Installs(ctx, userID)
		if err != nil {
			return err
		}
		known := slices.ContainsFunc(instances, func(in ports.ClientInstall) bool { return in.InstanceID == instanceID })
		n, err := s.pushDevices.UnregisterInstall(ctx, userID, instanceID)
		if err != nil {
			return err
		}
		dropped := n > 0
		if !dropped && !known {
			return apierr.NotFoundf("Install not found")
		}
		if dropped {
			if err := s.installs.MarkPushSignedOut(ctx, userID, instanceID); err != nil {
				return err
			}
		}
		s.log.Info("install signed out of pushes", "install", instanceID, "user", userID)
		return nil
	})
}

// info is ConnectionInfo: the registry's scopes of the client in order, then any it holds that the registry
// dropped. Only Devices needs the saved choices even when a session has expired;
// claim and client/me must continue to report only usable watch grants.
func (s *service) info(ctx context.Context, c *connection, asClient bool) (wire.ConnectionInfo, error) {
	client, err := s.registry.get(ctx, c.registryID())
	if err != nil {
		return wire.ConnectionInfo{}, err
	}
	held := c.scopeSet()
	listed := distinct(append(clientScopes(client), sortScopes(held)...))
	var allowed []wire.ConnectionScope
	showSaved := !asClient && knowsWatch(ctx)
	if asClient || showSaved {
		allowed, err = s.usableWatch(ctx, c, listed, !asClient)
		if err != nil {
			return wire.ConnectionInfo{}, err
		}
	}
	scopes := make([]wire.ScopeGrant, 0, len(listed))
	for _, sc := range listed {
		granted := slices.Contains(held, sc)
		if isWatch(sc) && !slices.Contains(allowed, sc) && !(granted && showSaved) {
			continue
		}
		scopes = append(scopes, wire.ScopeGrant{Scope: scopeInfo(ctx, sc), Granted: granted})
	}
	var lastUsed *time.Time
	for _, t := range []*time.Time{c.LastUsedAt, c.LastPollAt} {
		if t != nil && (lastUsed == nil || t.After(*lastUsed)) {
			lastUsed = t
		}
	}
	var itmo *wire.ItmoSession
	if c.ItmoSid != nil {
		expires := time.Time{}
		if c.ItmoExpiresAt != nil {
			expires = *c.ItmoExpiresAt
		}
		itmo = &wire.ItmoSession{Sid: *c.ItmoSid, ExpiresAt: jsonx.NewInstant(expires)}
	}
	return wire.ConnectionInfo{
		ID: c.ID, Client: c.Client, Name: c.Name, Version: c.Version, Platform: c.Platform, Scopes: scopes,
		CreatedAt: jsonx.NewInstant(c.CreatedAt), ApprovedAt: jsonx.NewInstant(c.ApprovedAt),
		LastUsedAt: jsonx.InstantPtr(lastUsed), Live: s.listLive(c), Itmo: itmo, ItmoStatus: c.ItmoStatus,
		RevokedAt: jsonx.InstantPtr(c.RevokedAt), ClientID: client.ID, App: appInfo(client),
		ItmoGrants: slices.Clone(nonNil(c.ItmoGrants)), Identity: c.Identity,
	}, nil
}

// appInfo is a registry entry as the phone shows it; a confidential client proves itself with its key, so it is
// verified.
func appInfo(c *ports.ConnectionClient) wire.ClientAppInfo {
	return wire.ClientAppInfo{
		ID: c.ID, Name: c.Name, Homepage: c.Homepage, IconURL: c.IconURL, Deployment: c.Deployment,
		Verified: c.Auth == wire.ClientAuthConfidential, ReturnURL: c.ReturnURL,
	}
}

// listLive is the liveness of lists: an agent that polled within the window, for any of its scopes.
func (s *service) listLive(c *connection) bool {
	return c.Client == wire.ClientTypeAgent && c.RevokedAt == nil && c.LastPollAt != nil &&
		c.LastPollAt.After(s.clock.Now().Add(-s.cfg.Liveness))
}

// isLive tells whether a user's agent takes events of scope now: an agent with the scope polled within the liveness
// window and, for sport, its last poll said itmo=ok, so attempts never go to an agent that cannot book.
func (s *service) isLive(ctx context.Context, userID uuid.UUID, scope wire.ConnectionScope) (bool, error) {
	var live bool
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		agents, err := s.store.agentsPolledSince(ctx, userID, s.clock.Now().Add(-s.cfg.Liveness))
		if err != nil {
			return err
		}
		for _, c := range agents {
			if s.listLive(c) && slices.Contains(c.scopeSet(), scope) &&
				(scope != wire.ConnectionScopeSport || c.ItmoStatus == wire.ItmoStatusOk) {
				live = true
				break
			}
		}
		return nil
	})
	return live && s.access.enabled(wire.ClientTypeAgent), err
}
