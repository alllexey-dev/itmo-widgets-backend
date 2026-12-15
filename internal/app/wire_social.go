package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/social"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireSocial builds the social module (internal/feature/social) from the app's dependencies. It is the only place that
// binds this module's internal/ports providers to their consumers; only the social unit edits this file.
//
// Provides Friends to users and schedule (ports/social.go).
func wireSocial(a *App) module.Module {
	return social.New(social.Deps{
		DB:    a.db,
		Clock: a.clock,
	})
}
