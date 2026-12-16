package reviews

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// target is moderation's ModerationTarget for TEACHER_REVIEW: case targets are revisions. Every method joins
// moderation's transaction, which holds the advisory lock of the type.
type target struct{ s *service }

var _ ports.ModerationTarget = target{}

func (target) TargetType() wire.ModerationTargetType { return targetType }

// revision is the target revision with its review; 404 when either is gone.
func (t target) revision(ctx context.Context, id uuid.UUID) (*revision, *review, error) {
	x, err := t.s.store.revisionByID(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if x == nil {
		return nil, nil, apierr.NotFoundf("Review revision not found")
	}
	r, err := t.s.store.reviewByID(ctx, x.ReviewID)
	if err != nil {
		return nil, nil, err
	}
	if r == nil {
		return nil, nil, apierr.NotFoundf("Review revision not found")
	}
	return x, r, nil
}

func (t target) OwnerID(ctx context.Context, targetID uuid.UUID) (uuid.UUID, error) {
	_, r, err := t.revision(ctx, targetID)
	if err != nil {
		return uuid.Nil, err
	}
	return r.AuthorID, nil
}

// IsReportable: the revision is another author's and it is the content others see now.
func (t target) IsReportable(ctx context.Context, targetID, reporterID uuid.UUID) (bool, error) {
	x, r, err := t.revision(ctx, targetID)
	if err != nil {
		if apierr.From(err).Code == apierr.NotFound {
			return false, nil
		}
		return false, err
	}
	if r.AuthorID == reporterID {
		return false, nil
	}
	shown, err := t.s.shown(ctx, r)
	if err != nil {
		return false, err
	}
	return shown != nil && shown.ID == x.ID, nil
}

// CanAutoApprove: teacher reviews are always premoderated.
func (target) CanAutoApprove(context.Context, uuid.UUID) (bool, error) { return false, nil }

// State is the revision's outcome with its review's hiding and last content edit.
func (t target) State(ctx context.Context, targetID uuid.UUID) (*ports.TargetState, error) {
	x, r, err := t.revision(ctx, targetID)
	if err != nil {
		if apierr.From(err).Code == apierr.NotFound {
			return nil, nil
		}
		return nil, err
	}
	state := stateOf(x, r)
	return &state, nil
}

func stateOf(x *revision, r *review) ports.TargetState {
	return ports.TargetState{
		RevisionStatus: ports.TargetRevisionStatus(x.Status),
		DecidedAt:      x.DecidedAt,
		Note:           x.Note,
		HiddenAt:       r.HiddenAt,
		EditedAt:       r.UpdatedAt,
	}
}

// ApprovalFlow: a review has no flow to change (the Kotlin default of the target).
func (target) ApprovalFlow(context.Context, uuid.UUID, int64) (*int64, error) {
	return nil, apierr.InvalidRequestDataf("The target has no flow to change")
}

// Apply: APPROVE publishes a pending revision (an approved one stays as is). REJECT declines a pending revision or
// withdraws an approved one, so others fall back to the previous approved content. HIDE and RESTORE set and clear the
// review's hidden_at (after has the rule of all four).
func (t target) Apply(ctx context.Context, action wire.ModerationAction, targetID uuid.UUID, decision ports.ModerationDecision) error {
	x, r, err := t.revision(ctx, targetID)
	if err != nil {
		return err
	}
	switch action {
	case wire.ModerationActionApprove, wire.ModerationActionReject, wire.ModerationActionHide, wire.ModerationActionRestore:
		next, err := after(stateOf(x, r), action, decision)
		if err != nil {
			return err
		}
		return t.write(ctx, x, next)
	case wire.ModerationActionDismiss:
		return t.s.deps.Reports.DismissAll(ctx, decision)
	case wire.ModerationActionRestrictUser:
		return nil
	case wire.ModerationActionHideAllByUser:
		return t.hideAllBy(ctx, r.AuthorID, targetID, decision)
	}
	return fmt.Errorf("reviews: unknown moderation action %s", action)
}

// Revert writes back the revision and review state the decision found, and the reports a DISMISS dismissed.
func (t target) Revert(ctx context.Context, targetID uuid.UUID, decision ports.ModerationDecision) error {
	if decision.Prior == nil {
		return errors.New("reviews: revert of a decision without a prior state")
	}
	x, _, err := t.revision(ctx, targetID)
	if err != nil {
		return err
	}
	if err := t.write(ctx, x, decision.Prior.Target); err != nil {
		return err
	}
	if decision.Action == wire.ModerationActionDismiss {
		return t.s.deps.Reports.RestoreDismissedBy(ctx, decision)
	}
	return nil
}

// write stores state on the revision and its review; the review's updated_at is the owner's and stays.
func (t target) write(ctx context.Context, x *revision, state ports.TargetState) error {
	x.Status, x.DecidedAt, x.Note = wire.ReviewRevisionStatus(state.RevisionStatus), state.DecidedAt, state.Note
	if err := t.s.store.setOutcome(ctx, x); err != nil {
		return err
	}
	return t.s.store.setHidden(ctx, x.ReviewID, state.HiddenAt)
}

// hideAllBy hides every published review of the author and rejects their pending revisions; the initiating case
// stays open for the moderator's next decision, the other cases of rejected revisions are withdrawn by the decision.
func (t target) hideAllBy(ctx context.Context, authorID, initiating uuid.UUID, decision ports.ModerationDecision) error {
	reviews, err := t.s.store.byAuthor(ctx, authorID)
	if err != nil {
		return err
	}
	var visible []uuid.UUID
	for _, r := range reviews {
		if r.HiddenAt == nil {
			visible = append(visible, r.ID)
		}
	}
	if len(visible) > 0 {
		published, err := t.s.store.latestApprovedIn(ctx, visible)
		if err != nil {
			return err
		}
		hiddenAt := decision.CreatedAt
		for _, id := range visible {
			if _, ok := published[id]; ok {
				if err := t.s.store.setHidden(ctx, id, &hiddenAt); err != nil {
					return err
				}
			}
		}
	}
	pending, err := t.s.store.pendingByAuthor(ctx, authorID)
	if err != nil {
		return err
	}
	for i := range pending {
		x := &pending[i]
		decided := decision.CreatedAt
		x.Status, x.DecidedAt, x.Note = wire.ReviewRevisionStatusRejected, &decided, decision.Note
		if err := t.s.store.setOutcome(ctx, x); err != nil {
			return err
		}
		if x.ID != initiating {
			by := decision
			if err := t.s.deps.Cases.Withdraw(ctx, targetType, x.ID, &by); err != nil {
				return err
			}
		}
	}
	return nil
}

// after is the state decision leaves when it takes action on state (Kotlin TargetState.after, the single rule by which
// a target applies a revertible action). An APPROVE with a flow also moves the revision to it; reviews keep no flow.
func after(state ports.TargetState, action wire.ModerationAction, decision ports.ModerationDecision) (ports.TargetState, error) {
	decided := func(status ports.TargetRevisionStatus) ports.TargetState {
		next := state
		at := decision.CreatedAt
		next.RevisionStatus, next.DecidedAt, next.Note = status, &at, decision.Note
		return next
	}
	switch action {
	case wire.ModerationActionApprove:
		var next ports.TargetState
		switch state.RevisionStatus {
		case ports.TargetRevisionPending:
			next = decided(ports.TargetRevisionApproved)
		case ports.TargetRevisionApproved:
			next = state
		default:
			return state, apierr.BusinessRulef("Only a pending revision can be approved")
		}
		if decision.FlowID != nil {
			flow := *decision.FlowID
			next.FlowID = &flow
		}
		return next, nil
	case wire.ModerationActionReject:
		switch state.RevisionStatus {
		case ports.TargetRevisionPending, ports.TargetRevisionApproved:
			return decided(ports.TargetRevisionRejected), nil
		default:
			return state, apierr.BusinessRulef("Only a pending or approved revision can be rejected")
		}
	case wire.ModerationActionHide:
		next := state
		if next.HiddenAt == nil {
			at := decision.CreatedAt
			next.HiddenAt = &at
		}
		return next, nil
	case wire.ModerationActionRestore:
		next := state
		next.HiddenAt = nil
		return next, nil
	case wire.ModerationActionDismiss:
		return state, nil
	}
	return state, fmt.Errorf("reviews: %s does not act on one target", action)
}

// Describe is the revision as the case page shows it to viewerID: the reviewed content, the review others see now,
// the author (named to moderators even when anonymous), the active reports and the author's history.
func (t target) Describe(ctx context.Context, targetID, viewerID uuid.UUID) (wire.ModerationCaseTarget, error) {
	x, r, err := t.revision(ctx, targetID)
	if err != nil {
		return nil, err
	}
	approved, err := t.s.store.countByAuthorAndStatus(ctx, r.AuthorID, wire.ReviewRevisionStatusApproved)
	if err != nil {
		return nil, err
	}
	rejected, err := t.s.store.countByAuthorAndStatus(ctx, r.AuthorID, wire.ReviewRevisionStatusRejected)
	if err != nil {
		return nil, err
	}
	dismissed, err := t.s.deps.Reports.DismissedCountOf(ctx, r.AuthorID)
	if err != nil {
		return nil, err
	}
	restrictions, err := t.s.deps.Restrictions.ActiveFor(ctx, r.AuthorID)
	if err != nil {
		return nil, err
	}
	if restrictions == nil {
		restrictions = []wire.UserRestriction{}
	}
	moderated, err := t.s.moderated(ctx, r)
	if err != nil {
		return nil, err
	}
	viewer, err := t.s.user(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	author, err := t.s.user(ctx, r.AuthorID)
	if err != nil {
		return nil, err
	}
	authorData, err := t.s.deps.Privacy.UserDataFor(ctx, viewer, author)
	if err != nil {
		return nil, err
	}
	reports, err := t.s.deps.Reports.ActiveFor(ctx, targetType, targetID)
	if err != nil {
		return nil, err
	}
	if reports == nil {
		reports = []wire.ModerationReport{}
	}
	return wire.TeacherReviewTarget{
		Revision: revisionDTO(*x),
		Review:   moderated,
		Author:   authorData,
		Reports:  reports,
		SubmitterHistory: wire.SubmitterHistory{
			Approved: approved, Rejected: rejected, DismissedReports: dismissed, ActiveRestrictions: restrictions,
		},
	}, nil
}

// Summaries are the queue rows of the existing revisions among targetIDs; the teacher is named by the caller after
// its transaction, never stored.
func (t target) Summaries(ctx context.Context, targetIDs []uuid.UUID) (map[uuid.UUID]ports.CaseTargetSummary, error) {
	out := map[uuid.UUID]ports.CaseTargetSummary{}
	pairs, err := t.withReviews(ctx, targetIDs)
	if err != nil {
		return nil, err
	}
	for _, p := range pairs {
		out[p.x.ID] = ports.CaseTargetSummary{
			OwnerID: p.r.AuthorID,
			Review: &wire.AdminReviewSummary{
				ID: p.r.ID, TeacherISU: p.r.TeacherISU, SubjectTitle: p.x.SubjectTitle, Excerpt: takeRunes(p.x.Text, excerptLength),
				Score: p.r.Score, Hidden: p.r.HiddenAt != nil, Anonymous: p.r.Anonymous, RevisionStatus: p.x.Status,
			},
		}
	}
	return out, nil
}

// NoticeSubjects are what the author's notices name; the teacher is named by the caller after its transaction.
func (t target) NoticeSubjects(ctx context.Context, targetIDs []uuid.UUID) (map[uuid.UUID]ports.NoticeSubject, error) {
	out := map[uuid.UUID]ports.NoticeSubject{}
	pairs, err := t.withReviews(ctx, targetIDs)
	if err != nil {
		return nil, err
	}
	for _, p := range pairs {
		out[p.x.ID] = ports.NoticeSubject{Review: &ports.NoticeSubjectReview{ID: p.r.ID, TeacherISU: p.r.TeacherISU, SubjectTitle: p.x.SubjectTitle}}
	}
	return out, nil
}

type revisionOf struct {
	x revision
	r review
}

// withReviews are the revisions among ids with their reviews, in two queries.
func (t target) withReviews(ctx context.Context, ids []uuid.UUID) ([]revisionOf, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	revisions, err := t.s.store.revisionsByIDs(ctx, ids)
	if err != nil || len(revisions) == 0 {
		return nil, err
	}
	reviewIDs := make([]uuid.UUID, len(revisions))
	for i, x := range revisions {
		reviewIDs[i] = x.ReviewID
	}
	reviews, err := t.s.store.reviews(ctx, `WHERE r.id = ANY($1)`, reviewIDs)
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]review, len(reviews))
	for _, r := range reviews {
		byID[r.ID] = r
	}
	out := make([]revisionOf, 0, len(revisions))
	for _, x := range revisions {
		if r, ok := byID[x.ReviewID]; ok {
			out = append(out, revisionOf{x, r})
		}
	}
	return out, nil
}

// takeRunes is the first n code points of s.
func takeRunes(s string, n int) string {
	i := 0
	for at := range s {
		if i == n {
			return s[:at]
		}
		i++
	}
	return s
}
