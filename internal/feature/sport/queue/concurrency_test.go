package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of the Kotlin SportQueueConcurrencyTest: owner row locks serialize every queue mutation, and a decision made
// after discovery always rereads state under the lock.

const (
	autoTable = "sport_auto_sign_entries"
	freeTable = "sport_free_sign_entries"
)

func (h *harness) status(table string, c candidate) string {
	var s string
	h.scalar(&s, `SELECT status FROM `+table+` WHERE id = $1`, c.EntryID)
	return s
}

func (h *harness) cancelled(table string, c candidate) bool {
	var b bool
	h.scalar(&b, `SELECT is_cancelled FROM `+table+` WHERE id = $1`, c.EntryID)
	return b
}

func (h *harness) attempts(table string, c candidate) int {
	var n int
	h.scalar(&n, `SELECT notification_attempts FROM `+table+` WHERE id = $1`, c.EntryID)
	return n
}

func (h *harness) timestamp(table string, c candidate, column string) *time.Time {
	var t *time.Time
	h.scalar(&t, `SELECT `+column+` FROM `+table+` WHERE id = $1`, c.EntryID)
	return t
}

func (h *harness) realLesson(c candidate) *int64 {
	var id *int64
	h.scalar(&id, `SELECT real_lesson_id FROM sport_auto_sign_entries WHERE id = $1`, c.EntryID)
	return id
}

func (h *harness) countEntries(table string, user uuid.UUID, activeOnly bool) int {
	sql := `SELECT count(*) FROM ` + table + ` WHERE user_id = $1`
	if activeOnly {
		sql += ` AND NOT is_cancelled`
	}
	return h.count(sql, user)
}

type result[T any] struct {
	v   T
	err error
}

// overlapping runs first and second for user so that second provably waits on first's owner lock.
func overlapping[T any](h *harness, user uuid.UUID, first, second func() (T, error)) (result[T], result[T]) {
	h.t.Helper()
	h.gate.arm(user)
	defer h.gate.release()
	left := make(chan result[T], 1)
	right := make(chan result[T], 1)
	go func() { v, err := first(); left <- result[T]{v, err} }()
	select {
	case <-h.gate.firstLocked:
	case <-time.After(10 * time.Second):
		h.t.Fatal("first owner transaction did not lock")
	}
	go func() { v, err := second(); right <- result[T]{v, err} }()
	h.gate.awaitSecondBlocked(h.t)
	h.gate.release()
	var l, r result[T]
	for i, ch := range []chan result[T]{left, right} {
		select {
		case v := <-ch:
			if i == 0 {
				l = v
			} else {
				r = v
			}
		case <-time.After(15 * time.Second):
			h.t.Fatal("overlapping call did not finish")
		}
	}
	h.gate.mu.Lock()
	h.gate.owner = nil
	h.gate.mu.Unlock()
	return l, r
}

// must is v, or a panic that fails the test when err is set.
func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestConcurrentAutoCreatesReturnOneEntryEvenWithExhaustedQuota(t *testing.T) {
	h := newHarness(t)
	h.autoSignLimit(1)
	user := h.owner()
	prototype := h.lesson(lessonOpt{})
	create := func() (wire.SportAutoSignEntry, error) { return h.s.createAuto(h.ctx(), user, prototype) }
	first, second := overlapping(h, user, create, create)
	if first.err != nil || second.err != nil || first.v.ID != second.v.ID {
		t.Fatalf("%v %v %d %d", first.err, second.err, first.v.ID, second.v.ID)
	}
	if again := must(create()); again.ID != first.v.ID {
		t.Fatalf("again %d", again.ID)
	}
	if n := h.countEntries(autoTable, user, true); n != 1 {
		t.Fatalf("%d entries", n)
	}
	if l := must(h.s.autoLimits(h.ctx(), user)); l.Available != 0 {
		t.Fatalf("available %d", l.Available)
	}
}

