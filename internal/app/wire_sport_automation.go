package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/sport/queue"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireSportAutomation builds the sport_automation module (internal/feature/sport/queue) from the app's dependencies. It
// is the only place that binds this module's internal/ports providers to their consumers; only the sport_automation
// unit edits this file.
//
// Provides the queue statistics to admin.
func wireSportAutomation(a *App) module.Module {
	return queue.New(queue.Deps{
		DB:    a.db,
		Clock: a.clock,
	})
}
