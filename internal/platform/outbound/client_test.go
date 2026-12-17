package outbound

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

type reply struct {
	status   int
	body     string
	location string
	delay    time.Duration
	cookie   string
}

// upstream is an httptest server that records the request targets and answers by route.
type upstream struct {
	*httptest.Server
	mu      sync.Mutex
	seen    []string
	agents  []string
	cookies []string
	route   func(target string) reply
}

func newUpstream(t *testing.T, tls bool) *upstream {
	t.Helper()
	u := &upstream{route: func(string) reply { return reply{status: 200} }}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := r.URL.RequestURI()
		u.mu.Lock()
		u.seen = append(u.seen, target)
		u.agents = append(u.agents, r.Header.Get("User-Agent"))
		u.cookies = append(u.cookies, r.Header.Get("Cookie"))
		route := u.route
		u.mu.Unlock()
		answer := route(target)
		if answer.delay > 0 {
			select {
			case <-time.After(answer.delay):
			case <-r.Context().Done():
				return
			}
		}
		if answer.location != "" {
			w.Header().Set("Location", answer.location)
		}
		if answer.cookie != "" {
			w.Header().Add("Set-Cookie", answer.cookie)
		}
		w.WriteHeader(answer.status)
		_, _ = io.WriteString(w, answer.body)
	})
	if tls {
		u.Server = httptest.NewTLSServer(handler)
	} else {
		u.Server = httptest.NewServer(handler)
	}
	t.Cleanup(u.Close)
	return u
}

func (u *upstream) setRoute(route func(string) reply) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.route = route
}

func (u *upstream) takeSeen() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	seen := u.seen
	u.seen = nil
	return seen
}

type opt func(*Options)

