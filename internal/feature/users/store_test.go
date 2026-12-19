package users

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestConcurrentFirstRegistrationsResolveOneCompleteIdentity(t *testing.T) {
	f := setup(t)
	const n = 8
	ids := make([]uuid.UUID, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Go(func() {
			<-start
			ids[i], errs[i] = f.s.ResolveIDByISU(context.Background(), 961201)
		})
	}
	close(start)
	wg.Wait()
	for i := range n {
		if errs[i] != nil || ids[i] != ids[0] {
			t.Fatalf("%v %v", ids, errs)
		}
	}
	var users, settings, orphans int
	f.scalar(t, &users, `SELECT count(*) FROM users WHERE isu = 961201`)
	f.scalar(t, &settings, `SELECT count(*) FROM user_settings WHERE user_id = $1`, ids[0])
	f.scalar(t, &orphans, `SELECT count(*) FROM user_settings s WHERE NOT EXISTS (SELECT 1 FROM users u WHERE u.id = s.user_id)`)
	if users != 1 || settings != 1 || orphans != 0 {
		t.Fatalf("%d %d %d", users, settings, orphans)
	}
	settingsOfWinner, err := f.s.PrivacySettings(context.Background(), ids[0])
	if err != nil || settingsOfWinner.BirthdayVisibility == nil || *settingsOfWinner.BirthdayVisibility != wire.SharingVisibilityFriends {
		t.Fatalf("new account: %+v, %v", settingsOfWinner, err)
	}
	// Registered is not enrolled.
	if _, ok, err := f.s.EnrolledIDByISU(context.Background(), 961201); ok || err != nil {
		t.Fatal(ok, err)
	}
	var created time.Time
	f.scalar(t, &created, `SELECT created_at FROM users WHERE id = $1`, ids[0])
	if !created.Equal(now) {
		t.Fatal(created)
	}
}

