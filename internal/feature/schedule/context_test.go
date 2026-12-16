package schedule

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// newContext is a module whose clock reads 22:30 UTC on 2026-09-21, already the 22nd in Moscow.
func newContext(t *testing.T) (*world, *Module) {
	t.Helper()
	w := newWorld(pgtest.New(t))
	return w, New(w.deps(clock.At(time.Date(2026, 9, 21, 22, 30, 0, 0, time.UTC))))
}

func addLesson(t *testing.T, w *world, isu int, pairID int64, d jsonx.LocalDate, start string) {
	t.Helper()
	s := at(start)
	if _, err := w.db.Pool().Exec(context.Background(), `INSERT INTO schedule_lessons (id, user_isu, date, pair_id,
		subject_id, subject_name, start_time, end_time, type, type_id, group_name, flow_id, flow_type_id, format, format_id)
		VALUES ($1, $2, $3, $4, 42, 'Synthetic subject', $5, $6, 'Лекция', 1, 'P3101', $7, 2, 'Очно', 1)`,
		lessonID(pairID, isu), isu, sqlDate(d), pairID, sqlTime(s), sqlTime(jsonx.LocalTime{Hour: s.Hour + 1, Minute: s.Minute + 30}),
		7000+pairID); err != nil {
		t.Fatal(err)
	}
}

