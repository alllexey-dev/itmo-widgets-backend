package ops

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// fakeBackend answers every route with the value a case loaded from its fixture and records the call with its
// arguments, as the Kotlin contract test mocked the services. It is the backend and the moderation port at once.
type fakeBackend struct {
	calls []string
	out   any
	// body is the decoded request the call got, for the cases that send one.
	body any
}

func (f *fakeBackend) call(name string, args ...any) {
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = show(a)
	}
	f.calls = append(f.calls, name+"("+strings.Join(parts, ", ")+")")
}

// show prints a pointer as what it points to, or nil.
func show(a any) string {
	v := reflect.ValueOf(a)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return "nil"
		}
		return fmt.Sprint(v.Elem().Interface())
	}
	return fmt.Sprint(a)
}

func result[T any](f *fakeBackend) (T, error) {
	var zero T
	if f.out == nil {
		return zero, nil
	}
	return f.out.(T), nil
}

func (f *fakeBackend) searchUsers(_ context.Context, id uuid.UUID, query *string, role *wire.UserRole, restricted *bool,
	page, size int) (wire.AdminPage[wire.AdminUserItem], error) {
	f.call("searchUsers", id, query, role, restricted, page, size)
	return result[wire.AdminPage[wire.AdminUserItem]](f)
}

func (f *fakeBackend) userDetail(_ context.Context, id uuid.UUID, isu int) (wire.AdminUserDetail, error) {
	f.call("userDetail", id, isu)
	return result[wire.AdminUserDetail](f)
}

func (f *fakeBackend) grantRole(_ context.Context, id uuid.UUID, isu int, role string) ([]string, error) {
	f.call("grantRole", id, isu, role)
	return result[[]string](f)
}

func (f *fakeBackend) revokeRole(_ context.Context, id uuid.UUID, isu int, role string) ([]string, error) {
	f.call("revokeRole", id, isu, role)
	return result[[]string](f)
}

func (f *fakeBackend) setAgentAccess(_ context.Context, id uuid.UUID, isu int, enabled bool) (wire.AdminAgentAccess, error) {
	f.call("setAgentAccess", id, isu, enabled)
	return result[wire.AdminAgentAccess](f)
}

func (f *fakeBackend) friendsGraph(_ context.Context, id uuid.UUID) (wire.AdminFriendsGraph, error) {
	f.call("friendsGraph", id)
	return result[wire.AdminFriendsGraph](f)
}

func (f *fakeBackend) sportStatus(_ context.Context, id uuid.UUID) (wire.AdminSportStatus, error) {
	f.call("sportStatus", id)
	return result[wire.AdminSportStatus](f)
}

func (f *fakeBackend) sportSettings(_ context.Context, id uuid.UUID) (wire.AdminSportSettings, error) {
	f.call("sportSettings", id)
	return result[wire.AdminSportSettings](f)
}

func (f *fakeBackend) updateSportSettings(_ context.Context, id uuid.UUID, r wire.AdminSportSettingsRequest) (wire.AdminSportSettings, error) {
	f.call("updateSportSettings", id, r.AutoSignLimit)
	return result[wire.AdminSportSettings](f)
}

func (f *fakeBackend) appVersion(_ context.Context, id uuid.UUID, p client.AppPlatform) (wire.AdminAppVersion, error) {
	f.call("appVersion", id, p)
	return result[wire.AdminAppVersion](f)
}

func (f *fakeBackend) updateAppVersion(_ context.Context, id uuid.UUID, p client.AppPlatform,
	r wire.AdminAppVersionRequest) (wire.AdminAppVersion, error) {
	f.call("updateAppVersion", id, p, r.Latest, r.Minimum, fmt.Sprintf("%q", r.Note))
	return result[wire.AdminAppVersion](f)
}

func (f *fakeBackend) clientVersions(_ context.Context, id uuid.UUID) (wire.AdminClientVersions, error) {
	f.call("clientVersions", id)
	return result[wire.AdminClientVersions](f)
}

func (f *fakeBackend) clients(_ context.Context, id uuid.UUID) (wire.AdminClients, error) {
	f.call("clients", id)
	return result[wire.AdminClients](f)
}

func (f *fakeBackend) sheetRules(_ context.Context, id uuid.UUID) (wire.AdminSheetRules, error) {
	f.call("sheetRules", id)
	return result[wire.AdminSheetRules](f)
}

