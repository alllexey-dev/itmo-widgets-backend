package queue

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/leader"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of the Kotlin SportAutoSignNotificationServiceTest and SportFreeSignNotificationServiceTest. Kotlin mocked
// the transitions and the delivery; here the passes run against the PostgreSQL harness, and what the mocks verified
// is read back from the entries, the free queue and the pushes. Then the multi-node requirements of the passes: the
// lease is checked before every action in the world and fenced inside every reservation.

// notifyUser is an owner with a device, so a reservation has an executor.
func (h *harness) notifyUser() uuid.UUID {
	user := h.owner()
	h.registerDevice(user, "ANDROID", true)
	return user
}

// forecasts are n unbound forecasts of the lesson starting at start, each of its own owner with a device, in FIFO
// order.
func (h *harness) forecasts(n int, start time.Time) []candidate {
	out := make([]candidate, n)
	for i := range out {
		out[i] = h.forecastEntry(h.notifyUser(), start, entryOpt{})
	}
	return out
}

func (h *harness) pushedEntries() []string {
	var out []string
	for _, p := range h.push.all() {
		out = append(out, p.Extra[attemptKeyData])
	}
	return out
}

func autoAttemptKey(c candidate, attempt int) string {
	return attemptKey{Kind: kindAuto, EntryID: c.EntryID, Attempt: attempt}.wire()
}

func freeAttemptKey(c candidate, attempt int) string {
	return attemptKey{Kind: kindFree, EntryID: c.EntryID, Attempt: attempt}.wire()
}

func (h *harness) assertPushed(want ...string) {
	h.t.Helper()
	got := h.pushedEntries()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		h.t.Fatalf("pushed %v, want %v", got, want)
	}
}

func placesAvailable(n int) ports.MyItmoSportSignLimit {
	return ports.MyItmoSportSignLimit{Limit: 20, Available: n}
}

func TestInitialNotificationDeliversTheCommittedReservation(t *testing.T) {
	h := newHarness(t)
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	c := h.forecasts(1, start)[0]

	if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{target: 2}); err != nil {
		t.Fatal(err)
	}
	h.assertPushed(autoAttemptKey(c, 1))
	h.assertAuto(c, wire.QueueEntryStatusNotified, &target)
	if n := h.countEntries(freeTable, c.UserID, false); n != 0 {
		t.Fatal("transferred")
	}
}

func TestInitialPassDoesNothingWithoutAMatchingForecast(t *testing.T) {
	h := newHarness(t)
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	other := h.forecastEntry(h.notifyUser(), start, entryOpt{})
	h.exec(`UPDATE sport_lessons SET room_id = 11 WHERE id = $1`, target)

	if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{target: 2}); err != nil {
		t.Fatal(err)
	}
	h.assertPushed()
	h.assertAuto(other, wire.QueueEntryStatusWaiting, nil)
	if n := h.count(`SELECT count(*) FROM sport_free_sign_entries`); n != 0 {
		t.Fatalf("%d free entries", n)
	}
}

func TestAStaleInitialCandidateDoesNotSpendCapacity(t *testing.T) {
	h := newHarness(t)
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	// Without a device or an agent the transition rejects the candidate: it is stale for this pass.
	stale := h.forecastEntry(h.owner(), start, entryOpt{})
	current := h.forecastEntry(h.notifyUser(), start, entryOpt{})

	if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{target: 2}); err != nil {
		t.Fatal(err)
	}
	h.assertPushed(autoAttemptKey(current, 1))
	h.assertAuto(stale, wire.QueueEntryStatusWaiting, nil)
	if h.countEntries(freeTable, stale.UserID, false) != 0 || h.countEntries(freeTable, current.UserID, false) != 0 {
		t.Fatal("transferred")
	}
}

