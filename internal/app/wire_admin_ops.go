package app

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/admin/ops"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// adminOpsDeps are the dependencies of the operations half of admin (internal/feature/admin/ops); only the admin ops
// unit edits this file. Admin is built last, so every port it consumes is already provided; a module that is switched off
// still provides its read ports (provide.go), so admin shows what its tables hold.
func adminOpsDeps(a *App) ops.Deps {
	return ops.Deps{
		DB:                 a.db,
		Clock:              a.clock,
		Log:                a.log,
		ReviewsSyncEnabled: a.cfg.ReviewsSync.Enabled,
		AISummary: ops.AISummaryConfig{
			Enabled:     a.cfg.AISummary.Enabled,
			DailyBudget: a.cfg.AISummary.DailyRequestBudget,
			BudgetZone:  a.cfg.AISummary.BudgetZone,
		},
		Roles:           provided[ports.Roles](a),
		Users:           provided[ports.UserAdmin](a),
		LastSeen:        provided[ports.UserLastSeen](a),
		Social:          provided[ports.SocialAdmin](a),
		Push:            provided[ports.PushAdmin](a),
		Links:           provided[ports.LinksAdmin](a),
		Clients:         provided[ports.ClientsAdmin](a),
		Connections:     provided[ports.ConnectionsAdmin](a),
		Moderation:      provided[ports.ModerationAdmin](a),
		ModerationReads: provided[ports.ModerationReads](a),
		AppVersions:     provided[ports.AppVersionAdmin](a),
		SportCatalog:    provided[ports.SportCatalogAdmin](a),
		SportQueue:      provided[ports.SportQueueAdmin](a),
		SheetRules:      provided[ports.SheetRuleStatistics](a),
		Credentials:     provided[ports.CredentialsAdmin](a),
		Reviews:         provided[ports.ReviewsAdmin](a),
		ReviewsSync:     provided[ports.ReviewsSyncAdmin](a),
		Summaries:       provided[ports.SummariesAdmin](a),
		TeacherNames:    provided[ports.TeacherNames](a),
		Services:        provided[ports.ServicesAdmin](a),
	}
}
