package adminstats

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/admin/page"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	fake "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
)

// The ISUs of AdminApiSecurityTest.
const (
	adminISU     = 970100
	moderatorISU = 970200
	studentISU   = 970300
)

// adminRoutes are the routes of this half in the request list of AdminApiSecurityTest.
var adminRoutes = []string{
	"/api/admin/dashboard",
	"/api/admin/audit?page=0&size=10",
	"/api/admin/audit?actorIsu=970100&action=ROLE_GRANTED&targetType=user&target=user:970001&from=2026-09-01&to=2026-09-24",
	"/api/admin/stats/sport",
	"/api/admin/stats/sport?from=2026-09-01&to=2026-09-24",
	"/api/admin/stats/moderation",
	"/api/admin/stats/moderation?from=2026-09-18&to=2026-09-24",
	"/api/admin/stats/features",
	"/api/admin/stats/features?from=2026-09-18&to=2026-09-24",
	"/api/admin/stats/audience",
	"/api/admin/stats/audience?from=2026-09-18&to=2026-09-24",
	"/api/admin/stats/server",
	"/api/admin/stats/server?from=2026-09-18&to=2026-09-24",
}

type securityFixture struct {
	srv   *apitest.Server
	f     *figures
	reads *reads
	roles *fakeRoles
	admin uuid.UUID
}

// newSecurityFixture serves the half over the port fakes with the clock of AdminApiSecurityTest (today is
// 2026-09-24 in Moscow). The audit reads go to an audit fake, as the Kotlin test mocked the repository.
func newSecurityFixture(t *testing.T) *securityFixture {
	t.Helper()
	r := &reads{}
	f := &figures{reads: r, fillDays: true}
	roles := &fakeRoles{admins: map[uuid.UUID]bool{}, moderators: map[uuid.UUID]bool{}}
	svc := &service{deps: f.deps(roles, fake.At(time.Date(2026, 9, 24, 12, 0, 0, 0, stats.Zone))), audits: recordedAudits{r}}
	h := &Handlers{api: svc}
	srv := apitest.New(t, testModule{h})
	fx := &securityFixture{srv: srv, f: f, reads: r, roles: roles, admin: srv.Enroll(adminISU)}
	roles.admins[fx.admin] = true
	roles.moderators[srv.Enroll(moderatorISU)] = true
	srv.Enroll(studentISU)
	return fx
}

// recordedAudits is an empty audit table that records its reads: the security rules of the audit page are the
// service's, its SQL is tested on PostgreSQL.
type recordedAudits struct{ reads *reads }

func (a recordedAudits) page(context.Context, auditQuery, page.Request) (int64, []auditRow, error) {
	a.reads.add("audit")
	return 0, nil, nil
}

func (fx *securityFixture) do(t *testing.T, target string, with ...apitest.With) *apitest.Result {
	t.Helper()
	return fx.srv.Do(t, http.MethodGet, target, nil, with...)
}

func wantError(t *testing.T, res *apitest.Result, target string, status int, code string) {
	t.Helper()
	if res.Status != status || res.ErrorCode(t) != code {
		t.Fatalf("%s: %d %s, want %d %s: %s", target, res.Status, res.ErrorCode(t), status, code, res.Body)
	}
}

func (fx *securityFixture) wantNoReads(t *testing.T) {
	t.Helper()
	if got := fx.reads.list(); len(got) != 0 {
		t.Fatalf("figures read: %v", got)
	}
}

func TestAnonymousCallersAreDeniedBeforeTheServices(t *testing.T) {
	fx := newSecurityFixture(t)
	for _, target := range adminRoutes {
		wantError(t, fx.do(t, target), target, http.StatusUnauthorized, "unauthorized")
	}
	fx.wantNoReads(t)
	if fx.roles.checks != 0 {
		t.Fatalf("role checks = %d, want none", fx.roles.checks)
	}
}

func TestOnlyAdminsReadTheStatistics(t *testing.T) {
	fx := newSecurityFixture(t)
	for _, isu := range []int{studentISU, moderatorISU} {
		for _, target := range adminRoutes {
			wantError(t, fx.do(t, target, apitest.Bearer(isu)), target, http.StatusForbidden, "permission_denied")
		}
	}
	fx.wantNoReads(t)
	for _, target := range adminRoutes {
		if res := fx.do(t, target, apitest.Bearer(adminISU)); res.Status != http.StatusOK {
			t.Fatalf("%s: admin gets %d: %s", target, res.Status, res.Body)
		}
	}
}

