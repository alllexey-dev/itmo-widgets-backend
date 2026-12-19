package queue

import (
	"errors"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestBookedReportSatisfiesOnlyItsOwnAttemptAndStopsDelivery(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		other := h.deliveryFixture(kind, deliveryOpt{})
		in := h.reserveFixture(f, true)
		req := attemptReport(in, wire.SportAttemptOutcomeBooked, "")
		if _, err := h.s.report(h.ctx(), other.owner, req, androidReporter()); err == nil {
			t.Fatal("accepted a foreign report")
		}
		h.assertFixture(f, "NOTIFIED", 1)
		if !must(h.s.report(h.ctx(), f.owner, req, androidReporter())) {
			t.Fatal("report not stored")
		}
		h.assertFixture(f, "SATISFIED", 1)
		h.assertFixture(other, "WAITING", 0)
		if at := h.timestamp(kindTable(kind), f.c, "satisfied_at"); at == nil || !at.Equal(h.now()) {
			t.Fatalf("satisfaction did not use Backend time: %v", at)
		}
		h.deliverOK(in)
		h.assertNoPush()
		h.clock.Advance(16 * time.Minute)
		if must(h.reserveIn(h.ctx(), f, false)) != nil {
			t.Fatal("reserved after a booking")
		}
	})
}

func TestBookedReportAfterCancellationDoesNotUndoIt(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		in := h.reserveFixture(f, true)
		if err := h.cancelFixture(f); err != nil {
			t.Fatal(err)
		}
		must(h.s.report(h.ctx(), f.owner, attemptReport(in, wire.SportAttemptOutcomeBooked, ""), androidReporter()))
		h.assertCancelled(f)
		if h.timestamp(kindTable(kind), f.c, "satisfied_at") != nil {
			t.Fatal("changed a cancelled entry")
		}
	})
}

func TestDelayedBookingAfterRejoiningDoesNotSatisfyTheReplacement(t *testing.T) {
	h := newHarness(t)
	f := h.deliveryFixture(kindFree, deliveryOpt{})
	first := h.reserveFixture(f, true)
	if err := h.cancelFixture(f); err != nil {
		t.Fatal(err)
	}
	next := must(h.s.createFree(h.ctx(), f.owner, f.lessonID, false))
	if next.ID == f.c.EntryID {
		t.Fatal("expected a fresh entry")
	}
	must(h.s.report(h.ctx(), f.owner, attemptReport(first, wire.SportAttemptOutcomeBooked, ""), androidReporter()))
	h.assertCancelled(f)
	if h.status(freeTable, candidate{EntryID: next.ID, UserID: f.owner}) != "WAITING" {
		t.Fatal("changed the replacement entry")
	}
}

func TestDelayedBookingStillSettlesTheFinalPush(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{maxAttempts: 1})
		in := h.reserveFixture(f, true)
		h.assertFixture(f, "GAVE_UP_NOTIFYING", 1)
		h.clock.Advance(16 * time.Minute)
		must(h.s.report(h.ctx(), f.owner, attemptReport(in, wire.SportAttemptOutcomeBooked, ""), androidReporter()))
		must(h.s.report(h.ctx(), f.owner, failedReport(in), androidReporter()))
		h.assertFixture(f, "SATISFIED", 1)
	})
}

func TestPhoneReportCannotSettleAnAgentReservation(t *testing.T) {
	h := newHarness(t)
	f := h.deliveryFixture(kindFree, deliveryOpt{})
	h.agents.set(f.owner, true)
	in := h.reserveFixture(f, true)
	must(h.s.report(h.ctx(), f.owner, attemptReport(in, wire.SportAttemptOutcomeBooked, ""), androidReporter()))
	h.assertFixture(f, "NOTIFIED", 1)
}

func TestRetryUsesTheLastInstallToReplyEvenAtTheSameInstant(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		in := h.reserveFixture(f, true)
		must(h.s.report(h.ctx(), f.owner, attemptReport(in, wire.SportAttemptOutcomeFull, ""), androidReporter()))
		must(h.s.report(h.ctx(), f.owner, failedReport(in), androidReporter()))
		h.clock.Advance(time.Minute - time.Millisecond)
		if must(h.reserveIn(h.ctx(), f, false)) != nil {
			t.Fatal("retried using a superseded report")
		}
		h.clock.Advance(time.Millisecond)
		next := h.reserveFixture(f, false)
		must(h.s.report(h.ctx(), f.owner, failedReport(next), androidReporter()))
		must(h.s.report(h.ctx(), f.owner, attemptReport(next, wire.SportAttemptOutcomeFull, ""), androidReporter()))
		h.reserveFixture(f, false)
	})
}

