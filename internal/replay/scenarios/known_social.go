package scenarios

import "github.com/alllexey-dev/itmo-widgets-backend/internal/replay"

// Accepted differences of the social scenarios that docs/go-rewrite/platform.md lists.
func init() {
	const intBody = `platform.md "Go differences", row "Kotlin Int fields in request bodies": Go reads them as 64 bits and the integer column refuses the value`
	const intPath = `platform.md "Go differences", row "Int and Long path and query values": Spring trims whitespace and reads hex, Go takes decimal digits only`
	const bodies = `platform.md "Go differences", row "Request bodies"`
	consent, profile := "PUT /api/users/me/consent", "GET /api/users/{isu}"
	replay.Accept(
		replay.Known{ID: "social-allow-on-405", Class: replay.ClassHeader, Where: "Allow", Kotlin: "<absent>", Go: "*OPTIONS",
			Scenario: "social/transitions", Reason: `platform.md "Go differences", row "405": Go sends Allow with the path's methods`},

		replay.Known{ID: "social-consent-int-status", Class: replay.ClassStatus, Op: consent, Scenario: "social/sign-in-clients",
			Kotlin: "400", Go: "500", Reason: intBody},
		replay.Known{ID: "social-consent-int-message", Class: replay.ClassError, Op: consent, Scenario: "social/sign-in-clients",
			Where: "error.message", Kotlin: "Invalid request body", Go: "An internal server error occurred", Reason: intBody},
		replay.Known{ID: "social-consent-int-code", Class: replay.ClassError, Op: consent, Scenario: "social/sign-in-clients",
			Where: "error.code", Kotlin: "invalid_request", Go: "internal_server_error", Reason: intBody},

		replay.Known{ID: "social-path-isu-status", Class: replay.ClassStatus, Op: profile, Scenario: "social/edges",
			Go: "400", Reason: intPath},
		replay.Known{ID: "social-path-isu-body", Class: replay.ClassBody, Op: profile, Scenario: "social/edges",
			Where: "success", Kotlin: "true", Go: "false", Reason: intPath},
		replay.Known{ID: "social-path-isu-data", Class: replay.ClassBody, Op: profile, Scenario: "social/edges",
			Where: "data", Go: "null", Reason: intPath},
		replay.Known{ID: "social-path-isu-error", Class: replay.ClassBody, Op: profile, Scenario: "social/edges",
			Where: "error", Kotlin: "null", Go: `*"Invalid request parameter"*`, Reason: intPath},
		replay.Known{ID: "social-path-isu-message", Class: replay.ClassError, Op: profile, Scenario: "social/edges",
			Where: "error.message", Go: "Invalid request parameter", Reason: intPath},
		replay.Known{ID: "social-path-isu-code", Class: replay.ClassError, Op: profile, Scenario: "social/edges",
			Where: "error.code", Kotlin: "not_found", Go: "invalid_request", Reason: intPath},

		replay.Known{ID: "social-empty-body-status", Class: replay.ClassStatus, Op: "POST /api/users/lookup", Scenario: "social/edges",
			Kotlin: "400", Go: "415", Reason: bodies},
		replay.Known{ID: "social-empty-body-message", Class: replay.ClassError, Op: "POST /api/users/lookup", Scenario: "social/edges",
			Where: "error.message", Kotlin: "Invalid request body", Go: "Request could not be handled", Reason: bodies},
	)
}
