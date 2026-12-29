// Package push is the push module. It ports the Kotlin package feature/push: the push registrations of app installs
// (`/api/device/**`), the X-App-Version each device last reported, and the FCM pushes other features send through
// ports.PushSender and ports.CheckRequestSender (docs/contracts/notifications.md).
package push

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Name is the module name and the switch name.
const Name = "push"

// Deps are what the module is built from.
type Deps struct {
	DB       *db.DB
	Clock    clock.Clock
	Counters *metrics.DailyCounters
	// Log is nil for slog.Default().
	Log     *slog.Logger
	Users   Users
	SignOut ports.PushSignOutClearer
	// Sender is nil without a Firebase key: pushes are then only logged.
	Sender Sender
	// VersionRefresh is how often an unchanged reported build reaches the database.
	VersionRefresh time.Duration
}

// Module is the push feature.
type Module struct {
	service  *Service
	versions *ClientVersions
	log      *slog.Logger
}

// New builds the module.
func New(deps Deps) *Module {
	log := deps.Log
	if log == nil {
		log = slog.Default()
	}
	st := &store{db: deps.DB}
	return &Module{
		service: &Service{
			db:       deps.DB,
			store:    st,
			clock:    deps.Clock,
			users:    deps.Users,
			signOut:  deps.SignOut,
			messages: messages{clock: deps.Clock},
			sender:   deps.Sender,
			outcomes: deps.Counters.Counter(Metric),
			reader:   metrics.NewDailyCounterReader(deps.DB),
			log:      log,
		},
		versions: newClientVersions(st, deps.Clock, deps.VersionRefresh),
		log:      log,
	}
}

// Name is the switch name: FEATURE_PUSH_ENABLED.
func (m *Module) Name() string { return Name }

// Service implements the push ports: PushSender, CheckRequestSender, Deliverability, InstallDevices, DeviceLastLogin and PushAdmin.
func (m *Module) Service() *Service { return m.service }

// Routes registers `/api/device/**`.
func (m *Module) Routes(r *httpx.Router) {
	r.Handle("POST "+registrationPath, m.registerDevice)
	r.Handle("DELETE /api/device/current", m.unregisterCurrentDevice)
}

// Hooks is the X-App-Version recording.
func (m *Module) Hooks() []httpx.Hook { return []httpx.Hook{versionHook(m.versions.Report, m.log)} }

// Jobs are none: push has no schedule.
func (m *Module) Jobs() []sched.Job { return nil }

func (m *Module) registerDevice(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.RequirePhone(r.Context())
	if err != nil {
		return err
	}
	var req wire.RegisterDeviceRequest
	if err := httpx.ReadJSON(r, &req); err != nil {
		return err
	}
	var install *uuid.UUID
	if h := client.ParseClientHeader(r.Header.Get(client.HeaderXClient)); h != nil && h.Kind.IsApp() {
		install = h.Install
	}
	version := client.ParseClientVersion(r.Header.Get(client.HeaderXAppVersion))
	if err := m.service.Register(r.Context(), p.UserID, req, version, install); err != nil {
		return err
	}
	return httpx.OK(w, "Device registered successfully.")
}

func (m *Module) unregisterCurrentDevice(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	var req wire.UnregisterDeviceRequest
	if err := httpx.ReadJSON(r, &req); err != nil {
		return err
	}
	if err := m.service.Unregister(r.Context(), p.UserID, req.FCMToken); err != nil {
		return err
	}
	return httpx.OK(w, "Device unregistered successfully.")
}