func TestLateFailureDoesNotShortenTheInterval(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		in := h.reserveFixture(f, true)
		h.clock.Advance(2*time.Minute + time.Millisecond)
		must(h.s.report(h.ctx(), f.owner, failedReport(in), androidReporter()))
		h.clock.Advance(13*time.Minute - 2*time.Millisecond)
		if must(h.reserveIn(h.ctx(), f, false)) != nil {
			t.Fatal("used a late report to shorten the delay")
		}
		h.clock.Advance(time.Millisecond)
		h.reserveFixture(f, false)
	})
}

func TestRetryUsesTheMostRecentDeviceReportAndNeverTheDeviceClock(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome wire.SportAttemptOutcome
		reason  string
		delay   time.Duration
	}{
		{"network", wire.SportAttemptOutcomeFailed, "network", time.Minute},
		{"timeout", wire.SportAttemptOutcomeFailed, "timeout", time.Minute},
		{"server", wire.SportAttemptOutcomeFailed, "myitmo_error", time.Minute},
		{"full", wire.SportAttemptOutcomeFull, "", 0},
		{"refusal", wire.SportAttemptOutcomeRejected, "", 0},
		{"auth", wire.SportAttemptOutcomeFailed, "auth", 15 * time.Minute},
		{"opt-out", wire.SportAttemptOutcomeSkipped, "opt_out", 15 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
				f := h.deliveryFixture(kind, deliveryOpt{})
				first := h.reserveFixture(f, true)
				must(h.s.report(h.ctx(), f.owner, attemptReport(first, tc.outcome, tc.reason), androidReporter()))
				if tc.delay > 0 {
					h.clock.Advance(tc.delay - time.Millisecond)
					if must(h.reserveIn(h.ctx(), f, false)) != nil {
						t.Fatal("retried too soon")
					}
					h.clock.Advance(time.Millisecond)
				}
				second := h.reserveFixture(f, false)
				if second.Attempt != 2 {
					t.Fatal(second.Attempt)
				}
				// An older attempt's report cannot make an unanswered newer attempt eligible.
				must(h.s.report(h.ctx(), f.owner, attemptReport(first, wire.SportAttemptOutcomeFull, ""), androidReporter()))
				h.clock.Advance(2 * time.Minute)
				if must(h.reserveIn(h.ctx(), f, false)) != nil {
					t.Fatal("retried an unanswered push")
				}
			})
		})
	}
}

func TestRetryHonoursTheFloorForAnyAlertingIOSDevice(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		h.registerDevice(f.owner, "IOS", true)
		in := h.reserveFixture(f, true)
		must(h.s.report(h.ctx(), f.owner, attemptReport(in, wire.SportAttemptOutcomeFull, ""), androidReporter()))
		h.clock.Advance(5*time.Minute - time.Millisecond)
		if must(h.reserveIn(h.ctx(), f, false)) != nil {
			t.Fatal("ignored iOS in a multi-device account")
		}
		h.clock.Advance(time.Millisecond)
		h.reserveFixture(f, false)
	})
}

func TestMutedIOSDoesNotThrottleAndroid(t *testing.T) {
	h := newHarness(t)
	f := h.deliveryFixture(kindFree, deliveryOpt{})
	h.registerDevice(f.owner, "IOS", false)
	in := h.reserveFixture(f, true)
	must(h.s.report(h.ctx(), f.owner, attemptReport(in, wire.SportAttemptOutcomeRejected, ""), androidReporter()))
	h.reserveFixture(f, false)
}

func TestFiveUnansweredPushesStopOnlyAfterTheReplyWindow(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		for i := 1; i <= 5; i++ {
			if i > 1 {
				h.clock.Advance(15 * time.Minute)
			}
			h.reserveFixture(f, i == 1)
		}
		h.clock.Advance(2*time.Minute - time.Millisecond)
		if must(h.reserveIn(h.ctx(), f, false)) != nil {
			t.Fatal("reserved a sixth attempt")
		}
		h.assertFixture(f, "NOTIFIED", 5)
		h.clock.Advance(time.Millisecond)
		if must(h.reserveIn(h.ctx(), f, false)) != nil {
			t.Fatal("reserved a sixth attempt")
		}
		h.assertFixture(f, "GAVE_UP_NOTIFYING", 5)
		if h.entryAttemptRows(kind, f.c.EntryID) != 5 {
			t.Fatal("spent another attempt")
		}
	})
}

