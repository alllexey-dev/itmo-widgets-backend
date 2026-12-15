package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/credentials"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireCredentials builds the credentials module (internal/feature/credentials) from the app's dependencies. It is the
// only place that binds this module's internal/ports providers to their consumers; only the credentials unit edits this
// file.
//
// Provides My ITMO and the service credentials to sport, reviews and admin.
func wireCredentials(a *App) module.Module {
	return credentials.New(credentials.Deps{
		DB:    a.db,
		Clock: a.clock,
	})
}
