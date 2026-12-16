package app

import (
	adminstats "github.com/alllexey-dev/itmo-widgets-backend/internal/feature/admin/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
)

// adminStatsDeps are the dependencies of the statistics half of admin (internal/feature/admin/stats); only the admin
// stats unit edits this file.
func adminStatsDeps(a *App) adminstats.Deps {
	return adminstats.Deps{
		DB:    a.db,
		Clock: a.clock,
		Usage: func() []stats.UsageSource { return usageSources(a) },
	}
}
