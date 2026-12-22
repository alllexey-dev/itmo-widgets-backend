package services

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	site      = "https://widgets.example"
	adminISU  = 100001
	memberISU = 100002
	icon      = "data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24'/%3E"
)

var now = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

// sessions are the iw_sso tokens and whose they are.
type sessions map[string]int

func (s sessions) BrowserSession(_ context.Context, token string) (*ports.BrowserSession, error) {
	if token == "broken" {
		return nil, errors.New("database is down")
	}
	isu, ok := s[token]
	if !ok {
		return nil, nil
	}
	return &ports.BrowserSession{ISU: isu}, nil
}

type people struct {
	ports.UserReader
	isus map[uuid.UUID]int
}

func (p people) User(_ context.Context, id uuid.UUID) (ports.User, error) {
	name := "Студент Тестовый"
	return ports.User{ID: id, ISU: p.isus[id], Name: &name}, nil
}

type nobodyLocked struct{ ports.UserLocker }

func (nobodyLocked) LockByISU(context.Context, int) (uuid.UUID, bool, error) {
	return uuid.UUID{}, false, nil
}

type world struct {
	t   *testing.T
	ctx context.Context
	db  *db.DB
	m   *Module
	s   *apitest.Server
	isu map[uuid.UUID]int
}

func deps(d *db.DB, isus map[uuid.UUID]int) Deps {
	return Deps{DB: d, Clock: clock.At(now), SiteOrigin: site, Users: people{isus: isus}, Locker: nobodyLocked{},
		Sessions: sessions{"member": memberISU, "stranger": 100003}}
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, ctx: context.Background(), db: pgtest.New(t), isu: map[uuid.UUID]int{}}
	w.m = New(deps(w.db, w.isu))
	w.s = apitest.New(t, w.m)
	return w
}

func entryOf(id string, visibility wire.ServiceVisibility) ports.WebService {
	return ports.WebService{ID: id, Path: "/" + id, Name: "Сервис " + id, Icon: icon, Visibility: visibility, Roles: []string{"member", "admin"}}
}

func (w *world) tx(fn func(ctx context.Context) error) error { return w.db.InTx(w.ctx, fn) }

func (w *world) save(s ports.WebService) (out ports.SavedWebService, err error) {
	err = w.tx(func(ctx context.Context) error {
		out, err = w.m.Admin().SaveService(ctx, s)
		return err
	})
	return out, err
}

func (w *world) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) grant(id string, isu int, role string) {
	w.t.Helper()
	w.must(w.tx(func(ctx context.Context) error {
		_, _, err := w.m.Admin().Grant(ctx, id, isu, role, adminISU)
		return err
	}))
}

// ask is the proxy's question about a request to service: every header of the visitor comes along.
func (w *world) ask(service string, headers ...string) *apitest.Result {
	w.t.Helper()
	var with []apitest.With
	for _, h := range headers {
		name, value, _ := strings.Cut(h, ": ")
		with = append(with, apitest.Header(name, value))
	}
	return w.s.Do(w.t, "GET", "/internal/authz?service="+service, nil, with...)
}

func wantCode(t *testing.T, what string, err error, status int) {
	t.Helper()
	var e *apierr.Error
	if !errors.As(err, &e) || e.Status != status {
		t.Errorf("%s: %v, want %d", what, err, status)
	}
}