func TestInitialPassPreservesFIFOAndKeepsOnePlaceReserved(t *testing.T) {
	h := newHarness(t)
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	cs := h.forecasts(4, start)

	if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{target: 3}); err != nil {
		t.Fatal(err)
	}
	h.assertPushed(autoAttemptKey(cs[0], 1), autoAttemptKey(cs[1], 1))
	for _, c := range cs[:2] {
		h.assertAuto(c, wire.QueueEntryStatusNotified, &target)
	}
	for _, c := range cs[2:] {
		h.assertAuto(c, wire.QueueEntryStatusExpired, &target)
		if h.attempts(autoTable, c) != 0 {
			t.Fatal("a transferred entry was reserved")
		}
		if _, ok := h.freeOf(c.UserID, target); !ok {
			t.Fatal("not transferred")
		}
	}
}

func TestInitialPassTransfersWhenOnlyTheReservedPlaceRemains(t *testing.T) {
	h := newHarness(t)
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	c := h.forecasts(1, start)[0]

	if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{target: 1}); err != nil {
		t.Fatal(err)
	}
	h.assertPushed()
	h.assertAuto(c, wire.QueueEntryStatusExpired, &target)
	if _, ok := h.freeOf(c.UserID, target); !ok || h.attempts(autoTable, c) != 0 {
		t.Fatal("not transferred")
	}
}

func TestZeroAndNegativeCapacitiesTransferInsteadOfSending(t *testing.T) {
	for _, capacity := range []int64{0, -1, math.MinInt64} {
		h := newHarness(t)
		start := h.now().Add(3 * time.Hour)
		target := h.lesson(lessonOpt{start: start})
		c := h.forecasts(1, start)[0]

		if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{target: capacity}); err != nil {
			t.Fatal(err)
		}
		h.assertPushed()
		h.assertAuto(c, wire.QueueEntryStatusExpired, &target)
		if _, ok := h.freeOf(c.UserID, target); !ok {
			t.Fatalf("capacity %d: not transferred", capacity)
		}
	}
}

func TestASendFailureDoesNotReleaseACommittedInitialReservation(t *testing.T) {
	h := newHarness(t)
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	cs := h.forecasts(2, start)
	h.push.err = errors.New("synthetic transport failure")

	if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{target: 2}); err != nil {
		t.Fatal(err)
	}
	h.assertPushed(autoAttemptKey(cs[0], 1))
	h.assertAuto(cs[0], wire.QueueEntryStatusNotified, &target)
	if h.attempts(autoTable, cs[0]) != 1 {
		t.Fatal("reservation released")
	}
	h.assertAuto(cs[1], wire.QueueEntryStatusExpired, &target)
	if h.attempts(autoTable, cs[1]) != 0 {
		t.Fatal("second candidate reserved")
	}
}

func TestALessonWhoseVenueCannotProveAnIdentityNeverReachesTheQueue(t *testing.T) {
	h := newHarness(t)
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	c := h.forecasts(1, start)[0]
	h.lesson(lessonOpt{buildingID: 7})
	h.exec(`UPDATE sport_lessons SET building_id = 7, room_id = 0 WHERE id = $1`, target)
	if lessonMatchKey(must(sqlLessons{h.db}.Lesson(h.ctx(), target))) != nil {
		t.Fatal("the online lesson has a match key")
	}

	if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{target: 2}); err != nil {
		t.Fatal(err)
	}
	h.assertPushed()
	h.assertAuto(c, wire.QueueEntryStatusWaiting, nil)
	if h.countEntries(freeTable, c.UserID, false) != 0 {
		t.Fatal("transferred")
	}
}

func TestACapacityForALessonTheCatalogNoLongerHoldsIsSkipped(t *testing.T) {
	h := newHarness(t)
	if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{990999: 2}); err != nil {
		t.Fatal(err)
	}
	h.assertPushed()
}

