package reviews

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestNewReviewWaitsForAModeratorAndOnlyItsAuthorSeesIt(t *testing.T) {
	e := newEnv(t)
	author, reader := e.user(), e.user()

	response := e.save(author, saveOpts{subject: ptr("Математика")})

	mine := response.Mine
	if mine == nil || mine.Status != wire.TeacherReviewStatusPending || *mine.SubjectTitle != "Математика" || !mine.Anonymous {
		t.Fatalf("mine %+v", mine)
	}
	if mine.WrittenOn != date("2026-09-23") {
		t.Fatalf("written on %v, want the Moscow date of the newest revision", mine.WrittenOn)
	}
	if len(response.Reviews) != 0 {
		t.Fatalf("reviews %+v", response.Reviews)
	}
	x := e.pendingRevision(mine.ID)
	if x == nil || x.Number != 1 {
		t.Fatalf("pending %+v", x)
	}
	if c := e.mod.open(x.ID); c == nil || c.reason != wire.ModerationCaseReasonSubmission {
		t.Fatalf("case %+v", c)
	}
	if r := e.reviews(reader, teacher); len(r.Reviews) != 0 || r.Mine != nil {
		t.Fatalf("reader sees %+v", r)
	}
	row := e.row(mine.ID)
	if row.Verification != wire.ReviewVerificationPending || !row.VerificationDueAt.Equal(testNow) || row.VerificationAttempts != 0 {
		t.Fatalf("row %+v", row)
	}
	if e.kicks.Load() != 1 {
		t.Fatalf("kicks %d", e.kicks.Load())
	}
}

func TestApprovedReviewIsShownWithTheNameOnlyWhenWrittenUnderIt(t *testing.T) {
	e := newEnv(t)
	anonymousAuthor, namedAuthor, reader := e.user(), e.user(), e.user()
	anonymous := e.save(anonymousAuthor, saveOpts{}).Mine.ID
	named := e.save(namedAuthor, saveOpts{text: otherText, named: true}).Mine.ID
	e.decide(anonymous, wire.ModerationActionApprove, nil)
	e.decide(named, wire.ModerationActionApprove, nil)

	response := e.reviews(reader, teacher)
	shown := map[uuid.UUID]wire.TeacherReview{}
	for _, r := range response.Reviews {
		shown[r.ID] = r
	}
	if len(shown) != 2 {
		t.Fatalf("shown %+v", response.Reviews)
	}
	if shown[anonymous].Author != nil || shown[named].Author == nil || shown[named].Author.ISU != namedAuthor.ISU {
		t.Fatalf("authors %+v %+v", shown[anonymous].Author, shown[named].Author)
	}
	a := shown[anonymous]
	if a.Kind != wire.TeacherReviewKindCommunity || a.Text != text || *a.WrittenOn != date("2026-09-23") ||
		a.WrittenBeforeYear != nil || a.SourceTitle != nil || a.SourceLink != nil || a.Verified || a.ReportedByMe || a.MyVote != 0 {
		t.Fatalf("shown %+v", a)
	}
	if response.Mine != nil {
		t.Fatalf("mine %+v", response.Mine)
	}
	own := e.reviews(anonymousAuthor, teacher)
	if own.Mine.Status != wire.TeacherReviewStatusPublished {
		t.Fatalf("status %s", own.Mine.Status)
	}
	if len(own.Reviews) != 1 || own.Reviews[0].ID != named {
		t.Fatalf("the own review comes only in mine: %+v", own.Reviews)
	}
}

func TestEditingAPublishedReviewKeepsTheApprovedTextUntilADecision(t *testing.T) {
	e := newEnv(t)
	author, reader := e.user(), e.user()
	id := e.save(author, saveOpts{}).Mine.ID
	e.decide(id, wire.ModerationActionApprove, nil)

	edited := e.save(author, saveOpts{text: otherText, subject: ptr("Физика")}).Mine
	if edited.Status != wire.TeacherReviewStatusPending || edited.Text != otherText {
		t.Fatalf("edited %+v", edited)
	}
	if r := e.reviews(reader, teacher).Reviews; len(r) != 1 || r[0].Text != text || r[0].SubjectTitle != nil {
		t.Fatalf("reader sees %+v", r)
	}

	e.decide(id, wire.ModerationActionReject, ptr("Не о преподавателе"))
	rejected := e.reviews(author, teacher).Mine
	if rejected.Status != wire.TeacherReviewStatusRejected || *rejected.ReviewNote != "Не о преподавателе" || rejected.Text != otherText {
		t.Fatalf("rejected %+v", rejected)
	}
	if r := e.reviews(reader, teacher).Reviews; r[0].Text != text {
		t.Fatalf("reader sees %+v", r)
	}

	e.save(author, saveOpts{text: thirdText})
	e.decide(id, wire.ModerationActionApprove, nil)
	if r := e.reviews(reader, teacher).Reviews; r[0].Text != thirdText {
		t.Fatalf("reader sees %+v", r)
	}
	if note := e.reviews(author, teacher).Mine.ReviewNote; note != nil {
		t.Fatalf("note %q", *note)
	}
}

