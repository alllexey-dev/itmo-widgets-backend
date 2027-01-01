package catalog

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

type lessonsAnswer = ports.MyItmoResult[[]*ports.MyItmoSportLesson]

func (h *harness) schedule(rows ...*ports.MyItmoSportLesson) {
	h.myItmo.schedule = func(jsonx.LocalDate, jsonx.LocalDate) (lessonsAnswer, error) {
		return lessonsAnswer{Value: rows}, nil
	}
}

func (h *harness) run(fn func(context.Context) error) {
	h.t.Helper()
	if err := fn(h.ctx()); err != nil {
		h.t.Fatalf("job: %v", err)
	}
}

// assertSafe checks that something was logged and that no line carries the upstream payload.
func (h *harness) assertSafe() {
	h.t.Helper()
	if len(h.logs.lines()) == 0 {
		h.t.Fatal("nothing logged")
	}
	if found := h.logs.containing(secret); len(found) != 0 {
		h.t.Fatalf("payload logged: %q", found)
	}
}

func TestJobSchedules(t *testing.T) {
	h := newHarness(t)
	got := map[string]sched.Job{}
	for _, j := range h.m.Jobs() {
		got[j.Name] = j
	}
	want := map[string]struct {
		cron  string
		every time.Duration
		group string
	}{
		JobDictionaries: {cron: "0 0 * * * *"},
		JobLessons:      {cron: "0 */10 * * * *", group: jobGroup},
		JobLimits:       {every: 3 * time.Second, group: jobGroup},
		JobLogRetention: {cron: "0 15 4 * * *"},
		JobStartup:      {every: startupPoll, group: jobGroup},
	}
	if len(got) != len(want) {
		t.Fatalf("jobs %v", got)
	}
	for name, w := range want {
		j, ok := got[name]
		if j.WaitForGroup != (name == JobLessons) {
			t.Fatalf("only the lesson cron should wait for a busy poll: %s", name)
		}
		if !ok || j.Cron != w.cron || j.Every != w.every || j.Group != w.group || j.Scope != sched.Leader {
			t.Fatalf("job %s: %+v", name, j)
		}
	}
}

// The window is one Moscow date even before UTC midnight; the catalog commits before the section and forecast
// passes, which run outside any transaction, and My ITMO is called outside one too.
func TestLessonsWindowAndPassOrder(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	h.schedule(apiLesson(101, h.clock.Now().Add(3*time.Hour), refs))

	h.run(h.s.refreshLessons)

	if got := h.myItmo.called(); !slices.Equal(got, []string{"sportSchedule 2026-09-09..2026-09-30"}) {
		t.Fatalf("calls %q", got)
	}
	if got := h.runs.called(); !slices.Equal(got, []string{"sections", "reconcile map[101:0]"}) {
		t.Fatalf("passes %q", got)
	}
	if h.myItmo.inTxCalls != 0 || h.runs.inTx {
		t.Fatal("an upstream call or a pass ran inside a transaction")
	}
	if h.count(`SELECT count(*) FROM sport_lessons WHERE id = 101`) != 1 || h.lease.fences != 1 {
		t.Fatal("the snapshot was not committed under the fence")
	}
}

func TestEmptyCatalogIsAValidSnapshot(t *testing.T) {
	h := newHarness(t)
	h.schedule()
	h.run(h.s.refreshLessons)
	if got := h.runs.called(); !slices.Equal(got, []string{"sections", "reconcile map[]"}) {
		t.Fatalf("passes %q", got)
	}
	if len(h.logs.lines()) != 0 {
		t.Fatalf("logs %q", h.logs.lines())
	}
}

