// Package sched runs the background jobs of Backend: the Go side of every Kotlin @Scheduled method
// (docs/go-rewrite/jobs-and-integrations.md, "Background jobs" and "Go porting notes").
//
// Rules:
//
//   - A job has either a Cron schedule (a Spring six-field expression on the Europe/Moscow wall clock, see Cron) or
//     a fixed delay Every (Spring fixedDelay: the delay counts from the END of the previous run), with an optional
//     InitialDelay before the first firing of a fixed-delay job.
//   - Every job runs in its own goroutine, so a slow job does not delay the others (the single Spring scheduler
//     thread did).
//   - A job never overlaps itself: a firing while its previous run is still going is skipped, not queued. Jobs of the
//     same non-empty Group never run at the same time either: a firing while another job of the group runs is
//     skipped, unless a cron job opts into WaitForGroup. Sport lessons (J2) wait for a busy limits poll (J3)
//     because they reserve attempts on the same queues and another lesson refresh is ten minutes away.
//   - Missed firings are not caught up: after a skip, a long run or a pause the next firing is computed from the
//     current time. Every job resumes from database state.
//   - A Leader job (the zero Scope) fires only while the Gate says this process holds the leader lease
//     (docs/go-rewrite/multi-node.md, "Leader lease"); a Local job fires in every process. When the lease is lost the
//     owner of the lease calls StopLeaderJobs: the contexts of the running Leader jobs are cancelled at once, and the
//     jobs fire again on their schedule once the gate is held again. A job must check its context before every
//     action in the world.
//   - A job that returns an error or panics is logged and fires again on its schedule; the scheduler goes on.
//   - Every time comes from the injected clock: the next firing, the start and end of a run. In production a timer
//     goroutine sleeps until the next firing (Start); tests drive the scheduler by hand (StartManual, RunDue,
//     Trigger) on a fake clock and never sleep.
package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
)

// Scope says in which processes a job runs.
type Scope int

const (
	// Leader jobs run only in the process holding the leader lease. It is the zero value: a job is leader-only
	// unless it says otherwise.
	Leader Scope = iota
	// Local jobs run in every process, for work on process memory (a cache reload, the counter flush).
	Local
)

func (s Scope) String() string {
	switch s {
	case Leader:
		return "leader"
	case Local:
		return "local"
	default:
		return fmt.Sprintf("Scope(%d)", int(s))
	}
}

// Job is one background job.
type Job struct {
	// Name identifies the job in logs, in Jobs and for Trigger; unique in a scheduler.
	Name string
	// Cron is a Spring cron expression evaluated in Europe/Moscow. Exactly one of Cron and Every is set.
	Cron string
	// Every is a fixed delay counted from the end of the previous run.
	Every time.Duration
	// InitialDelay is the wait from Start to the first firing of an Every job; zero fires at Start. Not allowed
	// with Cron, as in Spring.
	InitialDelay time.Duration
	// Scope is Leader (the zero value) or Local.
	Scope Scope
	// Group, when not empty, makes the job exclusive with every other job of the same group.
	Group string
	// WaitForGroup defers one scheduled cron firing until the group frees up. No backlog on lease loss.
	WaitForGroup bool
	// KeepTrigger remembers a Trigger that met a run of this job or of its group and fires the job once when that
	// run ends: the run may already have read its queue for the last time. No backlog on lease loss.
	KeepTrigger bool
	// Run does the work. Its context is cancelled by StopLeaderJobs (Leader jobs), Stop, and the context of Start.
	Run func(ctx context.Context) error
}

// Gate tells whether this process holds the leader lease. Held is asked before every firing of a Leader job, so it
// must be cheap (an atomic read of the lease state, no database call); the scheduler holds none of its locks while
// asking, so the lease owner may call StopLeaderJobs under its own lock.
type Gate interface {
	Held() bool
}

// Info is the state of one job, for the admin view and tests. A zero time means never (or, for Next, not
// planned: an Every job while it runs, a cron expression that never matches, a scheduler not started).
type Info struct {
	Name     string
	Scope    Scope
	Group    string
	Schedule string // "cron <expression>" or "every <delay>[ after <initial delay>]"
	Next     time.Time
	// LastStart and LastEnd are the last run's; LastError is its error, empty after a success.
	LastStart time.Time
	LastEnd   time.Time
	LastError string
	Running   bool
}

