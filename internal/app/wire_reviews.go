package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/reviews"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireReviews builds the reviews module (internal/feature/reviews) from the app's dependencies. It is the only place
// that binds this module's internal/ports providers to their consumers; only the reviews unit edits this file.
//
// Provides the moderation target and the review rows to moderation and admin.
func wireReviews(a *App) module.Module {
	return reviews.New(reviews.Deps{
		DB:    a.db,
		Clock: a.clock,
	})
}
