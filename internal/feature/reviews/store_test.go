package reviews

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const storedText = "Синтетический отзыв о преподавателе для теста"

type rowOpts struct {
	verification wire.ReviewVerification
	dueAt        *time.Time
	flowID       *int64
	hiddenAt     *time.Time
	subject      string
}

// insertReview writes a review row directly, as the Kotlin persistence tests persist entities.
func (e *env) insertReview(author ports.User, isu int, o rowOpts) uuid.UUID {
	e.t.Helper()
	if o.verification == "" {
		o.verification = wire.ReviewVerificationPending
	}
	if o.verification == wire.ReviewVerificationPending && o.dueAt == nil {
		o.dueAt = ptr(testNow.Add(24 * time.Hour))
	}
	if o.verification != wire.ReviewVerificationPending {
		o.dueAt = nil
	}
	var basis *wire.ReviewVerificationBasis
	if o.verification == wire.ReviewVerificationVerified {
		basis = ptr(wire.ReviewVerificationBasisISUFlow)
		if o.flowID == nil {
			o.flowID = ptr(int64(93724))
		}
	}
	if o.subject == "" {
		o.subject = "Синтетический предмет"
	}
	id := uuid.New()
	e.exec(`INSERT INTO teacher_reviews (id, author_id, teacher_isu, subject_title, text, hidden_at, verification,
		verified_basis, verified_flow_id, verification_due_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11)`,
		id, author.ID, isu, o.subject, storedText, o.hiddenAt, o.verification, basis, o.flowID, o.dueAt, testNow)
	return id
}

func (e *env) insertRevision(reviewID uuid.UUID, number int, status wire.ReviewRevisionStatus, submittedAt time.Time, txt string) uuid.UUID {
	e.t.Helper()
	var decided *time.Time
	if status != wire.ReviewRevisionStatusPending {
		decided = &submittedAt
	}
	id := uuid.New()
	e.exec(`INSERT INTO teacher_review_revisions (id, review_id, number, subject_title, text, status, submitted_at, decided_at)
		VALUES ($1, $2, $3, 'Одобренный предмет', $4, $5, $6, $7)`, id, reviewID, number, txt, status, submittedAt, decided)
	return id
}

