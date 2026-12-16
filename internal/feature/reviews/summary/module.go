// Package summary is the ai_summary module: the AI summaries of the Kotlin feature/reviews (SummaryInputSource,
// SummaryPrompt, SummaryValidator, GeminiClient, TeacherSummaryService, TeacherSummaryStore, TeacherSummaryViews).
// See docs/ops/ai-summaries.md.
//
// Its switch is AI_SUMMARY_ENABLED, which predates FEATURE_<NAME>_ENABLED and keeps its Kotlin meaning: when it is
// off the module stays registered, a manual start is refused with 409 and the job does nothing. The provider is
// picked by AI_SUMMARY_PROVIDER (gemini, the only one); it is reached only through the host-local egress proxy. An
// enabled module whose provider cannot run on this node (an unknown provider, no model id, no proxy, no budget) does
// not fail the start: it logs that it is unavailable and behaves as switched off.
package summary

import (
	"context"
	"log/slog"
	"regexp"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// Name is the module name.
const Name = "ai_summary"

// Job is the nightly run (J17).
const Job = "ai_summary.run"

var modelID = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{2,99}$`)

// Deps are what the module is built from.
type Deps struct {
	DB     *db.DB
	Clock  clock.Clock
	Log    *slog.Logger
	Config config.AISummary
	// Holder names this process in the work lease (the leader lease holder).
	Holder string
	// Gate is the leader lease, checked before every paid call; nil is always held (tests).
	Gate Gate
	// Trigger runs a job of the module now unless it runs (sched.Scheduler.Trigger); starts go through it. Nil runs a
	// start inline (tests).
	Trigger func(name string) (bool, error)
	// Summarizer replaces the provider (tests); nil is the one AI_SUMMARY_PROVIDER names.
	Summarizer Summarizer
	// Pause waits between two paid calls; nil sleeps.
	Pause func(ctx context.Context, d time.Duration) error

	Credentials ports.CredentialStore
	Copies      ports.ExternalReviews
	Coaches     ports.SportCoaches
	// Candidates are built after this module; Bind sets them.
	Candidates ports.SummaryCandidates

	// inputs replaces the input source (tests in this package).
	inputs inputSource
}

// Module is the ai_summary feature.
type Module struct {
	service *Service
	inputs  *Inputs
	views   *Views
}

// New builds the module.
func New(deps Deps) *Module {
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	log := deps.Log.With("module", Name)
	cfg := deps.Config
	zone, err := time.LoadLocation(cfg.BudgetZone)
	if err != nil {
		zone = time.UTC
	}
	store := &Store{db: deps.DB, maxAttempts: cfg.MaxAttempts, budget: cfg.DailyRequestBudget, budgetZone: zone}
	inputs := &Inputs{db: deps.DB, copies: deps.Copies, candidates: deps.Candidates, coaches: deps.Coaches,
		model: cfg.Model, maxReviews: cfg.MaxInputReviews, maxChars: cfg.MaxInputChars}
	s := &Service{
		db: deps.DB, store: store, inputs: inputs, credentials: deps.Credentials, audit: audit.New(deps.DB, deps.Clock),
		clock: deps.Clock, log: log, gate: deps.Gate, holder: deps.Holder, model: cfg.Model,
		budget: cfg.DailyRequestBudget, delay: cfg.RequestDelay, seed: cfg.APIKey, enabled: cfg.Enabled,
		summarizer: deps.Summarizer, pause: deps.Pause,
	}
	if deps.inputs != nil {
		s.inputs = deps.inputs
	}
	if s.pause == nil {
		s.pause = sleep
	}
	if deps.Trigger != nil {
		s.trigger = func() (bool, error) { return deps.Trigger(Job) }
	}
	if cfg.Enabled {
		s.unavailable = unavailable(cfg, zone == time.UTC && cfg.BudgetZone != "UTC")
		if s.unavailable == "" && s.summarizer == nil {
			g, err := NewGemini(cfg)
			if err != nil {
				s.unavailable = err.Error()
			} else {
				s.summarizer = g
			}
		}
		if s.unavailable != "" {
			log.Warn("AI summaries unavailable on this node: " + s.unavailable)
		}
	}
	return &Module{service: s, inputs: inputs, views: &Views{store: store, log: log}}
}

// unavailable says why an enabled configuration cannot run here; "" when it can.
func unavailable(cfg config.AISummary, badZone bool) string {
	switch {
	case cfg.Provider != "gemini":
		return "AI_SUMMARY_PROVIDER names no known provider"
	case !modelID.MatchString(cfg.Model):
		return "GEMINI_MODEL is not a model id"
	case cfg.ProxyHost == "":
		return "GEMINI_PROXY_HOST is not set"
	case cfg.ProxyPort < 1 || cfg.ProxyPort > 65535:
		return "GEMINI_PROXY_PORT is not a port"
	case cfg.DailyRequestBudget <= 0:
		return "AI_SUMMARY_DAILY_BUDGET is not positive"
	case badZone:
		return "the budget zone is unknown"
	}
	return ""
}

// Bind sets the own-review candidates of reviews, which is built after this module. Call it before the jobs start.
func (m *Module) Bind(candidates ports.SummaryCandidates) {
	if candidates != nil {
		m.inputs.candidates = candidates
	}
}

// Name is the module name.
func (m *Module) Name() string { return Name }

// Switch is the module's own switch (module.OwnSwitch).
func (m *Module) Switch() string { return "AI_SUMMARY_ENABLED" }

// Available reports whether an enabled module can run on this node, and why not.
func (m *Module) Available() (bool, string) {
	return m.service.unavailable == "", m.service.unavailable
}

// Idle says why the module does no work (module.Idler): its switch is off or it cannot run on this node.
func (m *Module) Idle() string {
	if !m.service.enabled {
		return m.Switch() + "=false"
	}
	return m.service.unavailable
}

// Routes registers nothing: the admin page of the summaries is admin's, the summaries reach users through reviews.
func (m *Module) Routes(r *httpx.Router) {}

// Jobs is the nightly run at 05:30 Moscow time.
func (m *Module) Jobs() []sched.Job {
	return []sched.Job{{Name: Job, Cron: "0 30 5 * * *", Run: m.service.Run}}
}

// Summaries are what reviews shows of the summaries.
func (m *Module) Summaries() ports.TeacherSummaries { return m.views }

// Admin is the admin side of the summaries.
func (m *Module) Admin() ports.SummariesAdmin { return m.service }

// Run runs the summaries now, as the job does.
func (m *Module) Run(ctx context.Context) error { return m.service.Run(ctx) }
