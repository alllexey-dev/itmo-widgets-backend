package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/links"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireLinks builds the links module (internal/feature/links) from the app's dependencies. It is the only place that
// binds this module's internal/ports providers to their consumers; only the links unit edits this file.
//
// Provides the moderation target and FlowLinks to moderation, reviews and admin.
func wireLinks(a *App) module.Module {
	return links.New(links.Deps{
		DB:    a.db,
		Clock: a.clock,
	})
}
