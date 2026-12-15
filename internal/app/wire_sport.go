package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/sport/catalog"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireSport builds the sport module (internal/feature/sport/catalog) from the app's dependencies. It is the only place
// that binds this module's internal/ports providers to their consumers; only the sport unit edits this file.
//
// Provides the catalog to sport_automation, reviews and admin.
func wireSport(a *App) module.Module {
	return catalog.New(catalog.Deps{
		DB:    a.db,
		Clock: a.clock,
	})
}
