package summary

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

var storeNow = time.Date(2026, 9, 29, 9, 0, 0, 0, time.UTC)

const (
	sA = 966101 + iota
	sB
	sC
	sD
	sE
	sF
)

type storeHarness struct {
	t       *testing.T
	ctx     context.Context
	db      *db.DB
	store   *Store
	adminID uuid.UUID
}

func newStoreHarness(t *testing.T) *storeHarness {
	la, _ := time.LoadLocation("America/Los_Angeles")
	d := pgtest.New(t)
	h := &storeHarness{t: t, ctx: context.Background(), db: d, adminID: uuid.New(),
		store: &Store{db: d, maxAttempts: 3, budget: 3, budgetZone: la}}
	if _, err := d.Q(h.ctx).Exec(h.ctx, `INSERT INTO users (id, isu, name) VALUES ($1, 966001, 'Synthetic admin')`, h.adminID); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *storeHarness) tx(fn func(ctx context.Context) error) {
	h.t.Helper()
	if err := h.db.InTx(h.ctx, fn); err != nil {
		h.t.Fatal(err)
	}
}

func versionHash(v string) string { return strings.Repeat("0", 64-len(v)) + v }

func storeInput(isu, count int, version string) Input {
	reviews := make([]InputReview, count)
	for i := range reviews {
		reviews[i] = InputReview{Kind: wire.TeacherReviewKindReviews, ID: uuid.New(), Text: fmt.Sprintf("Синтетический отзыв %d", i+1)}
	}
	return Input{TeacherISU: isu, Reviews: reviews, Hash: versionHash(version)}
}

type planRow struct {
	isu   int
	hash  *string
	count int
}

func (h *storeHarness) rows() []string {
	h.t.Helper()
	rows, err := h.db.Q(h.ctx).Query(h.ctx, `SELECT teacher_isu, input_hash, input_count FROM teacher_summaries ORDER BY teacher_isu`)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var r planRow
		_ = rows.Scan(&r.isu, &r.hash, &r.count)
		hash := "null"
		if r.hash != nil {
			hash = strings.TrimLeft(*r.hash, "0")
		}
		out = append(out, fmt.Sprintf("%d %s %d", r.isu, hash, r.count))
	}
	return out
}

