package moderation

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// fakeBackend answers with the contract samples and records the calls, as the Kotlin contract test mocked the
// services.
type fakeBackend struct {
	calls []string

	cases       []wire.ModerationCase
	decided     wire.ModerationCase
	restricts   []wire.UserRestriction
	settings    wire.ModerationSettings
	notices     []wire.ModerationNotice
	lastRequest wire.ModerationDecisionRequest
}

func (f *fakeBackend) call(name string, args ...any) {
	f.calls = append(f.calls, name+fmt.Sprint(args...))
}

func (f *fakeBackend) casesByStatus(_ context.Context, v uuid.UUID, s wire.ModerationCaseStatus) ([]wire.ModerationCase, error) {
	f.call("cases", v, " ", s)
	return f.cases, nil
}

func (f *fakeBackend) decide(_ context.Context, m, c uuid.UUID, r wire.ModerationDecisionRequest) (wire.ModerationCase, error) {
	f.call("decide", m, " ", c)
	f.lastRequest = r
	return f.decided, nil
}

func (f *fakeBackend) restrictionsOf(_ context.Context, m uuid.UUID, isu int) ([]wire.UserRestriction, error) {
	f.call("restrictions", m, " ", isu)
	return f.restricts, nil
}

func (f *fakeBackend) revokeRestriction(_ context.Context, m, r uuid.UUID) error {
	f.call("revoke", m, " ", r)
	return nil
}

func (f *fakeBackend) settingsFor(_ context.Context, m uuid.UUID) (wire.ModerationSettings, error) {
	f.call("settings", m)
	return f.settings, nil
}

func (f *fakeBackend) recentNotices(_ context.Context, u uuid.UUID) ([]wire.ModerationNotice, error) {
	f.call("notices", u)
	return f.notices, nil
}

// fakeAdmin is the admin port of the legacy settings update; the other methods are not reached.
type fakeAdmin struct {
	ports.ModerationAdmin
	b *fakeBackend
}

func (a fakeAdmin) UpdateSettings(_ context.Context, admin uuid.UUID, s wire.ModerationSettings) (wire.ModerationSettings, error) {
	a.b.call("updateSettings", admin)
	a.b.settings = s
	return s, nil
}

const viewerISU = 100001

var (
	contractCase        = uuid.MustParse("00000000-0000-4000-8000-000000000301")
	contractRestriction = uuid.MustParse("00000000-0000-4000-8000-000000000401")
)