// boundEntries are n auto entries bound to target after one earlier attempt, each of its own owner with a device.
func (h *harness) boundEntries(n int, target int64) []candidate {
	start := must(sqlLessons{h.db}.Lesson(h.ctx(), target)).Start
	out := make([]candidate, n)
	for i := range out {
		out[i] = h.forecastEntry(h.notifyUser(), start, entryOpt{status: wire.QueueEntryStatusNotified, real: &target, attempts: 1})
	}
	return out
}

func TestRetrySkipsGuardedCandidatesAndDeliversReadyOnesInCapacityOrder(t *testing.T) {
	h := newHarness(t)
	target := h.lesson(lessonOpt{})
	cs := h.boundEntries(5, target)
	// The first two were notified a moment ago: the debounce guards them.
	for _, c := range cs[:2] {
		h.exec(`UPDATE sport_auto_sign_entries SET last_notified_at = $2 WHERE id = $1`, c.EntryID, h.now())
	}

	if err := h.s.notifyAuto(h.ctx(), map[int64]ports.MyItmoSportSignLimit{target: placesAvailable(2)}); err != nil {
		t.Fatal(err)
	}
	h.assertPushed(autoAttemptKey(cs[2], 2), autoAttemptKey(cs[3], 2))
	for i, c := range cs {
		want := 1
		if i == 2 || i == 3 {
			want = 2
		}
		if h.attempts(autoTable, c) != want {
			t.Fatalf("entry %d: attempts %d", i, h.attempts(autoTable, c))
		}
	}
	if h.count(`SELECT count(*) FROM sport_free_sign_entries`) != 0 {
		t.Fatal("transferred")
	}
}

func TestRetryDoesNothingWithoutABoundCandidate(t *testing.T) {
	h := newHarness(t)
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	unbound := h.forecasts(1, start)[0]

	if err := h.s.notifyAuto(h.ctx(), map[int64]ports.MyItmoSportSignLimit{target: placesAvailable(2)}); err != nil {
		t.Fatal(err)
	}
	h.assertPushed()
	h.assertAuto(unbound, wire.QueueEntryStatusWaiting, nil)
}

func TestRetryDoesNotDeliverACandidateTheFreshCheckRejects(t *testing.T) {
	h := newHarness(t)
	target := h.lesson(lessonOpt{})
	c := h.boundEntries(1, target)[0]
	found := must(h.s.st.boundCandidates(h.ctx(), []int64{target}))[target]
	if len(found) != 1 {
		t.Fatalf("candidates %v", found)
	}
	// Booked after discovery: the transition sees it under the owner lock.
	h.book(c.UserID, target)

	if err := h.s.notifyAuto(h.ctx(), map[int64]ports.MyItmoSportSignLimit{target: placesAvailable(2)}); err != nil {
		t.Fatal(err)
	}
	h.assertPushed()
	h.assertAuto(c, wire.QueueEntryStatusSatisfied, &target)
	if h.attempts(autoTable, c) != 1 {
		t.Fatal("reserved")
	}
}

func TestRetryIgnoresLessonsWithoutAvailablePlaces(t *testing.T) {
	h := newHarness(t)
	target := h.lesson(lessonOpt{})
	c := h.boundEntries(1, target)[0]
	for _, n := range []int{0, -1} {
		if err := h.s.notifyAuto(h.ctx(), map[int64]ports.MyItmoSportSignLimit{target: placesAvailable(n)}); err != nil {
			t.Fatal(err)
		}
	}
	h.assertPushed()
	if h.attempts(autoTable, c) != 1 || h.lease.fences.Load() != 0 {
		t.Fatal("reserved")
	}
}

// freeEntries are n free entries of target, each of its own owner with a device, in FIFO order.
func (h *harness) freeEntries(n int, target int64) []candidate {
	out := make([]candidate, n)
	for i := range out {
		out[i] = h.free(h.notifyUser(), target, entryOpt{})
	}
	return out
}

