// Package sheets is the sheets module. It ports the Kotlin package feature/sheets: the AI rule of the open Google sheet
// behind a shared link, made by the host's sheet-analyzer on a unix socket (ADR 0038, docs/ops/sheet-rules.md).
//
// Private sheet connection sync is independent of AI analysis and always available.
// The analysis switch is SHEET_RULES_ENABLED, which predates FEATURE_<NAME>_ENABLED and keeps its Kotlin meaning: when it is off
// the routes stay, a request refuses with 409 and the job does nothing. The app registers the module whatever
// FEATURE_SHEETS_ENABLED says. An enabled module with an invalid configuration (no absolute socket path, no budget)
// does not stop the start: it logs why and behaves as off.
package sheets

import (
	"errors"
	"log/slog"
	"regexp"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/ratelimit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// Name is the module name.
const Name = "sheets"

// Deps are what the module is built from.
type Deps struct {
	DB     *db.DB
	Clock  clock.Clock
	Log    *slog.Logger
	Config config.SheetRules
	// Holder names this process in the work lease (the leader lease holder).
	Holder string
	// Lease is the leader lease; nil skips the leader checks (tests).
	Lease Lease
	// Trigger runs the job now unless it runs (sched.Scheduler.Trigger): a request's kick. Nil leaves queued
	// sheets to the tick.
	Trigger func(name string) (bool, error)
	// Links tells which links show a sheet to whom.
	Links ports.SharedLinks
	// Locker serializes private connection edits with each other and account deletion.
	Locker ownerLocker
	// Without connections there is no eligible account for private sync.
	Agents ports.SheetAgentPresence
	// Analyzer replaces the unix socket client (tests); nil is the socket at Config.SocketPath.
	Analyzer Analyzer
}

// Module is the sheets feature.
type Module struct {
	idle  string
	s     *service
	j     *job
	stats statistics
}

var modelPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{2,99}$`)

// validate is the Kotlin SheetRulesConfig check.
func validate(c config.SheetRules) error {
	switch {
	case !modelPattern.MatchString(c.Model):
		return errors.New("Sheet rules model must be a model id")
	case c.UserRequestsPerHour < 1 || c.UserRequestsPerHour > 1000:
		return errors.New("Sheet rules requests per user and hour must be between 1 and 1000")
	case c.StaleAfter < time.Minute:
		return errors.New("Sheet rules staleness must be at least a minute")
	case c.MaxAttempts < 1 || c.MaxAttempts > 10:
		return errors.New("Sheet rules attempts must be between 1 and 10")
	case c.FingerprintTimeout <= 0 || c.FingerprintTimeout > 5*time.Minute:
		return errors.New("Sheet analyzer fingerprint timeout must be positive and at most 5 minutes")
	// The analyzer gives the model 420 s; a shorter wait would drop answers still on their way.
	case c.AnalyzeTimeout <= 420*time.Second || c.AnalyzeTimeout > 20*time.Minute:
		return errors.New("Sheet analyzer analyze timeout must be above 420 s and at most 20 minutes")
	case c.Enabled && (len(c.SocketPath) == 0 || c.SocketPath[0] != '/'):
		return errors.New("Sheet analyzer socket path must be absolute")
	case c.Enabled && (c.DailyBudget < 1 || c.DailyBudget > 10_000):
		return errors.New("Sheet rules daily budget must be between 1 and 10000")
	}
	return nil
}

// New builds the module.
func New(deps Deps) *Module {
	log := deps.Log
	if log == nil {
		log = slog.Default()
	}
	c := deps.Config
	enabled, idle := c.Enabled, ""
	if !enabled {
		idle = "SHEET_RULES_ENABLED=false"
	} else if err := validate(c); err != nil {
		log.Warn("Sheet rules unavailable: "+err.Error(), "variable", "SHEET_RULES_ENABLED")
		enabled, idle = false, err.Error()
	}
	st := &store{db: deps.DB, model: c.Model, maxAttempts: c.MaxAttempts, dailyBudget: c.DailyBudget}
	analyzer := deps.Analyzer
	if analyzer == nil {
		analyzer = &socketAnalyzer{path: c.SocketPath, fingerprintTimeout: c.FingerprintTimeout,
			analyzeTimeout: c.AnalyzeTimeout, log: log}
	}
	links := deps.Links
	if links == nil {
		links = noLinks{}
	}
	s := &service{st: st, locker: deps.Locker, agents: deps.Agents, links: links, clock: deps.Clock, enabled: enabled, staleAfter: c.StaleAfter}
	if enabled {
		s.limiter = ratelimit.NewWindow(c.UserRequestsPerHour, time.Hour, deps.Clock)
		if deps.Trigger != nil {
			s.kick = func() {
				if _, err := deps.Trigger(JobName); err != nil {
					log.Error("Sheet rules kick failed", "error", err.Error())
				}
			}
		}
	}
	j := &job{st: st, db: deps.DB, analyzer: analyzer, links: links, clock: deps.Clock, log: log, holder: deps.Holder,
		lease: deps.Lease, enabled: enabled}
	return &Module{idle: idle, s: s, j: j, stats: statistics{st: st, clock: deps.Clock, enabled: enabled, dailyBudget: c.DailyBudget}}
}

// Name is the module name.
func (m *Module) Name() string { return Name }

// Switch is the module's own switch (module.OwnSwitch).
func (m *Module) Switch() string { return "SHEET_RULES_ENABLED" }

// Idle says why the module does no work (module.Idler): its switch is off or its settings are unusable here.
func (m *Module) Idle() string { return m.idle }

// Routes registers the rule of a link and private sheet sync.
func (m *Module) Routes(r *httpx.Router) {
	routes(r, m.s)
	connectionRoutes(r, m.s)
}

// Jobs is the analysis tick (Kotlin SheetRuleJob.tick: fixed delay and initial delay of a minute).
func (m *Module) Jobs() []sched.Job {
	return []sched.Job{{Name: JobName, Every: tick, InitialDelay: tick, Run: m.j.Run}}
}

// Statistics is the sheets part of the admin pages.
func (m *Module) Statistics() ports.SheetRuleStatistics { return m.stats }
