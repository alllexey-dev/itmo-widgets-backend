package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/sheets"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireSheets builds the sheets module (internal/feature/sheets) from the app's dependencies. It is the only place that
// binds this module's internal/ports providers to their consumers; only the sheets unit edits this file.
//
// Provides the sheet rule statistics to admin. Links is built before sheets; with links switched off no link shows a
// sheet, so every sheet rule route answers 404.
func wireSheets(a *App) module.Module {
	m := sheets.New(sheets.Deps{
		DB:      a.db,
		Clock:   a.clock,
		Log:     a.log,
		Config:  a.cfg.SheetRules,
		Holder:  a.lease.Holder(),
		Lease:   a.lease,
		Trigger: a.sched.Trigger,
		Links:   provided[ports.SharedLinks](a),
		Locker:  provided[ports.UserLocker](a),
		Revoker: provided[ports.SheetSyncRevoker](a),
	})
	provide[ports.SheetRuleStatistics](a, m.Statistics())
	provide[ports.SheetSyncConsent](a, m)
	provide[ports.SheetWatchSource](a, m)
	return m
}