func TestAuthz(t *testing.T) {
	w := newWorld(t)
	for _, s := range []ports.WebService{entryOf("open", wire.ServiceVisibilityPublic), entryOf("shut", wire.ServiceVisibilityClosed)} {
		_, err := w.save(s)
		w.must(err)
	}
	w.grant("shut", memberISU, "member")
	w.grant("open", memberISU, "admin")

	const get, post, origin = "X-Forwarded-Method: GET", "X-Forwarded-Method: POST", "Origin: " + site
	member, stranger := "Cookie: iw_sso=member", "Cookie: iw_sso=stranger"
	for _, c := range []struct {
		name, service string
		headers       []string
		status        int
		user, role    string
	}{
		{"public, nobody", "open", []string{get}, 200, "", ""},
		{"public, unknown cookie", "open", []string{get, "Cookie: iw_sso=nope"}, 200, "", ""},
		{"public, no role", "open", []string{get, stranger}, 200, "100003", ""},
		{"public, a role", "open", []string{get, member}, 200, "100002", "admin"},
		{"closed, nobody", "shut", []string{get}, 404, "", ""},
		{"closed, unknown cookie", "shut", []string{get, "Cookie: iw_sso=nope"}, 404, "", ""},
		{"closed, no role", "shut", []string{get, stranger}, 404, "", ""},
		{"closed, a role", "shut", []string{get, member}, 200, "100002", "member"},
		{"closed, among other cookies", "shut", []string{get, "Cookie: theme=dark; iw_sso=member; x=y"}, 200, "100002", "member"},
		{"no such service", "nope", []string{get, member}, 404, "", ""},
		{"no service named", "", []string{get, member}, 404, "", ""},

		{"change from the site", "shut", []string{post, member, origin}, 200, "100002", "member"},
		{"change without Origin", "shut", []string{post, member}, 403, "", ""},
		{"change from elsewhere", "shut", []string{post, member, "Origin: https://evil.example"}, 403, "", ""},
		{"change from a subdomain", "shut", []string{post, member, "Origin: https://ideas.widgets.example"}, 403, "", ""},
		{"change of a public service from elsewhere", "open", []string{post, "Origin: https://evil.example"}, 403, "", ""},
		{"unknown method counts as a change", "shut", []string{"X-Forwarded-Method: PURGE", member}, 403, "", ""},
		{"no method counts as a change", "shut", []string{member}, 403, "", ""},
		// Whether the service exists is not told by the 403 either.
		{"change without a role", "shut", []string{post, stranger}, 404, "", ""},
		{"HEAD reads", "shut", []string{"X-Forwarded-Method: HEAD", member}, 200, "100002", "member"},

		{"forged headers", "open", []string{get, "X-IW-User: 1", "X-IW-Role: admin", "X-IW-Secret: x"}, 200, "", ""},
		{"forged headers, closed", "shut", []string{get, stranger, "X-IW-User: 100002", "X-IW-Role: member"}, 404, "", ""},
		{"iw_client is not iw_sso", "shut", []string{get, "Cookie: iw_client=member"}, 404, "", ""},
		{"a broken lookup opens nothing", "shut", []string{get, "Cookie: iw_sso=broken"}, 500, "", ""},
	} {
		res := w.ask(c.service, c.headers...)
		if res.Status != c.status || res.Header.Get(headerUser) != c.user || res.Header.Get(headerRole) != c.role {
			t.Errorf("%s: %d user %q role %q, want %d %q %q", c.name, res.Status, res.Header.Get(headerUser), res.Header.Get(headerRole),
				c.status, c.user, c.role)
		}
	}
	if a, b := w.ask("shut", get), w.ask("nope", get); string(a.Body) != string(b.Body) || fmt.Sprint(a.Header) != fmt.Sprint(b.Header) {
		t.Errorf("a closed service answers %s %v, no service %s %v", a.Body, a.Header, b.Body, b.Header)
	}
}

func TestMembersNeedTheServicesOwnSecret(t *testing.T) {
	w := newWorld(t)
	secrets := map[string]string{}
	for _, id := range []string{"shut", "other"} {
		saved, err := w.save(entryOf(id, wire.ServiceVisibilityClosed))
		w.must(err)
		secrets[id] = *saved.Secret
	}
	w.grant("shut", memberISU, "admin")
	w.grant("shut", adminISU, "member")
	ask := func(id, secret string) *apitest.Result {
		return w.s.Do(t, "GET", "/internal/services/"+id+"/access", nil, apitest.Header(headerSecret, secret))
	}

	var list []wire.ServiceMember
	ask("shut", secrets["shut"]).Data(t, &list)
	if len(list) != 2 || list[0] != (wire.ServiceMember{ISU: adminISU, Role: "member"}) || list[1] != (wire.ServiceMember{ISU: memberISU, Role: "admin"}) {
		t.Fatalf("members %+v", list)
	}
	ask("other", secrets["other"]).Data(t, &list)
	if len(list) != 0 {
		t.Fatalf("nobody is in it: %+v", list)
	}
	refused := ask("nope", secrets["shut"])
	for _, res := range []*apitest.Result{refused, ask("shut", ""), ask("shut", secrets["other"]), ask("shut", hashOf(secrets["shut"]))} {
		if res.Status != 401 || string(res.Body) != string(refused.Body) {
			t.Errorf("%d %s", res.Status, res.Body)
		}
	}

	var fresh string
	w.must(w.tx(func(ctx context.Context) error {
		var err error
		fresh, err = w.m.Admin().NewSecret(ctx, "shut")
		return err
	}))
	if ask("shut", secrets["shut"]).Status != 401 || ask("shut", fresh).Status != 200 {
		t.Error("the old secret works after a new one")
	}
}

