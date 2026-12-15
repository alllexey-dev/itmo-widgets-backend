package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/clients"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireClients builds the clients module (internal/feature/clients) from the app's dependencies. It is the only place
// that binds this module's internal/ports providers to their consumers; only the clients unit edits this file.
//
// Provides to users, connections and admin (ports/clients.go); its client-activity recording is a hook.
func wireClients(a *App) module.Module {
	return clients.New(clients.Deps{
		DB:    a.db,
		Clock: a.clock,
	})
}
