package sheets

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestFirstRequestChecksSharingAndFingerprintThenAnalyzesOnce(t *testing.T) {
	h := newHarness(t, testConfig())
	expect(t, h.rule(h.link), wire.SheetRuleStateNone, nil, nil, "")

	response := h.mustRequest(h.link)

	expect(t, response, wire.SheetRuleStateReady, sampleRule(t), &testNow, "")
	expect(t, h.rule(h.link), wire.SheetRuleStateReady, sampleRule(t), &testNow, "")
	if want := []call{{OpFingerprint, testSheet}, {OpAnalyze, testSheet}}; !slices.Equal(h.analyzer.calls, want) {
		t.Errorf("calls %v", h.analyzer.calls)
	}
	if got := h.row(); got != "READY 1... claude-sonnet-5-5 0 true" {
		t.Errorf("row %s", got)
	}
	if h.budgetUsed() != 1 || h.stored().LastError != nil {
		t.Errorf("budget %d, last error %v", h.budgetUsed(), h.stored().LastError)
	}
}

func TestFreshVerdictIsServedWithoutAnalyzerAndLimit(t *testing.T) {
	h := newHarness(t, testConfig())
	h.mustRequest(h.link)
	h.analyzer.reset()
	h.clock.Advance(23 * time.Hour)

	for range 10 {
		if got := h.mustRequest(h.link).Status; got != wire.SheetRuleStateReady {
			t.Fatalf("status %s", got)
		}
	}
	if len(h.analyzer.calls) != 0 {
		t.Errorf("calls %v", h.analyzer.calls)
	}
}

func TestStaleVerdictWithSameStructureIsConfirmedByFingerprint(t *testing.T) {
	h := newHarness(t, testConfig())
	h.mustRequest(h.link)
	h.analyzer.reset()
	h.clock.Advance(25 * time.Hour)

	expect(t, h.mustRequest(h.link), wire.SheetRuleStateReady, sampleRule(t), &testNow, "")
	if ops := h.analyzer.ops(); !slices.Equal(ops, []Op{OpFingerprint}) {
		t.Errorf("ops %v", ops)
	}
	if h.budgetUsed() != 1 || !h.stored().CheckedAt.Equal(h.clock.Now()) {
		t.Errorf("budget %d, checked %v", h.budgetUsed(), h.stored().CheckedAt)
	}
}

func TestChangedStructureDropsOldRuleAndAsksForNewOne(t *testing.T) {
	h := newHarness(t, testConfig())
	h.mustRequest(h.link)
	h.analyzer.reset()
	h.clock.Advance(25 * time.Hour)
	changed := with(sampleRule(t), "summary", "Новая")
	h.analyzer.fingerprint = func() Result { return Result{Fingerprint: fp2} }
	h.analyzer.analyze = func() Result { return Result{Fingerprint: fp2, Rule: changed} }

	now := h.clock.Now()
	expect(t, h.mustRequest(h.link), wire.SheetRuleStateReady, changed, &now, "")
	if ops := h.analyzer.ops(); !slices.Equal(ops, []Op{OpFingerprint, OpAnalyze}) {
		t.Errorf("ops %v", ops)
	}
	if fp := h.stored().Fingerprint; fp == nil || *fp != fp2 {
		t.Errorf("fingerprint %v", fp)
	}

	h.clock.Advance(25 * time.Hour)
	h.analyzer.fingerprint = func() Result { return Result{Fingerprint: fp1} }
	h.analyzer.analyze = func() Result { return Result{Failure: statusModelFailed} }
	expect(t, h.mustRequest(h.link), wire.SheetRuleStatePending, nil, nil, "model_failed")
	if got := h.row(); got != "PENDING null null 1 false" {
		t.Errorf("the rule of the old structure stays: %s", got)
	}
}

func TestFailedCheckOfStoredVerdictKeepsItAndSpendsNothing(t *testing.T) {
	h := newHarness(t, testConfig())
	h.mustRequest(h.link)
	h.clock.Advance(25 * time.Hour)
	h.analyzer.fingerprint = func() Result { return Result{Failure: statusNetwork} }

	expect(t, h.mustRequest(h.link), wire.SheetRuleStateReady, sampleRule(t), &testNow, "")
	if got := h.row(); got != "READY 1... claude-sonnet-5-5 0 true" {
		t.Errorf("row %s", got)
	}
	if e := h.stored().LastError; e == nil || *e != "network" || h.budgetUsed() != 1 {
		t.Errorf("last error %v, budget %d", e, h.budgetUsed())
	}
}