func TestConcurrentFreeCreatesPreserveTheFirstForceParameter(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	target := h.lesson(lessonOpt{})
	first, second := overlapping(h, user,
		func() (wire.SportFreeSignEntry, error) { return h.s.createFree(h.ctx(), user, target, false) },
		func() (wire.SportFreeSignEntry, error) { return h.s.createFree(h.ctx(), user, target, true) })
	if first.err != nil || second.err != nil || first.v.ID != second.v.ID || second.v.ForceSign {
		t.Fatalf("%+v %+v", first, second)
	}
	if n := h.countEntries(freeTable, user, true); n != 1 {
		t.Fatalf("%d entries", n)
	}
}

func TestConcurrentDifferentPrototypesCannotBothSpendTheLastQuotaSlot(t *testing.T) {
	h := newHarness(t)
	h.autoSignLimit(1)
	user := h.owner()
	p1 := h.lesson(lessonOpt{})
	p2 := h.lesson(lessonOpt{roomID: 11})
	first, second := overlapping(h, user,
		func() (wire.SportAutoSignEntry, error) { return h.s.createAuto(h.ctx(), user, p1) },
		func() (wire.SportAutoSignEntry, error) { return h.s.createAuto(h.ctx(), user, p2) })
	var e *apierr.Error
	if first.err != nil || !errors.As(second.err, &e) || e.Code != apierr.BusinessRule {
		t.Fatalf("%v %v", first.err, second.err)
	}
	if n := h.countEntries(autoTable, user, true); n != 1 {
		t.Fatalf("%d entries", n)
	}
}

func TestPartialUniqueConstraintsRejectDirectSQLDuplicates(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	prototype := h.lesson(lessonOpt{})
	target := h.lesson(lessonOpt{})
	h.auto(user, prototype, entryOpt{})
	h.free(user, target, entryOpt{})
	_, err := h.db.Pool().Exec(h.ctx(), `INSERT INTO sport_auto_sign_entries (
			user_id, prototype_lesson_id, target_section_id, target_section_name, target_section_level,
			target_lesson_level, target_type_id, target_time_slot_id, target_building_id,
			target_teacher_isu, target_teacher_name, target_room_id, target_room_name,
			target_starts_at, target_ends_at)
		SELECT user_id, prototype_lesson_id, target_section_id, target_section_name, target_section_level,
			target_lesson_level, target_type_id, target_time_slot_id, target_building_id,
			target_teacher_isu, target_teacher_name, target_room_id, target_room_name,
			target_starts_at, target_ends_at
		FROM sport_auto_sign_entries WHERE user_id = $1 AND prototype_lesson_id = $2`, user, prototype)
	if err == nil {
		t.Fatal("auto duplicate inserted")
	}
	if _, err := h.db.Pool().Exec(h.ctx(), `INSERT INTO sport_free_sign_entries (user_id, lesson_id, force_sign)
		VALUES ($1, $2, false)`, user, target); err == nil {
		t.Fatal("free duplicate inserted")
	}
}

func TestReplacingCompletedEntriesReleasesTheUniqueSlotFirst(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	prototype := h.lesson(lessonOpt{})
	target := h.lesson(lessonOpt{})
	oldAuto := h.auto(user, prototype, entryOpt{status: wire.QueueEntryStatusExpired})
	oldFree := h.free(user, target, entryOpt{status: wire.QueueEntryStatusSatisfied})
	newAuto := must(h.s.createAuto(h.ctx(), user, prototype))
	newFree := must(h.s.createFree(h.ctx(), user, target, false))
	if newAuto.ID == oldAuto.EntryID || newFree.ID == oldFree.EntryID {
		t.Fatal("entries not replaced")
	}
	if !h.cancelled(autoTable, oldAuto) || !h.cancelled(freeTable, oldFree) {
		t.Fatal("old entries not cancelled")
	}
	if h.countEntries(autoTable, user, true) != 1 || h.countEntries(freeTable, user, true) != 1 ||
		h.countEntries(autoTable, user, false) != 2 || h.countEntries(freeTable, user, false) != 2 {
		t.Fatal("counts")
	}
	if !newAuto.CreatedAt.Equal(h.now()) || !newFree.CreatedAt.Equal(h.now()) {
		t.Fatalf("created at %v %v", newAuto.CreatedAt, newFree.CreatedAt)
	}
}

