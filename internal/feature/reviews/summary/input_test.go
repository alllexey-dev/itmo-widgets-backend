package summary

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	inTeacher = 966201
	inOther   = 966202
)

// fakeCopies are the active Reviews copies; fakeCandidates the own reviews reviews lets in; fakeCoaches the sport
// catalog. The filtering of own reviews (verified, not hidden, approved) is reviews' and tested there.
type fakeCopies struct{ rows []ports.ExternalReview }

func (f *fakeCopies) ActiveForTeacher(ctx context.Context, isu int) ([]ports.ExternalReview, error) {
	if err := db.MustTx(ctx); err != nil {
		return nil, err
	}
	var out []ports.ExternalReview
	for _, r := range f.rows {
		if r.TeacherISU == isu {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeCopies) AllActive(ctx context.Context) ([]ports.ExternalReview, error) {
	return f.rows, db.MustTx(ctx)
}

func (f *fakeCopies) ActiveCopy(context.Context, uuid.UUID) (*ports.ExternalReview, error) {
	return nil, nil
}
func (f *fakeCopies) SetScore(context.Context, uuid.UUID, int) error { return nil }
func (f *fakeCopies) ActiveTeacherNames(context.Context, []int) (map[int]string, error) {
	return nil, nil
}

type fakeCandidates struct{ rows []ports.SummaryCandidate }

func (f *fakeCandidates) All(ctx context.Context) ([]ports.SummaryCandidate, error) {
	return f.rows, db.MustTx(ctx)
}

func (f *fakeCandidates) ForTeacher(_ context.Context, isu int) ([]ports.SummaryCandidate, error) {
	var out []ports.SummaryCandidate
	for _, r := range f.rows {
		if r.TeacherISU == isu {
			out = append(out, r)
		}
	}
	return out, nil
}

type fakeCoaches struct{ isus map[int64]bool }

func (f *fakeCoaches) IsCoach(_ context.Context, isu int64) (bool, error) { return f.isus[isu], nil }
func (f *fakeCoaches) CoachISUs(context.Context) ([]int64, error) {
	var out []int64
	for isu := range f.isus {
		out = append(out, isu)
	}
	return out, nil
}

type inputHarness struct {
	t          *testing.T
	ctx        context.Context
	copies     *fakeCopies
	candidates *fakeCandidates
	coaches    *fakeCoaches
	inputs     *Inputs
	n          int
}

func newInputHarness(t *testing.T) *inputHarness {
	h := &inputHarness{t: t, ctx: context.Background(), copies: &fakeCopies{}, candidates: &fakeCandidates{},
		coaches: &fakeCoaches{isus: map[int64]bool{}}}
	h.inputs = h.with(60_000)
	return h
}

func (h *inputHarness) with(maxChars int) *Inputs {
	return &Inputs{db: pgtest.New(h.t), copies: h.copies, candidates: h.candidates, coaches: h.coaches,
		maxReviews: 60, maxChars: maxChars}
}

func day(y, m, d int) *jsonx.LocalDate {
	return &jsonx.LocalDate{Year: y, Month: time.Month(m), Day: d}
}

func (h *inputHarness) copy(isu int, writtenOn *jsonx.LocalDate, beforeYear *int, subject *string, text string) ports.ExternalReview {
	h.n++
	if text == "" {
		text = fmt.Sprintf("Синтетическая копия отзыва %d", h.n)
	}
	r := ports.ExternalReview{ID: uuid.New(), Provider: ports.ReviewProviderReviewsWorkGd, ExternalID: int64(h.n), TeacherISU: isu,
		SubjectTitle: subject, WrittenOn: writtenOn, WrittenBeforeYear: beforeYear, Text: text}
	h.copies.rows = append(h.copies.rows, r)
	return r
}

func (h *inputHarness) own(isu int, submittedAt time.Time, subject *string, text string) ports.SummaryCandidate {
	c := ports.SummaryCandidate{ReviewID: uuid.New(), TeacherISU: isu, SubjectTitle: subject, Text: text, SubmittedAt: submittedAt}
	h.candidates.rows = append(h.candidates.rows, c)
	return c
}

func (h *inputHarness) forTeacher(in *Inputs, isu int) *Input {
	h.t.Helper()
	got, err := in.ForTeacher(h.ctx, isu)
	if err != nil {
		h.t.Fatal(err)
	}
	return got
}

func (h *inputHarness) all() map[int]Input {
	h.t.Helper()
	got, err := h.inputs.All(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	return got
}

func ids(in *Input) []uuid.UUID {
	if in == nil {
		return nil
	}
	out := make([]uuid.UUID, len(in.Reviews))
	for i, r := range in.Reviews {
		out[i] = r.ID
	}
	return out
}

func TestActiveCopiesAndOwnReviewsGoInWithTheApprovedContent(t *testing.T) {
	h := newInputHarness(t)
	c := h.copy(inTeacher, day(2026, 3, 10), nil, ptr("Математика"), "")
	// 2026-02-28T22:30Z is 2026-03-01 in Moscow.
	own := h.own(inTeacher, time.Date(2026, 2, 28, 22, 30, 0, 0, time.UTC), ptr("Одобренный предмет"), "Одобренный синтетический текст")
	before := h.copy(inTeacher, nil, ptr(2024), nil, "")
	h.copy(inOther, day(2026, 5, 1), nil, nil, "")

	in := h.forTeacher(h.inputs, inTeacher)
	if in == nil || in.TeacherISU != inTeacher || in.Count() != 3 {
		t.Fatalf("input = %v", in)
	}
	want := []InputReview{
		{wire.TeacherReviewKindReviews, c.ID, ptr("Математика"), ptr("2026-03"), c.Text},
		{wire.TeacherReviewKindCommunity, own.ReviewID, ptr("Одобренный предмет"), ptr("2026-03"), "Одобренный синтетический текст"},
		{wire.TeacherReviewKindReviews, before.ID, nil, ptr("до 2024"), before.Text},
	}
	eq(t, "reviews", in.Reviews, want)
	all := h.all()
	eq(t, "all", all[inTeacher], *in)
	if _, ok := all[inOther]; ok {
		t.Fatal("a teacher with one review is eligible")
	}
}

func TestATeacherNeedsAtLeastThreeReviews(t *testing.T) {
	h := newInputHarness(t)
	h.copy(inTeacher, day(2026, 1, 1), nil, nil, "")
	h.copy(inTeacher, day(2026, 1, 2), nil, nil, "")
	if h.forTeacher(h.inputs, inTeacher) != nil || len(h.all()) != 0 {
		t.Fatal("two reviews are eligible")
	}
	h.copy(inTeacher, day(2026, 1, 3), nil, nil, "")
	eq(t, "count", h.forTeacher(h.inputs, inTeacher).Count(), 3)
	eq(t, "all count", h.all()[inTeacher].Count(), 3)
}

func TestReviewsGoNewestFirstACopyBeforeAnOwnReviewOfTheSameDateAndUndatedLast(t *testing.T) {
	h := newInputHarness(t)
	undated := h.copy(inTeacher, nil, nil, nil, "")
	older := h.copy(inTeacher, day(2025, 9, 1), nil, nil, "")
	ownSameDay := h.own(inTeacher, time.Date(2026, 9, 10, 9, 0, 0, 0, time.UTC), nil, "Синтетический свой отзыв")
	copySameDay := h.copy(inTeacher, day(2026, 9, 10), nil, nil, "")

	in := h.forTeacher(h.inputs, inTeacher)
	eq(t, "order", ids(in), []uuid.UUID{copySameDay.ID, ownSameDay.ReviewID, older.ID, undated.ID})
	eq(t, "undated", in.Reviews[3].Date, (*string)(nil))
}

func TestTheReviewAndCharacterLimitsKeepTheNewestReviews(t *testing.T) {
	h := newInputHarness(t)
	var copies []uuid.UUID
	for i := range 61 {
		d := jsonx.LocalDate{Year: 2026, Month: 1, Day: 1}.AddDays(i)
		copies = append(copies, h.copy(inTeacher, &d, nil, nil, "").ID)
	}
	limited := h.forTeacher(h.inputs, inTeacher)
	var want []uuid.UUID
	for i := 60; i >= 1; i-- {
		want = append(want, copies[i])
	}
	eq(t, "limited", ids(limited), want)

	narrow := h.with(1000)
	var long []uuid.UUID
	for i := range 4 {
		d := jsonx.LocalDate{Year: 2026, Month: 2, Day: 1}.AddDays(i)
		long = append(long, h.copy(inOther, &d, nil, nil, strings.Repeat("я", 300)).ID)
	}
	eq(t, "narrow", ids(h.forTeacher(narrow, inOther)), []uuid.UUID{long[3], long[2], long[1]})
}

func TestTheHashIsStableAndFollowsTheText(t *testing.T) {
	h := newInputHarness(t)
	h.copy(inTeacher, day(2026, 1, 1), nil, nil, "")
	h.copy(inTeacher, day(2026, 1, 2), nil, nil, "")
	h.copy(inTeacher, day(2026, 1, 3), nil, nil, "")
	h.own(inTeacher, time.Date(2026, 1, 4, 9, 0, 0, 0, time.UTC), nil, "Синтетический свой отзыв")
	first := h.forTeacher(h.inputs, inTeacher).Hash
	if len(first) != 64 || strings.Trim(first, "0123456789abcdef") != "" {
		t.Fatalf("hash = %q", first)
	}
	eq(t, "stable", h.forTeacher(h.inputs, inTeacher).Hash, first)
	eq(t, "all", h.all()[inTeacher].Hash, first)

	h.copies.rows[0].Text = "Изменённый синтетический текст копии"
	edited := h.forTeacher(h.inputs, inTeacher).Hash
	if edited == first {
		t.Fatal("the hash ignores the text")
	}
	h.candidates.rows[0].Text = "Новая одобренная версия отзыва"
	approved := h.forTeacher(h.inputs, inTeacher).Hash
	if approved == edited {
		t.Fatal("the hash ignores a new approved revision")
	}
	h.candidates.rows = nil
	hidden := h.forTeacher(h.inputs, inTeacher)
	if hidden.Count() != 3 || hidden.Hash == approved {
		t.Fatal("the hash ignores a review that left")
	}
}

// A ready summary must survive a change of the provider or the model, so the hash of an input is fixed.
func TestTheHashOfAnInputNamesNoConfiguration(t *testing.T) {
	review := InputReview{Kind: wire.TeacherReviewKindReviews, ID: uuid.MustParse("00000000-0000-4000-8000-000000000001"), Text: "Синтетический отзыв"}
	eq(t, "hash", hashOf([]InputReview{review}, false), "a4fad85205c32ab252e3c5e6498c089614371b0093239edd49fdfb90989c9af1")
}

func TestACoachOfTheSportCatalogGetsTheCoachPromptAndItsOwnHash(t *testing.T) {
	h := newInputHarness(t)
	for d := 1; d <= 3; d++ {
		h.copy(inTeacher, day(2026, 1, d), nil, nil, "")
	}
	academic := h.forTeacher(h.inputs, inTeacher)
	if academic.Coach {
		t.Fatal("not a coach")
	}
	h.coaches.isus[inTeacher] = true
	coach := h.forTeacher(h.inputs, inTeacher)
	if !coach.Coach || !h.all()[inTeacher].Coach || coach.Hash == academic.Hash || h.all()[inTeacher].Hash != coach.Hash {
		t.Fatalf("coach = %v", coach)
	}
}
