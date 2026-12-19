package isu

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

type reply struct {
	status    int
	body      string
	location  string
	setCookie string
	delay     time.Duration
}

type seenRequest struct {
	target, cookie, userAgent, accept string
	at                                time.Time
}

// fakeISU answers like ISU and Keycloak on one host: APEX under /pls/apex/, the realm under /auth/realms/itmo/.
type fakeISU struct {
	t      *testing.T
	server *httptest.Server
	base   string

	mu    sync.Mutex
	route func(target string) reply
	seen  []seenRequest
}

func newFakeISU(t *testing.T) *fakeISU {
	f := &fakeISU{t: t, route: func(string) reply { return reply{status: 404} }}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := r.URL.RequestURI()
		f.mu.Lock()
		f.seen = append(f.seen, seenRequest{target, r.Header.Get("Cookie"), r.Header.Get("User-Agent"), r.Header.Get("Accept"), time.Now()})
		route := f.route
		f.mu.Unlock()
		rep := route(target)
		if rep.delay > 0 {
			time.Sleep(rep.delay)
		}
		if rep.location != "" {
			w.Header().Set("Location", rep.location)
		}
		if rep.setCookie != "" {
			w.Header().Add("Set-Cookie", rep.setCookie)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(rep.status)
		_, _ = w.Write([]byte(rep.body))
	}))
	t.Cleanup(f.server.Close)
	f.base = f.server.URL
	return f
}

func (f *fakeISU) setRoute(route func(string) reply) {
	f.mu.Lock()
	f.route = route
	f.mu.Unlock()
}

func (f *fakeISU) requests() []seenRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.seen)
}

func (f *fakeISU) clear() {
	f.mu.Lock()
	f.seen = nil
	f.mu.Unlock()
}

var clientNow = time.Date(2026, 9, 29, 9, 0, 0, 0, time.UTC)

func (f *fakeISU) config(delay, timeout time.Duration) config.ISU {
	return config.ISU{
		KeycloakIdentity: "seed-identity-value",
		BaseURL:          f.base,
		IdentityURL:      f.base + "/auth/realms/itmo/",
		RequestDelay:     delay,
		ConnectTimeout:   5 * time.Second,
		RequestTimeout:   timeout,
		UserAgent:        "Synthetic Browser/1.0",
	}
}

