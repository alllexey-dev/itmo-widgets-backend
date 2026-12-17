package httpx_test

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
)

const (
	notFound   = `{"success":false,"data":null,"error":{"message":"Request could not be handled","code":"not_found"}}`
	notHandled = `{"success":false,"data":null,"error":{"message":"Request could not be handled","code":"invalid_request"}}`
	badBody    = `{"success":false,"data":null,"error":{"message":"Invalid request body","code":"invalid_request"}}`
	badParam   = `{"success":false,"data":null,"error":{"message":"Invalid request parameter","code":"invalid_request"}}`
	internal   = `{"success":false,"data":null,"error":{"message":"An internal server error occurred","code":"internal_server_error"}}`
)

type note struct {
	Text  string  `json:"text" jsonx:"required"`
	Count int     `json:"count"`
	Tag   *string `json:"tag"`
}

// nil2 is a logger that discards everything.
func nil2() *slog.Logger { return slog.New(slog.DiscardHandler) }

func router() *httpx.Router {
	r := httpx.NewRouter(nil)
	app := r.For("app")
	app.Handle("GET /api/app/version-info", func(w http.ResponseWriter, _ *http.Request) error {
		return httpx.OK(w, map[string]any{"minVersion": "1.0", "items": []string{}})
	})
	users := r.For("users")
	users.Handle("GET /api/users/{isu}", func(w http.ResponseWriter, req *http.Request) error {
		isu, err := httpx.PathInt(req, "isu")
		if err != nil {
			return err
		}
		return httpx.OK(w, isu)
	})
	users.Handle("DELETE /api/users/me", func(w http.ResponseWriter, _ *http.Request) error { return httpx.OK(w, httpx.Unit) })
	users.Handle("POST /api/notes", func(w http.ResponseWriter, req *http.Request) error {
		var n note
		if err := httpx.ReadJSON(req, &n); err != nil {
			return err
		}
		return httpx.Accepted(w, n)
	})
	users.Handle("GET /api/fail/{kind}", func(w http.ResponseWriter, req *http.Request) error {
		switch req.PathValue("kind") {
		case "rule":
			return apierr.BusinessRulef("Already a friend")
		case "panic":
			panic("boom")
		case "late":
			_ = httpx.OK(w, "sent")
			return errors.New("after the answer")
		}
		return errors.New("secret detail")
	})
	return r
}

func call(h http.Handler, method, target, contentType, body string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func expect(t *testing.T, name string, rec *httptest.ResponseRecorder, status int, body string) {
	t.Helper()
	if rec.Code != status || rec.Body.String() != body {
		t.Errorf("%s: %d %s, want %d %s", name, rec.Code, rec.Body.String(), status, body)
	}
}

func TestRouterAnswersLikeSpring(t *testing.T) {
	r := router()
	rec := call(r, "GET", "/api/app/version-info", "", "")
	expect(t, "known route", rec, 200, `{"success":true,"data":{"items":[],"minVersion":"1.0"},"error":null}`)
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type %q", ct)
	}
	expect(t, "unit", call(r, "DELETE", "/api/users/me", "", ""), 200, `{"success":true,"data":{},"error":null}`)
	expect(t, "path value", call(r, "GET", "/api/users/409100", "", ""), 200, `{"success":true,"data":409100,"error":null}`)
	expect(t, "bad path value", call(r, "GET", "/api/users/abc", "", ""), 400, badParam)
	expect(t, "path value over Int", call(r, "GET", "/api/users/3000000000", "", ""), 400, badParam)

	expect(t, "unknown route", call(r, "GET", "/api/app/nope", "", ""), 404, notFound)
	expect(t, "trailing slash is another route", call(r, "GET", "/api/app/version-info/", "", ""), 404, notFound)
	expect(t, "unclean path is not redirected", call(r, "GET", "/api//app/version-info", "", ""), 404, notFound)
	expect(t, "outside api", call(r, "GET", "/", "", ""), 404, notFound)

	rec = call(r, "POST", "/api/app/version-info", "", "")
	expect(t, "wrong method", rec, 405, notHandled)
	if allow := rec.Header().Get("Allow"); allow != "GET,HEAD,OPTIONS" {
		t.Errorf("405 Allow: %q", allow)
	}

	rec = call(r, "HEAD", "/api/app/version-info", "", "")
	if rec.Code != 200 {
		t.Errorf("HEAD on a GET route: %d", rec.Code)
	}
	rec = call(r, "OPTIONS", "/api/app/version-info", "", "")
	if rec.Code != 200 || rec.Header().Get("Allow") != "GET,HEAD,OPTIONS" || rec.Body.Len() != 0 {
		t.Errorf("OPTIONS: %d Allow=%q body=%q", rec.Code, rec.Header().Get("Allow"), rec.Body.String())
	}
	expect(t, "OPTIONS on an unknown route", call(r, "OPTIONS", "/api/nope", "", ""), 404, notFound)
}