func TestAReportBreaksTheStreakButAnAgentNeedsNoReport(t *testing.T) {
	for _, agent := range []bool{false, true} {
		h := newHarness(t)
		f := h.deliveryFixture(kindFree, deliveryOpt{})
		h.agents.set(f.owner, agent)
		for i := 1; i <= 6; i++ {
			in := h.reserveFixture(f, i == 1)
			if i == 2 && !agent {
				must(h.s.report(h.ctx(), f.owner, failedReport(in), androidReporter()))
			}
			h.clock.Advance(15 * time.Minute)
		}
		h.assertFixture(f, "NOTIFIED", 6)
	}
}

func TestUnansweredPushesLeaveBothQueuesEvenWhenNoPlaceOpens(t *testing.T) {
	h := newHarness(t)
	auto := h.deliveryFixture(kindAuto, deliveryOpt{})
	free := h.deliveryFixture(kindFree, deliveryOpt{})
	replied := h.deliveryFixture(kindFree, deliveryOpt{})
	var last *intent
	for i := 1; i <= 5; i++ {
		if i > 1 {
			h.clock.Advance(15 * time.Minute)
		}
		h.reserveFixture(auto, i == 1)
		last = h.reserveFixture(free, i == 1)
		in := h.reserveFixture(replied, i == 1)
		if i == 2 {
			must(h.s.report(h.ctx(), replied.owner, failedReport(in), androidReporter()))
		}
	}
	check := h.queueJob("sport.unanswered").Run
	h.clock.Advance(2*time.Minute - time.Millisecond)
	if err := check(h.ctx()); err != nil {
		t.Fatal(err)
	}
	h.assertFixture(auto, "NOTIFIED", 5)
	h.assertFixture(free, "NOTIFIED", 5)
	h.clock.Advance(time.Millisecond)
	h.lease.fenceErr = errors.New("test lease lost")
	if err := check(h.ctx()); !errors.Is(err, errLeaseLost) {
		t.Fatalf("the sweep should fence the change: %v", err)
	}
	h.assertFixture(auto, "NOTIFIED", 5)
	h.assertFixture(free, "NOTIFIED", 5)
	h.lease.fenceErr = nil
	if err := check(h.ctx()); err != nil {
		t.Fatal(err)
	}
	h.assertFixture(auto, "GAVE_UP_NOTIFYING", 5)
	h.assertFixture(free, "GAVE_UP_NOTIFYING", 5)
	h.assertFixture(replied, "NOTIFIED", 5)
	must(h.s.report(h.ctx(), free.owner, attemptReport(last, wire.SportAttemptOutcomeBooked, ""), androidReporter()))
	h.assertFixture(free, "SATISFIED", 5)
	h.assertNoPush()
}

func TestFiftyReportedAttemptsIsTheAbsoluteLimitForNewEntries(t *testing.T) {
	h := newHarness(t)
	owner := h.owner()
	h.registerDevice(owner, "ANDROID", true)
	lesson := h.lesson(lessonOpt{})
	created := must(h.s.createFree(h.ctx(), owner, lesson, false))
	if created.MaxNotificationAttempts != 50 {
		t.Fatalf("limit %d", created.MaxNotificationAttempts)
	}
	c := candidate{EntryID: created.ID, UserID: owner}
	for i := 1; i <= 50; i++ {
		in := must(h.s.prepareFree(h.ctx(), c, lesson))
		if in == nil || in.Attempt != i {
			t.Fatalf("attempt %d: %+v", i, in)
		}
		must(h.s.report(h.ctx(), owner, attemptReport(in, wire.SportAttemptOutcomeFull, ""), androidReporter()))
		h.clock.Advance(3 * time.Second)
	}
	if h.status(freeTable, c) != "GAVE_UP_NOTIFYING" || must(h.s.prepareFree(h.ctx(), c, lesson)) != nil {
		t.Fatal("cap not enforced")
	}
}
