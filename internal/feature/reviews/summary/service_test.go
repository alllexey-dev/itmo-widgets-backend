package summary

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

var sumNow = time.Date(2026, 9, 24, 9, 0, 0, 0, time.UTC)

const (
	adminISU = 967001
	teacherA = 967101
	teacherB = 967102
	teacherC = 967103
	holderA  = "node-a/1"
)

var teacherMark = regexp.MustCompile(`о преподавателе (\d+)`)

// fakeInputs are the teachers and their input by ISU; only eligible teachers are kept.
type fakeInputs struct {
	mu       sync.Mutex
	teachers map[int]Input
}

func (f *fakeInputs) All(context.Context) (map[int]Input, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[int]Input{}
	for k, v := range f.teachers {
		out[k] = v
	}
	return out, nil
}

func (f *fakeInputs) ForTeacher(_ context.Context, isu int) (*Input, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	in, ok := f.teachers[isu]
	if !ok {
		return nil, nil
	}
	return &in, nil
}

// fakeSummarizer answers by teacher, found from the synthetic review text; it records the teachers asked, in order.
type fakeSummarizer struct {
	t            *testing.T
	calls        []int
	keys         []string
	texts        []string
	answers      map[int]func() (Response, error)
	beforeAnswer func(teacher int)
}

func (f *fakeSummarizer) Generate(ctx context.Context, key string, req Request) (Response, error) {
	if db.Active(ctx) {
		f.t.Error("provider request inside a transaction")
	}
	teacher, _ := strconv.Atoi(teacherMark.FindStringSubmatch(req.UserText)[1])
	f.calls = append(f.calls, teacher)
	f.keys = append(f.keys, key)
	f.texts = append(f.texts, req.UserText)
	if f.beforeAnswer != nil {
		f.beforeAnswer(teacher)
	}
	if answer, ok := f.answers[teacher]; ok {
		return answer()
	}
	return validAnswer("STOP", ""), nil
}

func validAnswer(finish, description string) Response {
	if description == "" {
		description = "Студенты отмечают понятные лекции и доброжелательное отношение преподавателя."
	}
	data, _ := json.Marshal(map[string]any{
		"description": description,
		"pros":        []string{"Понятные лекции"},
		"cons":        []string{},
		"tags":        []any{map[string]any{"code": "AUTOMAT", "evidence": 1}},
		"scales": map[string]any{
			"explains":   map[string]string{"value": "HIGH", "reason": "Лекции понятные"},
			"attitude":   map[string]string{"value": "HIGH", "reason": "Доброжелательный"},
			"fairness":   map[string]string{"value": "NOT_ENOUGH_DATA", "reason": ""},
			"strictness": map[string]string{"value": "MEDIUM", "reason": "Строгость умеренная"},
			"workload":   map[string]string{"value": "NOT_ENOUGH_DATA", "reason": ""},
		},
		"level":      "POSITIVE",
		"confidence": "HIGH",
	})
	return Response{Candidates: []Candidate{{FinishReason: &finish, Text: string(data)}}, PromptTokens: ptr(1000), OutputTokens: ptr(300)}
}

// fakeCredentials keeps the Gemini key in memory with the store's semantics.
type fakeCredentials struct {
	mu       sync.Mutex
	clock    *testclock.Fake
	value    *string
	status   wire.ServiceCredentialStatus
	source   *wire.CredentialSource
	lastUsed *time.Time
	lastErr  *string
}

func (f *fakeCredentials) InitializeFromBootstrap(_ context.Context, _ wire.ServiceCredential, seed *string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.value != nil || seed == nil || strings.TrimSpace(*seed) == "" {
		return nil
	}
	v := strings.TrimSpace(*seed)
	src := wire.CredentialSource("SEED")
	f.value, f.status, f.source = &v, wire.ServiceCredentialStatusUnknown, &src
	return nil
}

func (f *fakeCredentials) Value(context.Context, wire.ServiceCredential) (*string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.value, nil
}

func (f *fakeCredentials) State(_ context.Context, c wire.ServiceCredential) (ports.ServiceCredentialState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return ports.ServiceCredentialState{Credential: c, Present: f.value != nil, Status: f.status, LastUsedAt: f.lastUsed,
		LastError: f.lastErr, UpdatedSource: f.source}, nil
}

func (f *fakeCredentials) RecordRenewal(context.Context, wire.ServiceCredential, *string, *time.Time) error {
	return nil
}

