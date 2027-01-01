package catalog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// logs captures the records of the module's logger.
type logs struct {
	mu      sync.Mutex
	records []slog.Record
}

func (l *logs) Enabled(context.Context, slog.Level) bool { return true }

func (l *logs) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = append(l.records, r)
	return nil
}

func (l *logs) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logs) WithGroup(string) slog.Handler      { return l }

// lines are the records as "LEVEL message".
func (l *logs) lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, len(l.records))
	for i, r := range l.records {
		out[i] = r.Level.String() + " " + r.Message
	}
	return out
}

func (l *logs) containing(s string) []string {
	var out []string
	for _, line := range l.lines() {
		if strings.Contains(line, s) {
			out = append(out, line)
		}
	}
	return out
}

func (l *logs) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = nil
}

// fakeMyItmo answers the sport calls with the functions a test sets and records the calls. It never reaches My
// ITMO.
type fakeMyItmo struct {
	mu        sync.Mutex
	calls     []string
	slots     func() (ports.MyItmoResult[[]*ports.MyItmoTimeSlot], error)
	filters   func() (ports.MyItmoResult[ports.MyItmoSportFilters], error)
	semester  func() (ports.MyItmoResult[ports.MyItmoSportSemester], error)
	schedule  func(from, to jsonx.LocalDate) (ports.MyItmoResult[[]*ports.MyItmoSportLesson], error)
	limits    func() (ports.MyItmoResult[map[int64]ports.MyItmoSportSignLimit], error)
	inTxCalls int
	// unconfigured: no refresh token is stored.
	unconfigured bool
}

func (f *fakeMyItmo) record(ctx context.Context, call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	if db.Active(ctx) {
		f.inTxCalls++
	}
}

func (f *fakeMyItmo) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeMyItmo) SportTimeSlots(ctx context.Context) (ports.MyItmoResult[[]*ports.MyItmoTimeSlot], error) {
	f.record(ctx, "sportTimeSlots")
	if f.slots == nil {
		return ports.MyItmoResult[[]*ports.MyItmoTimeSlot]{}, nil
	}
	return f.slots()
}

func (f *fakeMyItmo) SportFilters(ctx context.Context) (ports.MyItmoResult[ports.MyItmoSportFilters], error) {
	f.record(ctx, "sportFilters")
	if f.filters == nil {
		return ports.MyItmoResult[ports.MyItmoSportFilters]{}, nil
	}
	return f.filters()
}

func (f *fakeMyItmo) SportSemester(ctx context.Context) (ports.MyItmoResult[ports.MyItmoSportSemester], error) {
	f.record(ctx, "sportSemester")
	if f.semester == nil {
		return ports.MyItmoResult[ports.MyItmoSportSemester]{}, nil
	}
	return f.semester()
}

func (f *fakeMyItmo) SportSchedule(ctx context.Context, from, to jsonx.LocalDate) (ports.MyItmoResult[[]*ports.MyItmoSportLesson], error) {
	f.record(ctx, fmt.Sprintf("sportSchedule %s..%s", from, to))
	if f.schedule == nil {
		return ports.MyItmoResult[[]*ports.MyItmoSportLesson]{}, nil
	}
	return f.schedule(from, to)
}

func (f *fakeMyItmo) SportSignLimits(ctx context.Context) (ports.MyItmoResult[map[int64]ports.MyItmoSportSignLimit], error) {
	f.record(ctx, "sportSignLimits")
	if f.limits == nil {
		return ports.MyItmoResult[map[int64]ports.MyItmoSportSignLimit]{}, nil
	}
	return f.limits()
}

func (f *fakeMyItmo) Personality(context.Context, int) (ports.MyItmoResult[ports.MyItmoPersonality], error) {
	return ports.MyItmoResult[ports.MyItmoPersonality]{}, errors.New("not used by sport")
}

func (f *fakeMyItmo) Configured(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.unconfigured, nil
}

