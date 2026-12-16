// Package clients is the clients module. It ports the Kotlin package feature/clients: the client instances the
// X-Client header names (ADR 0034), recorded by a request hook, their nightly totals and their retention.
package clients

import (
	"log/slog"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
)

// Name is the module name and the switch name.
const Name = "clients"

// Deps are what the module is built from.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
	// Log is the logger of the recording hook; nil means slog.Default().
	Log *slog.Logger
}

// Module is the clients feature.
type Module struct {
	service *Service
	log     *slog.Logger
}

// New builds the module.
func New(deps Deps) *Module {
	log := deps.Log
	if log == nil {
		log = slog.Default()
	}
	return &Module{service: NewService(deps.DB, deps.Clock), log: log}
}

// Name is the switch name: FEATURE_CLIENTS_ENABLED.
func (m *Module) Name() string { return Name }

// Service implements the clients ports: ClientInstalls, PushSignOutClearer, ItmoSessionRecorder, ClientLastSeen and
// ClientsAdmin.
func (m *Module) Service() *Service { return m.service }

// Routes registers nothing: the module has no routes of its own.
func (m *Module) Routes(r *httpx.Router) {}

// Hooks is the client-activity recording.
func (m *Module) Hooks() []httpx.Hook { return []httpx.Hook{activityHook(m.service.Report, m.log)} }

// Jobs is the nightly rollup and retention (J12).
func (m *Module) Jobs() []sched.Job {
	return []sched.Job{{Name: "clients.nightly", Cron: NightlyCron, Run: m.service.Nightly}}
}
