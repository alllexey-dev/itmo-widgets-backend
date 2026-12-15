package wire

import (
	"encoding/json"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// SheetRuleState is the state of a sheet's AI rule as clients see it; NONE means nobody has asked for it yet.
type SheetRuleState string

const (
	SheetRuleStateNone         SheetRuleState = "NONE"
	SheetRuleStatePending      SheetRuleState = "PENDING"
	SheetRuleStateRunning      SheetRuleState = "RUNNING"
	SheetRuleStateReady        SheetRuleState = "READY"
	SheetRuleStateInsufficient SheetRuleState = "INSUFFICIENT"
	SheetRuleStateFailed       SheetRuleState = "FAILED"
)

func (SheetRuleState) EnumValues() []string {
	return []string{"NONE", "PENDING", "RUNNING", "READY", "INSUFFICIENT", "FAILED"}
}

// SheetRuleResponse is the AI rule of the Google sheet behind a link (docs/contracts/sheet-rules.md). Rule is the
// stored rule passed through as it is: set with READY, and while a re-check is PENDING or RUNNING the previous rule,
// still valid until the check ends; null (an empty value) otherwise. AnalyzedAt is when the stored verdict was made.
// Reason is a code of an open set, null with NONE and READY and with a plain PENDING or RUNNING.
type SheetRuleResponse struct {
	Status     SheetRuleState  `json:"status"`
	Rule       json.RawMessage `json:"rule"`
	AnalyzedAt *jsonx.Instant  `json:"analyzedAt"`
	Reason     *string         `json:"reason"`
}
