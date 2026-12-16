// Package module is the shape every feature of Backend has (docs/go-rewrite/README.md, "Modules"): a name, its
// routes and its background jobs, plus the optional recording hooks that run after authentication. internal/app
// builds the modules, registers the ones that are switched on and composes the rest of the process around them.
// A feature package implements Module and never imports internal/app.
//
// Switches. A module is on unless FEATURE_<NAME>_ENABLED=false (config.FeatureEnabled, NAME is Name in upper
// case). A module that is off registers no routes, no jobs and no hooks: its routes answer exactly like unknown
// routes (security runs before routing, so 401 to an anonymous caller and 404 not_found to an authenticated one)
// and its jobs never fire. The configuration is read once at start, so a switch changes on the next start. A
// FEATURE_<NAME>_ENABLED whose name matches no module is logged as a warning at start (a typo never passes silently).
//
// A few features had a switch before FEATURE_<NAME>_ENABLED existed (AI_SUMMARY_ENABLED, REVIEWS_SYNC_ENABLED,
// SHEET_RULES_ENABLED). Their switch keeps its name and its Kotlin meaning: the routes stay and refuse with 409, the
// jobs do nothing. Such a module implements OwnSwitch; it is always registered and reads its switch itself, and a
// FEATURE_<NAME>_ENABLED set for it is ignored with a warning.
package module

import (
	"regexp"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
)

// Module is one feature.
type Module interface {
	// Name is the switch name in lower snake case: FEATURE_<NAME>_ENABLED. Unique among the modules.
	Name() string
	// Routes registers the module's routes. The router records every pattern for the route-set test and the HTTP
	// counters; a route registered twice panics at start.
	Routes(r *httpx.Router)
	// Jobs are the module's background jobs. Scope Leader (the zero value) runs only in the active instance: the
	// one that holds the leader lease next to a primary database and has finished its migrations.
	Jobs() []sched.Job
}

// HookProvider is a module with post-authentication recording hooks (client versions of push, client activity of
// clients, active weeks of activity). A hook sees every /api/ request the security chain let through, before its
// handler; it never fails or changes the request.
type HookProvider interface {
	Hooks() []httpx.Hook
}

// OwnSwitch is a module whose on/off switch predates FEATURE_<NAME>_ENABLED. Switch names that variable for the
// startup log. The app registers such a module whatever FEATURE_<NAME>_ENABLED says; the module honours its own
// switch the way the Kotlin code did.
type OwnSwitch interface {
	Switch() string
}

// Idler is a module with its own switch that tells why it does no work: its switch is off, or it lacks on this node
// what it needs (a key, a socket, a valid setting). The startup log says it; "" means the module works.
type Idler interface {
	Idle() string
}

var validName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// ValidName reports whether name can be a module name: lower snake case, starting with a letter, so that
// FEATURE_<NAME>_ENABLED is a valid switch.
func ValidName(name string) bool { return validName.MatchString(name) }
