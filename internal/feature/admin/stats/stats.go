// Package adminstats is the statistics half of the admin module: /api/admin/{stats,dashboard,audit}. It composes the
// statistics each feature offers through internal/ports, the daily counters of internal/platform/metrics and the
// feature-use rows internal/app collects (docs/contracts/admin.md, docs/contracts/server-statistics.md).
//
// Every route is ADMIN only. The checks run in the Kotlin order: the security chain (401, and 401 reauth_required
// for a web connection approved longer than WEB_ADMIN_MAX_AGE ago), then the query parameters (400
// invalid_request), then the role inside the read-only transaction (403 permission_denied), then the period or page
// (400 invalid_request_data), and only then the figures.
package adminstats

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// CounterDays is the part of metrics.DailyCounterReader the server tab reads.
type CounterDays interface {
	FirstDay(ctx context.Context) (*jsonx.LocalDate, error)
}

// HTTPFigures is metrics.HTTPStatistics.
type HTTPFigures interface {
	Stats(ctx context.Context, period stats.Period) (metrics.HTTPStats, error)
}

// Deps are what the half is built from: the platform pieces and the statistics ports of the other features.
type Deps struct {
	// DB holds the read-only transaction of every route and the audit table; nil runs without a transaction (tests
	// over fakes that never reach the audit table).
	DB    *db.DB
	Clock clock.Clock
	// Usage are the feature-use rows of every module, in the build order of the modules. It is a func because the
	// list is complete only once every module is built.
	Usage func() []stats.UsageSource

	Roles        ports.Roles
	Users        ports.UserStatistics
	UserAdmin    ports.UserAdmin
	People       ports.PeopleStatistics
	Social       ports.SocialAdmin
	Connections  ports.ConnectionsAdmin
	Push         ports.PushAdmin
	Credentials  ports.CredentialsAdmin
	Links        ports.LinksAdmin
	Moderation   ports.ModerationReads
	Reviews      ports.ReviewsAdmin
	Sport        ports.SportQueueAdmin
	TeacherNames ports.TeacherNames
	Counters     CounterDays
	HTTP         HTTPFigures
}

// api is what the routes call, one method per route (the Kotlin services); the golden tests replace it as the
// Kotlin contract test mocked the services.
type api interface {
	audit(ctx context.Context, adminID uuid.UUID, filter auditFilter, page, size int) (wire.AdminPage[wire.AdminAuditEntry], error)
	dashboard(ctx context.Context, adminID uuid.UUID) (wire.AdminDashboard, error)
	sport(ctx context.Context, adminID uuid.UUID, from, to *jsonx.LocalDate) (wire.AdminSportStats, error)
	moderation(ctx context.Context, adminID uuid.UUID, from, to *jsonx.LocalDate) (wire.AdminModerationStats, error)
	features(ctx context.Context, adminID uuid.UUID, from, to *jsonx.LocalDate) (wire.AdminFeatureStats, error)
	audience(ctx context.Context, adminID uuid.UUID, from, to *jsonx.LocalDate) (wire.AdminAudienceStats, error)
	server(ctx context.Context, adminID uuid.UUID, from, to *jsonx.LocalDate) (wire.AdminServerStats, error)
}

// Handlers are the routes of the half.
type Handlers struct {
	api api
}

// New builds the half.
func New(deps Deps) *Handlers {
	return &Handlers{api: &service{deps: deps, audits: pgAuditStore{db: deps.DB}}}
}

// Routes registers the statistics, dashboard and audit routes.
func (h *Handlers) Routes(r *httpx.Router) {
	r.Handle("GET /api/admin/audit", h.auditPage)
	r.Handle("GET /api/admin/dashboard", h.dashboard)
	r.Handle("GET /api/admin/stats/sport", tab(h.api.sport))
	r.Handle("GET /api/admin/stats/moderation", tab(h.api.moderation))
	r.Handle("GET /api/admin/stats/features", tab(h.api.features))
	r.Handle("GET /api/admin/stats/audience", tab(h.api.audience))
	r.Handle("GET /api/admin/stats/server", tab(h.api.server))
}

// tab is one route of the statistics page: the optional days `from` and `to`, read before the role is checked.
func tab[T any](figures func(ctx context.Context, adminID uuid.UUID, from, to *jsonx.LocalDate) (T, error)) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		p, err := auth.Require(r.Context())
		if err != nil {
			return err
		}
		query := r.URL.Query()
		from, err := queryDay(query.Get("from"))
		if err != nil {
			return err
		}
		to, err := queryDay(query.Get("to"))
		if err != nil {
			return err
		}
		out, err := figures(r.Context(), p.UserID, from, to)
		if err != nil {
			return err
		}
		return httpx.OK(w, out)
	}
}

func (h *Handlers) dashboard(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	out, err := h.api.dashboard(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

// auditPage binds the parameters in the order of the Kotlin controller; the first unreadable one is 400
// invalid_request.
func (h *Handlers) auditPage(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	var filter auditFilter
	if filter.actorISU, err = httpx.QueryInt(r, "actorIsu"); err != nil {
		return err
	}
	if filter.action, err = httpx.QueryEnum[wire.AdminAuditAction](r, "action", wire.AdminAuditAction("").EnumValues()); err != nil {
		return err
	}
	filter.targetType = httpx.Query(r, "targetType")
	filter.target = httpx.Query(r, "target")
	if filter.from, err = queryDay(r.URL.Query().Get("from")); err != nil {
		return err
	}
	if filter.to, err = queryDay(r.URL.Query().Get("to")); err != nil {
		return err
	}
	pageNumber, err := intOr(r, "page", 0)
	if err != nil {
		return err
	}
	size, err := intOr(r, "size", wire.AdminPageDefaultSize)
	if err != nil {
		return err
	}
	out, err := h.api.audit(r.Context(), p.UserID, filter, pageNumber, size)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

// intOr is an Int query parameter with a Spring defaultValue: absent or empty is def.
func intOr(r *http.Request, name string, def int) (int, error) {
	v, err := httpx.QueryInt(r, name)
	if err != nil || v == nil {
		return def, err
	}
	return *v, nil
}
