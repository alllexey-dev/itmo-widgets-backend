package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/reviews/sync"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireReviewsSync builds the reviews_sync module (internal/feature/reviews/sync) from the app's dependencies. It is the
// only place that binds this module's internal/ports providers to their consumers; only the reviews_sync unit edits
// this file.
//
// Provides the external reviews to reviews and admin.
func wireReviewsSync(a *App) module.Module {
	return reviewsync.New(reviewsync.Deps{
		DB:      a.db,
		Clock:   a.clock,
		Enabled: a.cfg.ReviewsSync.Enabled,
	})
}
