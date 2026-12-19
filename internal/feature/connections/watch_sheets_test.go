package connections

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const watchSheetPath = "/api/client/sheets"

type watchSource struct {
	plans []ports.WatchedSheet
	read  []uuid.UUID
}

func (s *watchSource) WatchSheets(ctx context.Context, id uuid.UUID) ([]ports.WatchedSheet, error) {
	if !db.Active(ctx) {
		return nil, errors.New("unlocked watch plans")
	}
	s.read = append(s.read, id)
	return s.plans, nil
}

func TestWatchSheetsOnlyAuthorisedAgentsReadTheCurrentAccountSetting(t *testing.T) {
	h := signalSetup(t)
	user := h.user()
	a, id := h.agent(user, "watch:marks")
	b, _ := h.agent(user, "watch:marks")
	otherOwner := h.user()
	other, _ := h.agent(otherOwner, "watch:marks")
	legacy, _ := h.agent(user, "sport")
	get := func(token string, want int) *apitest.Result {
		t.Helper()
		result := h.server.Do(t, "GET", watchSheetPath, nil, apitest.Authorization("Bearer "+token))
		if result.Status != want {
			t.Fatalf("got status %d, want %d", result.Status, want)
		}
		return result
	}
	get(a, 403)
	h.grants()
	get(a, 403)
	get(legacy, 403)
	source := &watchSource{plans: []ports.WatchedSheet{{
		SheetID: "synthetic_sheet_id_42",
		Cells:   []ports.WatchedCell{{GID: 1, Column: 3, HeaderHash: sampleHeaderHash}},
	}}}
	h.m.BindSheets(source)
	get(legacy, 403)
	if len(source.read) > 0 {
		t.Fatal("looked up a plan without grade access")
	}
	first := get(a, 200)
	if first.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatal("a response containing private settings must not be cached")
	}
	var plans []wire.WatchedSheet
	first.Data(t, &plans)
	if !reflect.DeepEqual(sampleWatchPlan(), plans) || !reflect.DeepEqual(get(b, 200).Body, first.Body) {
		t.Fatal("the two agents of one owner did not receive the same targets")
	}
	source.plans = nil
	for _, token := range []string{b, a} {
		var current []wire.WatchedSheet
		get(token, 200).Data(t, &current)
		if current == nil || len(current) != 0 {
			t.Fatal("removed plan still returned")
		}
	}
	get(other, 200)
	h.exec(`UPDATE connections SET itmo_status='CLOSED' WHERE id=$1`, id)
	get(a, 403)
	h.exec(`UPDATE connections SET itmo_status='OK', itmo_grants='{}' WHERE id=$1`, id)
	get(a, 403)
	h.exec(`UPDATE connections SET itmo_grants=$2 WHERE id=$1`, id, []string{grantItmoRefresh})
	h.exec(`UPDATE connections SET scopes='sport' WHERE id=$1`, id)
	get(a, 403)
	h.exec(`DELETE FROM connection_client_grants WHERE grant_id='widgets:watch:marks'`)
	get(b, 403)
	if !reflect.DeepEqual(source.read, []uuid.UUID{user, user, user, user, otherOwner}) {
		t.Fatal("unexpected access to sheet plans")
	}
}

func TestWatchSheetsDeniedToPhoneWebAndOtherClients(t *testing.T) {
	w := newWebHarness(t, agentConnectionID, "sport")
	wantStatus(t, w.s.Do(t, "GET", watchSheetPath, nil), 401, "unauthorized")
	for _, caller := range []apitest.With{phone(), asWeb(), asMcp(), asAgent()} {
		wantStatus(t, w.s.Do(t, "GET", watchSheetPath, nil, caller), 403, "access_denied")
	}
	wantCalls(t, w.b.taken())
}
