package connections

import (
	"slices"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestWatchOwnerEditOfInactiveSession(t *testing.T) {
	t.Run("session closed", func(t *testing.T) { checkInactiveEdit(t, false) })
	t.Run("agent paused", func(t *testing.T) { checkInactiveEdit(t, true) })
}

func checkInactiveEdit(t *testing.T, paused bool) {
	h := signalSetup(t)
	user := h.user()
	h.save(watchRegistry(h.harness))
	_, id := h.agent(user, "sport,friends:read,watch:marks,watch:qr")
	ctx := watchContext()
	if paused {
		h.m.service.access.cfg.AgentEnabled = false
	} else {
		must(t, h.m.service.itmoClosed(ctx, user, id))
	}

	devices, err := h.m.service.devices(ctx, user, nil)
	must(t, err)
	var keep []wire.ConnectionScope
	for _, row := range devices.Connections[0].Scopes {
		if isWatch(row.Scope.ID) && !row.Granted {
			t.Fatal("inactive watch access offered")
		}
		if row.Granted && row.Scope.ID != wire.ConnectionScopeFriendsRead {
			keep = append(keep, row.Scope.ID)
		}
	}
	// Toggle off Friends from exactly what Devices showed. The session can
	// be renewed, so its inactive watch choices must not disappear as well.
	_, err = h.m.service.updateScopes(ctx, user, id, keep, true)
	must(t, err)
	if h.scopes(id) != "sport,watch:marks,watch:qr" {
		t.Fatal("editing Friends lost inactive watch choices", h.scopes(id))
	}
	info, err := h.m.service.get(ctx, id)
	must(t, err)
	if slices.ContainsFunc(info.Scopes, func(row wire.ScopeGrant) bool { return isWatch(row.Scope.ID) }) {
		t.Fatal("the agent saw inactive access")
	}
	reduced := []wire.ConnectionScope{wire.ConnectionScopeSport, wire.ConnectionScopeWatchQR}
	_, err = h.m.service.updateScopes(ctx, user, id, reduced, true)
	must(t, err)
	if h.scopes(id) != "sport,watch:qr" {
		t.Fatal("explicitly removed watch access survived")
	}
	_, err = h.m.service.updateScopes(ctx, user, id, keep, true)
	wantCode(t, err, apierr.PermissionDenied)
	if h.scopes(id) != "sport,watch:qr" {
		t.Fatal("a stale edit restored inactive watch access")
	}
}
