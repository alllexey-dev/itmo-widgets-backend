package app

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
)

const (
	enrolledISU   = 970001
	unenrolledISU = 970002
	webToken      = "iwc_webwebwebwebwebwebwebwebwebwebwebwebwebwe"
	agentToken    = "iwc_agentagentagentagentagentagentagentagent"
)

// chain is the real composed handler with fakes for the ports and a fake ITMO.ID realm; no database.
func chain(t *testing.T) (http.Handler, *world) {
	t.Helper()
	w := newWorld(t)
	w.users.Enroll(enrolledISU)
	w.users.Add(unenrolledISU)
	w.connections.AddSession("client-session")
	w.connections.Add(webToken, &auth.Connection{Client: "web", Scopes: []string{"user"}, FreshForAdmin: false})
	w.connections.Add(agentToken, &auth.Connection{Client: "agent", Scopes: []string{"sport"}})
	cfg := testConfig(t, noDatabase, "n-test")
	a := build(t, cfg, w.options(cfg, Options{}))
	return a.Handler(), w
}

type call struct {
	method, path string
	bearer       string // Authorization value
	cookie       string // iw_client value
}

func (c call) do(h http.Handler) *httptest.ResponseRecorder {
	req := httptest.NewRequest(c.method, c.path, nil)
	if c.bearer != "" {
		req.Header.Set("Authorization", c.bearer)
	}
	if c.cookie != "" {
		req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: c.cookie})
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// The four golden error bodies of contract/errors come out of the composed chain.
func TestGoldenErrorsThroughTheChain(t *testing.T) {
	h, w := chain(t)
	cases := []struct {
		fixture string
		call    call
		status  int
		www     bool // WWW-Authenticate: Bearer
	}{
		{"errors/unauthorized.json", call{method: "GET", path: "/api/users/me"}, 401, true},
		{"errors/reauth_required.json", call{method: "GET", path: "/api/admin/dashboard", cookie: webToken}, 401, true},
		{"errors/not_enrolled.json", call{method: "GET", path: "/api/users/me", bearer: w.realm.Bearer(t, unenrolledISU, "phone")}, 403, false},
		{"errors/client_session.json", call{method: "GET", path: "/api/users/me", bearer: w.realm.Bearer(t, enrolledISU, "client-session")}, 403, false},
	}
	for _, c := range cases {
		t.Run(c.fixture, func(t *testing.T) {
			rec := c.call.do(h)
			if rec.Code != c.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, c.status, rec.Body.String())
			}
			if err := contract.Equal(contract.Read(t, c.fixture), rec.Body.Bytes()); err != nil {
				t.Fatal(err)
			}
			if got := rec.Header().Get("WWW-Authenticate"); (got == "Bearer") != c.www {
				t.Fatalf("WWW-Authenticate %q", got)
			}
			if got := rec.Header().Get("X-Node"); got != "n-test" {
				t.Fatalf("X-Node %q", got)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json;charset=UTF-8" {
				t.Fatalf("Content-Type %q", got)
			}
		})
	}
}

var (
	unhandled    = apierr.Body("Request could not be handled", apierr.NotFound)
	unauthorized = apierr.Body("Authentication required", apierr.Unauthorized)
	notEnrolled  = apierr.Body("Turn the ITMO.Widgets services on in the app first", apierr.NotEnrolled)
	accessDenied = apierr.Body("Access denied", apierr.AccessDenied)
)

