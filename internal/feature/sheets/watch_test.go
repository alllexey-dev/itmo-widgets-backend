package sheets

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

func TestWatchSheetsOnlyIncludesUniqueInputsOfTheChosenTotal(t *testing.T) {
	w := newSyncWorld(t)
	read := func(owner uuid.UUID) ([]ports.WatchedSheet, error) {
		var plans []ports.WatchedSheet
		err := w.db.InTx(t.Context(), func(ctx context.Context) error {
			var err error
			plans, err = w.m.WatchSheets(ctx, owner)
			return err
		})
		return plans, err
	}
	if _, err := w.m.WatchSheets(t.Context(), w.viewer); err == nil {
		t.Fatal("expected a transaction")
	}
	if _, err := read(w.viewer); err == nil {
		t.Fatal("no agent")
	}
	agent := w.addAgent(w.viewer)
	if plans, err := read(w.viewer); err != nil || len(plans) != 0 || w.rows(w.viewer) != 0 {
		t.Fatal("reading an empty plan created settings")
	}
	g := *w.get().Generation
	second := strings.Replace(connectionCell, `"gid":0`, `"gid":42`, 1)
	official := strings.NewReplacer(`"column":3`, `"column":5`, fp1, fp2).Replace(direct)
	formula := `{"kind":"computed","blanks":"PRESERVE","node":{"op":"sum","args":[` +
		second + `,{"op":"number","value":2},` + connectionCell + "," + second + `]}}`
	cfg := strings.Replace(sampleConnection, direct, formula+`,"official":`+official, 1)
	w.api("PUT", entryPath, put(cfg), 200, match(g, 0))
	w.api("PUT", connectionPath+"/12/2026-2", put(sampleConnection), 200, match(g, 1))
	cells := []ports.WatchedCell{{GID: 0, Column: 3, HeaderHash: fp1}, {GID: 42, Column: 3, HeaderHash: fp1}}
	want := []ports.WatchedSheet{{SheetID: "synthetic_sheet_id_42", Cells: cells}}
	if got, err := read(w.viewer); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("wrong plan: %v", err)
	}
	if _, err := read(w.other); err == nil {
		t.Fatal("a different account saw the plan")
	}
	w.api("DELETE", entryPath, nil, 200, match(g, 2))
	want[0].Cells = cells[:1]
	if got, err := read(w.viewer); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("a removed setting survived the next poll")
	}
	// Do not treat a future format as a known selection, even if it looks similar.
	future := strings.Replace(cfg, `"format":2`, `"format":3`, 1)
	w.exec(`UPDATE sheet_sync SET settings=jsonb_set(settings,'{42:2026-1}',$2::jsonb) WHERE user_id=$1`, w.viewer, future)
	if got, err := read(w.viewer); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("exposed cells from an unsupported version")
	}
	w.disconnect(agent)
	if _, err := read(w.viewer); err == nil {
		t.Fatal("disconnect did not take effect")
	}
}
