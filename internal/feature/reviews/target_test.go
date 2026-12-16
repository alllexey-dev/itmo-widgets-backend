package reviews

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// inTx runs f as moderation does: in its transaction, under the type lock.
func (e *env) inTx(f func(ctx context.Context) error) error {
	return e.db.InTx(e.ctx(), func(ctx context.Context) error {
		if err := e.mod.Lock(ctx, targetType); err != nil {
			return err
		}
		return f(ctx)
	})
}

func (e *env) decision(action wire.ModerationAction, note *string) ports.ModerationDecision {
	return ports.ModerationDecision{ID: uuid.New(), Action: action, Note: note, CreatedAt: e.clock.Now(),
		Actor: wire.ModerationActorModerator}
}

func TestTargetStateApplyAndRevert(t *testing.T) {
	e := newEnv(t)
	author := e.user()
	id := e.save(author, saveOpts{}).Mine.ID
	x := e.pendingRevision(id).ID
	target := e.m.Target()

	if target.TargetType() != wire.ModerationTargetTypeTeacherReview {
		t.Fatal(target.TargetType())
	}
	before, err := target.State(e.ctx(), x)
	if err != nil || before.RevisionStatus != ports.TargetRevisionPending || before.HiddenAt != nil || !before.EditedAt.Equal(testNow) {
		t.Fatalf("state %+v %v", before, err)
	}
	if owner, _ := target.OwnerID(e.ctx(), x); owner != author.ID {
		t.Fatalf("owner %s", owner)
	}
	if ok, _ := target.CanAutoApprove(e.ctx(), x); ok {
		t.Fatal("teacher reviews are always premoderated")
	}
	if _, err := target.ApprovalFlow(e.ctx(), x, 1); apierr.From(err).Code != apierr.InvalidRequestData {
		t.Fatalf("approval flow %v", err)
	}

	e.clock.Advance(time.Hour)
	approve := e.decision(wire.ModerationActionApprove, ptr("Хорошо"))
	if err := e.inTx(func(ctx context.Context) error { return target.Apply(ctx, wire.ModerationActionApprove, x, approve) }); err != nil {
		t.Fatal(err)
	}
	after, _ := target.State(e.ctx(), x)
	if after.RevisionStatus != ports.TargetRevisionApproved || !after.DecidedAt.Equal(e.clock.Now()) || *after.Note != "Хорошо" ||
		!after.EditedAt.Equal(testNow) {
		t.Fatalf("after %+v", after)
	}
	// An approved revision stays as it is on a second approval; a pending one only can be approved.
	if err := e.inTx(func(ctx context.Context) error { return target.Apply(ctx, wire.ModerationActionApprove, x, approve) }); err != nil {
		t.Fatal(err)
	}

	hide := e.decision(wire.ModerationActionHide, nil)
	hide.Prior = &ports.DecisionPrior{Target: *after}
	if err := e.inTx(func(ctx context.Context) error { return target.Apply(ctx, wire.ModerationActionHide, x, hide) }); err != nil {
		t.Fatal(err)
	}
	if s, _ := target.State(e.ctx(), x); s.HiddenAt == nil {
		t.Fatalf("not hidden %+v", s)
	}
	if err := e.inTx(func(ctx context.Context) error { return target.Revert(ctx, x, hide) }); err != nil {
		t.Fatal(err)
	}
	if s, _ := target.State(e.ctx(), x); s.HiddenAt != nil || s.RevisionStatus != ports.TargetRevisionApproved {
		t.Fatalf("reverted %+v", s)
	}

	reject := e.decision(wire.ModerationActionReject, nil)
	if err := e.inTx(func(ctx context.Context) error { return target.Apply(ctx, wire.ModerationActionReject, x, reject) }); err != nil {
		t.Fatal(err)
	}
	if s, _ := target.State(e.ctx(), x); s.RevisionStatus != ports.TargetRevisionRejected {
		t.Fatalf("rejected %+v", s)
	}
	for _, action := range []wire.ModerationAction{wire.ModerationActionApprove, wire.ModerationActionReject} {
		err := e.inTx(func(ctx context.Context) error { return target.Apply(ctx, action, x, e.decision(action, nil)) })
		code(t, err, apierr.BusinessRule)
	}

	missing := uuid.New()
	if s, err := target.State(e.ctx(), missing); s != nil || err != nil {
		t.Fatalf("missing %+v %v", s, err)
	}
	_, err = target.OwnerID(e.ctx(), missing)
	code(t, err, apierr.NotFound)
	if err := e.inTx(func(ctx context.Context) error { return target.Apply(ctx, wire.ModerationActionHide, missing, hide) }); apierr.From(err).Code != apierr.NotFound {
		t.Fatalf("apply on a missing revision %v", err)
	}
}

