package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
)

// The bodies written outside handlers (docs/go-rewrite/platform.md, "Errors written outside controllers").
const (
	bodyUnauthorized  = `{"success":false,"data":null,"error":{"message":"Authentication required","code":"unauthorized"}}`
	bodyReauth        = `{"success":false,"data":null,"error":{"message":"Confirm this browser on the phone again to use admin routes","code":"reauth_required"}}`
	bodyCSRF          = `{"success":false,"data":null,"error":{"message":"X-Web-Request: 1 header required","code":"csrf"}}`
	bodyDisabled      = `{"success":false,"data":null,"error":{"message":"This kind of client is turned off for this account","code":"permission_denied"}}`
	bodyDenied        = `{"success":false,"data":null,"error":{"message":"Access denied","code":"access_denied"}}`
	bodyRateLimited   = `{"success":false,"data":null,"error":{"message":"Too many requests","code":"rate_limited"}}`
	bodyInternal      = `{"success":false,"data":null,"error":{"message":"An internal server error occurred","code":"internal_server_error"}}`
	bodyClientSession = `{"success":false,"data":null,"error":{"message":"This ITMO.ID session belongs to a connected client; call with its connection token","code":"client_session"}}`
	bodyNotEnrolled   = `{"success":false,"data":null,"error":{"message":"Turn the ITMO.Widgets services on in the app first","code":"not_enrolled"}}`
	bodyNotFound      = `{"success":false,"data":null,"error":{"message":"Request could not be handled","code":"not_found"}}`

	agentToken = "iwc_synthetic-agent"
	webToken   = "iwc_synthetic-web"
	staleToken = "iwc_synthetic-stale-web"
)

var (
	userID  = uuid.MustParse("00000000-0000-4000-8000-000000970001")
	agent   = &Connection{UserID: userID, ConnectionID: uuid.New(), Client: "agent", Name: "nas", Scopes: []string{"sport"}, ApprovedAt: time.Unix(0, 0)}
	web     = &Connection{UserID: userID, ConnectionID: uuid.New(), Client: "web", Name: "Chrome", Scopes: []string{"user"}, ApprovedAt: time.Unix(0, 0), FreshForAdmin: true}
	staleWb = &Connection{UserID: userID, ConnectionID: uuid.New(), Client: "web", Name: "Chrome", Scopes: []string{"user"}, ApprovedAt: time.Unix(0, 0)}
)

// fakeResolver resolves the three synthetic tokens; decide answers decision, or by the client when byClient is set.
type fakeResolver struct {
	mu         sync.Mutex
	decision   Decision
	byClient   func(c *Connection, method, path string) Decision
	resolveErr error
	decideErr  error
	resolved   []string
	decided    []string
}

func (f *fakeResolver) Resolve(_ context.Context, token string) (*Connection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolved = append(f.resolved, token)
	if f.resolveErr != nil {
		return nil, f.resolveErr
	}
	return map[string]*Connection{agentToken: agent, webToken: web, staleToken: staleWb}[token], nil
}

func (f *fakeResolver) Decide(_ context.Context, c *Connection, method, path string) (Decision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decided = append(f.decided, method+" "+path)
	if f.decideErr != nil {
		return 0, f.decideErr
	}
	if f.byClient != nil {
		return f.byClient(c, method, path), nil
	}
	return f.decision, nil
}

// sink is the end of a middleware chain: it records the principal it saw.
type sink struct {
	reached   bool
	principal *Principal
}

func (s *sink) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.reached = true
	s.principal = From(r.Context())
	w.WriteHeader(http.StatusNoContent)
}

type request struct {
	method, target string
	authorization  []string // each one is a separate header line
	cookie         string
	webHeader      string
}

func (q request) build() *http.Request {
	r := httptest.NewRequest(q.method, q.target, nil)
	for _, a := range q.authorization {
		r.Header.Add("Authorization", a)
	}
	if q.cookie != "" {
		r.AddCookie(&http.Cookie{Name: CookieName, Value: q.cookie})
	}
	if q.webHeader != "" {
		r.Header.Set(WebRequestHeader, q.webHeader)
	}
	return r
}

func serve(h http.Handler, q request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, q.build())
	return rec
}