func TestHandlerErrorsAreMapped(t *testing.T) {
	r := router()
	expect(t, "service error", call(r, "GET", "/api/fail/rule", "", ""), 409,
		`{"success":false,"data":null,"error":{"message":"Already a friend","code":"business_rule_violation"}}`)
	expect(t, "unknown error", call(r, "GET", "/api/fail/other", "", ""), 500, internal)
	expect(t, "panic", call(r, "GET", "/api/fail/panic", "", ""), 500, internal)

	// An error after the answer has started cannot change it.
	h := httpx.Chain(r, httpx.SecurityHeaders())
	expect(t, "late error", call(h, "GET", "/api/fail/late", "", ""), 200, `{"success":true,"data":"sent","error":null}`)
}

func TestReadJSON(t *testing.T) {
	r := router()
	ok := `{"success":true,"data":{"text":"hi","count":0,"tag":null},"error":null}`
	expect(t, "body", call(r, "POST", "/api/notes", "application/json", `{"text":"hi","unknown":1} trailing`), 202, ok)
	expect(t, "charset parameter", call(r, "POST", "/api/notes", "application/json; charset=utf-8", `{"text":"hi","count":null}`), 202, ok)
	expect(t, "json suffix", call(r, "POST", "/api/notes", "application/merge-patch+json", `{"text":"hi"}`), 202, ok)
	expect(t, "missing required", call(r, "POST", "/api/notes", "application/json", `{"count":1}`), 400, badBody)
	expect(t, "null required", call(r, "POST", "/api/notes", "application/json", `{"text":null}`), 400, badBody)
	expect(t, "bad json", call(r, "POST", "/api/notes", "application/json", `{"text":`), 400, badBody)
	expect(t, "wrong type", call(r, "POST", "/api/notes", "application/json", `{"text":"a","count":"x"}`), 400, badBody)
	expect(t, "empty body", call(r, "POST", "/api/notes", "application/json", ""), 400, badBody)
	expect(t, "no content type and no body", call(r, "POST", "/api/notes", "", ""), 415, notHandled)
	expect(t, "a malformed content type", call(r, "POST", "/api/notes", "application/json; =", `{"text":"hi"}`), 415, notHandled)
	expect(t, "a json suffix outside application", call(r, "POST", "/api/notes", "text/x+json", `{"text":"hi"}`), 415, notHandled)
	expect(t, "media type in upper case", call(r, "POST", "/api/notes", "Application/JSON", `{"text":"hi"}`), 202, ok)
	expect(t, "no content type", call(r, "POST", "/api/notes", "", `{"text":"hi"}`), 415, notHandled)
	expect(t, "other content type", call(r, "POST", "/api/notes", "text/plain", `{"text":"hi"}`), 415, notHandled)
	expect(t, "other content type without a body", call(r, "POST", "/api/notes", "text/plain", ""), 415, notHandled)
}

type observed struct {
	method, pattern string
	status          int
}

type observer struct{ seen []observed }