func (f *fakeBackend) credentials(_ context.Context, id uuid.UUID) ([]wire.AdminServiceCredential, error) {
	f.call("credentials", id)
	return result[[]wire.AdminServiceCredential](f)
}

func (f *fakeBackend) replaceCredential(_ context.Context, id uuid.UUID, key wire.ServiceCredential,
	value string) ([]wire.AdminServiceCredential, error) {
	f.call("replaceCredential", id, key, value)
	return result[[]wire.AdminServiceCredential](f)
}

func (f *fakeBackend) connectionClients(_ context.Context, id uuid.UUID) ([]wire.ConnectionClientAdmin, error) {
	f.call("connectionClients", id)
	return result[[]wire.ConnectionClientAdmin](f)
}

func (f *fakeBackend) updateConnectionClient(_ context.Context, id uuid.UUID, clientID string,
	r wire.ConnectionClientAdmin) (wire.ConnectionClientAdmin, error) {
	f.call("updateConnectionClient", id, clientID)
	f.body = r
	return result[wire.ConnectionClientAdmin](f)
}

func (f *fakeBackend) services(_ context.Context, id uuid.UUID) ([]wire.AdminService, error) {
	f.call("services", id)
	return result[[]wire.AdminService](f)
}

func (f *fakeBackend) saveService(_ context.Context, id uuid.UUID, service string, r wire.AdminServiceRequest) (wire.AdminServiceSaved, error) {
	f.call("saveService", id, service, r.Path, r.Visibility)
	return result[wire.AdminServiceSaved](f)
}

func (f *fakeBackend) replaceServiceSecret(_ context.Context, id uuid.UUID, service string) (wire.AdminServiceSecret, error) {
	f.call("replaceServiceSecret", id, service)
	return result[wire.AdminServiceSecret](f)
}

func (f *fakeBackend) serviceAccess(_ context.Context, id uuid.UUID, service string) ([]wire.AdminServiceAccess, error) {
	f.call("serviceAccess", id, service)
	return result[[]wire.AdminServiceAccess](f)
}

func (f *fakeBackend) grantServiceAccess(_ context.Context, id uuid.UUID, service string, isu int, role string) (wire.AdminServiceAccess, error) {
	f.call("grantServiceAccess", id, service, isu, role)
	return result[wire.AdminServiceAccess](f)
}

func (f *fakeBackend) revokeServiceAccess(_ context.Context, id uuid.UUID, service string, isu int) (wire.AdminServiceRevocation, error) {
	f.call("revokeServiceAccess", id, service, isu)
	return result[wire.AdminServiceRevocation](f)
}

func (f *fakeBackend) reviewsSync(_ context.Context, id uuid.UUID) (wire.AdminReviewsSync, error) {
	f.call("reviewsSync", id)
	return result[wire.AdminReviewsSync](f)
}

func (f *fakeBackend) startReviewsSync(_ context.Context, id uuid.UUID) (wire.AdminReviewsSync, error) {
	f.call("startReviewsSync", id)
	return result[wire.AdminReviewsSync](f)
}

func (f *fakeBackend) reviewVerification(_ context.Context, id uuid.UUID) (wire.AdminReviewVerification, error) {
	f.call("reviewVerification", id)
	return result[wire.AdminReviewVerification](f)
}

func (f *fakeBackend) aiSummaries(_ context.Context, id uuid.UUID) (wire.AdminAiSummaries, error) {
	f.call("aiSummaries", id)
	return result[wire.AdminAiSummaries](f)
}

func (f *fakeBackend) startAiSummaries(_ context.Context, id uuid.UUID) (wire.AdminAiSummaries, error) {
	f.call("startAiSummaries", id)
	return result[wire.AdminAiSummaries](f)
}

func (f *fakeBackend) summaryTeachers(_ context.Context, id uuid.UUID, status *wire.AdminSummaryStatus, page,
	size int) (wire.AdminPage[wire.AdminTeacherSummary], error) {
	f.call("summaryTeachers", id, status, page, size)
	return result[wire.AdminPage[wire.AdminTeacherSummary]](f)
}

func (f *fakeBackend) setSummaryHidden(_ context.Context, id uuid.UUID, isu int, hidden bool) (wire.AdminTeacherSummary, error) {
	f.call("setSummaryHidden", id, isu, hidden)
	return result[wire.AdminTeacherSummary](f)
}

