package app

import "github.com/alllexey-dev/itmo-widgets-backend/internal/feature/admin/ops"

// adminOpsDeps are the dependencies of the operations half of admin (internal/feature/admin/ops); only the admin ops
// unit edits this file.
func adminOpsDeps(a *App) ops.Deps {
	return ops.Deps{
		DB:    a.db,
		Clock: a.clock,
	}
}
