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
