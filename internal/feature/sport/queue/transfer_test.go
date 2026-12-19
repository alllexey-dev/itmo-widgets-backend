package queue

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of the Kotlin SportAutoSignTransferTest: a forecast whose lesson has no place for it moves to that lesson's
// free queue in one transaction under the owner lock, and ends bound and terminal.

// forecastEntry is an unbound auto entry of user whose forecast is the lesson starting at start (room 10, building
// 980001), its prototype one prediction period earlier.
func (h *harness) forecastEntry(user uuid.UUID, start time.Time, o entryOpt) candidate {
	h.t.Helper()
	return h.auto(user, h.lesson(lessonOpt{start: start.Add(-predictionPeriod)}), o)
}

func (h *harness) assertAuto(c candidate, status wire.QueueEntryStatus, real *int64) {
	h.t.Helper()
	if got := h.status(autoTable, c); got != string(status) {
		h.t.Fatalf("auto %d: status %s, want %s", c.EntryID, got, status)
	}
	got := h.realLesson(c)
	if (got == nil) != (real == nil) || (got != nil && *got != *real) {
		h.t.Fatalf("auto %d: real lesson %v, want %v", c.EntryID, got, real)
	}
}

// freeOf is the one active free candidate of user for lessonID.
func (h *harness) freeOf(user uuid.UUID, lessonID int64) (candidate, bool) {
	h.t.Helper()
	var out []candidate
	for _, c := range must(h.s.st.freeCandidates(h.ctx(), []int64{lessonID}))[lessonID] {
		if c.UserID == user {
			out = append(out, c)
		}
	}
	if len(out) > 1 {
		h.t.Fatalf("%d free candidates of one user", len(out))
	}
	if len(out) == 0 {
		return candidate{}, false
	}
	return out[0], true
}

func (h *harness) transfer(c candidate, lessonID int64) (transferResult, bool) {
	h.t.Helper()
	result, ok, err := h.s.transferEntry(h.ctx(), c, lessonID)
	if err != nil {
		h.t.Fatalf("transfer: %v", err)
	}
	return result, ok
}

func TestTransferAtomicallyCreatesFreeAndTerminallyBindsAuto(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	entry := h.forecastEntry(user, start, entryOpt{})

	if r, ok := h.transfer(entry, target); !ok || r != transferCreated {
		t.Fatalf("result %v %v", r, ok)
	}
	h.assertAuto(entry, wire.QueueEntryStatusExpired, &target)
	if at := h.timestamp(autoTable, entry, "expired_at"); at == nil || !at.Equal(h.now()) {
		t.Fatalf("expired_at %v", at)
	}
	free, ok := h.freeOf(user, target)
	if !ok || h.findFree(free.EntryID).ForceSign {
		t.Fatal("no non-force free entry")
	}
	if _, ok := h.transfer(entry, target); ok {
		t.Fatal("replayed transfer was not obsolete")
	}
	if n := h.countEntries(freeTable, user, false); n != 1 {
		t.Fatalf("%d free entries", n)
	}
	if len(h.push.all()) != 0 || len(h.events.all()) != 0 {
		t.Fatal("a transfer sent something")
	}
}

func TestTransferReusesActiveFreeWithoutResettingForceOrAttempts(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	existing := h.free(user, target, entryOpt{force: true, status: wire.QueueEntryStatusNotified, attempts: 2})
	entry := h.forecastEntry(user, start, entryOpt{})

	if r, ok := h.transfer(entry, target); !ok || r != transferExisting {
		t.Fatalf("result %v %v", r, ok)
	}
	h.assertAuto(entry, wire.QueueEntryStatusExpired, &target)
	if n := h.countEntries(freeTable, user, false); n != 1 {
		t.Fatalf("%d free entries", n)
	}
	free, ok := h.freeOf(user, target)
	if !ok || free.EntryID != existing.EntryID {
		t.Fatalf("free %v", free)
	}
	if e := h.findFree(existing.EntryID); !e.ForceSign || e.Attempts != 2 {
		t.Fatalf("existing changed: %+v", e)
	}
}

