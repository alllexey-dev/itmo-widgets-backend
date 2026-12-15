package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/connections"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireConnections builds the connections module (internal/feature/connections) from the app's dependencies. It is the
// only place that binds this module's internal/ports providers to their consumers; only the connections unit edits this
// file.
//
// Binds a.ports.Connections (auth.ConnectionResolver) and a.ports.Sessions (auth.ClientSessions) to this module in wave
// 1, and provides the client events to social, sport and activity.
func wireConnections(a *App) module.Module {
	return connections.New(connections.Deps{
		DB:    a.db,
		Clock: a.clock,
	})
}