func TestMultiplePrototypesBoundToOneRealLessonSatisfyAndCancel(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	proto := func() int64 { return h.lesson(lessonOpt{start: start.Add(-predictionPeriod)}) }
	first := h.auto(user, proto(), entryOpt{status: wire.QueueEntryStatusNotified, real: &target})
	second := h.auto(user, proto(), entryOpt{status: wire.QueueEntryStatusNotified, real: &target})
	expired := h.auto(user, proto(), entryOpt{status: wire.QueueEntryStatusExpired, real: &target})

	if !must(h.s.satisfyAutoByLesson(h.ctx(), user, target)) {
		t.Fatal("nothing satisfied")
	}
	if must(h.s.satisfyAutoByLesson(h.ctx(), user, target)) {
		t.Fatal("satisfied twice")
	}
	if h.status(autoTable, first) != "SATISFIED" || h.status(autoTable, second) != "SATISFIED" ||
		h.status(autoTable, expired) != "EXPIRED" {
		t.Fatal("statuses")
	}
	satisfiedAt := h.timestamp(autoTable, first, "satisfied_at")
	h.clock.Advance(time.Second)
	must(h.s.satisfyAutoByLesson(h.ctx(), user, target))
	if !h.timestamp(autoTable, first, "satisfied_at").Equal(*satisfiedAt) {
		t.Fatal("satisfied_at moved")
	}
	for range 2 {
		if err := h.s.cancelAutoByLesson(h.ctx(), user, target); err != nil {
			t.Fatal(err)
		}
	}
	must(h.s.satisfyAutoByLesson(h.ctx(), user, target))
	for _, c := range []candidate{first, second, expired} {
		if !h.cancelled(autoTable, c) {
			t.Fatal("not cancelled")
		}
	}
	if h.status(autoTable, expired) != "EXPIRED" {
		t.Fatal("expired changed")
	}
}

func TestAutoCancellationAfterDiscoveryCannotBeOverwrittenByReservation(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	h.registerDevice(user, "ANDROID", true)
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	entry := h.auto(user, h.lesson(lessonOpt{start: start.Add(-predictionPeriod)}), entryOpt{})
	c := h.unresolvedCandidate(target, entry.EntryID)

	if err := h.s.cancelAuto(h.ctx(), user, entry.EntryID); err != nil {
		t.Fatal(err)
	}
	cancelledAt := h.timestamp(autoTable, entry, "cancelled_at")
	h.clock.Advance(time.Second)
	if err := h.s.cancelAuto(h.ctx(), user, entry.EntryID); err != nil {
		t.Fatal(err)
	}
	if in := must(h.s.prepareAuto(h.ctx(), c, target, true)); in != nil {
		t.Fatal("reserved a cancelled entry")
	}
	if !h.cancelled(autoTable, entry) || !h.timestamp(autoTable, entry, "cancelled_at").Equal(*cancelledAt) ||
		h.attempts(autoTable, entry) != 0 || h.status(autoTable, entry) != "WAITING" {
		t.Fatal("state changed")
	}
}

func TestFreeCancellationAfterDiscoveryCannotBeOverwrittenByReservation(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	h.registerDevice(user, "ANDROID", true)
	target := h.lesson(lessonOpt{})
	entry := h.free(user, target, entryOpt{})
	found := must(h.s.st.freeCandidates(h.ctx(), []int64{target}))[target]
	if len(found) != 1 || found[0] != entry {
		t.Fatalf("candidates %v", found)
	}
	if err := h.s.cancelFree(h.ctx(), user, entry.EntryID); err != nil {
		t.Fatal(err)
	}
	cancelledAt := h.timestamp(freeTable, entry, "cancelled_at")
	h.clock.Advance(time.Second)
	if err := h.s.cancelFree(h.ctx(), user, entry.EntryID); err != nil {
		t.Fatal(err)
	}
	if err := h.s.cancelFreeByLesson(h.ctx(), user, target); err != nil {
		t.Fatal(err)
	}
	if in := must(h.s.prepareFree(h.ctx(), found[0], target)); in != nil {
		t.Fatal("reserved a cancelled entry")
	}
	if !h.cancelled(freeTable, entry) || !h.timestamp(freeTable, entry, "cancelled_at").Equal(*cancelledAt) ||
		h.attempts(freeTable, entry) != 0 {
		t.Fatal("state changed")
	}
}