// TestGolden serves every route of the module with the contract samples and compares the answer with its fixture,
// and the arguments the service got with the Kotlin contract test's.
func TestGolden(t *testing.T) {
	type tc struct {
		method, path, request, fixture string
		setup                          func(t *testing.T, f *fakeBackend, file string)
		call                           string // with %s for the viewer id
	}
	cases := map[string]tc{
		"moderationCases": {method: "GET", path: "/api/moderation/cases?status=OPEN", fixture: "http/moderation/moderationCases.json",
			setup: func(t *testing.T, f *fakeBackend, file string) {
				f.cases = contract.RoundTripHTTP[[]wire.ModerationCase](t, file)
			}, call: "cases%s OPEN"},
		"decide": {method: "POST", path: "/api/moderation/cases/" + contractCase.String() + "/decisions",
			request: "requests/ModerationDecisionRequest.json", fixture: "http/moderation/decide.json",
			setup: func(t *testing.T, f *fakeBackend, file string) {
				f.decided = contract.RoundTripHTTP[wire.ModerationCase](t, file)
			}, call: "decide%s " + contractCase.String()},
		"userRestrictions": {method: "GET", path: "/api/moderation/restrictions?isu=100002", fixture: "http/moderation/userRestrictions.json",
			setup: func(t *testing.T, f *fakeBackend, file string) {
				f.restricts = contract.RoundTripHTTP[[]wire.UserRestriction](t, file)
			}, call: "restrictions%s 100002"},
		"revokeRestriction": {method: "POST", path: "/api/moderation/restrictions/" + contractRestriction.String() + "/revoke",
			fixture: "http/moderation/revokeRestriction.json", call: "revoke%s " + contractRestriction.String()},
		"moderationSettings": {method: "GET", path: "/api/moderation/settings", fixture: "http/moderation/moderationSettings.json",
			setup: func(t *testing.T, f *fakeBackend, file string) {
				f.settings = contract.RoundTripHTTP[wire.ModerationSettings](t, file)
			}, call: "settings%s"},
		"updateModerationSettings": {method: "PUT", path: "/api/moderation/settings", request: "requests/ModerationSettings.json",
			fixture: "http/moderation/updateModerationSettings.json", call: "updateSettings%s"},
		"moderationNotices": {method: "GET", path: "/api/users/me/moderation-notices", fixture: "http/moderation/moderationNotices.json",
			setup: func(t *testing.T, f *fakeBackend, file string) {
				f.notices = contract.RoundTripHTTP[[]wire.ModerationNotice](t, file)
			}, call: "notices%s"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := &fakeBackend{}
			if c.setup != nil {
				c.setup(t, f, c.fixture)
			} else {
				contract.RoundTripHTTP[any](t, c.fixture)
			}
			s := apitest.New(t, &Module{handlers: &handlers{svc: f, admin: fakeAdmin{b: f}}})
			viewer := s.Enroll(viewerISU)
			var body any
			if c.request != "" {
				body = contract.Read(t, c.request)
			}
			res := s.Do(t, c.method, c.path, body, apitest.Bearer(viewerISU))
			if res.Status != http.StatusOK {
				t.Fatalf("status %d: %s", res.Status, res.Body)
			}
			if err := contract.Equal(contract.Read(t, c.fixture), res.Body); err != nil {
				t.Fatalf("answer differs from %s: %v\n%s", c.fixture, err, res.Body)
			}
			if want := fmt.Sprintf(c.call, viewer); len(f.calls) != 1 || f.calls[0] != want {
				t.Fatalf("calls %q, want %q", f.calls, want)
			}
		})
	}
}

// The decision the route passes on is the request fixture's.
func TestGoldenDecisionRequest(t *testing.T) {
	f := &fakeBackend{}
	s := apitest.New(t, &Module{handlers: &handlers{svc: f, admin: fakeAdmin{b: f}}})
	s.Enroll(viewerISU)
	res := s.Do(t, "POST", "/api/moderation/cases/"+contractCase.String()+"/decisions",
		contract.Read(t, "requests/ModerationDecisionRequest.json"), apitest.Bearer(viewerISU))
	if res.Status != http.StatusOK {
		t.Fatalf("status %d: %s", res.Status, res.Body)
	}
	r := f.lastRequest
	if r.Action != wire.ModerationActionRestrictUser || r.Note == nil || *r.Note != "Синтетическое ограничение" ||
		r.Restriction == nil || r.Restriction.Capability != wire.RestrictionCapabilitySubmitResources ||
		r.Restriction.Days == nil || *r.Restriction.Days != 7 || r.FlowID != nil {
		t.Fatalf("%+v", r)
	}
}

// TestGoldenRequests reads every request fixture of the module with the request reader.
func TestGoldenRequests(t *testing.T) {
	contract.Request[wire.ModerationDecisionRequest](t, "requests/ModerationDecisionRequest.json")
	contract.Request[wire.ModerationSettings](t, "requests/ModerationSettings.json")
}

// dbIdentity maps the ISU numbers of the fixture's users to their ids, so the chain signs in the users the real
// service knows.
type dbIdentity struct{ f *fixture }

func (d dbIdentity) EnrolledIDByISU(ctx context.Context, isu int) (uuid.UUID, bool, error) {
	u, err := d.f.users.FindByISU(ctx, isu)
	if err != nil || u == nil {
		return uuid.Nil, false, err
	}
	return u.ID, true, nil
}

