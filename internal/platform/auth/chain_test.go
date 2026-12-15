package auth

import (
	"net/http"
	"strings"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
)

// stubRouter stands in for the router behind the security chain: it knows a few routes and answers anything else
// as the router does, 404 not_found "Request could not be handled".
type stubRouter struct{ seen *Principal }

func (s *stubRouter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method + " " + r.URL.Path {
	case "GET /api/users/me", "GET /api/app/version-info", "GET /api/admin/dashboard", "POST /api/pair/challenges":
		s.seen = From(r.Context())
		w.Header().Set("Content-Type", apierr.ContentTypeJSON)
		_, _ = w.Write([]byte(`{"success":true,"data":{},"error":null}`))
	default:
		apierr.Write(w, apierr.Unhandled(http.StatusNotFound))
	}
}

type securityChain struct {
	handler http.Handler
	router  *stubRouter
	realm   *realm
}

// newChain is ConnectionAuth -> JWTAuth -> Authorize -> router, as internal/app composes it. The resolver allows a
// web (`user` scope) connection everywhere and an agent only on GET /api/client/me, as ConnectionRoutePolicy does.
func newChain(t *testing.T) *securityChain {
	t.Helper()
	r := newRealm(t, "enforce")
	res := &fakeResolver{byClient: func(c *Connection, method, path string) Decision {
		if c.Client == "web" || method+" "+path == "GET /api/client/me" {
			return Allowed
		}
		return Denied
	}}
	sessions := fakeSessions{client: map[string]bool{clientSID: true}}
	users := enrolledUsers()
	router := &stubRouter{}
	log, _ := newLog()
	h := ConnectionAuth(res, log)(JWTAuth(r.verifier, users, sessions, log)(Authorize()(router)))
	return &securityChain{handler: h, router: router, realm: r}
}

func TestChainReproducesTheGoldenErrors(t *testing.T) {
	c := newChain(t)
	notEnrolled := c.realm.token(t, map[string]any{"isu": 123456})
	for _, tc := range []struct {
		fixture string
		q       request
		status  int
		compact string
	}{
		{"errors/unauthorized.json", request{method: "GET", target: "/api/users/me"}, 401, bodyUnauthorized},
		{"errors/reauth_required.json", request{method: "GET", target: "/api/admin/dashboard", cookie: staleToken}, 401, bodyReauth},
		{"errors/not_enrolled.json", request{method: "GET", target: "/api/users/me", authorization: bearerHeader(notEnrolled)}, 403, bodyNotEnrolled},
		{"errors/client_session.json", request{method: "GET", target: "/api/users/me",
			authorization: bearerHeader(c.realm.token(t, map[string]any{"sid": clientSID}))}, 403, bodyClientSession},
	} {
		rec := serve(c.handler, tc.q)
		if err := contract.Equal(contract.Read(t, tc.fixture), rec.Body.Bytes()); err != nil {
			t.Errorf("%s: %v", tc.fixture, err)
		}
		expectError(t, tc.fixture, rec, tc.status, tc.compact)
	}
}

func TestChainUnknownRoutes(t *testing.T) {
	c := newChain(t)
	enrolled := c.realm.token(t, nil)
	notEnrolled := c.realm.token(t, map[string]any{"isu": 123456})
	for _, tc := range []struct {
		caller string
		q      request
		status int
		body   string
	}{
		{"anonymous, /api/app/**", request{method: "GET", target: "/api/app/nope"}, 404, bodyNotFound},
		{"anonymous, elsewhere", request{method: "GET", target: "/api/nope"}, 401, bodyUnauthorized},
		{"anonymous, outside /api", request{method: "GET", target: "/nope"}, 401, bodyUnauthorized},
		{"enrolled bearer", request{method: "GET", target: "/api/nope", authorization: bearerHeader(enrolled)}, 404, bodyNotFound},
		{"not-enrolled bearer", request{method: "GET", target: "/api/nope", authorization: bearerHeader(notEnrolled)}, 403, bodyNotEnrolled},
		{"not-enrolled bearer, /api/app/**", request{method: "GET", target: "/api/app/nope", authorization: bearerHeader(notEnrolled)}, 404, bodyNotFound},
		{"web connection", request{method: "GET", target: "/api/nope", cookie: webToken}, 404, bodyNotFound},
		{"agent connection", request{method: "GET", target: "/api/nope", authorization: bearerHeader(agentToken)}, 403, bodyDenied},
	} {
		rec := serve(c.handler, tc.q)
		if rec.Code != tc.status || rec.Body.String() != tc.body {
			t.Errorf("%s: %d %s, want %d %s", tc.caller, rec.Code, rec.Body.String(), tc.status, tc.body)
		}
		if tc.status == 404 {
			// The router's own answer: handler content type, no WWW-Authenticate.
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" || rec.Header().Get("WWW-Authenticate") != "" {
				t.Errorf("%s: headers %v", tc.caller, rec.Header())
			}
		} else {
			expectError(t, tc.caller, rec, tc.status, tc.body)
		}
	}
}

