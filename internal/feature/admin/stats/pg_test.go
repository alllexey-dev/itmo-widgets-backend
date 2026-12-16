package adminstats

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/links"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/moderation"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/push"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/social"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/sport/queue"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/users"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	fake "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// pg is the half over PostgreSQL and the real modules that own the figures; only the ports that would reach outside
// systems or features not under test are fakes.
type pg struct {
	t   *testing.T
	db  *db.DB
	svc *service
}

func newPG(t *testing.T, now time.Time, deps func(d *Deps)) *pg {
	t.Helper()
	database := pgtest.New(t)
	c := fake.At(now)
	counters := metrics.NewDailyCounters(c)
	u := users.New(users.Deps{DB: database, Clock: c})
	d := Deps{
		DB:          database,
		Clock:       c,
		Roles:       u.Service(),
		Users:       u.Statistics(),
		UserAdmin:   u.Statistics(),
		Social:      social.New(social.Deps{DB: database, Clock: c, Counters: counters}).Statistics(),
		Push:        push.New(push.Deps{DB: database, Clock: c, Counters: counters}).Service(),
		Links:       links.New(links.Deps{DB: database, Clock: c}).Admin(),
		Moderation:  moderation.New(moderation.Deps{DB: database, Clock: c}).Reads(),
		Sport:       queue.New(queue.Deps{DB: database, Clock: c, Counters: counters}).Admin(),
		Counters:    metrics.NewDailyCounterReader(database),
		HTTP:        metrics.NewHTTPStatistics(database),
		Connections: fakeConnections{f: &figures{}},
	}
	if deps != nil {
		deps(&d)
	}
	return &pg{t: t, db: database, svc: &service{deps: d, audits: pgAuditStore{db: database}}}
}

func (p *pg) exec(sql string, args ...any) {
	p.t.Helper()
	if _, err := p.db.Pool().Exec(context.Background(), sql, args...); err != nil {
		p.t.Fatalf("%s: %v", sql, err)
	}
}

func (p *pg) user(isu int, name *string, createdAt time.Time) uuid.UUID {
	p.t.Helper()
	id := uuid.New()
	p.exec(`INSERT INTO users (id, isu, name, created_at) VALUES ($1, $2, $3, $4)`, id, isu, name, createdAt)
	return id
}

func (p *pg) role(id uuid.UUID, role string, at time.Time) {
	p.t.Helper()
	p.exec(`INSERT INTO user_roles (user_id, role, granted_at) VALUES ($1, $2, $3)`, id, role, at)
}

