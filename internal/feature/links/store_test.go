package links

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// rows writes links and revisions straight through the store, as the Kotlin persistence tests persisted entities.
type rows struct {
	t  *testing.T
	w  *world
	st *store
}

type linkOpts struct {
	subject    int64
	period     string
	category   wire.LinkCategory
	visibility wire.LinkVisibility
	score      int
	hidden     bool
	title      *string
}

const testFlow = int64(7002)

func (r rows) link(owner *ports.User, o linkOpts) link {
	r.t.Helper()
	if o.subject == 0 {
		o.subject = testSubject
	}
	if o.period == "" {
		o.period = testPeriod
	}
	if o.category == "" {
		o.category = wire.LinkCategoryMaterials
	}
	if o.visibility == "" {
		o.visibility = wire.LinkVisibilityAll
	}
	id := uuid.New()
	url := "https://example.org/" + id.String()
	l := link{ID: id, OwnerID: owner.ID, SubjectID: o.subject, SubjectName: "Предмет", PeriodKey: o.period,
		Category: o.category, URL: url, NormalizedURL: url, Title: o.title, Visibility: o.visibility, Score: o.score,
		CreatedAt: testNow, UpdatedAt: testNow}
	if o.visibility == wire.LinkVisibilityFlow {
		l.FlowID = ptr(testFlow)
	}
	if o.hidden {
		l.HiddenAt = ptr(testNow)
	}
	if err := r.st.insertLink(context.Background(), l); err != nil {
		r.t.Fatal(err)
	}
	return l
}

func (r rows) revision(l link, number int, status wire.LinkRevisionStatus, url string, submitted time.Time) revision {
	r.t.Helper()
	if url == "" {
		url = l.URL
	}
	if submitted.IsZero() {
		submitted = testNow
	}
	rev := revision{ID: uuid.New(), LinkID: l.ID, Number: number, Category: l.Category, URL: url, NormalizedURL: url,
		Title: l.Title, Visibility: l.Visibility, FlowID: l.FlowID, Status: status, SubmittedAt: submitted}
	if status != wire.LinkRevisionStatusPending {
		rev.DecidedAt = &submitted
	}
	if err := r.st.insertRevision(context.Background(), rev); err != nil {
		r.t.Fatal(err)
	}
	return rev
}

func newRows(t *testing.T) (rows, *world) {
	w := newWorld(t)
	return rows{t: t, w: w, st: w.m.s.st}, w
}

func linkIDs(ls []link) []uuid.UUID {
	out := []uuid.UUID{}
	for _, l := range ls {
		out = append(out, l.ID)
	}
	return out
}

