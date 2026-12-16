package activity

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

func date(s string) jsonx.LocalDate {
	d, err := jsonx.ParseLocalDate(s)
	if err != nil {
		panic(err)
	}
	return d
}

func instant(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestCalendar(t *testing.T) {
	cases := []struct{ day, week, firstFrom string }{
		{"2026-11-09", "2026-11-09", "2026-11-09"},
		{"2026-11-10", "2026-11-09", "2026-11-16"},
		{"2026-11-15", "2026-11-09", "2026-11-16"},
		{"2026-11-16", "2026-11-16", "2026-11-16"},
	}
	for _, c := range cases {
		if got := weekOfDay(date(c.day)); got != date(c.week) {
			t.Errorf("weekOf(%s) = %s", c.day, got)
		}
		if got := firstWeekFrom(date(c.day)); got != date(c.firstFrom) {
			t.Errorf("firstWeekFrom(%s) = %s", c.day, got)
		}
	}
	// Monday 00:00 in Moscow is still Sunday in UTC.
	if got := weekOf(instant("2026-11-15T21:00:00Z")); got != date("2026-11-16") {
		t.Error(got)
	}
	if got := weekOf(instant("2026-11-15T20:59:00Z")); got != date("2026-11-09") {
		t.Error(got)
	}
}

// The recorder over a fake week table (ActiveWeekRecorderTest).

type fakeWeeks struct {
	mu      sync.Mutex
	stored  map[jsonx.LocalDate][]uuid.UUID
	records []string
	loads   []jsonx.LocalDate
	fail    int
}

// recorderOver builds a recorder whose store is the fake: the SQL is never run.
func recorderOver(t *testing.T, f *fakeWeeks, c *testclock.Fake) *Recorder {
	t.Helper()
	return &Recorder{clock: c, weeks: f}
}

func TestRecorderReachesTheDatabaseOncePerWeek(t *testing.T) {
	f := &fakeWeeks{stored: map[jsonx.LocalDate][]uuid.UUID{}}
	c := testclock.At(instant("2026-11-11T09:00:00Z"))
	r := recorderOver(t, f, c)
	user, other := uuid.New(), uuid.New()
	for range 3 {
		mustRecord(t, r, user)
	}
	mustRecord(t, r, other)
	c.Set(instant("2026-11-15T20:59:00Z"))
	mustRecord(t, r, user)
	if !slices.Equal(f.loads, []jsonx.LocalDate{date("2026-11-09")}) || len(f.records) != 2 {
		t.Fatalf("%v %v", f.loads, f.records)
	}
}

func TestRecorderNewWeekStartsAtMoscowMonday(t *testing.T) {
	f := &fakeWeeks{stored: map[jsonx.LocalDate][]uuid.UUID{}}
	c := testclock.At(instant("2026-11-15T20:59:00Z"))
	r := recorderOver(t, f, c)
	user := uuid.New()
	mustRecord(t, r, user)
	c.Set(instant("2026-11-15T21:00:00Z"))
	mustRecord(t, r, user)
	mustRecord(t, r, user)
	want := []string{user.String() + " 2026-11-09", user.String() + " 2026-11-16"}
	if !slices.Equal(f.records, want) || !slices.Equal(f.loads, []jsonx.LocalDate{date("2026-11-09"), date("2026-11-16")}) {
		t.Fatalf("%v %v", f.records, f.loads)
	}
}

func TestRecorderAfterARestartSkipsRecordedAccounts(t *testing.T) {
	user, other := uuid.New(), uuid.New()
	f := &fakeWeeks{stored: map[jsonx.LocalDate][]uuid.UUID{date("2026-11-09"): {user}}}
	r := recorderOver(t, f, testclock.At(instant("2026-11-11T09:00:00Z")))
	mustRecord(t, r, user)
	mustRecord(t, r, other)
	if !slices.Equal(f.records, []string{other.String() + " 2026-11-09"}) {
		t.Fatal(f.records)
	}
}

func TestRecorderRetriesAFailedWrite(t *testing.T) {
	f := &fakeWeeks{stored: map[jsonx.LocalDate][]uuid.UUID{}, fail: 1}
	r := recorderOver(t, f, testclock.At(instant("2026-11-11T09:00:00Z")))
	user := uuid.New()
	if err := r.Record(context.Background(), user); err == nil {
		t.Fatal("no error")
	}
	mustRecord(t, r, user)
	mustRecord(t, r, user)
	if len(f.records) != 2 {
		t.Fatal(f.records)
	}
}

func TestRecorderWritesALateRequestWithoutReloadingThePastWeek(t *testing.T) {
	f := &fakeWeeks{stored: map[jsonx.LocalDate][]uuid.UUID{}}
	c := testclock.At(instant("2026-11-15T21:00:00Z"))
	r := recorderOver(t, f, c)
	user, other := uuid.New(), uuid.New()
	mustRecord(t, r, user)
	c.Set(instant("2026-11-15T20:59:00Z"))
	mustRecord(t, r, other)
	c.Set(instant("2026-11-15T21:00:00Z"))
	mustRecord(t, r, user)
	want := []string{user.String() + " 2026-11-16", other.String() + " 2026-11-09"}
	if !slices.Equal(f.records, want) || !slices.Equal(f.loads, []jsonx.LocalDate{date("2026-11-16")}) {
		t.Fatalf("%v %v", f.records, f.loads)
	}
}

func mustRecord(t *testing.T, r *Recorder, user uuid.UUID) {
	t.Helper()
	if err := r.Record(context.Background(), user); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeWeeks) recordWeek(_ context.Context, userID uuid.UUID, w jsonx.LocalDate) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records = append(f.records, userID.String()+" "+w.String())
	if f.fail > 0 {
		f.fail--
		return false, errors.New("synthetic")
	}
	return true, nil
}

