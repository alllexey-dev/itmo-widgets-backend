package sheets

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// 2032-03-01T21:30Z is already 2032-03-02 in Moscow.
var (
	statsNow      = time.Date(2032, 3, 1, 21, 30, 0, 0, time.UTC)
	statsToday    = jsonx.LocalDate{Year: 2032, Month: 3, Day: 2}
	statsRunSince = time.Date(2032, 3, 1, 21, 0, 0, 0, time.UTC)
)

type statsWorld struct {
	t     *testing.T
	h     *harness
	next  int
	stats ports.SheetRuleStatistics
}

func newStatsWorld(t *testing.T) *statsWorld {
	cfg := testConfig()
	cfg.DailyBudget = 7
	h := newHarness(t, cfg)
	h.clock = clock.At(statsNow)
	m := New(Deps{DB: h.db, Clock: h.clock, Config: cfg, Links: h.links, Analyzer: h.analyzer})
	return &statsWorld{t: t, h: h, stats: m.Statistics()}
}

func (w *statsWorld) sheet(status wire.SheetRuleStatus, attempts int, analyzed *time.Time, lastError *string) {
	var rule, fingerprint, model *string
	if status == wire.SheetRuleStatusReady {
		rule = ptr("{}")
	}
	if analyzed != nil {
		fingerprint, model = ptr(strings.Repeat("a", 64)), ptr("synthetic-model")
	}
	w.h.exec(`INSERT INTO sheet_rules (sheet_id, status, rule, fingerprint, model, attempts, last_error, analyzed_at, updated_at)
		VALUES ($1, $2, CAST($3 AS jsonb), $4, $5, $6, $7, $8, $9)`,
		fmt.Sprintf("synthetic-sheet-%d", w.next), string(status), rule, fingerprint, model, attempts, lastError, analyzed,
		time.Date(2032, 3, 1, 0, 0, 0, 0, time.UTC))
	w.next++
}

func (w *statsWorld) get() ports.SheetRuleStats {
	w.t.Helper()
	out, err := w.stats.Stats(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

func TestStatisticsWithoutSheetsAreZero(t *testing.T) {
	w := newStatsWorld(t)
	s := w.get()
	if !s.Enabled || s.RunningSince != nil || s.Attempts != 0 || s.LastAnalyzedAt != nil || len(s.Errors) != 0 || s.Errors == nil ||
		s.BudgetDay != statsToday || s.BudgetUsed != 0 || s.DailyBudget != 7 {
		t.Errorf("stats %+v", s)
	}
	if len(s.Statuses) != 5 {
		t.Errorf("statuses %v", s.Statuses)
	}
	for status, n := range s.Statuses {
		if n != 0 {
			t.Errorf("%s: %d", status, n)
		}
	}
}

func TestStatisticsCountByStatusWithAttemptsLatestVerdictAndTopFailures(t *testing.T) {
	w := newStatsWorld(t)
	w.sheet(wire.SheetRuleStatusReady, 0, ptr(time.Date(2032, 3, 1, 10, 0, 0, 0, time.UTC)), nil)
	w.sheet(wire.SheetRuleStatusInsufficient, 1, ptr(time.Date(2032, 3, 1, 12, 0, 0, 0, time.UTC)), nil)
	w.sheet(wire.SheetRuleStatusPending, 2, nil, nil)
	w.sheet(wire.SheetRuleStatusRunning, 0, nil, nil)
	failures := []string{"timeout", "timeout", "timeout", "closed", "protocol", "closed", "protocol"}
	for i := 9; i >= 1; i-- {
		failures = append(failures, fmt.Sprintf("e0%d", i))
	}
	for _, f := range failures {
		w.sheet(wire.SheetRuleStatusFailed, 3, nil, ptr(f))
	}
	w.h.exec(`UPDATE sheet_rule_state SET running_since = $1, budget_day = DATE '2032-03-02', budget_used = 4`, statsRunSince)

	s := w.get()

	want := map[wire.SheetRuleStatus]int64{"PENDING": 1, "RUNNING": 1, "READY": 1, "INSUFFICIENT": 1, "FAILED": 16}
	for status, n := range want {
		if s.Statuses[status] != n {
			t.Errorf("%s: %d", status, s.Statuses[status])
		}
	}
	if s.Attempts != 51 || s.LastAnalyzedAt == nil || !s.LastAnalyzedAt.Equal(time.Date(2032, 3, 1, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("attempts %d, last %v", s.Attempts, s.LastAnalyzedAt)
	}
	// Ties go by the code.
	wantErrors := []ports.SheetRuleErrorCount{{Error: "timeout", Sheets: 3}, {Error: "closed", Sheets: 2}, {Error: "protocol", Sheets: 2}}
	for i := 1; i <= 7; i++ {
		wantErrors = append(wantErrors, ports.SheetRuleErrorCount{Error: fmt.Sprintf("e0%d", i), Sheets: 1})
	}
	if !slices.Equal(s.Errors, wantErrors) {
		t.Errorf("errors %v", s.Errors)
	}
	if s.RunningSince == nil || !s.RunningSince.Equal(statsRunSince) || s.BudgetDay != statsToday || s.BudgetUsed != 4 {
		t.Errorf("running %v, budget %v %d", s.RunningSince, s.BudgetDay, s.BudgetUsed)
	}
}

func TestStatisticsBudgetOfAnEarlierMoscowDayIsNotToday(t *testing.T) {
	w := newStatsWorld(t)
	w.h.exec(`UPDATE sheet_rule_state SET budget_day = DATE '2032-03-01', budget_used = 5`)
	if s := w.get(); s.BudgetDay != statsToday || s.BudgetUsed != 0 {
		t.Errorf("budget %v %d", s.BudgetDay, s.BudgetUsed)
	}
}

func TestStatisticsOfAnInvalidConfigurationAreOff(t *testing.T) {
	cfg := testConfig()
	cfg.SocketPath = ""
	m := New(Deps{DB: pgtest.New(t), Clock: clock.At(statsNow), Config: cfg})
	s, err := m.Statistics().Stats(context.Background())
	if err != nil || s.Enabled {
		t.Errorf("stats %+v, %v", s, err)
	}
}