// expectError checks a filter answer: status, exact body, the filter content type and WWW-Authenticate only on 401.
func expectError(t *testing.T, name string, rec *httptest.ResponseRecorder, status int, body string) {
	t.Helper()
	if rec.Code != status || rec.Body.String() != body {
		t.Errorf("%s: %d %s, want %d %s", name, rec.Code, rec.Body.String(), status, body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json;charset=UTF-8" {
		t.Errorf("%s: content type %q", name, ct)
	}
	wantAuth := ""
	if status == http.StatusUnauthorized {
		wantAuth = "Bearer"
	}
	if got := rec.Header().Get("WWW-Authenticate"); got != wantAuth {
		t.Errorf("%s: WWW-Authenticate %q, want %q", name, got, wantAuth)
	}
}

func bearerHeader(token string) []string { return []string{"Bearer " + token} }

func TestConnectionAuthAuthenticatesAnAllowedConnection(t *testing.T) {
	res := &fakeResolver{}
	end := &sink{}
	h := ConnectionAuth(res, nil)(end)
	rec := serve(h, request{method: "GET", target: "/api/client/me", authorization: bearerHeader(agentToken)})
	if rec.Code != 204 || !end.reached || end.principal == nil || end.principal.Connection != agent ||
		end.principal.UserID != userID || end.principal.IsBearer() || end.principal.AuthTime != nil {
		t.Fatalf("%d %+v", rec.Code, end.principal)
	}
	if !slices.Equal(res.resolved, []string{agentToken}) || !slices.Equal(res.decided, []string{"GET /api/client/me"}) {
		t.Errorf("resolved %v decided %v", res.resolved, res.decided)
	}
}

func TestCanonicalPath(t *testing.T) {
	for target, status := range map[string]int{
		"/api/admin/users":              204,
		"/api/subjects/1/links?q=%2F":   204,
		"/api/teachers/%D0%B0/reviews":  204, // the only spelling of a letter outside ASCII
		"/api/%61dmin/users":            404,
		"/api/adm%69n/users":            404,
		"/api/%64evice/register-device": 404,
		"/api/users/me/%63onsent":       404,
		"/api/subjects/a%2Fb/links":     404,
		"/api%2Fadmin/users":            404,
		"/internal%2Fauthz":             404,
	} {
		end := &sink{}
		rec := serve(CanonicalPath()(end), request{method: "GET", target: target})
		if rec.Code != status || end.reached != (status == 204) {
			t.Errorf("%s: %d, reached %t", target, rec.Code, end.reached)
		}
	}
}

// A web token is a cookie and nothing else; every other token is a header and nothing else.
func TestConnectionAuthBindsATokenToItsCarrier(t *testing.T) {
	for name, q := range map[string]request{
		"web token in the header":             {method: "GET", target: "/api/users/me/data", authorization: bearerHeader(webToken)},
		"web token in the header, admin":      {method: "GET", target: "/api/admin/dashboard", authorization: bearerHeader(webToken)},
		"stale web token in the header":       {method: "GET", target: "/api/admin/dashboard", authorization: bearerHeader(staleToken)},
		"agent token in the browser's cookie": {method: "GET", target: "/api/client/me", cookie: agentToken},
	} {
		res := &fakeResolver{}
		end := &sink{}
		rec := serve(ConnectionAuth(res, nil)(end), q)
		if rec.Code != 204 || end.principal != nil || len(res.decided) != 0 {
			t.Errorf("%s: %d principal %+v decided %v", name, rec.Code, end.principal, res.decided)
		}
	}
	// Even a client the policy lets into admin routes needs the recent approval.
	rec := serve(ConnectionAuth(&fakeResolver{decision: Allowed}, nil)(&sink{}), request{method: "GET", target: "/api/admin/users", authorization: bearerHeader(agentToken)})
	expectError(t, "allowed agent on admin", rec, 401, bodyReauth)
}

func TestConnectionAuthRefusals(t *testing.T) {
	for _, c := range []struct {
		decision Decision
		status   int
		body     string
	}{
		{Disabled, 403, bodyDisabled},
		{Denied, 403, bodyDenied},
		{RateLimited, 429, bodyRateLimited},
		{Decision(99), 500, bodyInternal},
	} {
		end := &sink{}
		log, _ := newLog()
		rec := serve(ConnectionAuth(&fakeResolver{decision: c.decision}, log)(end), request{method: "GET", target: "/api/client/me", authorization: bearerHeader(agentToken)})
		expectError(t, rec.Body.String(), rec, c.status, c.body)
		if end.reached {
			t.Errorf("%v reached the handler", c.decision)
		}
	}
}

func TestConnectionAuthCookie(t *testing.T) {
	cases := []struct {
		name     string
		q        request
		decision Decision
		status   int
		body     string
	}{
		{"GET needs no header", request{method: "GET", target: "/api/users/me/data", cookie: webToken}, Allowed, 204, ""},
		{"HEAD needs no header", request{method: "HEAD", target: "/api/users/me/data", cookie: webToken}, Allowed, 204, ""},
		{"POST without the header", request{method: "POST", target: "/api/friends/1/request", cookie: webToken}, Allowed, 403, bodyCSRF},
		{"POST with another value", request{method: "POST", target: "/api/friends/1/request", cookie: webToken, webHeader: "true"}, Allowed, 403, bodyCSRF},
		{"OPTIONS is not safe", request{method: "OPTIONS", target: "/api/friends", cookie: webToken}, Allowed, 403, bodyCSRF},
		{"POST with the header", request{method: "POST", target: "/api/friends/1/request", cookie: webToken, webHeader: "1"}, Allowed, 204, ""},
		{"stale approval on admin", request{method: "GET", target: "/api/admin/dashboard", cookie: staleToken}, Allowed, 401, bodyReauth},
		{"stale approval on admin itself", request{method: "GET", target: "/api/admin", cookie: staleToken}, Allowed, 401, bodyReauth},
		{"stale approval on moderation", request{method: "GET", target: "/api/moderation/cases", cookie: staleToken}, Allowed, 401, bodyReauth},
		{"stale approval elsewhere", request{method: "GET", target: "/api/administrators", cookie: staleToken}, Allowed, 204, ""},
		{"fresh approval on admin", request{method: "GET", target: "/api/admin/dashboard", cookie: webToken}, Allowed, 204, ""},
		// The fixed order: reauth, csrf, disabled, denied, rate limit.
		{"reauth before csrf", request{method: "POST", target: "/api/admin/users", cookie: staleToken}, Disabled, 401, bodyReauth},
		{"csrf before disabled", request{method: "DELETE", target: "/api/users/me", cookie: webToken}, Disabled, 403, bodyCSRF},
		{"disabled after csrf", request{method: "DELETE", target: "/api/users/me", cookie: webToken, webHeader: "1"}, Disabled, 403, bodyDisabled},
		{"denied", request{method: "GET", target: "/api/device/current", cookie: webToken}, Denied, 403, bodyDenied},
	}
	for _, c := range cases {
		end := &sink{}
		res := &fakeResolver{decision: c.decision}
		rec := serve(ConnectionAuth(res, nil)(end), c.q)
		if c.status == 204 {
			if rec.Code != 204 || end.principal == nil || end.principal.Connection == nil {
				t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body.String())
			}
			continue
		}
		expectError(t, c.name, rec, c.status, c.body)
		if end.reached {
			t.Errorf("%s: reached the handler", c.name)
		}
		if (c.body == bodyReauth || c.body == bodyCSRF) && len(res.decided) != 0 {
			t.Errorf("%s: decided before the cookie checks", c.name)
		}
	}
}