func TestLocksFindOnlyTheAuthorsOwnReview(t *testing.T) {
	e := newEnv(t)
	author, other := e.user(), e.user()
	id := e.insertReview(author, teacher, rowOpts{})
	e.insertReview(other, otherTeacher, rowOpts{})

	err := e.db.InTx(e.ctx(), func(ctx context.Context) error {
		for _, c := range []struct {
			got  func() (bool, error)
			want bool
		}{
			{func() (bool, error) { return e.s.store.lockOf(ctx, author.ID, teacher) }, true},
			{func() (bool, error) { return e.s.store.lockOf(ctx, other.ID, teacher) }, false},
			{func() (bool, error) { return e.s.store.lockOf(ctx, author.ID, otherTeacher) }, false},
			{func() (bool, error) { return e.s.store.lockByID(ctx, id) }, true},
			{func() (bool, error) { return e.s.store.lockByID(ctx, uuid.New()) }, false},
		} {
			if got, err := c.got(); err != nil || got != c.want {
				t.Errorf("lock %t, want %t (%v)", got, c.want, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := e.s.store.reviewOf(e.ctx(), author.ID, teacher); r == nil || r.ID != id || r.AuthorISU != author.ISU {
		t.Fatalf("review %+v", r)
	}
}

func TestPublishedForNeedsAnApprovedRevisionOfAReviewThatIsNotHidden(t *testing.T) {
	e := newEnv(t)
	pending := e.insertReview(e.user(), teacher, rowOpts{})
	e.insertRevision(pending, 1, wire.ReviewRevisionStatusPending, testNow, storedText)
	rejected := e.insertReview(e.user(), teacher, rowOpts{})
	e.insertRevision(rejected, 1, wire.ReviewRevisionStatusRejected, testNow, storedText)
	hidden := e.insertReview(e.user(), otherTeacher, rowOpts{hiddenAt: &testNow})
	e.insertRevision(hidden, 1, wire.ReviewRevisionStatusApproved, testNow, storedText)
	published := func(isu int) bool {
		ok, err := e.s.store.publishedFor(e.ctx(), isu)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	if published(teacher) || published(otherTeacher) {
		t.Fatal("published")
	}
	e.insertRevision(rejected, 2, wire.ReviewRevisionStatusApproved, testNow, storedText)
	if !published(teacher) {
		t.Fatal("not published")
	}
}

func TestRevisionsResolveTheLatestContentAndCountTheAuthorsSubmissions(t *testing.T) {
	e := newEnv(t)
	author := e.user()
	id := e.insertReview(author, teacher, rowOpts{})
	e.insertRevision(id, 1, wire.ReviewRevisionStatusApproved, testNow.Add(-48*time.Hour), storedText)
	approved := e.insertRevision(id, 2, wire.ReviewRevisionStatusApproved, testNow.Add(-time.Hour), storedText)
	pending := e.insertRevision(id, 3, wire.ReviewRevisionStatusPending, testNow, storedText)
	other := e.insertReview(author, otherTeacher, rowOpts{})
	otherLatest := e.insertRevision(other, 1, wire.ReviewRevisionStatusRejected, testNow.Add(-time.Minute), storedText)
	e.insertRevision(e.insertReview(e.user(), teacher, rowOpts{}), 1, wire.ReviewRevisionStatusPending, testNow, storedText)
	st, ctx := e.s.store, e.ctx()

	latest, _ := st.latest(ctx, id)
	shown, _ := st.latestApproved(ctx, id)
	open, _ := st.pending(ctx, id)
	none, _ := st.latestApproved(ctx, other)
	if latest.ID != pending || shown.ID != approved || open.ID != pending || none != nil {
		t.Fatalf("latest %v, approved %v, pending %v, none %v", latest.ID, shown.ID, open.ID, none)
	}
	if l, _ := st.latest(ctx, other); l.ID != otherLatest {
		t.Fatalf("latest %v", l.ID)
	}
	in, _ := st.latestApprovedIn(ctx, []uuid.UUID{id, other})
	if len(in) != 1 || in[id].ID != approved {
		t.Fatalf("latest approved in %+v", in)
	}
	all, _ := st.revisionsOf(ctx, id)
	var numbers []int
	for _, x := range all {
		numbers = append(numbers, x.Number)
	}
	if !slices.Equal(numbers, []int{1, 2, 3}) {
		t.Fatalf("numbers %v", numbers)
	}
	byAuthor, _ := st.pendingByAuthor(ctx, author.ID)
	if len(byAuthor) != 1 || byAuthor[0].ID != pending {
		t.Fatalf("pending by author %+v", byAuthor)
	}
	for since, want := range map[time.Duration]int64{-72 * time.Hour: 4, -time.Hour: 3, 0: 1, time.Second: 0} {
		if n, _ := st.countByAuthorSince(ctx, author.ID, testNow.Add(since)); n != want {
			t.Errorf("since %v: %d, want %d", since, n, want)
		}
	}
	if n, _ := st.countByAuthorAndStatus(ctx, author.ID, wire.ReviewRevisionStatusApproved); n != 2 {
		t.Fatalf("approved %d", n)
	}
}

func TestDueReturnsOnlyPendingReviewsWhoseCheckIsDueTheLongestWaitingFirst(t *testing.T) {
	e := newEnv(t)
	later := e.insertReview(e.user(), teacher, rowOpts{dueAt: ptr(testNow.Add(-time.Minute))})
	earlier := e.insertReview(e.user(), teacher, rowOpts{dueAt: ptr(testNow.Add(-time.Hour))})
	exactlyNow := e.insertReview(e.user(), teacher, rowOpts{dueAt: &testNow})
	e.insertReview(e.user(), teacher, rowOpts{dueAt: ptr(testNow.Add(time.Second))})
	e.insertReview(e.user(), teacher, rowOpts{verification: wire.ReviewVerificationVerified})
	e.insertReview(e.user(), teacher, rowOpts{verification: wire.ReviewVerificationUnverified})
	q := e.m.VerificationQueue()

	due, err := q.Due(e.ctx(), testNow, 10)
	if err != nil {
		t.Fatal(err)
	}
	var ids []uuid.UUID
	for _, task := range due {
		ids = append(ids, task.ReviewID)
	}
	if !slices.Equal(ids, []uuid.UUID{earlier, later, exactlyNow}) {
		t.Fatalf("due %v", ids)
	}
	if one, _ := q.Due(e.ctx(), testNow, 1); len(one) != 1 || one[0].ReviewID != earlier {
		t.Fatalf("due %+v", one)
	}
}