// maxWait bounds a sleep of the timer goroutine, so a jump of the wall clock is noticed within it.
const maxWait = 30 * time.Second

type job struct {
	Job
	cron     Cron
	schedule string

	next      time.Time
	waiting   bool // a scheduled cron firing deferred until another job of its group finishes
	triggered bool // a Trigger kept until the run it met ends
	running   bool
	scheduled bool // the running run was a scheduled firing of an Every job: its end plans the next one
	cancel    context.CancelFunc

	lastStart, lastEnd time.Time
	lastErr            string
}

// Scheduler runs jobs. Its methods are safe for concurrent use.
type Scheduler struct {
	clock clock.Clock
	gate  Gate
	log   *slog.Logger

	mu       sync.Mutex
	jobs     []*job
	byName   map[string]*job
	started  bool
	stopped  bool
	base     context.Context
	cancel   context.CancelFunc
	epoch    uint64        // bumped by StopLeaderJobs: a gate answer read before it does not count
	active   int           // running jobs
	idle     chan struct{} // closed while active is 0
	wake     chan struct{}
	loopDone chan struct{}
}

// New is a scheduler on clock c. A nil gate is always held (a single process); a nil log discards.
func New(c clock.Clock, gate Gate, log *slog.Logger) *Scheduler {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	idle := make(chan struct{})
	close(idle)
	return &Scheduler{
		clock:  c,
		gate:   gate,
		log:    log.With("component", "sched"),
		byName: map[string]*job{},
		idle:   idle,
		wake:   make(chan struct{}, 1),
	}
}

// Add registers a job. It fails on an invalid job, a duplicate name, or after Start.
func (s *Scheduler) Add(j Job) error {
	if j.Name == "" {
		return errors.New("sched: a job needs a name")
	}
	if j.Run == nil {
		return fmt.Errorf("sched: job %s: no Run", j.Name)
	}
	if j.Scope != Leader && j.Scope != Local {
		return fmt.Errorf("sched: job %s: unknown scope %d", j.Name, int(j.Scope))
	}
	if j.Every < 0 || j.InitialDelay < 0 {
		return fmt.Errorf("sched: job %s: negative delay", j.Name)
	}
	if j.WaitForGroup && (j.Group == "" || j.Cron == "") {
		return fmt.Errorf("sched: job %s: WaitForGroup needs a grouped cron job", j.Name)
	}
	added := &job{Job: j}
	switch {
	case j.Cron != "" && j.Every != 0, j.Cron == "" && j.Every == 0:
		return fmt.Errorf("sched: job %s: exactly one of Cron and Every", j.Name)
	case j.Cron != "":
		if j.InitialDelay != 0 {
			return fmt.Errorf("sched: job %s: InitialDelay is for Every jobs only", j.Name)
		}
		c, err := ParseCron(j.Cron)
		if err != nil {
			return fmt.Errorf("sched: job %s: %w", j.Name, err)
		}
		added.cron = c
		added.schedule = "cron " + j.Cron
	default:
		added.schedule = "every " + j.Every.String()
		if j.InitialDelay != 0 {
			added.schedule += " after " + j.InitialDelay.String()
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.stopped {
		return fmt.Errorf("sched: job %s: added after Start", j.Name)
	}
	if _, dup := s.byName[j.Name]; dup {
		return fmt.Errorf("sched: job %s: added twice", j.Name)
	}
	s.jobs = append(s.jobs, added)
	s.byName[j.Name] = added
	return nil
}

// Start plans the first firing of every job and starts the timer goroutine. Cancelling ctx is Stop without the
// wait. Start may be called once.
func (s *Scheduler) Start(ctx context.Context) {
	s.start(ctx)
	go s.loop()
}

// StartManual is Start without the timer goroutine: nothing fires unless RunDue or Trigger is called. For tests.
func (s *Scheduler) StartManual(ctx context.Context) {
	s.start(ctx)
	close(s.loopDone)
}

func (s *Scheduler) start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		panic("sched: Start called twice")
	}
	s.started = true
	s.loopDone = make(chan struct{})
	s.base, s.cancel = context.WithCancel(ctx)
	if s.stopped {
		s.cancel()
		return
	}
	now := s.clock.Now()
	for _, j := range s.jobs {
		if j.Every > 0 {
			j.next = now.Add(j.InitialDelay)
		} else {
			j.next = j.cron.Next(now)
		}
	}
	s.log.Info("scheduler started", "jobs", len(s.jobs))
}

