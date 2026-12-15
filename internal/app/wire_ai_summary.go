package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/reviews/summary"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireAiSummary builds the ai_summary module (internal/feature/reviews/summary) from the app's dependencies. It is the
// only place that binds this module's internal/ports providers to their consumers; only the ai_summary unit edits this
// file.
//
// Provides the summaries to reviews and admin.
func wireAiSummary(a *App) module.Module {
	return summary.New(summary.Deps{
		DB:      a.db,
		Clock:   a.clock,
		Enabled: a.cfg.AISummary.Enabled,
	})
}