func TestConnectionAuthBearerSkipsTheCookieChecks(t *testing.T) {
	// The agent's approval is not fresh for admin routes and it sends no X-Web-Request: only the policy decides.
	res := &fakeResolver{decision: Denied}
	rec := serve(ConnectionAuth(res, nil)(&sink{}), request{method: "POST", target: "/api/admin/users", authorization: bearerHeader(agentToken)})
	expectError(t, "agent on admin", rec, 403, bodyDenied)
}

func TestConnectionAuthIgnoresTheCookieWithAnyAuthorizationHeader(t *testing.T) {
	for _, auth := range [][]string{
		{"Bearer itmo-access-token"},
		{"bearer " + webToken},
		{"bearer x"},
		{"Basic dXNlcjpwYXNz"},
		{"Bearer"},
		{""},
		{"Basic x", "Bearer " + agentToken}, // only the first header counts
	} {
		res := &fakeResolver{}
		end := &sink{}
		rec := serve(ConnectionAuth(res, nil)(end), request{method: "GET", target: "/api/users/me/data", authorization: auth, cookie: webToken})
		if rec.Code != 204 || end.principal != nil || len(res.resolved) != 0 {
			t.Errorf("%q: %d principal %+v resolved %v", auth, rec.Code, end.principal, res.resolved)
		}
	}
	// A connection bearer wins over the cookie.
	res := &fakeResolver{}
	end := &sink{}
	serve(ConnectionAuth(res, nil)(end), request{method: "POST", target: "/api/sport/sign/sync", authorization: bearerHeader(agentToken), cookie: webToken})
	if end.principal == nil || end.principal.Connection != agent || !slices.Equal(res.resolved, []string{agentToken}) {
		t.Errorf("bearer and cookie: %+v %v", end.principal, res.resolved)
	}
}

