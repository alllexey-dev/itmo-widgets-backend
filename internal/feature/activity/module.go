// Package activity is the activity module. It ports the Kotlin package feature/activity: who is active by people
// rather than clients. A request hook records the active weeks of every account, a nightly job counts the people by
// their last activity, and the people statistics (counts, history, cohort retention) are read by admin.
package activity

import (
	"log/slog"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// Name is the module name and the switch name.
const Name = "activity"

// Deps are what the module is built from.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
	// Log is the logger of the recording hook; nil means slog.Default().
	Log *slog.Logger

	// The three parts of a user's last activity.
	Clients     ports.ClientLastSeen
	Devices     ports.DeviceLastLogin
	Connections ports.ConnectionLastUsed
	// Users are the registrations of the cohorts.
	Users ports.UserAccounts
}

// Module is the activity feature.
type Module struct {
	recorder   *Recorder
	lastSeen   *LastSeen
	statistics *Statistics
	log        *slog.Logger
}

// New builds the module.
func New(deps Deps) *Module {
	log := deps.Log
	if log == nil {
		log = slog.Default()
	}
	s := &store{db: deps.DB}
	lastSeen := &LastSeen{db: deps.DB, clients: deps.Clients, devices: deps.Devices, connections: deps.Connections}
	return &Module{
		recorder:   &Recorder{weeks: s, clock: deps.Clock},
		lastSeen:   lastSeen,
		statistics: &Statistics{db: deps.DB, store: s, lastSeen: lastSeen, users: deps.Users, clock: deps.Clock},
		log:        log,
	}
}

// Name is the switch name: FEATURE_ACTIVITY_ENABLED.
func (m *Module) Name() string { return Name }

// LastSeen is a user's last activity (ports.UserLastSeen).
func (m *Module) LastSeen() ports.UserLastSeen { return m.lastSeen }

// Statistics are the people statistics (ports.PeopleStatistics).
func (m *Module) Statistics() ports.PeopleStatistics { return m.statistics }

// Routes registers nothing: the module has no routes of its own.
func (m *Module) Routes(r *httpx.Router) {}

// Hooks is the active-week recording.
func (m *Module) Hooks() []httpx.Hook { return []httpx.Hook{m.recorder.hook(m.log)} }

// Jobs is the nightly people row (J13).
func (m *Module) Jobs() []sched.Job {
	return []sched.Job{{Name: "activity.people-daily", Cron: NightlyCron, Run: m.statistics.Nightly}}
}
