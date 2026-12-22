package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/services"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireServices builds the services module (internal/feature/services): the site's web services and who may open them.
//
// Provides ServicePairing (connections, bound late), ServicesAdmin (admin) and ServicesAccountDeletion (users). With
// the module off its routes are gone, so the proxy opens no closed service, and its tables still decide pairings.
func wireServices(a *App) module.Module {
	m := services.New(services.Deps{
		DB:          a.db,
		Clock:       a.clock,
		Log:         a.log,
		SiteOrigin:  a.cfg.SiteOrigin,
		Sessions:    provided[ports.BrowserSessions](a),
		Connections: provided[ports.ClientConnections](a),
		Users:       provided[ports.UserReader](a),
		Locker:      provided[ports.UserLocker](a),
	})
	provide[ports.ServicePairing](a, m.Pairing())
	provide[ports.ServicesAdmin](a, m.Admin())
	provide[ports.ServicesAccountDeletion](a, m.AccountDeletion())
	return m
}
