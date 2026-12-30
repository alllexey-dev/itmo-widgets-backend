package schedule

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

var syncDay = date("2026-09-08")

var nextOwner atomic.Int32

func init() { nextOwner.Store(990001) }

type syncCase struct {
	t   *testing.T
	w   *world
	m   *Module
	ctx context.Context
}

func newSync(t *testing.T) *syncCase {
	w, m := newPG(t)
	return &syncCase{t: t, w: w, m: m, ctx: context.Background()}
}

func (c *syncCase) owner() int {
	isu := int(nextOwner.Add(1))
	c.w.person(c.t, isu, wire.SharingVisibilityNobody)
	return isu
}

func syncLesson(isu int, pairID int64, d jsonx.LocalDate) lesson {
	return lesson{userISU: isu, LessonDto: wire.LessonDto{
		PairID: pairID, Date: d, SubjectID: 1, SubjectName: "Synthetic subject", Start: at("09:00"), End: at("10:30"),
		Type: "Лекция", TypeID: 1, GroupName: "M3100", FlowID: 1, FlowTypeID: 1, Format: "Очно", FormatID: 1,
	}}
}

func (c *syncCase) sync(isu int, from, to jsonx.LocalDate, lessons ...lesson) error {
	return c.m.svc.syncLessons(c.ctx, isu, from, to, lessons)
}

func (c *syncCase) mustSync(isu int, from, to jsonx.LocalDate, lessons ...lesson) {
	c.t.Helper()
	if err := c.sync(isu, from, to, lessons...); err != nil {
		c.t.Fatal(err)
	}
}

// snapshot is the owner's stored rows around syncDay by row id.
func (c *syncCase) snapshot(isu int) map[uuid.UUID]lesson {
	c.t.Helper()
	rows, err := c.m.svc.store.lessonsOf(c.ctx, isu, syncDay.AddDays(-10), syncDay.AddDays(10))
	if err != nil {
		c.t.Fatal(err)
	}
	ids := c.ids(isu)
	out := map[uuid.UUID]lesson{}
	for _, r := range rows {
		out[ids[r.PairID]] = r
	}
	return out
}

func (c *syncCase) ids(isu int) map[int64]uuid.UUID {
	c.t.Helper()
	rows, err := c.w.db.Pool().Query(c.ctx, `SELECT pair_id, id FROM schedule_lessons WHERE user_isu = $1`, isu)
	if err != nil {
		c.t.Fatal(err)
	}
	defer rows.Close()
	out := map[int64]uuid.UUID{}
	for rows.Next() {
		var pair int64
		var id uuid.UUID
		if err := rows.Scan(&pair, &id); err != nil {
			c.t.Fatal(err)
		}
		out[pair] = id
	}
	return out
}

func (c *syncCase) assertSnapshot(isu int, want ...lesson) {
	c.t.Helper()
	expected := map[uuid.UUID]lesson{}
	for _, l := range want {
		expected[lessonID(l.PairID, l.userISU)] = l
	}
	if got := c.snapshot(isu); !maps.EqualFunc(expected, got, sameLesson) {
		c.t.Fatalf("snapshot of %d:\n got %+v\nwant %+v", isu, got, expected)
	}
}

// serialized runs first until it holds the owner lock, then second until PostgreSQL makes it wait on first.
func (c *syncCase) serialized(isu int, first, second func() error) {
	c.t.Helper()
	g := c.w.gate
	g.arm(isu)
	defer g.open()
	errs := make([]error, 2)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); errs[0] = first() }()
	g.awaitFirstLocked(c.t)
	wg.Add(1)
	go func() { defer wg.Done(); errs[1] = second() }()
	g.awaitSecondBlocked(c.t, c.w.db)
	g.open()
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		c.t.Fatal(err)
	}
}

func sameLesson(a, b lesson) bool {
	x, errX := jsonx.Marshal(a.LessonDto)
	y, errY := jsonx.Marshal(b.LessonDto)
	return a.userISU == b.userISU && errX == nil && errY == nil && string(x) == string(y)
}