func (o *observer) Observe(method, pattern string, status int, _ time.Duration) {
	o.seen = append(o.seen, observed{method, pattern, status})
}

func TestChainCountsLimitsAndWritesHeaders(t *testing.T) {
	r := router()
	obs := &observer{}
	var hooked []string
	hooks := func() []httpx.Hook {
		return []httpx.Hook{
			func(req *http.Request) { hooked = append(hooked, req.URL.Path) },
			func(*http.Request) { panic("a hook never fails a request") },
		}
	}
	h := httpx.Chain(r, httpx.Count(obs, r.Match, nil2()), httpx.BodyLimit(), httpx.SecurityHeaders(), httpx.Hooks(hooks, nil2()))

	rec := call(h, "GET", "/api/users/7", "", "")
	want := map[string]string{
		"Cache-Control":          "no-cache, no-store, max-age=0, must-revalidate",
		"Pragma":                 "no-cache",
		"Expires":                "0",
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"X-Xss-Protection":       "0",
	}
	for name, value := range want {
		if got := rec.Header().Get(name); got != value {
			t.Errorf("%s: %q, want %q", name, got, value)
		}
	}

	// A declared length over the cap is refused unread, before the security chain: no security headers.
	req := httptest.NewRequest("POST", "/api/notes", strings.NewReader("{}"))
	req.ContentLength = httpx.MaxBody + 1
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	expect(t, "declared length", rec, 413, `{"success":false,"data":null,"error":{"message":"Request body too large","code":"invalid_request"}}`)
	if ct := rec.Header().Get("Content-Type"); ct != "application/json;charset=UTF-8" {
		t.Errorf("filter content type %q", ct)
	}
	if rec.Header().Get("X-Frame-Options") != "" {
		t.Error("the 413 carries security headers")
	}

	// A body without a length fails reading past the cap: 400 from the JSON reader.
	big := `{"text":"` + strings.Repeat("a", httpx.MaxBody) + `"}`
	req = httptest.NewRequest("POST", "/api/notes", io.NopCloser(strings.NewReader(big)))
	req.ContentLength = -1
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	expect(t, "chunked over the cap", rec, 400, badBody)

	call(h, "GET", "/api/nope", "", "")
	call(h, "POST", "/api/app/version-info", "", "")
	call(h, "GET", "/outside", "", "")

	got := obs.seen
	wantSeen := []observed{
		{"GET", "GET /api/users/{isu}", 200},
		{"POST", "POST /api/notes", 413},
		{"POST", "POST /api/notes", 400},
		{"GET", "", 404},
		{"POST", "", 405},
	}
	if len(got) != len(wantSeen) {
		t.Fatalf("observed %+v", got)
	}
	for i := range got {
		if got[i] != wantSeen[i] {
			t.Errorf("observed[%d] = %+v, want %+v", i, got[i], wantSeen[i])
		}
	}
	if strings.Join(hooked, ",") != "/api/users/7,/api/notes,/api/nope,/api/app/version-info" {
		t.Errorf("hooks saw %v", hooked)
	}
}

func TestHandlerCacheControlKeepsTheCacheHeadersOut(t *testing.T) {
	r := httpx.NewRouter(nil)
	r.Handle("GET /api/pair/jwks", func(w http.ResponseWriter, _ *http.Request) error {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		return httpx.Raw(w, map[string]any{"keys": []string{}})
	})
	rec := call(httpx.Chain(r, httpx.SecurityHeaders()), "GET", "/api/pair/jwks", "", "")
	if rec.Body.String() != `{"keys":[]}` || rec.Header().Get("Cache-Control") != "public, max-age=3600" ||
		rec.Header().Get("Pragma") != "" || rec.Header().Get("Expires") != "" || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("%s %v", rec.Body.String(), rec.Header())
	}
}

