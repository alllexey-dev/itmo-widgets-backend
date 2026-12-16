package reviewsync

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

var sNow = time.Date(2026, 3, 1, 2, 0, 0, 0, time.UTC)

const (
	adminISU = 990001
	holder   = "node-a/1"
)

// fakeAPI is an in-memory Reviews project: registry ids are the teachers' keys unless registryIDs overrides them.
type fakeAPI struct {
	t           *testing.T
	etag        *string
	teachers    map[int64]Teacher
	registryIDs []int64
	// failOn makes the N-th teacher request of a run answer HTTP 503.
	failOn   int
	calls    []string
	requests int
}

func (f *fakeAPI) Registry(ctx context.Context, etag *string) (Registry, error) {
	if db.Active(ctx) {
		f.t.Error("Reviews request inside a transaction")
	}
	f.calls = append(f.calls, "/registry")
	f.requests = 0
	if etag != nil && f.etag != nil && *etag == *f.etag {
		return Registry{NotModified: true}, nil
	}
	ids := f.registryIDs
	if ids == nil {
		for id := range f.teachers {
			ids = append(ids, id)
		}
		sortIDs(ids)
	}
	if len(ids) == 0 {
		return Registry{}, &Failure{Category: Mapping, Where: "/registry empty"}
	}
	return Registry{ETag: f.etag, TeacherIDs: ids}, nil
}

func (f *fakeAPI) Teacher(ctx context.Context, id int64) (*Teacher, error) {
	if db.Active(ctx) {
		f.t.Error("Reviews request inside a transaction")
	}
	path := "/teacher/" + strconv.FormatInt(id, 10)
	f.calls = append(f.calls, path)
	f.requests++
	if f.requests == f.failOn {
		return nil, &Failure{Category: HTTP, Where: path, Status: http.StatusServiceUnavailable}
	}
	t, ok := f.teachers[id]
	if !ok {
		return nil, nil
	}
	return &t, nil
}

func sortIDs(ids []int64) {
	for i := range ids {
		for j := i + 1; j < len(ids); j++ {
			if ids[j] < ids[i] {
				ids[i], ids[j] = ids[j], ids[i]
			}
		}
	}
}

func teacher(id int64, comments ...Comment) Teacher {
	return Teacher{ID: id, Name: fmt.Sprintf("Преподаватель %d", id), Comments: append([]Comment{}, comments...)}
}

func comment(id int64, text string, date ...string) Comment {
	raw := "12:18 25.01.2025"
	if len(date) > 0 {
		raw = date[0]
	}
	return Comment{ID: id, DateRaw: raw, Text: text, SubjectTitle: ptr("Математика"), SourceTitle: ptr("Канал"),
		SourceLink: ptr("https://t.me/example/" + strconv.FormatInt(id, 10))}
}

type syncHarness struct {
	t       *testing.T
	ctx     context.Context
	db      *db.DB
	clock   *testclock.Fake
	api     *fakeAPI
	module  *Module
	adminID uuid.UUID
}

func newSyncHarness(t *testing.T, enabled bool) *syncHarness {
	h := &syncHarness{t: t, ctx: context.Background(), db: pgtest.New(t), clock: testclock.At(sNow), adminID: uuid.New()}
	h.api = &fakeAPI{t: t, etag: ptr(`"v1"`)}
	h.module = h.build(enabled, holder)
	h.exec(`INSERT INTO users (id, isu, name) VALUES ($1, $2, 'Synthetic admin')`, h.adminID, adminISU)
	return h
}

func (h *syncHarness) build(enabled bool, holder string) *Module {
	return New(Deps{DB: h.db, Clock: h.clock, Config: config.ReviewsSync{Enabled: enabled}, Holder: holder, Client: h.api})
}

func (h *syncHarness) exec(sql string, args ...any) {
	h.t.Helper()
	if _, err := h.db.Q(h.ctx).Exec(h.ctx, sql, args...); err != nil {
		h.t.Fatal(err)
	}
}

func (h *syncHarness) run() {
	h.t.Helper()
	if err := h.module.Run(h.ctx); err != nil {
		h.t.Fatal(err)
	}
}