func TestConnectionAuthAnonymousRoutesAndUnknownTokens(t *testing.T) {
	for _, q := range []request{
		{method: "POST", target: "/api/pair/challenges", cookie: webToken},
		{method: "POST", target: "/api/pair/challenges/1/claim", authorization: bearerHeader(agentToken)},
		{method: "GET", target: "/api/pair/challenges/1", authorization: bearerHeader(agentToken)},
		{method: "GET", target: "/api/pair/jwks", authorization: bearerHeader(agentToken)},
		{method: "HEAD", target: "/api/pair/jwks", cookie: webToken},
	} {
		res := &fakeResolver{decision: Denied}
		end := &sink{}
		rec := serve(ConnectionAuth(res, nil)(end), q)
		if rec.Code != 204 || end.principal != nil || len(res.resolved) != 0 {
			t.Errorf("%s %s: %d %+v resolved %v", q.method, q.target, rec.Code, end.principal, res.resolved)
		}
	}
	// A path that only starts like a pairing route uses the credential.
	res := &fakeResolver{decision: Denied}
	rec := serve(ConnectionAuth(res, nil)(&sink{}), request{method: "GET", target: "/api/pair/challengesX", authorization: bearerHeader(agentToken)})
	expectError(t, "pairing look-alike", rec, 403, bodyDenied)

	for _, q := range []request{
		{method: "GET", target: "/api/client/me", authorization: bearerHeader("iwc_unknown")},
		{method: "POST", target: "/api/friends", cookie: "iwc_unknown"},
		{method: "GET", target: "/api/friends", cookie: ""},
	} {
		res := &fakeResolver{decision: Denied}
		end := &sink{}
		rec := serve(ConnectionAuth(res, nil)(end), q)
		if rec.Code != 204 || end.principal != nil || len(res.decided) != 0 {
			t.Errorf("unknown token %+v: %d %+v", q, rec.Code, end.principal)
		}
	}
	// "Bearer iwc_" is matched exactly: another case is not a connection token.
	res = &fakeResolver{}
	serve(ConnectionAuth(res, nil)(&sink{}), request{method: "GET", target: "/api/client/me", authorization: []string{"Bearer IWC_x"}})
	serve(ConnectionAuth(res, nil)(&sink{}), request{method: "GET", target: "/api/client/me", authorization: []string{"BEARER " + agentToken}})
	if len(res.resolved) != 0 {
		t.Errorf("resolved %v", res.resolved)
	}
}

func TestConnectionAuthFailuresAre500(t *testing.T) {
	secret := "synthetic-database-detail"
	for name, res := range map[string]*fakeResolver{
		"resolve": {resolveErr: errors.New(secret)},
		"decide":  {decideErr: errors.New(secret)},
	} {
		end := &sink{}
		log, logs := newLog()
		rec := serve(ConnectionAuth(res, log)(end), request{method: "GET", target: "/api/client/me", authorization: bearerHeader(agentToken)})
		expectError(t, name, rec, 500, bodyInternal)
		if end.reached || strings.Contains(rec.Body.String(), secret) || len(logs.all()) != 1 {
			t.Errorf("%s: reached %t, logs %v", name, end.reached, logs.all())
		}
		if strings.Contains(strings.Join(logs.all(), "\n"), agentToken) {
			t.Errorf("%s: the token is logged", name)
		}
	}
}

func TestConnectionAuthWithoutAResolver(t *testing.T) {
	end := &sink{}
	rec := serve(ConnectionAuth(nil, nil)(end), request{method: "GET", target: "/api/client/me", authorization: bearerHeader(agentToken)})
	if rec.Code != 204 || end.principal != nil {
		t.Errorf("%d %+v", rec.Code, end.principal)
	}
}

// fakeUsers knows enrolled users by ISU; ResolveIDByISU creates one.
type fakeUsers struct {
	mu         sync.Mutex
	enrolled   map[int]uuid.UUID
	created    []int
	lookupErr  error
	resolveErr error
	lookups    int
}

func (f *fakeUsers) EnrolledIDByISU(_ context.Context, isu int) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups++
	if f.lookupErr != nil {
		return uuid.Nil, false, f.lookupErr
	}
	id, ok := f.enrolled[isu]
	return id, ok, nil
}

func (f *fakeUsers) ResolveIDByISU(_ context.Context, isu int) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.resolveErr != nil {
		return uuid.Nil, f.resolveErr
	}
	f.created = append(f.created, isu)
	return userID, nil
}

type fakeSessions struct {
	client map[string]bool
	err    error
}

func (f fakeSessions) IsClientSession(_ context.Context, sid string, _ int) (bool, error) {
	return f.client[sid], f.err
}

const clientSID = "c0ffee00-0000-4000-8000-000000000001"

func enrolledUsers() *fakeUsers { return &fakeUsers{enrolled: map[int]uuid.UUID{testISU: userID}} }

func TestJWTAuthEnrolledUser(t *testing.T) {
	r := newRealm(t, "enforce")
	users := enrolledUsers()
	end := &sink{}
	authTime := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	tok := r.token(t, map[string]any{"auth_time": authTime.Unix()})
	rec := serve(JWTAuth(r.verifier, users, fakeSessions{}, nil)(end), request{method: "GET", target: "/api/users/me", authorization: bearerHeader(tok)})
	p := end.principal
	if rec.Code != 204 || p == nil || p.UserID != userID || !p.IsBearer() || p.Connection != nil ||
		p.AuthTime == nil || !p.AuthTime.Equal(authTime) || len(users.created) != 0 {
		t.Fatalf("%d %+v created %v", rec.Code, p, users.created)
	}
	// Without auth_time the principal carries none.
	end = &sink{}
	serve(JWTAuth(r.verifier, users, nil, nil)(end), request{method: "GET", target: "/api/users/me", authorization: bearerHeader(r.token(t, map[string]any{"auth_time": nil}))})
	if end.principal == nil || end.principal.AuthTime != nil {
		t.Errorf("%+v", end.principal)
	}
}