func TestSatisfactionAfterDiscoveryBlocksBothKindsOfReservation(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	h.registerDevice(user, "ANDROID", true)
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	autoEntry := h.auto(user, h.lesson(lessonOpt{start: start.Add(-predictionPeriod)}), entryOpt{})
	freeEntry := h.free(user, target, entryOpt{})
	ac := h.unresolvedCandidate(target, autoEntry.EntryID)
	if err := h.s.satisfyAuto(h.ctx(), user, autoEntry.EntryID); err != nil {
		t.Fatal(err)
	}
	if err := h.s.satisfyFree(h.ctx(), user, freeEntry.EntryID); err != nil {
		t.Fatal(err)
	}
	if in := must(h.s.prepareAuto(h.ctx(), ac, target, true)); in != nil {
		t.Fatal("auto reserved")
	}
	if in := must(h.s.prepareFree(h.ctx(), freeEntry, target)); in != nil {
		t.Fatal("free reserved")
	}
	if h.status(autoTable, autoEntry) != "SATISFIED" || h.status(freeTable, freeEntry) != "SATISFIED" ||
		h.attempts(autoTable, autoEntry) != 0 || h.attempts(freeTable, freeEntry) != 0 {
		t.Fatal("state")
	}
}

// syncBookings is what the catalog's booking sync does with the queues: store the sign-ups and mirror them, under
// the owner lock, in one transaction.
func (h *harness) syncBookings(user uuid.UUID, lessonIDs ...int64) error {
	return h.db.InTx(h.ctx(), func(ctx context.Context) error {
		if _, err := h.gate.LockByID(ctx, user); err != nil {
			return err
		}
		for _, id := range lessonIDs {
			if _, err := h.db.Q(ctx).Exec(ctx, `INSERT INTO sport_bookings (user_id, lesson_id, created_at)
				VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, user, id, h.now()); err != nil {
				return err
			}
		}
		return h.m.Entries().SyncBookings(ctx, user, lessonIDs)
	})
}

func TestCleanupRacingWithBookingSyncCannotReplaceCommittedSatisfaction(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	target := h.lesson(lessonOpt{start: h.now().Add(30 * time.Minute)})
	entry := h.free(user, target, entryOpt{})
	found := must(h.s.st.expiredFreeCandidates(h.ctx(), freeExpiryHorizon(h.now())))
	if len(found) != 1 {
		t.Fatalf("candidates %v", found)
	}
	sync, cleanup := overlapping(h, user,
		func() (bool, error) { return true, h.syncBookings(user, target) },
		func() (bool, error) { return true, h.s.expireFree(h.ctx(), found[0]) })
	if sync.err != nil || cleanup.err != nil {
		t.Fatal(sync.err, cleanup.err)
	}
	if h.status(freeTable, entry) != "SATISFIED" || h.timestamp(freeTable, entry, "expired_at") != nil {
		t.Fatal("satisfaction replaced")
	}
}

func TestSyncBookingsRequiresTheCallersTransaction(t *testing.T) {
	h := newHarness(t)
	if err := h.m.Entries().SyncBookings(h.ctx(), h.owner(), nil); err == nil {
		t.Fatal("ran outside a transaction")
	}
}

func TestReservationWithoutARegisteredDeviceKeepsWaiting(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	entry := h.auto(user, h.lesson(lessonOpt{start: start.Add(-predictionPeriod)}), entryOpt{maxAttempts: 2})
	if in := must(h.s.prepareAuto(h.ctx(), entry, target, true)); in != nil {
		t.Fatal("reserved without a device")
	}
	if h.status(autoTable, entry) != "WAITING" || h.attempts(autoTable, entry) != 0 ||
		h.timestamp(autoTable, entry, "first_notified_at") != nil || h.realLesson(entry) != nil {
		t.Fatal("state changed")
	}
	freeTarget := h.lesson(lessonOpt{})
	freeEntry := h.free(user, freeTarget, entryOpt{maxAttempts: 2})
	for range 3 {
		if in := must(h.s.prepareFree(h.ctx(), freeEntry, freeTarget)); in != nil {
			t.Fatal("reserved without a device")
		}
		h.clock.Advance(15 * time.Minute)
	}
	if h.status(freeTable, freeEntry) != "WAITING" || h.attempts(freeTable, freeEntry) != 0 {
		t.Fatal("free state changed")
	}
	h.registerDevice(user, "ANDROID", true)
	in := must(h.s.prepareFree(h.ctx(), freeEntry, freeTarget))
	if in == nil || in.Attempt != 1 || h.status(freeTable, freeEntry) != "NOTIFIED" {
		t.Fatalf("free %+v", in)
	}
}

func TestIOSDeviceWithAlertsOffIsNoDeliveryTarget(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	target := h.lesson(lessonOpt{})
	entry := h.free(user, target, entryOpt{maxAttempts: 2})
	h.registerDevice(user, "IOS", false)
	if in := must(h.s.prepareFree(h.ctx(), entry, target)); in != nil {
		t.Fatal("reserved for an iOS device with alerts off")
	}
	h.registerDevice(user, "IOS", true)
	if in := must(h.s.prepareFree(h.ctx(), entry, target)); in == nil || in.Attempt != 1 {
		t.Fatal("not reserved")
	}
}

func TestAutoReservationDebounceMaximumAndImmutableBinding(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	h.registerDevice(user, "ANDROID", true)
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	other := h.lesson(lessonOpt{start: start})
	entry := h.auto(user, h.lesson(lessonOpt{start: start.Add(-predictionPeriod)}), entryOpt{maxAttempts: 2})

	first := must(h.s.prepareAuto(h.ctx(), entry, target, true))
	if first == nil || first.Attempt != 1 {
		t.Fatal("first")
	}
	if must(h.s.prepareAuto(h.ctx(), entry, other, true)) != nil || must(h.s.prepareAuto(h.ctx(), entry, other, false)) != nil {
		t.Fatal("rebound")
	}
	h.clock.Advance(15*time.Minute - time.Second)
	if must(h.s.prepareAuto(h.ctx(), entry, target, false)) != nil {
		t.Fatal("debounce")
	}
	h.clock.Advance(time.Second)
	last := must(h.s.prepareAuto(h.ctx(), entry, target, false))
	if last == nil || last.Attempt != 2 || h.status(autoTable, entry) != "GAVE_UP_NOTIFYING" {
		t.Fatal("last")
	}
	if must(h.s.isIntentCurrent(h.ctx(), first)) || !must(h.s.isIntentCurrent(h.ctx(), last)) {
		t.Fatal("currency")
	}
	h.clock.Advance(15 * time.Minute)
	if must(h.s.prepareAuto(h.ctx(), entry, target, false)) != nil || h.attempts(autoTable, entry) != 2 {
		t.Fatal("over maximum")
	}
	if r := h.realLesson(entry); r == nil || *r != target {
		t.Fatal("binding")
	}
}

func TestFreeReservationRetriesOnlyAfterDebounceAndStopsAtMaximum(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	h.registerDevice(user, "ANDROID", true)
	target := h.lesson(lessonOpt{})
	entry := h.free(user, target, entryOpt{maxAttempts: 2})
	first := must(h.s.prepareFree(h.ctx(), entry, target))
	if first == nil || must(h.s.prepareFree(h.ctx(), entry, target)) != nil {
		t.Fatal("first or debounce")
	}
	h.clock.Advance(15 * time.Minute)
	last := must(h.s.prepareFree(h.ctx(), entry, target))
	if last == nil || last.Attempt != 2 || h.status(freeTable, entry) != "GAVE_UP_NOTIFYING" {
		t.Fatal("last")
	}
	if must(h.s.isIntentCurrent(h.ctx(), first)) || !must(h.s.isIntentCurrent(h.ctx(), last)) {
		t.Fatal("currency")
	}
	h.clock.Advance(15 * time.Minute)
	if must(h.s.prepareFree(h.ctx(), entry, target)) != nil || h.attempts(freeTable, entry) != 2 {
		t.Fatal("over maximum")
	}
}

func TestNonForceDeadlineIsExactlyOneHourBeforeStart(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	target := h.lesson(lessonOpt{start: h.now().Add(time.Hour)})
	entry := h.free(user, target, entryOpt{})
	if must(h.s.prepareFree(h.ctx(), entry, target)) != nil {
		t.Fatal("reserved")
	}
	if h.status(freeTable, entry) != "EXPIRED" || !h.timestamp(freeTable, entry, "expired_at").Equal(h.now()) ||
		h.attempts(freeTable, entry) != 0 {
		t.Fatal("not expired at the deadline")
	}
}

func TestNonForceCandidateDeadlineIsTheSameInUTCAndMoscowSessions(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.now().Add(time.Hour)
	deadline := start.Add(-time.Hour)
	target := h.lesson(lessonOpt{start: start})
	entry := h.free(user, target, entryOpt{})
	for _, zone := range []string{"UTC", "Europe/Moscow"} {
		err := h.db.InTx(h.ctx(), func(ctx context.Context) error {
			if _, err := h.db.Q(ctx).Exec(ctx, `SET LOCAL TIME ZONE '`+zone+`'`); err != nil {
				return err
			}
			has := func() bool {
				found := must(h.s.st.expiredFreeCandidates(ctx, freeExpiryHorizon(h.now())))
				for _, c := range found {
					if c.EntryID == entry.EntryID {
						return true
					}
				}
				return false
			}
			// PostgreSQL timestamp(6) resolves microseconds.
			h.clock.Set(deadline.Add(-time.Microsecond))
			if has() {
				t.Fatalf("before deadline in %s", zone)
			}
			h.clock.Set(deadline)
			if !has() {
				t.Fatalf("at deadline in %s", zone)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestForceIsEligibleAfterStartButStopsAtLessonEnd(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	h.registerDevice(user, "ANDROID", true)
	start := h.now().Add(-30 * time.Minute)
	end := start.Add(time.Hour)
	target := h.lesson(lessonOpt{start: start, end: end})
	entry := h.free(user, target, entryOpt{force: true})
	in := must(h.s.prepareFree(h.ctx(), entry, target))
	if in == nil || !must(h.s.isIntentCurrent(h.ctx(), in)) {
		t.Fatal("force not eligible after start")
	}
	if err := h.s.expireFree(h.ctx(), entry); err != nil {
		t.Fatal(err)
	}
	if h.status(freeTable, entry) != "NOTIFIED" {
		t.Fatal("expired too early")
	}
	h.clock.Set(end)
	if must(h.s.isIntentCurrent(h.ctx(), in)) {
		t.Fatal("current at the end")
	}
	if err := h.s.expireFree(h.ctx(), entry); err != nil {
		t.Fatal(err)
	}
	if h.status(freeTable, entry) != "EXPIRED" || must(h.s.prepareFree(h.ctx(), entry, target)) != nil ||
		h.attempts(freeTable, entry) != 1 {
		t.Fatal("not expired at the end")
	}
}

// unresolvedCandidate is the discovery a scheduler performs: derive the lesson's key, look forecasts up by it.
func (h *harness) unresolvedCandidate(lessonID, entryID int64) candidate {
	h.t.Helper()
	l := must(sqlLessons{h.db}.Lesson(h.ctx(), lessonID))
	key := lessonMatchKey(l)
	if key == nil {
		h.t.Fatal("lesson has no key")
	}
	for _, c := range must(h.s.st.unresolvedCandidates(h.ctx(), *key)) {
		if c.EntryID == entryID {
			return c
		}
	}
	h.t.Fatalf("entry %d is no candidate of lesson %d", entryID, lessonID)
	return candidate{}
}
