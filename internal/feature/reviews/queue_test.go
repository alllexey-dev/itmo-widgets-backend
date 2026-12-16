package reviews

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func (e *env) task(id uuid.UUID) ports.VerificationTask {
	e.t.Helper()
	due, err := e.m.VerificationQueue().Due(e.ctx(), testNow.Add(365*24*time.Hour), 100)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, task := range due {
		if task.ReviewID == id {
			return task
		}
	}
	e.t.Fatalf("no task of %s", id)
	return ports.VerificationTask{}
}

func TestCandidatesAreTaughtFlowsThenSentFlowsThenRecentFlowsWithoutRepeats(t *testing.T) {
	e := newEnv(t)
	author := e.user()
	id := e.save(author, saveOpts{flows: []int64{502, 7}}).Mine.ID
	e.lesson.flows[teacher] = []int64{501, 502}
	recent := []int64{8, 501}
	for i := range 50 {
		recent = append(recent, int64(1000+i))
	}
	e.lesson.recent[author.ID] = recent
	task := e.task(id)
	if task.AuthorID != author.ID || task.AuthorISU != author.ISU || task.TeacherISU != teacher || task.Attempts != 0 {
		t.Fatalf("task %+v", task)
	}

	got, err := e.m.VerificationQueue().Candidates(e.ctx(), task)
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{501, 502, 7, 8}
	for i := range 36 {
		want = append(want, int64(1000+i))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("candidates %v", got)
	}
}

func TestResultsApplyOnlyToTheCheckThatWasStarted(t *testing.T) {
	e := newEnv(t)
	q := e.m.VerificationQueue()
	verified := e.save(e.user(), saveOpts{}).Mine.ID
	task := e.task(verified)

	stale := task
	stale.DueAt = task.DueAt.Add(-time.Second)
	if ok, err := q.MarkVerified(e.ctx(), stale, 93724, testNow); err != nil || ok {
		t.Fatalf("stale %t %v", ok, err)
	}
	if ok, err := q.MarkVerified(e.ctx(), task, 93724, testNow); err != nil || !ok {
		t.Fatalf("verified %t %v", ok, err)
	}
	if ok, _ := q.MarkVerified(e.ctx(), task, 93724, testNow); ok {
		t.Fatal("verified twice")
	}
	row := e.row(verified)
	if row.Verification != wire.ReviewVerificationVerified || *row.VerifiedFlowID != 93724 ||
		*row.VerifiedBasis != wire.ReviewVerificationBasisISUFlow || row.VerificationDueAt != nil || !row.VerificationCheckedAt.Equal(testNow) {
		t.Fatalf("row %+v", row)
	}

	sport := e.save(e.user(), saveOpts{}).Mine.ID
	if ok, _ := q.MarkSportTeacher(e.ctx(), e.task(sport), testNow); !ok {
		t.Fatal("not marked")
	}
	if row := e.row(sport); *row.VerifiedBasis != wire.ReviewVerificationBasisSportTeacher || row.VerifiedFlowID != nil {
		t.Fatalf("row %+v", row)
	}

	unverified := e.save(e.user(), saveOpts{}).Mine.ID
	if ok, _ := q.MarkUnverified(e.ctx(), e.task(unverified), testNow); !ok {
		t.Fatal("not marked")
	}
	if row := e.row(unverified); row.Verification != wire.ReviewVerificationUnverified || row.VerificationDueAt != nil {
		t.Fatalf("row %+v", row)
	}

	postponed := e.save(e.user(), saveOpts{}).Mine.ID
	until := testNow.Add(time.Hour)
	if ok, _ := q.Postpone(e.ctx(), e.task(postponed), until, true); !ok {
		t.Fatal("not postponed")
	}
	if ok, _ := q.Postpone(e.ctx(), e.task(postponed), until.Add(time.Hour), false); !ok {
		t.Fatal("not postponed")
	}
	if row := e.row(postponed); !row.VerificationDueAt.Equal(until.Add(time.Hour)) || row.VerificationAttempts != 1 {
		t.Fatalf("row %+v", row)
	}
}

func TestPostponeAllDueAndRescheduleAllPending(t *testing.T) {
	e := newEnv(t)
	q := e.m.VerificationQueue()
	due := e.insertReview(e.user(), teacher, rowOpts{dueAt: ptr(testNow.Add(-time.Hour))})
	later := e.insertReview(e.user(), teacher, rowOpts{dueAt: ptr(testNow.Add(time.Hour))})
	e.insertReview(e.user(), teacher, rowOpts{verification: wire.ReviewVerificationVerified})
	e.exec(`UPDATE teacher_reviews SET verification_attempts = 2 WHERE id = $1`, later)

	until := testNow.Add(30 * time.Minute)
	if n, err := q.PostponeAllDue(e.ctx(), testNow, until); err != nil || n != 1 {
		t.Fatalf("postponed %d %v", n, err)
	}
	if row := e.row(due); !row.VerificationDueAt.Equal(until) {
		t.Fatalf("row %+v", row)
	}
	if n, err := q.RescheduleAllPending(e.ctx(), testNow); err != nil || n != 2 {
		t.Fatalf("rescheduled %d %v", n, err)
	}
	for _, id := range []uuid.UUID{due, later} {
		if row := e.row(id); !row.VerificationDueAt.Equal(testNow) || row.VerificationAttempts != 0 {
			t.Fatalf("row %+v", row)
		}
	}
}