func TestTransportFailureIsContainedAndRetried(t *testing.T) {
	h := newHarness(t)
	answers := []func() (lessonsAnswer, error){
		func() (lessonsAnswer, error) {
			return failure[[]*ports.MyItmoSportLesson](wire.MyItmoFailureKindNetwork, ports.MyItmoFailureTransport)
		},
		func() (lessonsAnswer, error) { return lessonsAnswer{Value: nil}, nil },
	}
	h.myItmo.schedule = func(jsonx.LocalDate, jsonx.LocalDate) (lessonsAnswer, error) {
		next := answers[0]
		answers = answers[1:]
		return next()
	}
	marker := h.lastLogID()

	h.run(h.s.refreshLessons)
	h.run(h.s.refreshLessons)

	got := h.logsAfter(marker)
	if len(got) != 2 || got[0].Outcome != "FAILED" || deref(got[0].Category) != "NETWORK" || got[1].Outcome != "SUCCESS" {
		t.Fatalf("logs %+v", got)
	}
	if calls := h.runs.called(); !slices.Equal(calls, []string{"sections", "reconcile map[]"}) {
		t.Fatalf("passes %q", calls)
	}
	h.assertSafe()
}

// A failed catalog write rolls back every lesson, commits a FAILED log of its own and starts no queue pass.
func TestCatalogFailureStartsNoQueuePass(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	start := h.clock.Now().Add(3 * time.Hour)
	h.apply(apiLesson(1, start, refs))
	before := h.row(1)
	marker := h.lastLogID()
	h.exec(`ALTER TABLE sport_lessons ADD CONSTRAINT test_rejected CHECK (id <> 2) NOT VALID`)
	h.schedule(apiLesson(1, start.Add(20*time.Minute), refs), apiLesson(2, start, refs))

	h.run(h.s.refreshLessons)

	if !sameLesson(h.row(1), before) || h.count(`SELECT count(*) FROM sport_lessons WHERE id = 2`) != 0 {
		t.Fatal("not rolled back")
	}
	got := h.logsAfter(marker)
	if len(got) != 1 || got[0].Outcome != "FAILED" || deref(got[0].Category) != "PERSISTENCE" || got[0].Received != 2 ||
		got[0].Added != 0 || got[0].Updated != 0 || got[0].Skipped != 0 || !got[0].At.Equal(h.clock.Now()) {
		t.Fatalf("logs %+v", got)
	}
	if len(h.runs.called()) != 0 {
		t.Fatalf("passes %q", h.runs.called())
	}
}

func TestRefreshFailureCategories(t *testing.T) {
	for _, c := range []struct {
		name     string
		answer   func() (lessonsAnswer, error)
		category string
	}{
		{"credential refresh", func() (lessonsAnswer, error) {
			return failure[[]*ports.MyItmoSportLesson](wire.MyItmoFailureKindAuth, ports.MyItmoFailureCredentialRefresh)
		}, "AUTH"},
		{"unauthorized", func() (lessonsAnswer, error) {
			return failure[[]*ports.MyItmoSportLesson](wire.MyItmoFailureKindAuth, ports.MyItmoFailureHTTPStatus)
		}, "AUTH"},
		{"http status", func() (lessonsAnswer, error) {
			return failure[[]*ports.MyItmoSportLesson](wire.MyItmoFailureKindHttp, ports.MyItmoFailureHTTPStatus)
		}, "HTTP"},
		{"invalid envelope", func() (lessonsAnswer, error) {
			return failure[[]*ports.MyItmoSportLesson](wire.MyItmoFailureKindHttp, ports.MyItmoFailureInvalidEnvelope)
		}, "HTTP"},
		{"network", func() (lessonsAnswer, error) {
			return failure[[]*ports.MyItmoSportLesson](wire.MyItmoFailureKindNetwork, ports.MyItmoFailureTransport)
		}, "NETWORK"},
		{"mapping", func() (lessonsAnswer, error) {
			return failure[[]*ports.MyItmoSportLesson](wire.MyItmoFailureKindMapping, ports.MyItmoFailureMalformedBody)
		}, "MAPPING"},
		{"persistence", func() (lessonsAnswer, error) {
			return lessonsAnswer{}, &pgconn.PgError{Code: "23514", Message: secret}
		}, "PERSISTENCE"},
		{"wrapped persistence", func() (lessonsAnswer, error) {
			return lessonsAnswer{}, fmt.Errorf("store: %w", &pgconn.PgError{Code: "23514", Message: secret})
		}, "PERSISTENCE"},
		{"internal", func() (lessonsAnswer, error) { return lessonsAnswer{}, errors.New(secret) }, "INTERNAL"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.myItmo.schedule = func(jsonx.LocalDate, jsonx.LocalDate) (lessonsAnswer, error) { return c.answer() }
			marker := h.lastLogID()

			h.run(h.s.refreshLessons)

			got := h.logsAfter(marker)
			if len(got) != 1 || got[0].Outcome != "FAILED" || deref(got[0].Category) != c.category || got[0].Received != 0 ||
				got[0].Duration < 0 {
				t.Fatalf("logs %+v", got)
			}
			if strings.Contains(h.text(`SELECT row_to_json(l)::text FROM sport_update_logs l WHERE id = $1`, got[0].ID), secret) {
				t.Fatal("payload stored")
			}
			wantAuth := []string(nil)
			if c.category == "AUTH" {
				wantAuth = []string{"AUTH sport"}
			}
			if !slices.Equal(h.auth.calls, wantAuth) {
				t.Fatalf("auth failures %q", h.auth.calls)
			}
			if len(h.runs.called()) != 0 || h.count(`SELECT count(*) FROM sport_lessons`) != 0 {
				t.Fatal("work after a failure")
			}
			h.assertSafe()
		})
	}
}

