package moderation

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Kotlin ModerationServiceTest, on PostgreSQL with the fake targets.

func TestApprovalOfAPendingSubmissionByPolicyIsToldAtOnceWithoutItsNote(t *testing.T) {
	f := setup(t)
	owner := f.user(t)
	id, caseID := f.submit(t, f.links, owner)
	ok, err := f.s.approveOpenByPolicy(context.Background(), f.links.typ, id, "ISU check: the author is in flow 1 of 20")
	if err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	c := f.caseRow(t, caseID)
	if c.Status != wire.ModerationCaseStatusResolved || !c.ResolvedAt.Equal(start) {
		t.Fatalf("%+v", c)
	}
	n := f.notices(t)
	if len(n) != 1 || n[0].RecipientID != owner || n[0].Outcome != wire.ModerationOutcomeApproved || n[0].Note != nil ||
		!n[0].DueAt.Equal(start) {
		t.Fatalf("%+v", n)
	}
	history, _ := f.s.store.decisionsOf(context.Background(), caseID)
	if len(history) != 1 || history[0].Actor != wire.ModerationActorPolicy || history[0].ModeratorID != nil ||
		*history[0].Note != "ISU check: the author is in flow 1 of 20" || n[0].DecisionID != history[0].ID {
		t.Fatalf("%+v", history)
	}
	if got := f.links.appliedActions(); len(got) != 1 || got[0] != wire.ModerationActionApprove {
		t.Fatalf("%v", got)
	}
}

func TestApproveOpenByPolicyLeavesOtherCasesAndRefusingTargets(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	owner := f.user(t)
	// No open case: a moderator decided first.
	id := f.links.add(t, owner, ports.TargetRevisionPending)
	if ok, err := f.s.approveOpenByPolicy(ctx, f.links.typ, id, "note"); err != nil || ok {
		t.Fatalf("%v %v", ok, err)
	}
	// A REPORTS case is no submission.
	if _, err := f.s.openCase(ctx, f.links.typ, id, wire.ModerationCaseReasonReports); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.s.approveOpenByPolicy(ctx, f.links.typ, id, "note"); err != nil || ok {
		t.Fatalf("%v %v", ok, err)
	}
	// The target refuses an automatic approval.
	refusing, caseID := f.submit(t, f.links, owner)
	f.links.set(t, refusing, "auto_approve", false)
	if ok, err := f.s.approveOpenByPolicy(ctx, f.links.typ, refusing, "note"); err != nil || ok {
		t.Fatalf("%v %v", ok, err)
	}
	if c := f.caseRow(t, caseID); c.Status != wire.ModerationCaseStatusOpen {
		t.Fatalf("%+v", c)
	}
	if len(f.notices(t)) != 0 {
		t.Fatal("a notice without an approval")
	}
}

func TestRejectionIsToldAfterTheRevertWindowAndItsGraceWithTheTrimmedNote(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	owner := f.user(t)
	id, caseID := f.submit(t, f.links, owner)
	f.decideWith(t, moderator, caseID, wire.ModerationDecisionRequest{Action: wire.ModerationActionReject,
		Note: ptr(" Не по предмету ")})
	n := f.notices(t)
	if len(n) != 1 || n[0].Outcome != wire.ModerationOutcomeRejected || *n[0].Note != "Не по предмету" ||
		n[0].TargetType != f.links.typ || n[0].TargetID != id || !n[0].DueAt.Equal(start.Add(window+noticeGrace)) {
		t.Fatalf("%+v", n)
	}
}

