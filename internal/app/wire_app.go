package app

import (
	appfeature "github.com/alllexey-dev/itmo-widgets-backend/internal/feature/app"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireApp builds the app module (internal/feature/app) from the app's dependencies. It is the only place that binds
// this module's internal/ports providers to their consumers; only the app unit edits this file.
//
// Provides to push, connections, sport and admin (ports/app.go).
func wireApp(a *App) module.Module {
	m := appfeature.New(appfeature.Deps{
		DB:       a.db,
		Clock:    a.clock,
		Fallback: a.cfg.App,
	})
	provide[ports.AppSettingStore](a, m.Settings())
	provide[ports.AppVersionAdmin](a, m.Versions())
	return m
}