func TestLinksStoreRevisionsResolveTheLatestAndLatestApprovedContentAndCountDailySubmissions(t *testing.T) {
	r, w := newRows(t)
	ctx := context.Background()
	owner := w.user()
	l := r.link(owner, linkOpts{})
	r.revision(l, 1, wire.LinkRevisionStatusApproved, "https://example.org/first", time.Time{})
	r.revision(l, 2, wire.LinkRevisionStatusRejected, "https://example.org/rejected", time.Time{})
	third := r.revision(l, 3, wire.LinkRevisionStatusApproved, "https://example.org/third", time.Time{})
	pending := r.revision(l, 4, wire.LinkRevisionStatusPending, "https://example.org/pending", testNow.Add(time.Minute))
	other := r.link(owner, linkOpts{})
	r.revision(other, 1, wire.LinkRevisionStatusPending, "", testNow.Add(-day))

	stored, _ := r.st.findLink(ctx, l.ID)
	if stored.Title != nil || stored.Category != wire.LinkCategoryMaterials || stored.Visibility != wire.LinkVisibilityAll {
		t.Fatalf("stored = %+v", stored)
	}
	if got, _ := r.st.latest(ctx, l.ID); got.ID != pending.ID {
		t.Fatal("latest")
	}
	if got, _ := r.st.latestApproved(ctx, l.ID); got.ID != third.ID || got.URL != "https://example.org/third" {
		t.Fatal("latest approved")
	}
	if got, _ := r.st.pending(ctx, l.ID); got.ID != pending.ID {
		t.Fatal("pending")
	}
	if got, _ := r.st.latestApproved(ctx, other.ID); got != nil {
		t.Fatal("approved of other")
	}
	if got, _ := r.st.pending(ctx, uuid.New()); got != nil {
		t.Fatal("pending of nothing")
	}
	for _, tc := range []struct {
		since time.Time
		want  int64
	}{{testNow.Add(-day), 5}, {testNow, 4}, {testNow.Add(time.Second), 1}} {
		if got, _ := r.st.countByOwnerSince(ctx, owner.ID, tc.since); got != tc.want {
			t.Fatalf("since %v: %d", tc.since, got)
		}
	}
	if got, _ := r.st.findOwned(ctx, owner.ID, testSubject, testPeriod); !slices.Equal(linkIDs(got), []uuid.UUID{l.ID, other.ID}) &&
		!slices.Equal(linkIDs(got), []uuid.UUID{other.ID, l.ID}) {
		t.Fatalf("owned = %v", linkIDs(got))
	}
	if got, _ := r.st.findOwned(ctx, owner.ID, testSubject, "2025-2"); len(got) != 0 {
		t.Fatal("owned of another period")
	}
	if err := w.db.InTx(ctx, func(ctx context.Context) error {
		if ok, err := r.st.lockLink(ctx, l.ID); err != nil || !ok {
			t.Fatalf("lock: %v %v", ok, err)
		}
		if ok, err := r.st.lockLink(ctx, uuid.New()); err != nil || ok {
			t.Fatalf("lock of nothing: %v %v", ok, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestLinksStoreVotesSumPerLinkAndADeletedLinkTakesItsRevisionsVotesAndPins(t *testing.T) {
	r, w := newRows(t)
	ctx := context.Background()
	owner, voter := w.user(), w.user()
	l := r.link(owner, linkOpts{})
	r.revision(l, 1, wire.LinkRevisionStatusApproved, "", time.Time{})
	if err := r.st.insertVote(ctx, l.ID, voter.ID, -1, testNow); err != nil {
		t.Fatal(err)
	}
	if err := r.st.insertVote(ctx, l.ID, owner.ID, 1, testNow); err != nil {
		t.Fatal(err)
	}
	if err := r.st.savePin(ctx, voter.ID, testSubject, testPeriod, l.ID); err != nil {
		t.Fatal(err)
	}

	sum := func(id uuid.UUID) int {
		n, err := r.st.sumVotes(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if sum(l.ID) != 0 {
		t.Fatal("sum")
	}
	_ = r.st.deleteVote(ctx, l.ID, owner.ID)
	if sum(l.ID) != -1 || sum(uuid.New()) != 0 {
		t.Fatal("sum after delete")
	}
	if pin, _ := r.st.findPin(ctx, voter.ID, testSubject, testPeriod); *pin != l.ID {
		t.Fatal("pin")
	}

	if err := r.st.deleteLink(ctx, l.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.st.latest(ctx, l.ID); got != nil {
		t.Fatal("revisions stay")
	}
	if sum(l.ID) != 0 {
		t.Fatal("votes stay")
	}
	if pin, _ := r.st.findPin(ctx, voter.ID, testSubject, testPeriod); pin != nil {
		t.Fatal("pin stays")
	}
}

func TestLinksStoreVisibleCandidatesAreSharedNotHiddenLinksWithApprovedContent(t *testing.T) {
	r, w := newRows(t)
	ctx := context.Background()
	owner := w.user()
	shared := r.link(owner, linkOpts{visibility: wire.LinkVisibilityFlow})
	r.revision(shared, 1, wire.LinkRevisionStatusApproved, "", time.Time{})
	public := r.link(owner, linkOpts{})
	r.revision(public, 1, wire.LinkRevisionStatusApproved, "", time.Time{})
	r.revision(public, 2, wire.LinkRevisionStatusPending, "", time.Time{})
	r.revision(r.link(owner, linkOpts{}), 1, wire.LinkRevisionStatusPending, "", time.Time{})
	r.revision(r.link(owner, linkOpts{}), 1, wire.LinkRevisionStatusRejected, "", time.Time{})
	r.revision(r.link(owner, linkOpts{visibility: wire.LinkVisibilityPrivate}), 1, wire.LinkRevisionStatusApproved, "", time.Time{})
	r.revision(r.link(owner, linkOpts{hidden: true}), 1, wire.LinkRevisionStatusApproved, "", time.Time{})
	r.revision(r.link(owner, linkOpts{period: "2025-2"}), 1, wire.LinkRevisionStatusApproved, "", time.Time{})

	got, err := r.st.findVisibleCandidates(ctx, testSubject, testPeriod)
	if err != nil || !sameSet(linkIDs(got), []uuid.UUID{shared.ID, public.ID}) {
		t.Fatalf("candidates = %v %v", linkIDs(got), err)
	}
	if a, _ := r.st.latestApproved(ctx, shared.ID); *a.FlowID != testFlow {
		t.Fatal("flow of the approved revision")
	}
	if a, _ := r.st.latestApproved(ctx, public.ID); a.FlowID != nil {
		t.Fatal("flow of a public revision")
	}
}

func TestLinksStorePreviousLinksAreApprovedPublicLinksOfAllowedCategoriesFromEarlierPeriodsByScore(t *testing.T) {
	r, w := newRows(t)
	ctx := context.Background()
	owner := w.user()
	approved := func(o linkOpts) link {
		l := r.link(owner, o)
		r.revision(l, 1, wire.LinkRevisionStatusApproved, "", time.Time{})
		return l
	}
	best := approved(linkOpts{period: "2025-2", category: wire.LinkCategoryNotes, score: 9})
	older := approved(linkOpts{period: "2024-1", category: wire.LinkCategoryExam, score: 3})
	low := approved(linkOpts{period: "2025-1", category: wire.LinkCategoryMaterials, score: -1})
	approved(linkOpts{period: "2025-2", category: wire.LinkCategoryChat, score: 20})
	approved(linkOpts{period: "2025-2", category: wire.LinkCategoryScores, score: 20})
	approved(linkOpts{period: "2026-1", category: wire.LinkCategoryNotes, score: 20})
	approved(linkOpts{period: "2026-2", category: wire.LinkCategoryNotes, score: 20})
	r.revision(r.link(owner, linkOpts{period: "2025-2", category: wire.LinkCategoryNotes, score: 20}), 1,
		wire.LinkRevisionStatusPending, "", time.Time{})
	approved(linkOpts{period: "2025-2", category: wire.LinkCategoryNotes, score: 20, visibility: wire.LinkVisibilityFlow})
	approved(linkOpts{period: "2025-2", category: wire.LinkCategoryNotes, score: 20, hidden: true})
	approved(linkOpts{subject: 43, period: "2025-2", category: wire.LinkCategoryNotes, score: 20})

	for _, tc := range []struct {
		period string
		limit  int
		want   []uuid.UUID
	}{
		{testPeriod, 10, []uuid.UUID{best.ID, older.ID, low.ID}},
		{testPeriod, 2, []uuid.UUID{best.ID, older.ID}},
		{"2025-1", 10, []uuid.UUID{older.ID}},
	} {
		got, err := r.st.findPrevious(ctx, testSubject, tc.period, previousYears, tc.limit)
		if err != nil || !slices.Equal(linkIDs(got), tc.want) {
			t.Fatalf("previous %s %d = %v %v", tc.period, tc.limit, linkIDs(got), err)
		}
	}
}

func TestLinksStoreCountsByOwnerStatus(t *testing.T) {
	r, w := newRows(t)
	ctx := context.Background()
	owner := w.user()
	r.link(owner, linkOpts{visibility: wire.LinkVisibilityPrivate})
	r.revision(r.link(owner, linkOpts{}), 1, wire.LinkRevisionStatusPending, "", time.Time{})
	r.revision(r.link(owner, linkOpts{}), 1, wire.LinkRevisionStatusRejected, "", time.Time{})
	r.revision(r.link(owner, linkOpts{}), 1, wire.LinkRevisionStatusApproved, "", time.Time{})
	r.revision(r.link(owner, linkOpts{hidden: true}), 1, wire.LinkRevisionStatusApproved, "", time.Time{})
	a := w.m.Admin()

	got, err := a.CountByOwnerStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, c := range got {
		counts[c.Label] = c.Total
	}
	want := map[string]int64{"PRIVATE": 1, "PENDING": 1, "REJECTED": 1, "PUBLISHED": 1, "HIDDEN": 1}
	if len(counts) != len(want) {
		t.Fatalf("counts = %v", counts)
	}
	for k, v := range want {
		if counts[k] != v {
			t.Fatalf("counts = %v", counts)
		}
	}
	if n, _ := a.CountByOwner(ctx, owner.ID); n != 5 {
		t.Fatalf("by owner = %d", n)
	}
	days, err := a.CountCreatedPerDay(ctx, testNow.Add(-day), "Europe/Moscow")
	if err != nil || len(days) != 1 || days[0] != (ports.LabelCount{Label: "2026-09-22", Total: 5}) {
		t.Fatalf("per day = %v %v", days, err)
	}
}