func TestWebConnectionsNeedARecentApproval(t *testing.T) {
	fx := newSecurityFixture(t)
	fx.srv.Connections.Add("iwc_stale", &auth.Connection{UserID: fx.admin, Client: "web", ApprovedAt: time.Unix(0, 0), FreshForAdmin: false})
	fx.srv.Connections.Add("iwc_fresh", &auth.Connection{UserID: fx.admin, Client: "web", ApprovedAt: time.Now(), FreshForAdmin: true})
	cookie := func(token string) apitest.With { return apitest.Header("Cookie", auth.CookieName+"="+token) }
	for _, target := range adminRoutes {
		res := fx.do(t, target, cookie("iwc_stale"), apitest.Header("X-Web-Request", "1"))
		wantError(t, res, target, http.StatusUnauthorized, "reauth_required")
	}
	fx.wantNoReads(t)
	if fx.roles.checks != 0 {
		t.Fatalf("role checks = %d, want none", fx.roles.checks)
	}
	// A read needs no web header; the same admin with a fresh approval reaches every route.
	for _, target := range adminRoutes {
		if res := fx.do(t, target, cookie("iwc_fresh")); res.Status != http.StatusOK {
			t.Fatalf("%s: fresh web connection gets %d: %s", target, res.Status, res.Body)
		}
	}
}

func TestAuditParametersAndPageBoundsAreValidated(t *testing.T) {
	fx := newSecurityFixture(t)
	for _, target := range []string{
		"/api/admin/audit?page=-1",
		"/api/admin/audit?size=0",
		"/api/admin/audit?size=101",
		"/api/admin/audit?from=2026-09-24&to=2026-09-23",
	} {
		wantError(t, fx.do(t, target, apitest.Bearer(adminISU)), target, http.StatusBadRequest, "invalid_request_data")
	}
	for _, target := range []string{
		"/api/admin/audit?action=ROLE_DELETED",
		"/api/admin/audit?from=24.09.2026",
		"/api/admin/audit?to=2026-13-01",
		"/api/admin/audit?actorIsu=abc",
		"/api/admin/audit?actorIsu=2147483648",
		"/api/admin/audit?page=first",
		"/api/admin/audit?from=10000-01-01",
	} {
		wantError(t, fx.do(t, target, apitest.Bearer(adminISU)), target, http.StatusBadRequest, "invalid_request")
	}
	fx.wantNoReads(t)

	// Parameters are bound before the role is checked, and the role before the page and the days.
	wantError(t, fx.do(t, "/api/admin/audit?actorIsu=abc", apitest.Bearer(studentISU)), "student, unreadable", http.StatusBadRequest, "invalid_request")
	wantError(t, fx.do(t, "/api/admin/audit?page=-1", apitest.Bearer(moderatorISU)), "moderator, bad page", http.StatusForbidden, "permission_denied")
	wantError(t, fx.do(t, "/api/admin/audit?from=2026-09-24&to=2026-09-23", apitest.Bearer(moderatorISU)), "moderator, reversed days",
		http.StatusForbidden, "permission_denied")
	fx.wantNoReads(t)
}

func TestAStatisticsPeriodIsValidatedBeforeAnyQuery(t *testing.T) {
	fx := newSecurityFixture(t)
	rejected := []struct{ query, code string }{
		{"to=2026-09-25", "invalid_request_data"},
		{"from=2026-09-25", "invalid_request_data"},
		{"from=2026-09-24&to=2026-09-23", "invalid_request_data"},
		{"from=2023-09-20&to=2026-09-24", "invalid_request_data"},
		{"from=2026-13-01", "invalid_request"},
		{"to=yesterday", "invalid_request"},
		// java.time reads a signed year of five digits: the period rules answer it, not the parser.
		{"from=%2B10000-01-01&to=%2B10000-01-02", "invalid_request_data"},
		{"from=%2B10000-01-01", "invalid_request_data"},
		{"from=-10000-01-01", "invalid_request_data"},
		{"to=10000-01-01", "invalid_request"},
		{"to=%2B2026-09-24", "invalid_request"},
		{"to=%2B10000-02-30", "invalid_request"},
	}
	for _, route := range []string{"sport", "moderation", "features", "audience", "server"} {
		for _, tc := range rejected {
			target := "/api/admin/stats/" + route + "?" + tc.query
			wantError(t, fx.do(t, target, apitest.Bearer(adminISU)), target, http.StatusBadRequest, tc.code)
		}
		// An unreadable date is refused before the role, an invalid period after it.
		target := "/api/admin/stats/" + route + "?to=yesterday"
		wantError(t, fx.do(t, target, apitest.Bearer(moderatorISU)), target, http.StatusBadRequest, "invalid_request")
		target = "/api/admin/stats/" + route + "?to=2026-09-25"
		wantError(t, fx.do(t, target, apitest.Bearer(moderatorISU)), target, http.StatusForbidden, "permission_denied")
	}
	fx.wantNoReads(t)

	// 1100 days is the longest period.
	fx.f.periods = nil
	res := fx.do(t, "/api/admin/stats/sport?from=2023-09-21&to=2026-09-24", apitest.Bearer(adminISU))
	if res.Status != http.StatusOK {
		t.Fatalf("1100 days: %d: %s", res.Status, res.Body)
	}
	var got struct {
		Days []struct{} `json:"days"`
	}
	res.Data(t, &got)
	if len(got.Days) != 1100 || len(fx.f.periods) != 1 || len(fx.f.periods[0].Days()) != 1100 {
		t.Fatalf("days = %d, periods = %v", len(got.Days), fx.f.periods)
	}
}
