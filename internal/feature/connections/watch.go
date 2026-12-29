package connections

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Older protocol-2 phones select optional Widgets grants by default and cannot
// round-trip new scope IDs. The flag negotiates the UI, never authorisation.
type watchKey struct{}

func phoneContext(r *http.Request) context.Context {
	ctx := withLanguage(r.Context(), r)
	if values := r.URL.Query()["watch"]; len(values) == 1 && values[0] == "1" {
		return context.WithValue(ctx, watchKey{}, true)
	}
	return ctx
}

func knowsWatch(ctx context.Context) bool {
	return ctx.Value(watchKey{}) == true
}

func (ch *challenge) requireWatchPhone(ctx context.Context) error {
	watch := slices.ContainsFunc(ch.scopeSet(), isWatch)
	if ch.RequestedGrants != nil {
		// During a rolling upgrade the node that created a challenge may have
		// stored a new grant id but omitted it from its legacy scopes column.
		requested, err := parseRequested(ch.RequestedGrants)
		if err != nil {
			return err
		}
		agentID, _ := legacyClientID(wire.ClientTypeAgent)
		for _, grant := range requested {
			scope, _ := grantScope(grant.ID)
			agentSSO := grant.ID == grantItmoSSO && ch.Client == wire.ClientTypeAgent && ch.registryID() == agentID
			if grant.Required && (isWatch(scope) || agentSSO) {
				return apierr.UpdateRequiredf("Create a new pairing with optional grants")
			}
			watch = watch || isWatch(scope)
		}
	}
	// A renewal lists scopes already held, not a request for new ones.
	if ch.Kind == wire.PairKindConnect && watch && (ch.Protocol != protocol2 || !knowsWatch(ctx)) {
		return apierr.UpdateRequiredf("Update the app to approve watch access")
	}
	return nil
}

// Lock the registry after the owner but before the connection, as for a
// suspension. Read grants only after acquiring the lock: a concurrent writer
// may have replaced them while the first statement was waiting.
func (s *service) lockWatchRegistry(ctx context.Context, needsSSO bool) error {
	id, _ := legacyClientID(wire.ClientTypeAgent)
	active, err := s.store.lockWatchClient(ctx, id)
	if err != nil {
		return err
	}
	if !active || !s.access.enabled(wire.ClientTypeAgent) {
		return apierr.PermissionDeniedf("This agent is unavailable")
	}
	if needsSSO {
		grants, err := s.store.watchGrants(ctx, id)
		if err != nil {
			return err
		}
		if !slices.Contains(grants, grantItmoSSO) {
			return apierr.PermissionDeniedf("This agent cannot receive SSO")
		}
	}
	return nil
}

func isWatch(scope wire.ConnectionScope) bool {
	_, ok := watchDependency(scope)
	return ok
}

// Every accepted signal kind must have an explicit dependency rule.
func watchDependency(scope wire.ConnectionScope) (string, bool) {
	switch scope {
	case wire.ConnectionScopeWatchSchedule, wire.ConnectionScopeWatchMarks, wire.ConnectionScopeWatchQR:
		return grantItmoRefresh, true
	case wire.ConnectionScopeWatchBars:
		return grantItmoSSO, true
	}
	return "", false
}

func watchAgent(c *ports.ConnectionClient) bool {
	id, _ := legacyClientID(wire.ClientTypeAgent)
	return c.ID == id && c.Kind == wire.ClientTypeAgent && c.Deployment == wire.ClientDeploymentSelfHosted
}

// mustBeOptional: a watch grant and full ITMO.ID access are always the owner's explicit choice, whoever asks. The
// app shows a required grant as a switch that is on and cannot be turned off.
func mustBeOptional(id string) bool {
	scope, ok := grantScope(id)
	return (ok && isWatch(scope)) || id == grantItmoSSO
}

// usableWatch rechecks the registry, not its minute-old cache. At CONNECT the
// phone has just sealed the session; only later can the agent report status OK.
func (s *service) usableWatch(ctx context.Context, c *connection, scopes []wire.ConnectionScope, requireOK bool) ([]wire.ConnectionScope, error) {
	id, _ := legacyClientID(wire.ClientTypeAgent)
	if c.ClientID == nil || *c.ClientID != id || c.Client != wire.ClientTypeAgent || c.RevokedAt != nil ||
		!s.access.enabled(c.Client) || (requireOK && c.TokenHash == nil) || !slices.ContainsFunc(scopes, isWatch) {
		return nil, nil
	}
	grants, err := s.store.watchGrants(ctx, id)
	if err != nil {
		return nil, err
	}
	var allowed []wire.ConnectionScope
	for _, scope := range scopes {
		dep, ok := watchDependency(scope)
		if !ok || !slices.Contains(grants, widgetsGrant(scope)) {
			continue
		}
		if !slices.Contains(grants, dep) || !slices.Contains(c.ItmoGrants, dep) ||
			c.ItmoSid == nil || c.ItmoEndedAt != nil || c.ItmoExpiresAt == nil || !c.ItmoExpiresAt.After(s.clock.Now()) ||
			c.ItmoStatus == wire.ItmoStatusClosed || (requireOK && c.ItmoStatus != wire.ItmoStatusOk) {
			continue
		}
		allowed = append(allowed, scope)
	}
	return allowed, nil
}

func (s *service) requireWatch(ctx context.Context, c *connection, scopes []wire.ConnectionScope, requireOK bool) error {
	allowed, err := s.usableWatch(ctx, c, scopes, requireOK)
	if err != nil {
		return err
	}
	for _, scope := range scopes {
		if isWatch(scope) && !slices.Contains(allowed, scope) {
			return apierr.PermissionDeniedf("Watch access is not available for this connection")
		}
	}
	return nil
}

// Preserve future scopes this version cannot name, without accepting new unknown
// scopes from a request. Unaware callers also leave the watch grants alone.
func updatedScopes(stored string, selected []wire.ConnectionScope, aware bool) string {
	known := slices.Clone(selected)
	var unknown []string
	for _, part := range strings.Split(stored, ",") {
		if scope, ok := scopeOf(part); !ok {
			if part != "" {
				unknown = append(unknown, part)
			}
		} else if !aware && isWatch(scope) {
			known = append(known, scope)
		}
	}
	return strings.Join(append([]string{formatScopes(known)}, unknown...), ",")
}

// Only retain BARS alongside a live SSO grant. Apply the same rule to every
// saved session, including pairing, status and replacement acknowledgements.
func (c *connection) reconcileBarsWatch() {
	if c.ItmoStatus != wire.ItmoStatusClosed && c.ItmoSid != nil && c.ItmoEndedAt == nil && slices.Contains(c.ItmoGrants, grantItmoSSO) {
		return
	}
	c.Scopes = strings.Join(slices.DeleteFunc(strings.Split(c.Scopes, ","), func(s string) bool {
		return s == string(wire.ConnectionScopeWatchBars)
	}), ",")
}