func TestNavFixtures(t *testing.T) {
	w := newWorld(t)
	shut, open := entryOf("synthetic-service", wire.ServiceVisibilityClosed), entryOf("map", wire.ServiceVisibilityPublic)
	shut.Name, open.Name = "Закрытый сервис", "Карта"
	for _, s := range []ports.WebService{shut, open} {
		_, err := w.save(s)
		w.must(err)
	}
	w.grant("synthetic-service", adminISU, "admin")
	w.isu[w.s.Enroll(adminISU)] = adminISU
	w.isu[w.s.Enroll(memberISU)] = memberISU

	golden := func(file string, with ...apitest.With) {
		t.Helper()
		res := w.s.Do(t, "GET", "/api/nav", nil, with...)
		if err := contract.Equal(contract.Read(t, file), res.Body); res.Status != 200 || err != nil {
			t.Errorf("%s: %d %v", file, res.Status, err)
		}
	}
	golden("http/services/siteNavAnonymous.json")
	golden("http/services/siteNav.json", apitest.Bearer(adminISU))
	// Someone without a role is not told the closed service exists.
	if res := w.s.Do(t, "GET", "/api/nav", nil, apitest.Bearer(memberISU)); strings.Contains(string(res.Body), "synthetic-service") {
		t.Errorf("%s", res.Body)
	}
	// iw_sso names nobody on /api: there the credential is the token or iw_client.
	if res := w.s.Do(t, "GET", "/api/nav", nil, apitest.Header("Cookie", "iw_sso=member")); !strings.Contains(string(res.Body), `"user":null`) {
		t.Errorf("%s", res.Body)
	}
}

func TestSaveServiceRules(t *testing.T) {
	w := newWorld(t)
	base := func(change func(*ports.WebService)) ports.WebService {
		s := entryOf("shut", wire.ServiceVisibilityClosed)
		change(&s)
		return s
	}
	client := "itmo-mcp"
	for name, s := range map[string]ports.WebService{
		"id case":       base(func(s *ports.WebService) { s.ID = "Shut" }),
		"id length":     base(func(s *ports.WebService) { s.ID = strings.Repeat("a", 33) }),
		"id dash":       base(func(s *ports.WebService) { s.ID = "-a" }),
		"path none":     base(func(s *ports.WebService) { s.Path = "/" }),
		"path deep":     base(func(s *ports.WebService) { s.Path = "/a/b" }),
		"path api":      base(func(s *ports.WebService) { s.Path = "/api" }),
		"path internal": base(func(s *ports.WebService) { s.Path = "/internal" }),
		"name blank":    base(func(s *ports.WebService) { s.Name = "" }),
		"name space":    base(func(s *ports.WebService) { s.Name = " x" }),
		"name length":   base(func(s *ports.WebService) { s.Name = strings.Repeat("я", maxName+1) }),
		"icon https":    base(func(s *ports.WebService) { s.Icon = "https://elsewhere.example/i.svg" }),
		"icon length":   base(func(s *ports.WebService) { s.Icon = "data:image/png," + strings.Repeat("a", maxIcon) }),
		"no roles":      base(func(s *ports.WebService) { s.Roles = nil }),
		"role case":     base(func(s *ports.WebService) { s.Roles = []string{"Admin"} }),
		"role twice":    base(func(s *ports.WebService) { s.Roles = []string{"a", "a"} }),
		"public client": base(func(s *ports.WebService) { s.Visibility, s.ClientID = wire.ServiceVisibilityPublic, &client }),
		"no client":     base(func(s *ports.WebService) { nope := "nope"; s.ClientID = &nope }),
	} {
		_, err := w.save(s)
		wantCode(t, name, err, 400)
	}

	first, err := w.save(entryOf("shut", wire.ServiceVisibilityClosed))
	w.must(err)
	if !first.Created || first.Secret == nil {
		t.Fatalf("%+v", first)
	}
	if same, err := w.save(entryOf("shut", wire.ServiceVisibilityClosed)); err != nil || same.Changed || same.Secret != nil {
		t.Fatalf("%+v %v", same, err)
	}
	_, err = w.save(ports.WebService{ID: "other", Path: "/shut", Name: "x", Icon: icon, Visibility: wire.ServiceVisibilityClosed, Roles: []string{"member"}})
	wantCode(t, "path taken", err, 409)
	w.grant("shut", memberISU, "member")
	_, err = w.save(base(func(s *ports.WebService) { s.Roles = []string{"admin"} }))
	wantCode(t, "a role people hold", err, 409)
	var stored string
	w.must(w.db.Pool().QueryRow(w.ctx, "SELECT secret_hash FROM services WHERE id = 'shut'").Scan(&stored))
	if stored != hashOf(*first.Secret) {
		t.Fatal("not stored as a hash")
	}
}

