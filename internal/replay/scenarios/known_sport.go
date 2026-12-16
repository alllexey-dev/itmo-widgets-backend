package scenarios

import "github.com/alllexey-dev/itmo-widgets-backend/internal/replay"

// Accepted differences of the sport scenarios; each names its platform.md row.
func init() {
	const sportIdle = `platform.md "Feature differences", row "Sport catalog without a My ITMO credential": Kotlin's jobs fail with AUTH and record it, Go's idle`
	replay.Accept(
		// Before an admin stores the credential, Kotlin's startup refresh has recorded its AUTH failure on the
		// refresh token's row; Go never called My ITMO.
		replay.Known{ID: "sport-credential-error-before-store", Class: replay.ClassBody, Op: "GET /api/admin/system/credentials",
			Scenario: "sport/*", Where: "data.0.lastError*", Go: "null", Reason: sportIdle},
	)
}
