package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/clients"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireClients builds the clients module (internal/feature/clients) from the app's dependencies. It is the only place
// that binds this module's internal/ports providers to their consumers; only the clients unit edits this file.
//
// Provides to push, users, connections, activity and admin (ports/clients.go); its client-activity recording is a
// hook.
func wireClients(a *App) module.Module {
	m := clients.New(clients.Deps{
		DB:    a.db,
		Clock: a.clock,
		Log:   a.log,
	})
	s := m.Service()
	provide[ports.ClientInstalls](a, s)
	provide[ports.PushSignOutClearer](a, s)
	provide[ports.ItmoSessionRecorder](a, s)
	provide[ports.ClientLastSeen](a, s)
	provide[ports.ClientsAdmin](a, s)
	return m
}
