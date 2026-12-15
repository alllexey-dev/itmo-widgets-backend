// Package sheets is the sheets module. It ports the Kotlin package feature/sheets.
//
// Wave 0 stub: it registers no routes and no jobs. Filled by wave 1, unit U6 (links+sheets).
//
// Its switch is SHEET_RULES_ENABLED, which predates FEATURE_<NAME>_ENABLED and keeps its Kotlin meaning: when it is off
// the routes stay and refuse with 409 and the jobs do nothing. Deps.Enabled carries it; the app registers the module
// whatever FEATURE_SHEETS_ENABLED says.
package sheets

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
)

// Name is the module name and the switch name.
const Name = "sheets"

// Deps are what the module is built from. The ports of other features join here in later waves.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
	// Enabled is SHEET_RULES_ENABLED.
	Enabled bool
}

// Module is the sheets feature.
type Module struct {
	deps Deps
}

// New builds the module.
func New(deps Deps) *Module { return &Module{deps: deps} }

// Name is the switch name: SHEET_RULES_ENABLED.
func (m *Module) Name() string { return Name }

// Switch is the module's own switch (module.OwnSwitch).
func (m *Module) Switch() string { return "SHEET_RULES_ENABLED" }

// Routes registers nothing yet.
func (m *Module) Routes(r *httpx.Router) {}

// Jobs are none yet.
func (m *Module) Jobs() []sched.Job { return nil }