func TestFailedAttemptsAreRetriedUpToTheLimitAndADayLaterAgain(t *testing.T) {
	h := newHarness(t, testConfig())
	h.analyzer.analyze = func() Result { return Result{Failure: statusNetwork} }

	expect(t, h.mustRequest(h.link), wire.SheetRuleStatePending, nil, nil, "network")
	if ops := h.analyzer.ops(); !slices.Equal(ops, []Op{OpFingerprint, OpAnalyze}) {
		t.Errorf("once per run: %v", ops)
	}
	h.tickAfter(time.Minute)
	if got := h.row(); got != "PENDING null null 2 false" {
		t.Errorf("row %s", got)
	}
	h.tickAfter(time.Minute)
	expect(t, h.rule(h.link), wire.SheetRuleStateFailed, nil, nil, "network")
	if h.stored().Attempts != 3 {
		t.Errorf("attempts %d", h.stored().Attempts)
	}
	h.tickAfter(time.Minute)
	if len(h.analyzer.calls) != 6 {
		t.Errorf("a failed sheet is retried by the tick: %v", h.analyzer.ops())
	}

	if got := h.mustRequest(h.link).Status; got != wire.SheetRuleStateFailed {
		t.Errorf("again the same day: %s", got)
	}
	h.analyzer.analyze = func() Result { return Result{Fingerprint: fp1, Rule: sampleRule(t)} }
	h.clock.Advance(25 * time.Hour)
	if got := h.mustRequest(h.link).Status; got != wire.SheetRuleStateReady {
		t.Errorf("a day later: %s", got)
	}
}

func TestClosedSheetFailsAtOnceWithoutBudget(t *testing.T) {
	h := newHarness(t, testConfig())
	h.analyzer.fingerprint = func() Result { return Result{Failure: statusClosed} }

	expect(t, h.mustRequest(h.link), wire.SheetRuleStateFailed, nil, nil, "closed")
	if ops := h.analyzer.ops(); !slices.Equal(ops, []Op{OpFingerprint}) || h.budgetUsed() != 0 {
		t.Errorf("ops %v, budget %d", ops, h.budgetUsed())
	}
}

func TestInsufficientWorkbookKeepsItsFingerprint(t *testing.T) {
	h := newHarness(t, testConfig())
	h.analyzer.analyze = func() Result { return Result{Failure: statusInsufficient} }

	expect(t, h.mustRequest(h.link), wire.SheetRuleStateInsufficient, nil, &testNow, "insufficient")
	if got := h.row(); got != "INSUFFICIENT 1... claude-sonnet-5-5 0 false" {
		t.Errorf("row %s", got)
	}
	h.analyzer.reset()
	h.clock.Advance(25 * time.Hour)

	expect(t, h.mustRequest(h.link), wire.SheetRuleStateInsufficient, nil, &testNow, "insufficient")
	if ops := h.analyzer.ops(); !slices.Equal(ops, []Op{OpFingerprint}) {
		t.Errorf("ops %v", ops)
	}
}

func TestInvalidRuleCostsAnAttemptAndIsNeverStored(t *testing.T) {
	h := newHarness(t, testConfig())
	h.analyzer.analyze = func() Result { return Result{Fingerprint: fp1, Rule: with(sampleRule(t), "examples", "B4")} }

	expect(t, h.mustRequest(h.link), wire.SheetRuleStatePending, nil, nil, "invalid_rule")
	if got := h.row(); got != "PENDING null null 1 false" {
		t.Errorf("row %s", got)
	}
}

func TestBusyAnalyzerDefersWithoutAttemptAndTickResumes(t *testing.T) {
	h := newHarness(t, testConfig())
	h.analyzer.fingerprint = func() Result { return Result{Failure: statusBusy} }
	expect(t, h.mustRequest(h.link), wire.SheetRuleStatePending, nil, nil, "busy")
	if h.stored().Attempts != 0 {
		t.Errorf("attempts %d", h.stored().Attempts)
	}

	h.analyzer.fingerprint = func() Result { return Result{Fingerprint: fp1} }
	h.tickAfter(time.Minute)
	if got := h.rule(h.link).Status; got != wire.SheetRuleStateReady {
		t.Errorf("status %s", got)
	}
}

