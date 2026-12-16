package scenarios

import "github.com/alllexey-dev/itmo-widgets-backend/internal/replay"

// Accepted differences of the social scenarios that docs/go-rewrite/platform.md lists.
func init() {
	replay.Accept(
		replay.Known{ID: "social-allow-on-405", Class: replay.ClassHeader, Where: "Allow", Kotlin: "<absent>", Go: "*OPTIONS",
			Scenario: "social/transitions", Reason: `platform.md "Go differences", row "405": Go sends Allow with the path's methods`},
	)
}