// loop sleeps until the next firing, fires what is due, and repeats until the scheduler stops.
func (s *Scheduler) loop() {
	defer close(s.loopDone)
	for {
		s.RunDue()
		timer := time.NewTimer(s.untilNext())
		select {
		case <-s.base.Done():
			timer.Stop()
			return
		case <-s.wake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// untilNext is the wait until the earliest planned firing, at most maxWait.
func (s *Scheduler) untilNext() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	wait := maxWait
	for _, j := range s.jobs {
		if !j.next.IsZero() {
			wait = min(wait, max(j.next.Sub(now), 0))
		}
	}
	return wait
}

// poke wakes the timer goroutine to plan again.
func (s *Scheduler) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// RunDue fires every job whose planned time has come by the clock, in the order they were added, and plans its
// next firing. It answers the names of the jobs it started (a due job may be skipped). The timer goroutine calls
// it; tests call it after moving a fake clock.
func (s *Scheduler) RunDue() []string {
	held, epoch := s.held()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running() {
		return nil
	}
	held = held && epoch == s.epoch
	now := s.clock.Now()
	var started []string
	for _, j := range s.jobs {
		if j.next.IsZero() || j.next.After(now) {
			continue
		}
		j.waiting, j.triggered = false, false
		ok := s.fire(j, now, held, true)
		switch {
		case j.Every == 0:
			j.next = j.cron.Next(now)
		case ok:
			j.next = time.Time{} // planned when the run ends
		default:
			j.next = now.Add(j.Every)
		}
		if ok {
			started = append(started, j.Name)
		}
	}
	return started
}

// Trigger fires the job now, outside its schedule, under the same rules: not while it runs, not while its group
// runs, a Leader job only while the gate is held. It does not move the planned firings. It reports whether the job
// started. Tests use it to run a job at once; features use it as the Kotlin kick() of a job (a run requested after
// a user action, dropped when one is going unless the job has KeepTrigger).
func (s *Scheduler) Trigger(name string) (bool, error) {
	held, epoch := s.held()
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.byName[name]
	if !ok {
		return false, fmt.Errorf("sched: no job %s", name)
	}
	if !s.running() {
		return false, nil
	}
	return s.fire(j, s.clock.Now(), held && epoch == s.epoch, false), nil
}

// held asks the gate outside the lock (a gate may take its own locks) and answers the epoch it asked in.
func (s *Scheduler) held() (bool, uint64) {
	s.mu.Lock()
	epoch := s.epoch
	s.mu.Unlock()
	return s.gate == nil || s.gate.Held(), epoch
}

// running reports whether firings are allowed. Under s.mu.
func (s *Scheduler) running() bool {
	return s.started && !s.stopped && s.base.Err() == nil
}

// fire starts a run of j unless a rule skips it. Under s.mu.
func (s *Scheduler) fire(j *job, now time.Time, held, scheduled bool) bool {
	switch {
	case j.running && !scheduled && j.KeepTrigger:
		if held || j.Scope == Local {
			j.triggered = true
		}
		return false
	case j.running:
		s.log.Info("job skipped: the previous run is still going", "job", j.Name)
		return false
	case j.Scope == Leader && !held:
		s.log.Debug("job skipped: not the leader", "job", j.Name)
		return false
	case j.Group != "":
		for _, other := range s.jobs {
			if other != j && other.Group == j.Group && other.running {
				if scheduled && j.WaitForGroup {
					j.waiting = true
					return false
				}
				if !scheduled && j.KeepTrigger {
					j.triggered = true
					return false
				}
				s.log.Info("job skipped: another job of its group runs", "job", j.Name, "group", j.Group, "running", other.Name)
				return false
			}
		}
	}

	ctx, cancel := context.WithCancel(s.base)
	j.running = true
	j.scheduled = scheduled && j.Every > 0
	j.cancel = cancel
	j.lastStart = now
	if s.active == 0 {
		s.idle = make(chan struct{})
	}
	s.active++
	go s.run(ctx, j)
	return true
}

func (s *Scheduler) run(ctx context.Context, j *job) {
	err := call(ctx, j.Run)
	cancelled := ctx.Err() != nil

	s.mu.Lock()
	j.cancel() // releases the context of the run
	j.running = false
	j.cancel = nil
	j.lastEnd = s.clock.Now()
	j.lastErr = ""
	if err != nil {
		j.lastErr = err.Error()
	}
	if j.scheduled && s.running() {
		j.next = j.lastEnd.Add(j.Every)
	}
	if s.running() {
		// Wake the scheduler rather than starting a job here. RunDue checks the gate and the group again.
		for _, other := range s.jobs {
			grouped := j.Group != "" && other.Group == j.Group
			if other.waiting && grouped || other.triggered && (other == j || grouped) {
				other.next = j.lastEnd
			}
		}
	}
	j.scheduled = false
	took := j.lastEnd.Sub(j.lastStart)
	s.active--
	if s.active == 0 {
		close(s.idle)
	}
	s.mu.Unlock()
	s.poke()

	switch {
	case err == nil:
		s.log.Debug("job done", "job", j.Name, "took", took)
	case cancelled && errors.Is(err, context.Canceled):
		s.log.Info("job stopped", "job", j.Name, "took", took)
	default:
		s.log.Error("job failed", "job", j.Name, "took", took, "err", err)
	}
}

// call runs fn and turns a panic into an error that carries the stack.
func call(ctx context.Context, fn func(context.Context) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	return fn(ctx)
}

// StopLeaderJobs cancels the context of every running Leader job, at once and without waiting for them. The owner
// of the leader lease calls it when the lease is lost. A gate answer read before the call does not start a Leader
// job after it; the jobs fire again on their schedule once the gate is held again.
func (s *Scheduler) StopLeaderJobs() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.epoch++
	for _, j := range s.jobs {
		if j.Scope == Leader {
			j.triggered = false
		}
		if j.Scope == Leader && j.waiting {
			j.waiting = false
			j.next = j.cron.Next(s.clock.Now())
		}
		if j.running && j.Scope == Leader && j.cancel != nil {
			j.cancel()
			s.log.Info("leader job cancelled: the lease is lost", "job", j.Name)
		}
	}
}

// Stop fires nothing more, cancels the context of every running job and waits for them to return until ctx is
// done; then it answers ctx.Err(). The scheduler cannot be started again.
func (s *Scheduler) Stop(ctx context.Context) error {
	s.mu.Lock()
	s.stopped = true
	if s.cancel != nil {
		s.cancel()
	}
	idle, loopDone := s.idle, s.loopDone
	s.mu.Unlock()
	if loopDone != nil {
		select {
		case <-loopDone:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	select {
	case <-idle:
		s.log.Info("scheduler stopped")
		return nil
	case <-ctx.Done():
		s.log.Warn("scheduler stopped with jobs still running", "err", ctx.Err())
		return ctx.Err()
	}
}

// WaitIdle waits until no job runs, or until ctx is done.
func (s *Scheduler) WaitIdle(ctx context.Context) error {
	s.mu.Lock()
	idle := s.idle
	s.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Jobs is the state of every job, in the order they were added.
func (s *Scheduler) Jobs() []Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	infos := make([]Info, len(s.jobs))
	for i, j := range s.jobs {
		infos[i] = Info{
			Name:      j.Name,
			Scope:     j.Scope,
			Group:     j.Group,
			Schedule:  j.schedule,
			Next:      j.next,
			LastStart: j.lastStart,
			LastEnd:   j.lastEnd,
			LastError: j.lastErr,
			Running:   j.running,
		}
	}
	return infos
}