func TestRoutesAreListedWithTheirModule(t *testing.T) {
	routes := router().Routes()
	if len(routes) != 5 || routes[0] != (httpx.Route{Method: "GET", Path: "/api/app/version-info", Pattern: "GET /api/app/version-info", Module: "app"}) ||
		routes[1].Module != "users" {
		t.Fatalf("%+v", routes)
	}
}

func TestClientAddress(t *testing.T) {
	trusted := []netip.Prefix{
		netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"), netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("fec0::/10"),
	}
	for _, c := range []struct{ peer, header, want string }{
		{"172.18.0.5:41000", "203.0.113.7", "203.0.113.7"},
		{"127.0.0.1:1", " 2001:db8::1 ", "2001:db8::1"},
		{"[::1]:1", "203.0.113.7", "203.0.113.7"},
		{"[::ffff:10.1.2.3]:1", "203.0.113.7", "203.0.113.7"}, // IPv4-mapped counts as IPv4
		{"203.0.113.9:1", "198.51.100.1", "203.0.113.9"},      // a public peer is not a proxy
		{"[fc00::1]:1", "198.51.100.1", "fc00::1"},            // unique local is not site-local
		{"100.64.0.1:1", "198.51.100.1", "100.64.0.1"},
		{"10.0.0.1:1", "not an address", "10.0.0.1"},
		{"10.0.0.1:1", "", "10.0.0.1"},
	} {
		req := httptest.NewRequest("POST", "/api/pair/challenges", nil)
		req.RemoteAddr = c.peer
		if c.header != "" {
			req.Header.Set("X-Real-IP", c.header)
		}
		req.Header.Set("X-Forwarded-For", "192.0.2.200")
		if got := httpx.ClientAddress(req, trusted); got != c.want {
			t.Errorf("peer %s header %q: %s, want %s", c.peer, c.header, got, c.want)
		}
	}
}

func TestOptionsListsEveryMethodOfThePath(t *testing.T) {
	r := httpx.NewRouter(nil)
	ok := func(w http.ResponseWriter, _ *http.Request) error { return httpx.OK(w, httpx.Unit) }
	r.Handle("DELETE /api/items/{id}", ok)
	r.Handle("POST /api/items/{id}", ok)
	r.Handle("GET /api/items/{id}", ok)
	r.Handle("PUT /api/items/{id}", ok)
	r.Handle("POST /api/only-post", ok)

	for _, c := range []struct{ target, allow string }{
		{"/api/items/1", "GET,HEAD,POST,PUT,DELETE,OPTIONS"},
		{"/api/only-post", "POST,OPTIONS"},
	} {
		rec := call(r, "OPTIONS", c.target, "", "")
		if rec.Code != 200 || rec.Header().Get("Allow") != c.allow || rec.Body.Len() != 0 {
			t.Errorf("OPTIONS %s: %d Allow=%q body=%q", c.target, rec.Code, rec.Header().Get("Allow"), rec.Body.String())
		}
	}
	// HEAD follows GET only: a path without GET answers HEAD with 405.
	rec := call(r, "HEAD", "/api/only-post", "", "")
	expect(t, "HEAD without GET", rec, 405, notHandled)
	if allow := rec.Header().Get("Allow"); allow != "POST,OPTIONS" {
		t.Errorf("HEAD without GET: Allow=%q", allow)
	}
	rec = call(r, "PATCH", "/api/items/1", "", "")
	expect(t, "PATCH", rec, 405, notHandled)
	if allow := rec.Header().Get("Allow"); allow != "GET,HEAD,POST,PUT,DELETE,OPTIONS" {
		t.Errorf("PATCH: Allow=%q", allow)
	}
}

func TestHeadOnAGetRouteOverTheWire(t *testing.T) {
	srv := httptest.NewServer(router())
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodHead, srv.URL+"/api/app/version-info", nil)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || len(body) != 0 || resp.Header.Get("Content-Type") != "application/json" {
		t.Errorf("HEAD: %d %q %v", resp.StatusCode, body, resp.Header)
	}
}