func TestJWTAuthNotEnrolled(t *testing.T) {
	r := newRealm(t, "log")
	tok := r.token(t, nil)
	for _, c := range []struct {
		method, target string
		status         int
		created        bool
	}{
		{"PUT", "/api/users/me/consent", 204, true},
		{"POST", "/api/device/register-device", 204, true},
		{"GET", "/api/users/me/consent", 403, false},
		{"PUT", "/api/users/me/consent/", 403, false},
		{"GET", "/api/app/version-info", 204, false},
		{"GET", "/api/nav", 204, false},
		{"GET", "/internal/authz", 204, false},
		{"GET", "/api/users/me/privacy", 403, false},
		{"POST", "/api/pair/challenges", 403, false},
		{"GET", "/api/pair/jwks", 403, false},
		{"GET", "/api/nope", 403, false},
	} {
		users := &fakeUsers{}
		end := &sink{}
		rec := serve(JWTAuth(r.verifier, users, fakeSessions{}, nil)(end), request{method: c.method, target: c.target, authorization: bearerHeader(tok)})
		name := c.method + " " + c.target
		switch {
		case c.status == 403:
			expectError(t, name, rec, 403, bodyNotEnrolled)
			if end.reached {
				t.Errorf("%s: reached the handler", name)
			}
		case c.created:
			if rec.Code != 204 || end.principal == nil || end.principal.UserID != userID || !slices.Equal(users.created, []int{testISU}) {
				t.Errorf("%s: %d %+v created %v", name, rec.Code, end.principal, users.created)
			}
		default:
			if rec.Code != 204 || end.principal != nil {
				t.Errorf("%s: %d %+v", name, rec.Code, end.principal)
			}
		}
		if !c.created && len(users.created) != 0 {
			t.Errorf("%s: created a user", name)
		}
	}
}

func TestJWTAuthClientSession(t *testing.T) {
	r := newRealm(t, "log")
	tok := r.token(t, map[string]any{"sid": clientSID})
	sessions := fakeSessions{client: map[string]bool{clientSID: true}}

	users := enrolledUsers()
	end := &sink{}
	rec := serve(JWTAuth(r.verifier, users, sessions, nil)(end), request{method: "GET", target: "/api/users/me", authorization: bearerHeader(tok)})
	expectError(t, "client session", rec, 403, bodyClientSession)
	if end.reached || users.lookups != 0 {
		t.Errorf("reached %t, lookups %d", end.reached, users.lookups)
	}

	end = &sink{}
	rec = serve(JWTAuth(r.verifier, users, sessions, nil)(end), request{method: "GET", target: "/api/app/version-info", authorization: bearerHeader(tok)})
	if rec.Code != 204 || end.principal != nil {
		t.Errorf("on /api/app/: %d %+v", rec.Code, end.principal)
	}
	// Even an enrollment route refuses it.
	rec = serve(JWTAuth(r.verifier, &fakeUsers{}, sessions, nil)(&sink{}), request{method: "PUT", target: "/api/users/me/consent", authorization: bearerHeader(tok)})
	expectError(t, "client session on consent", rec, 403, bodyClientSession)

	// The phone's own session and a server without the connections feature authenticate as usual.
	end = &sink{}
	serve(JWTAuth(r.verifier, users, sessions, nil)(end), request{method: "GET", target: "/api/users/me", authorization: bearerHeader(r.token(t, nil))})
	if end.principal == nil {
		t.Error("phone session refused")
	}
	end = &sink{}
	serve(JWTAuth(r.verifier, users, nil, nil)(end), request{method: "GET", target: "/api/users/me", authorization: bearerHeader(tok)})
	if end.principal == nil {
		t.Error("nil sessions refused")
	}
}

