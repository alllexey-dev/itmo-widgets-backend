// Package app is the app module. It ports the Kotlin package feature/app: the app version metadata under the
// anonymous `/api/app/**` routes and the app_settings rows other features keep their runtime settings in.
package app

import (
	"net/http"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Name is the module name and the switch name.
const Name = "app"

// Deps are what the module is built from.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
	// Fallback is the environment's version metadata (APP_VERSION, IOS_APP_VERSION and the rest).
	Fallback config.App
}

// Module is the app feature.
type Module struct {
	store    *Store
	versions *Versions
}

// New builds the module.
func New(deps Deps) *Module {
	store := NewStore(deps.DB)
	return &Module{store: store, versions: NewVersions(store, deps.Fallback)}
}

// Name is the switch name: FEATURE_APP_ENABLED.
func (m *Module) Name() string { return Name }

// Settings are the single app_settings rows other features read and write (ports.AppSettingStore).
func (m *Module) Settings() ports.AppSettingStore { return m.store }

// Versions is the admin side of the version metadata (ports.AppVersionAdmin).
func (m *Module) Versions() ports.AppVersionAdmin { return m.versions }

// Routes registers the two anonymous version routes.
func (m *Module) Routes(r *httpx.Router) {
	r.Handle("GET /api/app/version", m.latestVersion)
	r.Handle("GET /api/app/version-info", m.versionInfo)
}

// Jobs are none.
func (m *Module) Jobs() []sched.Job { return nil }

// latestVersion is the latest Android version as a bare string, kept for 2.0.x clients.
func (m *Module) latestVersion(w http.ResponseWriter, r *http.Request) error {
	v, err := m.versions.Current(r.Context(), client.AppPlatformAndroid)
	if err != nil {
		return err
	}
	return httpx.OK(w, v.Latest)
}

// versionInfo is the metadata of `platform`, Android without one (released 2.1 and 2.2 clients and the deploy smoke
// check read it so). An unknown platform is 400 invalid_request by contract: Web detects the route's support by
// probing it.
func (m *Module) versionInfo(w http.ResponseWriter, r *http.Request) error {
	platform, err := httpx.QueryEnum[client.AppPlatform](r, "platform", client.AppPlatform("").EnumValues())
	if err != nil {
		return err
	}
	p := client.AppPlatformAndroid
	if platform != nil {
		p = *platform
	}
	v, err := m.versions.Current(r.Context(), p)
	if err != nil {
		return err
	}
	return httpx.OK(w, wire.AppVersionInfo{MinVersion: v.Minimum, LatestVersion: v.Latest, Note: v.Note})
}