func (f *fakeBackend) regenerateSummary(_ context.Context, id uuid.UUID, isu int) (wire.AdminTeacherSummary, error) {
	f.call("regenerateSummary", id, isu)
	return result[wire.AdminTeacherSummary](f)
}

func (f *fakeBackend) Cases(_ context.Context, id uuid.UUID, status wire.ModerationCaseStatus, reason *wire.ModerationCaseReason,
	page, size int) (wire.AdminPage[wire.AdminCaseItem], error) {
	f.call("Cases", id, status, reason, page, size)
	return result[wire.AdminPage[wire.AdminCaseItem]](f)
}

func (f *fakeBackend) Case(_ context.Context, id, caseID uuid.UUID) (wire.ModerationCase, error) {
	f.call("Case", id, caseID)
	return result[wire.ModerationCase](f)
}

func (f *fakeBackend) Decide(_ context.Context, id, caseID uuid.UUID, r wire.ModerationDecisionRequest) (wire.ModerationCase, error) {
	f.call("Decide", id, caseID)
	f.body = r
	return result[wire.ModerationCase](f)
}

func (f *fakeBackend) Revert(_ context.Context, id, caseID, decisionID uuid.UUID) (wire.ModerationCase, error) {
	f.call("Revert", id, caseID, decisionID)
	return result[wire.ModerationCase](f)
}

func (f *fakeBackend) Restrictions(_ context.Context, id uuid.UUID, isu *int, query *string, activeOnly bool,
	page, size int) (wire.AdminPage[wire.AdminRestriction], error) {
	f.call("Restrictions", id, isu, query, activeOnly, page, size)
	return result[wire.AdminPage[wire.AdminRestriction]](f)
}

func (f *fakeBackend) RevokeRestriction(_ context.Context, id, restrictionID uuid.UUID) error {
	f.call("RevokeRestriction", id, restrictionID)
	return nil
}

func (f *fakeBackend) Settings(_ context.Context, id uuid.UUID) (wire.ModerationSettings, error) {
	f.call("Settings", id)
	return result[wire.ModerationSettings](f)
}

func (f *fakeBackend) UpdateSettings(_ context.Context, id uuid.UUID, r wire.ModerationSettings) (wire.ModerationSettings, error) {
	f.call("UpdateSettings", id)
	f.body = r
	return result[wire.ModerationSettings](f)
}

// half serves the routes of Handlers as a module.
type half struct{ h *Handlers }

func (m half) Name() string           { return "admin" }
func (m half) Routes(r *httpx.Router) { m.h.Routes(r) }
func (m half) Jobs() []sched.Job      { return nil }
func fakeHalf(f *fakeBackend) half    { return half{&Handlers{svc: f, moderation: f}} }
func loads[T any]() func(*testing.T, string) any {
	return func(t *testing.T, file string) any { return contract.RoundTripHTTP[T](t, file) }
}

const (
	viewerISU  = 100001
	friendISU  = 100002
	teacherISU = 200001
	// credentialValue is the made-up value of the Kotlin samples.
	credentialValue = "synthetic-credential-value"
)

var (
	contractCase        = uuid.MustParse("00000000-0000-4000-8000-000000000301")
	contractDecision    = uuid.MustParse("00000000-0000-4000-8000-000000000316")
	contractRestriction = uuid.MustParse("00000000-0000-4000-8000-000000000401")
)

// serviceBody is a valid entry of a web service.
const serviceBody = `{"path":"/synthetic-service","name":"Закрытый сервис","icon":"data:image/svg+xml,%3Csvg/%3E","visibility":"closed",` +
	`"roles":["member","admin"],"clientId":null}`

type goldenCase struct {
	method, path string
	body         any
	load         func(*testing.T, string) any
	// call is the one call the route makes, with %[1]s for the viewer id.
	call string
}