// The "Unknown routes" table of docs/go-rewrite/platform.md, on the real router with every real module registered.
func TestUnknownRoutes(t *testing.T) {
	h, w := chain(t)
	enrolled := w.realm.Bearer(t, enrolledISU, "phone")
	unenrolled := w.realm.Bearer(t, unenrolledISU, "phone")
	cases := []struct {
		name   string
		call   call
		status int
		body   []byte
	}{
		{"anonymous under /api/app/", call{method: "GET", path: "/api/app/nope"}, 404, unhandled},
		{"anonymous elsewhere", call{method: "GET", path: "/api/nope"}, 401, unauthorized},
		{"anonymous outside /api", call{method: "GET", path: "/nope"}, 401, unauthorized},
		{"enrolled bearer", call{method: "GET", path: "/api/nope", bearer: enrolled}, 404, unhandled},
		{"not-enrolled bearer", call{method: "GET", path: "/api/nope", bearer: unenrolled}, 403, notEnrolled},
		{"not-enrolled bearer under /api/app/", call{method: "GET", path: "/api/app/nope", bearer: unenrolled}, 404, unhandled},
		{"web connection", call{method: "GET", path: "/api/nope", cookie: webToken}, 404, unhandled},
		{"agent connection", call{method: "GET", path: "/api/nope", bearer: "Bearer " + agentToken}, 403, accessDenied},
		{"unknown connection token", call{method: "GET", path: "/api/nope", bearer: "Bearer iwc_unknown"}, 401, unauthorized},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := c.call.do(h)
			if rec.Code != c.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, c.status, rec.Body.String())
			}
			if err := contract.Equal(c.body, rec.Body.Bytes()); err != nil {
				t.Fatal(err)
			}
			if got := rec.Header().Get("X-Node"); got != "n-test" {
				t.Fatalf("X-Node %q", got)
			}
		})
	}
}

// Without bound ports, as in the wave 0 skeleton, a verified bearer gets 500 and a connection token is anonymous.
func TestUnboundPorts(t *testing.T) {
	w := newWorld(t)
	cfg := testConfig(t, noDatabase, "n-test")
	opt := w.options(cfg, Options{})
	opt.Ports = Ports{}
	h := build(t, cfg, opt).Handler()

	if rec := (call{method: "GET", path: "/api/nope", bearer: w.realm.Bearer(t, enrolledISU, "phone")}).do(h); rec.Code != 500 {
		t.Fatalf("bearer without UserIdentity: %d %s", rec.Code, rec.Body.String())
	}
	if rec := (call{method: "GET", path: "/api/nope", bearer: "Bearer " + agentToken}).do(h); rec.Code != 401 {
		t.Fatalf("connection token without a resolver: %d %s", rec.Code, rec.Body.String())
	}
}

// One spelling of a path: the policies and the router judge the same one (security audit, December 2026).
func TestEncodedPathsReachNothing(t *testing.T) {
	h, w := chain(t)
	for _, c := range []call{
		{method: "GET", path: "/api/%61dmin/dashboard", cookie: webToken},
		{method: "GET", path: "/api/%6doderation/cases", cookie: webToken},
		{method: "POST", path: "/api/%64evice/register-device", cookie: webToken},
		{method: "PUT", path: "/api/users/me/%63onsent", cookie: webToken},
		{method: "GET", path: "/api/%75sers/me", bearer: w.realm.Bearer(t, enrolledISU, "phone")},
		{method: "GET", path: "/%69nternal/authz"},
	} {
		rec := c.do(h)
		if rec.Code != 404 {
			t.Errorf("%s %s: %d %s", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
	// A web token is good only as the cookie.
	if rec := (call{method: "GET", path: "/api/admin/dashboard", bearer: "Bearer " + webToken}).do(h); rec.Code != 401 {
		t.Errorf("web token in the header: %d", rec.Code)
	}
}

func TestOnePersonIsLimitedAsAWhole(t *testing.T) {
	h, w := chain(t)
	bearer := w.realm.Bearer(t, enrolledISU, "phone")
	for i := range personRequestsPerMinute {
		if rec := (call{method: "GET", path: "/api/nope", bearer: bearer}).do(h); rec.Code != 404 {
			t.Fatalf("request %d: %d", i, rec.Code)
		}
	}
	if rec := (call{method: "GET", path: "/api/nope", bearer: bearer}).do(h); rec.Code != 429 {
		t.Fatalf("over the limit: %d", rec.Code)
	}
}
