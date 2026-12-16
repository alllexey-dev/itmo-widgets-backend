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
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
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

// sequenceConnections answers the web connections created in a week from a list, one value per call, as the Kotlin
// test stubbed ConnectionService.
type sequenceConnections struct {
	ports.ConnectionsAdmin
	answers []int64
	asked   []time.Time
}

func (s *sequenceConnections) CountCreatedSince(_ context.Context, client wire.ClientType, since time.Time) (int64, error) {
	if client != wire.ClientTypeWeb {
		panic("only web connections are counted")
	}
	s.asked = append(s.asked, since)
	out := s.answers[0]
	s.answers = s.answers[1:]
	return out, nil
}

func (p *pg) device(owner uuid.UUID, lastLogin time.Time, platform string) {
	p.t.Helper()
	p.exec(`INSERT INTO push_devices (id, user_id, fcm_token, device_name, last_login, platform) VALUES ($1, $2, $3, 'Synthetic', $4, $5)`,
		uuid.New(), owner, "synthetic-"+uuid.NewString(), lastLogin, platform)
}

// link stores a subject link; status is the newest revision's, nil for none, and a revision before an undecided or
// rejected one is approved, as in the Kotlin test.
func (p *pg) link(owner uuid.UUID, visibility string, status *string, hidden bool, createdAt time.Time) {
	p.t.Helper()
	id, url := uuid.New(), "https://example.org/"+uuid.NewString()
	var hiddenAt *time.Time
	if hidden {
		hiddenAt = &createdAt
	}
	p.exec(`INSERT INTO subject_links (id, owner_id, subject_id, subject_name, period_key, category, url, normalized_url,
		visibility, hidden_at, created_at, updated_at)
		VALUES ($1, $2, 42, 'Предмет', '2031-1', 'MATERIALS', $3, $3, $4, $5, $6, $6)`, id, owner, url, visibility, hiddenAt, createdAt)
	if status == nil {
		return
	}
	revision := func(number int, status string) {
		var decided *time.Time
		if status != "PENDING" {
			decided = &createdAt
		}
		p.exec(`INSERT INTO subject_link_revisions (id, link_id, number, category, url, normalized_url, visibility, status,
			submitted_at, decided_at) VALUES ($1, $2, $3, 'MATERIALS', $4, $4, $5, $6, $7, $8)`,
			uuid.New(), id, number, url, visibility, status, createdAt, decided)
	}
	if *status != "APPROVED" {
		revision(1, "APPROVED")
		revision(2, *status)
		return
	}
	revision(1, "APPROVED")
}

