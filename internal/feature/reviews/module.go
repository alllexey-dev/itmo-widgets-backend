// Package reviews is the reviews module. It ports the own-reviews part of the Kotlin feature/reviews: reviews,
// revisions, votes, flows, external review reads and votes, the moderation target, TeacherReviewController.
//
// Wave 0 stub: it registers no routes and no jobs. Filled by wave 1, unit U8 (reviews own).
package reviews

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
)

// Name is the module name and the switch name.
const Name = "reviews"

// Deps are what the module is built from. The ports of other features join here in later waves.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
}

// Module is the reviews feature.
type Module struct {
	deps Deps
}

// New builds the module.
func New(deps Deps) *Module { return &Module{deps: deps} }

// Name is the switch name: FEATURE_REVIEWS_ENABLED.
func (m *Module) Name() string { return Name }

// Routes registers nothing yet.
func (m *Module) Routes(r *httpx.Router) {}

// Jobs are none yet.
func (m *Module) Jobs() []sched.Job { return nil }