func refused(t *testing.T, err error, message string) {
	t.Helper()
	var e *apierr.Error
	if !errors.As(err, &e) || e.Code != apierr.InvalidRequestData || e.Message != message {
		t.Fatalf("got %v, want invalid_request_data %q", err, message)
	}
}

func TestConcurrentDisjointSnapshotsOfAnEmptyRangeKeepOnlyTheLastSerializedWriter(t *testing.T) {
	c := newSync(t)
	isu := c.owner()
	before, after := syncLesson(isu, 10, syncDay.AddDays(-1)), syncLesson(isu, 11, syncDay.AddDays(1))
	c.mustSync(isu, before.Date, after.Date, before, after)
	first := []lesson{syncLesson(isu, 20, syncDay), syncLesson(isu, 21, syncDay)}
	second := []lesson{syncLesson(isu, 30, syncDay), syncLesson(isu, 31, syncDay)}

	// No row in the day can serialize the two DELETEs instead of the owner lock.
	c.serialized(isu,
		func() error { return c.sync(isu, syncDay, syncDay, first...) },
		func() error { return c.sync(isu, syncDay, syncDay, second...) })

	c.assertSnapshot(isu, append([]lesson{before, after}, second...)...)
}

func TestConcurrentEmptySnapshotClearsTheRangeOnly(t *testing.T) {
	c := newSync(t)
	isu := c.owner()
	outside := syncLesson(isu, 10, syncDay.AddDays(-1))
	c.mustSync(isu, outside.Date, syncDay, outside)

	c.serialized(isu,
		func() error { return c.sync(isu, syncDay, syncDay, syncLesson(isu, 20, syncDay)) },
		func() error { return c.sync(isu, syncDay, syncDay) })

	c.assertSnapshot(isu, outside)
}

func TestOverlappingRangesSerializeAndOutsideRowsSurvive(t *testing.T) {
	c := newSync(t)
	isu := c.owner()
	outside := []lesson{syncLesson(isu, 10, syncDay.AddDays(-1)), syncLesson(isu, 11, syncDay.AddDays(3))}
	c.mustSync(isu, syncDay.AddDays(-1), syncDay.AddDays(3), outside...)
	retained, removed := syncLesson(isu, 20, syncDay), syncLesson(isu, 21, syncDay.AddDays(1))
	second := []lesson{syncLesson(isu, 30, syncDay.AddDays(1)), syncLesson(isu, 31, syncDay.AddDays(2))}

	c.serialized(isu,
		func() error { return c.sync(isu, syncDay, syncDay.AddDays(1), retained, removed) },
		func() error { return c.sync(isu, syncDay.AddDays(1), syncDay.AddDays(2), second...) })

	c.assertSnapshot(isu, append(append(outside, retained), second...)...)
}

func TestDifferentOwnersSyncTheSamePairWithoutWaiting(t *testing.T) {
	c := newSync(t)
	firstISU, secondISU := c.owner(), c.owner()
	firstLesson, secondLesson := syncLesson(firstISU, 10, syncDay), syncLesson(secondISU, 10, syncDay)
	g := c.w.gate
	g.arm(firstISU)
	defer g.open()
	done := make(chan error, 1)
	go func() { done <- c.sync(firstISU, syncDay, syncDay, firstLesson) }()
	g.awaitFirstLocked(t)

	c.mustSync(secondISU, syncDay, syncDay, secondLesson)
	c.assertSnapshot(secondISU, secondLesson)
	c.assertSnapshot(firstISU)
	g.open()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	c.assertSnapshot(firstISU, firstLesson)
}

func TestRepeatedSyncUpdatesAMovedPairKeepingItsRowID(t *testing.T) {
	c := newSync(t)
	isu := c.owner()
	original := uuid.New()
	if _, err := c.w.db.Pool().Exec(c.ctx, `INSERT INTO schedule_lessons (id, user_isu, date, pair_id, subject_id,
		subject_name, start_time, end_time, type, type_id, group_name, flow_id, flow_type_id, format, format_id)
		VALUES ($1, $2, $3, 10, 1, 'Synthetic subject', TIME '09:00', TIME '10:30', 'Лекция', 1, 'M3100', 1, 1, 'Очно', 1)`,
		original, isu, sqlDate(syncDay)); err != nil {
		t.Fatal(err)
	}
	updated := syncLesson(isu, 10, syncDay.AddDays(1))
	updated.SubjectName = "Updated synthetic subject"
	updated.Room = ptr("New room")

	for range 2 {
		c.mustSync(isu, syncDay, syncDay.AddDays(1), updated)
	}

	saved, err := c.m.svc.store.lessonsOf(c.ctx, isu, syncDay, syncDay.AddDays(1))
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 || !sameLesson(saved[0], updated) {
		t.Fatalf("saved %+v", saved)
	}
	if id := c.ids(isu)[10]; id != original {
		t.Fatalf("row id %s, want the original %s", id, original)
	}
}