func (f *fakeISU) client(delay, timeout time.Duration) *HTTPClient {
	c, err := NewHTTPClient(f.config(delay, timeout), testclock.At(clientNow))
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func (f *fakeISU) defaultClient() *HTTPClient { return f.client(0, 5*time.Second) }

// loggedIn logs in with one redirect: f?p=2143:1 -> f?p=2143:1:111.
func (f *fakeISU) loggedIn(c *HTTPClient, pages func(string) reply) *Session {
	f.t.Helper()
	f.setRoute(func(target string) reply {
		switch target {
		case "/pls/apex/f?p=2143:1":
			return reply{status: 302, location: "f?p=2143:1:111"}
		case "/pls/apex/f?p=2143:1:111":
			return reply{status: 200, body: "<html><body>ISU</body></html>", setCookie: "ISU_AP_COOKIE=synthetic; Path=/"}
		}
		return pages(target)
	})
	s, err := c.Login(context.Background(), "seed-identity-value")
	if err != nil {
		f.t.Fatalf("login: %v", err)
	}
	f.clear()
	return s
}

func failureOf(t *testing.T, err error) *Failure {
	t.Helper()
	var f *Failure
	if !errors.As(err, &f) {
		t.Fatalf("want an ISU failure, got %v", err)
	}
	return f
}

var day = jsonx.LocalDate{Year: 2026, Month: 9, Day: 29}

func TestLoginFollowsRedirectsThroughKeycloak(t *testing.T) {
	f := newFakeISU(t)
	f.setRoute(func(target string) reply {
		switch target {
		case "/pls/apex/f?p=2143:1":
			return reply{status: 302, location: f.base + "/auth/realms/itmo/protocol/openid-connect/auth?client_id=isu"}
		case "/auth/realms/itmo/protocol/openid-connect/auth?client_id=isu":
			return reply{status: 302, location: "../../login-actions/restart"}
		case "/auth/realms/itmo/login-actions/restart":
			return reply{status: 302, location: f.base + "/pls/apex/sso?step=3"}
		case "/pls/apex/sso?step=3":
			return reply{status: 303, location: "/auth/realms/itmo/broker?step=4"}
		case "/auth/realms/itmo/broker?step=4":
			return reply{status: 307, location: f.base + "/pls/apex/sso?step=5"}
		case "/pls/apex/sso?step=5":
			return reply{status: 301, location: "sso?step=6"}
		case "/pls/apex/sso?step=6":
			return reply{status: 308, location: "f?p=2143:1:123456789012345"}
		case "/pls/apex/f?p=2143:1:123456789012345":
			return reply{status: 200, body: `<html><body><div id="main">ISU</div></body></html>`}
		}
		return reply{status: 404}
	})

	s, err := f.defaultClient().Login(context.Background(), "seed-identity-value")
	if err != nil {
		t.Fatal(err)
	}
	if s.ID() != "123456789012345" || s.RotatedIdentity != nil || s.RotatedExpiresAt != nil {
		t.Fatalf("session %q rotated %v %v", s.ID(), s.RotatedIdentity, s.RotatedExpiresAt)
	}
	seen := f.requests()
	if len(seen) != 8 {
		t.Fatalf("%d requests, want 8", len(seen))
	}
	if seen[0].cookie != "" {
		t.Fatalf("the identity cookie is sent only to the identity realm, got %q", seen[0].cookie)
	}
	for _, r := range seen {
		if strings.HasPrefix(r.target, "/auth/realms/itmo/") {
			if r.cookie != "KEYCLOAK_IDENTITY=seed-identity-value" {
				t.Fatalf("identity request cookie %q", r.cookie)
			}
			break
		}
	}
	for _, r := range seen {
		if r.userAgent != "Synthetic Browser/1.0" || r.accept != "text/html" {
			t.Fatalf("headers %q %q", r.userAgent, r.accept)
		}
	}
}

func TestRotatedIdentityCookieIsReturnedWithItsLifetime(t *testing.T) {
	f := newFakeISU(t)
	f.setRoute(func(target string) reply {
		switch target {
		case "/pls/apex/f?p=2143:1":
			return reply{status: 302, location: f.base + "/auth/realms/itmo/auth"}
		case "/auth/realms/itmo/auth":
			return reply{status: 302, location: f.base + "/auth/realms/itmo/after",
				setCookie: "KEYCLOAK_IDENTITY=rotated-identity-value; Version=1; Path=/auth/realms/itmo/; Max-Age=7776000; HttpOnly"}
		case "/auth/realms/itmo/after":
			return reply{status: 302, location: f.base + "/pls/apex/f?p=2143:1:777"}
		case "/pls/apex/f?p=2143:1:777":
			return reply{status: 200, body: "<html></html>"}
		}
		return reply{status: 404}
	})

	s, err := f.defaultClient().Login(context.Background(), "seed-identity-value")
	if err != nil {
		t.Fatal(err)
	}
	if s.RotatedIdentity == nil || *s.RotatedIdentity != "rotated-identity-value" {
		t.Fatalf("rotated %v", s.RotatedIdentity)
	}
	if want := clientNow.Add(90 * 24 * time.Hour); s.RotatedExpiresAt == nil || !s.RotatedExpiresAt.Equal(want) {
		t.Fatalf("expires %v, want %v", s.RotatedExpiresAt, want)
	}
	for _, r := range f.requests() {
		if r.target == "/auth/realms/itmo/after" && r.cookie != "KEYCLOAK_IDENTITY=rotated-identity-value" {
			t.Fatalf("the rotated cookie is sent back plain, got %q", r.cookie)
		}
	}
	for _, form := range []string{s.String(), fmt.Sprintf("%v", s), fmt.Sprintf("%#v", s), fmt.Sprintf("%+v", s)} {
		if strings.Contains(form, "rotated-identity-value") || strings.Contains(form, "777") {
			t.Fatalf("a text form shows a secret: %s", form)
		}
	}

	f.clear()
	f.setRoute(func(target string) reply {
		switch target {
		case "/pls/apex/f?p=2143:1":
			return reply{status: 302, location: f.base + "/auth/realms/itmo/auth"}
		case "/auth/realms/itmo/auth":
			return reply{status: 302, location: f.base + "/pls/apex/f?p=2143:1:778",
				setCookie: "KEYCLOAK_IDENTITY=seed-identity-value; Path=/auth/realms/itmo/; Max-Age=7776000"}
		case "/pls/apex/f?p=2143:1:778":
			return reply{status: 200, body: "<html></html>"}
		}
		return reply{status: 404}
	})
	same, err := f.defaultClient().Login(context.Background(), "seed-identity-value")
	if err != nil {
		t.Fatal(err)
	}
	if same.ID() != "778" || same.RotatedIdentity != nil || same.RotatedExpiresAt != nil {
		t.Fatalf("same identity: %q %v %v", same.ID(), same.RotatedIdentity, same.RotatedExpiresAt)
	}
}

func TestKeycloakLoginFormMeansExpired(t *testing.T) {
	f := newFakeISU(t)
	f.setRoute(func(target string) reply {
		if target == "/pls/apex/f?p=2143:1" {
			return reply{status: 302, location: f.base + "/auth/realms/itmo/protocol/openid-connect/auth"}
		}
		return reply{status: 200, body: `<html><form id="kc-form-login" action="#"></form></html>`}
	})
	_, err := f.defaultClient().Login(context.Background(), "seed-identity-value")
	if got := failureOf(t, err).Summary(); got != "EXPIRED login" {
		t.Fatal(got)
	}

	f.setRoute(func(string) reply { return reply{status: 200, body: `<html><form id="kc-form-login"></form></html>`} })
	_, err = f.defaultClient().Login(context.Background(), "seed-identity-value")
	if got := failureOf(t, err).Summary(); got != "EXPIRED login" {
		t.Fatal(got)
	}
}

func TestLoginFailuresHaveBoundedSummaries(t *testing.T) {
	f := newFakeISU(t)
	f.setRoute(func(target string) reply {
		return reply{status: 302, location: "/pls/apex/loop?n=" + strconv.Itoa(len(target))}
	})
	_, err := f.defaultClient().Login(context.Background(), "seed-identity-value")
	if got := failureOf(t, err).Summary(); got != "MAPPING login redirects" {
		t.Fatal(got)
	}
	if n := len(f.requests()); n != 11 {
		t.Fatalf("%d requests, want the initial one and ten redirects", n)
	}

	f.setRoute(func(string) reply { return reply{status: 503, body: "Service unavailable"} })
	_, err = f.defaultClient().Login(context.Background(), "seed-identity-value")
	if failure := failureOf(t, err); failure.Summary() != "HTTP 503 login" || failure.Status != 503 {
		t.Fatal(failure.Summary())
	}

	f.setRoute(func(string) reply { return reply{status: 200, body: "<html></html>", delay: time.Second} })
	_, err = f.client(0, 300*time.Millisecond).Login(context.Background(), "seed-identity-value")
	if got := failureOf(t, err).Summary(); got != "NETWORK login" {
		t.Fatal(got)
	}

	f.setRoute(func(target string) reply {
		if target == "/pls/apex/f?p=2143:1" {
			return reply{status: 200, body: "<html></html>"}
		}
		return reply{status: 404}
	})
	_, err = f.defaultClient().Login(context.Background(), "seed-identity-value")
	if got := failureOf(t, err).Summary(); got != "MAPPING login no-session" {
		t.Fatal(got)
	}
}

func TestMembersWithEncodedAndPlainHeaders(t *testing.T) {
	f := newFakeISU(t)
	c := f.defaultClient()
	s := f.loggedIn(c, func(target string) reply {
		if target == "/pls/apex/f?p=2143:GR:111::NO:RP:GR_TYPE,GR_DATE,ID_POTOK,ID_DISTP:potok,29.09.2026,93724," {
			return reply{status: 200, body: membersPage([]string{"100001", " 100002 ", "100003", "100001"}, true, "")}
		}
		return reply{status: 404}
	})
	got, err := c.Members(context.Background(), s, 93724, day)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(memberIDs(got), []int{100001, 100002, 100003}) {
		t.Fatal(got)
	}
	if got[0].Name != "Студент 1" || got[1].Name != "Студент 2" {
		t.Fatal("a member lost the name from its row")
	}
	if seen := f.requests(); len(seen) != 1 || !strings.Contains(seen[0].cookie, "ISU_AP_COOKIE=synthetic") {
		t.Fatalf("ISU cookies from the login are kept: %+v", seen)
	}

	plain := f.loggedIn(c, func(string) reply { return reply{status: 200, body: membersPage([]string{"100004"}, false, "")} })
	got, err = c.Members(context.Background(), plain, 93724, day)
	if err != nil || !slices.Equal(memberIDs(got), []int{100004}) {
		t.Fatal(got, err)
	}
}

func TestEmptyFlowAndUnreadablePages(t *testing.T) {
	f := newFakeISU(t)
	c := f.defaultClient()
	empty := f.loggedIn(c, func(string) reply {
		return reply{status: 200, body: `<html><body><span class="nodatafound">Нет данных</span></body></html>`}
	})
	got, err := c.Members(context.Background(), empty, 93724, day)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatal(got, err)
	}

	letters := f.loggedIn(c, func(string) reply { return reply{status: 200, body: membersPage([]string{"100001", "abc"}, false, "")} })
	_, err = c.Members(context.Background(), letters, 93724, day)
	if got := failureOf(t, err).Summary(); got != "MAPPING members/93724 bad-isu" {
		t.Fatal(got)
	}

	foreign := f.loggedIn(c, func(string) reply {
		return reply{status: 200, body: `<html><body><table summary="Другая таблица"></table></body></html>`}
	})
	_, err = c.Members(context.Background(), foreign, 93724, day)
	if got := failureOf(t, err).Summary(); got != "MAPPING members/93724 no-report" {
		t.Fatal(got)
	}
	if n := len(f.requests()); n != 2 {
		t.Fatalf("a page without the report is asked once more: %d requests", n)
	}
}