func TestMatchNamesTheRoutePattern(t *testing.T) {
	r := router()
	for _, c := range []struct{ method, target, want string }{
		{"GET", "/api/users/7", "GET /api/users/{isu}"},
		{"HEAD", "/api/users/7", "GET /api/users/{isu}"},
		{"POST", "/api/notes", "POST /api/notes"},
		{"GET", "/api/notes", ""},
		{"GET", "/api/nope", ""},
		{"GET", "/api/users/7/", ""},
		{"GET", "/api/users/../users/7", ""},
	} {
		req := httptest.NewRequest(c.method, "/", nil)
		req.URL.Path = c.target
		if got := r.Match(req); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.method, c.target, got, c.want)
		}
	}
}

func TestMatchTakesThePreflightMethod(t *testing.T) {
	r := router()
	preflight := func(origin, method string) *http.Request {
		req := httptest.NewRequest(http.MethodOptions, "/api/users/7", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if method != "" {
			req.Header.Set("Access-Control-Request-Method", method)
		}
		return req
	}
	for _, c := range []struct {
		origin, method, want string
	}{
		{"https://example.invalid", "GET", "GET /api/users/{isu}"},
		{"https://example.invalid", "DELETE", ""},
		{"", "GET", ""},
		{"https://example.invalid", "", ""},
	} {
		if got := r.Match(preflight(c.origin, c.method)); got != c.want {
			t.Errorf("Origin %q, method %q: %q, want %q", c.origin, c.method, got, c.want)
		}
	}
}

func TestRegistrationRejectsWhatSpringWouldNotRoute(t *testing.T) {
	for _, pattern := range []string{"/api/x", "GET api/x", "GET /api/x/", "GET /api/{rest...}", "GET /api/{$}", " /api/x", "GET /api/x y"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%q registered", pattern)
				}
			}()
			httpx.NewRouter(nil).Handle(pattern, func(http.ResponseWriter, *http.Request) error { return nil })
		}()
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("a duplicate route registered")
			}
		}()
		r := httpx.NewRouter(nil)
		r.Handle("GET /api/x", func(http.ResponseWriter, *http.Request) error { return nil })
		r.Handle("GET /api/x", func(http.ResponseWriter, *http.Request) error { return nil })
	}()
}

func TestOverlappingRoutesGoToTheMoreSpecificOne(t *testing.T) {
	r := httpx.NewRouter(nil)
	for _, pattern := range []string{"GET /api/lessons/user/{isu}", "GET /api/lessons/{pairId}/friends", "POST /api/lessons/user/friends"} {
		r.Handle(pattern, func(w http.ResponseWriter, req *http.Request) error { return httpx.OK(w, pattern) })
	}
	for _, c := range []struct{ method, target, want string }{
		{"GET", "/api/lessons/user/7", "GET /api/lessons/user/{isu}"},
		{"GET", "/api/lessons/7/friends", "GET /api/lessons/{pairId}/friends"},
		// Both match; Spring takes the longer of two patterns with one variable each.
		{"GET", "/api/lessons/user/friends", "GET /api/lessons/{pairId}/friends"},
		{"HEAD", "/api/lessons/user/friends", "GET /api/lessons/{pairId}/friends"},
		{"POST", "/api/lessons/user/friends", "POST /api/lessons/user/friends"},
		{"POST", "/api/lessons/user/7", ""},
	} {
		req := httptest.NewRequest(c.method, "/", nil)
		req.URL.Path = c.target
		if got := r.Match(req); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.method, c.target, got, c.want)
		}
	}
	expect(t, "served by its route", call(r, "GET", "/api/lessons/7/friends", "", ""), 200,
		`{"success":true,"data":"GET /api/lessons/{pairId}/friends","error":null}`)
	rec := call(r, "OPTIONS", "/api/lessons/user/friends", "", "")
	if rec.Header().Get("Allow") != "GET,HEAD,POST,OPTIONS" {
		t.Errorf("Allow %q", rec.Header().Get("Allow"))
	}
	rec = call(r, "DELETE", "/api/lessons/user/7", "", "")
	if rec.Code != 405 || rec.Header().Get("Allow") != "GET,HEAD,OPTIONS" {
		t.Errorf("405: %d Allow %q", rec.Code, rec.Header().Get("Allow"))
	}
}

