// Package services is the registry of the site's web services and who may open them (docs/contracts/services.md,
// ITMO.Widgets ADR 0052): one role per person and service, the answer the reverse proxy asks for on a request to a
// service, and the site's menu. The admin routes over it are admin's (internal/feature/admin/ops).
package services

import (
	"context"
	"log/slog"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// Name is the module name and the switch name.
const Name = "services"

// Deps are what the module is built from.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
	Log   *slog.Logger
	// SiteOrigin is the origin of the site's pages, the only one whose requests may change data.
	SiteOrigin string

	// Sessions resolves iw_sso; nil (connections is off) knows nobody.
	Sessions    ports.BrowserSessions
	Connections ports.ClientConnections
	Users       ports.UserReader
	Locker      ports.UserLocker
}

// Module is the services feature.
type Module struct {
	deps     Deps
	store    *store
	registry *registry
	admin    *admin
}

// New builds the module.
func New(deps Deps) *Module {
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	log := deps.Log.With("module", Name)
	s := &store{db: deps.DB}
	reg := &registry{db: deps.DB, store: s, log: log}
	return &Module{deps: deps, store: s, registry: reg, admin: &admin{
		db: deps.DB, store: s, registry: reg, clock: deps.Clock, locker: deps.Locker, connections: deps.Connections, log: log,
	}}
}

// Name is the switch name: FEATURE_SERVICES_ENABLED.
func (m *Module) Name() string { return Name }

// Routes registers the menu and the internal routes of the proxy and the services.
func (m *Module) Routes(r *httpx.Router) {
	r.Handle("GET /api/nav", m.nav)
	r.Handle("GET /internal/authz", m.authz)
	r.Handle("GET /internal/services/{id}/access", m.members)
}

// Jobs is the registry reload: a change made through another instance is seen within a minute.
func (m *Module) Jobs() []sched.Job {
	return []sched.Job{{Name: "services.registry-refresh", Every: refreshEvery, InitialDelay: refreshEvery, Scope: sched.Local,
		Run: func(ctx context.Context) error { return m.registry.reload(ctx) }}}
}

// Admin is what admin reads and changes.
func (m *Module) Admin() ports.ServicesAdmin { return m.admin }

// Pairing tells connections who may connect a service's client.
func (m *Module) Pairing() ports.ServicePairing { return m.store }

// AccountDeletion is services' part of deleting an account.
func (m *Module) AccountDeletion() ports.ServicesAccountDeletion { return m.admin }
