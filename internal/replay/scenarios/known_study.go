package scenarios

import "github.com/alllexey-dev/itmo-widgets-backend/internal/replay"

// Accepted differences of the schedule, links, sheets and credentials scenarios; each names its platform.md row.
func init() {
	const intFields = `platform.md "Go differences", row "Kotlin Int fields in request bodies": a value over 2^31-1 reaches the feature and the integer column refuses it`
	replay.Accept(
		// "a type id over int": typeId 3000000000 of a lesson.
		replay.Known{ID: "study-int-field-status", Scenario: "schedule/sync-invalid", Op: "POST /api/schedule/lessons/sync",
			Class: replay.ClassStatus, Kotlin: "400", Go: "500", Reason: intFields},
		replay.Known{ID: "study-int-field-message", Scenario: "schedule/sync-invalid", Op: "POST /api/schedule/lessons/sync",
			Class: replay.ClassError, Kotlin: "Invalid request body", Go: "An internal server error occurred", Reason: intFields},
		replay.Known{ID: "study-int-field-code", Scenario: "schedule/sync-invalid", Op: "POST /api/schedule/lessons/sync",
			Class: replay.ClassError, Kotlin: "invalid_request", Go: "internal_server_error", Reason: intFields},
	)
}