func (f *fakeCredentials) RecordUse(context.Context, wire.ServiceCredential) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.clock.Now()
	f.lastUsed, f.status, f.lastErr = &now, wire.ServiceCredentialStatusOk, nil
	return nil
}

func (f *fakeCredentials) RecordFailure(_ context.Context, _ wire.ServiceCredential, status wire.ServiceCredentialStatus, summary string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.lastErr = status, &summary
	return nil
}

// logBuffer collects the module's log lines.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type harness struct {
	t       *testing.T
	ctx     context.Context
	db      *db.DB
	clock   *testclock.Fake
	inputs  *fakeInputs
	ai      *fakeSummarizer
	creds   *fakeCredentials
	pauses  []time.Duration
	logs    *logBuffer
	module  *Module
	adminID uuid.UUID
}

func testConfig(enabled bool) config.AISummary {
	return config.AISummary{
		Enabled: enabled, Provider: "gemini", APIKey: "synthetic-gemini-seed", Model: testModel,
		BaseURL: "https://generativelanguage.googleapis.com", ProxyHost: "127.0.0.1", ProxyPort: 3128,
		DailyRequestBudget: 10, RequestDelay: 6 * time.Second, BudgetZone: "America/Los_Angeles", MaxInputReviews: 60,
		MaxInputChars: 60_000, MaxAttempts: 3, Temperature: 0.2, MaxOutputTokens: 2048,
		ConnectTimeout: 10 * time.Second, RequestTimeout: 90 * time.Second,
	}
}

func newHarness(t *testing.T) *harness {
	h := &harness{t: t, ctx: context.Background(), db: pgtest.New(t), clock: testclock.At(sumNow),
		inputs: &fakeInputs{teachers: map[int]Input{}}, logs: &logBuffer{}, adminID: uuid.New()}
	h.ai = &fakeSummarizer{t: t, answers: map[int]func() (Response, error){}}
	h.creds = &fakeCredentials{clock: h.clock}
	seed := "AIza" + strings.Repeat("0", 35)
	_ = h.creds.InitializeFromBootstrap(h.ctx, geminiKey, &seed)
	h.module = h.build(testConfig(true), nil)
	h.exec(`INSERT INTO users (id, isu, name) VALUES ($1, $2, 'Synthetic admin')`, h.adminID, adminISU)
	return h
}

func (h *harness) build(cfg config.AISummary, trigger func(string) (bool, error)) *Module {
	return New(Deps{
		DB: h.db, Clock: h.clock, Log: slog.New(slog.NewTextHandler(h.logs, nil)), Config: cfg, Holder: holderA,
		Trigger: trigger, Summarizer: h.ai, Credentials: h.creds,
		Pause:  func(_ context.Context, d time.Duration) error { h.pauses = append(h.pauses, d); return nil },
		inputs: h.inputs,
	})
}