// goldenCases are the Kotlin AdminWebContractTest cases of this half, by fixture name.
func goldenCases(t *testing.T) map[string]goldenCase {
	connectionClient, err := jsonx.Marshal(contract.RoundTripHTTP[wire.ConnectionClientAdmin](t,
		"http/admin/adminConnectionClients_update.json"))
	if err != nil {
		t.Fatal(err)
	}
	return map[string]goldenCase{
		"adminSystem_sport": {method: "GET", path: "/api/admin/system/sport", load: loads[wire.AdminSportStatus](),
			call: "sportStatus(%[1]s)"},
		"adminSystem_sportSettings": {method: "GET", path: "/api/admin/system/sport/settings",
			load: loads[wire.AdminSportSettings](), call: "sportSettings(%[1]s)"},
		"adminSystem_updateSportSettings": {method: "PUT", path: "/api/admin/system/sport/settings",
			body: `{"autoSignLimit":15}`, load: loads[wire.AdminSportSettings](), call: "updateSportSettings(%[1]s, 15)"},
		"adminSystem_appVersion": {method: "GET", path: "/api/admin/system/app-version", load: loads[wire.AdminAppVersion](),
			call: "appVersion(%[1]s, ANDROID)"},
		"adminSystem_updateAppVersion": {method: "PUT", path: "/api/admin/system/app-version",
			body: `{"latest":"2.2.1","minimum":"2.1","note":""}`, load: loads[wire.AdminAppVersion](),
			call: `updateAppVersion(%[1]s, ANDROID, 2.2.1, 2.1, "")`},
		"adminSystem_clients": {method: "GET", path: "/api/admin/system/clients", load: loads[wire.AdminClients](),
			call: "clients(%[1]s)"},
		"adminSystem_sheetRules": {method: "GET", path: "/api/admin/system/sheet-rules", load: loads[wire.AdminSheetRules](),
			call: "sheetRules(%[1]s)"},
		"adminSystem_clientVersions": {method: "GET", path: "/api/admin/system/client-versions",
			load: loads[wire.AdminClientVersions](), call: "clientVersions(%[1]s)"},
		"adminSystem_credentials": {method: "GET", path: "/api/admin/system/credentials",
			load: loads[[]wire.AdminServiceCredential](), call: "credentials(%[1]s)"},
		"adminSystem_replaceCredential": {method: "PUT", path: "/api/admin/system/credentials/ISU_KEYCLOAK_IDENTITY",
			body: `{"value":"` + credentialValue + `"}`, load: loads[[]wire.AdminServiceCredential](),
			call: "replaceCredential(%[1]s, ISU_KEYCLOAK_IDENTITY, " + credentialValue + ")"},

		"adminModeration_cases": {method: "GET", path: "/api/admin/moderation/cases",
			load: loads[wire.AdminPage[wire.AdminCaseItem]](), call: "Cases(%[1]s, OPEN, nil, 0, 20)"},
		"adminModeration_case": {method: "GET", path: "/api/admin/moderation/cases/" + contractCase.String(),
			load: loads[wire.ModerationCase](), call: "Case(%[1]s, " + contractCase.String() + ")"},
		"adminModeration_decide": {method: "POST", path: "/api/admin/moderation/cases/" + contractCase.String() + "/decisions",
			body: contract.Read(t, "requests/ModerationDecisionRequest.json"), load: loads[wire.ModerationCase](),
			call: "Decide(%[1]s, " + contractCase.String() + ")"},
		"adminModeration_revert": {method: "POST", path: "/api/admin/moderation/cases/" + contractCase.String() + "/decisions/" +
			contractDecision.String() + "/revert", load: loads[wire.ModerationCase](),
			call: "Revert(%[1]s, " + contractCase.String() + ", " + contractDecision.String() + ")"},
		"adminModeration_restrictions": {method: "GET", path: "/api/admin/moderation/restrictions",
			load: loads[wire.AdminPage[wire.AdminRestriction]](), call: "Restrictions(%[1]s, nil, nil, true, 0, 20)"},
		"adminModeration_revoke": {method: "POST", path: "/api/admin/moderation/restrictions/" + contractRestriction.String() + "/revoke",
			call: "RevokeRestriction(%[1]s, " + contractRestriction.String() + ")"},
		"adminModeration_settings": {method: "GET", path: "/api/admin/moderation/settings",
			load: loads[wire.ModerationSettings](), call: "Settings(%[1]s)"},
		"adminModeration_updateSettings": {method: "PUT", path: "/api/admin/moderation/settings",
			body: contract.Read(t, "requests/ModerationSettings.json"), load: loads[wire.ModerationSettings](),
			call: "UpdateSettings(%[1]s)"},

		"adminUsers_search": {method: "GET", path: "/api/admin/users", load: loads[wire.AdminPage[wire.AdminUserItem]](),
			call: "searchUsers(%[1]s, nil, nil, nil, 0, 20)"},
		"adminUsers_detail": {method: "GET", path: fmt.Sprintf("/api/admin/users/%d", friendISU),
			load: loads[wire.AdminUserDetail](), call: fmt.Sprintf("userDetail(%%[1]s, %d)", friendISU)},
		"adminUsers_grant": {method: "PUT", path: fmt.Sprintf("/api/admin/users/%d/roles/MODERATOR", friendISU),
			load: loads[[]string](), call: fmt.Sprintf("grantRole(%%[1]s, %d, MODERATOR)", friendISU)},
		"adminUsers_revoke": {method: "DELETE", path: fmt.Sprintf("/api/admin/users/%d/roles/MODERATOR", friendISU),
			load: loads[[]string](), call: fmt.Sprintf("revokeRole(%%[1]s, %d, MODERATOR)", friendISU)},
		"adminUsers_setAgentAccess": {method: "PUT", path: fmt.Sprintf("/api/admin/users/%d/agent-access", friendISU),
			body: `{"enabled":true}`, load: loads[wire.AdminAgentAccess](),
			call: fmt.Sprintf("setAgentAccess(%%[1]s, %d, true)", friendISU)},

		"adminFriends_graph": {method: "GET", path: "/api/admin/friends/graph", load: loads[wire.AdminFriendsGraph](),
			call: "friendsGraph(%[1]s)"},

		"adminReviews_sync": {method: "GET", path: "/api/admin/reviews/sync", load: loads[wire.AdminReviewsSync](),
			call: "reviewsSync(%[1]s)"},
		"adminReviews_startSync": {method: "POST", path: "/api/admin/reviews/sync", load: loads[wire.AdminReviewsSync](),
			call: "startReviewsSync(%[1]s)"},
		"adminReviews_verification": {method: "GET", path: "/api/admin/reviews/verification",
			load: loads[wire.AdminReviewVerification](), call: "reviewVerification(%[1]s)"},
		"adminReviews_summaries": {method: "GET", path: "/api/admin/reviews/summaries", load: loads[wire.AdminAiSummaries](),
			call: "aiSummaries(%[1]s)"},
		"adminReviews_runSummaries": {method: "POST", path: "/api/admin/reviews/summaries/run",
			load: loads[wire.AdminAiSummaries](), call: "startAiSummaries(%[1]s)"},
		"adminReviews_summaryTeachers": {method: "GET", path: "/api/admin/reviews/summaries/teachers",
			load: loads[wire.AdminPage[wire.AdminTeacherSummary]](), call: "summaryTeachers(%[1]s, nil, 0, 20)"},
		"adminReviews_setSummaryHidden": {method: "PUT", path: fmt.Sprintf("/api/admin/reviews/summaries/%d/hidden", teacherISU),
			body: `{"hidden":true}`, load: loads[wire.AdminTeacherSummary](),
			call: fmt.Sprintf("setSummaryHidden(%%[1]s, %d, true)", teacherISU)},
		"adminReviews_regenerateSummary": {method: "POST", path: fmt.Sprintf("/api/admin/reviews/summaries/%d/regenerate", teacherISU),
			load: loads[wire.AdminTeacherSummary](), call: fmt.Sprintf("regenerateSummary(%%[1]s, %d)", teacherISU)},

		"adminConnectionClients_list": {method: "GET", path: "/api/admin/connection-clients",
			load: loads[[]wire.ConnectionClientAdmin](), call: "connectionClients(%[1]s)"},
		"adminConnectionClients_update": {method: "PUT", path: "/api/admin/connection-clients/itmo-mcp",
			body: connectionClient, load: loads[wire.ConnectionClientAdmin](), call: "updateConnectionClient(%[1]s, itmo-mcp)"},

		"adminServices_list": {method: "GET", path: "/api/admin/services", load: loads[[]wire.AdminService](),
			call: "services(%[1]s)"},
		"adminServices_save": {method: "PUT", path: "/api/admin/services/synthetic-service", body: serviceBody,
			load: loads[wire.AdminServiceSaved](), call: "saveService(%[1]s, synthetic-service, /synthetic-service, closed)"},
		"adminServices_replaceSecret": {method: "POST", path: "/api/admin/services/synthetic-service/secret",
			load: loads[wire.AdminServiceSecret](), call: "replaceServiceSecret(%[1]s, synthetic-service)"},
		"adminServices_access": {method: "GET", path: "/api/admin/services/synthetic-service/access",
			load: loads[[]wire.AdminServiceAccess](), call: "serviceAccess(%[1]s, synthetic-service)"},
		"adminServices_grant": {method: "PUT", path: fmt.Sprintf("/api/admin/services/synthetic-service/access/%d", friendISU),
			body: `{"role":"member"}`, load: loads[wire.AdminServiceAccess](),
			call: fmt.Sprintf("grantServiceAccess(%%[1]s, synthetic-service, %d, member)", friendISU)},
		"adminServices_revoke": {method: "DELETE", path: fmt.Sprintf("/api/admin/services/synthetic-service/access/%d", friendISU),
			load: loads[wire.AdminServiceRevocation](), call: fmt.Sprintf("revokeServiceAccess(%%[1]s, synthetic-service, %d)", friendISU)},
	}
}

