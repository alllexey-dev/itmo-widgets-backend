// Package ops is the operations half of the admin module: /api/admin/{users,friends,system,moderation,reviews,
// connection-clients}. It ports the Kotlin controllers and services behind them (AdminUsersService,
// AdminFriendsService, AdminSystemService, AdminSheetRulesService, AdminConnectionClientsService, AdminReviewsService,
// AdminAiSummariesService and the admin-facing part of AdminModerationService) and the helpers they share
// (AdminSearch, AdminUserSummaries, AdminRestrictionViews).
//
// Admin owns no table here: it reads and changes the other features only through internal/ports and records its
// changes in the admin audit (internal/platform/audit), in the transaction of the change where Kotlin does. Roles are
// checked in the services through ports.Roles, at the place Kotlin checks them, so a caller without the role gets 403
// before any data is read; a web connection whose phone approval is older than WEB_ADMIN_MAX_AGE is turned away
// before routing by the connection filter (401 reauth_required), as in Kotlin.
package ops

import (
	"log/slog"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// AISummaryConfig is what the summaries page shows of the AI summary settings (Kotlin AiSummaryConfig).
type AISummaryConfig struct {
	Enabled bool
	// Model is the configured model id; blank is answered as null.
	Model       string
	DailyBudget int
	// BudgetZone is the IANA zone whose day the budget counts; an unknown one counts UTC days.
	BudgetZone string
}

// Deps are what the half is built from: the platform pieces, the switches it shows, and the ports of the features
// it sits on.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
	Log   *slog.Logger

	// ReviewsSyncEnabled is REVIEWS_SYNC_ENABLED, shown on the sync page.
	ReviewsSyncEnabled bool
	AISummary          AISummaryConfig

	Roles           ports.Roles
	Users           ports.UserAdmin
	LastSeen        ports.UserLastSeen
	Social          ports.SocialAdmin
	Push            ports.PushAdmin
	Links           ports.LinksAdmin
	Clients         ports.ClientsAdmin
	Connections     ports.ConnectionsAdmin
	Moderation      ports.ModerationAdmin
	ModerationReads ports.ModerationReads
	AppVersions     ports.AppVersionAdmin
	SportCatalog    ports.SportCatalogAdmin
	SportQueue      ports.SportQueueAdmin
	SheetRules      ports.SheetRuleStatistics
	Credentials     ports.CredentialsAdmin
	Reviews         ports.ReviewsAdmin
	ReviewsSync     ports.ReviewsSyncAdmin
	Summaries       ports.SummariesAdmin
	// TeacherNames names teachers after the transactions; nil leaves every name unknown.
	TeacherNames ports.TeacherNames
}

// Handlers are the routes of the half.
type Handlers struct {
	svc        backend
	moderation ports.ModerationAdmin
}

// New builds the half.
func New(deps Deps) *Handlers {
	return &Handlers{svc: newService(deps), moderation: deps.Moderation}
}

func newService(deps Deps) *service {
	log := deps.Log
	if log == nil {
		log = slog.Default()
	}
	zone := time.UTC
	if deps.AISummary.BudgetZone != "" {
		if z, err := time.LoadLocation(deps.AISummary.BudgetZone); err == nil {
			zone = z
		}
	}
	return &service{
		Deps:       deps,
		log:        log.With("module", "admin"),
		audit:      audit.New(deps.DB, deps.Clock),
		budgetZone: zone,
	}
}

// Routes registers the routes of the half.
func (h *Handlers) Routes(r *httpx.Router) { h.routes(r) }