func TestTheAuthorIsToldOnlyWhatChangedForThem(t *testing.T) {
	pending := &ports.TargetState{RevisionStatus: ports.TargetRevisionPending, EditedAt: start}
	shown := &ports.TargetState{RevisionStatus: ports.TargetRevisionApproved, DecidedAt: &start, EditedAt: start}
	hidden := *shown
	hidden.HiddenAt = &start
	for _, c := range []struct {
		action wire.ModerationAction
		prior  *ports.TargetState
		want   wire.ModerationOutcome
	}{
		{wire.ModerationActionApprove, pending, wire.ModerationOutcomeApproved},
		{wire.ModerationActionApprove, nil, wire.ModerationOutcomeApproved},
		{wire.ModerationActionApprove, shown, ""},
		{wire.ModerationActionReject, pending, wire.ModerationOutcomeRejected},
		{wire.ModerationActionReject, shown, wire.ModerationOutcomeRejected},
		{wire.ModerationActionHide, shown, wire.ModerationOutcomeHidden},
		{wire.ModerationActionHide, &hidden, ""},
		{wire.ModerationActionRestore, &hidden, wire.ModerationOutcomeRestored},
		{wire.ModerationActionRestore, shown, ""},
		{wire.ModerationActionDismiss, shown, ""},
		{wire.ModerationActionRestrictUser, shown, ""},
		{wire.ModerationActionHideAllByUser, shown, ""},
	} {
		got, ok := outcomeOf(c.action, c.prior)
		if !ok {
			got = ""
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.action, got, c.want)
		}
	}
}

func TestOpeningAnExistingCaseIsIdempotent(t *testing.T) {
	f := setup(t)
	id, caseID := f.submit(t, f.links, f.user(t))
	again, err := f.s.openCase(context.Background(), f.links.typ, id, wire.ModerationCaseReasonReports)
	if err != nil || again != caseID {
		t.Fatalf("%s %v", again, err)
	}
	if n := f.count(t, `SELECT count(*) FROM moderation_cases`); n != 1 {
		t.Fatal(n)
	}
}

