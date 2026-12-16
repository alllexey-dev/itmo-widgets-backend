package catalog

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of UserSportLessonServiceTest over a real database: users and bookings live in PostgreSQL, privacy, friends
// and the queue entries are fakes.

// bookingsHarness is a harness at Moscow noon, so lessons a few hours either side stay on one date.
func bookingsHarness(t *testing.T) *harness {
	h := newHarness(t)
	h.clock.Set(time.Date(2026, 9, 9, 12, 0, 0, 0, clock.Moscow))
	return h
}

// lessonsAt seeds lessons of ids starting at the given offsets from now.
func (h *harness) lessonsAt(offsets map[int64]time.Duration) {
	h.t.Helper()
	h.refs(refsID)
	var rows []*ports.MyItmoSportLesson
	for id, d := range offsets {
		rows = append(rows, apiLesson(id, h.clock.Now().Add(d), refsID))
	}
	if res := h.apply(rows...); res.skipped != 0 {
		h.t.Fatalf("skipped %d", res.skipped)
	}
}

const refsID = 100_000_002

func (h *harness) booked(u ports.User) []int64 {
	h.t.Helper()
	rows, err := h.db.Pool().Query(h.ctx(), `SELECT lesson_id FROM sport_bookings WHERE user_id = $1 ORDER BY lesson_id`, u.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, id)
	}
	return out
}

func (h *harness) book(u ports.User, ids ...int64) {
	h.t.Helper()
	for _, id := range ids {
		h.exec(`INSERT INTO sport_bookings (user_id, lesson_id, created_at) VALUES ($1, $2, $3)`, u.ID, id, h.clock.Now())
	}
}

func wantStatus(t *testing.T, err error, status int, message string) {
	t.Helper()
	var e *apierr.Error
	if !errors.As(err, &e) || e.Status != status || (message != "" && e.Message != message) {
		t.Fatalf("want %d %q, got %v", status, message, err)
	}
}