// Every write needs the caller's transaction: the caller audits in it.
func TestWritesNeedATransaction(t *testing.T) {
	w := newWorld(t)
	a := w.m.Admin()
	if _, err := a.SaveService(w.ctx, entryOf("shut", wire.ServiceVisibilityClosed)); err == nil {
		t.Error("save")
	}
	if _, err := a.NewSecret(w.ctx, "shut"); err == nil {
		t.Error("secret")
	}
	if _, _, err := a.Grant(w.ctx, "shut", memberISU, "member", adminISU); err == nil {
		t.Error("grant")
	}
	if _, err := a.Revoke(w.ctx, "shut", memberISU); err == nil {
		t.Error("revoke")
	}
}

func TestRegistryFollowsTheTables(t *testing.T) {
	w := newWorld(t)
	_, err := w.save(entryOf("shut", wire.ServiceVisibilityClosed))
	w.must(err)
	const get, member = "X-Forwarded-Method: GET", "Cookie: iw_sso=member"
	want := func(what string, status int) {
		t.Helper()
		if res := w.ask("shut", get, member); res.Status != status {
			t.Errorf("%s: %d, want %d", what, res.Status, status)
		}
	}
	want("no role", 404)

	// A rolled back grant opens nothing.
	_ = w.tx(func(ctx context.Context) error {
		if _, _, err := w.m.Admin().Grant(ctx, "shut", memberISU, "member", adminISU); err != nil {
			t.Fatal(err)
		}
		return errors.New("rolled back")
	})
	want("rolled back", 404)
	w.grant("shut", memberISU, "member")
	want("granted", 200)

	// Another instance's change is seen after the periodic reload.
	other := New(deps(w.db, w.isu))
	w.must(w.tx(func(ctx context.Context) error {
		_, err := other.Admin().Revoke(ctx, "shut", memberISU)
		return err
	}))
	want("before the reload", 200)
	jobs := w.m.Jobs()
	if len(jobs) != 1 || jobs[0].Every != time.Minute {
		t.Fatalf("jobs %+v", jobs)
	}
	w.must(jobs[0].Run(w.ctx))
	want("after the reload", 404)

	// When the read after a commit fails, nothing stays open on the old state.
	w.grant("shut", memberISU, "member")
	want("granted again", 200)
	w.must(w.tx(func(ctx context.Context) error {
		if _, err := w.m.Admin().Revoke(ctx, "shut", memberISU); err != nil {
			return err
		}
		_, err := w.db.Q(ctx).Exec(ctx, "ALTER TABLE service_access RENAME TO away")
		return err
	}))
	want("reload failed", 500)
	_, err = w.db.Pool().Exec(w.ctx, "ALTER TABLE away RENAME TO service_access")
	w.must(err)
	want("read again", 404)
}

func TestNobodyIsKnownWithoutConnections(t *testing.T) {
	d := pgtest.New(t)
	m := New(Deps{DB: d, Clock: clock.At(now), SiteOrigin: site, Users: people{}, Locker: nobodyLocked{}})
	s := apitest.New(t, m)
	res := s.Do(t, "GET", "/internal/authz?service=shut", nil, apitest.Header("Cookie", "iw_sso=member"))
	if res.Status != http.StatusNotFound {
		t.Errorf("%d", res.Status)
	}
}