func TestMembersPageWithoutReportIsAskedOnceMore(t *testing.T) {
	f := newFakeISU(t)
	c := f.defaultClient()
	served := 0
	s := f.loggedIn(c, func(string) reply {
		served++
		if served == 1 {
			return reply{status: 200, body: "<html><body>ISU</body></html>"}
		}
		return reply{status: 200, body: membersPage([]string{"100001"}, false, "")}
	})
	got, err := c.Members(context.Background(), s, 93724, day)
	if err != nil || !slices.Equal(memberIDs(got), []int{100001}) {
		t.Fatal(got, err)
	}
	seen := f.requests()
	if len(seen) != 2 || seen[0].target != seen[1].target {
		t.Fatalf("the retry asks the same page: %+v", seen)
	}

	empty := f.loggedIn(c, func(string) reply {
		return reply{status: 200, body: `<html><body><span class="nodatafound">Нет данных</span></body></html>`}
	})
	if got, err := c.Members(context.Background(), empty, 93724, day); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	if n := len(f.requests()); n != 1 {
		t.Fatalf("an empty flow is not asked again: %d", n)
	}
}

func TestRedirectToIdentityRealmLosesTheSession(t *testing.T) {
	f := newFakeISU(t)
	c := f.defaultClient()
	s := f.loggedIn(c, func(target string) reply {
		if strings.HasPrefix(target, "/pls/apex/") {
			return reply{status: 302, location: f.base + "/auth/realms/itmo/protocol/openid-connect/auth"}
		}
		return reply{status: 200, body: `<html><form id="kc-form-login"></form></html>`}
	})
	_, err := c.Members(context.Background(), s, 93724, day)
	if got := failureOf(t, err).Summary(); got != "SESSION_LOST members/93724" {
		t.Fatal(got)
	}

	outside := f.loggedIn(c, func(target string) reply {
		if strings.HasPrefix(target, "/pls/apex/f?p=2143:15:") {
			return reply{status: 302, location: "/portal/start"}
		}
		return reply{status: 200, body: "<html></html>"}
	})
	_, err = c.Teachers(context.Background(), outside, 93724)
	if got := failureOf(t, err).Summary(); got != "SESSION_LOST teachers/93724" {
		t.Fatal(got)
	}

	failing := f.loggedIn(c, func(string) reply { return reply{status: 503} })
	_, err = c.Teachers(context.Background(), failing, 93724)
	if got := failureOf(t, err).Summary(); got != "HTTP 503 teachers/93724" {
		t.Fatal(got)
	}
}

