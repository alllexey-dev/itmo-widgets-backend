package summary

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

var viewsNow = time.Date(2026, 9, 29, 9, 0, 0, 0, time.UTC)

const (
	vA = 968101 + iota
	vB
	vC
	vD
	vE
)

type viewsHarness struct {
	t     *testing.T
	ctx   context.Context
	views *Views
	logs  *logBuffer
}

func newViewsHarness(t *testing.T) *viewsHarness {
	d := pgtest.New(t)
	logs := &logBuffer{}
	return &viewsHarness{t: t, ctx: context.Background(), logs: logs,
		views: &Views{store: &Store{db: d}, log: slog.New(slog.NewTextHandler(logs, nil))}}
}

type rowSpec struct {
	content    *string
	hidden     bool
	ineligible bool
	confidence wire.SummaryConfidence
	level      wire.SummaryLevel
}

func storedContent(scales []StoredScale) string {
	if scales == nil {
		for _, k := range scaleKinds {
			scales = append(scales, StoredScale{k.kind, wire.SummaryScaleValueMedium, ptr("Причина")})
		}
	}
	data, _ := jsonx.Marshal(StoredSummary{Format: 1, Description: "Синтетическое описание сводки для теста.",
		Pros: []string{"Понятные лекции"}, Cons: []string{"Строгие дедлайны"},
		Tags: []wire.SummaryTag{wire.SummaryTagAutomat, wire.SummaryTagStrictDeadlines}, Scales: scales})
	return string(data)
}

func (h *viewsHarness) row(isu int, spec rowSpec) {
	h.t.Helper()
	if spec.confidence == "" {
		spec.confidence = wire.SummaryConfidenceHigh
	}
	if spec.level == "" {
		spec.level = wire.SummaryLevelMixed
	}
	var inputHash *string
	inputCount := 0
	if !spec.ineligible {
		inputHash, inputCount = ptr(strings.Repeat("b", 64)), 5
	}
	var hiddenAt *time.Time
	if spec.hidden {
		hiddenAt = &viewsNow
	}
	args := []any{isu, inputHash, inputCount, spec.content, hiddenAt, viewsNow}
	sql := `INSERT INTO teacher_summaries (teacher_isu, input_hash, input_count, content, hidden_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6)`
	if spec.content != nil {
		sql = `INSERT INTO teacher_summaries (teacher_isu, input_hash, input_count, content, hidden_at, updated_at,
			content_hash, content_count, level, confidence, model, generated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 4, $8, $9, 'gemini-test-model', $6)`
		args = append(args, strings.Repeat("a", 64), string(spec.level), string(spec.confidence))
	}
	if _, err := h.views.store.db.Q(h.ctx).Exec(h.ctx, sql, args...); err != nil {
		h.t.Fatal(err)
	}
}

func (h *viewsHarness) shown(isu int) *wire.TeacherSummary {
	h.t.Helper()
	s, err := h.views.Shown(h.ctx, isu)
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

func TestAShownSummaryCarriesEveryFieldAndTheScalesInOrder(t *testing.T) {
	h := newViewsHarness(t)
	var scales []StoredScale
	for _, k := range scaleKinds {
		if k.kind == wire.SummaryScaleKindWorkload {
			scales = append(scales, StoredScale{k.kind, wire.SummaryScaleValueNotEnoughData, nil})
		} else {
			scales = append(scales, StoredScale{k.kind, wire.SummaryScaleValueHigh, ptr("Причина " + k.key)})
		}
	}
	h.row(vA, rowSpec{content: ptr(storedContent(scales))})

	s := h.shown(vA)
	if s == nil {
		t.Fatal("not shown")
	}
	eq(t, "count", s.ReviewCount, 4)
	eq(t, "description", s.Description, "Синтетическое описание сводки для теста.")
	eq(t, "pros", s.Pros, []string{"Понятные лекции"})
	eq(t, "cons", s.Cons, []string{"Строгие дедлайны"})
	eq(t, "tags", s.Tags, []wire.SummaryTag{wire.SummaryTagAutomat, wire.SummaryTagStrictDeadlines})
	var kinds []wire.SummaryScaleKind
	for _, sc := range s.Scales {
		kinds = append(kinds, sc.Kind)
	}
	eq(t, "kinds", kinds, []wire.SummaryScaleKind{"EXPLAINS", "ATTITUDE", "FAIRNESS", "STRICTNESS", "WORKLOAD"})
	eq(t, "last", s.Scales[4], wire.TeacherSummaryScale{Kind: wire.SummaryScaleKindWorkload, Value: wire.SummaryScaleValueNotEnoughData})
	eq(t, "first reason", *s.Scales[0].Reason, "Причина explains")
	eq(t, "level", s.Level, wire.SummaryLevelMixed)
	eq(t, "confidence", s.Confidence, wire.SummaryConfidenceHigh)
	eq(t, "generated", s.GeneratedAt, jsonx.NewInstant(viewsNow))
}

func TestHiddenEmptyAndIneligibleRowsShowNothing(t *testing.T) {
	h := newViewsHarness(t)
	h.row(vA, rowSpec{content: ptr(storedContent(nil)), hidden: true})
	h.row(vB, rowSpec{})
	h.row(vC, rowSpec{content: ptr(storedContent(nil)), ineligible: true})
	for _, isu := range []int{vA, vB, vC, vD} {
		if h.shown(isu) != nil {
			t.Fatalf("%d is shown", isu)
		}
	}
}

func TestUnreadableContentShowsNothingAndLogsOnlyTheTeacher(t *testing.T) {
	h := newViewsHarness(t)
	var four []StoredScale
	for _, k := range scaleKinds[:4] {
		four = append(four, StoredScale{k.kind, wire.SummaryScaleValueHigh, ptr("x")})
	}
	h.row(vA, rowSpec{content: ptr("{not json")})
	h.row(vB, rowSpec{content: ptr(`{"format": 2, "description": "x", "pros": [], "cons": [], "tags": [], "scales": []}`)})
	h.row(vC, rowSpec{content: ptr(storedContent(four))})
	for _, isu := range []int{vA, vB, vC} {
		if h.shown(isu) != nil {
			t.Fatalf("%d is shown", isu)
		}
	}
	logs := h.logs.String()
	if strings.Count(logs, "AI summary content unreadable") != 3 || !strings.Contains(logs, "teacher=968103") ||
		strings.Contains(logs, "not json") {
		t.Fatalf("logs = %s", logs)
	}
}

func TestLevelsComeOnlyFromShownConfidentSummariesInTheRequestedOrder(t *testing.T) {
	h := newViewsHarness(t)
	h.row(vA, rowSpec{content: ptr(storedContent(nil)), level: wire.SummaryLevelVeryPositive})
	h.row(vB, rowSpec{content: ptr(storedContent(nil)), confidence: wire.SummaryConfidenceMedium, level: wire.SummaryLevelNegative})
	h.row(vC, rowSpec{content: ptr(storedContent(nil)), confidence: wire.SummaryConfidenceLow})
	h.row(vD, rowSpec{content: ptr(storedContent(nil)), hidden: true})
	h.row(vE, rowSpec{content: ptr(storedContent(nil)), ineligible: true})

	levels, err := h.views.Levels(h.ctx, []int{vE, vB, vD, vC, vA, 968999})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "levels", levels, []wire.TeacherSummaryLevel{{TeacherISU: vB, Level: wire.SummaryLevelNegative},
		{TeacherISU: vA, Level: wire.SummaryLevelVeryPositive}})
}