func TestSwitchingAnonymityChangesNoContentAndAppliesAtOnce(t *testing.T) {
	e := newEnv(t)
	e.mod.setDailyLimit(1)
	author, reader := e.user(), e.user()
	id := e.save(author, saveOpts{named: true}).Mine.ID
	e.decide(id, wire.ModerationActionApprove, nil)
	if a := e.reviews(reader, teacher).Reviews[0].Author; a == nil || a.ISU != author.ISU {
		t.Fatalf("author %+v", a)
	}
	e.limits.restrict(author, wire.RestrictionCapabilityWriteReviews)

	switched := e.save(author, saveOpts{}).Mine

	if !switched.Anonymous || switched.Status != wire.TeacherReviewStatusPublished {
		t.Fatalf("switched %+v", switched)
	}
	if n := e.count(`SELECT COUNT(*) FROM teacher_review_revisions WHERE review_id = $1`, id); n != 1 {
		t.Fatalf("revisions %d", n)
	}
	if a := e.reviews(reader, teacher).Reviews[0].Author; a != nil {
		t.Fatalf("author %+v", a)
	}
	if e.save(author, saveOpts{named: true}).Mine.Anonymous {
		t.Fatal("still anonymous")
	}
}

func TestSecondSaveEditsTheSameReviewAndReplacesItsFlows(t *testing.T) {
	e := newEnv(t)
	author := e.user()
	first := e.save(author, saveOpts{flows: []int64{3, 1, 3}}).Mine.ID
	if got := e.flowsOf(first); !slices.Equal(got, []int64{1, 3}) {
		t.Fatalf("flows %v", got)
	}

	second := e.save(author, saveOpts{text: otherText, flows: []int64{7}}).Mine.ID

	if first != second {
		t.Fatalf("a second review %s", second)
	}
	if n := e.count(`SELECT COUNT(*) FROM teacher_reviews WHERE author_id = $1`, author.ID); n != 1 {
		t.Fatalf("reviews %d", n)
	}
	if got := e.flowsOf(first); !slices.Equal(got, []int64{7}) {
		t.Fatalf("flows %v", got)
	}
	e.save(author, saveOpts{text: otherText})
	if got := e.flowsOf(first); len(got) != 0 {
		t.Fatalf("flows %v", got)
	}
}

