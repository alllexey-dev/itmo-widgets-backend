package ops

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Kotlin AdminApiSecurityTest, the routes of this half.

const (
	studentISU   = 975101
	moderatorISU = 975102
	adminISU     = 975103
	authorISU    = 975201
	summaryISU   = 975301
	// goodCredential is a made-up value of a valid shape.
	goodCredential = "synthetic-credential-value-0123456789"
	// policy is the moderation settings of the Kotlin test, which the real moderation module accepts.
	policy = `{"policies":{"SUBJECT_RESOURCE":{"premoderation":true,"reportThreshold":3,"voteThreshold":-3,` +
		`"dailySubmissionLimit":5,"dailyReportLimit":10},"TEACHER_REVIEW":{"premoderation":true,"reportThreshold":3,` +
		`"voteThreshold":-3,"dailySubmissionLimit":20,"dailyReportLimit":10}}}`
)

type route struct {
	method, path string
	body         any
}

func (r route) String() string { return r.method + " " + r.path }

// moderationRoutes are the queue routes a moderator works; the ids are unknown, so they answer 404 past the role.
func moderationRoutes() []route {
	id := uuid.NewString()
	return []route{
		{"GET", "/api/admin/moderation/cases", nil},
		{"GET", "/api/admin/moderation/cases?status=RESOLVED&reason=REPORTS&page=0&size=5", nil},
		{"GET", "/api/admin/moderation/cases/" + id, nil},
		{"GET", fmt.Sprintf("/api/admin/moderation/restrictions?isu=%d&active=false", authorISU), nil},
		{"GET", "/api/admin/moderation/restrictions", nil},
		{"GET", "/api/admin/moderation/restrictions?q=%D0%B0%D0%B2%D1%82&active=false", nil},
		{"POST", "/api/admin/moderation/restrictions/" + id + "/revoke", nil},
		{"POST", "/api/admin/moderation/cases/" + id + "/decisions", `{"action":"APPROVE"}`},
		{"POST", "/api/admin/moderation/cases/" + id + "/decisions/" + uuid.NewString() + "/revert", nil},
	}
}

func adminRoutes(t *testing.T) []route {
	client, err := jsonx.Marshal(contract.RoundTripHTTP[wire.ConnectionClientAdmin](t, "http/admin/adminConnectionClients_update.json"))
	if err != nil {
		t.Fatal(err)
	}
	return []route{
		{"GET", "/api/admin/moderation/settings", nil},
		{"PUT", "/api/admin/moderation/settings", policy},
		{"GET", "/api/admin/users?query=P32&page=0&size=10", nil},
		{"GET", "/api/admin/users?role=MODERATOR&restricted=true", nil},
		{"GET", fmt.Sprintf("/api/admin/users/%d", authorISU), nil},
		{"PUT", fmt.Sprintf("/api/admin/users/%d/roles/MODERATOR", authorISU), nil},
		{"DELETE", fmt.Sprintf("/api/admin/users/%d/roles/MODERATOR", authorISU), nil},
		{"PUT", fmt.Sprintf("/api/admin/users/%d/agent-access", authorISU), `{"enabled":true}`},
		{"GET", "/api/admin/friends/graph", nil},
		{"GET", "/api/admin/system/sport", nil},
		{"GET", "/api/admin/system/sport/settings", nil},
		{"PUT", "/api/admin/system/sport/settings", `{"autoSignLimit":12}`},
		{"GET", "/api/admin/system/app-version", nil},
		{"PUT", "/api/admin/system/app-version", `{"latest":"2.3","minimum":"2.1","note":"Новое"}`},
		{"GET", "/api/admin/system/app-version?platform=IOS", nil},
		{"PUT", "/api/admin/system/app-version?platform=IOS", `{"latest":"2.4","minimum":"2.3"}`},
		{"GET", "/api/admin/system/client-versions", nil},
		{"GET", "/api/admin/system/clients", nil},
		{"GET", "/api/admin/system/sheet-rules", nil},
		{"GET", "/api/admin/system/credentials", nil},
		{"PUT", "/api/admin/system/credentials/ISU_KEYCLOAK_IDENTITY", `{"value":"` + goodCredential + `"}`},
		{"GET", "/api/admin/reviews/sync", nil},
		{"POST", "/api/admin/reviews/sync", nil},
		{"GET", "/api/admin/reviews/verification", nil},
		{"GET", "/api/admin/reviews/summaries", nil},
		{"POST", "/api/admin/reviews/summaries/run", nil},
		{"GET", "/api/admin/reviews/summaries/teachers?status=FAILED&page=0&size=10", nil},
		{"POST", fmt.Sprintf("/api/admin/reviews/summaries/%d/regenerate", summaryISU), nil},
		{"PUT", fmt.Sprintf("/api/admin/reviews/summaries/%d/hidden", summaryISU), `{"hidden":true}`},
		{"GET", "/api/admin/connection-clients", nil},
		{"PUT", "/api/admin/connection-clients/itmo-mcp", client},
		{"GET", "/api/admin/services", nil},
		{"PUT", "/api/admin/services/synthetic-service", serviceBody},
		{"POST", "/api/admin/services/synthetic-service/secret", nil},
		{"GET", "/api/admin/services/synthetic-service/access", nil},
		{"PUT", fmt.Sprintf("/api/admin/services/synthetic-service/access/%d", authorISU), `{"role":"member"}`},
		{"DELETE", fmt.Sprintf("/api/admin/services/synthetic-service/access/%d", authorISU), nil},
	}
}

