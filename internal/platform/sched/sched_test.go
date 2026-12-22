package sched

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	fake "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
)

// start is Monday, 2026-10-05, 12:00:00 Moscow.
var start = msk(2026, 10, 5, 12, 0, 0)

// gate is a Gate a test flips.
type gate struct{ held atomic.Bool }

func (g *gate) Held() bool { return g.held.Load() }

func heldGate() *gate {
	g := &gate{}
	g.held.Store(true)
	return g
}

// newManual is a scheduler on a fake clock at start, started by hand with jobs, stopped at the end of the test.
func newManual(t *testing.T, g Gate, jobs ...Job) (*Scheduler, *fake.Fake) {
	t.Helper()
	c := fake.At(start)
	s := New(c, g, nil)
	for _, j := range jobs {
		if err := s.Add(j); err != nil {
			t.Fatalf("Add(%s): %v", j.Name, err)
		}
	}
	s.StartManual(context.Background())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.Stop(ctx); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})
	return s, c
}

func waitIdle(t *testing.T, s *Scheduler) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.WaitIdle(ctx); err != nil {
		t.Fatalf("jobs still running: %v", err)
	}
}

func info(t *testing.T, s *Scheduler, name string) Info {
	t.Helper()
	for _, i := range s.Jobs() {
		if i.Name == name {
			return i
		}
	}
	t.Fatalf("no job %s", name)
	return Info{}
}

func trigger(t *testing.T, s *Scheduler, name string) bool {
	t.Helper()
	ok, err := s.Trigger(name)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func noop(context.Context) error { return nil }

// blocking is a job body that signals its start and returns once released or cancelled.
type blocking struct {
	started  chan struct{}
	release  chan struct{}
	runs     atomic.Int32
	canceled atomic.Int32
}

func newBlocking() *blocking {
	return &blocking{started: make(chan struct{}, 16), release: make(chan struct{})}
}

func (b *blocking) run(ctx context.Context) error {
	b.runs.Add(1)
	b.started <- struct{}{}
	select {
	case <-b.release:
		return nil
	case <-ctx.Done():
		b.canceled.Add(1)
		return ctx.Err()
	}
}

func (b *blocking) waitStarted(t *testing.T) {
	t.Helper()
	select {
	case <-b.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the job did not start")
	}
}

func TestAddValidates(t *testing.T) {
	tests := []struct {
		name string
		job  Job
		want string
	}{
		{"no name", Job{Cron: "0 0 * * * *", Run: noop}, "needs a name"},
		{"no run", Job{Name: "j", Cron: "0 0 * * * *"}, "no Run"},
		{"no schedule", Job{Name: "j", Run: noop}, "exactly one of Cron and Every"},
		{"both schedules", Job{Name: "j", Cron: "0 0 * * * *", Every: time.Minute, Run: noop}, "exactly one of Cron and Every"},
		{"a bad cron", Job{Name: "j", Cron: "0 0 * * *", Run: noop}, "5 fields"},
		{"an initial delay with a cron", Job{Name: "j", Cron: "0 0 * * * *", InitialDelay: time.Minute, Run: noop}, "Every jobs only"},
		{"a negative delay", Job{Name: "j", Every: -time.Second, Run: noop}, "negative delay"},
		{"a negative initial delay", Job{Name: "j", Every: time.Second, InitialDelay: -time.Second, Run: noop}, "negative delay"},
		{"an unknown scope", Job{Name: "j", Every: time.Second, Scope: Scope(7), Run: noop}, "unknown scope"},
		{"defer a delay", Job{Name: "j", Every: time.Second, Group: "g", WaitForGroup: true, Run: noop}, "WaitForGroup"},
		{"defer without group", Job{Name: "j", Cron: "0 0 * * * *", WaitForGroup: true, Run: noop}, "WaitForGroup"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := New(fake.At(start), nil, nil).Add(tt.job)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Add = %v, want an error mentioning %q", err, tt.want)
			}
		})
	}

	s := New(fake.At(start), nil, nil)
	if err := s.Add(Job{Name: "j", Every: time.Second, Run: noop}); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Job{Name: "j", Cron: "0 0 * * * *", Run: noop}); err == nil || !strings.Contains(err.Error(), "added twice") {
		t.Fatalf("a duplicate name: %v", err)
	}
	s.StartManual(context.Background())
	defer s.Stop(context.Background())
	if err := s.Add(Job{Name: "k", Every: time.Second, Run: noop}); err == nil || !strings.Contains(err.Error(), "after Start") {
		t.Fatalf("Add after Start: %v", err)
	}
	if _, err := s.Trigger("missing"); err == nil {
		t.Fatal("Trigger of an unknown job")
	}
}

