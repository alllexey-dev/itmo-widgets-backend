package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/connections"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireConnections builds the connections module (internal/feature/connections) from the app's dependencies. It is the
// only place that binds this module's internal/ports providers to their consumers; only the connections unit edits this
// file.
//
// Binds a.ports.Connections (auth.ConnectionResolver) and a.ports.Sessions (auth.ClientSessions) to this module, and
// provides AgentEvents and AgentReachability (social, sport), ConnectionLastUsed (activity) and ConnectionsAdmin
// (admin). The CONNECTIONS usage row is m.Usage(), for the admin statistics of wave 2.
//
// Interrupts is left unset: internal/app has no hook yet that tells a module the process is shutting down or lost the
// lease. Until it has one, a parked long-poll ends by its own deadline (at most 30 s), an event, its successor or the
// client going away; the agent then polls again.
func wireConnections(a *App) module.Module {
	m := connections.New(connections.Deps{
		DB:             a.db,
		Clock:          a.clock,
		Log:            a.log,
		Config:         a.cfg.Connections,
		TrustedProxies: a.cfg.HTTP.TrustedProxies,
		Counters:       a.counters,
		Counts:         metrics.NewDailyCounterReader(a.db),
		Lease:          a.lease,
		Push:           provided[ports.PushSender](a),
		Devices:        provided[ports.InstallDevices](a),
		Installs:       provided[ports.ClientInstalls](a),
		Users:          provided[ports.UserReader](a),
		Locker:         provided[ports.UserLocker](a),
	})
	a.ports.Connections = m.Resolver()
	a.ports.Sessions = m.Sessions()
	provide[ports.AgentEvents](a, m.Events())
	provide[ports.AgentReachability](a, m.Reachability())
	provide[ports.ConnectionLastUsed](a, m.LastUsed())
	provide[ports.ConnectionsAdmin](a, m.Admin())
	addUsage(a, m.Usage())
	return m
}
