package scenarios

import "github.com/alllexey-dev/itmo-widgets-backend/internal/replay"

// Accepted differences of the admin scenarios; each names its row of docs/go-rewrite/platform.md.
func init() {
	const sportIdle = `platform.md "Feature differences", row "Sport catalog without a My ITMO credential": Kotlin's jobs fail with AUTH and record it, Go's idle`
	const sportOp = "GET /api/admin/system/sport"
	const credOp = "*/api/admin/system/credentials*"
	const bodies = `platform.md "Go differences", row "Request bodies"`
	replay.Accept(
		replay.Known{ID: "admin-empty-body-no-content-type", Class: replay.ClassStatus, Kotlin: "400", Go: "415",
			Scenario: "admin/*", Reason: bodies},
		replay.Known{ID: "admin-empty-body-no-content-type-message", Class: replay.ClassError, Where: "error.message",
			Kotlin: "Invalid request body", Go: "Request could not be handled", Scenario: "admin/*", Reason: bodies},
		// The admin page of the sport refresh shows the runs Kotlin recorded and Go did not.
		replay.Known{ID: "admin-sport-runs", Class: replay.ClassBody, Op: sportOp, Where: "data.runs", Go: "0 items", Reason: sportIdle},
		replay.Known{ID: "admin-sport-failed", Class: replay.ClassBody, Op: sportOp, Where: "data.outcomes7d.FAILED", Go: "0", Reason: sportIdle},
		replay.Known{ID: "admin-sport-auth", Class: replay.ClassBody, Op: sportOp, Where: "data.errors7d.AUTH", Go: "0", Reason: sportIdle},
		replay.Known{ID: "admin-sport-duration", Class: replay.ClassBody, Op: sportOp, Where: "data.averageDurationMillis7d", Go: "null", Reason: sportIdle},
		// The refresh token row carries Kotlin's AUTH error.
		replay.Known{ID: "admin-credential-error-at", Class: replay.ClassBody, Op: credOp, Where: "data.0.lastErrorAt", Go: "null", Reason: sportIdle},
		replay.Known{ID: "admin-credential-error", Class: replay.ClassBody, Op: credOp, Where: "data.0.lastError", Kotlin: `"AUTH sport"`, Go: "null", Reason: sportIdle},
	)
}