func TestJWTAuthLookupFailuresAre500(t *testing.T) {
	r := newRealm(t, "log")
	secret := "synthetic connection failure"
	tok := r.token(t, map[string]any{"sid": clientSID})
	for _, c := range []struct {
		name     string
		users    UserIdentity
		sessions ClientSessions
		method   string
		target   string
	}{
		{"enrolled lookup", &fakeUsers{lookupErr: errors.New(secret)}, nil, "GET", "/api/users/me"},
		{"enrolled lookup on /api/app/", &fakeUsers{lookupErr: errors.New(secret)}, nil, "GET", "/api/app/version-info"},
		{"user creation", &fakeUsers{resolveErr: errors.New(secret)}, nil, "PUT", "/api/users/me/consent"},
		{"client session lookup", enrolledUsers(), fakeSessions{err: errors.New(secret)}, "GET", "/api/users/me"},
		{"no user identity bound", nil, nil, "GET", "/api/users/me"},
	} {
		end := &sink{}
		log, logs := newLog()
		rec := serve(JWTAuth(r.verifier, c.users, c.sessions, log)(end), request{method: c.method, target: c.target, authorization: bearerHeader(tok)})
		expectError(t, c.name, rec, 500, bodyInternal)
		if end.reached || strings.Contains(rec.Body.String(), secret) || len(logs.all()) != 1 ||
			strings.Contains(logs.all()[0], tok) {
			t.Errorf("%s: reached %t logs %v", c.name, end.reached, logs.all())
		}
	}
}

func TestJWTAuthLeavesInvalidTokensAnonymous(t *testing.T) {
	r := newRealm(t, "enforce")
	expired := r.token(t, map[string]any{"exp": time.Now().Add(-time.Hour).Unix()})
	for _, c := range []struct {
		name string
		auth []string
		warn bool
	}{
		{"expired", bearerHeader(expired), true},
		{"garbage", bearerHeader("synthetic-private-access-token"), true},
		{"forged", bearerHeader(sign(t, r.rogue, testKid, claims(nil))), true},
		{"ID token", bearerHeader(r.token(t, map[string]any{"typ": "ID"})), true},
		{"no typ", bearerHeader(r.token(t, map[string]any{"typ": nil})), true},
		{"another client", bearerHeader(r.token(t, map[string]any{"azp": "synthetic-other-client"})), true},
		{"empty bearer", []string{"Bearer "}, true},
		{"no isu", bearerHeader(r.token(t, map[string]any{"isu": nil})), false},
		{"isu as a string", bearerHeader(r.token(t, map[string]any{"isu": "970001"})), false},
		{"lowercase scheme", []string{"bearer " + r.token(t, nil)}, false},
		{"another scheme", []string{"Basic " + r.token(t, nil)}, false},
		{"connection token", bearerHeader("iwc_synthetic"), false},
		{"connection token of a valid JWT shape", bearerHeader("iwc_" + r.token(t, nil)), false},
		{"no header", nil, false},
	} {
		users := enrolledUsers()
		end := &sink{}
		log, logs := newLog()
		rec := serve(JWTAuth(r.verifier, users, fakeSessions{}, log)(end), request{method: "GET", target: "/api/users/me", authorization: c.auth})
		if rec.Code != 204 || end.principal != nil || users.lookups != 0 {
			t.Errorf("%s: %d %+v lookups %d", c.name, rec.Code, end.principal, users.lookups)
		}
		lines := logs.all()
		if c.warn != (len(lines) == 1) || len(lines) > 1 {
			t.Errorf("%s: logs %v", c.name, lines)
		}
		for _, line := range lines {
			if !strings.HasPrefix(line, "WARN JWT authentication failed reason=") ||
				(len(c.auth) > 0 && len(c.auth[0]) > len("Bearer ") && strings.Contains(line, c.auth[0][len("Bearer "):])) {
				t.Errorf("%s: %q", c.name, line)
			}
		}
	}
	// A connection token never reaches the key set.
	if r.jwks.fetches() > 1 {
		t.Errorf("%d key set fetches", r.jwks.fetches())
	}
}

func TestPermitted(t *testing.T) {
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/api/app/version-info", true},
		{"POST", "/api/app/anything/deeper", true},
		{"OPTIONS", "/api/app/version-info", true},
		{"HEAD", "/api/app/version-info", true},
		{"GET", "/api/app", true},
		{"GET", "/api/app/", true},
		{"POST", "/api/pair/challenges", true},
		{"POST", "/api/pair/challenges/abc/claim", true},
		{"GET", "/api/pair/jwks", true},
		{"GET", "/api/nav", true},
		{"GET", "/internal/authz", true},
		{"GET", "/internal/services/map/access", true},

		{"POST", "/api/nav", false},
		{"GET", "/api/nav/", false},
		{"GET", "/internal", false},
		{"GET", "/internals", false},
		{"HEAD", "/api/pair/jwks", false},
		{"POST", "/api/pair/jwks", false},
		{"GET", "/api/pair/jwks/", false},
		{"GET", "/api/pair/challenges", false},
		{"PUT", "/api/pair/challenges", false},
		{"POST", "/api/pair/challenges/", false},
		{"GET", "/api/pair/challenges/abc/claim", false},
		{"POST", "/api/pair/challenges//claim", false},
		{"POST", "/api/pair/challenges/a/b/claim", false},
		{"POST", "/api/pair/challenges/abc/claim/", false},
		{"POST", "/api/pair/challenges/abc", false},
		{"GET", "/api/application", false},
		{"GET", "/api/apps", false},
		{"GET", "/api", false},
		{"GET", "/api/", false},
		{"GET", "/api/nope", false},
		{"GET", "/api/users/me", false},
		{"GET", "/", false},
		{"GET", "/index.html", false},
		{"GET", "/actuator/health", false},
	} {
		if got := Permitted(c.method, c.path); got != c.want {
			t.Errorf("%s %s: %t", c.method, c.path, got)
		}
	}
}