// securityWorld has a student, a moderator, an admin, a user to act on and a summary to regenerate.
func securityWorld(t *testing.T) *world {
	w := newWorld(t)
	w.user(t, studentISU)
	w.user(t, moderatorISU, wire.UserRoleModerator)
	w.user(t, adminISU, wire.UserRoleAdmin)
	w.user(t, authorISU)
	hash := "synthetic-hash"
	w.summaries[summaryISU] = ports.TeacherSummaryRow{TeacherISU: summaryISU, InputHash: &hash, InputCount: 5}
	return w.serve(t)
}

func (w *world) noDataReached(t *testing.T) {
	t.Helper()
	if touched := w.touches(); len(touched) != 0 {
		t.Fatalf("ports reached: %q", touched)
	}
	w.wantAudits(t)
}

func TestAnonymousCallersAreDeniedEveryRouteBeforeServices(t *testing.T) {
	w := securityWorld(t)
	for _, r := range append(moderationRoutes(), adminRoutes(t)...) {
		res := w.srv.Do(t, r.method, r.path, r.body)
		if res.Status != http.StatusUnauthorized || res.ErrorCode(t) != "unauthorized" {
			t.Fatalf("%s: %d %s", r, res.Status, res.Body)
		}
	}
	w.noDataReached(t)
}

func TestARegularUserIsDeniedEveryRouteWithoutDataAccess(t *testing.T) {
	w := securityWorld(t)
	for _, r := range append(moderationRoutes(), adminRoutes(t)...) {
		w.fails(t, studentISU, r.method, r.path, r.body, http.StatusForbidden, "permission_denied", "")
	}
	w.noDataReached(t)
}

