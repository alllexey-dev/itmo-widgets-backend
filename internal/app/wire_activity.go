package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/activity"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireActivity builds the activity module (internal/feature/activity) from the app's dependencies. It is the only place
// that binds this module's internal/ports providers to their consumers; only the activity unit edits this file.
//
// Provides to admin (ports/activity.go); its active-week recording is a hook.
func wireActivity(a *App) module.Module {
	return activity.New(activity.Deps{
		DB:    a.db,
		Clock: a.clock,
	})
}