func (h *storeHarness) count(where string, args ...any) int {
	h.t.Helper()
	var n int
	if err := h.db.Q(h.ctx).QueryRow(h.ctx, `SELECT count(*) FROM teacher_summaries WHERE `+where, args...).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

func (h *storeHarness) record(isu int, input Input) bool {
	h.t.Helper()
	var ok bool
	h.tx(func(ctx context.Context) error {
		var err error
		ok, err = h.store.recordSuccess(ctx, isu, Verdict{Valid: true, Summary: StoredSummary{Format: 1,
			Description: "Синтетическое описание", Pros: []string{}, Cons: []string{}, Tags: []wire.SummaryTag{}, Scales: []StoredScale{}},
			Level: wire.SummaryLevelMixed, Confidence: wire.SummaryConfidenceLow}, input, testModel, storeNow)
		return err
	})
	return ok
}

func (h *storeHarness) plan(inputs map[int]Input, now time.Time) {
	h.tx(func(ctx context.Context) error { return h.store.plan(ctx, inputs, now) })
}

func (h *storeHarness) planTeacher(isu int, input *Input) {
	h.tx(func(ctx context.Context) error { return h.store.planTeacher(ctx, isu, input, storeNow) })
}

func TestPlanCreatesEligibleRowsRestartsAttemptsOnANewInputAndClearsTeachersThatBecameIneligible(t *testing.T) {
	h := newStoreHarness(t)
	h.plan(map[int]Input{sA: storeInput(sA, 3, "a1"), sB: storeInput(sB, 4, "b1"), sC: storeInput(sC, 5, "c1")}, storeNow)
	eq(t, "rows", h.rows(), []string{"966101 a1 3", "966102 b1 4", "966103 c1 5"})

	h.record(sB, storeInput(sB, 4, "b1"))
	h.record(sC, storeInput(sC, 5, "c1"))
	h.tx(func(ctx context.Context) error {
		if _, err := h.store.setHidden(ctx, sC, &storeNow, &h.adminID, storeNow); err != nil {
			return err
		}
		if err := h.store.recordRejected(ctx, sA, "SCHEMA scales", storeNow); err != nil {
			return err
		}
		return h.store.recordRejected(ctx, sB, "SCHEMA scales", storeNow)
	})
	h.plan(map[int]Input{sA: storeInput(sA, 3, "a1"), sB: storeInput(sB, 6, "b2")}, storeNow.Add(time.Minute))

	eq(t, "rows", h.rows(), []string{"966101 a1 3", "966102 b2 6", "966103 null 0"})
	eq(t, "A attempts", h.count(`teacher_isu = $1 AND attempts = 1`, sA), 1)
	eq(t, "B attempts", h.count(`teacher_isu = $1 AND attempts = 0 AND content_hash = $2`, sB, versionHash("b1")), 1)
	// An ineligible teacher loses the content at once but stays hidden.
	eq(t, "C", h.count(`teacher_isu = $1 AND content_hash IS NULL AND hidden_at IS NOT NULL AND hidden_by = $2`, sC, h.adminID), 1)

	h.planTeacher(sC, ptr(storeInput(sC, 3, "c2")))
	h.planTeacher(sD, ptr(storeInput(sD, 3, "d1")))
	h.planTeacher(sA, nil)
	eq(t, "rows", h.rows(), []string{"966101 null 0", "966102 b2 6", "966103 c2 3", "966104 d1 3"})
}

func (h *storeHarness) queue(runStartedAt time.Time) []int {
	h.t.Helper()
	list, err := h.store.queue(h.ctx, runStartedAt, 10)
	if err != nil {
		h.t.Fatal(err)
	}
	out := []int{}
	for _, q := range list {
		out = append(out, q.isu)
	}
	return out
}

func TestTheQueueTakesAdminRequestsFirstThenTheMostReviewedOncePerRun(t *testing.T) {
	h := newStoreHarness(t)
	h.plan(map[int]Input{
		sA: storeInput(sA, 3, "a"), sB: storeInput(sB, 7, "b"), sC: storeInput(sC, 5, "c"),
		sD: storeInput(sD, 9, "d"), sE: storeInput(sE, 8, "e"), sF: storeInput(sF, 6, "f"),
	}, storeNow)
	h.record(sD, storeInput(sD, 9, "d"))
	h.tx(func(ctx context.Context) error {
		if _, err := h.store.setHidden(ctx, sE, &storeNow, &h.adminID, storeNow); err != nil {
			return err
		}
		if _, err := h.db.Q(ctx).Exec(ctx, `UPDATE teacher_summaries SET attempts = 3 WHERE teacher_isu = $1`, sF); err != nil {
			return err
		}
		_, err := h.store.request(ctx, sA, storeNow)
		return err
	})
	runStartedAt := storeNow.Add(time.Minute)

	eq(t, "queue", h.queue(runStartedAt), []int{sA, sB, sC})

	h.tx(func(ctx context.Context) error {
		if err := h.store.markAttempt(ctx, sA, runStartedAt); err != nil {
			return err
		}
		return h.store.markAttempt(ctx, sB, runStartedAt.Add(time.Second))
	})
	eq(t, "queue after attempts", h.queue(runStartedAt), []int{sC})
	// A new admin request after the attempt makes the teacher available in the same run.
	h.tx(func(ctx context.Context) error {
		_, err := h.store.request(ctx, sB, runStartedAt.Add(2*time.Second))
		return err
	})
	eq(t, "queue after a request", h.queue(runStartedAt), []int{sB, sC})
	// A later run tries everybody again.
	eq(t, "next run", h.queue(runStartedAt.Add(time.Hour)), []int{sA, sB, sC})
	// A requested READY summary is rebuilt.
	h.tx(func(ctx context.Context) error {
		_, err := h.store.request(ctx, sD, runStartedAt.Add(3*time.Second))
		return err
	})
	eq(t, "ready requested", h.queue(runStartedAt), []int{sB, sD, sC})
}

func (h *storeHarness) take(now time.Time) bool {
	h.t.Helper()
	var ok bool
	h.tx(func(ctx context.Context) error {
		var err error
		ok, err = h.store.takeBudget(ctx, now)
		return err
	})
	return ok
}

func (h *storeHarness) budget() string {
	h.t.Helper()
	st, err := h.store.State(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	return fmt.Sprint(st.BudgetDay, " ", st.BudgetUsed)
}

func TestTheDayBudgetCountsUpToTheLimitAndStartsOverOnANewPacificDay(t *testing.T) {
	h := newStoreHarness(t)
	// 06:59 UTC is still the previous day in Los Angeles.
	lateEvening := time.Date(2026, 9, 30, 6, 59, 0, 0, time.UTC)
	var got []bool
	for range 4 {
		got = append(got, h.take(lateEvening))
	}
	eq(t, "takes", got, []bool{true, true, true, false})
	eq(t, "budget", h.budget(), "2026-09-29 3")

	if !h.take(time.Date(2026, 9, 30, 7, 1, 0, 0, time.UTC)) {
		t.Fatal("a new day has no budget")
	}
	eq(t, "budget", h.budget(), "2026-09-30 1")
}

func parallel(t *testing.T, fn func() bool) []bool {
	var wg sync.WaitGroup
	start := make(chan struct{})
	out := make([]bool, 2)
	for i := range out {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			out[i] = fn()
		}()
	}
	close(start)
	wg.Wait()
	slices.SortFunc(out, func(a, b bool) int {
		if a == b {
			return 0
		}
		if !a {
			return -1
		}
		return 1
	})
	return out
}

func TestTwoParallelTakesOfTheLastUnitGetExactlyOne(t *testing.T) {
	h := newStoreHarness(t)
	if _, err := h.db.Q(h.ctx).Exec(h.ctx, `UPDATE teacher_summary_state SET budget_day = '2026-09-29', budget_used = 2`); err != nil {
		t.Fatal(err)
	}
	eq(t, "takes", parallel(t, func() bool { return h.take(storeNow) }), []bool{false, true})
	eq(t, "budget", h.budget(), "2026-09-29 3")
}

func TestHidingAndRecordingContentNeverOverwriteEachOther(t *testing.T) {
	h := newStoreHarness(t)
	h.plan(map[int]Input{sA: storeInput(sA, 3, "a"), sB: storeInput(sB, 3, "b")}, storeNow)
	h.tx(func(ctx context.Context) error {
		_, err := h.store.setHidden(ctx, sA, &storeNow, &h.adminID, storeNow)
		return err
	})
	if !h.record(sA, storeInput(sA, 3, "a")) {
		t.Fatal("not recorded")
	}
	eq(t, "A", h.count(`teacher_isu = $1 AND hidden_at IS NOT NULL AND content IS NOT NULL AND content_hash = input_hash`, sA), 1)

	if !h.record(sB, storeInput(sB, 3, "b")) {
		t.Fatal("not recorded")
	}
	h.tx(func(ctx context.Context) error {
		_, err := h.store.setHidden(ctx, sB, &storeNow, &h.adminID, storeNow)
		return err
	})
	eq(t, "B", h.count(`teacher_isu = $1 AND hidden_at IS NOT NULL AND content IS NOT NULL AND attempts = 0 AND level = 'MIXED'`, sB), 1)

	// Content never lands on a row without input.
	h.planTeacher(sB, nil)
	if h.record(sB, storeInput(sB, 3, "b")) {
		t.Fatal("content on a row without input")
	}
	eq(t, "B cleared", h.count(`teacher_isu = $1 AND content IS NULL`, sB), 1)
}

func TestExactlyOneOfTwoParallelClaimsWinsAndAnExpiredLeaseIsTaken(t *testing.T) {
	h := newStoreHarness(t)
	claim := func(holder string, trigger wire.SummaryRunTrigger, now time.Time) bool {
		var ok bool
		h.tx(func(ctx context.Context) error {
			var err error
			ok, err = h.store.Claim(ctx, holder, trigger, now)
			return err
		})
		return ok
	}
	var n int
	var mu sync.Mutex
	eq(t, "claims", parallel(t, func() bool {
		mu.Lock()
		n++
		holder := fmt.Sprintf("node-%d/1", n)
		mu.Unlock()
		return claim(holder, wire.SummaryRunTriggerSchedule, storeNow)
	}), []bool{false, true})
	if claim("node-x/1", wire.SummaryRunTriggerSchedule, storeNow.Add(LeaseTTL-time.Second)) {
		t.Fatal("a live lease was taken")
	}

	// A manual start: the claim and its audit row commit together.
	svc := &Service{db: h.db, store: h.store, clock: testclock.At(storeNow.Add(LeaseTTL + time.Second)), holder: "node-x/1",
		audit: audit.New(h.db, clock.System{}), enabled: true, log: discard(), trigger: func() (bool, error) { return true, nil }}
	if err := svc.StartManual(h.ctx, h.adminID); err != nil {
		t.Fatal(err)
	}
	st, _ := h.store.State(h.ctx)
	eq(t, "trigger", triggerOf(st), wire.SummaryRunTriggerAdmin)
	var audits int
	_ = h.db.Q(h.ctx).QueryRow(h.ctx, `SELECT count(*) FROM admin_audit WHERE actor_id = $1 AND action = 'AI_SUMMARIES_RUN_STARTED'
		AND target = 'ai-summaries'`, h.adminID).Scan(&audits)
	eq(t, "audits", audits, 1)
	if err := h.store.Release(h.ctx, "node-y/1"); err != nil {
		t.Fatal(err)
	}
	st, _ = h.store.State(h.ctx)
	if st.RunningSince == nil {
		t.Fatal("another holder released the lease")
	}
	if err := h.store.Release(h.ctx, "node-x/1"); err != nil {
		t.Fatal(err)
	}
	st, _ = h.store.State(h.ctx)
	eq(t, "running", st.RunningSince, (*time.Time)(nil))
}

func discard() *slog.Logger { return slog.New(slog.DiscardHandler) }
