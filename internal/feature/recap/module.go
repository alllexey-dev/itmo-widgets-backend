// Package recap is the recap module: what ITMO.Widgets knows about a student's 2026 for the year recap of the app, and
// the admin's switch of who sees it (docs/contracts/recap.md).
//
// It is temporary. To remove it: delete this package, internal/app/wire_recap.go and its line in modules.go,
// internal/ports/recap.go, internal/wire/recap.go, the recap.go of users, schedule and sport/queue, the routes in
// docs/openapi.json and contract/, and docs/contracts/recap.md. The audit action stays: stored rows name it.
package recap

import (
	"net/http"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Name is the module name and the switch name.
const Name = "recap"

// Deps are what the module is built from.
type Deps struct {
	DB       *db.DB
	Clock    clock.Clock
	Settings ports.AppSettingStore
	Roles    ports.Roles
	Reader   ports.UserReader
	Users    ports.RecapUsers
	Sport    ports.RecapSport
	Schedule ports.RecapSchedule
}

// Module is the recap feature.
type Module struct{ s *service }

// New builds the module.
func New(d Deps) *Module { return &Module{&service{Deps: d, audit: audit.New(d.DB, d.Clock)}} }

// Name is the switch name: FEATURE_RECAP_ENABLED.
func (m *Module) Name() string { return Name }

// Jobs are none.
func (m *Module) Jobs() []sched.Job { return nil }

// Routes registers the recap of the caller and the admin's switch.
func (m *Module) Routes(r *httpx.Router) {
	r.Handle("GET /api/recap/2026", m.recap)
	r.Handle("GET /api/admin/system/recap", m.settings)
	r.Handle("PUT /api/admin/system/recap", m.updateSettings)
}

func (m *Module) recap(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	out, err := m.s.recap(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) settings(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	out, err := m.s.settings(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) updateSettings(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	var req wire.AdminRecapSettingsRequest
	if err := httpx.ReadJSON(r, &req); err != nil {
		return err
	}
	out, err := m.s.updateSettings(r.Context(), p.UserID, req.Mode)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}
