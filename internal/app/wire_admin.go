package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/admin"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireAdmin builds the admin module (internal/feature/admin) from the app's dependencies. Admin is built last and
// consumes the ports of every other module; it provides none. Each half has a wire file of its own, edited only by
// its unit: wire_admin_ops.go and wire_admin_stats.go.
func wireAdmin(a *App) module.Module {
	return admin.New(admin.Deps{
		Ops:   adminOpsDeps(a),
		Stats: adminStatsDeps(a),
	})
}
