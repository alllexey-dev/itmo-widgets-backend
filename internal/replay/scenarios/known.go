package scenarios

import "github.com/alllexey-dev/itmo-widgets-backend/internal/replay"

// Accepted differences that docs/go-rewrite/platform.md already lists. Only what a scenario actually hit is here; a
// difference believed to be acceptable but not in platform.md stays a new difference until platform.md lists it.
// Feature areas may keep their own known_<area>.go next to their scenarios.
func init() {
	const probes = `platform.md "Go differences", row "Probes": GET/HEAD /api/health and /api/ready exist only in Go, anonymous, plain JSON`
	const lease = `platform.md "Go differences", row "Migrations" (and README "Multi-node requirements" 1): the Go instance takes the job_leader lease V44 seeds; Kotlin ignores it`
	const sportIdle = `platform.md "Feature differences", row "Sport catalog without a My ITMO credential": Kotlin's jobs fail with AUTH and record it, Go's idle`
	replay.Accept(
		replay.Known{ID: "probe-health", Op: "GET /api/health", Reason: probes},
		replay.Known{ID: "probe-ready", Op: "GET /api/ready", Reason: probes},
		replay.Known{ID: "allow-on-405", Class: replay.ClassHeader, Where: "Allow", Kotlin: "<absent>", Go: "GET*",
			Reason: `platform.md "Go differences", row "405": Go sends Allow with the path's methods`},
		replay.Known{ID: "empty-body-no-content-type", Class: replay.ClassStatus, Kotlin: "400", Go: "415",
			Scenario: "auth/edges", Reason: `platform.md "Go differences", row "Request bodies"`},
		replay.Known{ID: "empty-body-no-content-type-message", Class: replay.ClassError, Where: "error.message",
			Kotlin: "Invalid request body", Go: "Request could not be handled", Scenario: "auth/edges",
			Reason: `platform.md "Go differences", row "Request bodies"`},
		replay.Known{ID: "job-leader-row", Class: replay.ClassDB, Where: "job_leader", Reason: lease},
		replay.Known{ID: "sport-update-log-auth", Class: replay.ClassDB, Where: "sport_update_logs", Kotlin: `*"FAILED"*"AUTH"*`,
			Reason: sportIdle},
		replay.Known{ID: "my-itmo-credential-error-kotlin", Class: replay.ClassDB, Where: "service_credentials",
			Kotlin: `*"MY_ITMO_REFRESH_TOKEN"*"AUTH sport"*`, Reason: sportIdle},
		replay.Known{ID: "my-itmo-credential-error-go", Class: replay.ClassDB, Where: "service_credentials",
			Kotlin: "0 such rows", Go: `*"MY_ITMO_REFRESH_TOKEN"*"last_error":null*`, Reason: sportIdle},
	)
}
