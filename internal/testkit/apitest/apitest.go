// Package apitest serves modules under the security chain of internal/app, so a feature's handler, golden and
// security tests see what a client sees without building the whole process: the 2 MiB body limit, the security
// headers, connection auth, ITMO.ID auth, authorization, the recording hooks and the router, in that order. The
// realm, the users and the connections are the fakes of internal/testkit/fakes unless a test passes its own ports.
//
// What it leaves out is the outer part of the chain that no feature depends on: the body read deadline, the probes
// and the X-Node header, and the HTTP counters.
package apitest

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/fakes"
)

// Options change what the chain is built from; the zero value is the fakes and the "log" azp mode.
type Options struct {
	// Users, Resolver and Sessions replace the fake security ports (the unit that provides one passes its own).
	Users    auth.UserIdentity
	Resolver auth.ConnectionResolver
	Sessions auth.ClientSessions
	// Enforce turns the azp check from "log" to "enforce".
	Enforce bool
	// Log is the logger of the chain; nil discards.
	Log *slog.Logger
}

// Server is the chain around the routes and hooks of some modules.
type Server struct {
	// Realm signs ITMO.ID access tokens the chain accepts.
	Realm *fakes.Realm
	// Users and Connections are the fake security ports. They are still there, but unused, when Options replaced
	// them.
	Users       *fakes.Users
	Connections *fakes.Connections
	// Router holds the routes of the modules.
	Router *httpx.Router

	handler http.Handler
}

// New serves mods with the fake ports.
func New(t testing.TB, mods ...module.Module) *Server {
	t.Helper()
	return NewWith(t, Options{}, mods...)
}

// NewWith serves mods: every module's routes and hooks are registered as internal/app registers an enabled module.
// Jobs are not started; a test runs a job by calling its Run.
func NewWith(t testing.TB, opt Options, mods ...module.Module) *Server {
	t.Helper()
	log := opt.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &Server{
		Realm:       fakes.NewRealm(t),
		Users:       fakes.NewUsers(),
		Connections: fakes.NewConnections(),
		Router:      httpx.NewRouter(log),
	}
	var users auth.UserIdentity = s.Users
	if opt.Users != nil {
		users = opt.Users
	}
	var resolver auth.ConnectionResolver = s.Connections
	if opt.Resolver != nil {
		resolver = opt.Resolver
	}
	var sessions auth.ClientSessions = s.Connections
	if opt.Sessions != nil {
		sessions = opt.Sessions
	}
	mode := "log"
	if opt.Enforce {
		mode = "enforce"
	}
	policy, err := auth.NewClientPolicy([]string{fakes.RealmClient}, mode)
	if err != nil {
		t.Fatal(err)
	}
	verifier := auth.NewVerifier(auth.NewKeySet(s.Realm.JWKSURL, s.Realm.Client), fakes.RealmIssuer, policy)

	var hooks []httpx.Hook
	for _, m := range mods {
		m.Routes(s.Router.For(m.Name()))
		if hp, ok := m.(module.HookProvider); ok {
			hooks = append(hooks, hp.Hooks()...)
		}
	}
	s.handler = httpx.Chain(s.Router,
		httpx.BodyLimit(),
		httpx.SecurityHeaders(),
		auth.CanonicalPath(),
		auth.ConnectionAuth(resolver, log),
		auth.JWTAuth(verifier, users, sessions, log),
		auth.Authorize(),
		httpx.Hooks(func() []httpx.Hook { return hooks }, log),
	)
	return s
}

// Handler is the whole chain.
func (s *Server) Handler() http.Handler { return s.handler }

// Enroll adds an enrolled user to the fake users and returns its id.
func (s *Server) Enroll(isu int) uuid.UUID { return s.Users.Enroll(isu) }

// Result is one answer of the chain.
type Result struct {
	Status int
	Header http.Header
	Body   []byte
}

// Decode reads the whole body into v with the lenient decoder clients are served by.
func (r *Result) Decode(t testing.TB, v any) {
	t.Helper()
	if err := jsonx.Unmarshal(r.Body, v); err != nil {
		t.Fatalf("decode %s: %v", r.Body, err)
	}
}

// Data reads the "data" member of the response envelope into v.
func (r *Result) Data(t testing.TB, v any) {
	t.Helper()
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(r.Body, &env); err != nil {
		t.Fatalf("decode %s: %v", r.Body, err)
	}
	if err := jsonx.Unmarshal(env.Data, v); err != nil {
		t.Fatalf("decode data of %s: %v", r.Body, err)
	}
}

// ErrorCode is the "error.code" of the response envelope, "" when the answer carries no error.
func (r *Result) ErrorCode(t testing.TB) string {
	t.Helper()
	var env struct {
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(r.Body, &env); err != nil {
		t.Fatalf("decode %s: %v", r.Body, err)
	}
	if env.Error == nil {
		return ""
	}
	return env.Error.Code
}

// With changes a request before it is served.
type With func(t testing.TB, s *Server, r *http.Request)

// Bearer signs the request with a valid ITMO.ID access token of isu and the session "sid-<isu>". The user is not
// enrolled by it: call Enroll, or leave the user unknown to test that case.
func Bearer(isu int) With {
	return func(t testing.TB, s *Server, r *http.Request) {
		r.Header.Set("Authorization", s.Realm.Bearer(t, isu, "sid-"+strconv.Itoa(isu)))
	}
}

// BearerSession is Bearer with a chosen ITMO.ID session id.
func BearerSession(isu int, sid string) With {
	return func(t testing.TB, s *Server, r *http.Request) {
		r.Header.Set("Authorization", s.Realm.Bearer(t, isu, sid))
	}
}

// Authorization sets the Authorization header as given (a connection token, a broken token).
func Authorization(value string) With {
	return func(_ testing.TB, _ *Server, r *http.Request) { r.Header.Set("Authorization", value) }
}

// Browser is a request of the cabinet with the web connection's token in its cookie, the only way a web token counts.
func Browser(token string) With {
	return func(_ testing.TB, _ *Server, r *http.Request) {
		r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
		r.Header.Set(auth.WebRequestHeader, "1")
	}
}

// Header sets a request header.
func Header(name, value string) With {
	return func(_ testing.TB, _ *Server, r *http.Request) { r.Header.Set(name, value) }
}

// Do serves one request. body is nil, a []byte or a string sent as is, or any other value sent as its jsonx
// encoding; a request with a body is application/json unless a With says otherwise.
func (s *Server) Do(t testing.TB, method, target string, body any, with ...With) *Result {
	t.Helper()
	var reader io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		reader = bytes.NewReader(b)
	case string:
		reader = strings.NewReader(b)
	default:
		raw, err := jsonx.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, target, reader)
	if reader != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, w := range with {
		w(t, s, req)
	}
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, req)
	return &Result{Status: rec.Code, Header: rec.Header(), Body: rec.Body.Bytes()}
}
