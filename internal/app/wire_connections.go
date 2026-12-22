package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/connections"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireConnections builds the connections module (internal/feature/connections) from the app's dependencies. It is the
// only place that binds this module's internal/ports providers to their consumers; only the connections unit edits this
// file.
//
// Provides auth.ConnectionResolver and auth.ClientSessions (the security filters), AgentEvents and AgentReachability
// (sport), ConnectionLastUsed (activity), BrowserSessions and ClientConnections (services) and ConnectionsAdmin (admin). The CONNECTIONS usage row is m.Usage(),
// for the admin statistics.
//
// Interrupts closes when the process starts shutting down or loses the lease (interrupts.go): parked long-polls
// answer at once instead of outliving the drain.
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
		Interrupts:     a.interrupts.current,
		Push:           provided[ports.PushSender](a),
		Checks:         provided[ports.CheckRequestSender](a),
		Devices:        provided[ports.InstallDevices](a),
		Installs:       provided[ports.ClientInstalls](a),
		Users:          provided[ports.UserReader](a),
		Locker:         provided[ports.UserLocker](a),
	})
	provide[auth.ConnectionResolver](a, m.Resolver())
	provide[auth.ClientSessions](a, m.Sessions())
	provide[ports.SheetAgentPresence](a, m)
	provide[ports.AgentEvents](a, m.Events())
	provide[ports.AgentSportReports](a, m)
	provide[ports.AgentReachability](a, m.Reachability())
	provide[ports.ConnectionLastUsed](a, m.LastUsed())
	provide[ports.ConnectionsAdmin](a, m.Admin())
	provide[ports.ConnectionsAccountDeletion](a, m.AccountDeletion())
	provide[ports.BrowserSessions](a, m.BrowserSessions())
	provide[ports.ClientConnections](a, m.ClientConnections())
	// Sheets and services come after connections. Until sheets is bound, the watch list is unavailable.
	afterBuild(a, func() {
		m.BindSheets(provided[ports.SheetWatchSource](a))
		m.BindServices(provided[ports.ServicePairing](a))
	})
	addUsage(a, m.Usage())
	return m
}
