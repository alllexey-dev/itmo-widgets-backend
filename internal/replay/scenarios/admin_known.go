package scenarios

import (
	"regexp"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Accepted differences of the admin scenarios; each names its row of docs/go-rewrite/platform.md.
func init() {
	const sportIdle = `platform.md "Feature differences", row "Sport catalog without a My ITMO credential": Kotlin's jobs fail with AUTH and record it, Go's idle`
	const sportOp = "GET /api/admin/system/sport"
	const credOp = "*/api/admin/system/credentials*"
	const serverOp = "GET /api/admin/stats/server"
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
		// The failed calls of Kotlin's sport jobs are counted as My ITMO calls on top of the calls both sides make for
		// the requests, so Go's count is whatever those requests made.
		replay.Known{ID: "admin-stats-myitmo-calls", Class: replay.ClassBody, Op: serverOp, Where: "data.days.*.myItmoCalls", Reason: sportIdle},
		replay.Known{ID: "admin-stats-myitmo-failures", Class: replay.ClassBody, Op: serverOp, Where: "data.days.*.myItmoFailures", Reason: sportIdle},
		replay.Known{ID: "admin-stats-myitmo", Class: replay.ClassBody, Op: serverOp, Where: "data.myItmo", Reason: sportIdle},
		// The same calls in the daily table: one row per sport job, only on Kotlin.
		replay.Known{ID: "admin-stats-daily-sport-jobs", Class: replay.ClassDB, Where: "stats_daily",
			Kotlin: `*"dim1":"sport*","dim2":"AUTH"*"metric":"myitmo"*`, Go: "0 such rows", Reason: sportIdle},
		// The refresh token row carries Kotlin's AUTH error.
		replay.Known{ID: "admin-credential-error-at", Class: replay.ClassBody, Op: credOp, Where: "data.0.lastErrorAt", Go: "null", Reason: sportIdle},
		replay.Known{ID: "admin-credential-error", Class: replay.ClassBody, Op: credOp, Where: "data.0.lastError", Kotlin: `"AUTH sport"`, Go: "null", Reason: sportIdle},
	)
}

// The median and p95 of the server statistics are read from latency buckets: which bucket an answer lands in is the
// speed of the side, as in the database comparison of stats_daily (http_ms summed over the bucket). Both must still be
// numbers, or both null, and every count next to them is compared.
func init() {
	millis := regexp.MustCompile(`^\d+$`)
	for _, path := range []string{"data.days.*.p50Millis", "data.days.*.p95Millis", "data.routes.*.p50Millis", "data.routes.*.p95Millis"} {
		replay.AddOpaque(replay.OpaqueRule{Name: "latency of the side", Path: path, Pattern: millis})
	}
	// A case is decided on each side a moment after it opened there; the whole seconds in between are the stand's pace.
	for _, path := range []string{"data.cases.*.medianSecondsToDecision", "data.cases.*.maxSecondsToDecision"} {
		replay.AddOpaque(replay.OpaqueRule{Name: "pace of the stand", Path: path, Pattern: millis})
	}
}
