package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/reviews/isu"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireIsuVerification builds the isu_verification module (internal/feature/reviews/isu) from the app's dependencies. It
// is the only place that binds this module's internal/ports providers to their consumers; only the isu_verification
// unit edits this file.
//
// Provides the ISU flows to links and reviews.
func wireIsuVerification(a *App) module.Module {
	return isu.New(isu.Deps{
		DB:    a.db,
		Clock: a.clock,
	})
}