func TestOnlyTheShownRevisionOfAnotherAuthorIsReportable(t *testing.T) {
	e := newEnv(t)
	author, reporter := e.user(), e.user()
	id := e.published(author, text, teacher)
	shown := e.latestApproved(id).ID
	e.save(author, saveOpts{text: otherText})
	pending := e.pendingRevision(id).ID
	target := e.m.Target()

	for _, c := range []struct {
		target, reporter uuid.UUID
		want             bool
	}{
		{shown, reporter.ID, true},
		{shown, author.ID, false},
		{pending, reporter.ID, false},
		{uuid.New(), reporter.ID, false},
	} {
		if got, err := target.IsReportable(e.ctx(), c.target, c.reporter); err != nil || got != c.want {
			t.Errorf("reportable %t, want %t (%v)", got, c.want, err)
		}
	}
}

func TestDescribeNamesTheAuthorAndHistoryAndSummariesQuoteTheRevision(t *testing.T) {
	e := newEnv(t)
	author, moderator := e.user(), e.user()
	long := strings.Repeat("д", 170)
	id := e.published(author, text, teacher)
	e.save(author, saveOpts{text: long, subject: ptr("Физика")})
	pending := e.pendingRevision(id).ID
	e.limits.restrict(author, wire.RestrictionCapabilityVote)
	target := e.m.Target()

	described, err := target.Describe(e.ctx(), pending, moderator.ID)
	if err != nil {
		t.Fatal(err)
	}
	d := described.(wire.TeacherReviewTarget)
	if d.Revision.ID != pending || d.Revision.Number != 2 || d.Revision.Text != long || d.Revision.Status != wire.ReviewRevisionStatusPending {
		t.Fatalf("revision %+v", d.Revision)
	}
	if d.Review.ID != id || d.Review.Status != wire.TeacherReviewStatusPending || d.Review.Shown == nil || d.Review.Shown.Text != text ||
		!d.Review.Anonymous || d.Review.Verification != wire.ReviewVerificationPending {
		t.Fatalf("review %+v", d.Review)
	}
	if d.Author.ISU != author.ISU {
		t.Fatalf("an anonymous author is named to moderators: %+v", d.Author)
	}
	if d.SubmitterHistory.Approved != 1 || d.SubmitterHistory.Rejected != 0 || len(d.SubmitterHistory.ActiveRestrictions) != 1 ||
		d.Reports == nil {
		t.Fatalf("history %+v, reports %+v", d.SubmitterHistory, d.Reports)
	}

	summaries, err := target.Summaries(e.ctx(), []uuid.UUID{pending, uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	s, ok := summaries[pending]
	if len(summaries) != 1 || !ok || s.OwnerID != author.ID || s.Review == nil || s.Review.ID != id ||
		s.Review.TeacherISU != teacher || *s.Review.SubjectTitle != "Физика" || s.Review.Excerpt != strings.Repeat("д", 160) ||
		s.Review.RevisionStatus != wire.ReviewRevisionStatusPending || s.Review.Hidden || !s.Review.Anonymous {
		t.Fatalf("summaries %+v", summaries)
	}

	subjects, err := target.NoticeSubjects(e.ctx(), []uuid.UUID{pending})
	if err != nil || subjects[pending].Review == nil || subjects[pending].Review.ID != id ||
		subjects[pending].Review.TeacherISU != teacher || *subjects[pending].Review.SubjectTitle != "Физика" {
		t.Fatalf("subjects %+v %v", subjects, err)
	}
	if empty, err := target.Summaries(e.ctx(), nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty %+v %v", empty, err)
	}
}

func TestDismissClearsTheReportsAndRestrictUserChangesNothing(t *testing.T) {
	e := newEnv(t)
	id := e.published(e.user(), text, teacher)
	shown := e.latestApproved(id).ID
	if _, err := e.s.report(e.ctx(), e.user().ID, id, wire.ModerationReportRequest{Reason: wire.ReportReasonSpam}); err != nil {
		t.Fatal(err)
	}
	target := e.m.Target()
	before, _ := target.State(e.ctx(), shown)

	for _, action := range []wire.ModerationAction{wire.ModerationActionDismiss, wire.ModerationActionRestrictUser} {
		decision := e.decision(action, nil)
		decision.CaseTargetID = shown
		if err := e.inTx(func(ctx context.Context) error { return target.Apply(ctx, action, shown, decision) }); err != nil {
			t.Fatal(err)
		}
	}
	if active, _ := e.mod.ActiveFor(e.ctx(), targetType, shown); len(active) != 0 {
		t.Fatalf("reports %+v", active)
	}
	if after, _ := target.State(e.ctx(), shown); after.RevisionStatus != before.RevisionStatus || after.HiddenAt != nil {
		t.Fatalf("state %+v", after)
	}
}
