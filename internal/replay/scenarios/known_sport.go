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
	const syncNull = `platform.md "Go differences", row "Null element of a list of numbers in a body": Kotlin keeps the null and its answer is an accident, Go answers 400 invalid_request`
	replay.Accept(
		// Before an admin stores the credential, Kotlin's startup refresh has recorded its AUTH failure on the
		// refresh token's row; Go never called My ITMO.
		// A null lesson id: Kotlin's answer depends on the query it reaches (500 alone, 200 next to an id); Go
		// refuses the body. Any scenario, the platform's list bodies included.
		replay.Known{ID: "sport-sync-null-element-status", Class: replay.ClassStatus, Op: "POST /api/sport/sign/sync",
			Step: "*null*", Go: "400", Reason: syncNull},
		replay.Known{ID: "sport-sync-null-element-error", Class: replay.ClassError, Op: "POST /api/sport/sign/sync",
			Step: "*null*", Reason: syncNull},
		replay.Known{ID: "sport-sync-null-element-body", Class: replay.ClassBody, Op: "POST /api/sport/sign/sync",
			Step: "*null*", Reason: syncNull},
		replay.Known{ID: "sport-credential-error-before-store", Class: replay.ClassBody, Op: "GET /api/admin/system/credentials",
			Scenario: "sport/*", Where: "data.0.lastError*", Go: "null", Reason: sportIdle},
	)
}