func TestJobsDescribesTheSchedule(t *testing.T) {
	s, _ := newManual(t, nil,
		Job{Name: "limits", Cron: "30 * * * * *", Group: "sport", Run: noop},
		Job{Name: "registry", Every: time.Minute, InitialDelay: time.Minute, Scope: Local, Run: noop},
		Job{Name: "flush", Every: time.Minute, Scope: Local, Run: noop},
	)
	want := []Info{
		{Name: "limits", Scope: Leader, Group: "sport", Schedule: "cron 30 * * * * *", Next: msk(2026, 10, 5, 12, 0, 30)},
		{Name: "registry", Scope: Local, Schedule: "every 1m0s after 1m0s", Next: start.Add(time.Minute)},
		{Name: "flush", Scope: Local, Schedule: "every 1m0s", Next: start},
	}
	got := s.Jobs()
	if len(got) != len(want) {
		t.Fatalf("Jobs = %+v", got)
	}
	for i := range want {
		if got[i].Name != want[i].Name || got[i].Scope != want[i].Scope || got[i].Group != want[i].Group ||
			got[i].Schedule != want[i].Schedule || !got[i].Next.Equal(want[i].Next) || got[i].Running ||
			!got[i].LastStart.IsZero() || !got[i].LastEnd.IsZero() || got[i].LastError != "" {
			t.Fatalf("Jobs[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	if Leader.String() != "leader" || Local.String() != "local" {
		t.Fatal("Scope.String")
	}
}

func TestCronJobFiresOnScheduleWithoutCatchUp(t *testing.T) {
	var runs atomic.Int32
	s, c := newManual(t, nil, Job{Name: "limits", Cron: "30 * * * * *", Run: func(context.Context) error {
		runs.Add(1)
		return nil
	}})

	c.Set(msk(2026, 10, 5, 12, 0, 29))
	if got := s.RunDue(); len(got) != 0 {
		t.Fatalf("fired early: %v", got)
	}
	c.Set(msk(2026, 10, 5, 12, 0, 30))
	if got := s.RunDue(); len(got) != 1 || got[0] != "limits" {
		t.Fatalf("RunDue = %v", got)
	}
	waitIdle(t, s)
	i := info(t, s, "limits")
	if !i.LastStart.Equal(msk(2026, 10, 5, 12, 0, 30)) || !i.LastEnd.Equal(i.LastStart) || !i.Next.Equal(msk(2026, 10, 5, 12, 1, 30)) {
		t.Fatalf("after a run: %+v", i)
	}

	// Five missed minutes fire once, and the next firing is planned from now.
	c.Set(msk(2026, 10, 5, 12, 6, 40))
	if got := s.RunDue(); len(got) != 1 {
		t.Fatalf("RunDue after a pause = %v", got)
	}
	if got := s.RunDue(); len(got) != 0 {
		t.Fatalf("caught up: %v", got)
	}
	waitIdle(t, s)
	if got := info(t, s, "limits").Next; !got.Equal(msk(2026, 10, 5, 12, 7, 30)) {
		t.Fatalf("Next = %s", got)
	}
	if runs.Load() != 2 {
		t.Fatalf("runs = %d, want 2", runs.Load())
	}
}

func TestNoSelfOverlap(t *testing.T) {
	b := newBlocking()
	s, c := newManual(t, nil, Job{Name: "lessons", Cron: "0 */10 * * * *", Run: b.run})

	c.Set(msk(2026, 10, 5, 12, 10, 0))
	if got := s.RunDue(); len(got) != 1 {
		t.Fatalf("RunDue = %v", got)
	}
	b.waitStarted(t)
	if !info(t, s, "lessons").Running {
		t.Fatal("not running")
	}
	if trigger(t, s, "lessons") {
		t.Fatal("Trigger overlapped a running job")
	}
	// The next firing comes while the first run goes on: it is skipped and the one after is planned.
	c.Set(msk(2026, 10, 5, 12, 20, 0))
	if got := s.RunDue(); len(got) != 0 {
		t.Fatalf("a firing overlapped: %v", got)
	}
	if got := info(t, s, "lessons").Next; !got.Equal(msk(2026, 10, 5, 12, 30, 0)) {
		t.Fatalf("Next after a skip = %s", got)
	}
	close(b.release)
	waitIdle(t, s)
	if !trigger(t, s, "lessons") {
		t.Fatal("Trigger after the run ended")
	}
	waitIdle(t, s)
	if b.runs.Load() != 2 {
		t.Fatalf("runs = %d, want 2", b.runs.Load())
	}
}

func TestCronWaitsForFastPollWithoutLosingASlotOrOverlapping(t *testing.T) {
	for _, loseLease := range []bool{false, true} {
		g := heldGate()
		poll := newBlocking()
		s, c := newManual(t, g,
			Job{Name: "lessons", Cron: "0 */10 * * * *", Group: "sport", WaitForGroup: true, Run: noop},
			Job{Name: "limits", Every: 3 * time.Second, Group: "sport", Run: poll.run},
		)
		c.Set(start.Add(10*time.Minute - time.Second))
		if got := s.RunDue(); len(got) != 1 || got[0] != "limits" {
			t.Fatalf("poll not running: %v", got)
		}
		poll.waitStarted(t)
		c.Advance(time.Second)
		if got := s.RunDue(); len(got) != 0 || trigger(t, s, "lessons") {
			t.Fatalf("catalog overlaps poll: %v", got)
		}
		c.Advance(time.Second)
		if loseLease {
			g.held.Store(false)
			s.StopLeaderJobs()
		}
		close(poll.release)
		waitIdle(t, s)
		g.held.Store(true)
		got := s.RunDue()
		if loseLease && len(got) != 0 || !loseLease && (len(got) != 1 || got[0] != "lessons") {
			t.Fatalf("lost lease %v, catalog after poll: %v", loseLease, got)
		}
		waitIdle(t, s)
		if !info(t, s, "lessons").Next.Equal(start.Add(20 * time.Minute)) {
			t.Fatal("catalog cron drifted")
		}
	}
}

// A Trigger that comes when the run has read its queue for the last time must not wait for the next firing.
func TestAKeptTriggerFiresOnceAfterTheRunItMet(t *testing.T) {
	for _, met := range []string{"verify", "maintain"} {
		for _, loseLease := range []bool{false, true} {
			work, g := newBlocking(), &gate{}
			g.held.Store(true)
			verify, maintain := work.run, noop
			if met == "maintain" {
				verify, maintain = noop, work.run
			}
			s, c := newManual(t, g,
				Job{Name: "verify", Every: 5 * time.Minute, InitialDelay: time.Minute, Group: "isu", KeepTrigger: true, Run: verify},
				Job{Name: "maintain", Cron: "0 40 4 * * *", Group: "isu", Run: maintain},
			)
			if !trigger(t, s, met) {
				t.Fatal("not started")
			}
			work.waitStarted(t)
			if trigger(t, s, "verify") || trigger(t, s, "verify") {
				t.Fatal("overlap")
			}
			c.Advance(time.Second)
			if loseLease {
				g.held.Store(false)
				s.StopLeaderJobs()
				g.held.Store(true)
			}
			close(work.release)
			waitIdle(t, s)
			got := s.RunDue()
			waitIdle(t, s)
			if loseLease && len(got) != 0 || !loseLease && (len(got) != 1 || got[0] != "verify") {
				t.Fatalf("met %s, lost lease %v: %v", met, loseLease, got)
			}
			if again := s.RunDue(); len(again) != 0 {
				t.Fatalf("met %s: fired twice: %v", met, again)
			}
		}
	}
}

func TestExclusiveGroup(t *testing.T) {
	lessons, limits, other := newBlocking(), newBlocking(), newBlocking()
	s, c := newManual(t, nil,
		Job{Name: "lessons", Cron: "0 */10 * * * *", Group: "sport-queue", Run: lessons.run},
		Job{Name: "limits", Cron: "30 * * * * *", Group: "sport-queue", Run: limits.run},
		Job{Name: "reviews", Cron: "0 0 5 * * *", Group: "reviews", Run: other.run},
	)
	close(other.release)

	c.Set(msk(2026, 10, 5, 12, 10, 0))
	if got := s.RunDue(); len(got) != 1 || got[0] != "lessons" {
		t.Fatalf("RunDue = %v", got)
	}
	lessons.waitStarted(t)

	// limits is skipped while lessons runs; a job of another group is not.
	c.Set(msk(2026, 10, 5, 12, 10, 30))
	if got := s.RunDue(); len(got) != 0 {
		t.Fatalf("a group overlapped: %v", got)
	}
	if trigger(t, s, "limits") {
		t.Fatal("Trigger overlapped a job of its group")
	}
	if !trigger(t, s, "reviews") {
		t.Fatal("a job of another group was skipped")
	}
	if got := info(t, s, "limits").Next; !got.Equal(msk(2026, 10, 5, 12, 11, 30)) {
		t.Fatalf("limits Next = %s", got)
	}

	close(lessons.release)
	waitIdle(t, s)
	c.Set(msk(2026, 10, 5, 12, 11, 30))
	if got := s.RunDue(); len(got) != 1 || got[0] != "limits" {
		t.Fatalf("RunDue after the group freed = %v", got)
	}
	limits.waitStarted(t)
	// And the other way round.
	if trigger(t, s, "lessons") {
		t.Fatal("lessons overlapped limits")
	}
	close(limits.release)
	waitIdle(t, s)
	if limits.runs.Load() != 1 || lessons.runs.Load() != 1 {
		t.Fatalf("runs: limits %d, lessons %d", limits.runs.Load(), lessons.runs.Load())
	}
}

func TestLeaderGating(t *testing.T) {
	g := &gate{}
	var leaderRuns, localRuns atomic.Int32
	s, c := newManual(t, g,
		Job{Name: "leader", Cron: "15 * * * * *", Run: func(context.Context) error { leaderRuns.Add(1); return nil }},
		Job{Name: "local", Cron: "15 * * * * *", Scope: Local, Run: func(context.Context) error { localRuns.Add(1); return nil }},
	)

	c.Set(msk(2026, 10, 5, 12, 0, 15))
	if got := s.RunDue(); len(got) != 1 || got[0] != "local" {
		t.Fatalf("RunDue without the lease = %v", got)
	}
	if trigger(t, s, "leader") {
		t.Fatal("Trigger ran a leader job without the lease")
	}
	waitIdle(t, s)
	if got := info(t, s, "leader").Next; !got.Equal(msk(2026, 10, 5, 12, 1, 15)) {
		t.Fatalf("a skipped leader job planned %s", got)
	}

	g.held.Store(true)
	c.Set(msk(2026, 10, 5, 12, 1, 15))
	if got := s.RunDue(); len(got) != 2 {
		t.Fatalf("RunDue with the lease = %v", got)
	}
	waitIdle(t, s)
	if leaderRuns.Load() != 1 || localRuns.Load() != 2 {
		t.Fatalf("runs: leader %d, local %d", leaderRuns.Load(), localRuns.Load())
	}
}

func TestNilGateIsAlwaysHeld(t *testing.T) {
	s, _ := newManual(t, nil, Job{Name: "leader", Every: time.Minute, Run: noop})
	if got := s.RunDue(); len(got) != 1 {
		t.Fatalf("RunDue = %v", got)
	}
}

func TestStopLeaderJobsCancelsRunningLeaderJobs(t *testing.T) {
	g := heldGate()
	leader, local := newBlocking(), newBlocking()
	s, _ := newManual(t, g,
		Job{Name: "leader", Every: time.Minute, Run: leader.run},
		Job{Name: "local", Every: time.Minute, Scope: Local, Run: local.run},
	)
	if got := s.RunDue(); len(got) != 2 {
		t.Fatalf("RunDue = %v", got)
	}
	leader.waitStarted(t)
	local.waitStarted(t)

	g.held.Store(false)
	s.StopLeaderJobs()
	deadline := time.After(5 * time.Second)
	for info(t, s, "leader").Running {
		select {
		case <-deadline:
			t.Fatal("the leader job was not cancelled")
		case <-time.After(time.Millisecond):
		}
	}
	if leader.canceled.Load() != 1 {
		t.Fatal("the leader job did not see its context cancelled")
	}
	if i := info(t, s, "leader"); i.LastError != context.Canceled.Error() {
		t.Fatalf("leader LastError = %q", i.LastError)
	}
	if !info(t, s, "local").Running || local.canceled.Load() != 0 {
		t.Fatal("a local job was cancelled")
	}
	close(local.release)
	waitIdle(t, s)

	// Once the lease is held again the leader job runs again.
	g.held.Store(true)
	close(leader.release)
	if !trigger(t, s, "leader") {
		t.Fatal("the leader job did not run after the lease came back")
	}
	waitIdle(t, s)
	if leader.runs.Load() != 2 {
		t.Fatalf("leader runs = %d, want 2", leader.runs.Load())
	}
}

// losingGate answers held, but the lease is lost (StopLeaderJobs) while it answers.
type losingGate struct{ s *Scheduler }

func (g *losingGate) Held() bool {
	g.s.StopLeaderJobs()
	return true
}

func TestAGateAnswerFromBeforeStopLeaderJobsDoesNotCount(t *testing.T) {
	g := &losingGate{}
	var runs atomic.Int32
	s, _ := newManual(t, g, Job{Name: "leader", Every: time.Minute, Run: func(context.Context) error { runs.Add(1); return nil }})
	g.s = s
	if got := s.RunDue(); len(got) != 0 {
		t.Fatalf("RunDue = %v", got)
	}
	if trigger(t, s, "leader") {
		t.Fatal("Trigger ran on a stale gate answer")
	}
	waitIdle(t, s)
	if runs.Load() != 0 {
		t.Fatalf("runs = %d", runs.Load())
	}
}

func TestFixedDelayCountsFromTheEnd(t *testing.T) {
	var c *fake.Fake
	b := newBlocking()
	s, c := newManual(t, nil, Job{Name: "tick", Every: time.Minute, InitialDelay: time.Minute, Run: func(ctx context.Context) error {
		c.Advance(10 * time.Second) // the run takes ten seconds
		return b.run(ctx)
	}})

	c.Set(start.Add(59 * time.Second))
	if got := s.RunDue(); len(got) != 0 {
		t.Fatalf("fired before the initial delay: %v", got)
	}
	c.Set(start.Add(time.Minute))
	if got := s.RunDue(); len(got) != 1 {
		t.Fatalf("RunDue at the initial delay = %v", got)
	}
	b.waitStarted(t)
	if i := info(t, s, "tick"); !i.Next.IsZero() || !i.Running {
		t.Fatalf("while running: %+v", i)
	}
	// A Trigger meanwhile is an overlap; nothing fires while the run goes on, however late it gets.
	if trigger(t, s, "tick") {
		t.Fatal("overlap")
	}
	c.Advance(5 * time.Minute)
	if got := s.RunDue(); len(got) != 0 {
		t.Fatalf("fired while running: %v", got)
	}
	close(b.release)
	waitIdle(t, s)

	end := start.Add(time.Minute + 10*time.Second + 5*time.Minute)
	i := info(t, s, "tick")
	if !i.LastStart.Equal(start.Add(time.Minute)) || !i.LastEnd.Equal(end) || !i.Next.Equal(end.Add(time.Minute)) {
		t.Fatalf("after the run: %+v, want the next firing a minute after %s", i, end)
	}

	// A manual run does not move the planned firing.
	if !trigger(t, s, "tick") {
		t.Fatal("Trigger")
	}
	waitIdle(t, s)
	if got := info(t, s, "tick").Next; !got.Equal(end.Add(time.Minute)) {
		t.Fatalf("Next after Trigger = %s", got)
	}
	c.Set(end.Add(time.Minute))
	if got := s.RunDue(); len(got) != 1 {
		t.Fatalf("RunDue at the delay = %v", got)
	}
	waitIdle(t, s)
}

func TestFixedDelaySkippedFiringWaitsAFullDelay(t *testing.T) {
	g := &gate{}
	s, c := newManual(t, g, Job{Name: "tick", Every: time.Minute, Run: noop})
	if got := s.RunDue(); len(got) != 0 {
		t.Fatalf("RunDue without the lease = %v", got)
	}
	if got := info(t, s, "tick").Next; !got.Equal(start.Add(time.Minute)) {
		t.Fatalf("Next = %s", got)
	}
	g.held.Store(true)
	c.Set(start.Add(time.Minute))
	if got := s.RunDue(); len(got) != 1 {
		t.Fatalf("RunDue = %v", got)
	}
	waitIdle(t, s)
}

func TestErrorsAndPanicsDoNotStopTheScheduler(t *testing.T) {
	var mode atomic.Int32 // 0 panics, 1 fails, 2 succeeds
	var others atomic.Int32
	s, c := newManual(t, nil,
		Job{Name: "flaky", Every: time.Minute, Run: func(context.Context) error {
			switch mode.Load() {
			case 0:
				panic("boom")
			case 1:
				return errors.New("upstream is down")
			}
			return nil
		}},
		Job{Name: "other", Every: time.Minute, Run: func(context.Context) error { others.Add(1); return nil }},
	)

	if got := s.RunDue(); len(got) != 2 {
		t.Fatalf("RunDue = %v", got)
	}
	waitIdle(t, s)
	i := info(t, s, "flaky")
	if !strings.HasPrefix(i.LastError, "panic: boom") || i.Running || !i.Next.Equal(start.Add(time.Minute)) {
		t.Fatalf("after a panic: %+v", i)
	}

	mode.Store(1)
	c.Advance(time.Minute)
	if got := s.RunDue(); len(got) != 2 {
		t.Fatalf("RunDue after a panic = %v", got)
	}
	waitIdle(t, s)
	if got := info(t, s, "flaky").LastError; got != "upstream is down" {
		t.Fatalf("LastError = %q", got)
	}

	mode.Store(2)
	if !trigger(t, s, "flaky") {
		t.Fatal("Trigger after an error")
	}
	waitIdle(t, s)
	if got := info(t, s, "flaky").LastError; got != "" {
		t.Fatalf("LastError after a success = %q", got)
	}
	if others.Load() != 2 {
		t.Fatalf("other runs = %d, want 2", others.Load())
	}
}

func TestStopWaitsForRunningJobs(t *testing.T) {
	c := fake.At(start)
	s := New(c, nil, nil)
	release := make(chan struct{})
	cancelled := make(chan struct{})
	if err := s.Add(Job{Name: "slow", Every: time.Minute, Scope: Local, Run: func(ctx context.Context) error {
		<-ctx.Done()
		close(cancelled)
		<-release // finishing up after the cancel
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	s.StartManual(context.Background())
	if got := s.RunDue(); len(got) != 1 {
		t.Fatalf("RunDue = %v", got)
	}

	stopped := make(chan error, 1)
	go func() { stopped <- s.Stop(context.Background()) }()
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not cancel the job")
	}
	select {
	case err := <-stopped:
		t.Fatalf("Stop returned before the job did: %v", err)
	default:
	}
	// Nothing fires once stopping.
	c.Advance(time.Hour)
	if got := s.RunDue(); len(got) != 0 {
		t.Fatalf("RunDue after Stop = %v", got)
	}
	if trigger(t, s, "slow") {
		t.Fatal("Trigger after Stop")
	}
	close(release)
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatalf("Stop = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return")
	}
	if info(t, s, "slow").Running {
		t.Fatal("still running after Stop")
	}
}

func TestStopGivesUpWhenItsContextEnds(t *testing.T) {
	s := New(fake.At(start), nil, nil)
	release := make(chan struct{})
	if err := s.Add(Job{Name: "stuck", Every: time.Minute, Run: func(context.Context) error {
		<-release // ignores its context
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	s.StartManual(context.Background())
	s.RunDue()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Stop(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Stop = %v, want context.Canceled", err)
	}
	close(release)
	waitIdle(t, s)
}

func TestStopBeforeStart(t *testing.T) {
	s := New(fake.At(start), nil, nil)
	if err := s.Add(Job{Name: "j", Every: time.Minute, Run: noop}); err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Job{Name: "k", Every: time.Minute, Run: noop}); err == nil {
		t.Fatal("Add after Stop")
	}
	s.StartManual(context.Background())
	if got := s.RunDue(); len(got) != 0 {
		t.Fatalf("RunDue after Stop = %v", got)
	}
}

func TestStartContextCancelsJobs(t *testing.T) {
	b := newBlocking()
	s := New(fake.At(start), nil, nil)
	if err := s.Add(Job{Name: "j", Every: time.Minute, Run: b.run}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.StartManual(ctx)
	s.RunDue()
	b.waitStarted(t)
	cancel()
	waitIdle(t, s)
	if b.canceled.Load() != 1 {
		t.Fatal("the job did not see the cancel")
	}
	if got := s.RunDue(); len(got) != 0 {
		t.Fatalf("RunDue after the context ended = %v", got)
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// TestTimerLoop runs the production loop on the wall clock with a short delay.
func TestTimerLoop(t *testing.T) {
	ran := make(chan struct{}, 16)
	s := New(clock.System{}, nil, nil)
	if err := s.Add(Job{Name: "fast", Every: 5 * time.Millisecond, Run: func(context.Context) error {
		ran <- struct{}{}
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	s.Start(context.Background())
	for i := range 3 {
		select {
		case <-ran:
		case <-time.After(5 * time.Second):
			t.Fatalf("run %d did not come", i+1)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatalf("Stop = %v", err)
	}
}

func TestStartTwicePanics(t *testing.T) {
	s := New(fake.At(start), nil, nil)
	s.StartManual(context.Background())
	defer s.Stop(context.Background())
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	s.StartManual(context.Background())
}
