package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/admin"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireAdmin builds the admin module (internal/feature/admin) from the app's dependencies. It is the only place that
// binds this module's internal/ports providers to their consumers; only the admin unit edits this file.
//
// Consumes every other module's ports; filled in wave 2.
func wireAdmin(a *App) module.Module {
	return admin.New(admin.Deps{
		DB:    a.db,
		Clock: a.clock,
	})
}