func TestFailedCredentialStatusWriteIsLogged(t *testing.T) {
	h := newHarness(t)
	h.myItmo.schedule = func(jsonx.LocalDate, jsonx.LocalDate) (lessonsAnswer, error) {
		return failure[[]*ports.MyItmoSportLesson](wire.MyItmoFailureKindAuth, ports.MyItmoFailureHTTPStatus)
	}
	h.auth.err = &pgconn.PgError{Message: secret}
	marker := h.lastLogID()

	h.run(h.s.refreshLessons)

	if got := h.logsAfter(marker); len(got) != 1 || deref(got[0].Category) != "AUTH" {
		t.Fatalf("logs %+v", got)
	}
	if len(h.logs.containing("credential status unavailable")) != 1 {
		t.Fatalf("logs %q", h.logs.lines())
	}
	h.assertSafe()
}

func TestFailedLogStorageManufacturesNothing(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	start := h.clock.Now().Add(3 * time.Hour)
	h.apply(apiLesson(1, start, refs))
	marker := h.lastLogID()
	h.exec(`ALTER TABLE sport_update_logs ADD CONSTRAINT test_rejected CHECK (false) NOT VALID`)
	h.schedule(apiLesson(1, start.Add(20*time.Minute), refs), apiLesson(2, start, refs))

	h.run(h.s.refreshLessons)

	if !h.row(1).Start.Equal(start) || h.count(`SELECT count(*) FROM sport_lessons WHERE id = 2`) != 0 ||
		len(h.logsAfter(marker)) != 0 {
		t.Fatal("catalog or log written")
	}
	if len(h.logs.containing("failure log unavailable")) != 1 || len(h.runs.called()) != 0 {
		t.Fatalf("logs %q passes %q", h.logs.lines(), h.runs.called())
	}
	h.assertSafe()
}