func (f *fakeWeeks) usersIn(_ context.Context, w jsonx.LocalDate) ([]uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loads = append(f.loads, w)
	return f.stored[w], nil
}

// The hook (ActiveWeekFilterTest).

type hookModule struct{ r *Recorder }

func (h hookModule) Name() string           { return Name }
func (h hookModule) Routes(r *httpx.Router) {}
func (h hookModule) Jobs() []sched.Job      { return nil }
func (h hookModule) Hooks() []httpx.Hook {
	return []httpx.Hook{h.r.hook(slog.New(slog.DiscardHandler))}
}

func TestHookRecordsEveryCredential(t *testing.T) {
	f := &fakeWeeks{stored: map[jsonx.LocalDate][]uuid.UUID{}}
	r := recorderOver(t, f, testclock.At(instant("2026-11-11T09:00:00Z")))
	s := apitest.New(t, hookModule{r})
	bearer := s.Enroll(100001)
	agent, web := uuid.New(), uuid.New()
	s.Connections.Policy = func(*auth.Connection, string, string) auth.Decision { return auth.Allowed }
	s.Connections.Add("iwc_agent", &auth.Connection{UserID: agent, ConnectionID: uuid.New(), Client: "agent"})
	s.Connections.Add("iwc_web", &auth.Connection{UserID: web, ConnectionID: uuid.New(), Client: "web"})

	s.Do(t, http.MethodGet, "/api/users/me/privacy", nil)
	s.Do(t, http.MethodGet, "/api/users/me/privacy", nil, apitest.Bearer(100001))
	s.Do(t, http.MethodGet, "/api/users/me/privacy", nil, apitest.Authorization("Bearer iwc_agent"))
	s.Do(t, http.MethodGet, "/api/users/me/privacy", nil, apitest.Header("Cookie", "iw_client=iwc_web"))
	want := []string{bearer.String() + " 2026-11-09", agent.String() + " 2026-11-09", web.String() + " 2026-11-09"}
	if !slices.Equal(f.records, want) {
		t.Fatal(f.records)
	}
}