func (d dbIdentity) ResolveIDByISU(ctx context.Context, isu int) (uuid.UUID, error) {
	id, _, err := d.EnrolledIDByISU(ctx, isu)
	return id, err
}

// TestRouteSecurity: every route needs a signed-in user, the moderator routes a moderator, and the legacy settings
// update an admin, whose change is audited.
func TestRouteSecurity(t *testing.T) {
	f := setup(t)
	s := apitest.NewWith(t, apitest.Options{Users: dbIdentity{f}}, f.m)
	student := 975101
	moderatorISU := 975102
	adminISU := 975103
	f.userWithISU(t, student)
	f.userWithISU(t, moderatorISU, wire.UserRoleModerator)
	f.userWithISU(t, adminISU, wire.UserRoleAdmin)
	_, caseID := f.submit(t, f.links, f.user(t))
	// Teacher reviews are always premoderated, so the fixture's settings are no valid update.
	settings := strings.Replace(string(contract.Read(t, "requests/ModerationSettings.json")), `"premoderation": false`,
		`"premoderation": true`, 1)
	decision := `{"action":"APPROVE"}`
	routes := []struct {
		method, path string
		body         any
		student      int
		moderator    int
		admin        int
	}{
		{"GET", "/api/moderation/cases", nil, 403, 200, 200},
		{"POST", "/api/moderation/cases/" + uuid.NewString() + "/decisions", decision, 403, 404, 404},
		{"GET", "/api/moderation/restrictions?isu=975101", nil, 403, 200, 200},
		{"POST", "/api/moderation/restrictions/" + uuid.NewString() + "/revoke", nil, 403, 404, 404},
		{"GET", "/api/moderation/settings", nil, 403, 200, 200},
		{"PUT", "/api/moderation/settings", settings, 403, 403, 200},
		{"GET", "/api/users/me/moderation-notices", nil, 200, 200, 200},
	}
	for _, r := range routes {
		if res := s.Do(t, r.method, r.path, r.body); res.Status != http.StatusUnauthorized {
			t.Errorf("anonymous %s %s: %d %s", r.method, r.path, res.Status, res.Body)
		}
		for _, who := range []struct{ isu, want int }{{student, r.student}, {moderatorISU, r.moderator}, {adminISU, r.admin}} {
			if res := s.Do(t, r.method, r.path, r.body, apitest.Bearer(who.isu)); res.Status != who.want {
				t.Errorf("%d %s %s: %d, want %d: %s", who.isu, r.method, r.path, res.Status, who.want, res.Body)
			}
		}
	}
	if n := f.count(t, `SELECT count(*) FROM admin_audit WHERE action = 'MODERATION_SETTINGS_CHANGED'`); n != 1 {
		t.Fatalf("audited %d", n)
	}
	// An action by its number or an unknown one is no decision.
	for _, body := range []string{`{"action":0}`, `{"action":"PUBLISH"}`, `{}`} {
		res := s.Do(t, "POST", "/api/moderation/cases/"+caseID.String()+"/decisions", body, apitest.Bearer(moderatorISU))
		if res.Status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, res.Status, res.Body)
		}
	}
	for _, path := range []string{"/api/moderation/cases?status=UNKNOWN", "/api/moderation/restrictions",
		"/api/moderation/restrictions?isu=", "/api/moderation/restrictions?isu=abc"} {
		if res := s.Do(t, "GET", path, nil, apitest.Bearer(moderatorISU)); res.Status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", path, res.Status, res.Body)
		}
	}
	res := s.Do(t, "POST", "/api/moderation/cases/"+caseID.String()+"/decisions", decision, apitest.Bearer(moderatorISU))
	if res.Status != http.StatusOK || caseRowStatus(t, f, caseID) != "RESOLVED" {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
}

func caseRowStatus(t *testing.T, f *fixture, id uuid.UUID) string {
	t.Helper()
	var status string
	ctx := context.Background()
	if err := f.d.Q(ctx).QueryRow(ctx, `SELECT status FROM moderation_cases WHERE id = $1`, id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}