func TestNewSessionNumberIsAccepted(t *testing.T) {
	f := newFakeISU(t)
	c := f.defaultClient()
	s := f.loggedIn(c, func(target string) reply {
		switch {
		case strings.HasPrefix(target, "/pls/apex/f?p=2143:GR:111:"):
			return reply{status: 302, location: strings.Replace(target, "2143:GR:111:", "2143:GR:222:", 1)}
		case strings.HasPrefix(target, "/pls/apex/f?p=2143:GR:222:"):
			return reply{status: 200, body: membersPage([]string{"100001"}, false, "")}
		case strings.HasPrefix(target, "/pls/apex/f?p=2143:15:222:"):
			return reply{status: 200, body: `<html><a href="f?p=2143:PERS:222::NO::PID:142415">T</a></html>`}
		}
		return reply{status: 404}
	})
	got, err := c.Members(context.Background(), s, 93724, day)
	if err != nil || !slices.Equal(memberIDs(got), []int{100001}) {
		t.Fatal(got, err)
	}
	if s.ID() != "222" {
		t.Fatal(s.ID())
	}
	teachers, err := c.Teachers(context.Background(), s, 93724)
	if err != nil || !slices.Equal(teachers, []int{142415}) {
		t.Fatal(teachers, err)
	}
}

