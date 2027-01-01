//go:build !sportqueue

package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/sport/noqueue"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireSportAutomation is the sport_automation module of a build without the closed sport queues
// (docs/development.md, "Sport queues"): no routes, no jobs, and ports that answer that there are no queues.
func wireSportAutomation(a *App) module.Module {
	provide[ports.SportQueueRuns](a, noqueue.Runs{})
	provide[ports.SportQueueEntries](a, noqueue.Entries{})
	provide[ports.SportQueueAdmin](a, noqueue.Admin{})
	provide[ports.SportQueueAccountDeletion](a, noqueue.AccountDeletion{DB: a.db})
	provide[ports.RecapSport](a, noqueue.Recap{})
	return noqueue.Module{}
}
