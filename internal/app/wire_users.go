package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/users"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireUsers builds the users module (internal/feature/users) from the app's dependencies. It is the only place that
// binds this module's internal/ports providers to their consumers; only the users unit edits this file.
//
// Binds a.ports.Users (auth.UserIdentity) to this module in wave 1, and provides Users, Privacy, Profiles and Roles
// (ports/users.go).
func wireUsers(a *App) module.Module {
	return users.New(users.Deps{
		DB:    a.db,
		Clock: a.clock,
	})
}