// TestGolden serves every route of the half with its contract sample and compares the answer with the fixture, and
// the call the route made with the Kotlin contract test's.
func TestGolden(t *testing.T) {
	cases := goldenCases(t)
	if len(cases) != 40 {
		t.Fatalf("%d cases, want one per route", len(cases))
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			file := "http/admin/" + name + ".json"
			f := &fakeBackend{}
			if c.load != nil {
				f.out = c.load(t, file)
			} else {
				contract.RoundTripHTTP[any](t, file)
			}
			s := apitest.New(t, fakeHalf(f))
			viewer := s.Enroll(viewerISU)
			res := s.Do(t, c.method, c.path, c.body, apitest.Bearer(viewerISU))
			if res.Status != http.StatusOK {
				t.Fatalf("status %d: %s", res.Status, res.Body)
			}
			if err := contract.Equal(contract.Read(t, file), res.Body); err != nil {
				t.Fatalf("answer differs from %s: %v\n%s", file, err, res.Body)
			}
			if want := fmt.Sprintf(c.call, viewer); len(f.calls) != 1 || f.calls[0] != want {
				t.Fatalf("calls %q, want %q", f.calls, want)
			}
		})
	}
}

// The bodies the routes pass on are the request fixtures': the decision, the moderation settings and the connection
// client entry.
func TestGoldenRequestBodies(t *testing.T) {
	cases := goldenCases(t)
	for name, want := range map[string]any{
		"adminModeration_decide":         contract.Request[wire.ModerationDecisionRequest](t, "requests/ModerationDecisionRequest.json"),
		"adminModeration_updateSettings": contract.Request[wire.ModerationSettings](t, "requests/ModerationSettings.json"),
		"adminConnectionClients_update":  contract.RoundTripHTTP[wire.ConnectionClientAdmin](t, "http/admin/adminConnectionClients_update.json"),
	} {
		t.Run(name, func(t *testing.T) {
			c := cases[name]
			f := &fakeBackend{}
			s := apitest.New(t, fakeHalf(f))
			s.Enroll(viewerISU)
			if res := s.Do(t, c.method, c.path, c.body, apitest.Bearer(viewerISU)); res.Status != http.StatusOK {
				t.Fatalf("status %d: %s", res.Status, res.Body)
			}
			if !reflect.DeepEqual(f.body, want) {
				t.Fatalf("body %+v, want %+v", f.body, want)
			}
		})
	}
}

