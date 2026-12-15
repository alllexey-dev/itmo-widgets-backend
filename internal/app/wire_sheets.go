package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/sheets"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

// wireSheets builds the sheets module (internal/feature/sheets) from the app's dependencies. It is the only place that
// binds this module's internal/ports providers to their consumers; only the sheets unit edits this file.
//
// Provides the sheet rule statistics to admin.
func wireSheets(a *App) module.Module {
	return sheets.New(sheets.Deps{
		DB:      a.db,
		Clock:   a.clock,
		Enabled: a.cfg.SheetRules.Enabled,
	})
}