func TestInvalidInputIsRefusedAndAcceptedInputIsNormalized(t *testing.T) {
	e := newEnv(t)
	author := e.user()
	self := e.userWithISU(teacher)
	long := make([]int64, 51)
	for i := range long {
		long[i] = int64(i + 1)
	}
	for _, request := range []wire.SaveTeacherReviewRequest{
		{Text: strings.Repeat("a", 29)},
		{Text: "  " + strings.Repeat("a", 29) + "  "},
		{Text: strings.Repeat("a", 3001)},
		{Text: text + "\u0007"},
		{Text: text + "\rпродолжение"},
		{SubjectTitle: ptr(strings.Repeat("П", 201)), Text: text},
		{Text: text, FlowIDs: long},
		{Text: text, FlowIDs: []int64{5, 0}},
	} {
		_, err := e.s.save(e.ctx(), author.ID, teacher, request)
		code(t, err, apierr.InvalidRequestData)
	}
	_, err := e.s.save(e.ctx(), author.ID, 99_999, wire.SaveTeacherReviewRequest{Text: text})
	code(t, err, apierr.InvalidRequestData)
	_, err = e.s.save(e.ctx(), self.ID, teacher, wire.SaveTeacherReviewRequest{Text: text})
	code(t, err, apierr.InvalidRequestData)
	if mine := e.reviews(author, teacher).Mine; mine != nil {
		t.Fatalf("mine %+v", mine)
	}

	normalized, err := e.s.save(e.ctx(), author.ID, teacher, wire.SaveTeacherReviewRequest{
		SubjectTitle: ptr("   "),
		Text:         "  Первая строка отзыва о преподавателе\r\nВторая строка\tс табуляцией  ",
		FlowIDs:      long[:50],
	})
	if err != nil {
		t.Fatal(err)
	}
	if normalized.Mine.SubjectTitle != nil || normalized.Mine.Text != "Первая строка отзыва о преподавателе\nВторая строка\tс табуляцией" {
		t.Fatalf("normalized %+v", normalized.Mine)
	}

	// 30 code points, 60 UTF-16 units: lengths count code points, as char_length does.
	emoji := strings.Repeat("😀", 30)
	saved, err := e.s.save(e.ctx(), author.ID, teacher, wire.SaveTeacherReviewRequest{SubjectTitle: ptr(strings.Repeat("П", 200)), Text: emoji})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Mine.Text != emoji || e.pendingRevision(saved.Mine.ID).Text != emoji {
		t.Fatalf("saved %+v", saved.Mine)
	}
}