func TestDayBudgetHoldsAnalysesUntilNextMoscowDay(t *testing.T) {
	h := newHarness(t, testConfig())
	var sheets []uuid.UUID
	for i := range 4 {
		id := uuid.New()
		h.shared(id, "sheet-"+string(rune('1'+i)))
		sheets = append(sheets, id)
	}
	for _, id := range sheets[:3] {
		if got := h.mustRequest(id).Status; got != wire.SheetRuleStateReady {
			t.Fatalf("status %s", got)
		}
	}

	expect(t, h.mustRequest(sheets[3]), wire.SheetRuleStatePending, nil, nil, "budget_exhausted")
	if len(h.analyzer.calls) != 6 {
		t.Errorf("asked without budget: %v", h.analyzer.ops())
	}
	// 2026-09-24T21:00Z is midnight in Moscow.
	h.clock.Set(time.Date(2026, 9, 24, 21, 0, 0, 0, time.UTC))
	h.tickAfter(0)
	if got := h.rule(sheets[3]).Status; got != wire.SheetRuleStateReady || h.budgetUsed() != 1 {
		t.Errorf("status %s, budget %d", got, h.budgetUsed())
	}
}

func TestPerUserLimitCountsOnlyRequestsThatQueue(t *testing.T) {
	h := newHarness(t, testConfig())
	var sheets []uuid.UUID
	for i := range 6 {
		id := uuid.New()
		h.shared(id, "limit-"+string(rune('1'+i)))
		sheets = append(sheets, id)
	}
	h.analyzer.fingerprint = func() Result { return Result{Failure: statusClosed} }
	for _, id := range sheets[:5] {
		h.mustRequest(id)
	}
	for range 3 {
		h.mustRequest(sheets[0])
	}

	_, err := h.request(sheets[5])
	expectCode(t, err, http.StatusTooManyRequests, "Too many sheet analyses, try again later")
	other := uuid.New()
	h.links.show(other, sheets[5], wire.LinkVisibilityAll, googleSheetURL("limit-6"))
	out, err := h.m.s.request(context.Background(), other, sheets[5])
	if err != nil || out.Status != wire.SheetRuleStateFailed {
		t.Errorf("another user is not limited: %+v, %v", out, err)
	}
}

func TestSheetThatStoppedBeingSharedNeverReachesAnalyzer(t *testing.T) {
	h := newHarness(t, testConfig())
	h.links.notShared[googleSheetURL(testSheet)] = true

	expect(t, h.mustRequest(h.link), wire.SheetRuleStateFailed, nil, nil, "not_shared")
	if len(h.analyzer.calls) != 0 {
		t.Errorf("calls %v", h.analyzer.calls)
	}
}

func TestLinksTheCallerDoesNotSeeAreNotFoundAndOtherLinksConflict(t *testing.T) {
	h := newHarness(t, testConfig())
	hidden, private, other := uuid.New(), uuid.New(), uuid.New()
	h.links.show(h.viewer, private, wire.LinkVisibilityPrivate, googleSheetURL(testSheet))
	h.links.show(h.viewer, other, wire.LinkVisibilityAll, "https://example.org/scores")
	ctx := context.Background()
	for _, id := range []uuid.UUID{hidden, private} {
		_, err := h.m.s.rule(ctx, h.viewer, id)
		expectCode(t, err, http.StatusNotFound, "Link not found")
		_, err = h.request(id)
		expectCode(t, err, http.StatusNotFound, "Link not found")
	}
	_, err := h.request(other)
	expectCode(t, err, http.StatusConflict, "not_a_google_sheet")
	_, err = h.m.s.rule(ctx, h.viewer, other)
	expectCode(t, err, http.StatusConflict, "not_a_google_sheet")
	var rows int
	if err := h.db.Pool().QueryRow(ctx, `SELECT count(*) FROM sheet_rules`).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("rows %d, %v", rows, err)
	}
	if len(h.analyzer.calls) != 0 {
		t.Errorf("calls %v", h.analyzer.calls)
	}
}

func TestDisabledFeatureRefusesRequestsBeforeAnythingElse(t *testing.T) {
	cfg := testConfig()
	cfg.Enabled = false
	h := newHarness(t, cfg)
	_, err := h.request(uuid.New())
	expectCode(t, err, http.StatusConflict, "sheet_rules_disabled")
	if got := h.rule(h.link).Status; got != wire.SheetRuleStateNone {
		t.Errorf("status %s", got)
	}
	h.exec(`INSERT INTO sheet_rules (sheet_id, status, requested_at, updated_at) VALUES ($1, 'PENDING', $2, $2)`, testSheet, testNow)
	h.tickAfter(time.Minute)
	if len(h.analyzer.calls) != 0 {
		t.Errorf("calls %v", h.analyzer.calls)
	}
}