func TestPathAndQueryReaders(t *testing.T) {
	r := httpx.NewRouter(nil)
	type platform string
	r.Handle("GET /api/q/{long}/{id}", func(w http.ResponseWriter, req *http.Request) error {
		long, err := httpx.PathInt64(req, "long")
		if err != nil {
			return err
		}
		id, err := httpx.PathUUID(req, "id")
		if err != nil {
			return err
		}
		name, err := httpx.RequiredQuery(req, "name")
		if err != nil {
			return err
		}
		limit, err := httpx.QueryInt(req, "limit")
		if err != nil {
			return err
		}
		after, err := httpx.QueryInt64(req, "after")
		if err != nil {
			return err
		}
		day, err := httpx.QueryDate(req, "day")
		if err != nil {
			return err
		}
		p, err := httpx.QueryEnum[platform](req, "platform", []string{"ANDROID", "IOS"})
		if err != nil {
			return err
		}
		var dayText *string
		if day != nil {
			s := day.String()
			dayText = &s
		}
		return httpx.OK(w, map[string]any{
			"long": long, "id": id.String(), "name": name, "limit": limit, "after": after, "day": dayText,
			"platform": p, "tag": httpx.Query(req, "tag"),
		})
	})
	const id = "00000000-0000-4000-8000-000000970001"
	base := "/api/q/9000000000/" + id
	expect(t, "all absent", call(r, "GET", base+"?name=", "", ""), 200,
		`{"success":true,"data":{"after":null,"day":null,"id":"`+id+`","limit":null,"long":9000000000,"name":"","platform":null,"tag":null},"error":null}`)
	expect(t, "all present, first value wins", call(r, "GET", base+"?name=a&name=b&limit=5&after=-7&day=2026-10-05&platform=IOS&tag=x&tag=y", "", ""), 200,
		`{"success":true,"data":{"after":-7,"day":"2026-10-05","id":"`+id+`","limit":5,"long":9000000000,"name":"a","platform":"IOS","tag":"x"},"error":null}`)
	expect(t, "empty optionals are absent", call(r, "GET", base+"?name=n&limit=&after=&day=&platform=", "", ""), 200,
		`{"success":true,"data":{"after":null,"day":null,"id":"`+id+`","limit":null,"long":9000000000,"name":"n","platform":null,"tag":null},"error":null}`)
	expect(t, "required query missing", call(r, "GET", base, "", ""), 400, notHandled)
	expect(t, "bad Long path", call(r, "GET", "/api/q/x/"+id+"?name=n", "", ""), 400, badParam)
	expect(t, "Long path overflow", call(r, "GET", "/api/q/9223372036854775808/"+id+"?name=n", "", ""), 400, badParam)
	expect(t, "bad UUID path", call(r, "GET", "/api/q/1/not-a-uuid?name=n", "", ""), 400, badParam)
	expect(t, "UUID path in upper case", call(r, "GET", "/api/q/9000000000/"+strings.ToUpper(id)+"?name=", "", ""), 200,
		`{"success":true,"data":{"after":null,"day":null,"id":"`+id+`","limit":null,"long":9000000000,"name":"","platform":null,"tag":null},"error":null}`)
	for _, lenient := range []string{"1-2-3-4-5", strings.ReplaceAll(id, "-", ""), "{" + id + "}", "urn:uuid:" + id} {
		expect(t, "UUID path not canonical: "+lenient, call(r, "GET", "/api/q/1/"+lenient+"?name=n", "", ""), 400, badParam)
	}
	expect(t, "Int query overflow", call(r, "GET", base+"?name=n&limit=2147483648", "", ""), 400, badParam)
	expect(t, "bad Int query", call(r, "GET", base+"?name=n&limit=x", "", ""), 400, badParam)
	expect(t, "bad Long query", call(r, "GET", base+"?name=n&after=1.5", "", ""), 400, badParam)
	expect(t, "bad date query", call(r, "GET", base+"?name=n&day=2026-13-01", "", ""), 400, badParam)
	expect(t, "enum is case-sensitive", call(r, "GET", base+"?name=n&platform=ios", "", ""), 400, badParam)
	expect(t, "unknown enum", call(r, "GET", base+"?name=n&platform=XYZ", "", ""), 400, badParam)
}

