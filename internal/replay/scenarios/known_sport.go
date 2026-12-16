package scenarios

import (
	"regexp"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Accepted differences of the sport scenarios; each names its platform.md row.
func init() {
	// The quota refusal names when the oldest counted entry stops counting: an entry each side made at its own
	// instant, a clock-made value like the date-times the stand compares within its tolerance.
	replay.AddOpaque(replay.OpaqueRule{Name: "auto-sign limit refusal", Path: "error.message",
		Pattern: regexp.MustCompile(`^Auto-sign limit reached\. Next available slot at \d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2}(\.\d{3}|\.\d{6}|\.\d{9})?)?Z$`)})
	const sportIdle = `platform.md "Feature differences", row "Sport catalog without a My ITMO credential": Kotlin's jobs fail with AUTH and record it, Go's idle`
	replay.Accept(
		// Before an admin stores the credential, Kotlin's startup refresh has recorded its AUTH failure on the
		// refresh token's row; Go never called My ITMO.
		replay.Known{ID: "sport-credential-error-before-store", Class: replay.ClassBody, Op: "GET /api/admin/system/credentials",
			Scenario: "sport/*", Where: "data.0.lastError*", Go: "null", Reason: sportIdle},
	)
}