func TestInvalidEnabledConfigurationBehavesAsOff(t *testing.T) {
	for name, mutate := range map[string]func(c *config.SheetRules){
		"relative socket": func(c *config.SheetRules) { c.SocketPath = "run/sheet-analyzer.sock" },
		"no socket":       func(c *config.SheetRules) { c.SocketPath = "" },
		"no budget":       func(c *config.SheetRules) { c.DailyBudget = 0 },
		"budget too high": func(c *config.SheetRules) { c.DailyBudget = 10_001 },
		"model":           func(c *config.SheetRules) { c.Model = "Claude" },
		"user limit":      func(c *config.SheetRules) { c.UserRequestsPerHour = 0 },
		"staleness":       func(c *config.SheetRules) { c.StaleAfter = 59 * time.Second },
		"attempts":        func(c *config.SheetRules) { c.MaxAttempts = 11 },
		"analyze timeout": func(c *config.SheetRules) { c.AnalyzeTimeout = 420 * time.Second },
	} {
		cfg := testConfig()
		mutate(&cfg)
		if validate(cfg) == nil {
			t.Errorf("%s: accepted", name)
		}
		m := New(Deps{Config: cfg, Links: &fakeLinks{}})
		if m.s.enabled || m.j.enabled || m.stats.enabled {
			t.Errorf("%s: the module is on", name)
		}
	}
	if err := validate(testConfig()); err != nil {
		t.Error(err)
	}
	off := config.SheetRules{Model: "claude-sonnet-5-5", UserRequestsPerHour: 5, StaleAfter: 24 * time.Hour, MaxAttempts: 3,
		FingerprintTimeout: 120 * time.Second, AnalyzeTimeout: 480 * time.Second}
	if err := validate(off); err != nil {
		t.Errorf("the production defaults: %v", err)
	}
}

func TestHeldLeaseWaitsAndExpiredOneIsTakenOver(t *testing.T) {
	h := newHarness(t, testConfig())
	// A Kotlin run holds the lease without a holder: it is free once running_since is older than the stale lease.
	h.exec(`UPDATE sheet_rule_state SET running_since = $1`, testNow)
	expect(t, h.mustRequest(h.link), wire.SheetRuleStatePending, nil, nil, "")
	if len(h.analyzer.calls) != 0 {
		t.Errorf("calls %v", h.analyzer.calls)
	}
	h.tickAfter(leaseTTL)
	if len(h.analyzer.calls) != 0 {
		t.Errorf("a held lease was taken: %v", h.analyzer.ops())
	}
	h.tickAfter(time.Second)
	if got := h.rule(h.link).Status; got != wire.SheetRuleStateReady {
		t.Errorf("status %s", got)
	}

	// Another instance holds the lease until it expires; its run left the sheet RUNNING and then went away.
	h.clock.Advance(48 * time.Hour)
	h.exec(`UPDATE sheet_rules SET status = 'RUNNING'`)
	h.exec(`UPDATE sheet_rule_state SET running_since = $1, lease_holder = 'other-node', lease_expires_at = $2`,
		h.clock.Now(), h.clock.Now().Add(time.Minute))
	h.analyzer.reset()
	h.tickAfter(time.Minute)
	if len(h.analyzer.calls) != 0 || h.rule(h.link).Status != wire.SheetRuleStateRunning {
		t.Errorf("a held lease was taken: %v", h.analyzer.ops())
	}
	h.tickAfter(time.Second)
	if ops := h.analyzer.ops(); !slices.Equal(ops, []Op{OpFingerprint}) {
		t.Errorf("the verdict does not survive the run that went away: %v", ops)
	}
	if got := h.rule(h.link).Status; got != wire.SheetRuleStateReady {
		t.Errorf("status %s", got)
	}
	var holder *string
	if err := h.db.Pool().QueryRow(context.Background(), `SELECT lease_holder FROM sheet_rule_state`).Scan(&holder); err != nil || holder != nil {
		t.Errorf("the lease is not released: %v, %v", holder, err)
	}
}

func TestLostLeaderLeaseStopsBeforeTheAnalyzer(t *testing.T) {
	h := newHarness(t, testConfig())
	h.lease.lost = true
	expect(t, h.mustRequest(h.link), wire.SheetRuleStatePending, nil, nil, "")
	if len(h.analyzer.calls) != 0 {
		t.Errorf("calls %v", h.analyzer.calls)
	}

	// The lease goes while the fingerprint is on its way: the sheet waits again as it was, without an attempt.
	h.lease.lost = false
	h.analyzer.fingerprint = func() Result {
		h.lease.mu.Lock()
		h.lease.lost = true
		h.lease.mu.Unlock()
		return Result{Fingerprint: fp1}
	}
	h.tickAfter(time.Minute)
	if ops := h.analyzer.ops(); !slices.Equal(ops, []Op{OpFingerprint}) {
		t.Errorf("ops %v", ops)
	}
	if got := h.row(); got != "PENDING null null 0 false" || h.budgetUsed() != 0 {
		t.Errorf("row %s, budget %d", got, h.budgetUsed())
	}
}
