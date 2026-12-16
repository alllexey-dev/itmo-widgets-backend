package scenarios

import "github.com/alllexey-dev/itmo-widgets-backend/internal/replay"

// Accepted differences that docs/go-rewrite/platform.md already lists. Only what a scenario actually hit is here; a
// difference believed to be acceptable but not in platform.md stays a new difference until platform.md lists it.
// Feature areas may keep their own known_<area>.go next to their scenarios.
func init() {
	const probes = `platform.md "Go differences", row "Probes": GET/HEAD /api/health and /api/ready exist only in Go, anonymous, plain JSON`
	const lease = `platform.md "Go differences", row "Migrations" (and README "Multi-node requirements" 1): the Go instance takes the job_leader lease V44 seeds; Kotlin ignores it`
	const sportIdle = `platform.md "Feature differences", row "Sport catalog without a My ITMO credential": Kotlin's jobs fail with AUTH and record it, Go's idle`
	const firewall = `platform.md "Go differences", row "Unusual paths": Kotlin's StrictHttpFirewall answers 400 with Spring's or Tomcat's own error body and no security headers; Go answers 404 (401 anonymously) in the envelope`
	const accept = `platform.md "Go differences", row "Accept without JSON": Kotlin 406 with an empty body, Go 200 JSON`
	const acceptPatch = `platform.md "Go differences", row "OPTIONS Accept-Patch": Kotlin sends an empty Accept-Patch header`
	const precision = `platform.md "Go differences", row "Date-time precision": clock values carry 9 fraction digits in Kotlin, at most 6 in Go`
	unusual := func(id string, k replay.Known) replay.Known {
		k.ID, k.Scenario, k.Step, k.Reason = "unusual-path-"+id, "auth/edges", "unusual path*", firewall
		return k
	}
	replay.Accept(
		unusual("status", replay.Known{Class: replay.ClassStatus, Kotlin: "400", Go: "40*"}),
		unusual("security-headers", replay.Known{Class: replay.ClassHeader, Kotlin: "<absent>"}),
		unusual("content-type", replay.Known{Class: replay.ClassHeader, Where: "Content-Type", Kotlin: "text/html*"}),
		unusual("content-type-401", replay.Known{Class: replay.ClassHeader, Where: "Content-Type", Kotlin: "application/json", Go: "application/json;charset=UTF-8"}),
		unusual("content-language", replay.Known{Class: replay.ClassHeader, Where: "Content-Language", Kotlin: "en", Go: "<absent>"}),
		unusual("spring-error-body", replay.Known{Class: replay.ClassBody, Where: "timestamp", Go: "<absent>"}),
		unusual("spring-error-status", replay.Known{Class: replay.ClassBody, Where: "status", Kotlin: "400", Go: "<absent>"}),
		unusual("spring-error-path", replay.Known{Class: replay.ClassBody, Where: "path", Go: "<absent>"}),
		unusual("envelope-success", replay.Known{Class: replay.ClassBody, Where: "success", Kotlin: "<absent>", Go: "false"}),
		unusual("envelope-data", replay.Known{Class: replay.ClassBody, Where: "data", Kotlin: "<absent>", Go: "null"}),
		unusual("envelope-error", replay.Known{Class: replay.ClassBody, Where: "error", Kotlin: `"Bad Request"`}),
		unusual("tomcat-page", replay.Known{Class: replay.ClassBody, Where: "", Kotlin: "<!doctype html>*"}),
		replay.Known{ID: "accept-xml-status", Class: replay.ClassStatus, Step: "Accept*", Kotlin: "406", Go: "200", Reason: accept},
		replay.Known{ID: "accept-xml-accept", Class: replay.ClassHeader, Step: "Accept*", Where: "Accept", Go: "<absent>", Reason: accept},
		replay.Known{ID: "accept-xml-content-type", Class: replay.ClassHeader, Step: "Accept*", Where: "Content-Type", Kotlin: "<absent>", Reason: accept},
		replay.Known{ID: "accept-xml-body", Class: replay.ClassBody, Step: "Accept*", Where: "", Kotlin: "", Note: "JSON on one side only", Reason: accept},
		replay.Known{ID: "options-accept-patch", Class: replay.ClassHeader, Step: "OPTIONS*", Where: "Accept-Patch", Kotlin: "", Go: "<absent>", Reason: acceptPatch},
		replay.Known{ID: "clock-precision", Class: replay.ClassBody, Note: replay.NotePrecisionNearNow + ":*", Reason: precision},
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