func TestTransferSatisfiesAutoWhenFreeIsAlreadySatisfied(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	existing := h.free(user, target, entryOpt{status: wire.QueueEntryStatusSatisfied})
	entry := h.forecastEntry(user, start, entryOpt{})

	if r, ok := h.transfer(entry, target); !ok || r != transferAlreadySatisfied {
		t.Fatalf("result %v %v", r, ok)
	}
	h.assertAuto(entry, wire.QueueEntryStatusSatisfied, &target)
	if at := h.timestamp(autoTable, entry, "satisfied_at"); at == nil || !at.Equal(h.now()) {
		t.Fatalf("satisfied_at %v", at)
	}
	if n := h.countEntries(freeTable, user, false); n != 1 || h.status(freeTable, existing) != "SATISFIED" {
		t.Fatalf("%d free entries", n)
	}
	if _, ok := h.transfer(entry, target); ok {
		t.Fatal("replayed transfer was not obsolete")
	}
}

func TestTransferSatisfiesAutoByExistingBookingWithoutCreatingFree(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	entry := h.forecastEntry(user, start, entryOpt{})
	if err := h.syncBookings(user, target); err != nil {
		t.Fatal(err)
	}

	if r, ok := h.transfer(entry, target); !ok || r != transferAlreadySatisfied {
		t.Fatalf("result %v %v", r, ok)
	}
	h.assertAuto(entry, wire.QueueEntryStatusSatisfied, &target)
	if n := h.countEntries(freeTable, user, false); n != 0 {
		t.Fatalf("%d free entries", n)
	}
}

func TestTransferOfAnEndedLessonCommitsTheExpiry(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.now().Add(time.Hour)
	end := start.Add(time.Hour)
	target := h.lesson(lessonOpt{start: start, end: end})
	entry := h.auto(user, h.lesson(lessonOpt{start: start.Add(-predictionPeriod), end: end.Add(-predictionPeriod)}), entryOpt{})
	h.clock.Set(end)

	if r, ok := h.transfer(entry, target); !ok || r != transferLessonEnded {
		t.Fatalf("result %v %v", r, ok)
	}
	h.assertAuto(entry, wire.QueueEntryStatusExpired, &target)
	if at := h.timestamp(autoTable, entry, "expired_at"); at == nil || !at.Equal(h.now()) {
		t.Fatalf("expired_at %v", at)
	}
	if n := h.countEntries(freeTable, user, false); n != 0 {
		t.Fatalf("%d free entries", n)
	}
	if _, ok := h.transfer(entry, target); ok {
		t.Fatal("replayed transfer was not obsolete")
	}
}

func TestReplayedTransferNeverRecreatesAManuallyCancelledFree(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	entry := h.forecastEntry(user, start, entryOpt{})
	if r, ok := h.transfer(entry, target); !ok || r != transferCreated {
		t.Fatalf("result %v %v", r, ok)
	}
	free, _ := h.freeOf(user, target)
	if err := h.s.cancelFree(h.ctx(), user, free.EntryID); err != nil {
		t.Fatal(err)
	}

	if _, ok := h.transfer(entry, target); ok {
		t.Fatal("replayed transfer was not obsolete")
	}
	if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{target: 0}); err != nil {
		t.Fatal(err)
	}
	h.assertAuto(entry, wire.QueueEntryStatusExpired, &target)
	if h.countEntries(freeTable, user, false) != 1 || h.countEntries(freeTable, user, true) != 0 || !h.cancelled(freeTable, free) {
		t.Fatal("free entry recreated")
	}
}

func TestCancelledTerminalAndBoundForecastsDoNotTransfer(t *testing.T) {
	h := newHarness(t)
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	otherTarget := h.lesson(lessonOpt{start: start})
	cancelledOwner := h.owner()
	cancelled := h.forecastEntry(cancelledOwner, start, entryOpt{})
	if err := h.s.cancelAuto(h.ctx(), cancelledOwner, cancelled.EntryID); err != nil {
		t.Fatal(err)
	}
	expiredOwner := h.owner()
	expired := h.forecastEntry(expiredOwner, start, entryOpt{status: wire.QueueEntryStatusExpired})
	boundOwner := h.owner()
	bound := h.forecastEntry(boundOwner, start, entryOpt{status: wire.QueueEntryStatusNotified, real: &otherTarget})

	for _, c := range []candidate{cancelled, expired, bound} {
		if _, ok := h.transfer(c, target); ok {
			t.Fatalf("entry %d transferred", c.EntryID)
		}
	}
	if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{target: 0}); err != nil {
		t.Fatal(err)
	}
	for _, u := range []uuid.UUID{cancelledOwner, expiredOwner, boundOwner} {
		if n := h.countEntries(freeTable, u, false); n != 0 {
			t.Fatalf("%d free entries", n)
		}
	}
	h.assertAuto(bound, wire.QueueEntryStatusNotified, &otherTarget)
}