func TestFreeReservationsFollowAvailablePlacesAndFIFO(t *testing.T) {
	h := newHarness(t)
	first := h.lesson(lessonOpt{})
	second := h.lesson(lessonOpt{})
	cs := h.freeEntries(3, first)
	other := h.freeEntries(1, second)[0]

	if err := h.m.Runs().NotifyFreeQueue(h.ctx(), map[int64]ports.MyItmoSportSignLimit{
		first: placesAvailable(2), second: placesAvailable(1),
	}); err != nil {
		t.Fatal(err)
	}
	h.assertPushed(freeAttemptKey(cs[0], 1), freeAttemptKey(cs[1], 1), freeAttemptKey(other, 1))
	if h.attempts(freeTable, cs[2]) != 0 {
		t.Fatal("reserved more attempts than places")
	}
}

func TestFailedFreeDeliveryStillConsumesAPlace(t *testing.T) {
	h := newHarness(t)
	target := h.lesson(lessonOpt{})
	cs := h.freeEntries(3, target)
	h.push.err = errors.New("synthetic transport failure")

	if err := h.s.notifyFree(h.ctx(), map[int64]ports.MyItmoSportSignLimit{target: placesAvailable(2)}); err != nil {
		t.Fatal(err)
	}
	h.assertPushed(freeAttemptKey(cs[0], 1), freeAttemptKey(cs[1], 1))
	if h.attempts(freeTable, cs[0]) != 1 || h.attempts(freeTable, cs[1]) != 1 || h.attempts(freeTable, cs[2]) != 0 {
		t.Fatal("attempts")
	}
}

func TestStaleAndFailedFreeCandidatesDoNotConsumeTheReservation(t *testing.T) {
	h := newHarness(t)
	target := h.lesson(lessonOpt{})
	stale := h.free(h.owner(), target, entryOpt{})
	failed := h.freeEntries(1, target)[0]
	ready := h.freeEntries(1, target)[0]
	// A synthetic test-only CHECK fails the attempt row of one owner's reservation, rolling it back.
	constraint := "test_attempt_rejection_" + strings.ReplaceAll(failed.UserID.String(), "-", "")
	h.exec(`ALTER TABLE sport_attempts ADD CONSTRAINT ` + constraint +
		` CHECK (user_id <> '` + failed.UserID.String() + `'::uuid) NOT VALID`)
	t.Cleanup(func() { h.exec(`ALTER TABLE sport_attempts DROP CONSTRAINT IF EXISTS ` + constraint) })

	if err := h.s.notifyFree(h.ctx(), map[int64]ports.MyItmoSportSignLimit{target: placesAvailable(1)}); err != nil {
		t.Fatal(err)
	}
	h.assertPushed(freeAttemptKey(ready, 1))
	if h.attempts(freeTable, stale) != 0 || h.attempts(freeTable, failed) != 0 || h.status(freeTable, failed) != "WAITING" {
		t.Fatal("stale or failed candidate reserved")
	}
}

func TestUnavailableLessonsDoNotNotifyFreeCandidates(t *testing.T) {
	h := newHarness(t)
	target := h.lesson(lessonOpt{})
	c := h.freeEntries(1, target)[0]
	if err := h.s.notifyFree(h.ctx(), map[int64]ports.MyItmoSportSignLimit{target: placesAvailable(0)}); err != nil {
		t.Fatal(err)
	}
	h.assertPushed()
	if h.attempts(freeTable, c) != 0 {
		t.Fatal("reserved")
	}
}

// Multi-node requirements (Go only): a pass acts in the world only while this instance holds the lease, and every
// reservation fences the lease row in its own transaction.

