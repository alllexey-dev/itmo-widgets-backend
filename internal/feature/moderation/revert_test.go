package moderation

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Kotlin ModerationRevertTest: every revertible action leaves the target, its cases and reports exactly as before the
// decision, and every refusal changes nothing. The fake targets stand for links and reviews.

const notRevertible = "Only an APPROVE, REJECT, HIDE, RESTORE or DISMISS decision of a moderator can be reverted"
const changed = "The target changed since the decision"

type reverting struct {
	*fixture
	moderator, admin uuid.UUID
}

func setupRevert(t *testing.T) *reverting {
	f := setup(t)
	return &reverting{fixture: f, moderator: f.user(t, wire.UserRoleModerator), admin: f.user(t, wire.UserRoleAdmin)}
}

// targetRows is the target, its cases and reports as the database has them.
func (r *reverting) targetRows(t *testing.T, id uuid.UUID) string {
	t.Helper()
	return r.rows(t, `SELECT * FROM test_targets WHERE id = $1`, id) +
		r.rows(t, `SELECT * FROM moderation_cases WHERE target_id = $1 ORDER BY opened_at, id`, id) +
		r.rows(t, `SELECT * FROM moderation_reports WHERE target_id = $1 ORDER BY id`, id)
}

func (r *reverting) caseRows(t *testing.T, caseID uuid.UUID) string {
	t.Helper()
	return r.rows(t, `SELECT * FROM moderation_cases WHERE id = $1`, caseID) +
		r.rows(t, `SELECT * FROM moderation_decisions WHERE case_id = $1 ORDER BY created_at, id`, caseID) +
		r.rows(t, `SELECT r.* FROM moderation_decision_reverts r JOIN moderation_decisions d ON d.id = r.decision_id
			WHERE d.case_id = $1`, caseID) +
		r.rows(t, `SELECT * FROM moderation_notices n JOIN moderation_decisions d ON d.id = n.decision_id
			WHERE d.case_id = $1`, caseID)
}

func (r *reverting) latest(t *testing.T, caseID uuid.UUID) uuid.UUID {
	t.Helper()
	history, err := r.s.store.decisionsOf(context.Background(), caseID)
	if err != nil || len(history) == 0 {
		t.Fatalf("%v %v", history, err)
	}
	return history[len(history)-1].ID
}

func (r *reverting) revert(t *testing.T, caller, caseID, decisionID uuid.UUID) wire.ModerationCase {
	t.Helper()
	out, err := r.s.revert(context.Background(), caller, caseID, decisionID)
	if err != nil {
		t.Fatalf("revert: %v", err)
	}
	return out
}

// refused reverts and expects the error, with every row as it was.
func (r *reverting) refused(t *testing.T, id, caseID, decisionID, caller uuid.UUID, code apierr.Code, message string) {
	t.Helper()
	before := r.targetRows(t, id) + r.caseRows(t, caseID)
	_, err := r.s.revert(context.Background(), caller, caseID, decisionID)
	wantError(t, err, code, message)
	if after := r.targetRows(t, id) + r.caseRows(t, caseID); after != before {
		t.Fatalf("half-undone:\n%s\n%s", before, after)
	}
}

// reported is a published target with three reports and an open REPORTS case.
func (r *reverting) reported(t *testing.T, target *fakeTarget) (uuid.UUID, uuid.UUID) {
	t.Helper()
	id, caseID := r.submit(t, target, r.user(t))
	r.decide(t, r.moderator, caseID, wire.ModerationActionApprove)
	r.later()
	reason := wire.ReportReasonSpam
	for range 3 {
		r.report(t, r.user(t), target, id, reason)
	}
	c := r.openCaseOf(t, target.typ, id)
	if c == nil || c.Reason != wire.ModerationCaseReasonReports {
		t.Fatalf("%+v", c)
	}
	return id, c.ID
}

