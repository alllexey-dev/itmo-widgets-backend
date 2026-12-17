package scenarios

import "github.com/alllexey-dev/itmo-widgets-backend/internal/replay"

// Accepted differences of the devices, connections and clients scenarios, each with its row of
// docs/go-rewrite/platform.md.
func init() {
	const bodies = `platform.md "Go differences", row "Request bodies": an empty body without Content-Type is 415 in Go, 400 in Kotlin`
	replay.Accept(
		replay.Known{ID: "clients-empty-body-status", Class: replay.ClassStatus, Kotlin: "400", Go: "415",
			Scenario: "devices/register", Op: "DELETE /api/device/current", Reason: bodies},
		replay.Known{ID: "clients-empty-body-message", Class: replay.ClassError, Where: "error.message",
			Kotlin: "Invalid request body", Go: "Request could not be handled", Scenario: "devices/register",
			Op: "DELETE /api/device/current", Reason: bodies},
		replay.Known{ID: "clients-empty-body-status-approve", Class: replay.ClassStatus, Kotlin: "400", Go: "415",
			Scenario: "connections/pair-errors", Op: "POST /api/users/me/pair/{challengeId}/approve", Reason: bodies},
		replay.Known{ID: "clients-empty-body-message-approve", Class: replay.ClassError, Where: "error.message",
			Kotlin: "Invalid request body", Go: "Request could not be handled", Scenario: "connections/pair-errors",
			Op: "POST /api/users/me/pair/{challengeId}/approve", Reason: bodies},
	)
}