func TestReadJSONWithoutABody(t *testing.T) {
	req := httptest.NewRequest("POST", "/api/notes", nil)
	req.Body = nil
	req.Header.Set("Content-Type", "application/json")
	var n note
	if err := httpx.ReadJSON(req, &n); apierr.From(err).Message != "Invalid request body" {
		t.Errorf("nil body: %v", err)
	}
	get := httptest.NewRequest("GET", "/api/notes", strings.NewReader(`{"text":"a"}`))
	get.Header.Set("Content-Type", "text/plain")
	if err := httpx.ReadJSON(get, &n); apierr.From(err).Status != 415 {
		t.Errorf("GET with another content type: %v", err)
	}
	broken := httptest.NewRequest("POST", "/api/notes", iotest.ErrReader(errors.New("reset")))
	broken.Header.Set("Content-Type", "application/json")
	if err := httpx.ReadJSON(broken, &n); apierr.From(err).Message != "Invalid request body" {
		t.Errorf("unreadable body: %v", err)
	}
}

func TestReadJSONTakesOnlyCanonicalUUIDs(t *testing.T) {
	read := func(body string) error {
		req := httptest.NewRequest("POST", "/api/items", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		var v struct {
			ID uuid.UUID `json:"id"`
		}
		return httpx.ReadJSON(req, &v)
	}
	if err := read(`{"id":"123E4567-e89b-12d3-a456-426614174000"}`); err != nil {
		t.Errorf("canonical: %v", err)
	}
	for _, bad := range []string{
		"123e4567e89b12d3a456426614174000",
		"{123e4567-e89b-12d3-a456-426614174000}",
		"urn:uuid:123e4567-e89b-12d3-a456-426614174000",
	} {
		e := apierr.From(read(`{"id":"` + bad + `"}`))
		if e.Status != 400 || e.Message != "Invalid request body" || e.Code != "invalid_request" {
			t.Errorf("%s: %d %s %s", bad, e.Status, e.Code, e.Message)
		}
	}
}

func TestPanicOutsideAHandlerIsCountedAs500(t *testing.T) {
	obs := &observer{}
	r := router()
	boom := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("middleware bug") })
	}
	h := httpx.Chain(r, httpx.Count(obs, r.Match, nil), httpx.SecurityHeaders(), boom)
	rec := call(h, "GET", "/api/users/7", "", "")
	expect(t, "panic in a middleware", rec, 500, internal)
	if ct := rec.Header().Get("Content-Type"); ct != "application/json;charset=UTF-8" {
		t.Errorf("content type %q", ct)
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Error("the 500 lacks the security headers")
	}
	if len(obs.seen) != 1 || obs.seen[0] != (observed{"GET", "GET /api/users/{isu}", 500}) {
		t.Errorf("observed %+v", obs.seen)
	}

	// Outside /api/ nothing is counted, but the panic is still answered.
	expect(t, "panic outside /api", call(h, "GET", "/elsewhere", "", ""), 500, internal)
	if len(obs.seen) != 1 {
		t.Errorf("observed %+v", obs.seen)
	}
	// Without an observer too.
	expect(t, "no observer", call(httpx.Chain(r, httpx.Count(nil, r.Match, nil), boom), "GET", "/api/users/7", "", ""), 500, internal)

	// A panic after the answer started keeps the answer and counts 500.
	late := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_ = httpx.OK(w, "sent")
			panic("after the answer")
		})
	}
	rec = call(httpx.Chain(r, httpx.Count(obs, r.Match, nil), late), "GET", "/api/users/7", "", "")
	expect(t, "panic after the answer", rec, 200, `{"success":true,"data":"sent","error":null}`)
	if last := obs.seen[len(obs.seen)-1]; last.status != 500 {
		t.Errorf("observed %+v", last)
	}

	// http.ErrAbortHandler is passed on: net/http aborts the connection silently.
	abort := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	}
	func() {
		defer func() {
			if p := recover(); p != http.ErrAbortHandler {
				t.Errorf("recovered %v", p)
			}
		}()
		call(httpx.Chain(r, httpx.Count(obs, r.Match, nil), abort), "GET", "/api/users/7", "", "")
	}()
}

