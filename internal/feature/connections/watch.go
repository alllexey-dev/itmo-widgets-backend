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
	if ch.Kind == wire.PairKindConnect && slices.ContainsFunc(ch.scopeSet(), isWatch) &&
		(ch.Protocol != protocol2 || !knowsWatch(ctx)) {
		return apierr.UpdateRequiredf("Update the app to approve watch access")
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

func mustBeOptional(c *ports.ConnectionClient, id string) bool {
	scope, ok := grantScope(id)
	return (ok && isWatch(scope)) || (watchAgent(c) && id == grantItmoSSO)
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