func TestFreePassStopsBeforeItsNextPushWhenTheLeaseIsLost(t *testing.T) {
	h := newHarness(t)
	first := h.lesson(lessonOpt{})
	second := h.lesson(lessonOpt{})
	a := h.freeEntries(1, first)[0]
	b := h.freeEntries(1, second)[0]
	h.onPush(func(context.Context) { h.lease.held = false })

	err := h.m.Runs().NotifyFreeQueue(h.ctx(), map[int64]ports.MyItmoSportSignLimit{first: placesAvailable(1), second: placesAvailable(1)})
	if !errors.Is(err, errLeaseLost) {
		t.Fatalf("err %v", err)
	}
	h.assertPushed(freeAttemptKey(a, 1))
	if h.attempts(freeTable, b) != 0 || h.lease.fences.Load() != 1 {
		t.Fatal("the pass went on after losing the lease")
	}
}

func TestAutoPassesStopBeforeTheirNextPushWhenTheLeaseIsLost(t *testing.T) {
	t.Run("reconcile", func(t *testing.T) {
		h := newHarness(t)
		start := h.now().Add(3 * time.Hour)
		target := h.lesson(lessonOpt{start: start})
		cs := h.forecasts(3, start)
		h.onPush(func(context.Context) { h.lease.held = false })

		err := h.m.Runs().ReconcileForecasts(h.ctx(), map[int64]int64{target: 4})
		if !errors.Is(err, errLeaseLost) {
			t.Fatalf("err %v", err)
		}
		h.assertPushed(autoAttemptKey(cs[0], 1))
		for _, c := range cs[1:] {
			h.assertAuto(c, wire.QueueEntryStatusWaiting, nil)
		}
	})
	t.Run("retry", func(t *testing.T) {
		h := newHarness(t)
		target := h.lesson(lessonOpt{})
		cs := h.boundEntries(2, target)
		h.onPush(func(context.Context) { h.lease.held = false })

		err := h.m.Runs().NotifyAutoQueue(h.ctx(), map[int64]ports.MyItmoSportSignLimit{target: placesAvailable(2)})
		if !errors.Is(err, errLeaseLost) {
			t.Fatalf("err %v", err)
		}
		h.assertPushed(autoAttemptKey(cs[0], 2))
		if h.attempts(autoTable, cs[1]) != 1 {
			t.Fatal("the pass went on after losing the lease")
		}
	})
}

func TestPassStopsBeforeItsNextAgentEventWhenTheLeaseIsLost(t *testing.T) {
	h := newHarness(t)
	first := h.lesson(lessonOpt{})
	second := h.lesson(lessonOpt{})
	a := h.free(h.owner(), first, entryOpt{})
	b := h.free(h.owner(), second, entryOpt{})
	h.agents.set(a.UserID, true)
	h.agents.set(b.UserID, true)
	h.s.events = &hookEvents{inner: h.events, after: func() { h.lease.held = false }}

	err := h.m.Runs().NotifyFreeQueue(h.ctx(), map[int64]ports.MyItmoSportSignLimit{first: placesAvailable(1), second: placesAvailable(1)})
	if !errors.Is(err, errLeaseLost) {
		t.Fatalf("err %v", err)
	}
	events := h.events.all()
	if len(events) != 1 || events[0].Key != freeAttemptKey(a, 1) || h.attempts(freeTable, b) != 0 {
		t.Fatalf("events %+v", events)
	}
	h.assertPushed()
}

func TestAPassWithoutTheLeaseReservesNothing(t *testing.T) {
	h := newHarness(t)
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	forecast := h.forecasts(1, start)[0]
	free := h.freeEntries(1, target)[0]
	h.lease.held = false

	if err := h.m.Runs().ReconcileForecasts(h.ctx(), map[int64]int64{target: 2}); !errors.Is(err, errLeaseLost) {
		t.Fatalf("reconcile: %v", err)
	}
	if err := h.m.Runs().NotifyFreeQueue(h.ctx(), map[int64]ports.MyItmoSportSignLimit{target: placesAvailable(1)}); !errors.Is(err, errLeaseLost) {
		t.Fatalf("free: %v", err)
	}
	h.assertPushed()
	h.assertAuto(forecast, wire.QueueEntryStatusWaiting, nil)
	if h.attempts(freeTable, free) != 0 || h.lease.fences.Load() != 0 {
		t.Fatal("reserved without the lease")
	}
}

