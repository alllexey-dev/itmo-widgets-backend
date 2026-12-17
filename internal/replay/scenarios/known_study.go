package scenarios

import "github.com/alllexey-dev/itmo-widgets-backend/internal/replay"

// Accepted differences of the schedule, links, sheets and credentials scenarios; each names its platform.md row.
func init() {
	const sheetNumbers = `platform.md "Go differences", row "Sheet rule number literals": Kotlin re-writes the rule through Jackson, Go keeps the literal jsonb holds (2.50 against 2.5, the same number)`
	const sportIdle = `platform.md "Go differences", row "Sport catalog without a My ITMO credential": Kotlin's jobs fail with AUTH and record it on the refresh token, Go's idle`
	replay.Accept(
		// The admin list shows the refresh token's last error that Kotlin's sport job recorded.
		replay.Known{ID: "study-credential-auth-sport", Scenario: "credentials/admin", Op: "* /api/admin/system/credentials*", Class: replay.ClassBody,
			Where: "data.0.lastError", Kotlin: `"AUTH sport"`, Go: "null", Reason: sportIdle},
		replay.Known{ID: "study-credential-auth-sport-at", Scenario: "credentials/admin", Op: "* /api/admin/system/credentials*", Class: replay.ClassBody,
			Where: "data.0.lastErrorAt", Kotlin: `"*"`, Go: "null", Reason: sportIdle},
		// "sheets/rules" seeds a rule with the literal 2.50, as a rule the Go job stored would hold it.
		replay.Known{ID: "study-sheet-rule-literal", Scenario: "sheets/rules", Op: "* /api/links/{id}/sheet-rule", Class: replay.ClassBody,
			Where: "data.rule.*.value", Kotlin: "2.5", Go: "2.50", Reason: sheetNumbers},
	)
}