func TestAModeratorWorksTheQueueButNoAdminRoute(t *testing.T) {
	w := securityWorld(t)
	for _, r := range moderationRoutes() {
		res := w.do(t, moderatorISU, r.method, r.path, r.body)
		if res.Status != http.StatusOK && res.Status != http.StatusNotFound {
			t.Fatalf("%s: %d %s", r, res.Status, res.Body)
		}
	}
	for _, r := range adminRoutes(t) {
		w.fails(t, moderatorISU, r.method, r.path, r.body, http.StatusForbidden, "permission_denied", "")
	}
	w.noDataReached(t)
	var roles int
	ctx := t.Context()
	if err := w.d.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM user_roles`).Scan(&roles); err != nil || roles != 2 {
		t.Fatalf("%d roles, %v", roles, err)
	}
}

func TestAnAdminReachesEveryRoute(t *testing.T) {
	w := securityWorld(t)
	for _, r := range append(moderationRoutes(), adminRoutes(t)...) {
		res := w.do(t, adminISU, r.method, r.path, r.body)
		if res.Status != http.StatusOK && !(res.Status == http.StatusNotFound && strings.Contains(r.path, "/api/admin/moderation/")) {
			t.Fatalf("%s: %d %s", r, res.Status, res.Body)
		}
	}
	if w.replaced["ISU_KEYCLOAK_IDENTITY"] != goodCredential {
		t.Fatalf("%v", w.replaced)
	}
}

// A web connection reads with its cookie; a mutation needs `X-Web-Request: 1`; an approval older than
// WEB_ADMIN_MAX_AGE must be made again before any route of the half.
func TestTheWebConnectionCookie(t *testing.T) {
	w := securityWorld(t)
	admin, _, err := w.users.Service().EnrolledIDByISU(t.Context(), adminISU)
	if err != nil {
		t.Fatal(err)
	}
	fresh := w.web(admin, true)
	if res := w.srv.Do(t, "GET", "/api/admin/system/sport/settings", nil, fresh); res.Status != http.StatusOK {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	w.touched = nil
	for _, r := range []route{
		{"PUT", "/api/admin/system/sport/settings", `{"autoSignLimit":12}`},
		{"PUT", "/api/admin/system/credentials/ISU_KEYCLOAK_IDENTITY", `{"value":"` + goodCredential + `"}`},
		{"POST", fmt.Sprintf("/api/admin/reviews/summaries/%d/regenerate", summaryISU), nil},
		{"PUT", fmt.Sprintf("/api/admin/reviews/summaries/%d/hidden", summaryISU), `{"hidden":true}`},
	} {
		res := w.srv.Do(t, r.method, r.path, r.body, fresh)
		if res.Status != http.StatusForbidden || res.ErrorCode(t) != "csrf" {
			t.Fatalf("%s: %d %s", r, res.Status, res.Body)
		}
	}
	w.noDataReached(t)
	res := w.srv.Do(t, "PUT", "/api/admin/system/sport/settings", `{"autoSignLimit":12}`, fresh,
		apitest.Header("X-Web-Request", "1"))
	if res.Status != http.StatusOK {
		t.Fatalf("%d %s", res.Status, res.Body)
	}

	w = securityWorld(t)
	stale := w.web(admin, false)
	for _, r := range append(moderationRoutes(), adminRoutes(t)...) {
		res := w.srv.Do(t, r.method, r.path, r.body, stale, apitest.Header("X-Web-Request", "1"))
		if res.Status != http.StatusUnauthorized || res.ErrorCode(t) != "reauth_required" {
			t.Fatalf("%s: %d %s", r, res.Status, res.Body)
		}
	}
	w.noDataReached(t)
}

// Credential answers never carry a value; unknown and refresh-issued keys and unreadable bodies are rejected without
// echoing the value.
func TestCredentialValuesNeverLeave(t *testing.T) {
	w := securityWorld(t)
	path := "/api/admin/system/credentials/"
	res := w.do(t, adminISU, "PUT", path+"ISU_KEYCLOAK_IDENTITY", `{"value":"  `+goodCredential+`  "}`)
	if res.Status != http.StatusOK || strings.Contains(string(res.Body), goodCredential) {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	if w.replaced["ISU_KEYCLOAK_IDENTITY"] != goodCredential {
		t.Fatalf("stored %q", w.replaced["ISU_KEYCLOAK_IDENTITY"])
	}
	for _, c := range []struct {
		key, body, code, message string
	}{
		{"UNKNOWN_KEY", `{"value":"` + goodCredential + `"}`, "invalid_request", ""},
		{"MY_ITMO_ACCESS_TOKEN", `{"value":"` + goodCredential + `"}`, "invalid_request_data", "Credential is not replaceable"},
		{"MY_ITMO_ID_TOKEN", `{"value":"` + goodCredential + `"}`, "invalid_request_data", "Credential is not replaceable"},
		{"GEMINI_API_KEY", `{"value":"short-synthetic"}`, "invalid_request_data", "Invalid credential value"},
		{"GEMINI_API_KEY", `{"value":"synthetic;credential-value-0123"}`, "invalid_request_data", "Invalid credential value"},
		{"GEMINI_API_KEY", `{"value":"synthetic credential value 0123"}`, "invalid_request_data", "Invalid credential value"},
		{"GEMINI_API_KEY", `{"value":"` + strings.Repeat("x", 8193) + `"}`, "invalid_request_data", "Invalid credential value"},
		{"GEMINI_API_KEY", `{"value":"` + goodCredential, "invalid_request", ""},
		{"GEMINI_API_KEY", `{}`, "invalid_request", ""},
	} {
		w.fails(t, adminISU, "PUT", path+c.key, c.body, http.StatusBadRequest, c.code, c.message)
		if res := w.do(t, adminISU, "PUT", path+c.key, c.body); strings.Contains(string(res.Body), "synthetic") {
			t.Fatalf("%s echoes the value: %s", c.key, res.Body)
		}
	}
	if len(w.replaced) != 1 {
		t.Fatalf("%v", w.replaced)
	}
}

// ADMIN is not managed by the API, the search text is bounded and the pages are validated, after the role.
func TestRolesAndPageBounds(t *testing.T) {
	w := securityWorld(t)
	for _, c := range []struct {
		method, path, message string
	}{
		{"PUT", fmt.Sprintf("/api/admin/users/%d/roles/ADMIN", authorISU), "Only the MODERATOR role is managed here"},
		{"DELETE", fmt.Sprintf("/api/admin/users/%d/roles/ADMIN", adminISU), "Only the MODERATOR role is managed here"},
		{"PUT", fmt.Sprintf("/api/admin/users/%d/roles/moderator", authorISU), "Only the MODERATOR role is managed here"},
		{"GET", "/api/admin/users?size=101", ""},
		{"GET", "/api/admin/users?size=0", ""},
		{"GET", "/api/admin/users?page=-1", ""},
		{"GET", "/api/admin/users?query=" + strings.Repeat("a", 101), "Search query is too long"},
		{"GET", "/api/admin/reviews/summaries/teachers?size=101", ""},
		{"GET", "/api/admin/moderation/cases?size=101", ""},
		{"GET", "/api/admin/moderation/restrictions?q=" + strings.Repeat("a", 101), "Search query is too long"},
	} {
		w.fails(t, adminISU, c.method, c.path, nil, http.StatusBadRequest, "invalid_request_data", c.message)
		w.fails(t, studentISU, c.method, c.path, nil, http.StatusForbidden, "permission_denied", "")
	}
	// A hundred characters is the longest search.
	w.ok(t, adminISU, "GET", "/api/admin/users?query="+strings.Repeat("я", 100), nil, nil)
	w.wantAudits(t)
}