// roundTrip decides, reverts a minute later and checks that every row of the target is as before the decision.
func (r *reverting) roundTrip(t *testing.T, id, caseID uuid.UUID, action wire.ModerationAction, note *string) {
	t.Helper()
	before := r.targetRows(t, id)
	out := r.decideWith(t, r.moderator, caseID, wire.ModerationDecisionRequest{Action: action, Note: note})
	taken := out.Decisions[len(out.Decisions)-1]
	if taken.Action != action || taken.RevertibleUntil == nil || !taken.RevertibleUntil.Equal(r.clock.Now().Add(window)) {
		t.Fatalf("%+v", taken)
	}
	if r.targetRows(t, id) == before {
		t.Fatalf("%s changed nothing", action)
	}
	r.later()
	reverted := r.revert(t, r.moderator, caseID, taken.ID)
	if after := r.targetRows(t, id); after != before {
		t.Fatalf("%s on %s:\n%s\n%s", action, r.links.typ, before, after)
	}
	for _, d := range reverted.Decisions {
		if d.ID == taken.ID && (d.RevertedAt == nil || !d.RevertedAt.Equal(r.clock.Now())) {
			t.Fatalf("%+v", d)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM moderation_notices WHERE decision_id = $1`, taken.ID); n != 0 {
		t.Fatal("the notice of a reverted decision stays")
	}
}

func TestApprovingAndRejectingASubmissionAreUndoneExactly(t *testing.T) {
	r := setupRevert(t)
	for _, target := range []*fakeTarget{r.links, r.review} {
		for _, c := range []struct {
			action wire.ModerationAction
			note   *string
		}{{wire.ModerationActionApprove, nil}, {wire.ModerationActionReject, ptr("Не по предмету")}} {
			id, caseID := r.submit(t, target, r.user(t))
			r.roundTrip(t, id, caseID, c.action, c.note)
			if got := r.caseRow(t, caseID); got.Reason != wire.ModerationCaseReasonSubmission ||
				got.Status != wire.ModerationCaseStatusOpen || got.ResolvedAt != nil {
				t.Fatalf("%+v", got)
			}
		}
	}
}

func TestRejectingHidingAndDismissingOnAReportsCaseAreUndoneWithTheDismissedReports(t *testing.T) {
	r := setupRevert(t)
	for _, target := range []*fakeTarget{r.links, r.review} {
		for _, action := range []wire.ModerationAction{wire.ModerationActionReject, wire.ModerationActionHide,
			wire.ModerationActionDismiss} {
			id, caseID := r.reported(t, target)
			r.roundTrip(t, id, caseID, action, ptr("Синтетическая причина"))
			if n := r.count(t, `SELECT count(*) FROM moderation_reports WHERE target_id = $1 AND dismissed_at IS NULL`, id); n != 3 {
				t.Fatalf("%s: %d active reports", action, n)
			}
		}
	}
}

func TestARestoreAppendedToAResolvedCaseIsUndoneAndTheCaseStaysResolved(t *testing.T) {
	r := setupRevert(t)
	for _, target := range []*fakeTarget{r.links, r.review} {
		id, caseID := r.reported(t, target)
		r.decide(t, r.moderator, caseID, wire.ModerationActionHide)
		r.later()
		resolvedAt := r.caseRow(t, caseID).ResolvedAt
		r.roundTrip(t, id, caseID, wire.ModerationActionRestore, nil)
		c := r.caseRow(t, caseID)
		if c.Status != wire.ModerationCaseStatusResolved || !c.ResolvedAt.Equal(*resolvedAt) {
			t.Fatalf("%+v", c)
		}
	}
}

func TestAHideAppendedToAnApprovedCaseIsUndoneAndTheCaseStaysResolved(t *testing.T) {
	r := setupRevert(t)
	for _, target := range []*fakeTarget{r.links, r.review} {
		id, caseID := r.submit(t, target, r.user(t))
		r.decide(t, r.moderator, caseID, wire.ModerationActionApprove)
		r.later()
		resolvedAt := r.caseRow(t, caseID).ResolvedAt
		r.roundTrip(t, id, caseID, wire.ModerationActionHide, nil)
		if c := r.caseRow(t, caseID); c.Status != wire.ModerationCaseStatusResolved || !c.ResolvedAt.Equal(*resolvedAt) {
			t.Fatalf("%+v", c)
		}
	}
}

func TestARevertedCaseReturnsToItsPlaceInTheQueueAndKeepsBothSteps(t *testing.T) {
	r := setupRevert(t)
	ctx := context.Background()
	_, older := r.submit(t, r.links, r.user(t))
	r.later()
	_, newer := r.submit(t, r.links, r.user(t))
	r.decide(t, r.moderator, older, wire.ModerationActionApprove)
	open, _ := r.s.store.casesByStatus(ctx, wire.ModerationCaseStatusOpen)
	if len(open) != 1 || open[0].ID != newer {
		t.Fatalf("%+v", open)
	}
	r.later()
	reverted := r.revert(t, r.moderator, older, r.latest(t, older))
	if reverted.Status != wire.ModerationCaseStatusOpen || !reverted.OpenedAt.Equal(start) {
		t.Fatalf("%+v", reverted)
	}
	open, _ = r.s.store.casesByStatus(ctx, wire.ModerationCaseStatusOpen)
	if len(open) != 2 || open[0].ID != older || open[1].ID != newer {
		t.Fatalf("%+v", open)
	}
	d := reverted.Decisions[0]
	if len(reverted.Decisions) != 1 || d.Action != wire.ModerationActionApprove || !d.RevertedAt.Equal(r.clock.Now()) ||
		d.RevertibleUntil != nil {
		t.Fatalf("%+v", reverted.Decisions)
	}
	if n := r.count(t, `SELECT count(*) FROM moderation_decision_reverts WHERE decision_id = $1 AND reverted_by = $2
		AND reverted_at = $3`, d.ID, r.moderator, r.clock.Now()); n != 1 {
		t.Fatal("no revert row")
	}
	// The case takes a new decision as before.
	if out := r.decide(t, r.moderator, older, wire.ModerationActionReject); out.Status != wire.ModerationCaseStatusResolved {
		t.Fatal(out.Status)
	}
}

func TestTheRevertWindowClosesAfterTenMinutes(t *testing.T) {
	r := setupRevert(t)
	for _, target := range []*fakeTarget{r.links, r.review} {
		id, caseID := r.submit(t, target, r.user(t))
		out := r.decide(t, r.moderator, caseID, wire.ModerationActionApprove)
		decided := out.Decisions[len(out.Decisions)-1]
		if !decided.RevertibleUntil.Equal(r.clock.Now().Add(window)) {
			t.Fatalf("%+v", decided)
		}
		r.clock.Set(decided.CreatedAt.Add(window + time.Second))
		r.refused(t, id, caseID, decided.ID, r.moderator, apierr.BusinessRule, "The revert window has passed")
		view, _ := r.s.caseView(context.Background(), r.moderator, caseID)
		if view.Decisions[0].RevertibleUntil != nil {
			t.Fatal("revertible after the window")
		}
		r.clock.Set(decided.CreatedAt.Add(window))
		if got := r.revert(t, r.moderator, caseID, decided.ID); got.Status != wire.ModerationCaseStatusOpen {
			t.Fatal("the window's last instant still counts")
		}
	}
}

func TestOnlyTheLatestDecisionIsRevertedAndOnlyOnce(t *testing.T) {
	r := setupRevert(t)
	id, caseID := r.reported(t, r.links)
	hide := r.decide(t, r.moderator, caseID, wire.ModerationActionHide).Decisions
	hideID := hide[len(hide)-1].ID
	r.later()
	restore := r.decide(t, r.moderator, caseID, wire.ModerationActionRestore).Decisions
	restoreID := restore[len(restore)-1].ID
	r.later()
	r.refused(t, id, caseID, hideID, r.moderator, apierr.BusinessRule, "Only the latest decision of a case can be reverted")
	r.revert(t, r.moderator, caseID, restoreID)
	r.refused(t, id, caseID, restoreID, r.moderator, apierr.BusinessRule, "The decision is already reverted")
	r.refused(t, id, caseID, hideID, r.moderator, apierr.BusinessRule, "Only the latest decision of a case can be reverted")
	r.refused(t, id, caseID, uuid.New(), r.moderator, apierr.NotFound, "Moderation decision not found")
	_, err := r.s.revert(context.Background(), r.moderator, uuid.New(), hideID)
	wantError(t, err, apierr.NotFound, "Moderation case not found")
}

func TestRestrictionsHidingAllAndPolicyDecisionsAreNotReverted(t *testing.T) {
	r := setupRevert(t)
	id, caseID := r.submit(t, r.links, r.user(t))
	restrict := r.decideWith(t, r.moderator, caseID, wire.ModerationDecisionRequest{Action: wire.ModerationActionRestrictUser,
		Restriction: &wire.RestrictionRequest{Capability: wire.RestrictionCapabilitySubmitResources, Days: ptr(1)}})
	r.refused(t, id, caseID, restrict.Decisions[0].ID, r.moderator, apierr.BusinessRule, notRevertible)
	r.later()
	hideAll := r.decide(t, r.moderator, caseID, wire.ModerationActionHideAllByUser)
	r.refused(t, id, caseID, hideAll.Decisions[1].ID, r.moderator, apierr.BusinessRule, notRevertible)

	automatic := r.links.add(t, r.user(t), "APPROVED")
	d, err := r.s.approveByPolicy(context.Background(), r.links.typ, automatic)
	if err != nil {
		t.Fatal(err)
	}
	view, _ := r.s.caseView(context.Background(), r.admin, d.CaseID)
	if view.Decisions[0].Actor != wire.ModerationActorPolicy || view.Decisions[0].RevertibleUntil != nil {
		t.Fatalf("%+v", view.Decisions)
	}
	for _, caller := range []uuid.UUID{r.moderator, r.admin} {
		r.refused(t, automatic, d.CaseID, d.ID, caller, apierr.BusinessRule, notRevertible)
	}
}

func TestADecisionWithoutASnapshotIsRefused(t *testing.T) {
	r := setupRevert(t)
	id, caseID := r.reported(t, r.links)
	old := uuid.New()
	r.exec(t, `INSERT INTO moderation_decisions (id, case_id, moderator_id, actor, action, created_at)
		VALUES ($1, $2, $3, 'MODERATOR', 'DISMISS', $4)`, old, caseID, r.moderator, r.clock.Now())
	r.exec(t, `UPDATE moderation_cases SET status = 'RESOLVED', resolved_at = $2 WHERE id = $1`, caseID, r.clock.Now())
	r.refused(t, id, caseID, old, r.moderator, apierr.BusinessRule,
		"The decision was taken before decisions could be reverted")
}

func TestAnEditOrADeletionByTheAuthorRefusesTheRevert(t *testing.T) {
	r := setupRevert(t)
	for _, target := range []*fakeTarget{r.links, r.review} {
		id, caseID := r.submit(t, target, r.user(t))
		r.decide(t, r.moderator, caseID, wire.ModerationActionApprove)
		r.later()
		target.edit(t, id, r.clock.Now())
		r.refused(t, id, caseID, r.latest(t, caseID), r.moderator, apierr.BusinessRule, changed)

		deleted, deletedCase := r.submit(t, target, r.user(t))
		r.decide(t, r.moderator, deletedCase, wire.ModerationActionReject)
		r.later()
		target.delete(t, deleted)
		r.refused(t, deleted, deletedCase, r.latest(t, deletedCase), r.moderator, apierr.BusinessRule,
			"The target was deleted since the decision")
	}
}

func TestAnotherDecisionOrAnotherOpenCaseRefusesTheRevert(t *testing.T) {
	r := setupRevert(t)
	for _, target := range []*fakeTarget{r.links, r.review} {
		id, caseID := r.submit(t, target, r.user(t))
		r.decide(t, r.moderator, caseID, wire.ModerationActionApprove)
		r.later()
		for range 3 {
			r.report(t, r.user(t), target, id, wire.ReportReasonSpam)
		}
		reports := r.openCaseOf(t, target.typ, id)
		if reports == nil || reports.ID == caseID {
			t.Fatalf("%+v", reports)
		}
		approval := r.latest(t, caseID)
		r.refused(t, id, caseID, approval, r.moderator, apierr.BusinessRule, "Another case for the target is open")
		r.decide(t, r.moderator, reports.ID, wire.ModerationActionHide)
		r.later()
		r.refused(t, id, caseID, approval, r.moderator, apierr.BusinessRule, changed)
	}
}

func TestTheDecidingModeratorAndAnAdminRevertAnotherModeratorOrAStudentMayNot(t *testing.T) {
	r := setupRevert(t)
	other := r.user(t, wire.UserRoleModerator)
	student := r.user(t)
	id, caseID := r.submit(t, r.links, r.user(t))
	decided := r.decide(t, r.moderator, caseID, wire.ModerationActionApprove).Decisions[0]
	r.later()
	ctx := context.Background()
	for caller, revertible := range map[uuid.UUID]bool{r.moderator: true, r.admin: true, other: false} {
		view, err := r.s.caseView(ctx, caller, caseID)
		if err != nil {
			t.Fatal(err)
		}
		until := view.Decisions[0].RevertibleUntil
		if revertible != (until != nil) || (until != nil && !until.Equal(decided.CreatedAt.Add(window))) {
			t.Fatalf("%v: %+v", revertible, view.Decisions[0])
		}
	}
	r.refused(t, id, caseID, decided.ID, other, apierr.PermissionDenied,
		"Only the deciding moderator or an admin can revert a decision")
	r.refused(t, id, caseID, decided.ID, student, apierr.PermissionDenied, "Moderator role required")
	if out := r.revert(t, r.admin, caseID, decided.ID); out.Status != wire.ModerationCaseStatusOpen {
		t.Fatal(out.Status)
	}
	if n := r.count(t, `SELECT count(*) FROM moderation_decision_reverts WHERE decision_id = $1 AND reverted_by = $2`,
		decided.ID, r.admin); n != 1 {
		t.Fatal("not reverted by the admin")
	}
}

func TestAModeratorNeverRevertsADecisionAboutTheirOwnContent(t *testing.T) {
	r := setupRevert(t)
	owner := r.user(t, wire.UserRoleAdmin)
	id, caseID := r.submit(t, r.links, owner)
	r.decide(t, owner, caseID, wire.ModerationActionApprove)
	r.later()
	r.revoke(t, owner, wire.UserRoleAdmin)
	r.grant(t, owner, wire.UserRoleModerator)
	view, _ := r.s.caseView(context.Background(), owner, caseID)
	if view.Decisions[0].RevertibleUntil != nil {
		t.Fatal("revertible by the owner")
	}
	r.refused(t, id, caseID, r.latest(t, caseID), owner, apierr.PermissionDenied,
		"Moderators cannot decide cases about their own content")

	// An admin's decision about a moderator's content is the admin's to revert, not the moderator's.
	other, otherCase := r.submit(t, r.links, owner)
	r.decide(t, r.admin, otherCase, wire.ModerationActionReject)
	r.later()
	r.refused(t, other, otherCase, r.latest(t, otherCase), owner, apierr.PermissionDenied,
		"Only the deciding moderator or an admin can revert a decision")
	if out := r.revert(t, r.admin, otherCase, r.latest(t, otherCase)); out.Status != wire.ModerationCaseStatusOpen {
		t.Fatal(out.Status)
	}
}