func TestALeaseLostAfterTheReservationStopsItsDelivery(t *testing.T) {
	h := newHarness(t)
	f := h.deliveryFixture(kindFree, deliveryOpt{})
	in := h.reserveFixture(f, true)
	h.lease.held = false

	if err := h.s.deliver(h.ctx(), in); !errors.Is(err, errLeaseLost) {
		t.Fatalf("err %v", err)
	}
	h.assertNoPush()
	// The committed reservation stays: it is spent, as a failed send is.
	h.assertFixture(f, "NOTIFIED", 1)
}

func TestEveryReservationFencesTheLeaseInItsTransaction(t *testing.T) {
	h := newHarness(t)
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	h.forecasts(2, start)
	h.freeEntries(1, target)

	// fakeLease.Fence fails outside a transaction, so a fence outside the reservation's would fail the reservation.
	if err := h.m.Runs().ReconcileForecasts(h.ctx(), map[int64]int64{target: 3}); err != nil {
		t.Fatal(err)
	}
	if err := h.m.Runs().NotifyFreeQueue(h.ctx(), map[int64]ports.MyItmoSportSignLimit{target: placesAvailable(1)}); err != nil {
		t.Fatal(err)
	}
	if n := h.lease.fences.Load(); n != 3 || len(h.push.all()) != 3 {
		t.Fatalf("%d fences, %d pushes", n, len(h.push.all()))
	}
}

func TestAFenceErrorRollsBackTheReservationAndEndsThePass(t *testing.T) {
	for _, fenceErr := range []error{leader.ErrNotLeader, errors.New("synthetic fence read failure")} {
		t.Run(fenceErr.Error(), func(t *testing.T) {
			h := newHarness(t)
			start := h.now().Add(3 * time.Hour)
			target := h.lesson(lessonOpt{start: start})
			other := h.lesson(lessonOpt{})
			forecasts := h.forecasts(2, start)
			frees := []candidate{h.freeEntries(1, target)[0], h.freeEntries(1, other)[0]}
			h.lease.fenceErr = fenceErr

			err := h.m.Runs().ReconcileForecasts(h.ctx(), map[int64]int64{target: 3})
			if !errors.Is(err, errLeaseLost) || !errors.Is(err, fenceErr) {
				t.Fatalf("reconcile: %v", err)
			}
			if n := h.lease.fences.Load(); n != 1 {
				t.Fatalf("reconcile went on: %d fences", n)
			}
			err = h.m.Runs().NotifyFreeQueue(h.ctx(), map[int64]ports.MyItmoSportSignLimit{target: placesAvailable(1), other: placesAvailable(1)})
			if !errors.Is(err, errLeaseLost) || !errors.Is(err, fenceErr) {
				t.Fatalf("free: %v", err)
			}
			if n := h.lease.fences.Load(); n != 2 {
				t.Fatalf("free pass went on: %d fences", n)
			}

			for _, c := range forecasts {
				h.assertAuto(c, wire.QueueEntryStatusWaiting, nil)
				if h.attempts(autoTable, c) != 0 || h.entryAttemptRows(kindAuto, c.EntryID) != 0 {
					t.Fatal("auto reservation kept")
				}
			}
			for _, c := range frees {
				if h.attempts(freeTable, c) != 0 || h.status(freeTable, c) != "WAITING" || h.entryAttemptRows(kindFree, c.EntryID) != 0 {
					t.Fatal("free reservation kept")
				}
			}
			h.assertPushed()
			if len(h.events.all()) != 0 || len(h.reservedCounts()) != 0 {
				t.Fatal("a fenced-off reservation was counted or delivered")
			}
		})
	}
}