func TestAuthorize(t *testing.T) {
	h := Authorize()
	for _, c := range []struct {
		method, target string
		principal      *Principal
		reached        bool
	}{
		{"GET", "/api/users/me", nil, false},
		{"GET", "/api/nope", nil, false},
		{"GET", "/", nil, false},
		{"OPTIONS", "/api/users/me", nil, false},
		{"HEAD", "/api/pair/jwks", nil, false},
		{"GET", "/api/pair/challenges", nil, false},
		{"GET", "/api/app/nope", nil, true},
		{"OPTIONS", "/api/app/version-info", nil, true},
		{"POST", "/api/pair/challenges/1/claim", nil, true},
		{"GET", "/api/users/me", &Principal{UserID: userID}, true},
		{"GET", "/api/nope", &Principal{UserID: userID, Connection: web}, true},
	} {
		end := &sink{}
		req := httptest.NewRequest(c.method, c.target, nil)
		if c.principal != nil {
			req = req.WithContext(With(req.Context(), c.principal))
		}
		rec := httptest.NewRecorder()
		h(end).ServeHTTP(rec, req)
		if end.reached != c.reached {
			t.Errorf("%s %s: reached %t", c.method, c.target, end.reached)
		}
		if !c.reached {
			expectError(t, c.method+" "+c.target, rec, 401, bodyUnauthorized)
		}
	}
}

type fixedClock time.Time

func (c fixedClock) Now() time.Time { return time.Time(c) }

var _ clock.Clock = fixedClock{}

func TestRequireSignedInWithin(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, clock.Moscow)
	c := fixedClock(now)
	at := func(d time.Duration) *time.Time { v := now.Add(-d).UTC(); return &v }
	conn := func(d time.Duration) *Connection { return &Connection{UserID: userID, ApprovedAt: *at(d)} }
	for _, tc := range []struct {
		name string
		p    *Principal
		ok   bool
	}{
		{"bearer, recent", &Principal{UserID: userID, AuthTime: at(5 * time.Minute)}, true},
		{"bearer, exactly at the boundary", &Principal{UserID: userID, AuthTime: at(10 * time.Minute)}, true},
		{"bearer, just past the boundary", &Principal{UserID: userID, AuthTime: at(10*time.Minute + time.Nanosecond)}, false},
		{"bearer, old", &Principal{UserID: userID, AuthTime: at(time.Hour)}, false},
		{"bearer without auth_time", &Principal{UserID: userID}, false},
		{"connection, recent approval", &Principal{UserID: userID, Connection: conn(time.Minute)}, true},
		{"connection, exactly at the boundary", &Principal{UserID: userID, Connection: conn(10 * time.Minute)}, true},
		{"connection, old approval", &Principal{UserID: userID, Connection: conn(11 * time.Minute)}, false},
		// A connection is judged by its approval, never by an auth_time.
		{"connection with a recent auth_time", &Principal{UserID: userID, AuthTime: at(0), Connection: conn(time.Hour)}, false},
		{"anonymous", nil, false},
	} {
		err := tc.p.RequireSignedInWithin(10*time.Minute, c)
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if !tc.ok {
			e := apierr.From(err)
			if e.Status != 403 || e.Code != apierr.RecentSignInRequired || e.Message != "Sign in again right before this action" {
				t.Errorf("%s: %+v", tc.name, e)
			}
		}
	}
}

func TestRequireAndRequireConnection(t *testing.T) {
	ctx := context.Background()
	if From(ctx) != nil {
		t.Fatal("a principal from nowhere")
	}
	_, err := Require(ctx)
	if e := apierr.From(err); e.Status != 401 || e.Code != apierr.Unauthorized || e.Message != "Authentication failed" {
		t.Errorf("anonymous Require: %+v", e)
	}
	_, err = RequireConnection(ctx)
	if e := apierr.From(err); e.Status != 401 {
		t.Errorf("anonymous RequireConnection: %+v", e)
	}

	bearer := &Principal{UserID: userID}
	bctx := With(ctx, bearer)
	if p, err := Require(bctx); err != nil || p != bearer || !p.IsBearer() {
		t.Errorf("bearer Require: %v", err)
	}
	_, err = RequireConnection(bctx)
	if e := apierr.From(err); e.Status != 403 || e.Code != apierr.AccessDenied || e.Message != "Access denied" {
		t.Errorf("bearer RequireConnection: %+v", e)
	}

	cctx := With(ctx, &Principal{UserID: userID, Connection: agent})
	if c, err := RequireConnection(cctx); err != nil || c != agent {
		t.Errorf("connection: %v", err)
	}
	if (*Principal)(nil).IsBearer() {
		t.Error("nil is a bearer")
	}
}