func TestHookFailureNeverFailsTheRequest(t *testing.T) {
	f := &fakeWeeks{stored: map[jsonx.LocalDate][]uuid.UUID{}, fail: 1}
	r := recorderOver(t, f, testclock.At(instant("2026-11-11T09:00:00Z")))
	s := apitest.New(t, hookModule{r})
	s.Router.For("test").Handle("GET /api/test", func(w http.ResponseWriter, _ *http.Request) error { return httpx.OK(w, "ok") })
	s.Enroll(100001)
	if res := s.Do(t, http.MethodGet, "/api/test", nil, apitest.Bearer(100001)); res.Status != http.StatusOK || len(f.records) != 1 {
		t.Fatalf("%d %v", res.Status, f.records)
	}
}

// PostgreSQL: the store, the last activity and the people statistics (ActivityPostgreSqlTest and its suites). The
// other features' parts of the last activity are read by fakes over their tables.

type pgParts struct{ d *db.DB }

func (p pgParts) one(ctx context.Context, sql string, userID uuid.UUID) (time.Time, bool, error) {
	var at *time.Time
	if err := p.d.Q(ctx).QueryRow(ctx, sql, userID).Scan(&at); err != nil || at == nil {
		return time.Time{}, false, err
	}
	return at.UTC(), true, nil
}

func (p pgParts) all(ctx context.Context, sql string) (map[uuid.UUID]time.Time, error) {
	rows, err := p.d.Q(ctx).Query(ctx, sql)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]time.Time{}
	var id uuid.UUID
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&id, &at}, func() error { out[id] = at.UTC(); return nil })
	return out, err
}

func (p pgParts) LastSeen(ctx context.Context, id uuid.UUID) (time.Time, bool, error) {
	return p.one(ctx, `SELECT MAX(last_seen_at) FROM client_installs WHERE user_id = $1`, id)
}
func (p pgParts) LastSeenByUser(ctx context.Context) (map[uuid.UUID]time.Time, error) {
	return p.all(ctx, `SELECT user_id, MAX(last_seen_at) FROM client_installs GROUP BY user_id`)
}
func (p pgParts) LastLogin(ctx context.Context, id uuid.UUID) (time.Time, bool, error) {
	return p.one(ctx, `SELECT MAX(last_login) FROM push_devices WHERE user_id = $1`, id)
}
func (p pgParts) LastLoginByUser(ctx context.Context) (map[uuid.UUID]time.Time, error) {
	return p.all(ctx, `SELECT user_id, MAX(last_login) FROM push_devices GROUP BY user_id`)
}
func (p pgParts) LastUsed(ctx context.Context, id uuid.UUID) (time.Time, bool, error) {
	return p.one(ctx, `SELECT MAX(last_used_at) FROM connections WHERE user_id = $1`, id)
}
func (p pgParts) LastUsedByUser(ctx context.Context) (map[uuid.UUID]time.Time, error) {
	return p.all(ctx, `SELECT user_id, MAX(last_used_at) FROM connections WHERE last_used_at IS NOT NULL GROUP BY user_id`)
}
func (p pgParts) AccountIDs(context.Context, []int) (map[uuid.UUID]struct{}, error) { return nil, nil }
func (p pgParts) Registrations(ctx context.Context, from, until time.Time) (map[uuid.UUID]time.Time, error) {
	rows, err := p.d.Q(ctx).Query(ctx, `SELECT id, created_at FROM users WHERE isu > 0 AND created_at >= $1 AND created_at < $2`, from, until)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]time.Time{}
	var id uuid.UUID
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&id, &at}, func() error { out[id] = at.UTC(); return nil })
	return out, err
}

type pgFixture struct {
	d     *db.DB
	m     *Module
	clock *testclock.Fake
}

var early = instant("2026-01-01T00:00:00Z")

func newPG(t *testing.T) *pgFixture {
	d := pgtest.New(t)
	c := testclock.At(instant("2026-11-18T09:00:00Z"))
	parts := pgParts{d}
	m := New(Deps{DB: d, Clock: c, Clients: parts, Devices: parts, Connections: parts, Users: parts})
	return &pgFixture{d: d, m: m, clock: c}
}