// The failed log commits on its own, even when the caller's transaction rolls back.
func TestFailedLogSurvivesCallerRollback(t *testing.T) {
	h := newHarness(t)
	h.myItmo.schedule = func(jsonx.LocalDate, jsonx.LocalDate) (lessonsAnswer, error) {
		return failure[[]*ports.MyItmoSportLesson](wire.MyItmoFailureKindNetwork, ports.MyItmoFailureTransport)
	}
	marker := h.lastLogID()
	rollback := errors.New("synthetic caller rollback")
	err := h.db.InTx(h.ctx(), func(ctx context.Context) error {
		if err := h.s.refreshLessons(ctx); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if got := h.logsAfter(marker); len(got) != 1 || deref(got[0].Category) != "NETWORK" {
		t.Fatalf("logs %+v", got)
	}
}

func TestQueueFailureAfterCommitIsNoFailedRefresh(t *testing.T) {
	h := newHarness(t)
	h.schedule()
	h.runs.sections = errors.New(secret)
	h.runs.reconcile = errors.New(secret)
	marker := h.lastLogID()

	h.run(h.s.refreshLessons)

	if got := h.logsAfter(marker); len(got) != 1 || got[0].Outcome != "SUCCESS" {
		t.Fatalf("logs %+v", got)
	}
	if len(h.logs.containing("Sport section candidates failed")) != 1 ||
		len(h.logs.containing("Sport forecast reconciliation failed")) != 1 {
		t.Fatalf("logs %q", h.logs.lines())
	}
	h.assertSafe()
}

func TestDictionariesRejectFailuresAndRetry(t *testing.T) {
	h := newHarness(t)
	slotsOK := false
	h.myItmo.slots = func() (ports.MyItmoResult[[]*ports.MyItmoTimeSlot], error) {
		if !slotsOK {
			return failure[[]*ports.MyItmoTimeSlot](wire.MyItmoFailureKindHttp, ports.MyItmoFailureInvalidEnvelope)
		}
		return ports.MyItmoResult[[]*ports.MyItmoTimeSlot]{Value: []*ports.MyItmoTimeSlot{slot(7, ptr("08:20"), ptr("09:50"))}}, nil
	}
	h.myItmo.filters = func() (ports.MyItmoResult[ports.MyItmoSportFilters], error) {
		return ports.MyItmoResult[ports.MyItmoSportFilters]{Value: filters(7, ptr("B"), ptr("S"), ptr("T"))}, nil
	}

	h.run(h.s.refreshDictionaries)
	if got := h.myItmo.called(); !slices.Equal(got, []string{"sportTimeSlots"}) ||
		h.count(`SELECT count(*) FROM sport_time_slots`) != 0 {
		t.Fatalf("a failed answer was applied or the filters were called: %q", got)
	}
	slotsOK = true
	h.run(h.s.refreshDictionaries)

	if h.slotTimes(7) != "08:20-09:50" || h.label("sport_sections", "id", 7) != "S" {
		t.Fatal("not applied")
	}
	h.assertSafe()
}

func TestFiltersFailureKeepsTheSlots(t *testing.T) {
	h := newHarness(t)
	h.myItmo.slots = func() (ports.MyItmoResult[[]*ports.MyItmoTimeSlot], error) {
		return ports.MyItmoResult[[]*ports.MyItmoTimeSlot]{Value: []*ports.MyItmoTimeSlot{slot(7, ptr("08:20"), ptr("09:50"))}}, nil
	}
	h.myItmo.filters = func() (ports.MyItmoResult[ports.MyItmoSportFilters], error) {
		return failure[ports.MyItmoSportFilters](wire.MyItmoFailureKindHttp, ports.MyItmoFailureInvalidEnvelope)
	}
	h.run(h.s.refreshDictionaries)
	if h.slotTimes(7) != "08:20-09:50" || h.count(`SELECT count(*) FROM sport_sections`) != 0 {
		t.Fatal("dictionaries")
	}
	if len(h.logs.containing("Sport dictionaries failed")) != 1 {
		t.Fatalf("logs %q", h.logs.lines())
	}
}

// The current semester is stored by its Moscow days and follows a change of its dates; dates My ITMO fills in for
// missing ones are not a term.
func TestTheCurrentTermIsStored(t *testing.T) {
	h := newHarness(t)
	semester := ports.MyItmoSportSemester{ID: 12, Start: ptr(time.Date(2026, 9, 1, 0, 0, 0, 0, clock.Moscow)),
		End: ptr(time.Date(2026, 12, 20, 0, 0, 0, 0, clock.Moscow))}
	h.myItmo.semester = func() (ports.MyItmoResult[ports.MyItmoSportSemester], error) {
		return ports.MyItmoResult[ports.MyItmoSportSemester]{Value: semester}, nil
	}
	term := func() string {
		t.Helper()
		got, err := lessons{h.s.st}.Term(h.ctx())
		if err != nil {
			t.Fatal(err)
		}
		if got == nil {
			return "none"
		}
		return fmt.Sprintf("%d %s..%s", got.ID, got.StartsOn, got.EndsOn)
	}
	if got := term(); got != "none" {
		t.Fatal(got)
	}
	h.run(h.s.refreshDictionaries)
	if got := term(); got != "12 2026-09-01..2026-12-20" {
		t.Fatal(got)
	}
	semester.End = ptr(time.Date(2026, 12, 30, 0, 0, 0, 0, clock.Moscow))
	h.run(h.s.refreshDictionaries)
	if got := term(); got != "12 2026-09-01..2026-12-30" {
		t.Fatal(got)
	}
	semester = ports.MyItmoSportSemester{ID: 13, Start: semester.Start, End: ptr(time.Date(1, 1, 1, 0, 0, 0, 0, clock.Moscow))}
	h.run(h.s.refreshDictionaries)
	if got := term(); got != "12 2026-09-01..2026-12-30" {
		t.Fatal(got)
	}
}

func TestLimitsServeBothQueuesAndReconcileOnceAMinute(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	h.apply(apiLesson(101, h.clock.Now().Add(3*time.Hour), refs))
	fail := true
	h.myItmo.limits = func() (ports.MyItmoResult[map[int64]ports.MyItmoSportSignLimit], error) {
		if fail {
			return failure[map[int64]ports.MyItmoSportSignLimit](wire.MyItmoFailureKindNetwork, ports.MyItmoFailureTransport)
		}
		return ports.MyItmoResult[map[int64]ports.MyItmoSportSignLimit]{
			Value: map[int64]ports.MyItmoSportSignLimit{101: {Limit: 20, Available: 0}, 102: {Limit: -1, Available: 3}}}, nil
	}
	h.clock.Set(time.Date(2026, 9, 9, 0, 30, 30, 0, clock.Moscow))

	h.run(h.s.processLimits)
	if len(h.runs.called()) != 0 {
		t.Fatalf("passes after a failure: %q", h.runs.called())
	}
	fail = false
	h.clock.Advance(3 * time.Second)
	h.run(h.s.processLimits)
	h.clock.Advance(3 * time.Second)
	h.run(h.s.processLimits)
	h.clock.Advance(57 * time.Second)
	h.run(h.s.processLimits)

	const auto = "auto map[101:{20 0} 102:{-1 3}]"
	const free = "free map[101:{20 0} 102:{-1 3}]"
	const reconcile = "reconcile map[101:0 102:3]"
	want := []string{auto, reconcile, free, auto, free, auto, reconcile, free}
	if got := h.runs.called(); !slices.Equal(got, want) {
		t.Fatalf("passes %q", got)
	}
	if h.count(`SELECT places_limit FROM sport_lessons WHERE id = 101`) != 20 {
		t.Fatal("places limit")
	}
	h.assertSafe()
}

func TestPlacesLimitsWrittenOnlyOnChange(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	h.apply(apiLesson(1, h.clock.Now().Add(3*time.Hour), refs), apiLesson(2, h.clock.Now().Add(3*time.Hour), refs))
	if err := h.s.st.recordPlacesLimits(h.ctx(), map[int64]int{1: 20, 2: -1, 3: 5}); err != nil {
		t.Fatal(err)
	}
	xmin := h.text(`SELECT xmin::text FROM sport_lessons WHERE id = 1`)
	if err := h.s.st.recordPlacesLimits(h.ctx(), map[int64]int{1: 20}); err != nil {
		t.Fatal(err)
	}
	if h.text(`SELECT xmin::text FROM sport_lessons WHERE id = 1`) != xmin {
		t.Fatal("an unchanged limit was written")
	}
	limit, err := h.m.Lessons().PlacesLimit(h.ctx(), 1)
	if err != nil || limit == nil || *limit != 20 {
		t.Fatalf("limit %v %v", limit, err)
	}
	if limit, _ := h.m.Lessons().PlacesLimit(h.ctx(), 2); limit != nil {
		t.Fatal("a negative limit was stored")
	}
	if limit, _ := h.m.Lessons().PlacesLimit(h.ctx(), 404); limit != nil {
		t.Fatal("unknown lesson")
	}
}

// Without the lease no job calls My ITMO or hands a pass to the queues.
func TestNoLeaseNoUpstreamCall(t *testing.T) {
	h := newHarness(t)
	h.lease.held = false
	h.schedule()
	for _, run := range []func(context.Context) error{h.s.refreshDictionaries, h.s.refreshLessons, h.s.processLimits} {
		if err := run(h.ctx()); !errors.Is(err, errLeaseLost) {
			t.Fatalf("err %v", err)
		}
	}
	if len(h.myItmo.called()) != 0 || len(h.runs.called()) != 0 || len(h.logsAfter(0)) != 0 {
		t.Fatalf("calls %q passes %q", h.myItmo.called(), h.runs.called())
	}
}

// A lease lost during the refresh stops the job before it hands any pass to the queues.
func TestLeaseLostMidRefreshStopsBeforePasses(t *testing.T) {
	h := newHarness(t)
	h.schedule()
	h.lease.loseAfter = 1

	if err := h.s.refreshLessons(h.ctx()); !errors.Is(err, errLeaseLost) {
		t.Fatalf("err %v", err)
	}
	if len(h.myItmo.called()) != 1 || len(h.runs.called()) != 0 {
		t.Fatalf("calls %q passes %q", h.myItmo.called(), h.runs.called())
	}

	h2 := newHarness(t)
	h2.myItmo.limits = func() (ports.MyItmoResult[map[int64]ports.MyItmoSportSignLimit], error) {
		return ports.MyItmoResult[map[int64]ports.MyItmoSportSignLimit]{Value: map[int64]ports.MyItmoSportSignLimit{}}, nil
	}
	h2.lease.loseAfter = 2
	if err := h2.s.processLimits(h2.ctx()); !errors.Is(err, errLeaseLost) {
		t.Fatalf("err %v", err)
	}
	if got := h2.runs.called(); !slices.Equal(got, []string{"auto map[]"}) {
		t.Fatalf("passes %q", got)
	}
}

// A fence that fails (another instance took the lease row) writes nothing, records no failure and starts no pass.
func TestFenceFailureWritesNothing(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	h.schedule(apiLesson(1, h.clock.Now().Add(3*time.Hour), refs))
	h.lease.fenceErr = errors.New("leader: not the leader")
	marker := h.lastLogID()

	if err := h.s.refreshLessons(h.ctx()); !errors.Is(err, errLeaseLost) {
		t.Fatalf("err %v", err)
	}
	if h.count(`SELECT count(*) FROM sport_lessons`) != 0 || len(h.logsAfter(marker)) != 0 || len(h.runs.called()) != 0 {
		t.Fatal("work done without the fence")
	}

	h.myItmo.limits = func() (ports.MyItmoResult[map[int64]ports.MyItmoSportSignLimit], error) {
		return ports.MyItmoResult[map[int64]ports.MyItmoSportSignLimit]{Value: map[int64]ports.MyItmoSportSignLimit{1: {Limit: 3}}}, nil
	}
	if err := h.s.processLimits(h.ctx()); !errors.Is(err, errLeaseLost) {
		t.Fatalf("err %v", err)
	}
	if len(h.runs.called()) != 0 {
		t.Fatalf("passes %q", h.runs.called())
	}
	if h.count(`SELECT count(*) FROM sport_lessons WHERE places_limit IS NOT NULL`) != 0 {
		t.Fatal("places limit written without the fence")
	}
}

// A cancelled job (the lease owner stopped the leader jobs) records nothing.
func TestCancelledRefreshRecordsNothing(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(h.ctx())
	h.myItmo.schedule = func(jsonx.LocalDate, jsonx.LocalDate) (lessonsAnswer, error) {
		cancel()
		return lessonsAnswer{}, context.Canceled
	}
	if err := h.s.refreshLessons(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if len(h.logsAfter(0)) != 0 || len(h.runs.called()) != 0 {
		t.Fatal("recorded")
	}
}

func TestLimitsBackOffAfterFailuresAndResetOnSuccess(t *testing.T) {
	h := newHarness(t)
	fail := true
	h.myItmo.limits = func() (ports.MyItmoResult[map[int64]ports.MyItmoSportSignLimit], error) {
		if fail {
			return failure[map[int64]ports.MyItmoSportSignLimit](wire.MyItmoFailureKindAuth, ports.MyItmoFailureCredentialRefresh)
		}
		return ports.MyItmoResult[map[int64]ports.MyItmoSportSignLimit]{}, nil
	}
	for i, seconds := range []int{3, 6, 12, 24, 48, 60, 60} {
		h.run(h.s.processLimits)
		h.clock.Advance(time.Duration(seconds)*time.Second - time.Millisecond)
		h.run(h.s.processLimits)
		if got := h.myItmo.called(); len(got) != i+1 || len(h.auth.calls) != i+1 || h.auth.calls[i] != "AUTH sport" {
			t.Fatalf("after %d failures: calls %q auth %q", i+1, got, h.auth.calls)
		}
		h.clock.Advance(time.Millisecond)
	}
	if len(h.runs.called()) != 0 {
		t.Fatalf("passes on failure: %q", h.runs.called())
	}
	fail = false
	h.run(h.s.processLimits)
	fail = true
	h.clock.Advance(3 * time.Second)
	h.run(h.s.processLimits)
	h.clock.Advance(3 * time.Second)
	h.run(h.s.processLimits)
	if got := h.myItmo.called(); len(got) != 10 {
		t.Fatalf("backoff did not reset: %q", got)
	}
	h.assertSafe()
}

func TestLimitsStopBetweenQueuesOnLeaseLoss(t *testing.T) {
	h := newHarness(t)
	h.lease.loseAfter = 3
	if err := h.s.processLimits(h.ctx()); !errors.Is(err, errLeaseLost) {
		t.Fatalf("err %v", err)
	}
	if got := h.runs.called(); !slices.Equal(got, []string{"auto map[]", "reconcile map[]"}) {
		t.Fatalf("passes %q", got)
	}
}

// The startup job runs J1 then J2 once per lease term.
func TestStartupRunsOncePerTerm(t *testing.T) {
	h := newHarness(t)
	h.schedule()
	term, held := int64(7), true
	h.s.term = func() (int64, bool) { return term, held }

	h.run(h.s.startup)
	h.run(h.s.startup)
	want := []string{"sportTimeSlots", "sportFilters", "sportSemester", "sportSchedule 2026-09-09..2026-09-30"}
	if got := h.myItmo.called(); !slices.Equal(got, want) {
		t.Fatalf("calls %q", got)
	}
	held = false
	h.run(h.s.startup)
	term, held = 8, true
	h.run(h.s.startup)
	if got := h.myItmo.called(); len(got) != 8 {
		t.Fatalf("calls %q", got)
	}
}

// blockingRuns holds the forecast pass until released, so a test can fire another job meanwhile.
type blockingRuns struct {
	fakeRuns
	entered, release chan struct{}
}

func (b *blockingRuns) ReconcileForecasts(ctx context.Context, capacities map[int64]int64) error {
	close(b.entered)
	<-b.release
	return b.fakeRuns.ReconcileForecasts(ctx, capacities)
}

// J2 and J3 never run at the same time: a limits firing while the lesson refresh runs is skipped.
func TestLessonsAndLimitsAreExclusive(t *testing.T) {
	h := newHarness(t)
	h.schedule()
	runs := &blockingRuns{entered: make(chan struct{}), release: make(chan struct{})}
	h.s.runs = runs
	s := sched.New(h.clock, nil, nil)
	for _, j := range h.m.Jobs() {
		if err := s.Add(j); err != nil {
			t.Fatal(err)
		}
	}
	s.StartManual(h.ctx())
	t.Cleanup(func() { _ = s.Stop(context.Background()) })

	if ok, err := s.Trigger(JobLessons); !ok || err != nil {
		t.Fatalf("lessons: %v %v", ok, err)
	}
	<-runs.entered
	for _, other := range []string{JobLimits, JobStartup} {
		if ok, _ := s.Trigger(other); ok {
			t.Fatalf("%s ran beside the lesson refresh", other)
		}
	}
	if ok, _ := s.Trigger(JobDictionaries); !ok {
		t.Fatal("the dictionaries are not exclusive with the lessons")
	}
	close(runs.release)
}

// A failed write of the places limits is logged and the pass goes on with the forecasts and the queue.
func TestPlacesLimitsFailureKeepsThePass(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	h.apply(apiLesson(1, h.clock.Now().Add(3*time.Hour), refs))
	h.exec(`ALTER TABLE sport_lessons ADD CONSTRAINT test_rejected CHECK (places_limit IS NULL) NOT VALID`)
	h.myItmo.limits = func() (ports.MyItmoResult[map[int64]ports.MyItmoSportSignLimit], error) {
		return ports.MyItmoResult[map[int64]ports.MyItmoSportSignLimit]{Value: map[int64]ports.MyItmoSportSignLimit{1: {Limit: 3, Available: 1}}}, nil
	}
	h.run(h.s.processLimits)
	if len(h.logs.containing("ERROR Sport places limits failed")) != 1 || len(h.runs.called()) != 3 {
		t.Fatalf("logs %q passes %q", h.logs.lines(), h.runs.called())
	}
}

// Without a stored My ITMO credential the jobs that call it stay idle: no call, no FAILED log, no auth failure, no
// error line; one INFO line says so, and one more when a token appears.
func TestWithoutACredentialTheJobsAreIdleAndSaySoOnce(t *testing.T) {
	h := newHarness(t)
	h.myItmo.unconfigured = true
	marker := h.lastLogID()
	for range 2 {
		h.run(h.s.refreshDictionaries)
		h.run(h.s.refreshLessons)
		h.run(h.s.processLimits)
	}
	if calls := h.myItmo.called(); len(calls) != 0 {
		t.Fatalf("My ITMO calls %q", calls)
	}
	if got := h.logsAfter(marker); len(got) != 0 || len(h.runs.called()) != 0 {
		t.Fatalf("logs %+v passes %q", got, h.runs.called())
	}
	if lines := h.logs.lines(); len(lines) != 1 || !strings.HasPrefix(lines[0], "INFO Sport catalog is idle") {
		t.Fatalf("lines %q", lines)
	}
	h.myItmo.mu.Lock()
	h.myItmo.unconfigured = false
	h.myItmo.mu.Unlock()
	h.schedule()
	h.run(h.s.refreshLessons)
	if lines := h.logs.lines(); len(lines) != 2 || lines[1] != "INFO Sport catalog resumes: a My ITMO credential is stored" {
		t.Fatalf("lines %q", lines)
	}
	if got := h.logsAfter(marker); len(got) != 1 || got[0].Outcome != "SUCCESS" {
		t.Fatalf("logs %+v", got)
	}
}

// A My ITMO failure is logged by its message (reason, never a body), not by its Go type.
func TestAnUpstreamFailureIsLoggedByItsMessage(t *testing.T) {
	h := newHarness(t)
	h.myItmo.slots = func() (ports.MyItmoResult[[]*ports.MyItmoTimeSlot], error) {
		return failure[[]*ports.MyItmoTimeSlot](wire.MyItmoFailureKindAuth, ports.MyItmoFailureCredentialRefresh)
	}
	h.run(h.s.refreshDictionaries)
	want := "ERROR Sport dictionaries failed: Sport upstream request failed: CREDENTIAL_REFRESH_FAILED"
	if lines := h.logs.lines(); len(lines) != 1 || lines[0] != want {
		t.Fatalf("lines %q", lines)
	}
}
