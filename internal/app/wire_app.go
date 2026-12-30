package app

import (
	"context"

	appfeature "github.com/alllexey-dev/itmo-widgets-backend/internal/feature/app"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireApp builds the app module (internal/feature/app) from the app's dependencies. It is the only place that binds
// this module's internal/ports providers to their consumers; only the app unit edits this file.
//
// The accounts are counted by users, which is built later, so its port is looked up at the call.
//
// Provides to push, connections, sport and admin (ports/app.go).
func wireApp(a *App) module.Module {
	m := appfeature.New(appfeature.Deps{
		DB:       a.db,
		Clock:    a.clock,
		Fallback: a.cfg.App,
		Accounts: func(ctx context.Context) (int64, error) {
			users, err := lookupLate[ports.UserStatistics](a)
			if err != nil {
				return 0, err
			}
			return users.Accounts(ctx)
		},
	})
	provide[ports.AppSettingStore](a, m.Settings())
	provide[ports.AppVersionAdmin](a, m.Versions())
	return m
}