func (f *pgFixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.d.Q(context.Background()).Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (f *pgFixture) user(t *testing.T, isu int, createdAt time.Time) uuid.UUID {
	id := uuid.New()
	f.exec(t, `INSERT INTO users (id, isu, name, created_at) VALUES ($1, $2, 'Test User', $3)`, id, isu, createdAt)
	return id
}

func (f *pgFixture) clientSeen(t *testing.T, user uuid.UUID, at time.Time) {
	f.exec(t, `INSERT INTO client_installs (id, user_id, kind, instance_id, version, custom, first_seen_at, last_seen_at)
		VALUES ($1, $2, 'ANDROID', $3, '2.3.0', false, $4, $4)`, uuid.New(), user, uuid.New(), at)
}

func (f *pgFixture) deviceLogin(t *testing.T, user uuid.UUID, at time.Time) {
	f.exec(t, `INSERT INTO push_devices (id, user_id, fcm_token, device_name, last_login) VALUES ($1, $2, $3, 'Synthetic phone', $4)`,
		uuid.New(), user, "synthetic-fcm-"+uuid.NewString(), at)
}

func (f *pgFixture) connectionUsed(t *testing.T, user uuid.UUID, at *time.Time) {
	hash := uuid.New()
	f.exec(t, `INSERT INTO connections (id, user_id, client, name, scopes, token_hash, created_at, approved_at, last_used_at)
		VALUES ($1, $2, 'AGENT', 'Synthetic agent', 'sport', $3, $4, $4, $5)`,
		uuid.New(), user, (hash.String() + hash.String())[:64], early, at)
}

func (f *pgFixture) activeIn(t *testing.T, user uuid.UUID, weeks ...string) {
	for _, w := range weeks {
		f.exec(t, `INSERT INTO stats_user_active_weeks (user_id, week_start) VALUES ($1, CAST($2 AS date))`, user, w)
	}
}

func period(t *testing.T, from, to string) stats.Period {
	p, err := stats.NewPeriod(date(from), date(to))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func ptrTime(t time.Time) *time.Time { return &t }

func TestStoreWeeks(t *testing.T) {
	f := newPG(t)
	s := f.m.recorder.weeks.(*store)
	ctx := context.Background()
	w1, w2, w3 := date("2026-11-02"), date("2026-11-09"), date("2026-11-16")
	if _, ok, err := s.firstWeek(ctx); ok || err != nil {
		t.Fatal(ok, err)
	}
	user, other := f.user(t, 967101, early), f.user(t, 967102, early)
	for _, c := range []struct {
		user uuid.UUID
		w    jsonx.LocalDate
		new  bool
	}{{user, w2, true}, {user, w2, false}, {other, w2, true}, {other, w1, true}} {
		if got, err := s.recordWeek(ctx, c.user, c.w); got != c.new || err != nil {
			t.Fatal(got, err)
		}
	}
	in2, _ := s.usersIn(ctx, w2)
	in1, _ := s.usersIn(ctx, w1)
	in3, _ := s.usersIn(ctx, w3)
	if len(in2) != 2 || !slices.Equal(in1, []uuid.UUID{other}) || len(in3) != 0 {
		t.Fatal(in2, in1, in3)
	}
	if first, ok, _ := s.firstWeek(ctx); !ok || first != w1 {
		t.Fatal(first)
	}
}

func TestStoreCohorts(t *testing.T) {
	f := newPG(t)
	s := &store{db: f.d}
	ctx := context.Background()
	w1, w2, w3 := date("2026-11-02"), date("2026-11-09"), date("2026-11-16")
	e, l, al, del, out := f.user(t, 967111, early), f.user(t, 967112, early), f.user(t, 967113, early), f.user(t, 967114, early), f.user(t, 967115, early)
	f.activeIn(t, e, "2026-11-02", "2026-11-09", "2026-11-16")
	f.activeIn(t, l, "2026-11-02", "2026-11-09")
	f.activeIn(t, al, "2026-11-09", "2026-11-16")
	f.activeIn(t, del, "2026-11-16")
	f.activeIn(t, out, "2026-11-02", "2026-11-09", "2026-11-16")
	f.exec(t, `DELETE FROM users WHERE id = $1`, del)
	counts, err := s.countByCohort(ctx, map[uuid.UUID]jsonx.LocalDate{e: w1, l: w2, al: w2, del: w2})
	if err != nil {
		t.Fatal(err)
	}
	want := map[cohortWeek]int64{{w1, w1}: 1, {w1, w2}: 1, {w1, w3}: 1, {w2, w2}: 2, {w2, w3}: 1}
	if !reflect.DeepEqual(counts, want) {
		t.Fatal(counts)
	}
	if empty, err := s.countByCohort(ctx, nil); len(empty) != 0 || err != nil {
		t.Fatal(empty, err)
	}
}

func TestRecorderOverPostgres(t *testing.T) {
	f := newPG(t)
	user := f.user(t, 967121, early)
	for range 2 {
		mustRecord(t, f.m.recorder, user)
	}
	fresh := New(Deps{DB: f.d, Clock: f.clock})
	mustRecord(t, fresh.recorder, user)
	in, _ := (&store{db: f.d}).usersIn(context.Background(), date("2026-11-16"))
	if !slices.Equal(in, []uuid.UUID{user}) {
		t.Fatal(in)
	}
}

func TestLastSeenIsTheLatestPart(t *testing.T) {
	f := newPG(t)
	ctx := context.Background()
	at := instant("2026-11-10T09:00:00Z")
	byClient, byDevice, byConnection, quiet := f.user(t, 967001, early), f.user(t, 967002, early), f.user(t, 967003, early), f.user(t, 967004, early)
	f.clientSeen(t, byClient, at.Add(-time.Minute))
	f.clientSeen(t, byClient, at.Add(-2*time.Hour))
	f.deviceLogin(t, byClient, at.Add(-time.Hour))
	f.connectionUsed(t, byClient, ptrTime(at.Add(-10*time.Minute)))
	f.deviceLogin(t, byDevice, at)
	f.clientSeen(t, byDevice, at.Add(-time.Minute))
	f.connectionUsed(t, byConnection, ptrTime(at.Add(time.Minute)))
	f.connectionUsed(t, byConnection, nil)
	f.deviceLogin(t, byConnection, at)
	f.connectionUsed(t, quiet, nil)

	for user, want := range map[uuid.UUID]time.Time{byClient: at.Add(-time.Minute), byDevice: at, byConnection: at.Add(time.Minute)} {
		got, ok, err := f.m.lastSeen.LastSeen(ctx, user)
		if err != nil || !ok || !got.Equal(want) {
			t.Errorf("%v %t %v, want %v", got, ok, err, want)
		}
	}
	if _, ok, err := f.m.lastSeen.LastSeen(ctx, quiet); ok || err != nil {
		t.Error(ok, err)
	}
	all, err := f.m.lastSeen.all(ctx)
	if err != nil || len(all) != 3 || !all[byConnection].Equal(at.Add(time.Minute)) {
		t.Fatal(all, err)
	}

	deleted := f.user(t, 967011, early)
	f.clientSeen(t, deleted, at)
	f.connectionUsed(t, deleted, &at)
	f.exec(t, `DELETE FROM users WHERE id = $1`, deleted)
	if _, ok, _ := f.m.lastSeen.LastSeen(ctx, deleted); ok {
		t.Error("a deleted account is seen")
	}
}

var now = instant("2026-11-18T09:00:00Z")

const today = "2026-11-18"

func TestActivePeopleInRollingWindows(t *testing.T) {
	f := newPG(t)
	ctx := context.Background()
	day := 24 * time.Hour
	p := period(t, today, today)
	todayU, thisWeek, thisMonth, edge, gone := f.user(t, 967201, early), f.user(t, 967202, early), f.user(t, 967203, early), f.user(t, 967204, early), f.user(t, 967205, early)
	f.clientSeen(t, todayU, now.Add(-2*time.Hour))
	f.deviceLogin(t, todayU, now.Add(-10*day))
	f.connectionUsed(t, todayU, ptrTime(now.Add(-3*day)))
	f.deviceLogin(t, thisWeek, now.Add(-3*day))
	f.connectionUsed(t, thisMonth, ptrTime(now.Add(-20*day)))
	f.deviceLogin(t, edge, now.Add(-30*day))
	f.clientSeen(t, gone, now.Add(-30*day-time.Second))

	got, err := f.m.statistics.People(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Active != (ports.ActivePeople{Active1d: 1, Active7d: 2, Active30d: 4}) {
		t.Fatalf("%+v", got.Active)
	}
	want := map[uuid.UUID]struct{}{todayU: {}, thisWeek: {}, thisMonth: {}, edge: {}}
	if !reflect.DeepEqual(got.ActiveIn30Days, want) {
		t.Fatal(got.ActiveIn30Days)
	}
}

func TestHistoryIsTheLast90Days(t *testing.T) {
	f := newPG(t)
	ctx := context.Background()
	s := &store{db: f.d}
	row := ports.ActivePeople{Active1d: 1, Active7d: 2, Active30d: 3}
	td := date(today)
	for _, d := range []int{-91, -90, -1, -40} {
		if _, err := s.insertDay(ctx, td.AddDays(d), row); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.m.statistics.People(ctx, period(t, today, today))
	if err != nil {
		t.Fatal(err)
	}
	want := []ports.PeopleDay{{Day: td.AddDays(-90), Active: row}, {Day: td.AddDays(-40), Active: row}, {Day: td.AddDays(-1), Active: row}}
	if !reflect.DeepEqual(got.History, want) {
		t.Fatalf("%+v", got.History)
	}
}

func i64(v int64) *int64 { return &v }

func TestCohorts(t *testing.T) {
	f := newPG(t)
	ctx := context.Background()
	// Monday 00:30 Moscow, still Sunday in UTC: the week of 2026-10-19.
	mondayEarly := f.user(t, 967401, instant("2026-10-18T21:30:00Z"))
	// Sunday 23:30 Moscow: the last minutes of the same week.
	f.user(t, 967402, instant("2026-10-25T20:30:00Z"))
	// Sunday 23:30 Moscow a week earlier: the week of 2026-10-12, before the period.
	before := f.user(t, 967403, instant("2026-10-18T20:30:00Z"))
	deleted := f.user(t, 967404, instant("2026-10-20T09:00:00Z"))
	young := f.user(t, 967405, instant("2026-11-10T09:00:00Z"))
	second := f.user(t, 967406, instant("2026-10-27T09:00:00Z"))

	f.clientSeen(t, mondayEarly, instant("2026-11-03T09:00:00Z"))
	f.clientSeen(t, before, now)
	f.clientSeen(t, deleted, now)
	f.clientSeen(t, young, now)
	f.deviceLogin(t, second, instant("2026-11-04T09:00:00Z"))

	f.activeIn(t, mondayEarly, "2026-11-02", "2026-11-09", "2026-11-16")
	f.activeIn(t, second, "2026-11-02")
	f.activeIn(t, young, "2026-11-09", "2026-11-16")
	f.activeIn(t, before, "2026-11-02")
	f.activeIn(t, deleted, "2026-11-02", "2026-11-09")
	// Deleted as account deletion does it: the rows go and a placeholder keeps the registration time; the
	// placeholder is no account.
	f.exec(t, `DELETE FROM users WHERE id = $1`, deleted)
	f.user(t, -967404, instant("2026-10-20T09:00:00Z"))

	got, err := f.m.statistics.People(ctx, period(t, "2026-10-19", today))
	if err != nil {
		t.Fatal(err)
	}
	wantRetention := []ports.RetentionCohort{
		{WeekStart: date("2026-10-19"), Size: 2, Retained: []int64{1, 1, 0}},
		{WeekStart: date("2026-10-26"), Size: 1, Retained: []int64{1, 0}},
		{WeekStart: date("2026-11-02"), Size: 0, Retained: []int64{0}},
		// Its youngest account could have registered two and a half days ago: too young for week 1.
		{WeekStart: date("2026-11-09"), Size: 1, Retained: []int64{}},
		{WeekStart: date("2026-11-16"), Size: 0, Retained: []int64{}},
	}
	if !reflect.DeepEqual(got.Retention, wantRetention) {
		t.Fatalf("%+v", got.Retention)
	}
	wantClassic := []ports.ClassicCohort{
		// Collection started in the week of 2026-11-02: the weeks before it are unknown, not zero.
		{WeekStart: date("2026-10-19"), Size: 2, Active: []*int64{nil, nil, i64(1), i64(1)}},
		{WeekStart: date("2026-10-26"), Size: 1, Active: []*int64{nil, i64(1), i64(0)}},
		{WeekStart: date("2026-11-02"), Size: 0, Active: []*int64{i64(0), i64(0)}},
		{WeekStart: date("2026-11-09"), Size: 1, Active: []*int64{i64(1)}},
		// The current week is not finished.
		{WeekStart: date("2026-11-16"), Size: 0, Active: []*int64{}},
	}
	if !reflect.DeepEqual(got.ClassicRetention, wantClassic) {
		t.Fatalf("%s", show(got.ClassicRetention))
	}
	if _, ok := got.ActiveIn30Days[deleted]; ok {
		t.Fatal("a deleted account is active")
	}
	// A cohort week whose Monday is before the period is not shown, even when the period starts in that week.
	got, _ = f.m.statistics.People(ctx, period(t, "2026-10-13", today))
	if got.Retention[0].WeekStart != date("2026-10-19") {
		t.Fatal(got.Retention[0].WeekStart)
	}
}

func show(cs []ports.ClassicCohort) string {
	s := ""
	for _, c := range cs {
		s += c.WeekStart.String() + " ["
		for _, a := range c.Active {
			if a == nil {
				s += "nil "
			} else {
				s += time.Duration(*a).String() + " "
			}
		}
		s += "] "
	}
	return s
}

func TestAtMost26Cohorts(t *testing.T) {
	f := newPG(t)
	ctx := context.Background()
	got, err := f.m.statistics.People(ctx, period(t, "2026-01-01", today))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Retention) != 26 || got.Retention[0].WeekStart != date("2026-05-25") || got.Retention[25].WeekStart != date("2026-11-16") ||
		len(got.Retention[0].Retained) != 12 || len(got.ClassicRetention[0].Active) != 25 {
		t.Fatalf("%+v", got.Retention)
	}
	for _, a := range got.ClassicRetention[0].Active {
		if a != nil {
			t.Fatal("nothing was collected yet")
		}
	}
	var r, c []jsonx.LocalDate
	for i := range got.Retention {
		r = append(r, got.Retention[i].WeekStart)
		c = append(c, got.ClassicRetention[i].WeekStart)
	}
	if !slices.Equal(r, c) {
		t.Fatal(r, c)
	}
	got, _ = f.m.statistics.People(ctx, period(t, "2026-11-17", today))
	if len(got.Retention) != 0 || got.Retention == nil {
		t.Fatalf("%+v", got.Retention)
	}
}

func TestNightlyWritesYesterdayOnce(t *testing.T) {
	f := newPG(t)
	ctx := context.Background()
	user := f.user(t, 967301, early)
	f.clientSeen(t, user, now.Add(-time.Hour))
	night := instant("2026-11-18T21:20:00Z")
	f.clock.Set(night)
	expected, err := f.m.statistics.People(ctx, period(t, today, today))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.m.statistics.Nightly(ctx); err != nil {
		t.Fatal(err)
	}
	other := f.user(t, 967302, early)
	f.deviceLogin(t, other, night)
	f.clock.Set(night.Add(10 * time.Hour))
	if err := f.m.statistics.Nightly(ctx); err != nil {
		t.Fatal(err)
	}
	s := &store{db: f.d}
	days, _ := s.daysSince(ctx, date(today))
	if !reflect.DeepEqual(days, []ports.PeopleDay{{Day: date(today), Active: expected.Active}}) || expected.Active.Active1d < 1 {
		t.Fatalf("%+v %+v", days, expected.Active)
	}
	f.clock.Set(night.Add(24 * time.Hour))
	if err := f.m.statistics.Nightly(ctx); err != nil {
		t.Fatal(err)
	}
	days, _ = s.daysSince(ctx, date(today))
	var got []string
	for _, d := range days {
		got = append(got, d.Day.String())
	}
	sort.Strings(got)
	if !slices.Equal(got, []string{"2026-11-18", "2026-11-19"}) {
		t.Fatal(got)
	}
}