type row struct {
	teacherISU                            int
	teacherName, text, dateRaw            string
	subjectTitle, sourceTitle, sourceLink *string
	writtenOn                             *time.Time
	writtenBeforeYear                     *int
	firstSeenAt, lastSeenAt               time.Time
	removedAt                             *time.Time
}

func (h *syncHarness) rows() map[int64]row {
	h.t.Helper()
	rows, err := h.db.Q(h.ctx).Query(h.ctx, `
		SELECT external_id, teacher_isu, teacher_name, text, date_raw, subject_title, source_title, source_link,
			written_on, written_before_year, first_seen_at, last_seen_at, removed_at
		FROM external_teacher_reviews`)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	out := map[int64]row{}
	for rows.Next() {
		var id int64
		var r row
		if err := rows.Scan(&id, &r.teacherISU, &r.teacherName, &r.text, &r.dateRaw, &r.subjectTitle, &r.sourceTitle,
			&r.sourceLink, &r.writtenOn, &r.writtenBeforeYear, &r.firstSeenAt, &r.lastSeenAt, &r.removedAt); err != nil {
			h.t.Fatal(err)
		}
		out[id] = r
	}
	return out
}

type stateRow struct {
	ports.ReviewSyncState
	etag        *string
	leaseHolder *string
}

