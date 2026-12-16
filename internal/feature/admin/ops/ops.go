// Package ops is the operations half of the admin module: /api/admin/{users,friends,system,moderation,reviews,
// connection-clients}.
//
// Wave 2 stub: it registers no routes. Filled by unit W1 (admin ops).
package ops

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
)

// Deps are what the half is built from. The ports of the other features join here.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
}

// Handlers are the routes of the half.
type Handlers struct {
	deps Deps
}

// New builds the half.
func New(deps Deps) *Handlers { return &Handlers{deps: deps} }

// Routes registers nothing yet.
func (h *Handlers) Routes(r *httpx.Router) {}