// The query parameters reach the services as given; empty ones are their defaults.
func TestQueryParameters(t *testing.T) {
	for path, want := range map[string]string{
		"/api/admin/users?query=P32&role=MODERATOR&restricted=yes&page=2&size=5":   "searchUsers(%[1]s, P32, MODERATOR, true, 2, 5)",
		"/api/admin/users?query=&role=&restricted=&page=&size=":                    "searchUsers(%[1]s, , nil, nil, 0, 20)",
		"/api/admin/users?restricted=OFF":                                          "searchUsers(%[1]s, nil, nil, false, 0, 20)",
		"/api/admin/system/app-version?platform=IOS":                               "appVersion(%[1]s, IOS)",
		"/api/admin/reviews/summaries/teachers?status=FAILED&page=1&size=10":       "summaryTeachers(%[1]s, FAILED, 1, 10)",
		"/api/admin/moderation/cases?status=RESOLVED&reason=REPORTS&page=0&size=5": "Cases(%[1]s, RESOLVED, REPORTS, 0, 5)",
		"/api/admin/moderation/restrictions?isu=100002&q=abc&active=false":         "Restrictions(%[1]s, 100002, abc, false, 0, 20)",
		"/api/admin/moderation/restrictions?active=":                               "Restrictions(%[1]s, nil, nil, true, 0, 20)",
	} {
		t.Run(path, func(t *testing.T) {
			f := &fakeBackend{}
			s := apitest.New(t, fakeHalf(f))
			viewer := s.Enroll(viewerISU)
			if res := s.Do(t, "GET", path, nil, apitest.Bearer(viewerISU)); res.Status != http.StatusOK {
				t.Fatalf("status %d: %s", res.Status, res.Body)
			}
			if w := fmt.Sprintf(want, viewer); len(f.calls) != 1 || f.calls[0] != w {
				t.Fatalf("calls %q, want %q", f.calls, w)
			}
		})
	}
}