func TestASQLFailureAfterTheDeleteAndAnEarlierUpsertRollsBackTheWholeSnapshot(t *testing.T) {
	c := newSync(t)
	isu := c.owner()
	removed, retained := syncLesson(isu, 10, syncDay), syncLesson(isu, 20, syncDay)
	c.mustSync(isu, syncDay, syncDay, removed, retained)
	updated := retained
	updated.SubjectName = "Must roll back"
	// Row ids come from the pair, so a trigger makes the later row fail in PostgreSQL instead of a forged id.
	if _, err := c.w.db.Pool().Exec(c.ctx, `
		CREATE FUNCTION refuse_pair_30() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.pair_id = 30 THEN RAISE EXCEPTION 'synthetic failure'; END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER refuse_pair_30 BEFORE INSERT ON schedule_lessons FOR EACH ROW EXECUTE FUNCTION refuse_pair_30()`); err != nil {
		t.Fatal(err)
	}

	if err := c.sync(isu, syncDay, syncDay, updated, syncLesson(isu, 30, syncDay)); err == nil ||
		!strings.Contains(err.Error(), "synthetic failure") {
		t.Fatalf("got %v", err)
	}

	c.assertSnapshot(isu, removed, retained)
}

func TestAnInvalidRangeLeavesTheSnapshot(t *testing.T) {
	c := newSync(t)
	isu := c.owner()
	existing := syncLesson(isu, 10, syncDay)
	c.mustSync(isu, syncDay, syncDay, existing)

	refused(t, c.sync(isu, syncDay.AddDays(1), syncDay), "Invalid schedule date range")
	c.assertSnapshot(isu, existing)
}

func TestALessonOutsideEitherBoundaryLeavesTheSnapshot(t *testing.T) {
	for _, offset := range []int{-1, 2} {
		c := newSync(t)
		isu := c.owner()
		existing := syncLesson(isu, 10, syncDay)
		c.mustSync(isu, syncDay, syncDay, existing)

		err := c.sync(isu, syncDay, syncDay.AddDays(1), syncLesson(isu, 20, syncDay), syncLesson(isu, 30, syncDay.AddDays(offset)))
		refused(t, err, "Schedule lesson date is outside requested range")
		c.assertSnapshot(isu, existing)
	}
}

// One repeated pair used to cost the student the whole upload.
func TestARepeatedPairIsStoredOnceAndTheRestOfTheSnapshotStays(t *testing.T) {
	c := newSync(t)
	isu := c.owner()
	c.mustSync(isu, syncDay, syncDay, syncLesson(isu, 10, syncDay))

	first, other := syncLesson(isu, 20, syncDay), syncLesson(isu, 30, syncDay.AddDays(1))
	upload := []lesson{first, first, other, syncLesson(isu, 20, syncDay.AddDays(1))}
	c.mustSync(isu, syncDay, syncDay.AddDays(1), upload...)
	c.assertSnapshot(isu, first, other)

	c.mustSync(isu, syncDay, syncDay.AddDays(1), upload...)
	c.assertSnapshot(isu, first, other)
}

func TestAForeignOwnerInALaterRowChangesNeitherSnapshot(t *testing.T) {
	c := newSync(t)
	isu, foreignISU := c.owner(), c.owner()
	existing, foreign := syncLesson(isu, 10, syncDay), syncLesson(foreignISU, 10, syncDay)
	c.mustSync(isu, syncDay, syncDay, existing)
	c.mustSync(foreignISU, syncDay, syncDay, foreign)

	refused(t, c.sync(isu, syncDay, syncDay, syncLesson(isu, 20, syncDay), syncLesson(foreignISU, 30, syncDay)),
		"Schedule lesson belongs to another user")
	c.assertSnapshot(isu, existing)
	c.assertSnapshot(foreignISU, foreign)
}