func client(redirects RedirectPolicy, opts ...opt) *Client {
	o := Options{ConnectTimeout: 2 * time.Second, Timeout: 5 * time.Second, MaxBody: 1024, Redirects: redirects}
	for _, apply := range opts {
		apply(&o)
	}
	return New(o)
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func get(t *testing.T, raw string) Request { return Request{URL: mustURL(t, raw)} }

func asFailure(t *testing.T, err error) *Failure {
	t.Helper()
	var f *Failure
	if !errors.As(err, &f) {
		t.Fatalf("error = %v (%T), want a *Failure", err, err)
	}
	return f
}

func TestASlowAnswerAndAClosedPortAreNetworkFailures(t *testing.T) {
	up := newUpstream(t, false)
	up.setRoute(func(string) reply { return reply{status: 200, body: "late", delay: time.Second} })

	_, err := client(RedirectNever, func(o *Options) { o.Timeout = 200 * time.Millisecond }).Send(context.Background(), get(t, up.URL+"/slow"))

	slow := asFailure(t, err)
	if slow.Kind != Network || !slow.Timeout() {
		t.Errorf("failure = %+v, want a NETWORK timeout", slow)
	}
	if want := "NETWORK GET " + up.URL + "/slow timeout"; slow.Error() != want {
		t.Errorf("message = %q, want %q", slow.Error(), want)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Error("a timeout unwraps to context.DeadlineExceeded")
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	_, err = client(RedirectNever).Send(context.Background(), get(t, "http://127.0.0.1:"+strconv.Itoa(closedPort)+"/closed"))
	closed := asFailure(t, err)
	if want := "NETWORK GET http://127.0.0.1:" + strconv.Itoa(closedPort) + "/closed connect"; closed.Error() != want {
		t.Errorf("message = %q, want %q", closed.Error(), want)
	}
	if errors.Unwrap(closed) != nil {
		t.Errorf("a connection failure wraps nothing, got %v", errors.Unwrap(closed))
	}
}

func TestACancelledCallerIsANetworkFailureThatUnwrapsToItsContextError(t *testing.T) {
	up := newUpstream(t, false)
	up.setRoute(func(string) reply { return reply{status: 200, delay: 5 * time.Second} })
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)

	_, err := client(RedirectNever).Send(ctx, get(t, up.URL+"/wait"))

	f := asFailure(t, err)
	if f.Kind != Network || f.Cause != CauseInterrupted || f.Timeout() || !errors.Is(err, context.Canceled) {
		t.Errorf("failure = %+v (%v), want NETWORK canceled unwrapping to context.Canceled", f, err)
	}
}

func TestTheCauseOfANetworkFailureIsNamed(t *testing.T) {
	timeout := &net.OpError{Op: "dial", Net: "tcp", Err: timeoutError{}}
	cases := []struct {
		err  error
		want string
	}{
		{timeout, CauseConnectTimeout},
		{&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, CauseConnect},
		{&net.DNSError{Err: "no such host", Name: "example.test"}, CauseConnect},
		{fmt.Errorf("read: %w", context.DeadlineExceeded), CauseTimeout},
		{&net.OpError{Op: "read", Net: "tcp", Err: timeoutError{}}, CauseTimeout},
		{io.ErrUnexpectedEOF, CauseIO},
	}
	for _, c := range cases {
		if got := causeOf(context.Background(), c.err); got != c.want {
			t.Errorf("causeOf(%v) = %s, want %s", c.err, got, c.want)
		}
	}
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func TestBodiesUpToTheLimitAreReadLongerOnesAreTooLargeAndUnwantedOnesAreNotRead(t *testing.T) {
	up := newUpstream(t, false)
	up.setRoute(func(target string) reply {
		if target == "/exact" {
			return reply{status: 200, body: strings.Repeat("x", 16)}
		}
		return reply{status: 500, body: strings.Repeat("x", 17)}
	})
	small := client(RedirectNever, func(o *Options) { o.MaxBody = 16 })
	ctx := context.Background()

	exact, err := small.Send(ctx, get(t, up.URL+"/exact"))
	if err != nil || exact.BodyState != BodyRead || string(exact.Body) != strings.Repeat("x", 16) {
		t.Fatalf("exact = %v, %v", exact, err)
	}
	tooLarge, err := small.Send(ctx, get(t, up.URL+"/long"))
	if err != nil || tooLarge.Status != 500 || tooLarge.BodyState != BodyTooLarge || tooLarge.Body != nil {
		t.Fatalf("too large = %v, %v", tooLarge, err)
	}

	var statuses []int
	request := get(t, up.URL+"/long")
	request.ReadBody = func(status int) bool {
		statuses = append(statuses, status)
		return status == 200
	}
	unread, err := client(RedirectNever).Send(ctx, request)
	if err != nil || unread.BodyState != BodyNotRead || unread.Body != nil {
		t.Fatalf("unread = %v, %v", unread, err)
	}
	if !reflect.DeepEqual([]int{500}, statuses) {
		t.Errorf("ReadBody saw %v, want [500]", statuses)
	}
}

func TestRedirectsAreReturnedFollowedNormallyOrFollowedUpToTheManualLimit(t *testing.T) {
	up := newUpstream(t, false)
	up.setRoute(func(target string) reply {
		switch target {
		case "/start":
			return reply{status: 302, location: "next?step=2"}
		case "/next?step=2":
			return reply{status: 303, location: up.URL + "/done"}
		case "/done":
			return reply{status: 200, body: "done"}
		case "/nowhere":
			return reply{status: 302}
		case "/elsewhere":
			return reply{status: 302, location: "ftp://example.test/file"}
		}
		return reply{status: 307, location: "/loop?n=" + strconv.Itoa(len(target))}
	})
	ctx := context.Background()

	returned, err := client(RedirectNever).Send(ctx, get(t, up.URL+"/start"))
	if err != nil || returned.Status != 302 || returned.Header.Get("Location") != "next?step=2" {
		t.Fatalf("returned = %v, %v", returned, err)
	}
	if seen := up.takeSeen(); !reflect.DeepEqual([]string{"/start"}, seen) {
		t.Errorf("seen = %v", seen)
	}

	for _, policy := range []RedirectPolicy{RedirectNormal, RedirectManual(2)} {
		followed, err := client(policy).Send(ctx, get(t, up.URL+"/start"))
		if err != nil || followed.Status != 200 || string(followed.Body) != "done" {
			t.Fatalf("%v: followed = %v, %v", policy, followed, err)
		}
		if followed.URL.String() != up.URL+"/done" {
			t.Errorf("%v: final URL = %s", policy, followed.URL)
		}
		if seen := up.takeSeen(); !reflect.DeepEqual([]string{"/start", "/next?step=2", "/done"}, seen) {
			t.Errorf("%v: seen = %v", policy, seen)
		}
	}

	_, err = client(RedirectManual(3)).Send(ctx, get(t, up.URL+"/loop"))
	if f := asFailure(t, err); f.Kind != TooManyRedirects || f.Error() != "TOO_MANY_REDIRECTS GET "+up.URL+"/loop?<redacted>" {
		t.Errorf("loop = %v", f)
	}
	if seen := up.takeSeen(); len(seen) != 4 {
		t.Errorf("seen %v, want the first request and three redirects", seen)
	}

	for _, path := range []string{"/nowhere", "/elsewhere"} {
		_, err = client(RedirectManual(3)).Send(ctx, get(t, up.URL+path))
		if f := asFailure(t, err); f.Kind != BadRedirect || f.Error() != "BAD_REDIRECT GET "+up.URL+path {
			t.Errorf("%s = %v", path, f)
		}
	}

	up.takeSeen()
	_, err = client(RedirectManual(3)).Send(ctx, Request{URL: mustURL(t, up.URL+"/start"), Method: "POST", Body: []byte{1}})
	if !errors.Is(err, ErrManualRedirectMethod) {
		t.Errorf("a manual POST = %v, want ErrManualRedirectMethod", err)
	}
	if seen := up.takeSeen(); len(seen) != 0 {
		t.Errorf("a refused request reached the server: %v", seen)
	}
}

func TestNormalRedirectsFollowTheLimit(t *testing.T) {
	up := newUpstream(t, false)
	up.setRoute(func(target string) reply {
		if len(target) < len("/r")+NormalRedirectLimit-1 {
			return reply{status: 302, location: target + "x"}
		}
		return reply{status: 200, body: "end"}
	})
	resp, err := client(RedirectNormal).Send(context.Background(), get(t, up.URL+"/r"))
	if err != nil || resp.Status != 200 || string(resp.Body) != "end" {
		t.Fatalf("a chain of %d requests = %v, %v, want the 200", NormalRedirectLimit, resp, err)
	}
	if seen := up.takeSeen(); len(seen) != NormalRedirectLimit {
		t.Errorf("seen %v, want %d requests", seen, NormalRedirectLimit)
	}
}

func TestNormalRedirectsNeverGoFromHTTPSToHTTPAndStopAtTheLimit(t *testing.T) {
	plain := newUpstream(t, false)
	secure := newUpstream(t, true)
	secure.setRoute(func(string) reply { return reply{status: 302, location: plain.URL + "/insecure"} })
	transport := secure.Client().Transport

	down, err := client(RedirectNormal, func(o *Options) { o.Transport = transport }).Send(context.Background(), get(t, secure.URL+"/secure"))
	if err != nil || down.Status != 302 {
		t.Fatalf("https to http = %v, %v, want the 302 itself", down, err)
	}
	if seen := plain.takeSeen(); len(seen) != 0 {
		t.Errorf("the http server was called: %v", seen)
	}

	plain.setRoute(func(target string) reply { return reply{status: 302, location: target + "x"} })
	endless, err := client(RedirectNormal).Send(context.Background(), get(t, plain.URL+"/r"))
	var f *Failure
	if !errors.As(err, &f) || f.Kind != TooManyRedirects || f.Cause != "" {
		t.Fatalf("endless = %v, %v, want a TOO_MANY_REDIRECTS failure", endless, err)
	}
	if want := "TOO_MANY_REDIRECTS GET " + plain.URL + "/r"; f.Error() != want {
		t.Errorf("text = %q, want %q", f.Error(), want)
	}
	if seen := plain.takeSeen(); len(seen) != NormalRedirectLimit {
		t.Errorf("seen %v, want %d requests", seen, NormalRedirectLimit)
	}
}

func TestManualRedirectsKeepTheHeadersAndTheCookieJar(t *testing.T) {
	up := newUpstream(t, false)
	up.setRoute(func(target string) reply {
		if target == "/login" {
			return reply{status: 302, location: "/page", cookie: "SESSION=s1; Path=/"}
		}
		return reply{status: 200, body: "page"}
	})
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	c := client(RedirectManual(10), func(o *Options) { o.Jar = jar; o.UserAgent = "Browser/1" })

	resp, err := c.Send(context.Background(), Request{URL: mustURL(t, up.URL+"/login"), Header: http.Header{"Accept": {"text/html"}}})
	if err != nil || string(resp.Body) != "page" {
		t.Fatalf("resp = %v, %v", resp, err)
	}
	up.mu.Lock()
	defer up.mu.Unlock()
	if !reflect.DeepEqual([]string{"", "SESSION=s1"}, up.cookies) {
		t.Errorf("cookies = %q", up.cookies)
	}
	if !reflect.DeepEqual([]string{"Browser/1", "Browser/1"}, up.agents) {
		t.Errorf("user agents = %q", up.agents)
	}
}

func TestTheUserAgentOfTheRequestWinsOverTheDefault(t *testing.T) {
	up := newUpstream(t, false)
	c := client(RedirectNever, func(o *Options) { o.UserAgent = "Default/1" })
	_, err := c.Send(context.Background(), Request{URL: mustURL(t, up.URL+"/"), Header: http.Header{"User-Agent": {"Own/2"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Send(context.Background(), get(t, up.URL+"/")); err != nil {
		t.Fatal(err)
	}
	up.mu.Lock()
	defer up.mu.Unlock()
	if !reflect.DeepEqual([]string{"Own/2", "Default/1"}, up.agents) {
		t.Errorf("user agents = %q", up.agents)
	}
}

func TestTextFormsCarryNeitherQueryStringsNorHeaderValuesNorBodies(t *testing.T) {
	const secret = "synthetic-secret-value"
	up := newUpstream(t, false)
	up.setRoute(func(string) reply { return reply{status: 200, body: secret, delay: time.Second} })
	port := up.Listener.Addr().(*net.TCPAddr).Port
	request := Request{
		URL:    mustURL(t, up.URL+"/pls/apex/f?p=2143:1:"+secret),
		Method: "POST",
		Header: http.Header{"X-Goog-Api-Key": {secret}, "Cookie": {"KEYCLOAK_IDENTITY=" + secret}},
		Body:   []byte(secret),
	}
	_, failed := client(RedirectNever, func(o *Options) { o.Timeout = 200 * time.Millisecond }).Send(context.Background(), request)
	if failed == nil {
		t.Fatal("the slow request did not fail")
	}

	up.setRoute(func(string) reply { return reply{status: 200, body: secret} })
	response, err := client(RedirectNever).Send(context.Background(),
		Request{URL: mustURL(t, up.URL+"/page?session="+secret), Header: http.Header{"Cookie": {secret}}})
	if err != nil {
		t.Fatal(err)
	}
	_, refused := client(RedirectNever).Send(context.Background(), Request{URL: mustURL(t, "http://"+secret+"@127.0.0.1:1/x?"+secret), Method: "bad method"})

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	logger.Info("outbound", "request", request, "response", response, "error", failed)

	texts := []string{
		failed.Error(), fmt.Sprintf("%v", failed), fmt.Sprintf("%+v", failed), fmt.Sprintf("%#v", failed),
		request.String(), fmt.Sprintf("%v", request), fmt.Sprintf("%+v", request), fmt.Sprintf("%#v", request),
		response.String(), fmt.Sprintf("%+v", response), fmt.Sprintf("%#v", response),
		refused.Error(), logs.String(),
	}
	for _, text := range texts {
		if strings.Contains(text, secret) {
			t.Errorf("a text form carries the secret: %s", text)
		}
	}
	if want := "OutboundRequest(POST http://127.0.0.1:" + strconv.Itoa(port) + "/pls/apex/f?<redacted>, headers=[Cookie, X-Goog-Api-Key], body=22 bytes)"; request.String() != want {
		t.Errorf("request = %s, want %s", request, want)
	}
	if want := "OutboundResponse(200 http://127.0.0.1:" + strconv.Itoa(port) + "/page?<redacted>, headers=[Content-Length, Content-Type, Date], body=Bytes(22))"; response.String() != want {
		t.Errorf("response = %s, want %s", response, want)
	}
	if want := "NETWORK POST http://127.0.0.1:" + strconv.Itoa(port) + "/pls/apex/f?<redacted> timeout"; failed.Error() != want {
		t.Errorf("failure = %s, want %s", failed, want)
	}
}

func TestTheTargetKeepsSchemeHostPortAndPathOnly(t *testing.T) {
	const secret = "synthetic-secret-value"
	cases := map[string]string{
		"https://user:" + secret + "@example.test:8443/a#" + secret: "https://example.test:8443/a",
		"https://example.test/plain":                                "https://example.test/plain",
		"https://example.test/q?":                                   "https://example.test/q?<redacted>",
		"https://example.test/p%20q?" + secret + "=1":               "https://example.test/p%20q?<redacted>",
		"http://[::1]:8080/v6":                                      "http://[::1]:8080/v6",
		"mailto:" + secret:                                          "mailto://<redacted>",
	}
	for raw, want := range cases {
		if got := Target(mustURL(t, raw)); got != want {
			t.Errorf("Target(%q) = %q, want %q", raw, got, want)
		}
	}
	if got := Target(nil); got != Redacted {
		t.Errorf("Target(nil) = %q", got)
	}
}

func TestALocationIsTrimmedAndResolvedAgainstTheCurrentURL(t *testing.T) {
	base := mustURL(t, "https://isu.example.test/pls/apex/f?p=1")
	cases := map[string]string{
		" next?p=2\r\n":               "https://isu.example.test/pls/apex/next?p=2",
		"/root":                       "https://isu.example.test/root",
		"http://other.example.test/x": "http://other.example.test/x",
	}
	for location, want := range cases {
		if got, ok := Resolve(base, location); !ok || got.String() != want {
			t.Errorf("Resolve(%q) = %v, %v, want %s", location, got, ok, want)
		}
	}
	for _, bad := range []string{"", "  ", "ftp://example.test/x", "http://%zz/"} {
		if got, ok := Resolve(base, bad); ok {
			t.Errorf("Resolve(%q) = %v, want none", bad, got)
		}
	}
}

func TestNoRequestLeavesInsideADatabaseTransaction(t *testing.T) {
	up := newUpstream(t, false)
	database := pgtest.New(t)
	c := client(RedirectNever)

	err := database.InTx(context.Background(), func(ctx context.Context) error {
		if _, err := c.Send(ctx, get(t, up.URL+"/inside")); !errors.Is(err, ErrInTransaction) {
			t.Errorf("Send inside a transaction = %v, want ErrInTransaction", err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, up.URL+"/inside", nil)
		if err != nil {
			return err
		}
		if _, err := c.Doer().Do(req); !errors.Is(err, ErrInTransaction) {
			t.Errorf("Doer inside a transaction = %v, want ErrInTransaction", err)
		}
		// Leaving the transaction for the call is explicit.
		if _, err := c.Send(db.NoTx(ctx), get(t, up.URL+"/outside")); err != nil {
			t.Errorf("Send with NoTx = %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen := up.takeSeen(); !reflect.DeepEqual([]string{"/outside"}, seen) {
		t.Errorf("seen = %v, want only the request outside the transaction", seen)
	}
}

func TestTheDoerGivesABoundedReadResponse(t *testing.T) {
	up := newUpstream(t, false)
	up.setRoute(func(target string) reply {
		if target == "/large" {
			return reply{status: 200, body: strings.Repeat("k", 33)}
		}
		return reply{status: 200, body: `{"keys":[]}`}
	})
	doer := client(RedirectNever, func(o *Options) { o.MaxBody = 32 }).Doer()

	req, err := http.NewRequest(http.MethodGet, up.URL+"/jwks", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := doer.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != `{"keys":[]}` || resp.Request != req {
		t.Errorf("resp = %d %q", resp.StatusCode, body)
	}

	large, err := http.NewRequest(http.MethodGet, up.URL+"/large", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = doer.Do(large)
	if f := asFailure(t, err); f.Kind != TooLarge || f.Error() != "TOO_LARGE GET "+up.URL+"/large" {
		t.Errorf("large = %v", f)
	}
}

func TestOptionsAreChecked(t *testing.T) {
	valid := Options{ConnectTimeout: time.Second, Timeout: time.Second, MaxBody: 1}
	for name, change := range map[string]func(*Options){
		"connect timeout": func(o *Options) { o.ConnectTimeout = 0 },
		"timeout":         func(o *Options) { o.Timeout = -time.Second },
		"body limit":      func(o *Options) { o.MaxBody = 0 },
	} {
		o := valid
		change(&o)
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: New did not panic", name)
				}
			}()
			New(o)
		}()
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("RedirectManual(-1) did not panic")
			}
		}()
		RedirectManual(-1)
	}()
	if New(valid) == nil {
		t.Error("valid options")
	}
}