func TestTrimIsKotlinTrim(t *testing.T) {
	for in, want := range map[string]string{
		"\u00a0текст\u00a0":   "текст",
		"\u001cтекст\u001f":   "текст",
		"\u2028текст\u2029":   "текст",
		"\u3000текст":         "текст",
		"\u0085текст\u0085":   "\u0085текст\u0085",
		"\u200bтекст":         "\u200bтекст",
		" \t\n\v\f\rтекст \t": "текст",
	} {
		if got := trimJava(in); got != want {
			t.Errorf("trim(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRestrictionsBlockWritingButNotDeleting(t *testing.T) {
	e := newEnv(t)
	author := e.user()
	e.save(author, saveOpts{})
	restricted, everything := e.user(), e.user()
	e.limits.restrict(restricted, wire.RestrictionCapabilityWriteReviews)
	e.limits.restrict(everything, wire.RestrictionCapabilityAll)
	e.limits.restrict(author, wire.RestrictionCapabilityWriteReviews)

	_, err := e.trySave(restricted, saveOpts{})
	code(t, err, apierr.Restricted)
	_, err = e.trySave(everything, saveOpts{})
	code(t, err, apierr.Restricted)
	_, err = e.trySave(author, saveOpts{text: otherText})
	code(t, err, apierr.Restricted)
	deleted, err := e.s.delete(e.ctx(), author.ID, teacher)
	if err != nil || deleted.Mine != nil {
		t.Fatalf("delete %+v %v", deleted.Mine, err)
	}
	if n := e.count(`SELECT COUNT(*) FROM teacher_reviews WHERE author_id = $1`, author.ID); n != 0 {
		t.Fatalf("reviews %d", n)
	}
}

func TestDailyLimitCountsNewRevisionsOnly(t *testing.T) {
	e := newEnv(t)
	e.mod.setDailyLimit(2)
	author := e.user()
	e.save(author, saveOpts{})
	e.save(author, saveOpts{text: otherText})

	_, err := e.trySave(author, saveOpts{isu: otherTeacher})
	code(t, err, apierr.BusinessRule)
	_, err = e.trySave(author, saveOpts{text: thirdText})
	code(t, err, apierr.BusinessRule)
	if got := e.save(author, saveOpts{text: otherText, named: true}).Mine.Text; got != otherText {
		t.Fatalf("text %q", got)
	}

	// The window is the last 24 hours, its start included.
	e.clock.Advance(24*time.Hour + time.Second)
	e.save(author, saveOpts{text: thirdText})
}

func scoreOf(t *testing.T, r wire.TeacherReviewsResponse, id uuid.UUID) [2]int {
	t.Helper()
	for _, x := range r.Reviews {
		if x.ID == id {
			return [2]int{x.Score, x.MyVote}
		}
	}
	t.Fatalf("no review %s in %+v", id, r.Reviews)
	return [2]int{}
}

func TestVotesReplaceAndRemoveEachOtherOnOwnReviewsAndCopies(t *testing.T) {
	e := newEnv(t)
	author, voter := e.user(), e.user()
	self := e.userWithISU(teacher)
	id := e.published(author, text, teacher)
	copyID := e.copy(teacher, nil)

	if got := scoreOf(t, e.vote(voter, id, 1), id); got != [2]int{1, 1} {
		t.Fatalf("up %v", got)
	}
	if got := scoreOf(t, e.vote(voter, id, -1), id); got != [2]int{-1, -1} {
		t.Fatalf("down %v", got)
	}
	if got := scoreOf(t, e.vote(voter, id, 0), id); got != [2]int{0, 0} {
		t.Fatalf("removed %v", got)
	}
	_, err := e.s.vote(e.ctx(), voter.ID, id, 2)
	code(t, err, apierr.InvalidRequestData)
	_, err = e.s.vote(e.ctx(), author.ID, id, 1)
	code(t, err, apierr.BusinessRule)
	_, err = e.s.vote(e.ctx(), self.ID, id, 1)
	code(t, err, apierr.BusinessRule)
	_, err = e.s.vote(e.ctx(), self.ID, copyID, 1)
	code(t, err, apierr.BusinessRule)
	pending := e.save(e.user(), saveOpts{text: otherText}).Mine.ID
	_, err = e.s.vote(e.ctx(), voter.ID, pending, 1)
	code(t, err, apierr.NotFound)
	_, err = e.s.vote(e.ctx(), voter.ID, uuid.New(), 1)
	code(t, err, apierr.NotFound)

	if got := scoreOf(t, e.vote(voter, copyID, 1), copyID); got != [2]int{1, 1} {
		t.Fatalf("copy %v", got)
	}
	if e.copies.score(t, copyID) != 1 {
		t.Fatal("copy score not stored")
	}
	if got := scoreOf(t, e.vote(voter, copyID, 0), copyID); got[0] != 0 {
		t.Fatalf("copy %v", got)
	}
}

func TestLowScoreOpensAVotesCaseOnOwnReviewsOnly(t *testing.T) {
	e := newEnv(t)
	id := e.published(e.user(), text, teacher)
	shown := e.latestApproved(id).ID
	copyID := e.copy(teacher, nil)
	v1, v2, v3 := e.user(), e.user(), e.user()

	e.vote(v1, id, -1)
	e.vote(v2, id, -1)
	if c := e.mod.open(shown); c != nil {
		t.Fatalf("case %+v", c)
	}
	e.vote(v3, id, -1)
	if c := e.mod.open(shown); c == nil || c.reason != wire.ModerationCaseReasonVotes {
		t.Fatalf("case %+v", c)
	}

	for _, v := range []uuid.UUID{v1.ID, v2.ID, v3.ID} {
		if _, err := e.s.vote(e.ctx(), v, copyID, -1); err != nil {
			t.Fatal(err)
		}
	}
	if e.copies.score(t, copyID) != -3 {
		t.Fatalf("copy score %d", e.copies.score(t, copyID))
	}
	if cs := e.mod.casesOf(copyID); len(cs) != 0 {
		t.Fatalf("cases on a copy %+v", cs)
	}
}

func TestOwnReviewsAndCopiesShareOneRankedListWithoutTheViewersOwnReview(t *testing.T) {
	e := newEnv(t)
	viewer := e.user()
	top := e.published(e.user(), text, teacher)
	newer := e.published(e.user(), otherText, teacher)
	own := e.published(viewer, thirdText, teacher)
	oldCopy := e.copy(teacher, ptr(date("2024-05-01")))
	newCopy := e.copy(teacher, ptr(date("2026-09-25")))
	undated := e.copy(teacher, nil)
	e.vote(e.user(), top, 1)
	e.vote(e.user(), oldCopy, 1)
	e.vote(e.user(), oldCopy, 1)

	response := e.reviews(viewer, teacher)

	var got []uuid.UUID
	for _, r := range response.Reviews {
		got = append(got, r.ID)
	}
	if want := []uuid.UUID{oldCopy, top, newCopy, newer, undated}; !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	if response.Mine.ID != own {
		t.Fatalf("mine %+v", response.Mine)
	}
}

func TestReportsGoToTheShownRevisionAndCopiesCannotBeReported(t *testing.T) {
	e := newEnv(t)
	author := e.user()
	id := e.published(author, text, teacher)
	shown := e.latestApproved(id).ID
	r1, r2, r3 := e.user(), e.user(), e.user()

	reported, err := e.s.report(e.ctx(), r1.ID, id, wire.ModerationReportRequest{Reason: wire.ReportReasonOffensive, Comment: ptr("Грубо")})
	if err != nil {
		t.Fatal(err)
	}
	if !reported.Reviews[0].ReportedByMe {
		t.Fatal("not reported by me")
	}
	if e.reviews(r2, teacher).Reviews[0].ReportedByMe {
		t.Fatal("reported by another")
	}
	_, err = e.s.report(e.ctx(), author.ID, id, wire.ModerationReportRequest{Reason: wire.ReportReasonSpam})
	code(t, err, apierr.BusinessRule)
	_, err = e.s.report(e.ctx(), r2.ID, e.copy(teacher, nil), wire.ModerationReportRequest{Reason: wire.ReportReasonSpam})
	code(t, err, apierr.BusinessRule)
	_, err = e.s.report(e.ctx(), r2.ID, uuid.New(), wire.ModerationReportRequest{Reason: wire.ReportReasonSpam})
	code(t, err, apierr.NotFound)
	if c := e.mod.open(shown); c != nil {
		t.Fatalf("case %+v", c)
	}

	for _, u := range []uuid.UUID{r2.ID, r3.ID} {
		if _, err := e.s.report(e.ctx(), u, id, wire.ModerationReportRequest{Reason: wire.ReportReasonSpam}); err != nil {
			t.Fatal(err)
		}
	}
	if c := e.mod.open(shown); c == nil || c.reason != wire.ModerationCaseReasonReports {
		t.Fatalf("case %+v", c)
	}
	if active, _ := e.mod.ActiveFor(e.ctx(), targetType, shown); len(active) != 3 {
		t.Fatalf("active %+v", active)
	}
}

func TestHiddenReviewIsShownOnlyToItsAuthorAsHidden(t *testing.T) {
	e := newEnv(t)
	author, reader := e.user(), e.user()
	id := e.published(author, text, teacher)
	shown := e.latestApproved(id).ID
	err := e.db.InTx(e.ctx(), func(ctx context.Context) error {
		_, err := e.mod.OpenCase(ctx, targetType, shown, wire.ModerationCaseReasonReports)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	c := e.mod.open(shown)

	e.decideCase(c, wire.ModerationActionHide, nil)

	if r := e.reviews(reader, teacher).Reviews; len(r) != 0 {
		t.Fatalf("reader sees %+v", r)
	}
	if s := e.reviews(author, teacher).Mine.Status; s != wire.TeacherReviewStatusHidden {
		t.Fatalf("status %s", s)
	}
	_, err = e.s.vote(e.ctx(), reader.ID, id, 1)
	code(t, err, apierr.NotFound)
	e.decideCase(c, wire.ModerationActionRestore, nil)
	if r := e.reviews(reader, teacher).Reviews; len(r) != 1 || r[0].ID != id {
		t.Fatalf("reader sees %+v", r)
	}
}

func TestHidingEverythingByAnAuthorHidesPublishedReviewsAndRejectsPendingRevisions(t *testing.T) {
	e := newEnv(t)
	author, reader := e.user(), e.user()
	shown := e.published(author, text, teacher)
	pending := e.save(author, saveOpts{text: otherText, isu: otherTeacher}).Mine.ID
	second := e.save(author, saveOpts{text: thirdText, isu: thirdTeacher}).Mine.ID
	c := e.mod.open(e.pendingRevision(pending).ID)
	other := e.mod.open(e.pendingRevision(second).ID)

	e.decideCase(c, wire.ModerationActionHideAllByUser, ptr("Спам"))

	if r := e.reviews(reader, teacher).Reviews; len(r) != 0 {
		t.Fatalf("reader sees %+v", r)
	}
	if mine := e.reviews(author, teacher).Mine; mine.ID != shown || mine.Status != wire.TeacherReviewStatusHidden {
		t.Fatalf("mine %+v", mine)
	}
	if mine := e.reviews(author, otherTeacher).Mine; mine.Status != wire.TeacherReviewStatusRejected || *mine.ReviewNote != "Спам" {
		t.Fatalf("mine %+v", mine)
	}
	if s := e.reviews(author, thirdTeacher).Mine.Status; s != wire.TeacherReviewStatusRejected {
		t.Fatalf("status %s", s)
	}
	if c.status != "OPEN" || other.status != "WITHDRAWN" {
		t.Fatalf("cases %s %s", c.status, other.status)
	}
}

func TestDeletingAReviewWithdrawsItsCasesAndRemovesReportsRevisionsAndVotes(t *testing.T) {
	e := newEnv(t)
	author, reader := e.user(), e.user()
	id := e.published(author, text, teacher)
	approved := e.latestApproved(id).ID
	if _, err := e.s.report(e.ctx(), reader.ID, id, wire.ModerationReportRequest{Reason: wire.ReportReasonOther}); err != nil {
		t.Fatal(err)
	}
	e.vote(reader, id, 1)
	e.save(author, saveOpts{text: otherText})
	pending := e.pendingRevision(id).ID
	if e.mod.open(pending) == nil {
		t.Fatal("no case")
	}

	response, err := e.s.delete(e.ctx(), author.ID, teacher)
	if err != nil {
		t.Fatal(err)
	}

	if response.Mine != nil {
		t.Fatalf("mine %+v", response.Mine)
	}
	if cs := e.mod.casesOf(pending); len(cs) != 1 || cs[0].status != "WITHDRAWN" {
		t.Fatalf("cases %+v", cs)
	}
	if active, _ := e.mod.ActiveFor(e.ctx(), targetType, approved); len(active) != 0 {
		t.Fatalf("reports %+v", active)
	}
	for table, n := range map[string]int{
		`SELECT COUNT(*) FROM teacher_review_revisions WHERE review_id = $1`: e.count(`SELECT COUNT(*) FROM teacher_review_revisions WHERE review_id = $1`, id),
		`SELECT COUNT(*) FROM teacher_reviews WHERE id = $1`:                 e.count(`SELECT COUNT(*) FROM teacher_reviews WHERE id = $1`, id),
		`SELECT COUNT(*) FROM teacher_review_votes WHERE review_id = $1`:     e.count(`SELECT COUNT(*) FROM teacher_review_votes WHERE review_id = $1`, id),
	} {
		if n != 0 {
			t.Fatalf("%s: %d", table, n)
		}
	}
	if r := e.reviews(reader, teacher).Reviews; len(r) != 0 {
		t.Fatalf("reader sees %+v", r)
	}
	again, err := e.s.delete(e.ctx(), author.ID, teacher)
	if err != nil || again.Mine != nil {
		t.Fatalf("again %+v %v", again.Mine, err)
	}
}

func TestSavingAnUnverifiedReviewQueuesANewCheckWhileAVerifiedOneStays(t *testing.T) {
	e := newEnv(t)
	author := e.user()
	id := e.save(author, saveOpts{}).Mine.ID
	e.exec(`UPDATE teacher_reviews SET verification = 'UNVERIFIED', verification_due_at = NULL, verification_attempts = 3,
		verification_checked_at = $2 WHERE id = $1`, id, testNow.Add(-time.Hour))

	e.save(author, saveOpts{named: true})
	queued := e.row(id)
	if queued.Verification != wire.ReviewVerificationPending || !queued.VerificationDueAt.Equal(testNow) || queued.VerificationAttempts != 0 {
		t.Fatalf("queued %+v", queued)
	}

	e.exec(`UPDATE teacher_reviews SET verification = 'VERIFIED', verified_basis = 'ISU_FLOW', verified_flow_id = 93724,
		verification_due_at = NULL WHERE id = $1`, id)
	if !e.save(author, saveOpts{text: otherText}).Mine.Verified {
		t.Fatal("not verified")
	}
	verified := e.row(id)
	if verified.Verification != wire.ReviewVerificationVerified || *verified.VerifiedFlowID != 93724 {
		t.Fatalf("verified %+v", verified)
	}
}

func TestCapabilitiesFollowTheViewerAndRestrictions(t *testing.T) {
	e := newEnv(t)
	self := e.userWithISU(teacher)
	writer, voter, reporter, everything := e.user(), e.user(), e.user(), e.user()
	e.limits.restrict(writer, wire.RestrictionCapabilityWriteReviews)
	e.limits.restrict(voter, wire.RestrictionCapabilityVote)
	e.limits.restrict(reporter, wire.RestrictionCapabilityReport)
	e.limits.restrict(everything, wire.RestrictionCapabilityAll)

	for _, c := range []struct {
		name string
		id   uuid.UUID
		want [3]bool
	}{
		{"anyone", e.user().ID, [3]bool{true, true, true}},
		{"the teacher", self.ID, [3]bool{false, false, true}},
		{"writer", writer.ID, [3]bool{false, true, true}},
		{"voter", voter.ID, [3]bool{true, false, true}},
		{"reporter", reporter.ID, [3]bool{true, true, false}},
		{"everything", everything.ID, [3]bool{false, false, false}},
	} {
		r, err := e.s.reviews(e.ctx(), c.id, teacher)
		if err != nil {
			t.Fatal(err)
		}
		if got := [3]bool{r.CanWrite, r.CanVote, r.CanReport}; got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestATeacherIsKnownFromLessonsTheISUCacheCopiesAndPublishedReviews(t *testing.T) {
	e := newEnv(t)
	viewer := e.user()
	e.lesson.known[142001] = true
	e.flows.add(142002)
	e.copy(142003, nil)
	e.published(e.user(), text, 142004)
	e.save(e.user(), saveOpts{isu: 142005})
	e.coach.add(142007)

	for isu, want := range map[int]bool{142001: true, 142002: true, 142003: true, 142004: true, 142005: false, 142006: false, 142007: true} {
		if got := e.reviews(viewer, isu).KnownTeacher; got != want {
			t.Errorf("%d: known %t, want %t", isu, got, want)
		}
	}
}

func TestAReviewOfACoachIsVerifiedAtOnceByTheSportCatalog(t *testing.T) {
	e := newEnv(t)
	e.coach.add(teacher)
	author := e.user()

	mine := e.save(author, saveOpts{subject: ptr("Физическая культура")}).Mine

	if !mine.Verified {
		t.Fatal("not verified")
	}
	row := e.row(mine.ID)
	if row.Verification != wire.ReviewVerificationVerified || *row.VerifiedBasis != wire.ReviewVerificationBasisSportTeacher ||
		row.VerifiedFlowID != nil || row.VerificationDueAt != nil || !row.VerificationCheckedAt.Equal(testNow) {
		t.Fatalf("row %+v", row)
	}
	moderated, err := e.s.moderated(e.ctx(), &row)
	if err != nil || *moderated.VerifiedBasis != wire.ReviewVerificationBasisSportTeacher {
		t.Fatalf("moderated %+v %v", moderated, err)
	}
	if v := e.row(e.save(e.user(), saveOpts{isu: otherTeacher}).Mine.ID).Verification; v != wire.ReviewVerificationPending {
		t.Fatalf("other teacher %s", v)
	}
}

func TestEditorHintsListTheTaughtSubjectsAndPutPhysicalEducationFirstForACoach(t *testing.T) {
	e := newEnv(t)
	e.lesson.subjects[teacher] = []string{"Дискретная математика", "Математический анализ"}

	academic, err := e.s.hints(e.ctx(), teacher)
	if err != nil {
		t.Fatal(err)
	}
	if academic.Coach || !slices.Equal(academic.Subjects, []string{"Дискретная математика", "Математический анализ"}) {
		t.Fatalf("academic %+v", academic)
	}

	e.coach.add(teacher)
	coach, _ := e.s.hints(e.ctx(), teacher)
	if !coach.Coach || !slices.Equal(coach.Subjects, []string{"Физическая культура", "Дискретная математика", "Математический анализ"}) {
		t.Fatalf("coach %+v", coach)
	}

	// The sport subject is not repeated and the list stays within 20.
	many := []string{"Физическая культура"}
	for i := range 25 {
		many = append(many, "Предмет "+string(rune('А'+i)))
	}
	e.lesson.subjects[teacher] = many
	capped, _ := e.s.hints(e.ctx(), teacher)
	if len(capped.Subjects) != 20 || capped.Subjects[0] != "Физическая культура" || capped.Subjects[1] != "Предмет А" {
		t.Fatalf("capped %+v", capped.Subjects)
	}

	other, _ := e.s.hints(e.ctx(), otherTeacher)
	if !reflect.DeepEqual(other, wire.TeacherReviewHints{TeacherISU: otherTeacher, Subjects: []string{}}) {
		t.Fatalf("other %+v", other)
	}
	_, err = e.s.hints(e.ctx(), 0)
	code(t, err, apierr.InvalidRequestData)
}

func TestNonpositiveISUsAreRejected(t *testing.T) {
	e := newEnv(t)
	viewer := e.user()
	for _, isu := range []int{0, -1} {
		_, err := e.s.reviews(e.ctx(), viewer.ID, isu)
		code(t, err, apierr.InvalidRequestData)
		if msg := apierr.From(err).Message; msg != "ISU must be positive" {
			t.Fatalf("message %q", msg)
		}
		_, err = e.s.delete(e.ctx(), viewer.ID, isu)
		code(t, err, apierr.InvalidRequestData)
	}
}

func TestTheShownSummaryComesWithEveryResponse(t *testing.T) {
	e := newEnv(t)
	viewer := e.user()
	if s := e.reviews(viewer, teacher).Summary; s != nil {
		t.Fatalf("summary %+v", s)
	}
	summary := &wire.TeacherSummary{ReviewCount: 5, Description: "Синтетическое описание", Pros: []string{}, Cons: []string{},
		Tags: []wire.SummaryTag{}, Scales: []wire.TeacherSummaryScale{}, Level: wire.SummaryLevelPositive,
		Confidence: wire.SummaryConfidenceMedium, GeneratedAt: jsonx.NewInstant(testNow)}
	e.sums.shown[teacher] = summary
	if s := e.reviews(viewer, teacher).Summary; s != summary {
		t.Fatalf("summary %+v", s)
	}
	copyID := e.copy(teacher, nil)
	if s := e.save(e.user(), saveOpts{}).Summary; s != summary {
		t.Fatalf("after save %+v", s)
	}
	if s := e.vote(viewer, copyID, 1).Summary; s != summary {
		t.Fatalf("after vote %+v", s)
	}
	if s := e.reviews(viewer, otherTeacher).Summary; s != nil {
		t.Fatalf("other %+v", s)
	}
}

func TestSummaryLevelsTakeUpTo50DistinctISUNumbers(t *testing.T) {
	e := newEnv(t)
	e.sums.levels[teacher] = wire.SummaryLevelPositive

	got, err := e.s.summaryLevels(e.ctx(), []int{otherTeacher, teacher, teacher, thirdTeacher})
	if err != nil || !reflect.DeepEqual(got, []wire.TeacherSummaryLevel{{TeacherISU: teacher, Level: wire.SummaryLevelPositive}}) {
		t.Fatalf("levels %+v %v", got, err)
	}
	fifty, fiftyOne := make([]int, 50), make([]int, 51)
	for i := range fiftyOne {
		fiftyOne[i] = 470_001 + i
	}
	copy(fifty, fiftyOne)
	if got, err := e.s.summaryLevels(e.ctx(), fifty); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("levels %+v %v", got, err)
	}
	for _, invalid := range [][]int{{}, fiftyOne, {99_999}, {teacher, 10_000_000}} {
		_, err := e.s.summaryLevels(e.ctx(), invalid)
		code(t, err, apierr.InvalidRequestData)
		if msg := apierr.From(err).Message; msg != "Invalid teacher ISU list" {
			t.Fatalf("message %q", msg)
		}
	}
}

func TestAnUnknownViewerIsNotFound(t *testing.T) {
	e := newEnv(t)
	_, err := e.s.reviews(e.ctx(), uuid.New(), teacher)
	code(t, err, apierr.NotFound)
	_, err = e.s.save(e.ctx(), uuid.New(), teacher, wire.SaveTeacherReviewRequest{Text: text})
	code(t, err, apierr.NotFound)
}

func TestTheKickRunsAfterTheCommitOnly(t *testing.T) {
	e := newEnv(t)
	author := e.user()
	var inTx []bool
	e.s.deps.Kick = kickFunc(func(ctx context.Context) error {
		inTx = append(inTx, db.Active(ctx))
		return apierr.Internal()
	})

	e.save(author, saveOpts{})
	_, err := e.trySave(author, saveOpts{text: "короткий"})
	code(t, err, apierr.InvalidRequestData)

	if !slices.Equal(inTx, []bool{false}) {
		t.Fatalf("kicks %v: once, after the commit; a failed kick fails nothing", inTx)
	}
}
