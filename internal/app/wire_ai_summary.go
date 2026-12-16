package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/reviews/summary"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireAiSummary builds the ai_summary module (internal/feature/reviews/summary) from the app's dependencies. It is the
// only place that binds this module's internal/ports providers to their consumers; only the ai_summary unit edits this
// file.
//
// Provides the summaries to reviews (TeacherSummaries) and admin (SummariesAdmin). Reviews is built later: the
// integration binds its SummaryCandidates with Module.Bind.
func wireAiSummary(a *App) module.Module {
	m := summary.New(summary.Deps{
		DB:          a.db,
		Clock:       a.clock,
		Log:         a.log,
		Config:      a.cfg.AISummary,
		Holder:      a.lease.Holder(),
		Gate:        a.lease,
		Trigger:     a.sched.Trigger,
		Credentials: provided[ports.CredentialStore](a),
		Copies:      provided[ports.ExternalReviews](a),
		Coaches:     provided[ports.SportCoaches](a),
		Candidates:  provided[ports.SummaryCandidates](a),
	})
	provide[ports.TeacherSummaries](a, m.Summaries())
	provide[ports.SummariesAdmin](a, m.Admin())
	return m
}