// failure is a gateway failure of kind.
func failure[T any](kind wire.MyItmoFailureKind, reason ports.MyItmoFailureReason) (ports.MyItmoResult[T], error) {
	return ports.MyItmoResult[T]{Failure: &ports.MyItmoFailure{Kind: kind, Reason: reason,
		Cause: errors.New(secret)}}, nil
}

// secret stands for an upstream payload that must never reach a log or a row.
const secret = "synthetic-upstream-private-response"

// fakeAuthFailures records RecordAuthFailure.
type fakeAuthFailures struct {
	calls []string
	err   error
}

func (f *fakeAuthFailures) RecordAuthFailure(_ context.Context, where string) error {
	f.calls = append(f.calls, "AUTH "+where)
	return f.err
}

// fakeRuns records the queue passes in order.
type fakeRuns struct {
	mu        sync.Mutex
	calls     []string
	reconcile error
	sections  error
	inTx      bool
}

func (f *fakeRuns) add(ctx context.Context, call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	if db.Active(ctx) {
		f.inTx = true
	}
}

func (f *fakeRuns) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeRuns) ProcessSections(ctx context.Context) error {
	f.add(ctx, "sections")
	return f.sections
}

func (f *fakeRuns) ReconcileForecasts(ctx context.Context, capacities map[int64]int64) error {
	f.add(ctx, fmt.Sprintf("reconcile %v", capacities))
	return f.reconcile
}

func (f *fakeRuns) NotifyAutoQueue(ctx context.Context, limits map[int64]ports.MyItmoSportSignLimit) error {
	f.add(ctx, fmt.Sprintf("auto %v", limits))
	return nil
}

func (f *fakeRuns) NotifyFreeQueue(ctx context.Context, limits map[int64]ports.MyItmoSportSignLimit) error {
	f.add(ctx, fmt.Sprintf("free %v", limits))
	return nil
}

// fakeLease is the leader lease of a test.
type fakeLease struct {
	mu       sync.Mutex
	held     bool
	fenceErr error
	fences   int
	// loseAfter drops the lease after that many Held answers (0 never).
	loseAfter int
	asked     int
}

func (l *fakeLease) Held() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.asked++
	if l.loseAfter > 0 && l.asked > l.loseAfter {
		l.held = false
	}
	return l.held
}

func (l *fakeLease) Fence(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fences++
	if err := db.MustTx(ctx); err != nil {
		return err
	}
	return l.fenceErr
}

// harness is the catalog over a fresh database with fakes around it.
type harness struct {
	t       *testing.T
	db      *db.DB
	clock   *testclock.Fake
	logs    *logs
	myItmo  *fakeMyItmo
	auth    *fakeAuthFailures
	runs    *fakeRuns
	lease   *fakeLease
	users   *fakeUsers
	entries *fakeEntries
	m       *Module
	s       *service
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{
		t:       t,
		db:      pgtest.New(t),
		clock:   testclock.At(time.Date(2026, 9, 9, 0, 30, 0, 0, clock.Moscow)),
		logs:    &logs{},
		myItmo:  &fakeMyItmo{},
		auth:    &fakeAuthFailures{},
		runs:    &fakeRuns{},
		lease:   &fakeLease{held: true},
		entries: &fakeEntries{},
	}
	h.users = newFakeUsers(h.db)
	h.m = New(Deps{
		DB: h.db, Clock: h.clock, Log: slog.New(h.logs), Lease: h.lease, UpdateLogDays: 90, RetentionBatchSize: 1000,
		MyItmo: h.myItmo, AuthFailures: h.auth, Users: h.users, Locker: h.users, Privacy: h.users, Friends: h.users,
		Runs: h.runs, Entries: h.entries,
	})
	h.s = h.m.s
	return h
}

func (h *harness) ctx() context.Context { return context.Background() }

func (h *harness) exec(sql string, args ...any) {
	h.t.Helper()
	if _, err := h.db.Pool().Exec(h.ctx(), sql, args...); err != nil {
		h.t.Fatalf("%s: %v", sql, err)
	}
}

