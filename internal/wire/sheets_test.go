package wire_test

import (
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestSheetsFixtures(t *testing.T) {
	ready := contract.RoundTripHTTP[wire.SheetRuleResponse](t, "http/sheets/sheetRule.json")
	if ready.Status != wire.SheetRuleStateReady || len(ready.Rule) == 0 || ready.Rule[0] != '{' {
		t.Errorf("sheetRule: status %s, rule %.20s", ready.Status, ready.Rule)
	}
	contract.RoundTripHTTP[wire.SheetRuleResponse](t, "http/sheets/requestSheetRule.json")
}

func TestSheetConnectionFixtures(t *testing.T) {
	contract.Request[wire.SheetSyncRequest](t, "requests/SheetSyncRequest.json")
	contract.Request[wire.PutSheetConnectionRequest](t, "requests/PutSheetConnectionRequest.json")
	contract.RoundTripHTTP[wire.SheetConnections](t, "http/sheets/setSheetSync.json")
	contract.RoundTripHTTP[wire.SheetConnections](t, "http/sheets/sheetConnections.json")
	contract.RoundTripHTTP[wire.SheetConnectionEntry](t, "http/sheets/putSheetConnection.json")
	contract.RoundTripHTTP[wire.SheetConnectionEntry](t, "http/sheets/deleteSheetConnection.json")
}