func TestMembersFollowPagination(t *testing.T) {
	f := newFakeISU(t)
	c := f.defaultClient()
	s := f.loggedIn(c, func(target string) reply {
		switch {
		case strings.HasPrefix(target, "/pls/apex/f?p=2143:GR:111::NO:RP:"):
			return reply{status: 200, body: membersPage([]string{"100001", "100002"}, true, `
				<a href="f?p=2143:GR:111:pg_R_42:NO&amp;pg_min_row=1&amp;pg_max_rows=2&amp;pg_rows_fetched=2">1</a>
				<a href="f?p=2143:GR:111:pg_R_42:NO&amp;pg_min_row=3&amp;pg_max_rows=2&amp;pg_rows_fetched=2">2</a>
				<a href="https://example.invalid/pls/apex/f?p=2143:GR:111:pg_R_42:NO&amp;pg_min_row=5">3</a>`)}
		case target == "/pls/apex/f?p=2143:GR:111:pg_R_42:NO&pg_min_row=3&pg_max_rows=2&pg_rows_fetched=2":
			return reply{status: 200, body: membersPage([]string{"100003"}, false,
				`<a href="f?p=2143:GR:111:pg_R_42:NO&amp;pg_min_row=1&amp;pg_max_rows=2&amp;pg_rows_fetched=2">1</a>`)}
		}
		return reply{status: 404}
	})
	got, err := c.Members(context.Background(), s, 93724, day)
	if err != nil || !slices.Equal(memberIDs(got), []int{100001, 100002, 100003}) {
		t.Fatal(got, err)
	}
	if n := len(f.requests()); n != 2 {
		t.Fatalf("the foreign host link and the link back to the first page are not followed: %d requests", n)
	}
}

func TestTeachersArePIDLinks(t *testing.T) {
	f := newFakeISU(t)
	c := f.defaultClient()
	s := f.loggedIn(c, func(target string) reply {
		if target == "/pls/apex/f?p=2143:15:111::NO::SCH,SCH_POTOK_ID,SCH_TYPE,SCH_WEEK,SCH_ID,SCH_FOUND:1,93724,5,2,,TRUE" {
			return reply{status: 200, body: `
				<html><body><table>
				  <tr><td><a href="f?p=2143:PERS:111::NO::PID:142415">Преподаватель</a></td></tr>
				  <tr><td><a href="f?p=2143:PERS:111::NO::PID:471029">Преподаватель</a></td></tr>
				  <tr><td><a href="f?p=2143:PERS:111::NO::PID:142415">Преподаватель</a></td></tr>
				  <tr><td><a href="f?p=2143:ROOM:111">Аудитория</a></td></tr>
				</table></body></html>`}
		}
		return reply{status: 200, body: "<html><body>Занятий нет</body></html>"}
	})
	got, err := c.Teachers(context.Background(), s, 93724)
	if err != nil || !slices.Equal(got, []int{142415, 471029}) {
		t.Fatal(got, err)
	}
	got, err = c.Teachers(context.Background(), s, 96388)
	if err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}