func (h *harness) count(sql string, args ...any) int64 {
	h.t.Helper()
	var n int64
	if err := h.db.Pool().QueryRow(h.ctx(), sql, args...).Scan(&n); err != nil {
		h.t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func (h *harness) text(sql string, args ...any) string {
	h.t.Helper()
	var s string
	if err := h.db.Pool().QueryRow(h.ctx(), sql, args...).Scan(&s); err != nil {
		h.t.Fatalf("%s: %v", sql, err)
	}
	return s
}

// refs seeds a building, a section, a teacher and a time slot of id through the dictionary refresh.
func (h *harness) refs(id int64) {
	h.t.Helper()
	if err := h.s.applyFilters(h.ctx(), filters(id, ptr(fmt.Sprintf("Building %d", id)),
		ptr(fmt.Sprintf("Section %d", id)), ptr(fmt.Sprintf("Teacher %d", id)))); err != nil {
		h.t.Fatal(err)
	}
	if err := h.s.applyTimeSlots(h.ctx(), []*ports.MyItmoTimeSlot{slot(id, ptr("12:00"), ptr("13:00"))}); err != nil {
		h.t.Fatal(err)
	}
}

func filters(id int64, building, section, teacher *string) ports.MyItmoSportFilters {
	return ports.MyItmoSportFilters{
		Buildings: []*ports.MyItmoCatalogEntry{{ID: id, Value: building}},
		Sections:  []*ports.MyItmoCatalogEntry{{ID: id, Value: section}},
		Teachers:  []*ports.MyItmoCatalogEntry{{ID: id, Value: teacher}},
	}
}

func slot(id int64, start, end *string) *ports.MyItmoTimeSlot {
	return &ports.MyItmoTimeSlot{ID: id, TimeStart: start, TimeEnd: end}
}

// apiLesson is a valid row of lesson id starting at start, referencing the dictionaries of refs.
func apiLesson(id int64, start time.Time, refs int64) *ports.MyItmoSportLesson {
	end := start.Add(time.Hour)
	return &ports.MyItmoSportLesson{
		ID: id, Date: &start, DateEnd: &end, SectionID: ptr(refs), SectionLevel: ptr(int64(1)),
		LessonLevel: ptr(int64(1)), TypeID: ptr(int64(2)), SectionName: ptr("  Synthetic section  "),
		TimeSlotID: ptr(refs), BuildingID: ptr(refs), TeacherISU: ptr(refs), RoomID: ptr(int64(10)),
		RoomName: ptr("  Synthetic room  "), Available: ptr(int64(0)),
	}
}

// with is a copy of l changed by fn.
func with(l *ports.MyItmoSportLesson, fn func(*ports.MyItmoSportLesson)) *ports.MyItmoSportLesson {
	c := *l
	fn(&c)
	return &c
}

func (h *harness) apply(rows ...*ports.MyItmoSportLesson) updateResult {
	h.t.Helper()
	res, err := h.s.applySnapshot(h.ctx(), rows, time.Now())
	if err != nil {
		h.t.Fatal(err)
	}
	return res
}

// storedLesson is a sport_lessons row as a test compares it.
type storedLesson struct {
	ID, Section, SectionLevel, Level, Type int64
	SectionName                            string
	Slot                                   int64
	Building                               *int64
	Teacher, Room                          int64
	RoomName                               string
	Start, End, LastSeen                   time.Time
}

func (h *harness) row(id int64) storedLesson {
	h.t.Helper()
	var r storedLesson
	err := h.db.Pool().QueryRow(h.ctx(), `SELECT id, section_id, section_level, lesson_level, type_id, section_name,
		time_slot_id, building_id, teacher_isu, room_id, room_name, starts_at, ends_at, last_seen_at
		FROM sport_lessons WHERE id = $1`, id).Scan(&r.ID, &r.Section, &r.SectionLevel, &r.Level, &r.Type,
		&r.SectionName, &r.Slot, &r.Building, &r.Teacher, &r.Room, &r.RoomName, &r.Start, &r.End, &r.LastSeen)
	if err != nil {
		h.t.Fatalf("lesson %d: %v", id, err)
	}
	r.Start, r.End, r.LastSeen = r.Start.UTC(), r.End.UTC(), r.LastSeen.UTC()
	return r
}

func (h *harness) label(table, key string, id int64) string {
	return h.text(`SELECT name FROM `+table+` WHERE `+key+` = $1`, id)
}

func (h *harness) slotTimes(id int64) string {
	return h.text(`SELECT time_start || '-' || time_end FROM sport_time_slots WHERE id = $1`, id)
}

// storedLog is a sport_update_logs row.
type storedLog struct {
	ID                                int64
	At                                time.Time
	Outcome                           string
	Duration                          int64
	Received, Added, Updated, Skipped int
	Category                          *string
}

func (h *harness) lastLogID() int64 {
	return h.count(`SELECT COALESCE(max(id), 0) FROM sport_update_logs`)
}

func (h *harness) logsAfter(marker int64) []storedLog {
	h.t.Helper()
	rows, err := h.db.Pool().Query(h.ctx(), `SELECT id, update_timestamp, outcome, duration_millis, received_lessons,
		new_lessons_added, updated_lessons, skipped_lessons, error_category FROM sport_update_logs WHERE id > $1 ORDER BY id`, marker)
	if err != nil {
		h.t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (storedLog, error) {
		var l storedLog
		err := r.Scan(&l.ID, &l.At, &l.Outcome, &l.Duration, &l.Received, &l.Added, &l.Updated, &l.Skipped, &l.Category)
		return l, err
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

// assertLogged checks the single log after marker against res.
func (h *harness) assertLogged(marker int64, res updateResult, outcome string, category *string) storedLog {
	h.t.Helper()
	got := h.logsAfter(marker)
	if len(got) != 1 {
		h.t.Fatalf("want one log, got %+v", got)
	}
	l := got[0]
	if !l.At.Equal(h.clock.Now()) || l.Outcome != outcome || !equalStr(l.Category, category) ||
		l.Received != res.received || l.Added != res.added || l.Updated != res.updated || l.Skipped != res.skipped ||
		l.Duration < 0 {
		h.t.Fatalf("log %+v (category %v) does not match %+v %s %v", l, deref(l.Category), res, outcome, deref(category))
	}
	return l
}

func equalStr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// Users, privacy and friends of the bookings tests: users live in the users table (sport_bookings needs them) and
// in a map with their sport visibility.

type fakeUsers struct {
	db      *db.DB
	byID    map[uuid.UUID]ports.User
	sport   map[uuid.UUID]wire.SharingVisibility
	friends map[int][]int
}

func newFakeUsers(d *db.DB) *fakeUsers {
	return &fakeUsers{db: d, byID: map[uuid.UUID]ports.User{}, sport: map[uuid.UUID]wire.SharingVisibility{},
		friends: map[int][]int{}}
}

func (f *fakeUsers) add(t *testing.T, isu int, sport wire.SharingVisibility) ports.User {
	t.Helper()
	u := ports.User{ID: uuid.New(), ISU: isu}
	if _, err := f.db.Pool().Exec(context.Background(), `INSERT INTO users (id, isu, created_at) VALUES ($1, $2, now())`,
		u.ID, isu); err != nil {
		t.Fatal(err)
	}
	f.byID[u.ID], f.sport[u.ID] = u, sport
	return u
}

func (f *fakeUsers) befriend(a, b ports.User) {
	f.friends[a.ISU] = append(f.friends[a.ISU], b.ISU)
	f.friends[b.ISU] = append(f.friends[b.ISU], a.ISU)
}

func (f *fakeUsers) User(_ context.Context, id uuid.UUID) (ports.User, error) {
	u, ok := f.byID[id]
	if !ok {
		return u, apierr.NotFoundf("User not found with ID: %s", id)
	}
	return u, nil
}

func (f *fakeUsers) UserByISU(_ context.Context, isu int) (ports.User, error) {
	for _, u := range f.byID {
		if u.ISU == isu {
			return u, nil
		}
	}
	return ports.User{}, apierr.NotFoundf("User not found with ISU: %d", isu)
}

func (f *fakeUsers) FindByID(context.Context, uuid.UUID) (*ports.User, error) { panic("unused") }
func (f *fakeUsers) FindByISU(context.Context, int) (*ports.User, error)      { panic("unused") }
func (f *fakeUsers) ISUOf(context.Context, uuid.UUID) (int, error)            { panic("unused") }
func (f *fakeUsers) FindISUByID(context.Context, uuid.UUID) (int, bool, error) {
	panic("unused")
}

func (f *fakeUsers) UsersByISUs(_ context.Context, isus []int) ([]ports.User, error) {
	var out []ports.User
	for _, isu := range isus {
		for _, u := range f.byID {
			if u.ISU == isu {
				out = append(out, u)
			}
		}
	}
	return out, nil
}

func (f *fakeUsers) LockByID(ctx context.Context, id uuid.UUID) (bool, error) {
	if err := db.MustTx(ctx); err != nil {
		return false, err
	}
	var got uuid.UUID
	err := f.db.Q(ctx).QueryRow(ctx, `SELECT id FROM users WHERE id = $1 FOR UPDATE`, id).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (f *fakeUsers) LockByISU(context.Context, int) (uuid.UUID, bool, error) { panic("unused") }

func (f *fakeUsers) areFriends(a, b int) bool {
	for _, x := range f.friends[a] {
		if x == b {
			return true
		}
	}
	return false
}

// CanViewSport follows UserPrivacyService.canViewSport: the owner always, ALL everybody, FRIENDS friends only.
func (f *fakeUsers) CanViewSport(_ context.Context, viewer, owner ports.User) (bool, error) {
	if viewer.ID == owner.ID {
		return true, nil
	}
	switch f.sport[owner.ID] {
	case wire.SharingVisibilityAll:
		return true, nil
	case wire.SharingVisibilityFriends:
		return f.areFriends(viewer.ISU, owner.ISU), nil
	default:
		return false, nil
	}
}

func (f *fakeUsers) CanViewSchedule(context.Context, ports.User, ports.User) (bool, error) {
	panic("unused")
}
func (f *fakeUsers) CanViewScheduleOfFriend(context.Context, ports.User, ports.User) (bool, error) {
	panic("unused")
}
func (f *fakeUsers) UserDataFor(context.Context, ports.User, ports.User) (wire.UserData, error) {
	panic("unused")
}
func (f *fakeUsers) UserDataForFriend(context.Context, ports.User, ports.User) (wire.UserData, error) {
	panic("unused")
}

func (f *fakeUsers) Friends(_ context.Context, isu int) ([]int, error) { return f.friends[isu], nil }
func (f *fakeUsers) IncomingRequests(context.Context, int) ([]int, error) {
	panic("unused")
}
func (f *fakeUsers) OutgoingRequests(context.Context, int) ([]int, error) {
	panic("unused")
}
func (f *fakeUsers) Relation(context.Context, int, int) (ports.Relation, error) { panic("unused") }
func (f *fakeUsers) AreFriends(_ context.Context, a, b int) (bool, error) {
	return f.areFriends(a, b), nil
}

// fakeEntries is the queue side of the bookings: it records the syncs and answers the entries a test sets.
type fakeEntries struct {
	calls []string
	free  map[uuid.UUID][]wire.SportFreeSignEntry
	auto  map[uuid.UUID][]wire.SportAutoSignEntry
	// locked tells whether the sync ran under the owner's lock in the caller's transaction.
	locked bool
}

func (f *fakeEntries) SyncBookings(ctx context.Context, userID uuid.UUID, lessonIDs []int64) error {
	f.calls = append(f.calls, fmt.Sprintf("sync %s %v", userID, lessonIDs))
	f.locked = db.Active(ctx)
	return nil
}

func (f *fakeEntries) FreeEntries(_ context.Context, userID uuid.UUID) ([]wire.SportFreeSignEntry, error) {
	f.calls = append(f.calls, "free "+userID.String())
	return f.free[userID], nil
}

func (f *fakeEntries) AutoEntries(_ context.Context, userID uuid.UUID) ([]wire.SportAutoSignEntry, error) {
	f.calls = append(f.calls, "auto "+userID.String())
	return f.auto[userID], nil
}
