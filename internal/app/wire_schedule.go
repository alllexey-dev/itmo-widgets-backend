package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/schedule"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireSchedule builds the schedule module (internal/feature/schedule) from the app's dependencies. It is the only place
// that binds this module's internal/ports providers to their consumers; only the schedule unit edits this file.
//
// Provides lessons and flows to links and reviews.
func wireSchedule(a *App) module.Module {
	return schedule.New(schedule.Deps{
		DB:    a.db,
		Clock: a.clock,
	})
}
