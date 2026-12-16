package scenarios

import "github.com/alllexey-dev/itmo-widgets-backend/internal/replay"

// Accepted differences the reviews and moderation scenarios hit; each names its row of docs/go-rewrite/platform.md.
func init() {
	const sportIdle = `platform.md "Feature differences", row "Sport catalog without a My ITMO credential": Kotlin's jobs fail with AUTH and record it, Go's idle`
	replay.Accept(
		// The admin's credentials page shows the error Kotlin's sport job wrote on the My ITMO row.
		replay.Known{ID: "reviews-credentials-sport-error", Class: replay.ClassBody, Op: "* /api/admin/system/credentials*",
			Where: "data.*.lastError", Kotlin: `"AUTH sport"`, Go: "null", Reason: sportIdle},
		replay.Known{ID: "reviews-credentials-sport-error-at", Class: replay.ClassBody, Op: "* /api/admin/system/credentials*",
			Where: "data.*.lastErrorAt", Go: "null", Reason: sportIdle},
		replay.Known{ID: "moderation-restrictions-empty-isu", Class: replay.ClassError, Op: "GET /api/moderation/restrictions",
			Where: "error.message", Kotlin: "Invalid request parameter", Go: "Request could not be handled",
			Reason: `platform.md "Feature differences", row "GET /api/moderation/restrictions?isu= (empty)"`},
	)
}