func TestSyncOverTheLimitIsRefusedBeforeAnything(t *testing.T) {
	h := bookingsHarness(t)
	owner := h.users.add(t, 100000, wire.SharingVisibilityNobody)
	tooMany := make([]int64, maxSynced+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	wantStatus(t, h.s.syncLessons(h.ctx(), owner.ID, tooMany), http.StatusBadRequest, "More than 500 sport lessons")
	if len(h.entries.calls) != 0 || h.count(`SELECT count(*) FROM sport_bookings`) != 0 {
		t.Fatalf("touched: %q", h.entries.calls)
	}
	// Exactly the limit passes.
	if err := h.s.syncLessons(h.ctx(), owner.ID, tooMany[:maxSynced]); err != nil {
		t.Fatal(err)
	}
}

// A private owner's sync still stores their own data: the queue is reconciled under the lock, then the future
// bookings become exactly the synced ones; started lessons and unknown ids are left alone.
func TestPrivateSyncStoresSelfDataUnderTheLock(t *testing.T) {
	h := bookingsHarness(t)
	owner := h.users.add(t, 100000, wire.SharingVisibilityNobody)
	other := h.users.add(t, 100003, wire.SharingVisibilityAll)
	h.lessonsAt(map[int64]time.Duration{10: 24 * time.Hour, 20: 48 * time.Hour, 30: 72 * time.Hour, 40: -time.Hour})
	h.book(owner, 30, 40)
	h.book(other, 30)

	if err := h.s.syncLessons(h.ctx(), owner.ID, []int64{10, 20, 999}); err != nil {
		t.Fatal(err)
	}
	if want := []string{fmt.Sprintf("sync %s [10 20 999]", owner.ID)}; !slices.Equal(h.entries.calls, want) ||
		!h.entries.locked {
		t.Fatalf("calls %q locked %v", h.entries.calls, h.entries.locked)
	}
	if got := h.booked(owner); !slices.Equal(got, []int64{10, 20, 40}) {
		t.Fatalf("owner bookings %v", got)
	}
	if got := h.booked(other); !slices.Equal(got, []int64{30}) {
		t.Fatalf("other bookings %v", got)
	}
	// A repeated sync keeps the rows (duplicates are ignored).
	if err := h.s.syncLessons(h.ctx(), owner.ID, []int64{10, 20}); err != nil {
		t.Fatal(err)
	}
	if got := h.booked(owner); !slices.Equal(got, []int64{10, 20, 40}) {
		t.Fatalf("owner bookings %v", got)
	}
}

func TestEmptySyncRemovesFutureBookings(t *testing.T) {
	h := bookingsHarness(t)
	owner := h.users.add(t, 100000, wire.SharingVisibilityNobody)
	h.lessonsAt(map[int64]time.Duration{10: time.Hour, 40: -time.Hour})
	h.book(owner, 10, 40)
	if err := h.s.syncLessons(h.ctx(), owner.ID, nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{fmt.Sprintf("sync %s []", owner.ID)}; !slices.Equal(h.entries.calls, want) {
		t.Fatalf("calls %q", h.entries.calls)
	}
	if got := h.booked(owner); !slices.Equal(got, []int64{40}) {
		t.Fatalf("bookings %v", got)
	}
}

func TestSyncOfAnUnknownUser(t *testing.T) {
	h := bookingsHarness(t)
	wantStatus(t, h.s.syncLessons(h.ctx(), uuid.New(), []int64{1}), http.StatusNotFound, "User not found")
	if len(h.entries.calls) != 0 {
		t.Fatalf("calls %q", h.entries.calls)
	}
}

// The owner's read answers the distinct booked lessons not yet ended, sorted, and loads both queues.
func TestOwnBookingsAreDistinctAndCurrent(t *testing.T) {
	h := bookingsHarness(t)
	owner := h.users.add(t, 100000, wire.SharingVisibilityNobody)
	h.lessonsAt(map[int64]time.Duration{15: 24 * time.Hour, 12: 0, 11: -30 * time.Minute, 9: -2 * time.Hour, 8: -time.Hour})
	h.book(owner, 15, 12, 11, 9, 8)
	got, err := h.s.userBookings(h.ctx(), owner.ID, owner.ISU)
	if err != nil {
		t.Fatal(err)
	}
	// Lesson 11 started half an hour ago and ends in half an hour; lesson 8 ends right now; lesson 9 ended an hour ago.
	if !slices.Equal(got.LessonIDs, []int64{8, 11, 12, 15}) || len(got.Entries) != 0 {
		t.Fatalf("%+v", got)
	}
	if want := []string{"free " + owner.ID.String(), "auto " + owner.ID.String()}; !slices.Equal(h.entries.calls, want) {
		t.Fatalf("calls %q", h.entries.calls)
	}
}

func freeEntry(id int64, status wire.QueueEntryStatus, cancelled bool) wire.SportFreeSignEntry {
	return wire.SportFreeSignEntry{ID: id, LessonID: 50, Status: status, IsCancelled: cancelled}
}

func autoEntry(id int64, status wire.QueueEntryStatus, cancelled bool) wire.SportAutoSignEntry {
	return wire.SportAutoSignEntry{ID: id, PrototypeLessonID: 50, Status: status, IsCancelled: cancelled}
}

// A shared owner's read includes both active queue types and leaves out cancelled and terminal entries.
func TestBookingsKeepOnlyActiveEntries(t *testing.T) {
	h := bookingsHarness(t)
	owner := h.users.add(t, 100000, wire.SharingVisibilityAll)
	viewer := h.users.add(t, 100001, wire.SharingVisibilityNobody)
	h.entries.free = map[uuid.UUID][]wire.SportFreeSignEntry{owner.ID: {
		freeEntry(1, wire.QueueEntryStatusWaiting, false), freeEntry(3, wire.QueueEntryStatusWaiting, true),
		freeEntry(4, wire.QueueEntryStatusSatisfied, false), freeEntry(5, wire.QueueEntryStatusExpired, false),
		freeEntry(6, wire.QueueEntryStatusGaveUpNotifying, false),
	}}
	h.entries.auto = map[uuid.UUID][]wire.SportAutoSignEntry{owner.ID: {
		autoEntry(2, wire.QueueEntryStatusNotified, false), autoEntry(7, wire.QueueEntryStatusNotified, true),
		autoEntry(8, wire.QueueEntryStatusSatisfied, false), autoEntry(9, wire.QueueEntryStatusExpired, false),
		autoEntry(10, wire.QueueEntryStatusGaveUpNotifying, false),
	}}
	got, err := h.s.userBookings(h.ctx(), viewer.ID, owner.ISU)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.LessonIDs) != 0 || len(got.Entries) != 2 {
		t.Fatalf("%+v", got)
	}
	if e, ok := got.Entries[0].Value.(wire.SportFreeSignEntry); !ok || e.ID != 1 {
		t.Fatalf("first %+v", got.Entries[0])
	}
	if e, ok := got.Entries[1].Value.(wire.SportAutoSignEntry); !ok || e.ID != 2 || e.RealLessonID != nil {
		t.Fatalf("second %+v", got.Entries[1])
	}
}

// Foreign queues stay closed to a non-friend of a FRIENDS owner and to a friend of a NOBODY owner; nothing is read.
func TestForeignBookingsDenied(t *testing.T) {
	for _, v := range []wire.SharingVisibility{wire.SharingVisibilityFriends, wire.SharingVisibilityNobody} {
		t.Run(string(v), func(t *testing.T) {
			h := bookingsHarness(t)
			viewer := h.users.add(t, 100001, wire.SharingVisibilityAll)
			owner := h.users.add(t, 100000, v)
			if v == wire.SharingVisibilityNobody {
				h.users.befriend(viewer, owner)
			}
			_, err := h.s.userBookings(h.ctx(), viewer.ID, owner.ISU)
			wantStatus(t, err, http.StatusForbidden, "Sport activity is not shared with this user")
			if len(h.entries.calls) != 0 {
				t.Fatalf("calls %q", h.entries.calls)
			}
		})
	}
}

func TestBookingsOfAnUnknownOwner(t *testing.T) {
	h := bookingsHarness(t)
	viewer := h.users.add(t, 100001, wire.SharingVisibilityAll)
	_, err := h.s.userBookings(h.ctx(), viewer.ID, 123456)
	wantStatus(t, err, http.StatusNotFound, "")
}

// Only friends who share sport with the viewer are read: their bookings first, then their waiting entries, with the
// lesson of each (the prototype for auto entries).
func TestFriendsBookingsOnlyForVisibleFriends(t *testing.T) {
	h := bookingsHarness(t)
	viewer := h.users.add(t, 100000, wire.SharingVisibilityNobody)
	visible := h.users.add(t, 200000, wire.SharingVisibilityFriends)
	private := h.users.add(t, 300000, wire.SharingVisibilityNobody)
	stranger := h.users.add(t, 400000, wire.SharingVisibilityAll)
	h.users.befriend(viewer, visible)
	h.users.befriend(viewer, private)
	h.lessonsAt(map[int64]time.Duration{21: time.Hour, 22: 2 * time.Hour, 23: -2 * time.Hour})
	h.book(visible, 22, 21, 23)
	h.book(private, 21)
	h.book(stranger, 21)
	h.entries.free = map[uuid.UUID][]wire.SportFreeSignEntry{
		visible.ID: {freeEntry(1, wire.QueueEntryStatusWaiting, true), freeEntry(2, wire.QueueEntryStatusExpired, false)},
		private.ID: {freeEntry(3, wire.QueueEntryStatusWaiting, false)},
	}
	h.entries.auto = map[uuid.UUID][]wire.SportAutoSignEntry{
		visible.ID: {autoEntry(4, wire.QueueEntryStatusNotified, false)},
	}

	got, err := h.s.friendsBookings(h.ctx(), viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, b := range got.Bookings {
		line := fmt.Sprintf("%d %d", b.ISU, b.LessonID)
		if b.Entry != nil {
			line += fmt.Sprintf(" %T", b.Entry.Value)
		}
		lines = append(lines, line)
	}
	// The cancelled free entry stays: Kotlin filters friends' entries by status only.
	want := []string{"200000 22", "200000 21", "200000 50 wire.SportFreeSignEntry", "200000 50 wire.SportAutoSignEntry"}
	if !slices.Equal(lines, want) {
		t.Fatalf("got %q, want %q", lines, want)
	}
	if want := []string{"free " + visible.ID.String(), "auto " + visible.ID.String()}; !slices.Equal(h.entries.calls, want) {
		t.Fatalf("calls %q", h.entries.calls)
	}
}

func TestFriendsBookingsEmptyWhenNobodyShares(t *testing.T) {
	h := bookingsHarness(t)
	viewer := h.users.add(t, 100000, wire.SharingVisibilityNobody)
	private := h.users.add(t, 300000, wire.SharingVisibilityNobody)
	h.users.befriend(viewer, private)
	got, err := h.s.friendsBookings(h.ctx(), viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bookings == nil || len(got.Bookings) != 0 || len(h.entries.calls) != 0 {
		t.Fatalf("%+v %q", got, h.entries.calls)
	}
}

// The lessons port reads what the queue needs and joins the caller's transaction.
func TestLessonsPort(t *testing.T) {
	h := bookingsHarness(t)
	owner := h.users.add(t, 100000, wire.SharingVisibilityNobody)
	at := h.clock.Now().Add(24 * time.Hour)
	h.lessonsAt(map[int64]time.Duration{31: 24 * time.Hour, 30: 24 * time.Hour, 32: 48 * time.Hour, 33: -time.Hour})
	h.book(owner, 32)
	p := h.m.Lessons()
	ctx := h.ctx()

	l, err := p.Lesson(ctx, 31)
	if err != nil {
		t.Fatal(err)
	}
	if l.ID != 31 || l.SectionID != refsID || l.TeacherName != fmt.Sprintf("Teacher %d", refsID) ||
		l.TimeSlotStart != "12:00" || l.TimeSlotEnd != "13:00" || !l.Start.Equal(at) || l.Start.Location() != time.UTC || l.End.Location() != time.UTC ||
		l.SectionName != "Synthetic section" || l.RoomName != "Synthetic room" {
		t.Fatalf("%+v", l)
	}
	_, err = p.Lesson(ctx, 999)
	wantStatus(t, err, http.StatusNotFound, "SportLesson not found with ID: 999")
	if found, err := p.FindLesson(ctx, 999); err != nil || found != nil {
		t.Fatalf("%v %v", found, err)
	}
	ids := func(ls []ports.SportLesson, err error) []int64 {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		out := []int64{}
		for _, l := range ls {
			out = append(out, l.ID)
		}
		return out
	}
	byIDs := ids(p.LessonsByIDs(ctx, []int64{30, 33, 999}))
	slices.Sort(byIDs)
	if !slices.Equal(byIDs, []int64{30, 33}) {
		t.Fatalf("by ids %v", byIDs)
	}
	starting := ids(p.LessonsStartingAt(ctx, at))
	slices.Sort(starting)
	if !slices.Equal(starting, []int64{30, 31}) {
		t.Fatalf("starting %v", starting)
	}
	if got := ids(p.LessonsFrom(ctx, h.clock.Now())); !slices.Equal(got, []int64{30, 31, 32}) {
		t.Fatalf("from %v", got)
	}
	if booked, err := p.IsBooked(ctx, owner.ID, 32); err != nil || !booked {
		t.Fatalf("booked %v %v", booked, err)
	}
	if booked, err := p.IsBooked(ctx, owner.ID, 31); err != nil || booked {
		t.Fatalf("not booked %v %v", booked, err)
	}
	if limit, err := p.PlacesLimit(ctx, 31); err != nil || limit != nil {
		t.Fatalf("limit %v %v", limit, err)
	}
	// Inside a transaction the port sees the caller's uncommitted rows.
	err = h.db.InTx(ctx, func(ctx context.Context) error {
		if _, err := h.db.Q(ctx).Exec(ctx, `INSERT INTO sport_bookings (user_id, lesson_id, created_at)
			VALUES ($1, 31, now())`, owner.ID); err != nil {
			return err
		}
		if booked, err := p.IsBooked(ctx, owner.ID, 31); err != nil || !booked {
			t.Fatalf("in tx %v %v", booked, err)
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
}

var errRollback = errors.New("rollback")

// A teacher with a lesson is a coach (ADR 0037).
func TestCoachesPort(t *testing.T) {
	h := bookingsHarness(t)
	p := h.m.Coaches()
	if isus, err := p.CoachISUs(h.ctx()); err != nil || isus == nil || len(isus) != 0 {
		t.Fatalf("%v %v", isus, err)
	}
	h.lessonsAt(map[int64]time.Duration{1: time.Hour, 2: 2 * time.Hour})
	isus, err := p.CoachISUs(h.ctx())
	if err != nil || !slices.Equal(isus, []int64{refsID}) {
		t.Fatalf("%v %v", isus, err)
	}
	for isu, want := range map[int64]bool{refsID: true, 123: false} {
		if got, err := p.IsCoach(h.ctx(), isu); err != nil || got != want {
			t.Fatalf("%d: %v %v", isu, got, err)
		}
	}
}
