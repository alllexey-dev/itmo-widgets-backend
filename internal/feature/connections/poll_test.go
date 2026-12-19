package connections

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of the Kotlin ClientPollServiceTest: the long-poll's timing with the real signals, here over the real event
// log on PostgreSQL. Plus what the Go port adds: a poll interrupted by shutdown or lease loss, and an event appended
// by another instance, which wakes nobody here.

type pollAnswer struct {
	slice eventsSlice
	err   error
}

func (h *harness) agentPolling() *auth.Connection {
	h.t.Helper()
	token, _ := h.connect(h.user(), wire.ClientTypeAgent, wire.ConnectionScopeSport)
	return h.resolve(token)
}

func (h *harness) pollAsync(agent *auth.Connection, after int64, wait int, itmo string) <-chan pollAnswer {
	out := make(chan pollAnswer, 1)
	go func() {
		s, err := h.m.poller.poll(h.ctx, agent, after, wait, itmo)
		out <- pollAnswer{s, err}
	}()
	return out
}

func (h *harness) waitParked(n int) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.m.poller.signals.count() != n {
		if time.Now().After(deadline) {
			h.t.Fatalf("parked %d, want %d", h.m.poller.signals.count(), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func answered(t *testing.T, ch <-chan pollAnswer) eventsSlice {
	t.Helper()
	select {
	case a := <-ch:
		must(t, a.err)
		return a.slice
	case <-time.After(5 * time.Second):
		t.Fatal("the poll did not answer")
		return eventsSlice{}
	}
}

func (h *harness) appendSport(user uuid.UUID, key string) {
	h.t.Helper()
	_, err := h.m.events.Append(h.ctx, user, sportT, key, map[string]any{}, h.clock.Now().Add(time.Hour))
	must(h.t, err)
}

func TestWaitingEventsAnswerAtOnceAndHeartbeatRecordsItmo(t *testing.T) {
	h := newHarness(t)
	agent := h.agentPolling()
	for i := range 4 {
		h.appendSport(agent.UserID, "sport-free:1:"+string(rune('a'+i)))
	}
	s, err := h.m.poller.poll(h.ctx, agent, 3, 30, "ok")
	must(t, err)
	if len(s.events) != 1 || s.events[0].Seq != 4 || s.nextCursor != 4 {
		t.Fatalf("slice %+v", s)
	}
	var polled time.Time
	var status string
	must(t, h.db.Pool().QueryRow(h.ctx, "SELECT last_poll_at, itmo_status FROM connections WHERE id = $1",
		agent.ConnectionID).Scan(&polled, &status))
	if !polled.Equal(h.clock.Now()) || status != "OK" {
		t.Fatalf("heartbeat %v %s", polled, status)
	}
}

func TestEmptyPollWaitsForAppend(t *testing.T) {
	h := newHarness(t)
	agent := h.agentPolling()
	started := time.Now()
	ch := h.pollAsync(agent, 0, 30, "none")
	h.waitParked(1)
	h.appendSport(agent.UserID, "sport-free:1:1")
	s := answered(t, ch)
	if len(s.events) != 1 || s.events[0].Seq != 1 || time.Since(started) > 10*time.Second {
		t.Fatalf("slice %+v", s)
	}
	h.waitParked(0)
}

func TestEmptyPollEndsAfterItsWait(t *testing.T) {
	h := newHarness(t)
	agent := h.agentPolling()
	started := time.Now()
	s := answered(t, h.pollAsync(agent, 0, 1, "none"))
	if len(s.events) != 0 || s.nextCursor != 0 || s.gap || time.Since(started) < 900*time.Millisecond {
		t.Fatalf("slice %+v after %v", s, time.Since(started))
	}
}

func TestOtherUserDoesNotWakeAndNextPollSupersedes(t *testing.T) {
	h := newHarness(t)
	agent := h.agentPolling()
	other := h.user()
	h.appendSport(agent.UserID, "sport-free:1:1")
	first := h.pollAsync(agent, 1, 30, "none")
	h.waitParked(1)
	h.appendSport(other, "sport-free:2:1")
	time.Sleep(100 * time.Millisecond)
	select {
	case a := <-first:
		t.Fatalf("woken by another user: %+v", a)
	default:
	}

	second := h.pollAsync(agent, 1, 30, "none")
	if s := answered(t, first); len(s.events) != 0 || s.nextCursor != 1 || s.hasMore || s.gap {
		t.Fatalf("superseded %+v", s)
	}
	h.waitParked(1)
	h.m.poller.signals.wake(agent.UserID)
	if s := answered(t, second); len(s.events) != 0 || s.nextCursor != 1 {
		t.Fatalf("woken %+v", s)
	}
}

func TestGapAnswersAtOnceAndWaitZeroNeverParks(t *testing.T) {
	h := newHarness(t)
	agent := h.agentPolling()
	s, err := h.m.poller.poll(h.ctx, agent, 9, 30, "none")
	must(t, err)
	if !s.gap || s.nextCursor != 0 {
		t.Fatalf("gap %+v", s)
	}
	s, err = h.m.poller.poll(h.ctx, agent, 0, 0, "none")
	must(t, err)
	if len(s.events) != 0 || h.m.poller.signals.count() != 0 {
		t.Fatalf("wait 0 %+v", s)
	}
}

func TestBadPollParameters(t *testing.T) {
	h := newHarness(t)
	agent := h.agentPolling()
	_, err := h.m.poller.poll(h.ctx, agent, -1, 0, "none")
	wantCode(t, err, apierr.InvalidRequestData)
	_, err = h.m.poller.poll(h.ctx, agent, 0, 0, "yes")
	wantCode(t, err, apierr.InvalidRequestData)
}

func TestInterruptedPollAnswersEmptyAtOnce(t *testing.T) {
	h := newHarness(t)
	stop := make(chan struct{})
	h.m.poller.interrupts = func() <-chan struct{} { return stop }
	agent := h.agentPolling()
	ch := h.pollAsync(agent, 0, 30, "none")
	h.waitParked(1)
	close(stop)
	if s := answered(t, ch); len(s.events) != 0 || s.nextCursor != 0 {
		t.Fatalf("interrupted %+v", s)
	}
}

func TestEventOfAnotherInstanceReachesParkedPoll(t *testing.T) {
	h := newHarness(t)
	h.m.poller.recheck = 50 * time.Millisecond
	agent := h.agentPolling()
	ch := h.pollAsync(agent, 0, 30, "none")
	h.waitParked(1)
	// Another instance appends: same rows, no signal here.
	must(t, h.db.InTx(h.ctx, func(ctx context.Context) error {
		last, err := h.m.store.lockSequence(ctx, agent.UserID)
		if err != nil {
			return err
		}
		return h.m.store.insertEvent(ctx, agent.UserID, last+1, "sport-free:9:1", sportT, []byte(`{}`), h.clock.Now(),
			h.clock.Now().Add(time.Hour))
	}))
	if s := answered(t, ch); len(s.events) != 1 || s.events[0].DedupKey != "sport-free:9:1" {
		t.Fatalf("slice %+v", s)
	}
}

func TestRemoteEventBetweenFinalReadAndFirstTick(t *testing.T) {
	h := newHarness(t)
	h.m.poller.recheck = 10 * time.Millisecond
	agent := h.agentPolling()
	// The interrupt subscription is made after the last page read, before waiting.
	// Commit through another instance at precisely this point, without a local wake.
	h.m.poller.interrupts = func() <-chan struct{} {
		must(t, h.db.InTx(h.ctx, func(ctx context.Context) error {
			last, err := h.m.store.lockSequence(ctx, agent.UserID)
			if err != nil {
				return err
			}
			return h.m.store.insertEvent(ctx, agent.UserID, last+1, "sport-free:9:1", sportT,
				[]byte(`{}`), h.clock.Now(), h.clock.Now().Add(time.Hour))
		}))
		return nil
	}
	ctx, cancel := context.WithTimeout(h.ctx, 3*time.Second)
	defer cancel()
	page, err := h.m.poller.poll(ctx, agent, 0, 30, "none")
	must(t, err)
	if len(page.events) != 1 || page.events[0].DedupKey != "sport-free:9:1" || page.nextCursor != 1 {
		t.Fatalf("slice %+v", page)
	}
}