func onLesson(t *testing.T, m *Module, viewer *ports.User, pairID int64, d jsonx.LocalDate) []wire.UserProfile {
	t.Helper()
	got, err := m.svc.friendsOnLesson(context.Background(), *viewer, pairID, d)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func onDay(t *testing.T, m *Module, viewer *ports.User, d *jsonx.LocalDate) []wire.FriendDay {
	t.Helper()
	got, err := m.svc.friendsOnDay(context.Background(), *viewer, d)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func profileISUs(ps []wire.UserProfile) []int {
	out := []int{}
	for _, p := range ps {
		out = append(out, p.User.ISU)
	}
	return out
}

func dayISUs(days []wire.FriendDay) []int {
	out := []int{}
	for _, d := range days {
		out = append(out, d.User.ISU)
	}
	return out
}

func pairs(ls []wire.LessonDto) []int64 {
	out := []int64{}
	for _, l := range ls {
		out = append(out, l.PairID)
	}
	return out
}

var contextDay = date("2026-09-08")

func TestOnlyAcceptedFriendsWithAnOpenScheduleAudienceAreListedInFriendOrder(t *testing.T) {
	w, m := newContext(t)
	viewer := w.person(t, 100001, wire.SharingVisibilityNobody)
	recent := w.person(t, 200002, wire.SharingVisibilityFriends)
	older := w.person(t, 300003, wire.SharingVisibilityAll)
	hidden := w.person(t, 400004, wire.SharingVisibilityNobody)
	stranger := w.person(t, 500005, wire.SharingVisibilityAll)
	absent := w.person(t, 600006, wire.SharingVisibilityAll)
	for _, f := range []*ports.User{recent, older, hidden, absent} {
		w.befriend(viewer.ISU, f.ISU)
	}
	for _, u := range []*ports.User{stranger, viewer, older, hidden, recent} {
		addLesson(t, w, u.ISU, 50, contextDay, "10:00")
	}
	// The same pair another day names other attendees.
	addLesson(t, w, absent.ISU, 50, contextDay.AddDays(7), "10:00")

	got := onLesson(t, m, viewer, 50, contextDay)

	if !reflect.DeepEqual(profileISUs(got), []int{recent.ISU, older.ISU}) {
		t.Fatalf("friends %v", profileISUs(got))
	}
	for _, p := range got {
		if p.Relationship != wire.RelationshipStateFriends || p.RequestedAt != nil || !p.User.Capabilities.CanViewSchedule {
			t.Fatalf("profile %+v", p)
		}
	}
	if got[0].User.Name != "Synthetic user" {
		t.Fatalf("name %q", got[0].User.Name)
	}
}

func TestALessonNobodyElseAttendsAsksForNoFriends(t *testing.T) {
	w, m := newContext(t)
	viewer := w.person(t, 100001, wire.SharingVisibilityNobody)
	addLesson(t, w, viewer.ISU, 50, contextDay, "10:00")

	if got := onLesson(t, m, viewer, 50, contextDay); got == nil || len(got) != 0 {
		t.Fatalf("friends %+v", got)
	}
	if w.friendCalls.Load() != 0 || w.usersCalls.Load() != 0 {
		t.Fatal("friends or users were read")
	}
}

func TestAttendeesWhoAreNotFriendsNeverReachTheUsers(t *testing.T) {
	w, m := newContext(t)
	viewer := w.person(t, 100001, wire.SharingVisibilityNobody)
	w.befriend(viewer.ISU, 200002)
	addLesson(t, w, 500005, 50, contextDay, "10:00")
	addLesson(t, w, 500006, 50, contextDay, "10:00")

	if got := onLesson(t, m, viewer, 50, contextDay); len(got) != 0 {
		t.Fatalf("friends %+v", got)
	}
	if w.usersCalls.Load() != 0 {
		t.Fatal("users were read")
	}
}

func TestAFriendWithoutAUserIsSkippedAndAnUnpublishedNameIsEmpty(t *testing.T) {
	w, m := newContext(t)
	viewer := w.person(t, 100001, wire.SharingVisibilityNobody)
	unpublished := w.person(t, 200002, wire.SharingVisibilityAll)
	unpublished.Name = nil
	w.befriend(viewer.ISU, 300003)
	w.befriend(viewer.ISU, unpublished.ISU)
	addLesson(t, w, 200002, 50, contextDay, "10:00")
	addLesson(t, w, 300003, 50, contextDay, "10:00")

	got := onLesson(t, m, viewer, 50, contextDay)

	if !reflect.DeepEqual(profileISUs(got), []int{200002}) || got[0].User.Name != "" {
		t.Fatalf("friends %+v", got)
	}
}

func TestADayWithoutFriendsReadsNeitherUsersNorLessons(t *testing.T) {
	w, m := newContext(t)
	viewer := w.person(t, 100001, wire.SharingVisibilityNobody)

	if got := onDay(t, m, viewer, &contextDay); got == nil || len(got) != 0 {
		t.Fatalf("days %+v", got)
	}
	if w.usersCalls.Load() != 0 {
		t.Fatal("users were read")
	}
}

func TestHiddenFriendsAloneReadNoLessons(t *testing.T) {
	w, m := newContext(t)
	viewer := w.person(t, 100001, wire.SharingVisibilityNobody)
	hidden := w.person(t, 300003, wire.SharingVisibilityNobody)
	w.befriend(viewer.ISU, hidden.ISU)
	addLesson(t, w, hidden.ISU, 1, contextDay, "10:00")

	if got := onDay(t, m, viewer, &contextDay); len(got) != 0 {
		t.Fatalf("days %+v", got)
	}
}

func TestFriendsOfADayComeInFriendOrderWithTheirLessonsByStart(t *testing.T) {
	w, m := newContext(t)
	day := date("2026-09-22")
	groups := []wire.GroupData{{Name: "P3101", Course: 2, FacultyShortName: "СИН"}, {Name: "P3201", Course: 1, FacultyShortName: "СИН"}}
	person := func(isu int, vis wire.SharingVisibility) *ports.User {
		u := w.person(t, isu, vis)
		u.Groups = groups
		return u
	}
	viewer := person(962100, wire.SharingVisibilityNobody)
	older := person(962201, wire.SharingVisibilityAll)
	newer := person(962202, wire.SharingVisibilityFriends)
	hidden := person(962203, wire.SharingVisibilityNobody)
	free := person(962204, wire.SharingVisibilityAll)
	pending := person(962205, wire.SharingVisibilityAll)
	stranger := person(962206, wire.SharingVisibilityAll)
	// The friend list comes newest first.
	for _, f := range []*ports.User{newer, free, hidden, older} {
		w.befriend(viewer.ISU, f.ISU)
	}
	for _, owner := range []*ports.User{viewer, older, newer, hidden, pending, stranger} {
		addLesson(t, w, owner.ISU, 1, day, "10:00")
	}
	addLesson(t, w, older.ISU, 2, day, "08:20")
	addLesson(t, w, older.ISU, 3, day.AddDays(1), "08:20")
	addLesson(t, w, free.ISU, 4, day.AddDays(-1), "08:20")

	got := onDay(t, m, viewer, &day)

	if !reflect.DeepEqual(dayISUs(got), []int{newer.ISU, older.ISU}) {
		t.Fatalf("friends %v", dayISUs(got))
	}
	if !reflect.DeepEqual(pairs(got[0].Lessons), []int64{1}) || !reflect.DeepEqual(pairs(got[1].Lessons), []int64{2, 1}) {
		t.Fatalf("lessons %v %v", pairs(got[0].Lessons), pairs(got[1].Lessons))
	}
	for _, d := range got {
		if !d.User.Capabilities.CanViewSchedule {
			t.Fatalf("user %+v", d.User)
		}
	}
	if !reflect.DeepEqual(got[1].User.Groups, groups) {
		t.Fatalf("groups %+v", got[1].User.Groups)
	}
}

func TestNoDateMeansTodayInMoscowNotInUTC(t *testing.T) {
	w, m := newContext(t)
	viewer := w.person(t, 962300, wire.SharingVisibilityNobody)
	friend := w.person(t, 962301, wire.SharingVisibilityFriends)
	w.befriend(viewer.ISU, friend.ISU)
	addLesson(t, w, friend.ISU, 1, date("2026-09-21"), "10:00")
	addLesson(t, w, friend.ISU, 2, date("2026-09-22"), "10:00")

	got := onDay(t, m, viewer, nil)

	if len(got) != 1 || !reflect.DeepEqual(pairs(got[0].Lessons), []int64{2}) {
		t.Fatalf("days %+v", got)
	}
}

// Kotlin counts SQL statements; here the users are read once and the lessons by one query whatever the number of
// friends, so the reads through the ports are what can grow.
func TestTheReadsOfADayDoNotGrowWithTheNumberOfFriends(t *testing.T) {
	w, m := newContext(t)
	day := date("2026-09-22")
	few := w.person(t, 962400, wire.SharingVisibilityNobody)
	many := w.person(t, 962401, wire.SharingVisibilityNobody)
	for i := range 8 {
		vis := wire.SharingVisibilityAll
		if i%2 == 1 {
			vis = wire.SharingVisibilityFriends
		}
		friend := w.person(t, 962410+i, vis)
		if i == 0 {
			w.befriend(few.ISU, friend.ISU)
		}
		w.befriend(many.ISU, friend.ISU)
		addLesson(t, w, friend.ISU, 10+int64(i), day, "10:00")
		addLesson(t, w, friend.ISU, 20+int64(i), day, "12:00")
	}

	if got := onDay(t, m, few, &day); len(got) != 1 {
		t.Fatalf("days %d", len(got))
	}
	forOne := [2]int32{w.friendCalls.Swap(0), w.usersCalls.Swap(0)}
	if got := onDay(t, m, many, &day); len(got) != 8 {
		t.Fatalf("days %d", len(got))
	}
	forEight := [2]int32{w.friendCalls.Load(), w.usersCalls.Load()}
	if forOne != [2]int32{1, 1} || forOne != forEight {
		t.Fatalf("reads for one %v, for eight %v", forOne, forEight)
	}
}