func TestCookies(t *testing.T) {
	for _, c := range []struct {
		now  time.Time
		want string
	}{
		{time.Date(2026, 12, 15, 10, 0, 0, 999_000_000, time.UTC),
			"iw_client=iwc_tok; Path=/api; Max-Age=34560000; Expires=Wed, 19 Jan 2028 10:00:00 GMT; Secure; HttpOnly; SameSite=Strict"},
		// Another zone is written in GMT; a single-digit day is zero-padded.
		{time.Date(2026, 12, 2, 2, 59, 59, 0, clock.Moscow),
			"iw_client=iwc_tok; Path=/api; Max-Age=34560000; Expires=Wed, 05 Jan 2028 23:59:59 GMT; Secure; HttpOnly; SameSite=Strict"},
	} {
		if got := IssueCookie("iwc_tok", c.now); got != c.want {
			t.Errorf("issue:\n got %s\nwant %s", got, c.want)
		}
	}
	if got := ClearCookie(); got != "iw_client=; Path=/api; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:00 GMT; Secure; HttpOnly; SameSite=Strict" {
		t.Errorf("clear: %s", got)
	}
	// The browser reads it back as the cookie ConnectionAuth looks for.
	parsed, err := http.ParseSetCookie(IssueCookie("iwc_tok", time.Now()))
	if err != nil || parsed.Name != CookieName || parsed.Value != "iwc_tok" || parsed.Path != "/api" || !parsed.HttpOnly ||
		!parsed.Secure || parsed.SameSite != http.SameSiteStrictMode || parsed.Domain != "" {
		t.Errorf("%+v %v", parsed, err)
	}

	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	if got, want := IssueSSOCookie("iws_tok", now), "iw_sso=iws_tok; Path=/; Max-Age=34560000; Expires=Wed, 19 Jan 2028 10:00:00 GMT; Secure; HttpOnly; SameSite=Lax"; got != want {
		t.Errorf("issue iw_sso:\n got %s\nwant %s", got, want)
	}
	if got := ClearSSOCookie(); got != "iw_sso=; Path=/; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:00 GMT; Secure; HttpOnly; SameSite=Lax" {
		t.Errorf("clear iw_sso: %s", got)
	}
}

// The proxy asks with the visitor's headers: no credential of theirs is looked up on /internal.
func TestInternalRoutesUseNoCredential(t *testing.T) {
	r := newRealm(t, "enforce")
	res, users := &fakeResolver{}, enrolledUsers()
	for _, header := range []string{agentToken, r.token(t, nil)} {
		end := &sink{}
		h := ConnectionAuth(res, nil)(JWTAuth(r.verifier, users, nil, nil)(end))
		rec := serve(h, request{method: "GET", target: "/internal/authz?service=map", authorization: bearerHeader(header)})
		if rec.Code != 204 || end.principal != nil {
			t.Errorf("%d %+v", rec.Code, end.principal)
		}
	}
	if len(res.resolved) != 0 || users.lookups != 0 {
		t.Errorf("resolved %v, %d lookups", res.resolved, users.lookups)
	}
}

func TestLimitPeopleCountsAPersonAcrossTheirSessions(t *testing.T) {
	var asked []string
	left := 2
	limit := LimitPeople(func(key string) bool {
		asked = append(asked, key)
		left--
		return left >= 0
	})
	do := func(p *Principal) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/users/me/data", nil)
		if p != nil {
			r = r.WithContext(With(r.Context(), p))
		}
		rec := httptest.NewRecorder()
		limit(&sink{}).ServeHTTP(rec, r)
		return rec
	}
	phone := &Principal{UserID: userID}
	browser := &Principal{UserID: userID, Connection: web}
	for _, p := range []*Principal{phone, browser} {
		if rec := do(p); rec.Code != 204 {
			t.Fatalf("within the allowance: %d", rec.Code)
		}
	}
	expectError(t, "over the allowance", do(browser), 429, bodyRateLimited)
	for _, p := range []*Principal{nil, {UserID: userID, Connection: agent}} {
		if rec := do(p); rec.Code != 204 {
			t.Errorf("%+v is limited here: %d", p, rec.Code)
		}
	}
	if !slices.Equal(asked, []string{userID.String(), userID.String(), userID.String()}) {
		t.Errorf("asked %v", asked)
	}
}