func (h *syncHarness) state() stateRow {
	h.t.Helper()
	st, err := NewStore(h.db).State(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	out := stateRow{ReviewSyncState: st}
	if err := h.db.Q(h.ctx).QueryRow(h.ctx, `SELECT etag, lease_holder FROM external_review_sync_state`).Scan(&out.etag, &out.leaseHolder); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *syncHarness) auditRows() int {
	var n int
	if err := h.db.Q(h.ctx).QueryRow(h.ctx, `SELECT count(*) FROM admin_audit`).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

func eq[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func timeEq(t *testing.T, what string, got *time.Time, want time.Time) {
	t.Helper()
	if got == nil || !got.Equal(want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func counters(st stateRow) []int { return []int{st.LastAdded, st.LastUpdated, st.LastRemoved} }

func outcome(st stateRow) wire.ReviewSyncOutcome {
	if st.LastOutcome == nil {
		return ""
	}
	return *st.LastOutcome
}

func TestTheFirstRunInsertsEveryReviewWithItsTeacherDatesETagAndCounters(t *testing.T) {
	h := newSyncHarness(t, true)
	h.api.teachers = map[int64]Teacher{
		100001: teacher(100001, comment(1, "Первый", "12:18 25.01.2025"), comment(2, "Второй", "до 2024")),
		100002: teacher(100002, comment(3, "Третий", "")),
	}

	if err := h.module.Admin().StartManual(h.ctx, h.adminID); err != nil {
		t.Fatal(err)
	}

	eq(t, "calls", h.api.calls, []string{"/registry", "/teacher/100001", "/teacher/100002"})
	rows := h.rows()
	eq(t, "rows", len(rows), 3)
	r := rows[1]
	eq(t, "teacher", r.teacherISU, 100001)
	eq(t, "name", r.teacherName, "Преподаватель 100001")
	eq(t, "text", r.text, "Первый")
	eq(t, "subject", *r.subjectTitle, "Математика")
	eq(t, "source", *r.sourceTitle, "Канал")
	eq(t, "link", *r.sourceLink, "https://t.me/example/1")
	eq(t, "written on", r.writtenOn.Format(time.DateOnly), "2025-01-25")
	eq(t, "before year", r.writtenBeforeYear, (*int)(nil))
	timeEq(t, "first seen", ptr(r.firstSeenAt), sNow)
	timeEq(t, "last seen", ptr(r.lastSeenAt), sNow)
	eq(t, "removed", r.removedAt, (*time.Time)(nil))
	eq(t, "before year 2", *rows[2].writtenBeforeYear, 2024)
	eq(t, "written on 2", rows[2].writtenOn, (*time.Time)(nil))
	eq(t, "teacher 3", rows[3].teacherISU, 100002)
	eq(t, "date 3", rows[3].dateRaw, "")
	eq(t, "written on 3", rows[3].writtenOn, (*time.Time)(nil))
	eq(t, "before year 3", rows[3].writtenBeforeYear, (*int)(nil))

	st := h.state()
	eq(t, "etag", *st.etag, `"v1"`)
	eq(t, "outcome", outcome(st), wire.ReviewSyncOutcome("UPDATED"))
	eq(t, "error", st.LastError, (*string)(nil))
	eq(t, "running", st.RunningSince, (*time.Time)(nil))
	eq(t, "lease", st.leaseHolder, (*string)(nil))
	timeEq(t, "checked", st.LastCheckedAt, sNow)
	timeEq(t, "changed", st.LastChangedAt, sNow)
	timeEq(t, "success", st.LastSuccessAt, sNow)
	eq(t, "counters", counters(st), []int{3, 0, 0})
	eq(t, "teachers", st.TeachersTotal, 2)
	eq(t, "reviews", st.ReviewsTotal, 3)
}

func TestANotModifiedRegistryFetchesNoTeachersAndOnlyStampsTheCheck(t *testing.T) {
	h := newSyncHarness(t, true)
	h.api.teachers = map[int64]Teacher{100001: teacher(100001, comment(1, "Первый"), comment(2, "Второй"))}
	h.run()
	h.api.calls = nil
	later := sNow.Add(24 * time.Hour)
	h.clock.Set(later)

	h.run()

	eq(t, "calls", h.api.calls, []string{"/registry"})
	st := h.state()
	eq(t, "outcome", outcome(st), wire.ReviewSyncOutcome("UNCHANGED"))
	timeEq(t, "checked", st.LastCheckedAt, later)
	timeEq(t, "success", st.LastSuccessAt, later)
	timeEq(t, "changed", st.LastChangedAt, sNow)
	eq(t, "etag", *st.etag, `"v1"`)
	eq(t, "counters", counters(st), []int{2, 0, 0})
	eq(t, "reviews", st.ReviewsTotal, 2)
	eq(t, "running", st.RunningSince, (*time.Time)(nil))
	eq(t, "lease", st.leaseHolder, (*string)(nil))
	for id, r := range h.rows() {
		timeEq(t, fmt.Sprint("first seen ", id), ptr(r.firstSeenAt), sNow)
		timeEq(t, fmt.Sprint("last seen ", id), ptr(r.lastSeenAt), sNow)
	}
}

func TestChangedTextIsUpdatedInPlaceMissingReviewsAreRemovedAndReturningOnesRestored(t *testing.T) {
	h := newSyncHarness(t, true)
	h.api.teachers = map[int64]Teacher{
		100001: teacher(100001, comment(1, "Первый"), comment(2, "Второй")),
		100002: teacher(100002, comment(3, "Третий")),
	}
	h.run()

	second := sNow.Add(time.Hour)
	h.clock.Set(second)
	h.api.etag = ptr(`"v2"`)
	h.api.teachers = map[int64]Teacher{
		100001: teacher(100001, comment(1, "Первый, исправленный"), comment(2, "Второй")),
		100002: teacher(100002),
	}
	h.run()

	rows := h.rows()
	eq(t, "text", rows[1].text, "Первый, исправленный")
	timeEq(t, "first seen 1", ptr(rows[1].firstSeenAt), sNow)
	timeEq(t, "last seen 1", ptr(rows[1].lastSeenAt), second)
	timeEq(t, "last seen 2", ptr(rows[2].lastSeenAt), second)
	timeEq(t, "removed 3", rows[3].removedAt, second)
	timeEq(t, "last seen 3", ptr(rows[3].lastSeenAt), sNow)
	st := h.state()
	eq(t, "counters", counters(st), []int{0, 1, 1})
	eq(t, "etag", *st.etag, `"v2"`)
	eq(t, "reviews", st.ReviewsTotal, 2)

	third := second.Add(time.Hour)
	h.clock.Set(third)
	h.api.etag = ptr(`"v3"`)
	h.api.teachers = map[int64]Teacher{
		100001: teacher(100001, comment(1, "Первый, исправленный"), comment(2, "Второй")),
		100002: teacher(100002, comment(3, "Третий")),
		100003: teacher(100003, comment(4, "Четвёртый")),
	}
	h.run()

	rows = h.rows()
	eq(t, "removed 3", rows[3].removedAt, (*time.Time)(nil))
	timeEq(t, "last seen 3", ptr(rows[3].lastSeenAt), third)
	timeEq(t, "first seen 3", ptr(rows[3].firstSeenAt), sNow)
	timeEq(t, "first seen 4", ptr(rows[4].firstSeenAt), third)
	st = h.state()
	eq(t, "counters", counters(st), []int{1, 1, 0})
	eq(t, "teachers", st.TeachersTotal, 3)
	eq(t, "reviews", st.ReviewsTotal, 4)
}

func TestAReviewListedByTwoTeachersStaysWithTheFirst(t *testing.T) {
	h := newSyncHarness(t, true)
	h.api.teachers = map[int64]Teacher{
		100001: teacher(100001, comment(1, "Общий")),
		100002: teacher(100002, comment(1, "Общий"), comment(2, "Второй")),
	}
	h.run()

	rows := h.rows()
	eq(t, "teacher", rows[1].teacherISU, 100001)
	st := h.state()
	eq(t, "counters", counters(st), []int{2, 0, 0})
	eq(t, "reviews", st.ReviewsTotal, 2)
}

func TestAnUnknownTeacherHasItsReviewsRemovedAndTheRunCompletes(t *testing.T) {
	h := newSyncHarness(t, true)
	h.api.teachers = map[int64]Teacher{
		100001: teacher(100001, comment(1, "Первый")),
		100002: teacher(100002, comment(2, "Второй"), comment(3, "Третий")),
	}
	h.run()
	later := sNow.Add(time.Minute)
	h.clock.Set(later)
	h.api.etag = ptr(`"v2"`)
	h.api.registryIDs = []int64{100001, 100002}
	h.api.teachers = map[int64]Teacher{100001: teacher(100001, comment(1, "Первый"))}

	h.run()

	rows := h.rows()
	eq(t, "removed 1", rows[1].removedAt, (*time.Time)(nil))
	timeEq(t, "removed 2", rows[2].removedAt, later)
	timeEq(t, "removed 3", rows[3].removedAt, later)
	st := h.state()
	eq(t, "outcome", outcome(st), wire.ReviewSyncOutcome("UPDATED"))
	eq(t, "counters", counters(st), []int{0, 0, 2})
	eq(t, "teachers", st.TeachersTotal, 1)
	eq(t, "reviews", st.ReviewsTotal, 1)
	eq(t, "etag", *st.etag, `"v2"`)
}

func TestAFailingTeacherChangesNoRowKeepsTheETagAndTheNextRunAppliesTheSnapshot(t *testing.T) {
	h := newSyncHarness(t, true)
	h.api.teachers = map[int64]Teacher{
		100001: teacher(100001, comment(1, "Первый")),
		100002: teacher(100002, comment(2, "Второй")),
		100003: teacher(100003, comment(3, "Третий")),
	}
	h.run()
	failedAt := sNow.Add(time.Minute)
	h.clock.Set(failedAt)
	h.api.etag = ptr(`"v2"`)
	h.api.teachers = map[int64]Teacher{
		100001: teacher(100001, comment(1, "Первый, исправленный")),
		100002: teacher(100002),
		100003: teacher(100003, comment(3, "Третий")),
	}
	h.api.failOn = 3

	h.run()

	rows := h.rows()
	eq(t, "text", rows[1].text, "Первый")
	for id, r := range rows {
		if r.removedAt != nil || !r.lastSeenAt.Equal(sNow) {
			t.Fatalf("row %d changed: %+v", id, r)
		}
	}
	st := h.state()
	eq(t, "outcome", outcome(st), wire.ReviewSyncOutcome("FAILED"))
	eq(t, "error", *st.LastError, "HTTP 503 /teacher/100003")
	eq(t, "etag", *st.etag, `"v1"`)
	timeEq(t, "checked", st.LastCheckedAt, failedAt)
	timeEq(t, "success", st.LastSuccessAt, sNow)
	timeEq(t, "changed", st.LastChangedAt, sNow)
	eq(t, "reviews", st.ReviewsTotal, 3)
	eq(t, "running", st.RunningSince, (*time.Time)(nil))
	eq(t, "lease", st.leaseHolder, (*string)(nil))

	h.api.failOn = 0
	h.api.calls = nil
	h.run()

	eq(t, "calls", h.api.calls, []string{"/registry", "/teacher/100001", "/teacher/100002", "/teacher/100003"})
	rows = h.rows()
	eq(t, "text", rows[1].text, "Первый, исправленный")
	timeEq(t, "removed 2", rows[2].removedAt, failedAt)
	st = h.state()
	eq(t, "outcome", outcome(st), wire.ReviewSyncOutcome("UPDATED"))
	eq(t, "error", st.LastError, (*string)(nil))
	eq(t, "etag", *st.etag, `"v2"`)
	eq(t, "counters", counters(st), []int{0, 1, 1})
}

func TestAnEmptyRegistryFailsAndRemovesNothing(t *testing.T) {
	h := newSyncHarness(t, true)
	h.api.teachers = map[int64]Teacher{100001: teacher(100001, comment(1, "Первый"))}
	h.run()
	h.api.etag = ptr(`"v2"`)
	h.api.teachers = nil

	h.run()

	eq(t, "removed", h.rows()[1].removedAt, (*time.Time)(nil))
	st := h.state()
	eq(t, "outcome", outcome(st), wire.ReviewSyncOutcome("FAILED"))
	eq(t, "error", *st.LastError, "MAPPING /registry empty")
	eq(t, "etag", *st.etag, `"v1"`)
}

func TestAHeldLeaseRejectsAManualStartAndAScheduledRunUntilItExpires(t *testing.T) {
	h := newSyncHarness(t, true)
	h.api.teachers = map[int64]Teacher{100001: teacher(100001, comment(1, "Первый"))}
	claimed, err := NewStore(h.db).Claim(h.ctx, "node-b/2", sNow)
	if err != nil || !claimed {
		t.Fatalf("claim = %v, %v", claimed, err)
	}

	err = h.module.Admin().StartManual(h.ctx, h.adminID)
	if e := apierr.From(err); e.Status != http.StatusConflict || e.Code != apierr.BusinessRule || e.Message != "Reviews sync is already running" {
		t.Fatalf("start = %v", err)
	}
	h.run()
	h.clock.Set(sNow.Add(LeaseTTL - time.Second))
	h.run()
	eq(t, "calls", len(h.api.calls), 0)
	eq(t, "audit", h.auditRows(), 0)
	st := h.state()
	timeEq(t, "running", st.RunningSince, sNow)
	eq(t, "lease", *st.leaseHolder, "node-b/2")

	h.clock.Set(sNow.Add(LeaseTTL + time.Second))
	h.run()

	eq(t, "calls", h.api.calls, []string{"/registry", "/teacher/100001"})
	st = h.state()
	eq(t, "outcome", outcome(st), wire.ReviewSyncOutcome("UPDATED"))
	eq(t, "running", st.RunningSince, (*time.Time)(nil))
	eq(t, "lease", st.leaseHolder, (*string)(nil))
}

func TestAKotlinClaimWithoutHolderIsFreeOnlyAfterSixHours(t *testing.T) {
	h := newSyncHarness(t, true)
	h.api.teachers = map[int64]Teacher{100001: teacher(100001, comment(1, "Первый"))}
	h.exec(`UPDATE external_review_sync_state SET running_since = $1`, sNow)

	h.clock.Set(sNow.Add(5 * time.Hour))
	h.run()
	eq(t, "calls", len(h.api.calls), 0)

	h.clock.Set(sNow.Add(7 * time.Hour))
	h.run()
	eq(t, "calls", h.api.calls, []string{"/registry", "/teacher/100001"})
}

func TestARunThatLostItsLeaseWritesNothing(t *testing.T) {
	h := newSyncHarness(t, true)
	h.api.teachers = map[int64]Teacher{100001: teacher(100001, comment(1, "Первый"))}
	store := NewStore(h.db)
	if ok, err := store.Claim(h.ctx, holder, sNow); err != nil || !ok {
		t.Fatalf("claim = %v, %v", ok, err)
	}
	// Another instance took the lease over after it expired.
	if ok, err := store.Claim(h.ctx, "node-b/2", sNow.Add(LeaseTTL+time.Second)); err != nil || !ok {
		t.Fatalf("takeover = %v, %v", ok, err)
	}

	_, err := store.ApplySnapshot(h.ctx, holder, Snapshot{ETag: ptr(`"v9"`), Teachers: []Teacher{teacher(100001, comment(1, "x"))}}, sNow.Add(LeaseTTL+2*time.Second))
	if !errors.Is(err, errLeaseLost) {
		t.Fatalf("apply = %v, want lost", err)
	}
	if err := store.RecordFailure(h.ctx, holder, sNow, "HTTP 503 /registry"); !errors.Is(err, errLeaseLost) {
		t.Fatalf("record = %v, want lost", err)
	}
	if err := store.Release(h.ctx, holder); err != nil {
		t.Fatal(err)
	}
	eq(t, "rows", len(h.rows()), 0)
	st := h.state()
	eq(t, "lease", *st.leaseHolder, "node-b/2")
	eq(t, "etag", st.etag, (*string)(nil))
	eq(t, "outcome", st.LastOutcome, (*wire.ReviewSyncOutcome)(nil))
}

func TestADisabledSyncNeitherRunsOnScheduleNorStartsManually(t *testing.T) {
	h := newSyncHarness(t, false)
	h.api.teachers = map[int64]Teacher{100001: teacher(100001, comment(1, "Первый"))}

	h.run()
	err := h.module.Admin().StartManual(h.ctx, h.adminID)
	if e := apierr.From(err); e.Status != http.StatusConflict || e.Message != "Reviews sync is disabled" {
		t.Fatalf("start = %v", err)
	}

	eq(t, "calls", len(h.api.calls), 0)
	eq(t, "audit", h.auditRows(), 0)
	st := h.state()
	eq(t, "outcome", st.LastOutcome, (*wire.ReviewSyncOutcome)(nil))
	eq(t, "running", st.RunningSince, (*time.Time)(nil))
}

func TestAManualStartIsAuditedForTheAdmin(t *testing.T) {
	h := newSyncHarness(t, true)
	h.api.teachers = map[int64]Teacher{100001: teacher(100001, comment(1, "Первый"))}

	if err := h.module.Admin().StartManual(h.ctx, h.adminID); err != nil {
		t.Fatal(err)
	}

	var action, target string
	var details *string
	if err := h.db.Q(h.ctx).QueryRow(h.ctx, `SELECT action, target, details FROM admin_audit WHERE actor_id = $1`, h.adminID).
		Scan(&action, &target, &details); err != nil {
		t.Fatal(err)
	}
	eq(t, "audit", []any{action, target, details}, []any{"REVIEWS_SYNC_STARTED", "reviews-sync", (*string)(nil)})
}

func TestAManualStartTheSchedulerDropsReleasesTheLease(t *testing.T) {
	h := newSyncHarness(t, true)
	h.module = New(Deps{DB: h.db, Clock: h.clock, Config: config.ReviewsSync{Enabled: true}, Holder: holder, Client: h.api,
		Trigger: func(string) (bool, error) { return false, nil }})

	err := h.module.Admin().StartManual(h.ctx, h.adminID)
	if e := apierr.From(err); e.Status != http.StatusConflict || e.Message != "Reviews sync is already running" {
		t.Fatalf("start = %v", err)
	}
	st := h.state()
	eq(t, "lease", st.leaseHolder, (*string)(nil))
	eq(t, "running", st.RunningSince, (*time.Time)(nil))
}

func TestAManualStartIsRunByTheTriggeredJobUnderItsClaim(t *testing.T) {
	h := newSyncHarness(t, true)
	h.api.teachers = map[int64]Teacher{100001: teacher(100001, comment(1, "Первый"))}
	var triggered []string
	h.module = New(Deps{DB: h.db, Clock: h.clock, Config: config.ReviewsSync{Enabled: true}, Holder: holder, Client: h.api,
		Trigger: func(name string) (bool, error) { triggered = append(triggered, name); return true, nil }})

	if err := h.module.Admin().StartManual(h.ctx, h.adminID); err != nil {
		t.Fatal(err)
	}
	eq(t, "triggered", triggered, []string{Job})
	eq(t, "lease", *h.state().leaseHolder, holder)

	// The job adopts the claim instead of finding the sync running.
	h.run()
	eq(t, "calls", h.api.calls, []string{"/registry", "/teacher/100001"})
	eq(t, "lease", h.state().leaseHolder, (*string)(nil))
}

func TestCopiesAndCounts(t *testing.T) {
	h := newSyncHarness(t, true)
	h.api.teachers = map[int64]Teacher{
		100001: teacher(100001, comment(1, "Первый"), comment(2, "Второй")),
		100002: teacher(100002, comment(3, "Третий")),
		100003: teacher(100003, comment(4, "Четвёртый")),
	}
	h.run()
	h.api.etag = ptr(`"v2"`)
	h.api.registryIDs = []int64{100001, 100002, 100003}
	delete(h.api.teachers, 100003)
	h.clock.Set(sNow.Add(time.Hour))
	h.run()

	counts, err := h.module.Admin().Counts(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "counts", counts, ports.ReviewCopyCounts{Total: 4, Active: 3, Removed: 1, ActiveTeachers: 2})

	copies := h.module.Copies()
	list, err := copies.ActiveForTeacher(h.ctx, 100001)
	if err != nil || len(list) != 2 {
		t.Fatalf("active for teacher = %+v, %v", list, err)
	}
	if list, err := copies.ActiveForTeacher(h.ctx, 100003); err != nil || len(list) != 0 {
		t.Fatalf("removed teacher = %+v, %v", list, err)
	}
	all, err := copies.AllActive(h.ctx)
	if err != nil || len(all) != 3 {
		t.Fatalf("all active = %d, %v", len(all), err)
	}
	first := list[0]
	if first.Provider != ports.ReviewProviderReviewsWorkGd || first.WrittenOn == nil || first.WrittenOn.String() != "2025-01-25" {
		t.Fatalf("copy = %+v", first)
	}
	got, err := copies.ActiveCopy(h.ctx, first.ID)
	if err != nil || got == nil || got.ExternalID != first.ExternalID {
		t.Fatalf("active copy = %+v, %v", got, err)
	}
	var removedID uuid.UUID
	if err := h.db.Q(h.ctx).QueryRow(h.ctx, `SELECT id FROM external_teacher_reviews WHERE external_id = 4`).Scan(&removedID); err != nil {
		t.Fatal(err)
	}
	if got, err := copies.ActiveCopy(h.ctx, removedID); err != nil || got != nil {
		t.Fatalf("removed copy = %+v, %v", got, err)
	}
	if err := copies.SetScore(h.ctx, first.ID, 7); err != nil {
		t.Fatal(err)
	}
	got, _ = copies.ActiveCopy(h.ctx, first.ID)
	eq(t, "score", got.Score, 7)

	names, err := copies.ActiveTeacherNames(h.ctx, []int{100001, 100003, 100009})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "names", names, map[int]string{100001: "Преподаватель 100001"})
	if names, err := copies.ActiveTeacherNames(h.ctx, nil); err != nil || len(names) != 0 {
		t.Fatalf("no names = %v, %v", names, err)
	}
}

func TestTheJobRunsDailyAtFive(t *testing.T) {
	h := newSyncHarness(t, true)
	jobs := h.module.Jobs()
	if len(jobs) != 1 || jobs[0].Name != Job || jobs[0].Cron != "0 0 5 * * *" {
		t.Fatalf("jobs = %+v", jobs)
	}
	eq(t, "switch", h.module.Switch(), "REVIEWS_SYNC_ENABLED")
}
