package app

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

// A switched-off module is still built. Its SheetAgentPresence must stay unbound,
// even if an earlier process left a perfectly valid claimed agent in the database.
func TestSheetSyncConnectionsProviderRespectsFeatureSwitch(t *testing.T) {
	for _, on := range []bool{false, true} {
		o := newOutside(t)
		p := startProcess(t, o, pgtest.URL(t), func(cfg *config.Config) { cfg.SetFeature("connections", on) })
		user := enroll(t, p.d, ownerISU)
		token, hash := connectionToken("d")
		id := uuid.New()
		exec(t, p.d, `INSERT INTO connections (id,user_id,client,client_id,name,scopes,token_hash,created_at,approved_at)
			VALUES ($1,$2,'AGENT','itmo-widgets-agent','Synthetic','sport',$3,now(),now())`, id, user, hash)
		const path = "/api/sheets/connections"
		got := p.http.do("GET", path, "", bearer(t, o, ownerISU)).expect(t, "sheet snapshot", 200, "")
		if (provided[ports.SheetAgentPresence](p.App) != nil) != on ||
			strings.Contains(got.body, `"enabled":true`) != on ||
			(p.count(t, "SELECT count(*) FROM sheet_sync WHERE user_id=$1", user) == 1) != on {
			t.Fatalf("wrong sheet state for FEATURE_CONNECTIONS_ENABLED=%t", on)
		}
		if on {
			p.http.do("GET", path, "", "Authorization: Bearer "+token).expect(t, "agent cannot read the full snapshot", 403, "access_denied")
			p.http.do("DELETE", "/api/client/self", "", "Authorization: Bearer "+token).expect(t, "self revoke", 200, "")
			if p.count(t, "SELECT count(*) FROM sheet_sync WHERE user_id=$1", user) != 0 {
				t.Fatal("self revoke left a snapshot")
			}
		}
		if err := p.stop(t); err != nil {
			t.Fatal(err)
		}
	}
}