func TestTheQueueCommitsOnItsOwn(t *testing.T) {
	e := newEnv(t)
	id := e.save(e.user(), saveOpts{}).Mine.ID
	task := e.task(id)
	rollback := errors.New("rollback")

	err := e.db.InTx(e.ctx(), func(ctx context.Context) error {
		if ok, err := e.m.VerificationQueue().MarkUnverified(ctx, task, testNow); err != nil || !ok {
			t.Fatalf("marked %t %v", ok, err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if row := e.row(id); row.Verification != wire.ReviewVerificationUnverified {
		t.Fatalf("row %+v", row)
	}
}

func TestIsSportTeacherAsksTheSportCatalog(t *testing.T) {
	e := newEnv(t)
	q := e.m.VerificationQueue()
	if ok, _ := q.IsSportTeacher(e.ctx(), ports.VerificationTask{TeacherISU: teacher}); ok {
		t.Fatal("a coach")
	}
	e.coach.add(teacher)
	if ok, _ := q.IsSportTeacher(e.ctx(), ports.VerificationTask{TeacherISU: teacher}); !ok {
		t.Fatal("not a coach")
	}
}

const approvedText = "Одобренный синтетический отзыв о преподавателе для теста"

func TestSummaryCandidatesAreVerifiedVisibleReviewsWithTheirApprovedContent(t *testing.T) {
	e := newEnv(t)
	submitted := time.Date(2026, 2, 28, 22, 30, 0, 0, time.UTC)
	verified := e.insertReview(e.user(), teacher, rowOpts{verification: wire.ReviewVerificationVerified})
	e.insertRevision(verified, 1, wire.ReviewRevisionStatusApproved, submitted.Add(-time.Hour), "Старая одобренная версия отзыва о преподавателе")
	e.insertRevision(verified, 2, wire.ReviewRevisionStatusApproved, submitted, approvedText)
	e.insertRevision(verified, 3, wire.ReviewRevisionStatusPending, testNow, "Новая версия, ещё не одобренная модератором")
	for _, o := range []rowOpts{
		{verification: wire.ReviewVerificationPending},
		{verification: wire.ReviewVerificationUnverified},
		{verification: wire.ReviewVerificationVerified, hiddenAt: &testNow},
	} {
		e.insertRevision(e.insertReview(e.user(), teacher, o), 1, wire.ReviewRevisionStatusApproved, testNow, approvedText)
	}
	notApproved := e.insertReview(e.user(), teacher, rowOpts{verification: wire.ReviewVerificationVerified})
	e.insertRevision(notApproved, 1, wire.ReviewRevisionStatusPending, testNow, approvedText)
	other := e.insertReview(e.user(), otherTeacher, rowOpts{verification: wire.ReviewVerificationVerified})
	e.insertRevision(other, 1, wire.ReviewRevisionStatusApproved, testNow, approvedText)
	c := e.m.SummaryCandidates()

	forTeacher, err := c.ForTeacher(e.ctx(), teacher)
	if err != nil {
		t.Fatal(err)
	}
	want := ports.SummaryCandidate{ReviewID: verified, TeacherISU: teacher, SubjectTitle: ptr("Одобренный предмет"),
		Text: approvedText, SubmittedAt: submitted}
	if len(forTeacher) != 1 || forTeacher[0].ReviewID != want.ReviewID || *forTeacher[0].SubjectTitle != *want.SubjectTitle ||
		forTeacher[0].Text != want.Text || !forTeacher[0].SubmittedAt.Equal(submitted) {
		t.Fatalf("candidates %+v", forTeacher)
	}
	all, err := c.All(e.ctx())
	if err != nil {
		t.Fatal(err)
	}
	var ids []uuid.UUID
	for _, x := range all {
		ids = append(ids, x.ReviewID)
	}
	if len(ids) != 2 || !slices.Contains(ids, verified) || !slices.Contains(ids, other) {
		t.Fatalf("all %v", ids)
	}
	// They join the caller's transaction.
	err = e.db.InReadTx(e.ctx(), func(ctx context.Context) error {
		got, err := c.ForTeacher(ctx, otherTeacher)
		if err == nil && (len(got) != 1 || got[0].ReviewID != other) {
			t.Errorf("in a transaction %+v", got)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
