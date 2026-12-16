// Package adminstats is the statistics half of the admin module: /api/admin/{stats,dashboard,audit}. It composes the
// statistics each feature offers through internal/ports and the feature-use rows internal/app collects.
//
// Wave 2 stub: it registers no routes. Filled by unit W2 (admin stats).
package adminstats

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
)

// Deps are what the half is built from. The ports of the other features join here.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
	// Usage are the feature-use rows of every module, in the build order of the modules. It is a func because the
	// list is complete only once every module is built.
	Usage func() []stats.UsageSource
}

// Handlers are the routes of the half.
type Handlers struct {
	deps Deps
}

// New builds the half.
func New(deps Deps) *Handlers { return &Handlers{deps: deps} }

// Routes registers nothing yet.
func (h *Handlers) Routes(r *httpx.Router) {}