func TestChainCredentialStatusSummary(t *testing.T) {
	c := newChain(t)
	r := c.realm
	invalid := map[string][]string{
		"malformed":     bearerHeader("synthetic-private-access-token"),
		"expired":       bearerHeader(r.token(t, map[string]any{"exp": int64(1)})),
		"bad signature": bearerHeader(sign(t, r.rogue, testKid, claims(nil))),
		"wrong issuer":  bearerHeader(r.token(t, map[string]any{"iss": "https://elsewhere.example"})),
		"wrong azp":     bearerHeader(r.token(t, map[string]any{"azp": "synthetic-other-client"})),
		"ID token":      bearerHeader(r.token(t, map[string]any{"typ": "ID"})),
		"unknown iwc_":  bearerHeader("iwc_unknown"),
		"lowercase":     {"bearer " + r.token(t, nil)},
		"Basic":         {"Basic dXNlcjpwYXNz"},
	}
	for name, auth := range invalid {
		// A protected route: 401.
		rec := serve(c.handler, request{method: "GET", target: "/api/users/me", authorization: auth})
		expectError(t, name, rec, 401, bodyUnauthorized)
		// The permitted routes are still served, anonymously.
		for _, q := range []request{
			{method: "GET", target: "/api/app/version-info", authorization: auth},
			{method: "POST", target: "/api/pair/challenges", authorization: auth},
		} {
			c.router.seen = &Principal{}
			rec := serve(c.handler, q)
			if rec.Code != 200 || c.router.seen != nil {
				t.Errorf("%s on %s: %d %+v", name, q.target, rec.Code, c.router.seen)
			}
		}
	}
	// An unknown cookie is anonymous too; a lowercase bearer turns a valid cookie off.
	expectError(t, "unknown cookie", serve(c.handler, request{method: "GET", target: "/api/users/me", cookie: "iwc_unknown"}), 401, bodyUnauthorized)
	expectError(t, "lowercase bearer with a cookie", serve(c.handler, request{method: "GET", target: "/api/users/me",
		authorization: []string{"bearer x"}, cookie: webToken}), 401, bodyUnauthorized)

	// The valid credentials reach the route with their principal.
	for name, q := range map[string]request{
		"bearer": {method: "GET", target: "/api/users/me", authorization: bearerHeader(r.token(t, nil))},
		"cookie": {method: "GET", target: "/api/users/me", cookie: webToken},
	} {
		c.router.seen = nil
		rec := serve(c.handler, q)
		if rec.Code != 200 || c.router.seen == nil || c.router.seen.UserID != userID {
			t.Errorf("%s: %d %+v", name, rec.Code, c.router.seen)
		}
	}
	// OPTIONS: 401 on a protected route, through to the router on /api/app/**.
	expectError(t, "OPTIONS", serve(c.handler, request{method: "OPTIONS", target: "/api/users/me"}), 401, bodyUnauthorized)
	if rec := serve(c.handler, request{method: "OPTIONS", target: "/api/app/version-info"}); rec.Code == 401 {
		t.Error("OPTIONS on /api/app/ refused")
	}
	if strings.Contains(c.realm.jwks.URL, "itmo.ru") {
		t.Fatal("the test reaches ITMO.ID")
	}
}