func TestStateStartsOnTheFirstByteOrFlush(t *testing.T) {
	var order []string
	h := httpx.Chain(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s := httpx.StateOf(w)
		if s == nil || s.Wrote() || s.Status() != 200 {
			t.Fatalf("state before the answer: %+v", s)
		}
		if httpx.Track(w) != s {
			t.Error("Track wraps twice")
		}
		w.WriteHeader(http.StatusEarlyHints) // informational: the answer has not started
		if s.Wrote() {
			t.Error("103 started the answer")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush: %v", err)
		}
		order = append(order, "flushed")
		if !s.Wrote() || s.Status() != 200 {
			t.Error("flush did not start the answer")
		}
		w.WriteHeader(http.StatusTeapot) // too late: ignored
		if s.Status() != 200 {
			t.Errorf("status changed to %d", s.Status())
		}
	}), httpx.SecurityHeaders(), func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpx.Track(w).BeforeWrite(func(http.Header) { order = append(order, "hook") })
			next.ServeHTTP(w, r)
		})
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/client/events", nil))
	if strings.Join(order, ",") != "hook,flushed" {
		t.Errorf("order %v", order)
	}
	if !rec.Flushed || rec.Header().Get("X-Frame-Options") != "DENY" || rec.Header().Get("Cache-Control") == "" {
		t.Errorf("flushed=%t headers %v", rec.Flushed, rec.Header())
	}
	if httpx.StateOf(httptest.NewRecorder()) != nil {
		t.Error("a plain writer has a state")
	}

	// An error after a flush cannot change the answer either.
	r := httpx.NewRouter(nil)
	r.Handle("GET /api/stream", func(w http.ResponseWriter, _ *http.Request) error {
		w.Header().Set("Content-Type", "text/event-stream")
		_ = http.NewResponseController(w).Flush()
		return errors.New("stream broke")
	})
	rec = call(httpx.Chain(r, httpx.SecurityHeaders()), "GET", "/api/stream", "", "")
	if rec.Code != 200 || rec.Body.Len() != 0 {
		t.Errorf("late error after a flush: %d %q", rec.Code, rec.Body.String())
	}
}

type untimedObserver struct {
	observer
	untimed []observed
}

func (o *untimedObserver) ObserveUntimed(method, pattern string, status int) {
	o.untimed = append(o.untimed, observed{method, pattern, status})
}

func TestCountLeavesUntimedAnswersUntimed(t *testing.T) {
	r := router()
	obs := &untimedObserver{}
	untimed := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Query().Get("untimed") == "1" {
				httpx.Untimed(req)
			}
			next.ServeHTTP(w, req)
		})
	}
	h := httpx.Chain(r, httpx.Count(obs, r.Match, nil), untimed)
	call(h, "GET", "/api/users/7?untimed=1", "", "")
	call(h, "GET", "/api/users/7", "", "")
	if len(obs.untimed) != 1 || len(obs.seen) != 1 {
		t.Fatalf("untimed %v, timed %v", obs.untimed, obs.seen)
	}
	// Untimed outside Count does nothing.
	httpx.Untimed(httptest.NewRequest("GET", "/api/users/7", nil))
}