func TestAnOwnerRemovedBeforeLockingCannotChangeTheOrphanedSnapshot(t *testing.T) {
	c := newSync(t)
	isu := c.owner()
	existing := syncLesson(isu, 10, syncDay)
	c.mustSync(isu, syncDay, syncDay, existing)
	if _, err := c.w.db.Pool().Exec(c.ctx, `DELETE FROM users WHERE isu = $1`, isu); err != nil {
		t.Fatal(err)
	}

	err := c.sync(isu, syncDay, syncDay)
	var e *apierr.Error
	if !errors.As(err, &e) || e.Status != 404 || e.Message != "Schedule owner not found" {
		t.Fatalf("got %v", err)
	}
	c.assertSnapshot(isu, existing)
}

func limitsLesson(isu int, pairID int64) lesson {
	l := syncLesson(isu, pairID, date("2026-09-21"))
	l.TeacherFio, l.Room, l.Building = ptr(l.SubjectName), ptr(l.SubjectName), ptr(l.SubjectName)
	l.GroupName, l.Type, l.Format, l.TypeID, l.FlowID, l.FlowTypeID = "P3119", "Практика", "Практика", 3, 7002, 2
	return l
}

func TestASnapshotAtTheLimitsIsStoredAndOnePastThemIsRefusedWhole(t *testing.T) {
	c := newSync(t)
	isu := c.owner()
	day := date("2026-09-21")
	stored := func() int {
		var n int
		if err := c.w.db.Pool().QueryRow(c.ctx, `SELECT count(*) FROM schedule_lessons WHERE user_isu = $1`, isu).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	named := func(name, group string, note *string, label string) lesson {
		l := limitsLesson(isu, 1)
		l.SubjectName, l.GroupName, l.Note, l.Type, l.Format = name, group, note, label, label
		l.TeacherFio, l.Room, l.Building = ptr(name), ptr(name), ptr(name)
		return l
	}
	atLimits := make([]lesson, maxLessons)
	for i := range atLimits {
		atLimits[i] = limitsLesson(isu, int64(i+1))
	}
	atLimits[0] = named(strings.Repeat("Ф", maxName), "P3119", ptr(strings.Repeat("N", maxNote)), strings.Repeat("Т", maxLabel))
	c.mustSync(isu, day, day, atLimits...)
	if n := stored(); n != maxLessons {
		t.Fatalf("stored %d", n)
	}

	for _, l := range []lesson{
		named(strings.Repeat("Ф", maxName+1), "P3119", nil, "Практика"),
		named("Synthetic subject", strings.Repeat("P", maxName+1), nil, "Практика"),
		named("Synthetic subject", "P3119", ptr(strings.Repeat("N", maxNote+1)), "Практика"),
		named("Synthetic subject", "P3119", nil, strings.Repeat("Т", maxLabel+1)),
		// Kotlin counts UTF-16 units: a character outside the BMP is two.
		named(strings.Repeat("𝔸", maxName/2)+"x", "P3119", nil, "Практика"),
	} {
		refused(t, c.sync(isu, day, day, l), "Schedule lesson text is too long")
	}
	tooMany := make([]lesson, maxLessons+1)
	for i := range tooMany {
		tooMany[i] = limitsLesson(isu, int64(i+1))
	}
	refused(t, c.sync(isu, day, day, tooMany...), "Schedule snapshot has more than 2000 lessons")
	if n := stored(); n != maxLessons {
		t.Fatalf("a refused snapshot changed the rows: %d", n)
	}
}

func TestLessonIDIsJavaNameUUIDFromBytes(t *testing.T) {
	// UUID.nameUUIDFromBytes("3000001-100001".toByteArray()) in Java.
	if got := lessonID(3000001, 100001).String(); got != "97557e09-827f-33c2-91d3-92c2b9070d09" {
		t.Fatalf("got %s", got)
	}
}