func TestRequestsArePaced(t *testing.T) {
	f := newFakeISU(t)
	c := f.client(200*time.Millisecond, 5*time.Second)
	f.setRoute(func(target string) reply {
		switch target {
		case "/pls/apex/f?p=2143:1":
			return reply{status: 302, location: "f?p=2143:1:111"}
		}
		return reply{status: 200, body: "<html></html>"}
	})
	before := time.Now()
	s, err := c.Login(context.Background(), "seed-identity-value")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Teachers(context.Background(), s, 93724)
	for _, r := range f.requests() {
		if strings.Contains(r.target, "2143:15:") {
			if r.at.Sub(before) < 200*time.Millisecond {
				t.Fatalf("teachers asked %s after the login started", r.at.Sub(before))
			}
			return
		}
	}
	t.Fatal("no teachers request")
}

func TestNoRequestInsideATransaction(t *testing.T) {
	f := newFakeISU(t)
	c := f.defaultClient()
	err := pgtest.New(t).InTx(context.Background(), func(ctx context.Context) error {
		if _, err := c.Login(ctx, "seed-identity-value"); !errors.Is(err, ErrInTransaction) {
			t.Error(err)
		}
		s := NewSession("111", nil, nil)
		if _, err := c.Members(ctx, s, 93724, day); !errors.Is(err, ErrInTransaction) {
			t.Error(err)
		}
		if _, err := c.Teachers(ctx, s, 93724); !errors.Is(err, ErrInTransaction) {
			t.Error(err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(f.requests()); n != 0 {
		t.Fatalf("%d requests", n)
	}
}

func TestFailureStatusesAndSummaries(t *testing.T) {
	if got := (&Failure{Category: Expired, Where: "login"}).CredentialStatus(); got != wire.ServiceCredentialStatusExpired {
		t.Fatal(got)
	}
	for _, c := range []Category{SessionLost, Network, HTTP, Mapping} {
		if got := (&Failure{Category: c, Where: "members/1"}).CredentialStatus(); got != wire.ServiceCredentialStatusFailed {
			t.Fatal(c, got)
		}
	}
	if got := (&Failure{Category: Network, Where: "teachers/93724"}).Summary(); got != "NETWORK teachers/93724" {
		t.Fatal(got)
	}
	if got := (&Failure{Category: Mapping, Where: "members/93724", Reason: "no-report"}).Summary(); got != "MAPPING members/93724 no-report" {
		t.Fatal(got)
	}
}

// membersPage is the observed report shape with synthetic numbers; names and groups are placeholders.
func membersPage(isus []string, encodedHeaders bool, pagination string) string {
	header := "ЧЛВК_ИД"
	if encodedHeaders {
		header = "&#x427;&#x41B;&#x412;&#x41A;_&#x418;&#x414;"
	}
	var rows []string
	for i, isu := range isus {
		n := i + 1
		rows = append(rows, fmt.Sprintf(`<tr><td class="report_column" headers="НОМЕР" data-row-id="%d">%d</td><td class="report_column" headers="%s" data-row-id="%d">%s</td><td class="report_column" headers="ФИО"><a href="#">Студент %d</a></td><td class="report_column" headers="ГРУППА">X0000</td></tr>`, n, n, header, n, isu, n))
	}
	return `<html><body><div id="report_42_catch"><div id="R42_pagination_top" class="tb-top-pagination clearfix"><table id="R42_pagination_top_data"><tr><td></td></tr></table></div>
<div class="table-info table-responsive">
<table class="table table-bordered" id="report_R42" summary="Список потока 29.09.2026">
<thead><tr><th id="НОМЕР" class="report_header">№ п/п</th><th id="ЧЛВК_ИД" class="report_header">№ таб.</th><th id="ФИО" class="report_header">Ф.И.О.</th><th id="ГРУППА" class="report_header">Группа</th></tr></thead>
<tbody>
` + strings.Join(rows, "\n") + `
</tbody>
</table>
</div>
<div class="tb-pagination uReportPagination clearfix"><table id="R42_pagination_data"><tr><td>` + pagination + `</td></tr></table></div>
</div></body></html>`
}
