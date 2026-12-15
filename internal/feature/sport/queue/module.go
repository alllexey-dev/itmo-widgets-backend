// Package queue is the sport_automation module. It ports the automation part of the Kotlin feature/sport: auto and free
// queues, sections and occurrences, queue rules and order, transitions, notifications, attempts.
//
// Wave 0 stub: it registers no routes and no jobs. Filled by wave 1, unit U5 (sport automation).
package queue

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
)

// Name is the module name and the switch name.
const Name = "sport_automation"

// Deps are what the module is built from. The ports of other features join here in later waves.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
}

// Module is the sport_automation feature.
type Module struct {
	deps Deps
}

// New builds the module.
func New(deps Deps) *Module { return &Module{deps: deps} }

// Name is the switch name: FEATURE_SPORT_AUTOMATION_ENABLED.
func (m *Module) Name() string { return Name }

// Routes registers nothing yet.
func (m *Module) Routes(r *httpx.Router) {}

// Jobs are none yet.
func (m *Module) Jobs() []sched.Job { return nil }