func TestAllActionsApplyTheDecisionAndResolveOnlyTerminalActions(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	owner := f.user(t)
	id, caseID := f.submit(t, f.links, owner)
	for _, a := range wire.ModerationAction("").EnumValues() {
		action := wire.ModerationAction(a)
		f.later()
		f.exec(t, `UPDATE moderation_cases SET status = 'OPEN', resolved_at = NULL WHERE id = $1`, caseID)
		f.exec(t, `UPDATE test_targets SET status = 'PENDING', decided_at = NULL, note = NULL, hidden_at = NULL WHERE id = $1`, id)
		request := wire.ModerationDecisionRequest{Action: action}
		if action == wire.ModerationActionRestrictUser {
			request.Restriction = &wire.RestrictionRequest{Capability: wire.RestrictionCapabilityVote, Days: ptr(7)}
		}
		out := f.decideWith(t, moderator, caseID, request)
		applied := f.links.appliedActions()
		if applied[len(applied)-1] != action {
			t.Fatalf("%s: %v", action, applied)
		}
		last := out.Decisions[len(out.Decisions)-1]
		if last.Action != action || *last.ModeratorID != moderator || last.Actor != wire.ModerationActorModerator {
			t.Fatalf("%+v", last)
		}
		c := f.caseRow(t, caseID)
		if resolvesCase(action) {
			if out.Status != wire.ModerationCaseStatusResolved || c.ResolvedAt == nil || !c.ResolvedAt.Equal(f.clock.Now()) {
				t.Fatalf("%s: %+v", action, c)
			}
		} else if out.Status != wire.ModerationCaseStatusOpen || c.ResolvedAt != nil {
			t.Fatalf("%s: %+v", action, c)
		}
		if out.Target.Target.(wire.SubjectLinkTarget).Revision.ID != id {
			t.Fatalf("%+v", out.Target)
		}
	}
	r, err := f.s.activeFor(context.Background(), owner)
	if err != nil || len(r) != 1 || r[0].Capability != wire.RestrictionCapabilityVote ||
		r[0].Reason != "Community rules violation" || r[0].ExpiresAt.Sub(r[0].StartsAt.Time) != 7*day {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestRoleAndOpenStatusAreRequiredBeforeAnyDecision(t *testing.T) {
	f := setup(t)
	student := f.user(t)
	moderator := f.user(t, wire.UserRoleModerator)
	_, caseID := f.submit(t, f.links, f.user(t))
	_, err := f.s.decide(context.Background(), student, caseID, wire.ModerationDecisionRequest{Action: wire.ModerationActionApprove})
	wantError(t, err, apierr.PermissionDenied, "Moderator role required")
	f.exec(t, `UPDATE moderation_cases SET status = 'RESOLVED', resolved_at = $2 WHERE id = $1`, caseID, start)
	_, err = f.s.decide(context.Background(), moderator, caseID, wire.ModerationDecisionRequest{Action: wire.ModerationActionApprove})
	wantError(t, err, apierr.BusinessRule, "Moderation case is already closed")
	_, err = f.s.decide(context.Background(), moderator, uuid.New(), wire.ModerationDecisionRequest{Action: wire.ModerationActionApprove})
	wantError(t, err, apierr.NotFound, "Moderation case not found")
	if f.count(t, `SELECT count(*) FROM moderation_decisions`) != 0 || len(f.links.appliedActions()) != 0 {
		t.Fatal("a refused decision was recorded")
	}
}

func TestAModeratorDecidesNoCaseAboutTheirOwnContent(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	_, caseID := f.submit(t, f.links, moderator)
	for _, a := range wire.ModerationAction("").EnumValues() {
		request := wire.ModerationDecisionRequest{Action: wire.ModerationAction(a)}
		if request.Action == wire.ModerationActionRestrictUser {
			request.Restriction = &wire.RestrictionRequest{Capability: wire.RestrictionCapabilityVote, Days: ptr(7)}
		}
		_, err := f.s.decide(context.Background(), moderator, caseID, request)
		wantError(t, err, apierr.PermissionDenied, "Moderators cannot decide cases about their own content")
	}
	if f.count(t, `SELECT count(*) FROM moderation_decisions`) != 0 || f.caseRow(t, caseID).Status != wire.ModerationCaseStatusOpen {
		t.Fatal("a refused decision was recorded")
	}
}

func TestAnAdminDecidesTheirOwnCaseButNeverRestrictsThemselves(t *testing.T) {
	f := setup(t)
	admin := f.user(t, wire.UserRoleAdmin)
	_, caseID := f.submit(t, f.links, admin)
	_, err := f.s.decide(context.Background(), admin, caseID, wire.ModerationDecisionRequest{
		Action: wire.ModerationActionRestrictUser, Restriction: &wire.RestrictionRequest{Capability: wire.RestrictionCapabilityVote, Days: ptr(7)}})
	wantError(t, err, apierr.PermissionDenied, "An admin cannot restrict themselves")
	if f.count(t, `SELECT count(*) FROM moderation_decisions`) != 0 {
		t.Fatal("recorded")
	}
	if out := f.decide(t, admin, caseID, wire.ModerationActionApprove); out.Status != wire.ModerationCaseStatusResolved {
		t.Fatal(out.Status)
	}
	// No notice to oneself.
	if len(f.notices(t)) != 0 {
		t.Fatal("a notice about one's own decision")
	}
}

func TestOnlyAnAdminRestrictsAModeratorOrAnAdmin(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	admin := f.user(t, wire.UserRoleAdmin)
	restrict := wire.ModerationDecisionRequest{Action: wire.ModerationActionRestrictUser,
		Restriction: &wire.RestrictionRequest{Capability: wire.RestrictionCapabilityAll, Days: ptr(7)}}
	for _, role := range []wire.UserRole{wire.UserRoleModerator, wire.UserRoleAdmin} {
		owner := f.user(t, role)
		_, caseID := f.submit(t, f.links, owner)
		_, err := f.s.decide(context.Background(), moderator, caseID, restrict)
		wantError(t, err, apierr.PermissionDenied, "Only an admin can restrict a moderator or an admin")
		out := f.decideWith(t, admin, caseID, restrict)
		if out.Decisions[len(out.Decisions)-1].Action != wire.ModerationActionRestrictUser {
			t.Fatalf("%+v", out)
		}
		// Hiding a moderator's content stays an ordinary decision.
		f.decide(t, moderator, caseID, wire.ModerationActionHide)
	}
}

func TestInvalidDecisionsAreRefusedBeforeAnything(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	_, caseID := f.submit(t, f.links, f.user(t))
	long := make([]rune, 501)
	for i := range long {
		long[i] = 'я'
	}
	for _, r := range []wire.ModerationDecisionRequest{
		{Action: wire.ModerationActionRestrictUser},
		{Action: wire.ModerationActionRestrictUser, Restriction: &wire.RestrictionRequest{Capability: wire.RestrictionCapabilityAll, Days: ptr(0)}},
		{Action: wire.ModerationActionApprove, Restriction: &wire.RestrictionRequest{Capability: wire.RestrictionCapabilityAll}},
		{Action: wire.ModerationActionReject, FlowID: ptr(int64(3))},
		{Action: wire.ModerationActionReject, Note: ptr(string(long))},
	} {
		_, err := f.s.decide(context.Background(), moderator, caseID, r)
		wantError(t, err, apierr.InvalidRequestData, "Invalid moderation decision")
	}
	// The same check refuses an unknown case only after the request.
	_, err := f.s.decide(context.Background(), moderator, uuid.New(), wire.ModerationDecisionRequest{Action: wire.ModerationActionRestrictUser})
	wantError(t, err, apierr.InvalidRequestData, "Invalid moderation decision")
	if f.count(t, `SELECT count(*) FROM moderation_decisions`) != 0 {
		t.Fatal("recorded")
	}
}

func TestAnApprovalWithAFlowRecordsTheFlowTheTargetChose(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	id, caseID := f.submit(t, f.links, f.user(t))
	_, err := f.s.decide(context.Background(), moderator, caseID, wire.ModerationDecisionRequest{
		Action: wire.ModerationActionApprove, FlowID: ptr(int64(-1))})
	wantError(t, err, apierr.InvalidRequestData, "Unknown flow")
	out := f.decideWith(t, moderator, caseID, wire.ModerationDecisionRequest{Action: wire.ModerationActionApprove,
		FlowID: ptr(int64(7))})
	if d := out.Decisions[0]; d.FlowID == nil || *d.FlowID != 7 {
		t.Fatalf("%+v", d)
	}
	s, _ := f.links.State(context.Background(), id)
	if s.FlowID == nil || *s.FlowID != 7 || s.RevisionStatus != ports.TargetRevisionApproved {
		t.Fatalf("%+v", s)
	}
}

func TestPolicyApprovalIsAResolvedSubmissionCaseWithAModeratorlessApproval(t *testing.T) {
	f := setup(t)
	target := uuid.New()
	d, err := f.s.approveByPolicy(context.Background(), wire.ModerationTargetTypeSubjectResource, target)
	if err != nil {
		t.Fatal(err)
	}
	if d.Actor != wire.ModerationActorPolicy || d.Action != wire.ModerationActionApprove || d.ModeratorID != nil ||
		d.CaseTargetID != target || d.Prior != nil {
		t.Fatalf("%+v", d)
	}
	c := f.caseRow(t, d.CaseID)
	if c.Status != wire.ModerationCaseStatusResolved || c.Reason != wire.ModerationCaseReasonSubmission ||
		!c.ResolvedAt.Equal(start) || !c.OpenedAt.Equal(start) {
		t.Fatalf("%+v", c)
	}
}

func TestWithdrawClosesOnlyAnExistingOpenCase(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if err := f.s.withdraw(ctx, f.links.typ, uuid.New(), nil); err != nil {
		t.Fatal(err)
	}
	id, caseID := f.submit(t, f.links, f.user(t))
	f.later()
	if err := f.s.withdraw(ctx, f.links.typ, id, nil); err != nil {
		t.Fatal(err)
	}
	c := f.caseRow(t, caseID)
	if c.Status != wire.ModerationCaseStatusWithdrawn || !c.ResolvedAt.Equal(f.clock.Now()) || c.WithdrawnBy != nil {
		t.Fatalf("%+v", c)
	}
}

func TestHideAllByUserWithdrawsTheOwnersOtherCasesAndLeavesItsOwnOpen(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	owner := f.user(t)
	_, caseID := f.submit(t, f.links, owner)
	_, other := f.submit(t, f.links, owner)
	out := f.decide(t, moderator, caseID, wire.ModerationActionHideAllByUser)
	if out.Status != wire.ModerationCaseStatusOpen {
		t.Fatal(out.Status)
	}
	o := f.caseRow(t, other)
	if o.Status != wire.ModerationCaseStatusWithdrawn || o.WithdrawnBy == nil || *o.WithdrawnBy != out.Decisions[0].ID {
		t.Fatalf("%+v", o)
	}
	withdrawals, err := f.s.store.withdrawals(context.Background(), []uuid.UUID{other})
	if err != nil || withdrawals[other] != caseID {
		t.Fatalf("%v %v", withdrawals, err)
	}
}

// A published target without reports has no open case: a moderator takes it down through the one that approved it.
func TestAResolvedCaseHidesWhatItApprovedAndTakesNothingElse(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	_, caseID := f.submit(t, f.links, f.user(t))
	f.decide(t, moderator, caseID, wire.ModerationActionApprove)
	for _, a := range wire.ModerationAction("").EnumValues() {
		action := wire.ModerationAction(a)
		if action == wire.ModerationActionHide || action == wire.ModerationActionRestore {
			continue
		}
		request := wire.ModerationDecisionRequest{Action: action}
		if action == wire.ModerationActionRestrictUser {
			request.Restriction = &wire.RestrictionRequest{Capability: wire.RestrictionCapabilityVote, Days: ptr(7)}
		}
		_, err := f.s.decide(context.Background(), moderator, caseID, request)
		wantError(t, err, apierr.BusinessRule, "Moderation case is already closed")
	}
	f.later()
	out := f.decide(t, moderator, caseID, wire.ModerationActionHide)
	if applied := f.links.appliedActions(); out.Status != wire.ModerationCaseStatusResolved || len(out.Decisions) != 2 ||
		applied[len(applied)-1] != wire.ModerationActionHide {
		t.Fatalf("%+v %v", out, applied)
	}
}

func TestDecidableCasesAreTheOpenOneElseTheLatestResolved(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	moderator := f.user(t, wire.UserRoleModerator)
	links := f.links.typ
	approved, first := f.submit(t, f.links, f.user(t))
	f.decide(t, moderator, first, wire.ModerationActionApprove)
	withdrawn, _ := f.submit(t, f.links, f.user(t))
	if err := f.d.InTx(ctx, func(ctx context.Context) error { return f.s.withdraw(ctx, links, withdrawn, nil) }); err != nil {
		t.Fatal(err)
	}
	want := func(id uuid.UUID) {
		t.Helper()
		got, err := f.m.Cases().DecidableCases(ctx, links, []uuid.UUID{approved, withdrawn, uuid.New()})
		if err != nil || len(got) != 1 || got[approved] != id {
			t.Fatalf("%v %v, want %s", got, err, id)
		}
	}
	want(first)
	f.later()
	second, err := f.s.openCase(ctx, links, approved, wire.ModerationCaseReasonReports)
	if err != nil {
		t.Fatal(err)
	}
	want(second)
	f.decide(t, moderator, second, wire.ModerationActionDismiss)
	want(second)
}

func TestAClosedCaseTakesARestoreAndAMissingTargetIsNull(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	id, caseID := f.submit(t, f.links, f.user(t))
	f.decide(t, moderator, caseID, wire.ModerationActionHide)
	f.later()
	if out := f.decide(t, moderator, caseID, wire.ModerationActionRestore); out.Status != wire.ModerationCaseStatusResolved ||
		len(out.Decisions) != 2 {
		t.Fatalf("%+v", out)
	}
	f.links.delete(t, id)
	out, err := f.s.caseView(context.Background(), moderator, caseID)
	if err != nil || out.Target != nil {
		t.Fatalf("%+v %v", out, err)
	}
	// An open case about a deleted target fails as the target does.
	gone, openID := f.submit(t, f.links, f.user(t))
	f.links.delete(t, gone)
	_, err = f.s.caseView(context.Background(), moderator, openID)
	wantError(t, err, apierr.NotFound, "Subject link not found")
}

func TestAnUnregisteredTargetTypeIsUnsupported(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	f.s.targets = newRegistry()
	f.s.targets.Register(f.links)
	id := uuid.New()
	caseID, err := f.s.openCase(context.Background(), wire.ModerationTargetTypeTeacherReview, id, wire.ModerationCaseReasonSubmission)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.s.decide(context.Background(), moderator, caseID, wire.ModerationDecisionRequest{Action: wire.ModerationActionApprove})
	wantError(t, err, apierr.InvalidRequestData, "Unsupported moderation target")
	defer func() {
		if recover() == nil {
			t.Fatal("a second target of a type is accepted")
		}
	}()
	f.s.targets.Register(f.links)
}

// notices are the stored notices, oldest decision first.
func (f *fixture) notices(t *testing.T) []noticeRow {
	t.Helper()
	ctx := context.Background()
	rows, err := f.d.Q(ctx).Query(ctx, `SELECT `+noticeColumns+` FROM moderation_notices ORDER BY decided_at, decision_id`)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, scanNotice)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