// Unreadable parameters and bodies are 400 invalid_request before any service is called.
func TestUnreadableRequests(t *testing.T) {
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/admin/users?role=ADMINISTRATOR", ""},
		{"GET", "/api/admin/users?restricted=maybe", ""},
		{"GET", "/api/admin/users?page=x", ""},
		{"GET", "/api/admin/users/abc", ""},
		{"GET", "/api/admin/system/app-version?platform=WINDOWS", ""},
		{"GET", "/api/admin/moderation/cases?reason=0", ""},
		{"GET", "/api/admin/moderation/cases?status=UNKNOWN", ""},
		{"GET", "/api/admin/moderation/cases/not-a-uuid", ""},
		{"GET", "/api/admin/moderation/restrictions?active=maybe", ""},
		{"GET", "/api/admin/reviews/summaries/teachers?status=DONE", ""},
		{"PUT", "/api/admin/system/credentials/UNKNOWN_KEY", `{"value":"` + credentialValue + `"}`},
		{"PUT", "/api/admin/system/credentials/ISU_KEYCLOAK_IDENTITY", `{"value":`},
		{"PUT", "/api/admin/system/app-version", `{"latest":"2.3"}`},
		{"PUT", fmt.Sprintf("/api/admin/reviews/summaries/%d/hidden", teacherISU), `{"hidden":"true"}`},
		{"PUT", fmt.Sprintf("/api/admin/reviews/summaries/%d/hidden", teacherISU), `{"hidden":1}`},
		{"PUT", fmt.Sprintf("/api/admin/reviews/summaries/%d/hidden", teacherISU), `{}`},
		{"PUT", fmt.Sprintf("/api/admin/users/%d/agent-access", friendISU), `[]`},
		// Kotlin's Int fields: a value past 32 bits is an unreadable body, not one out of range.
		{"PUT", "/api/admin/system/sport/settings", `{"autoSignLimit":3000000000}`},
		{"PUT", "/api/admin/connection-clients/replay", `{"id":"replay","kind":"agent","name":"R","homepage":null,` +
			`"iconUrl":null,"deployment":"self_hosted","auth":"public","status":"active","maxPerUser":3000000000,` +
			`"grants":[],"returnUrl":null,"keys":[]}`},
		{"POST", "/api/admin/moderation/cases/" + uuid.NewString() + "/decisions",
			`{"action":"RESTRICT_USER","restriction":{"capability":"VOTE","days":-2147483649}}`},
		{"PUT", "/api/admin/moderation/settings", `{"policies":{"SUBJECT_RESOURCE":{"premoderation":true,` +
			`"reportThreshold":3,"voteThreshold":-3,"dailySubmissionLimit":3000000000,"dailyReportLimit":10}}}`},
	} {
		t.Run(c.method+" "+c.path+" "+c.body, func(t *testing.T) {
			f := &fakeBackend{}
			s := apitest.New(t, fakeHalf(f))
			s.Enroll(viewerISU)
			var body any
			if c.body != "" {
				body = c.body
			}
			res := s.Do(t, c.method, c.path, body, apitest.Bearer(viewerISU))
			if res.Status != http.StatusBadRequest || res.ErrorCode(t) != "invalid_request" {
				t.Fatalf("status %d: %s", res.Status, res.Body)
			}
			if len(f.calls) != 0 {
				t.Fatalf("calls %q", f.calls)
			}
			if strings.Contains(string(res.Body), credentialValue) {
				t.Fatalf("the answer echoes the value: %s", res.Body)
			}
		})
	}
}