func TestARepeatRegistrationKeepsTheIdentityAndItsSettings(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id, err := f.s.ResolveIDByISU(ctx, 961202)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE user_settings SET schedule_visibility = 'NOBODY', sport_visibility = 'ALL', auto_sign_limit = 4 WHERE user_id = $1`, id)
	f.clock.Advance(time.Hour)
	again, err := f.s.ResolveIDByISU(ctx, 961202)
	if err != nil || again != id {
		t.Fatal(again, err)
	}
	var schedule, sport string
	var limit int
	f.scalar(t, &schedule, `SELECT schedule_visibility FROM user_settings WHERE user_id = $1`, id)
	f.scalar(t, &sport, `SELECT sport_visibility FROM user_settings WHERE user_id = $1`, id)
	f.scalar(t, &limit, `SELECT auto_sign_limit FROM user_settings WHERE user_id = $1`, id)
	var created time.Time
	f.scalar(t, &created, `SELECT created_at FROM users WHERE id = $1`, id)
	if schedule != "NOBODY" || sport != "ALL" || limit != 4 || !created.Equal(now) {
		t.Fatal(schedule, sport, limit, created)
	}
}

func TestAUserWithoutSettingsIsCompletedAndReadsTheDefaults(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := f.insert(t, 961203, userOpts{withoutConfig: true, notEnrolled: true})
	u, err := f.s.User(ctx, id)
	want := wire.UserPrivacySettings{ScheduleVisibility: wire.SharingVisibilityFriends, SportVisibility: wire.SharingVisibilityFriends,
		FriendsVisibility: wire.SharingVisibilityAll}
	if err != nil || u.Privacy != want {
		t.Fatalf("%+v %v", u.Privacy, err)
	}
	resolved, err := f.s.ResolveIDByISU(ctx, 961203)
	if err != nil || resolved != id {
		t.Fatal(resolved, err)
	}
	var settings int
	f.scalar(t, &settings, `SELECT count(*) FROM user_settings WHERE user_id = $1`, id)
	if settings != 1 {
		t.Fatal(settings)
	}
	if u, _ := f.s.User(ctx, id); u.Privacy != want {
		t.Fatalf("%+v", u.Privacy)
	}
}

func TestEnrollSetsTheTimeOnceAndAVersionOnlyWhenGiven(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := f.insert(t, 961204, userOpts{notEnrolled: true})
	two := 2
	if err := f.s.Enroll(ctx, id, &two); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Hour)
	if err := f.s.Enroll(ctx, id, nil); err != nil {
		t.Fatal(err)
	}
	var enrolled time.Time
	var version int
	f.scalar(t, &enrolled, `SELECT enrolled_at FROM users WHERE id = $1`, id)
	f.scalar(t, &version, `SELECT consent_version FROM users WHERE id = $1`, id)
	if !enrolled.Equal(now) || version != 2 {
		t.Fatal(enrolled, version)
	}
	if got, ok, err := f.s.EnrolledIDByISU(ctx, 961204); !ok || got != id || err != nil {
		t.Fatal(got, ok, err)
	}
}

func TestReadersAndLocks(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := f.insert(t, 961205, userOpts{name: "Synthetic user", birthday: str("03-12")})
	f.insert(t, 961206, userOpts{})
	missing := uuid.New()
	if _, err := f.s.User(ctx, missing); apierr.From(err).Code != apierr.NotFound || apierr.From(err).Message != "User not found with ID: "+missing.String() {
		t.Fatal(err)
	}
	if _, err := f.s.UserByISU(ctx, 1); apierr.From(err).Message != "User not found with isu: 1" {
		t.Fatal(err)
	}
	if _, err := f.s.ISUOf(ctx, missing); apierr.From(err).Code != apierr.NotFound {
		t.Fatal(err)
	}
	if isu, err := f.s.ISUOf(ctx, id); isu != 961205 || err != nil {
		t.Fatal(isu, err)
	}
	if _, ok, err := f.s.FindISUByID(ctx, missing); ok || err != nil {
		t.Fatal(ok, err)
	}
	if u, err := f.s.FindByID(ctx, missing); u != nil || err != nil {
		t.Fatal(u, err)
	}
	u, err := f.s.FindByISU(ctx, 961205)
	if err != nil || u == nil || value(u.Name) != "Synthetic user" || value(u.Birthday) != "03-12" || u.Groups == nil || !u.CreatedAt.Equal(now) {
		t.Fatalf("%+v %v", u, err)
	}
	found, err := f.s.UsersByISUs(ctx, []int{961206, 961205, 1})
	if err != nil || len(found) != 2 {
		t.Fatal(found, err)
	}
	if found, err := f.s.UsersByISUs(ctx, nil); err != nil || len(found) != 0 {
		t.Fatal(found, err)
	}
	// A lock needs the caller's transaction.
	if _, err := f.s.LockByID(ctx, id); err == nil {
		t.Fatal("locked outside a transaction")
	}
	err = f.d.InTx(ctx, func(ctx context.Context) error {
		if ok, err := f.s.LockByID(ctx, id); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if ok, err := f.s.LockByID(ctx, missing); ok || err != nil {
			t.Fatal(ok, err)
		}
		if got, ok, err := f.s.LockByISU(ctx, 961205); got != id || !ok || err != nil {
			t.Fatal(got, ok, err)
		}
		if _, ok, err := f.s.LockByISU(ctx, 1); ok || err != nil {
			t.Fatal(ok, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestStoredGroupsComeHighestCourseFirstThenByName(t *testing.T) {
	f := setup(t)
	id := f.insert(t, 961207, userOpts{})
	f.exec(t, `INSERT INTO qualifications (code, name) VALUES (1, 'Synthetic')`)
	f.exec(t, `INSERT INTO faculties (id, name, short_name) VALUES (1, 'Synthetic', 'SYN')`)
	for _, g := range []struct {
		name   string
		course int
	}{{"B1", 1}, {"A1", 1}, {"C3", 3}, {"A2", 2}} {
		gid := uuid.New()
		f.exec(t, `INSERT INTO study_groups (id, name, course, qualification_id, faculty_id) VALUES ($1, $2, $3, 1, 1)`, gid, g.name, g.course)
		f.exec(t, `INSERT INTO user_study_groups (user_id, group_id) VALUES ($1, $2)`, id, gid)
	}
	if got := f.groupNames(t, id); got != "C3,A2,A1,B1" {
		t.Fatal(got)
	}
	u, _ := f.s.User(context.Background(), id)
	if u.Groups[0] != (wire.GroupData{Name: "C3", Course: 3, FacultyShortName: "SYN"}) {
		t.Fatalf("%+v", u.Groups[0])
	}
}

func day(t *testing.T, s string) jsonx.LocalDate {
	t.Helper()
	d, err := jsonx.ParseLocalDate(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func instant(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (f *fixture) placeholder(t *testing.T, isu int, created time.Time) uuid.UUID {
	t.Helper()
	return f.insert(t, isu, userOpts{name: "Deleted account", createdAt: created})
}

func counts(all, friends, nobody int64) map[wire.SharingVisibility]int64 {
	return map[wire.SharingVisibility]int64{wire.SharingVisibilityAll: all, wire.SharingVisibilityFriends: friends, wire.SharingVisibilityNobody: nobody}
}

func same(a, b map[wire.SharingVisibility]int64) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestAccountsAndPrivacyCountsLeavePlaceholdersOut(t *testing.T) {
	f := setup(t)
	statistics := f.m.Statistics()
	ctx := context.Background()
	f.insert(t, 984700, userOpts{})
	open := f.insert(t, 984701, userOpts{})
	f.setAudiences(t, open, wire.SharingVisibilityAll, wire.SharingVisibilityNobody, wire.SharingVisibilityFriends)
	placeholder := f.placeholder(t, -984700, now)
	f.setAudiences(t, placeholder, wire.SharingVisibilityNobody, wire.SharingVisibilityNobody, wire.SharingVisibilityNobody)
	got, err := statistics.Stats(ctx)
	if err != nil || got.Accounts != 2 || !same(got.Privacy.Schedule, counts(1, 1, 0)) || !same(got.Privacy.Sport, counts(0, 1, 1)) ||
		!same(got.Privacy.Friends, counts(1, 1, 0)) {
		t.Fatalf("%+v %v", got, err)
	}
	if n, err := statistics.Accounts(ctx); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := statistics.CreatedSince(ctx, now); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if n, _ := statistics.CreatedSince(ctx, now.Add(time.Second)); n != 0 {
		t.Fatal(n)
	}
}

func TestGrowthCountsAccountsByTheMoscowDayTheyRegistered(t *testing.T) {
	f := setup(t)
	period, err := stats.NewPeriod(day(t, "2032-03-01"), day(t, "2032-03-03"))
	if err != nil {
		t.Fatal(err)
	}
	f.insert(t, 984710, userOpts{createdAt: instant(t, "2032-02-29T20:59:59Z")})
	f.insert(t, 984711, userOpts{createdAt: instant(t, "2032-02-29T21:00:00Z")})
	f.insert(t, 984712, userOpts{createdAt: instant(t, "2032-03-03T20:59:59Z")})
	f.insert(t, 984713, userOpts{createdAt: instant(t, "2032-03-03T21:00:00Z")})
	f.placeholder(t, -984710, instant(t, "2032-02-29T12:00:00Z"))
	f.placeholder(t, -984711, instant(t, "2032-03-02T12:00:00Z"))
	growth, err := f.m.Statistics().Growth(context.Background(), period)
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(growth.Created, func(i, j int) bool { return growth.Created[i].Day.String() < growth.Created[j].Day.String() })
	if growth.Before != 1 || len(growth.Created) != 2 || growth.Created[0] != (stats.DayCount{Day: day(t, "2032-03-01"), Count: 1}) ||
		growth.Created[1] != (stats.DayCount{Day: day(t, "2032-03-03"), Count: 1}) {
		t.Fatalf("%+v", growth)
	}
}

func TestRegistrationsAndAccountIDsLeavePlaceholdersOut(t *testing.T) {
	f := setup(t)
	statistics := f.m.Statistics()
	ctx := context.Background()
	inside := f.insert(t, 984720, userOpts{createdAt: instant(t, "2032-03-01T10:00:00Z")})
	f.insert(t, 984721, userOpts{createdAt: instant(t, "2032-03-02T10:00:00Z")})
	placeholder := f.placeholder(t, -984720, instant(t, "2032-03-01T11:00:00Z"))
	regs, err := statistics.Registrations(ctx, instant(t, "2032-03-01T00:00:00Z"), instant(t, "2032-03-02T10:00:00Z"))
	if err != nil || len(regs) != 1 || !regs[inside].Equal(instant(t, "2032-03-01T10:00:00Z")) {
		t.Fatal(regs, err)
	}
	if ids, err := statistics.AccountIDs(ctx, []int{984720, -984720, 984729}); err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	} else if _, ok := ids[inside]; !ok {
		t.Fatal(ids)
	}
	if ids, err := statistics.AccountIDs(ctx, nil); err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
	among, err := statistics.AccountsAmong(ctx, map[uuid.UUID]struct{}{inside: {}, placeholder: {}, uuid.New(): {}})
	if _, ok := among[inside]; err != nil || len(among) != 1 || !ok {
		t.Fatal(among, err)
	}
	if among, err := statistics.AccountsAmong(ctx, nil); err != nil || len(among) != 0 {
		t.Fatal(among, err)
	}
}

func TestAccountsGoByTheirHighestCourseGroup(t *testing.T) {
	f := setup(t)
	f.exec(t, `INSERT INTO qualifications (code, name) VALUES (984730, 'Synthetic qualification')`)
	f.exec(t, `INSERT INTO faculties (id, name, short_name) VALUES (984730, 'Synthetic faculty one', 'SF1'), (984731, 'Synthetic faculty two', 'SF2')`)
	newGroup := func(name string, course int, faculty int) uuid.UUID {
		id := uuid.New()
		f.exec(t, `INSERT INTO study_groups (id, name, course, qualification_id, faculty_id) VALUES ($1, $2, $3, 984730, $4)`, id, name, course, faculty)
		return id
	}
	member := func(user, group uuid.UUID) {
		f.exec(t, `INSERT INTO user_study_groups (user_id, group_id) VALUES ($1, $2)`, user, group)
	}
	firstYear := newGroup("S0000", 1, 984730)
	thirdYear := newGroup("S2000", 3, 984731)
	// A student who moved on: the highest course decides, so SF2 and the third course.
	movedOn := f.insert(t, 984730, userOpts{})
	member(movedOn, firstYear)
	member(movedOn, thirdYear)
	freshman := f.insert(t, 984731, userOpts{})
	member(freshman, firstYear)
	withoutGroup := f.insert(t, 984732, userOpts{})
	f.placeholder(t, -984730, now)
	got, err := f.m.Statistics().Groups(context.Background(), map[uuid.UUID]struct{}{movedOn: {}, withoutGroup: {}, uuid.New(): {}})
	if err != nil {
		t.Fatal(err)
	}
	sf1, sf2 := "SF1", "SF2"
	one, two := "Synthetic faculty one", "Synthetic faculty two"
	want := []ports.FacultyAccounts{
		{ShortName: &sf1, Name: &one, Accounts: 1, Selected: 0},
		{ShortName: &sf2, Name: &two, Accounts: 1, Selected: 1},
		{Accounts: 1, Selected: 1},
	}
	if len(got.Faculties) != 3 {
		t.Fatalf("%+v", got.Faculties)
	}
	for i, w := range want {
		g := got.Faculties[i]
		if value(g.ShortName) != value(w.ShortName) || value(g.Name) != value(w.Name) || g.Accounts != w.Accounts || g.Selected != w.Selected {
			t.Errorf("faculty %d: %+v", i, g)
		}
	}
	course := func(c ports.CourseAccounts) string {
		if c.Course == nil {
			return "nil"
		}
		return string(rune('0' + *c.Course))
	}
	if len(got.Courses) != 3 || course(got.Courses[2]) != "nil" || got.Courses[2].Accounts != 1 || got.Courses[2].Selected != 1 {
		t.Fatalf("%+v", got.Courses)
	}
	var sum int64
	for _, c := range got.Courses {
		sum += c.Accounts
		switch course(c) {
		case "1":
			if c.Accounts != 1 || c.Selected != 0 {
				t.Errorf("%+v", c)
			}
		case "3":
			if c.Accounts != 1 || c.Selected != 1 {
				t.Errorf("%+v", c)
			}
		}
	}
	if sum != 3 {
		t.Fatal(sum)
	}
}

func TestAdminRowsAndRoleGrants(t *testing.T) {
	f := setup(t)
	statistics := f.m.Statistics()
	ctx := context.Background()
	a := f.insert(t, 984741, userOpts{name: "Synthetic one"})
	b := f.insert(t, 984740, userOpts{})
	rows, err := statistics.SummaryRowsByISU(ctx, []int{984740, 984741, 1})
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	if rows, err := statistics.SummaryRows(ctx, []uuid.UUID{a}); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	graph, err := statistics.GraphRows(ctx)
	if err != nil || len(graph) != 2 {
		t.Fatal(graph, err)
	}
	if id, ok, err := statistics.IDByISU(ctx, 984741); id != a || !ok || err != nil {
		t.Fatal(id, ok, err)
	}
	if n, err := statistics.Grant(ctx, a, wire.UserRoleAdmin, now); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := statistics.Grant(ctx, a, wire.UserRoleAdmin, now); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	if roles, err := statistics.RoleIDsOf(ctx, []uuid.UUID{a, b}); err != nil || len(roles) != 1 {
		t.Fatal(roles, err)
	}
	if n, err := statistics.Revoke(ctx, a, wire.UserRoleAdmin); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if roles, _ := f.s.RolesOf(ctx, a); len(roles) != 0 {
		t.Fatal(roles)
	}
}

// The admin user list (Kotlin AdminUserSearchRepository): an ISU prefix, a part of the name or of a stored group
// name ignoring case, `%` and `_` literal; role and restricted narrow it; newest first; the total counts the list.
func TestAdminSearch(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	statistics := f.m.Statistics()
	at := func(minutes int) time.Time { return now.Add(time.Duration(minutes) * time.Minute) }
	anna := f.insert(t, 984801, userOpts{name: "Synthetic Anna", createdAt: at(1)})
	boris := f.insert(t, 984802, userOpts{name: "Synthetic Boris 100%", createdAt: at(2)})
	vera := f.insert(t, 975803, userOpts{name: "Synthetic_Vera", createdAt: at(3)})
	nameless := f.insert(t, 975804, userOpts{createdAt: at(4)})
	f.exec(t, `INSERT INTO qualifications (code, name) VALUES (984800, 'Synthetic')`)
	f.exec(t, `INSERT INTO faculties (id, name, short_name) VALUES (984800, 'Synthetic', 'SYN')`)
	group := uuid.New()
	f.exec(t, `INSERT INTO study_groups (id, name, course, qualification_id, faculty_id) VALUES ($1, 'P3215', 3, 984800, 984800)`, group)
	f.exec(t, `INSERT INTO user_study_groups (user_id, group_id) VALUES ($1, $2)`, nameless, group)
	f.exec(t, `INSERT INTO user_roles (user_id, role, granted_at) VALUES ($1, 'MODERATOR', $2)`, boris, now)

	search := func(text string, role *wire.UserRole, restricted *bool, restrictedIDs []uuid.UUID, limit int,
		offset int64) ([]uuid.UUID, int64) {
		t.Helper()
		s := ports.UserSearch{Role: role, Restricted: restricted, RestrictedIDs: restrictedIDs, Limit: limit, Offset: offset}
		if text != "" {
			// The pattern as the admin half builds it from the trimmed, lowered text.
			pattern := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(text) + "%"
			s.Pattern = &pattern
			if strings.Trim(text, "0123456789") == "" {
				s.ISUPrefix = text + "%"
			}
		}
		rows, total, err := statistics.Search(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]uuid.UUID, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		return ids, total
	}
	moderator := wire.UserRoleModerator
	yes, no := true, false
	for _, c := range []struct {
		name       string
		text       string
		role       *wire.UserRole
		restricted *bool
		ids        []uuid.UUID
		limit      int
		offset     int64
		want       []uuid.UUID
		total      int64
	}{
		{name: "everybody newest first", limit: 20, want: []uuid.UUID{nameless, vera, boris, anna}, total: 4},
		{name: "a page", limit: 2, offset: 1, want: []uuid.UUID{vera, boris}, total: 4},
		{name: "ISU prefix", text: "9848", limit: 20, want: []uuid.UUID{boris, anna}, total: 2},
		{name: "name part", text: "anna", limit: 20, want: []uuid.UUID{anna}, total: 1},
		{name: "group name", text: "p32", limit: 20, want: []uuid.UUID{nameless}, total: 1},
		{name: "literal percent", text: "100%", limit: 20, want: []uuid.UUID{boris}, total: 1},
		{name: "literal underscore", text: "c_v", limit: 20, want: []uuid.UUID{vera}, total: 1},
		{name: "underscore is no wildcard", text: "c_a", limit: 20, want: []uuid.UUID{}, total: 0},
		{name: "role", role: &moderator, limit: 20, want: []uuid.UUID{boris}, total: 1},
		{name: "restricted", restricted: &yes, ids: []uuid.UUID{anna, vera}, limit: 20, want: []uuid.UUID{vera, anna}, total: 2},
		{name: "not restricted", restricted: &no, ids: []uuid.UUID{anna, vera}, limit: 20, want: []uuid.UUID{nameless, boris}, total: 2},
		{name: "nobody restricted", restricted: &yes, limit: 20, want: []uuid.UUID{}, total: 0},
		{name: "all filters", text: "synthetic", role: &moderator, restricted: &no, ids: []uuid.UUID{anna}, limit: 20,
			want: []uuid.UUID{boris}, total: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, total := search(c.text, c.role, c.restricted, c.ids, c.limit, c.offset)
			if !slices.Equal(got, c.want) || total != c.total {
				t.Fatalf("%v %d, want %v %d", got, total, c.want, c.total)
			}
		})
	}
}
