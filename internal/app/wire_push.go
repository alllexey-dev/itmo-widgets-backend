package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/push"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wirePush builds the push module (internal/feature/push) from the app's dependencies. It is the only place that binds
// this module's internal/ports providers to their consumers; only the push unit edits this file.
//
// Provides to social, sport, moderation, connections and admin (ports/push.go); its client-version recording is a hook
// (module.HookProvider).
func wirePush(a *App) module.Module {
	return push.New(push.Deps{
		DB:    a.db,
		Clock: a.clock,
	})
}