func TestTransferRechecksTheVenueUnderTheOwnerLock(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(h *harness, target int64)
	}{
		{"room", func(h *harness, target int64) {
			h.exec(`UPDATE sport_lessons SET room_id = 11 WHERE id = $1`, target)
		}},
		{"building", func(h *harness, target int64) {
			h.lesson(lessonOpt{buildingID: 980002})
			h.exec(`UPDATE sport_lessons SET building_id = 980002 WHERE id = $1`, target)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			user := h.owner()
			start := h.now().Add(3 * time.Hour)
			target := h.lesson(lessonOpt{start: start})
			entry := h.forecastEntry(user, start, entryOpt{})
			c := h.unresolvedCandidate(target, entry.EntryID)
			tc.change(h, target)

			if _, ok := h.transfer(c, target); ok {
				t.Fatal("transferred to a changed lesson")
			}
			h.assertAuto(entry, wire.QueueEntryStatusWaiting, nil)
			if n := h.countEntries(freeTable, user, false); n != 0 {
				t.Fatalf("%d free entries", n)
			}
		})
	}
}

func TestTransferToALessonTheCatalogNoLongerHoldsIsObsolete(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	entry := h.forecastEntry(user, h.now().Add(3*time.Hour), entryOpt{})
	if _, ok := h.transfer(entry, 990999); ok {
		t.Fatal("transferred to a missing lesson")
	}
	h.assertAuto(entry, wire.QueueEntryStatusWaiting, nil)
}

// The catalog half of the Kotlin test (applySnapshot committing the lesson and its update log) belongs to the
// catalog; here the lesson already exists and only the reconciliation is checked.
func TestFailedZeroCapacityTransferRollsBackOneOwnerAndRetriesNextTick(t *testing.T) {
	h := newHarness(t)
	start := h.now().Add(3 * time.Hour)
	prototype := h.lesson(lessonOpt{start: start.Add(-predictionPeriod)})
	target := h.lesson(lessonOpt{start: start})
	failingUser := h.owner()
	successfulUser := h.owner()
	failed := h.auto(failingUser, prototype, entryOpt{})
	succeeded := h.auto(successfulUser, prototype, entryOpt{})

	// A synthetic test-only CHECK fails a real insert in exactly one owner's transaction.
	constraint := "test_free_rejection_" + strings.ReplaceAll(failingUser.String(), "-", "")
	h.exec(`ALTER TABLE sport_free_sign_entries ADD CONSTRAINT ` + constraint +
		` CHECK (user_id <> '` + failingUser.String() + `'::uuid) NOT VALID`)
	drop := func() { h.exec(`ALTER TABLE sport_free_sign_entries DROP CONSTRAINT IF EXISTS ` + constraint) }
	t.Cleanup(drop)

	if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{target: 0}); err != nil {
		t.Fatal(err)
	}
	h.assertAuto(failed, wire.QueueEntryStatusWaiting, nil)
	h.assertAuto(succeeded, wire.QueueEntryStatusExpired, &target)
	if h.countEntries(freeTable, failingUser, false) != 0 || h.countEntries(freeTable, successfulUser, false) != 1 {
		t.Fatal("free entries after the failed tick")
	}

	drop()
	if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{target: 0}); err != nil {
		t.Fatal(err)
	}
	h.assertAuto(failed, wire.QueueEntryStatusExpired, &target)
	if h.countEntries(freeTable, failingUser, false) != 1 || h.countEntries(freeTable, successfulUser, false) != 1 {
		t.Fatal("free entries after the retry")
	}
	if len(h.push.all()) != 0 {
		t.Fatal("a transfer sent a push")
	}
}

func TestTransferReplacesACompletedUnsatisfiedFree(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	old := h.free(user, target, entryOpt{status: wire.QueueEntryStatusGaveUpNotifying, attempts: 10})
	entry := h.forecastEntry(user, start, entryOpt{})

	if r, ok := h.transfer(entry, target); !ok || r != transferCreated {
		t.Fatalf("result %v %v", r, ok)
	}
	h.assertAuto(entry, wire.QueueEntryStatusExpired, &target)
	if !h.cancelled(freeTable, old) || h.countEntries(freeTable, user, false) != 2 || h.countEntries(freeTable, user, true) != 1 {
		t.Fatal("old free entry not replaced")
	}
	if _, ok := h.freeOf(user, target); !ok {
		t.Fatal("no active free entry")
	}
}
