package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/moderation"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireModeration builds the moderation module (internal/feature/moderation) from the app's dependencies. It is the only
// place that binds this module's internal/ports providers to their consumers; only the moderation unit edits this file.
//
// Provides Moderation, Reports, Restrictions and the target SPI to links, reviews, users and admin.
func wireModeration(a *App) module.Module {
	return moderation.New(moderation.Deps{
		DB:    a.db,
		Clock: a.clock,
	})
}