// AdminDashboardServiceTest on the real modules: thirty Moscow days are zero filled and the totals count known data.
// The totals are compared as deltas, as the Kotlin test does.
func TestDashboardCountsOnPostgreSQL(t *testing.T) {
	now := instant("2031-03-15T10:00:00Z")
	conns := &sequenceConnections{answers: []int64{4, 5}}
	p := newPG(t, now, func(d *Deps) { d.Connections = conns })
	admin := p.user(960100, nil, now.Add(-400*24*time.Hour))
	p.role(admin, "ADMIN", now)
	ctx := context.Background()
	before, err := p.svc.dashboard(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}

	// 13:00 in Moscow; Moscow midnight is 21:00 UTC the day before.
	today := p.user(960101, nil, instant("2031-03-14T21:30:00Z"))
	yesterday := p.user(960102, nil, instant("2031-03-14T20:30:00Z"))
	p.user(960103, nil, instant("2031-02-13T21:00:00Z"))
	p.user(960104, nil, instant("2031-02-13T20:59:00Z"))
	day1 := 24 * time.Hour
	p.device(today, now.Add(-day1), "ANDROID")
	p.device(today, now.Add(-day1).Add(time.Minute), "ANDROID")
	p.device(yesterday, now.Add(-10*day1), "ANDROID")
	p.device(yesterday, now.Add(-40*day1), "IOS")
	p.exec(`INSERT INTO friendships (id, requester_id, addressee_id, status, created_at, responded_at) VALUES ($1, $2, $3, 'ACCEPTED', $4, $5)`,
		uuid.New(), today, yesterday, now.Add(-100*time.Second), now.Add(-50*time.Second))
	p.exec(`INSERT INTO friendships (id, requester_id, addressee_id, status, created_at) VALUES ($1, $2, $3, 'PENDING', $4)`,
		uuid.New(), admin, today, now.Add(-100*time.Second))
	p.link(today, "PRIVATE", nil, false, now)
	p.link(today, "ALL", ptr("PENDING"), false, now)
	p.link(today, "ALL", ptr("APPROVED"), false, now.Add(-3*day1))
	p.link(today, "ALL", ptr("REJECTED"), false, now.Add(-3*day1))
	p.link(today, "ALL", ptr("APPROVED"), true, now.Add(-50*day1))
	p.exec(`INSERT INTO moderation_cases (id, target_type, target_id, status, reason, opened_at) VALUES ($1, 'SUBJECT_RESOURCE', $2, 'OPEN', 'SUBMISSION', $3)`,
		uuid.New(), uuid.New(), now)

	after, err := p.svc.dashboard(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	b, a := before.Totals, after.Totals
	for name, delta := range map[string][2]int64{
		"users":            {a.Users - b.Users, 4},
		"newUsers7d":       {a.NewUsers7d - b.NewUsers7d, 2},
		"activeDevices7d":  {a.ActiveDevices7d - b.ActiveDevices7d, 2},
		"activeDevices30d": {a.ActiveDevices30d - b.ActiveDevices30d, 3},
		"android":          {a.DevicesByPlatform["ANDROID"] - b.DevicesByPlatform["ANDROID"], 3},
		"ios":              {a.DevicesByPlatform["IOS"] - b.DevicesByPlatform["IOS"], 1},
		"webSessions7d":    {a.WebSessions7d - b.WebSessions7d, 1},
		"friendships":      {a.Friendships - b.Friendships, 1},
		"openCases":        {a.OpenCases - b.OpenCases, 1},
		"activeAutoSign":   {a.ActiveAutoSignEntries - b.ActiveAutoSignEntries, 0},
		"activeFreeSign":   {a.ActiveFreeSignEntries - b.ActiveFreeSignEntries, 0},
	} {
		if delta[0] != delta[1] {
			t.Errorf("%s grew by %d, want %d", name, delta[0], delta[1])
		}
	}
	if len(a.DevicesByPlatform) != 2 || len(a.Links) != 5 {
		t.Fatalf("keys: %v %v", a.DevicesByPlatform, a.Links)
	}
	for _, status := range wire.SubjectLinkStatus("").EnumValues() {
		if got := a.Links[wire.SubjectLinkStatus(status)] - b.Links[wire.SubjectLinkStatus(status)]; got != 1 {
			t.Errorf("links %s grew by %d, want 1", status, got)
		}
	}
	if len(conns.asked) != 2 || !conns.asked[0].Equal(now.Add(-7*day1)) {
		t.Fatalf("web connections asked since %v", conns.asked)
	}

	if len(after.Days) != 30 || after.Days[0].Date != day("2031-02-14") || after.Days[29].Date != day("2031-03-15") {
		t.Fatalf("days from %s to %s (%d)", after.Days[0].Date, after.Days[len(after.Days)-1].Date, len(after.Days))
	}
	byDate := map[string]wire.AdminDashboardDay{}
	var newUsers, activeDevices, createdLinks int64
	for i, d := range after.Days {
		if d.Date != day("2031-02-14").AddDays(i) {
			t.Fatalf("day %d is %s", i, d.Date)
		}
		byDate[d.Date.String()] = d
		newUsers += d.NewUsers
		activeDevices += d.ActiveDevices
		createdLinks += d.CreatedLinks
	}
	for _, c := range []struct {
		date  string
		got   int64
		field string
		want  int64
	}{
		{"2031-03-15", byDate["2031-03-15"].NewUsers, "newUsers", 1},
		{"2031-03-14", byDate["2031-03-14"].NewUsers, "newUsers", 1},
		{"2031-02-14", byDate["2031-02-14"].NewUsers, "newUsers", 1},
		{"2031-03-14", byDate["2031-03-14"].ActiveDevices, "activeDevices", 2},
		{"2031-03-05", byDate["2031-03-05"].ActiveDevices, "activeDevices", 1},
		{"2031-03-15", byDate["2031-03-15"].CreatedLinks, "createdLinks", 2},
		{"2031-03-12", byDate["2031-03-12"].CreatedLinks, "createdLinks", 2},
	} {
		if c.got != c.want {
			t.Errorf("%s %s = %d, want %d", c.date, c.field, c.got, c.want)
		}
	}
	if newUsers != 3 || activeDevices != 3 || createdLinks != 4 {
		t.Fatalf("sums = %d %d %d, want 3 3 4", newUsers, activeDevices, createdLinks)
	}
	for _, d := range before.Days {
		if d.NewUsers != 0 || d.ActiveDevices != 0 || d.CreatedLinks != 0 {
			t.Fatalf("before: %+v", d)
		}
	}

	// Only admins read the dashboard.
	moderator := p.user(960105, nil, now)
	p.role(moderator, "MODERATOR", now)
	_, err = p.svc.dashboard(ctx, moderator)
	wantAPI(t, err, apierr.PermissionDenied, "Admin role required")
}

// AdminFeatureStatsPostgreSqlTest: a deleted account's reports in the period stay in the events, its placeholder in
// no user count. Account deletion is not this half's, so the test leaves what it leaves: the reports moved to a
// placeholder row with a negative ISU (docs/ops/account-deletion.md).
func TestFeatureRowsLeaveOutAPlaceholderOnPostgreSQL(t *testing.T) {
	now := instant("2032-04-03T09:00:00Z")
	var reports stats.UsageSource
	p := newPG(t, now, func(d *Deps) {
		reports = moderation.New(moderation.Deps{DB: d.DB, Clock: d.Clock}).Usage()
		d.Usage = func() []stats.UsageSource { return []stats.UsageSource{reports} }
		d.Social = fakeSocial{f: &figures{}}
	})
	admin := p.user(985000, nil, now)
	p.role(admin, "ADMIN", now)
	stays := p.user(985001, nil, now)
	placeholder := p.user(-985002, ptr("Deleted account"), now)
	report := func(reporter uuid.UUID, created string) {
		p.exec(`INSERT INTO moderation_reports (id, target_type, target_id, reporter_id, reason, created_at) VALUES ($1, 'SUBJECT_RESOURCE', $2, $3, 'SPAM', $4)`,
			uuid.New(), uuid.New(), reporter, instant(created))
	}
	report(stays, "2032-04-01T10:00:00Z")
	report(placeholder, "2032-04-02T10:00:00Z")
	report(placeholder, "2032-04-03T10:00:00Z")
	from, to := day("2032-04-01"), day("2032-04-03")
	period, err := stats.NewPeriod(from, to)
	if err != nil {
		t.Fatal(err)
	}
	// The source reports the placeholder as it finds it; the tab leaves it out.
	used, err := reports.Usage(context.Background(), period)
	if err != nil {
		t.Fatal(err)
	}
	if len(used.Users) != 2 {
		t.Fatalf("source users = %v, want the account and the placeholder", used.Users)
	}

	got, err := p.svc.features(context.Background(), admin, &from, &to)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Features) != 1 || got.Features[0] != (wire.AdminFeatureUsage{Feature: "REPORTS", Events: got.Features[0].Events, Users: 1}) ||
		got.Features[0].Events == nil || *got.Features[0].Events != 3 {
		t.Fatalf("features = %+v", got.Features)
	}
	if got.SocialUsers != 1 {
		t.Fatalf("socialUsers = %d, want 1", got.SocialUsers)
	}
}
