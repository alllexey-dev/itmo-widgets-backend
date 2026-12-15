// Package reviewsync is the reviews_sync module. It ports the Reviews project sync of the Kotlin feature/reviews:
// ReviewsSyncService and its store.
//
// Wave 0 stub: it registers no routes and no jobs. Filled by wave 1, unit U9 (reviews integrations).
//
// Its switch is REVIEWS_SYNC_ENABLED, which predates FEATURE_<NAME>_ENABLED and keeps its Kotlin meaning: when it is
// off the routes stay and refuse with 409 and the jobs do nothing. Deps.Enabled carries it; the app registers the
// module whatever FEATURE_REVIEWS_SYNC_ENABLED says.
package reviewsync

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
)

// Name is the module name and the switch name.
const Name = "reviews_sync"

// Deps are what the module is built from. The ports of other features join here in later waves.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
	// Enabled is REVIEWS_SYNC_ENABLED.
	Enabled bool
}

// Module is the reviews_sync feature.
type Module struct {
	deps Deps
}

// New builds the module.
func New(deps Deps) *Module { return &Module{deps: deps} }

// Name is the switch name: REVIEWS_SYNC_ENABLED.
func (m *Module) Name() string { return Name }

// Switch is the module's own switch (module.OwnSwitch).
func (m *Module) Switch() string { return "REVIEWS_SYNC_ENABLED" }

// Routes registers nothing yet.
func (m *Module) Routes(r *httpx.Router) {}

// Jobs are none yet.
func (m *Module) Jobs() []sched.Job { return nil }