func (h *harness) exec(sql string, args ...any) {
	h.t.Helper()
	if _, err := h.db.Q(h.ctx).Exec(h.ctx, sql, args...); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) count(sql string, args ...any) int {
	h.t.Helper()
	var n int
	if err := h.db.Q(h.ctx).QueryRow(h.ctx, sql, args...).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

func (h *harness) run() {
	h.t.Helper()
	if err := h.module.Run(h.ctx); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) state() ports.SummaryRunState {
	h.t.Helper()
	st, err := h.module.Admin().State(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	return st
}

func (h *harness) teachers(counts ...[2]int) {
	h.inputs.mu.Lock()
	defer h.inputs.mu.Unlock()
	for _, c := range counts {
		h.inputs.teachers[c[0]] = summaryInput(c[0], c[1])
	}
}

func summaryInput(isu, count int) Input {
	reviews := make([]InputReview, count)
	for i := range count {
		reviews[i] = InputReview{Kind: wire.TeacherReviewKindReviews, ID: uuid.NewMD5(uuid.Nil, []byte(fmt.Sprintf("%d-%d", isu, i+1))),
			Subject: ptr("Предмет"), Date: ptr("2026-09"), Text: fmt.Sprintf("Синтетический отзыв %d о преподавателе %d", i+1, isu)}
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d-%d", isu, count)))
	return Input{TeacherISU: isu, Reviews: reviews, Hash: hex.EncodeToString(sum[:])}
}

func (h *harness) statuses() map[int]string {
	h.t.Helper()
	rows, err := h.db.Q(h.ctx).Query(h.ctx, `
		SELECT teacher_isu, CASE WHEN hidden_at IS NOT NULL THEN 'HIDDEN' WHEN content_hash = input_hash THEN 'READY'
			WHEN attempts > 0 THEN 'FAILED' ELSE 'PENDING' END
		FROM teacher_summaries WHERE input_hash IS NOT NULL OR hidden_at IS NOT NULL`)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	out := map[int]string{}
	for rows.Next() {
		var isu int
		var status string
		if err := rows.Scan(&isu, &status); err != nil {
			h.t.Fatal(err)
		}
		out[isu] = status
	}
	return out
}

func (h *harness) audit() []string {
	h.t.Helper()
	rows, err := h.db.Q(h.ctx).Query(h.ctx, `SELECT action || ' ' || target FROM admin_audit WHERE actor_id = $1`, h.adminID)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

func eq[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func outcomeOf(st ports.SummaryRunState) wire.SummaryRunOutcome {
	if st.LastOutcome == nil {
		return ""
	}
	return *st.LastOutcome
}

func triggerOf(st ports.SummaryRunState) wire.SummaryRunTrigger {
	if st.LastTrigger == nil {
		return ""
	}
	return *st.LastTrigger
}

func TestTheMostReviewedTeachersGoFirstAndEverySummaryBecomesReady(t *testing.T) {
	h := newHarness(t)
	h.teachers([2]int{teacherA, 3}, [2]int{teacherB, 7}, [2]int{teacherC, 5})

	if err := h.module.Admin().StartManual(h.ctx, h.adminID); err != nil {
		t.Fatal(err)
	}

	eq(t, "calls", h.ai.calls, []int{teacherB, teacherC, teacherA})
	eq(t, "keys", h.ai.keys, []string{testKey, testKey, testKey})
	eq(t, "statuses", h.statuses(), map[int]string{teacherA: "READY", teacherB: "READY", teacherC: "READY"})
	st := h.state()
	eq(t, "outcome", outcomeOf(st), wire.SummaryRunOutcomeCompleted)
	eq(t, "trigger", triggerOf(st), wire.SummaryRunTriggerAdmin)
	eq(t, "counters", []int{st.LastGenerated, st.LastFailed, st.LastRequests}, []int{3, 0, 3})
	eq(t, "error", st.LastError, (*string)(nil))
	eq(t, "running", st.RunningSince, (*time.Time)(nil))
	eq(t, "budget", fmt.Sprint(st.BudgetDay, " ", st.BudgetUsed), "2026-09-24 3")
	eq(t, "B row", h.count(`SELECT count(*) FROM teacher_summaries WHERE teacher_isu = $1 AND content_count = 7
		AND model = 'gemini-test-model' AND level = 'POSITIVE' AND confidence = 'HIGH'`, teacherB), 1)
	// Three reviews never make a confident summary.
	eq(t, "A confidence", h.count(`SELECT count(*) FROM teacher_summaries WHERE teacher_isu = $1 AND confidence = 'LOW'`, teacherA), 1)
	key, _ := h.creds.State(h.ctx, geminiKey)
	if key.Status != wire.ServiceCredentialStatusOk || key.LastUsedAt == nil || !key.LastUsedAt.Equal(sumNow) {
		t.Fatalf("key = %+v", key)
	}
	eq(t, "audit", h.audit(), []string{"AI_SUMMARIES_RUN_STARTED ai-summaries"})
}

func TestARunWithoutChangesAsksNothing(t *testing.T) {
	h := newHarness(t)
	h.teachers([2]int{teacherA, 3}, [2]int{teacherB, 7})
	h.run()
	h.ai.calls = nil
	h.clock.Set(sumNow.Add(time.Hour))

	h.run()

	eq(t, "calls", len(h.ai.calls), 0)
	st := h.state()
	eq(t, "outcome", outcomeOf(st), wire.SummaryRunOutcomeCompleted)
	eq(t, "trigger", triggerOf(st), wire.SummaryRunTriggerSchedule)
	eq(t, "requests", st.LastRequests, 0)
}

func TestAChangedInputIsAskedAgainWhileThePreviousSummaryStaysShown(t *testing.T) {
	h := newHarness(t)
	h.teachers([2]int{teacherA, 3}, [2]int{teacherB, 7})
	h.run()
	h.ai.calls = nil
	h.clock.Set(sumNow.Add(time.Hour))
	h.teachers([2]int{teacherA, 4})
	h.ai.beforeAnswer = func(teacher int) {
		eq(t, "row before the answer", h.count(`SELECT count(*) FROM teacher_summaries WHERE teacher_isu = $1
			AND content_count = 3 AND input_count = 4 AND content_hash <> input_hash`, teacher), 1)
	}

	h.run()

	eq(t, "calls", h.ai.calls, []int{teacherA})
	eq(t, "statuses", h.statuses(), map[int]string{teacherA: "READY", teacherB: "READY"})
	eq(t, "content count", h.count(`SELECT content_count FROM teacher_summaries WHERE teacher_isu = $1`, teacherA), 4)
}

func TestAnExhaustedBudgetStopsTheRunAndTheNextPacificDayFinishesIt(t *testing.T) {
	h := newHarness(t)
	h.teachers([2]int{teacherA, 3}, [2]int{teacherB, 7}, [2]int{teacherC, 5})
	h.exec(`UPDATE teacher_summary_state SET budget_day = '2026-09-24', budget_used = 8`)

	h.run()

	eq(t, "calls", h.ai.calls, []int{teacherB, teacherC})
	eq(t, "outcome", outcomeOf(h.state()), wire.SummaryRunOutcomeBudgetExhausted)
	eq(t, "statuses", h.statuses(), map[int]string{teacherA: "PENDING", teacherB: "READY", teacherC: "READY"})

	h.ai.calls = nil
	h.clock.Set(time.Date(2026, 9, 25, 7, 30, 0, 0, time.UTC))
	h.run()

	eq(t, "calls", h.ai.calls, []int{teacherA})
	st := h.state()
	eq(t, "outcome", outcomeOf(st), wire.SummaryRunOutcomeCompleted)
	eq(t, "budget", fmt.Sprint(st.BudgetDay, " ", st.BudgetUsed), "2026-09-25 1")
}

func TestARejectedAnswerKeepsThePreviousSummaryCountsAnAttemptAndTheRunGoesOn(t *testing.T) {
	h := newHarness(t)
	h.teachers([2]int{teacherA, 7})
	h.run()
	h.teachers([2]int{teacherA, 8}, [2]int{teacherB, 5})
	h.ai.calls = nil
	h.ai.answers[teacherA] = func() (Response, error) { return validAnswer("MAX_TOKENS", ""), nil }

	for run := 1; run <= 3; run++ {
		h.clock.Set(sumNow.Add(time.Duration(run) * time.Hour))
		h.run()
	}

	eq(t, "calls", h.ai.calls, []int{teacherA, teacherB, teacherA, teacherA})
	eq(t, "statuses", h.statuses(), map[int]string{teacherA: "FAILED", teacherB: "READY"})
	eq(t, "A row", h.count(`SELECT count(*) FROM teacher_summaries WHERE teacher_isu = $1 AND attempts = 3
		AND last_error = 'FINISH_MAX_TOKENS' AND content_count = 7`, teacherA), 1)
	st := h.state()
	eq(t, "outcome", outcomeOf(st), wire.SummaryRunOutcomeCompleted)
	eq(t, "counters", []int{st.LastGenerated, st.LastFailed, st.LastRequests}, []int{0, 1, 1})

	h.ai.calls = nil
	h.clock.Set(sumNow.Add(4 * time.Hour))
	h.run()
	eq(t, "calls", len(h.ai.calls), 0)

	// «Пересчитать всё» gives failed teachers fresh attempts.
	h.clock.Set(sumNow.Add(5 * time.Hour))
	delete(h.ai.answers, teacherA)
	if err := h.module.Admin().StartManual(h.ctx, h.adminID); err != nil {
		t.Fatal(err)
	}
	eq(t, "calls", h.ai.calls, []int{teacherA})
	eq(t, "statuses", h.statuses(), map[int]string{teacherA: "READY", teacherB: "READY"})
}

func TestGeminiFailuresStopTheRunWithoutCountingAnAttempt(t *testing.T) {
	h := newHarness(t)
	h.teachers([2]int{teacherA, 7}, [2]int{teacherB, 5})
	for i, c := range []struct {
		failure *Failure
		outcome wire.SummaryRunOutcome
		line    string
	}{
		{&Failure{Category: FailRateLimited, Status: 429}, wire.SummaryRunOutcomeRateLimited, "RATE_LIMITED 429"},
		{&Failure{Category: FailAuth, Status: 403}, wire.SummaryRunOutcomeAuthFailed, "AUTH 403"},
		{&Failure{Category: FailNetwork}, wire.SummaryRunOutcomeFailed, "NETWORK"},
		{&Failure{Category: FailLocation, Status: 400}, wire.SummaryRunOutcomeFailed, "LOCATION 400"},
	} {
		h.ai.calls = nil
		failure := c.failure
		h.ai.answers[teacherA] = func() (Response, error) { return Response{}, failure }
		h.clock.Set(sumNow.Add(time.Duration(i) * time.Hour))

		h.run()

		eq(t, c.line+" calls", h.ai.calls, []int{teacherA})
		st := h.state()
		eq(t, c.line+" outcome", outcomeOf(st), c.outcome)
		eq(t, c.line+" error", *st.LastError, c.line)
		eq(t, c.line+" attempts", h.count(`SELECT attempts FROM teacher_summaries WHERE teacher_isu = $1`, teacherA), 0)
		eq(t, c.line+" statuses", h.statuses(), map[int]string{teacherA: "PENDING", teacherB: "PENDING"})
		if failure.Category == FailAuth {
			key, _ := h.creds.State(h.ctx, geminiKey)
			if key.Status != wire.ServiceCredentialStatusFailed || *key.LastError != "AUTH 403" {
				t.Fatalf("key = %+v", key)
			}
		}
	}
}

func TestWithoutAKeyNothingIsAskedAndTheSeedFillsOnlyAnEmptyKey(t *testing.T) {
	h := newHarness(t)
	h.teachers([2]int{teacherA, 3})
	h.creds.value = nil
	h.creds.status = wire.ServiceCredentialStatusMissing
	h.module = New(Deps{DB: h.db, Clock: h.clock, Config: func() config.AISummary {
		c := testConfig(true)
		c.APIKey = ""
		return c
	}(), Holder: holderA, Summarizer: h.ai, Credentials: h.creds, inputs: h.inputs})

	h.run()

	eq(t, "calls", len(h.ai.calls), 0)
	eq(t, "outcome", outcomeOf(h.state()), wire.SummaryRunOutcomeNoKey)
	eq(t, "statuses", h.statuses(), map[int]string{teacherA: "PENDING"})

	// A new process seeds the empty key from its configuration, once; a stored value always wins.
	h.module = h.build(testConfig(true), nil)
	h.run()
	value, _ := h.creds.Value(h.ctx, geminiKey)
	eq(t, "seeded", *value, "synthetic-gemini-seed")
	other := testConfig(true)
	other.APIKey = "synthetic-other-seed"
	h.module = h.build(other, nil)
	h.run()
	value, _ = h.creds.Value(h.ctx, geminiKey)
	eq(t, "kept", *value, "synthetic-gemini-seed")
}

func TestDisabledSummariesAndAHeldLeaseStartNothing(t *testing.T) {
	h := newHarness(t)
	h.teachers([2]int{teacherA, 3})
	disabled := h.build(testConfig(false), nil)
	if err := disabled.Run(h.ctx); err != nil {
		t.Fatal(err)
	}
	if err := disabled.Admin().RequestTeacher(h.ctx, teacherA); err != nil {
		t.Fatal(err)
	}
	err := disabled.Admin().StartManual(h.ctx, h.adminID)
	if e := apierr.From(err); e.Status != http.StatusConflict || e.Message != msgDisabled {
		t.Fatalf("start = %v", err)
	}
	eq(t, "started", h.state().LastStartedAt, (*time.Time)(nil))

	// A run another process (Kotlin, without a holder) claimed just now.
	h.exec(`UPDATE teacher_summary_state SET running_since = $1`, sumNow)
	err = h.module.Admin().StartManual(h.ctx, h.adminID)
	if e := apierr.From(err); e.Status != http.StatusConflict || e.Message != msgRunning {
		t.Fatalf("start = %v", err)
	}
	h.run()
	if err := h.module.Admin().RequestTeacher(h.ctx, teacherA); err != nil {
		t.Fatal(err)
	}

	eq(t, "calls", len(h.ai.calls), 0)
	eq(t, "audit", h.audit(), []string{})
	st := h.state()
	eq(t, "outcome", st.LastOutcome, (*wire.SummaryRunOutcome)(nil))
	if st.RunningSince == nil {
		t.Fatal("the lease was dropped")
	}
}

func TestAnExpiredLeaseOfAnotherInstanceIsTakenOver(t *testing.T) {
	h := newHarness(t)
	h.teachers([2]int{teacherA, 3})
	err := h.db.InTx(h.ctx, func(ctx context.Context) error {
		ok, err := (&Store{db: h.db}).Claim(ctx, "node-b/2", wire.SummaryRunTriggerSchedule, sumNow)
		if !ok {
			t.Error("claim lost")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	h.clock.Set(sumNow.Add(LeaseTTL - time.Second))
	h.run()
	eq(t, "calls before expiry", len(h.ai.calls), 0)

	h.clock.Set(sumNow.Add(LeaseTTL + time.Second))
	h.run()
	eq(t, "calls", h.ai.calls, []int{teacherA})
}

func TestAPaidCallNeedsTheLeaderLease(t *testing.T) {
	h := newHarness(t)
	h.teachers([2]int{teacherA, 3}, [2]int{teacherB, 7})
	gate := &fakeGate{held: true}
	h.module = New(Deps{DB: h.db, Clock: h.clock, Config: testConfig(true), Holder: holderA, Gate: gate, Summarizer: h.ai,
		Credentials: h.creds, inputs: h.inputs,
		Pause: func(context.Context, time.Duration) error { return nil }})
	h.ai.beforeAnswer = func(int) { gate.fence = errNotLeader }

	h.run()

	// The first call went out; the fence refused the second decision, so nothing more is paid or recorded.
	eq(t, "calls", h.ai.calls, []int{teacherB})
	eq(t, "A attempt", h.count(`SELECT count(*) FROM teacher_summaries WHERE teacher_isu = $1 AND last_attempt_at IS NOT NULL`, teacherA), 0)
	st := h.state()
	eq(t, "outcome", st.LastOutcome, (*wire.SummaryRunOutcome)(nil))
	eq(t, "running", st.RunningSince, (*time.Time)(nil))
}

type fakeGate struct {
	held  bool
	fence error
}

var errNotLeader = fmt.Errorf("not the leader")

func (g *fakeGate) Held() bool                      { return g.held }
func (g *fakeGate) Fence(ctx context.Context) error { return g.fence }

func TestHiddenTeachersAreSkippedAndIneligibleOnesLoseTheirSummary(t *testing.T) {
	h := newHarness(t)
	h.teachers([2]int{teacherA, 3}, [2]int{teacherB, 7})
	h.run()
	h.ai.calls = nil
	if _, err := h.module.Admin().SetHidden(h.ctx, teacherA, &sumNow, &h.adminID, sumNow); err != nil {
		t.Fatal(err)
	}
	h.teachers([2]int{teacherA, 4})
	delete(h.inputs.teachers, teacherB)
	h.clock.Set(sumNow.Add(time.Hour))

	h.run()

	eq(t, "calls", len(h.ai.calls), 0)
	eq(t, "statuses", h.statuses(), map[int]string{teacherA: "HIDDEN"})
	eq(t, "B row", h.count(`SELECT count(*) FROM teacher_summaries WHERE teacher_isu = $1 AND input_hash IS NULL
		AND content IS NULL AND level IS NULL`, teacherB), 1)
}

func TestATeacherRequestedDuringARunIsTakenNextAndWithoutARunStartsOne(t *testing.T) {
	h := newHarness(t)
	h.teachers([2]int{teacherA, 3})
	h.run()
	h.teachers([2]int{teacherB, 7}, [2]int{teacherC, 5})
	h.ai.calls = nil
	h.clock.Set(sumNow.Add(time.Hour))
	h.ai.beforeAnswer = func(teacher int) {
		if teacher == teacherB {
			if _, err := h.module.Admin().Request(h.ctx, teacherA, h.clock.Now()); err != nil {
				t.Fatal(err)
			}
			if err := h.module.Admin().RequestTeacher(h.ctx, teacherA); err != nil {
				t.Fatal(err)
			}
		}
	}

	h.run()

	eq(t, "calls", h.ai.calls, []int{teacherB, teacherA, teacherC})
	eq(t, "statuses", h.statuses(), map[int]string{teacherA: "READY", teacherB: "READY", teacherC: "READY"})

	h.ai.calls = nil
	h.ai.beforeAnswer = nil
	h.clock.Set(sumNow.Add(2 * time.Hour))
	if _, err := h.module.Admin().Request(h.ctx, teacherC, h.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if err := h.module.Admin().RequestTeacher(h.ctx, teacherC); err != nil {
		t.Fatal(err)
	}

	eq(t, "calls", h.ai.calls, []int{teacherC})
	eq(t, "trigger", triggerOf(h.state()), wire.SummaryRunTriggerAdmin)
	eq(t, "requested", h.count(`SELECT count(*) FROM teacher_summaries WHERE requested_at IS NOT NULL`), 0)
}

func TestAStartTheSchedulerDropsReleasesTheLease(t *testing.T) {
	h := newHarness(t)
	h.module = h.build(testConfig(true), func(string) (bool, error) { return false, nil })

	err := h.module.Admin().StartManual(h.ctx, h.adminID)
	if e := apierr.From(err); e.Status != http.StatusConflict || e.Message != msgRunning {
		t.Fatalf("start = %v", err)
	}
	eq(t, "running", h.state().RunningSince, (*time.Time)(nil))
}

func TestRequestsArePacedByTheConfiguredDelayExceptTheFirst(t *testing.T) {
	h := newHarness(t)
	h.teachers([2]int{teacherA, 3}, [2]int{teacherB, 7}, [2]int{teacherC, 5})

	h.run()

	eq(t, "calls", len(h.ai.calls), 3)
	eq(t, "pauses", h.pauses, []time.Duration{6 * time.Second, 6 * time.Second})
}

func TestLogsCarryCountersAndCodesButNoReviewTextPromptAnswerOrKey(t *testing.T) {
	h := newHarness(t)
	h.teachers([2]int{teacherA, 3}, [2]int{teacherB, 7}, [2]int{teacherC, 5})
	h.ai.answers[teacherC] = func() (Response, error) {
		return validAnswer("STOP", "Синтетический ответ модели со ссылкой https://example.com"), nil
	}
	h.ai.answers[teacherA] = func() (Response, error) { return Response{}, &Failure{Category: FailHTTP, Status: 503} }

	h.run()

	logs := h.logs.String()
	for _, want := range []string{
		"AI summary rejected", "teacher=967103", `code="FORBIDDEN description"`, `provider=gemini outcome=FAILED reason="HTTP 503"`,
		`"AI summaries FAILED"`, "trigger=SCHEDULE", "generated=1", "failed=1", "requests=3", "budgetUsed=3", "budget=10",
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %q:\n%s", want, logs)
		}
	}
	secrets := append([]string{testKey, "Синтетический отзыв", "Синтетический ответ", "https://example.com", "<<<", "Отзывов:"}, h.ai.texts...)
	for _, s := range secrets {
		if strings.Contains(logs, s) {
			t.Errorf("logs carry %q", s)
		}
	}
}

func TestTheJobRunsNightlyAtHalfPastFive(t *testing.T) {
	h := newHarness(t)
	jobs := h.module.Jobs()
	if len(jobs) != 1 || jobs[0].Cron != "0 30 5 * * *" || jobs[0].Name != Job {
		t.Fatalf("jobs = %+v", jobs)
	}
	eq(t, "switch", h.module.Switch(), "AI_SUMMARY_ENABLED")
}

func TestAnEnabledModuleWithoutProxyIsUnavailableAndRunsNothing(t *testing.T) {
	h := newHarness(t)
	h.teachers([2]int{teacherA, 3})
	cfg := testConfig(true)
	cfg.ProxyHost = ""
	m := New(Deps{DB: h.db, Clock: h.clock, Log: slog.New(slog.NewTextHandler(h.logs, nil)), Config: cfg, Holder: holderA,
		Credentials: h.creds, inputs: h.inputs})
	ok, why := m.Available()
	if ok || why != "GEMINI_PROXY_HOST is not set" || !strings.Contains(h.logs.String(), "unavailable") {
		t.Fatalf("available = %v %q", ok, why)
	}
	if err := m.Run(h.ctx); err != nil {
		t.Fatal(err)
	}
	eq(t, "started", h.state().LastStartedAt, (*time.Time)(nil))
	err := m.Admin().StartManual(h.ctx, h.adminID)
	if e := apierr.From(err); e.Status != http.StatusConflict {
		t.Fatalf("start = %v", err)
	}
}
