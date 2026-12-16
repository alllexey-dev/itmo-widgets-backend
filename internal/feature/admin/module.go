// Package admin is the admin module. It ports the Kotlin package feature/admin: the routes under /api/admin, which
// sit on top of every other feature and reach them only through internal/ports.
//
// The module is two halves in packages of their own, so each can be built and tested alone: ops (users, friends,
// system, moderation, reviews, connection clients) and stats (statistics, dashboard, audit). What both need is in
// page.
package admin

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/admin/ops"
	adminstats "github.com/alllexey-dev/itmo-widgets-backend/internal/feature/admin/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
)

// Name is the module name and the switch name.
const Name = "admin"

// Deps are what the two halves are built from.
type Deps struct {
	Ops   ops.Deps
	Stats adminstats.Deps
}

// Module is the admin feature.
type Module struct {
	ops   *ops.Handlers
	stats *adminstats.Handlers
}

// New builds the module.
func New(deps Deps) *Module {
	return &Module{ops: ops.New(deps.Ops), stats: adminstats.New(deps.Stats)}
}

// Name is the switch name: FEATURE_ADMIN_ENABLED.
func (m *Module) Name() string { return Name }

// Routes registers the routes of both halves.
func (m *Module) Routes(r *httpx.Router) {
	m.ops.Routes(r)
	m.stats.Routes(r)
}

// Jobs are none: admin has no schedule.
func (m *Module) Jobs() []sched.Job { return nil }
