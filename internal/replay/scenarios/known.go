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
	const rfd = `platform.md "Go differences", row "Reflected file download": Kotlin adds Content-Disposition inline;filename=f.txt for a last path segment that looks like a file name`
	const queryDate = `platform.md "Go differences", row "Dates in queries": Kotlin also reads the Russian short style (14.12.2026), Go ISO only`
	const precision = `platform.md "Go differences", row "Date-time precision": clock values carry 9 fraction digits in Kotlin, at most 6 in Go`
	// springError accepts what an answer of Spring's or Tomcat's own error handling differs in from Go's envelope.
	springError := func(id, scenario, step, reason string) []replay.Known {
		k := func(part string, x replay.Known) replay.Known {
			x.ID, x.Scenario, x.Step, x.Reason = id+"-"+part, scenario, step, reason
			return x
		}
		return []replay.Known{
			k("security-headers", replay.Known{Class: replay.ClassHeader, Kotlin: "<absent>"}),
			k("content-type", replay.Known{Class: replay.ClassHeader, Where: "Content-Type", Kotlin: "text/html*"}),
			k("content-type-filter", replay.Known{Class: replay.ClassHeader, Where: "Content-Type", Kotlin: "application/json", Go: "application/json;charset=UTF-8"}),
			k("content-language", replay.Known{Class: replay.ClassHeader, Where: "Content-Language", Go: "<absent>"}),
			k("spring-error-timestamp", replay.Known{Class: replay.ClassBody, Where: "timestamp", Go: "<absent>"}),
			k("spring-error-status", replay.Known{Class: replay.ClassBody, Where: "status", Kotlin: "4*", Go: "<absent>"}),
			k("spring-error-path", replay.Known{Class: replay.ClassBody, Where: "path", Go: "<absent>"}),
			k("envelope-success", replay.Known{Class: replay.ClassBody, Where: "success", Kotlin: "<absent>", Go: "*"}),
			k("envelope-data", replay.Known{Class: replay.ClassBody, Where: "data", Kotlin: "<absent>", Go: "*"}),
			k("envelope-error", replay.Known{Class: replay.ClassBody, Where: "error", Kotlin: `"*"`}),
			k("tomcat-page", replay.Known{Class: replay.ClassBody, Where: "", Kotlin: "<!doctype html>*"}),
		}
	}
	const methods = `platform.md "Go differences", row "Unusual methods": Kotlin's firewall 400 (TRACE 405) with Spring's error JSON, Go 405 in the envelope`
	const cors = `platform.md "Go differences", row "CORS preflight": Kotlin's preflight answer on a permitted route lists every method in Allow`
	const charset = `platform.md "Go differences", row "Request charset": Kotlin 415 for an unknown charset, Go reads UTF-8`
	const depth = `platform.md "Go differences", row "JSON nesting depth": Jackson refuses 2000 levels, encoding/json reads them`
	const limits = `platform.md "Go differences", row "Connection limits": Tomcat refuses a request line or headers over 8 KiB with its HTML page, Go reads up to 64 KiB`
	replay.Accept(springError("unusual-path", "auth/edges", "unusual path*", firewall)...)
	replay.Accept(springError("unusual-method", "platform/http", "*method*", methods)...)
	replay.Accept(springError("trace", "platform/http", "TRACE", methods)...)
	for _, step := range []string{"header of 9 KiB", "header of 100 KiB", "URL of 9 KiB", "bearer of 9 KiB"} {
		replay.Accept(springError("size-"+step, "platform/http", step, limits)...)
	}
	replay.Accept(
		replay.Known{ID: "unusual-path-status", Class: replay.ClassStatus, Scenario: "auth/edges", Step: "unusual path*", Kotlin: "400", Go: "40*", Reason: firewall},
		replay.Known{ID: "unusual-method-status", Class: replay.ClassStatus, Scenario: "platform/http", Step: "*method*", Kotlin: "400", Go: "405", Reason: methods},
		replay.Known{ID: "trace-allow", Class: replay.ClassHeader, Scenario: "platform/http", Step: "TRACE", Where: "Allow", Reason: methods},
		replay.Known{ID: "cors-preflight-allow", Class: replay.ClassHeader, Scenario: "platform/http", Step: "CORS preflight on /api/app*",
			Where: "Allow", Kotlin: "GET, HEAD, POST, PUT, DELETE, OPTIONS, TRACE, PATCH", Go: "GET,HEAD,OPTIONS", Reason: cors},
		replay.Known{ID: "size-status", Class: replay.ClassStatus, Scenario: "platform/http", Step: "* of * KiB", Kotlin: "400", Reason: limits},
		replay.Known{ID: "unknown-charset-status", Class: replay.ClassStatus, Scenario: "platform/bodies", Step: "an unknown charset", Kotlin: "415", Go: "200", Reason: charset},
		replay.Known{ID: "unknown-charset-body", Class: replay.ClassBody, Scenario: "platform/bodies", Step: "an unknown charset", Reason: charset},
		replay.Known{ID: "nesting-status", Class: replay.ClassStatus, Scenario: "platform/bodies", Step: "deeply nested*", Kotlin: "400", Go: "200", Reason: depth},
		replay.Known{ID: "nesting-body", Class: replay.ClassBody, Scenario: "platform/bodies", Step: "deeply nested*", Reason: depth},
		replay.Known{ID: "accept-html-content-type", Class: replay.ClassHeader, Step: "Accept*", Where: "Content-Type", Kotlin: "text/html*", Reason: accept},
		replay.Known{ID: "accept-html-content-language", Class: replay.ClassHeader, Step: "Accept*", Where: "Content-Language", Go: "<absent>", Reason: accept},
	)
	replay.Accept(
		replay.Known{ID: "accept-xml-status", Class: replay.ClassStatus, Step: "Accept*", Kotlin: "406", Go: "200", Reason: accept},
		replay.Known{ID: "accept-xml-accept", Class: replay.ClassHeader, Step: "Accept*", Where: "Accept", Go: "<absent>", Reason: accept},
		replay.Known{ID: "accept-xml-content-type", Class: replay.ClassHeader, Step: "Accept*", Where: "Content-Type", Kotlin: "<absent>", Reason: accept},
		replay.Known{ID: "accept-xml-body", Class: replay.ClassBody, Step: "Accept*", Where: "", Kotlin: "", Note: "JSON on one side only", Reason: accept},
		replay.Known{ID: "options-accept-patch", Class: replay.ClassHeader, Step: "OPTIONS*", Where: "Accept-Patch", Kotlin: "", Go: "<absent>", Reason: acceptPatch},
		replay.Known{ID: "reflected-file-download", Class: replay.ClassHeader, Where: "Content-Disposition",
			Kotlin: "inline;filename=f.txt", Go: "<absent>", Reason: rfd},
		replay.Known{ID: "query-date-ru-status", Class: replay.ClassStatus, Step: "*Russian date*", Kotlin: "200", Go: "400", Reason: queryDate},
		replay.Known{ID: "query-date-ru-body", Class: replay.ClassBody, Step: "*Russian date*", Reason: queryDate},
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
		replay.Known{ID: "myitmo-auth-counter", Class: replay.ClassDB, Where: "stats_daily", Kotlin: `*"dim2":"AUTH"*"metric":"myitmo"*`,
			Go: "0 such rows", Reason: sportIdle},
		replay.Known{ID: "my-itmo-credential-error-go", Class: replay.ClassDB, Where: "service_credentials",
			Kotlin: "0 such rows", Go: `*"MY_ITMO_REFRESH_TOKEN"*"last_error":null*`, Reason: sportIdle},
	)
}
