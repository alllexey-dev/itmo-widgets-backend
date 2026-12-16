package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/reviews/sync"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireReviewsSync builds the reviews_sync module (internal/feature/reviews/sync) from the app's dependencies. It is the
// only place that binds this module's internal/ports providers to their consumers; only the reviews_sync unit edits
// this file.
//
// Provides the external reviews to reviews and the AI summaries, and the admin side of the sync to admin.
func wireReviewsSync(a *App) module.Module {
	m := reviewsync.New(reviewsync.Deps{
		DB:      a.db,
		Clock:   a.clock,
		Log:     a.log,
		Config:  a.cfg.ReviewsSync,
		Holder:  a.lease.Holder(),
		Trigger: a.sched.Trigger,
	})
	provide[ports.ExternalReviews](a, m.Copies())
	provide[ports.ReviewsSyncAdmin](a, m.Admin())
	return m
}