func (p *pg) entry(id, actor uuid.UUID, action, target string, details *string, at time.Time) uuid.UUID {
	p.t.Helper()
	p.exec(`INSERT INTO admin_audit (id, actor_id, action, target, details, created_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		id, actor, action, target, details, at)
	return id
}

func instant(text string) time.Time {
	t, err := time.Parse(time.RFC3339, text)
	if err != nil {
		panic(err)
	}
	return t
}

// The figures of AdminAuditPageServiceTest.
const (
	namedISU          = 957201
	namelessISU       = 957202
	copyTeacherISU    = 957301
	officialTeacher   = 957302
	officialName      = "Официальный Преподаватель Тестович"
	copyTeacherName   = "Имя из Reviews"
	namedUserName     = "Названный Пользователь"
	auditTestNowText  = "2026-09-24T09:00:00Z"
	auditTestDayText  = "2026-09-23"
	auditPageSizeDflt = 20
)

type auditFixture struct {
	*pg
	admin, other, moderator    uuid.UUID
	adminISU, otherISU, modISU int
	entries                    []uuid.UUID
	teachers                   *figures
}

func newAuditFixture(t *testing.T) *auditFixture {
	t.Helper()
	teachers := &figures{teachers: map[int]string{copyTeacherISU: copyTeacherName, officialTeacher: officialName}}
	now := instant(auditTestNowText)
	p := newPG(t, now, func(d *Deps) { d.TeacherNames = fakeTeachers{teachers} })
	fx := &auditFixture{pg: p, adminISU: 957100, otherISU: 957101, modISU: 957102, teachers: teachers}
	fx.admin = p.user(fx.adminISU, ptr("Администратор Первый"), now)
	fx.other = p.user(fx.otherISU, ptr("Администратор Второй"), now)
	fx.moderator = p.user(fx.modISU, ptr("Модератор"), now)
	p.role(fx.admin, "ADMIN", now)
	p.role(fx.other, "ADMIN", now)
	p.role(fx.moderator, "MODERATOR", now)
	return fx
}

// sevenEntries are the entries of the Kotlin test, newest first as the page lists them; the first two straddle
// midnight in Moscow.
func (fx *auditFixture) sevenEntries() {
	now := instant(auditTestNowText)
	fx.user(namedISU, ptr(namedUserName), now)
	fx.user(namelessISU, nil, now)
	fx.entries = []uuid.UUID{
		fx.entry(uuid.New(), fx.other, "ROLE_REVOKED", "user:957202", nil, instant("2026-09-23T21:00:00Z")),
		fx.entry(uuid.New(), fx.admin, "ROLE_GRANTED", "user:957201", nil, instant("2026-09-23T20:59:59Z")),
		fx.entry(uuid.New(), fx.admin, "AI_SUMMARY_HIDDEN", "teacher:957301", nil, instant("2026-09-22T10:00:00Z")),
		fx.entry(uuid.New(), fx.admin, "AI_SUMMARY_SHOWN", "teacher:957302", nil, instant("2026-09-21T10:00:00Z")),
		fx.entry(uuid.New(), fx.other, "SERVICE_CREDENTIAL_REPLACED", "credential:GEMINI_API_KEY", nil, instant("2026-09-20T10:00:00Z")),
		fx.entry(uuid.New(), fx.admin, "MODERATION_SETTINGS_CHANGED", "moderation-settings", nil, instant("2026-09-19T10:00:00Z")),
		fx.entry(uuid.New(), fx.admin, "AGENT_ACCESS_GRANTED", "user:957999", nil, instant("2026-09-18T10:00:00Z")),
	}
}

func (fx *auditFixture) page(t *testing.T, adminID uuid.UUID, filter auditFilter, pageNumber, size int) wire.AdminPage[wire.AdminAuditEntry] {
	t.Helper()
	out, err := fx.svc.audit(context.Background(), adminID, filter, pageNumber, size)
	if err != nil {
		t.Fatalf("audit %+v: %v", filter, err)
	}
	return out
}

func (fx *auditFixture) ids(t *testing.T, filter auditFilter) []uuid.UUID {
	t.Helper()
	var out []uuid.UUID
	for _, e := range fx.page(t, fx.admin, filter, 0, auditPageSizeDflt).Items {
		out = append(out, e.ID)
	}
	return out
}

func (fx *auditFixture) pick(indexes ...int) []uuid.UUID {
	var out []uuid.UUID
	for _, i := range indexes {
		out = append(out, fx.entries[i])
	}
	return out
}

func sameIDs(a, b []uuid.UUID) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// AdminAuditPageServiceTest: filters combine by AND over the actor, action, target and Moscow days, and the total
// counts the filtered list.
func TestAuditFiltersCombineByAnd(t *testing.T) {
	fx := newAuditFixture(t)
	fx.sevenEntries()
	mine := func(f auditFilter) []uuid.UUID { f.actorISU = &fx.adminISU; return fx.ids(t, f) }
	theirs := func(f auditFilter) []uuid.UUID { f.actorISU = &fx.otherISU; return fx.ids(t, f) }
	action := func(a wire.AdminAuditAction) *wire.AdminAuditAction { return &a }
	d := day(auditTestDayText)
	check := func(name string, got, want []uuid.UUID) {
		t.Helper()
		if !sameIDs(got, want) {
			t.Fatalf("%s: %v, want %v", name, got, want)
		}
	}

	check("mine", mine(auditFilter{}), fx.pick(1, 2, 3, 5, 6))
	check("theirs", theirs(auditFilter{}), fx.pick(0, 4))
	check("the moderator's", fx.ids(t, auditFilter{actorISU: &fx.modISU}), nil)
	check("an unknown actor", fx.ids(t, auditFilter{actorISU: ptr(1)}), nil)
	check("granted", mine(auditFilter{action: action("ROLE_GRANTED")}), fx.pick(1))
	check("revoked", mine(auditFilter{action: action("ROLE_REVOKED")}), nil)

	check("user", mine(auditFilter{targetType: ptr("user")}), fx.pick(1, 6))
	check("teacher", mine(auditFilter{targetType: ptr("teacher")}), fx.pick(2, 3))
	check("moderation-settings", mine(auditFilter{targetType: ptr("moderation-settings")}), fx.pick(5))
	check("credential", theirs(auditFilter{targetType: ptr("credential")}), fx.pick(4))
	// The type is the whole part before the colon, compared literally.
	for _, typ := range []string{"use", "use_", "us%", "user:957201", "moderation"} {
		check(typ, mine(auditFilter{targetType: ptr(typ)}), nil)
	}
	check("target", fx.ids(t, auditFilter{target: ptr("user:957201")}), fx.pick(1))
	check("another target", fx.ids(t, auditFilter{target: ptr("user:95720")}), nil)
	check("type and target", mine(auditFilter{targetType: ptr("teacher"), target: ptr("user:957201")}), nil)

	// 2026-09-23T20:59:59Z is the last second of 23 September in Moscow, 21:00:00Z the first of the 24th.
	check("one day", mine(auditFilter{from: &d, to: &d}), fx.pick(1))
	check("from the next day", theirs(auditFilter{from: ptr(d.AddDays(1))}), fx.pick(0))
	check("up to the day", theirs(auditFilter{to: &d}), fx.pick(4))
	check("two days before", mine(auditFilter{from: ptr(d.AddDays(-2)), to: ptr(d.AddDays(-1))}), fx.pick(2, 3))
	check("from the next day, mine", mine(auditFilter{from: ptr(d.AddDays(1))}), nil)

	paged := fx.page(t, fx.admin, auditFilter{actorISU: &fx.adminISU, targetType: ptr("user")}, 1, 1)
	if len(paged.Items) != 1 || paged.Items[0].ID != fx.entries[6] || paged.Total != 2 || paged.Page != 1 || paged.Size != 1 {
		t.Fatalf("second page of one = %+v", paged)
	}
	if total := fx.page(t, fx.admin, auditFilter{actorISU: &fx.adminISU}, 0, 1).Total; total != 5 {
		t.Fatalf("total = %d, want 5", total)
	}
	if beyond := fx.page(t, fx.admin, auditFilter{}, 3, 5); len(beyond.Items) != 0 || beyond.Total != 7 || beyond.Items == nil {
		t.Fatalf("a page after the last = %+v", beyond)
	}

	_, err := fx.svc.audit(context.Background(), fx.admin, auditFilter{from: &d, to: ptr(d.AddDays(-1))}, 0, 20)
	wantAPI(t, err, apierr.InvalidRequestData, "from is after to")
	_, err = fx.svc.audit(context.Background(), fx.moderator, auditFilter{}, 0, 20)
	wantAPI(t, err, apierr.PermissionDenied, "Admin role required")
}

func wantAPI(t *testing.T, err error, code apierr.Code, message string) {
	t.Helper()
	api, ok := err.(*apierr.Error)
	if !ok || api.Code != code || api.Message != message {
		t.Fatalf("error = %v, want %s %q", err, code, message)
	}
}

// AdminAuditPageServiceTest: entries name their user from the account and their teacher by the teacher names.
func TestAuditEntriesNameTheirTargets(t *testing.T) {
	fx := newAuditFixture(t)
	fx.sevenEntries()
	page := fx.page(t, fx.admin, auditFilter{from: ptr(day(auditTestDayText).AddDays(-10))}, 0, 100)
	names := map[string]*string{}
	for _, e := range page.Items {
		names[e.Target] = e.TargetName
	}
	want := map[string]*string{
		"user:957201":               ptr(namedUserName),
		"user:957202":               nil, // a user without a stored name
		"user:957999":               nil, // a deleted account
		"teacher:957301":            ptr(copyTeacherName),
		"teacher:957302":            ptr(officialName),
		"credential:GEMINI_API_KEY": nil,
		"moderation-settings":       nil,
	}
	if len(names) != len(want) {
		t.Fatalf("targets = %v", names)
	}
	for target, name := range want {
		got, ok := names[target]
		if !ok || (got == nil) != (name == nil) || (got != nil && *got != *name) {
			t.Fatalf("%s is named %v, want %v", target, deref(got), deref(name))
		}
	}
	for _, e := range page.Items {
		if e.Target == "user:957201" && (e.ActorName != "Администратор Первый" || e.ActorISU != fx.adminISU) {
			t.Fatalf("actor = %d %q", e.ActorISU, e.ActorName)
		}
	}
	// The teachers are asked once per page, after the transaction.
	if len(fx.teachers.teacherISU) != 2 {
		t.Fatalf("teacher names asked for %v", fx.teachers.teacherISU)
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// The audit fixture through the real page on PostgreSQL: the samples of AdminWebContractSamples.audit.
func TestAuditAnswersTheFixtureOnPostgreSQL(t *testing.T) {
	teachers := &figures{teachers: map[int]string{200001: "Преподаватель Тестовый"}}
	p := newPG(t, goldenNow, func(d *Deps) { d.TeacherNames = fakeTeachers{teachers} })
	h := &Handlers{api: p.svc}
	srv := apitest.New(t, testModule{h})
	viewer := srv.Enroll(viewerISU)
	p.exec(`INSERT INTO users (id, isu, name, created_at) VALUES ($1, $2, 'Студент Тестовый', $3)`, viewer, viewerISU, goldenNow)
	p.role(viewer, "ADMIN", goldenNow)
	p.user(100002, ptr("Друг Первый"), goldenNow)
	p.entry(uuid.MustParse("00000000-0000-4000-8000-000000000601"), viewer, "ROLE_GRANTED", "user:100002", ptr("role MODERATOR"), goldenNow)
	p.entry(uuid.MustParse("00000000-0000-4000-8000-000000000602"), viewer, "AI_SUMMARY_HIDDEN", "teacher:200001", nil,
		instant("2026-10-04T12:00:00Z"))
	wantFixture(t, srv.Do(t, http.MethodGet, "/api/admin/audit", nil, apitest.Bearer(viewerISU)), "http/admin/adminAudit_audit.json")
}

// AdminAuditPageServiceTest: a page takes the same number of statements for one named user or many.
func TestAuditPageQueriesDoNotGrowWithTheUsers(t *testing.T) {
	fx := newAuditFixture(t)
	now := instant(auditTestNowText)
	counter := &countingUserAdmin{UserAdmin: fx.svc.deps.UserAdmin}
	fx.svc.deps.UserAdmin = counter
	fx.user(957401, ptr("Пользователь"), now)
	fx.entry(uuid.New(), fx.admin, "ROLE_GRANTED", "user:957401", nil, now)
	filter := auditFilter{targetType: ptr("user"), from: ptr(day(auditTestDayText))}
	fx.page(t, fx.admin, filter, 0, 20)
	single := counter.calls
	for isu := 957402; isu <= 957406; isu++ {
		fx.user(isu, ptr("Пользователь"), now)
		actor := fx.other
		if isu%2 == 0 {
			actor = fx.admin
		}
		fx.entry(uuid.New(), actor, "ROLE_REVOKED", "user:"+strconv.Itoa(isu), nil, now)
	}
	counter.calls = 0
	if got := fx.page(t, fx.admin, filter, 0, 20); len(got.Items) != 6 {
		t.Fatalf("items = %d", len(got.Items))
	}
	if counter.calls != single {
		t.Fatalf("user reads = %d for many, %d for one", counter.calls, single)
	}
}

type countingUserAdmin struct {
	ports.UserAdmin
	calls int
}

func (c *countingUserAdmin) SummaryRows(ctx context.Context, ids []uuid.UUID) ([]ports.UserSummaryRow, error) {
	c.calls++
	return c.UserAdmin.SummaryRows(ctx, ids)
}

func (c *countingUserAdmin) SummaryRowsByISU(ctx context.Context, isus []int) ([]ports.UserSummaryRow, error) {
	c.calls++
	return c.UserAdmin.SummaryRowsByISU(ctx, isus)
}
