package links

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// target is the SUBJECT_RESOURCE moderation target: case targets are link revisions. Every method joins moderation's
// tx, which holds the advisory lock of the type.
type target struct{ s *service }

var _ ports.ModerationTarget = target{}

func (target) TargetType() wire.ModerationTargetType { return targetType }

func (t target) revision(ctx context.Context, id uuid.UUID) (revision, link, error) {
	r, err := t.s.st.findRevision(ctx, id)
	if err != nil {
		return revision{}, link{}, err
	}
	if r == nil {
		return revision{}, link{}, apierr.NotFoundf("Link revision not found")
	}
	l, err := t.s.st.findLink(ctx, r.LinkID)
	if err != nil {
		return revision{}, link{}, err
	}
	if l == nil {
		return revision{}, link{}, fmt.Errorf("link %s of revision %s is missing", r.LinkID, r.ID)
	}
	return *r, *l, nil
}

// find is the revision with its link; ok false when there is none.
func (t target) find(ctx context.Context, id uuid.UUID) (revision, link, bool, error) {
	r, err := t.s.st.findRevision(ctx, id)
	if err != nil || r == nil {
		return revision{}, link{}, false, err
	}
	l, err := t.s.st.findLink(ctx, r.LinkID)
	if err != nil || l == nil {
		return revision{}, link{}, false, err
	}
	return *r, *l, true, nil
}

func (t target) OwnerID(ctx context.Context, targetID uuid.UUID) (uuid.UUID, error) {
	_, l, err := t.revision(ctx, targetID)
	return l.OwnerID, err
}

func (t target) IsReportable(ctx context.Context, targetID, reporterID uuid.UUID) (bool, error) {
	r, l, ok, err := t.find(ctx, targetID)
	if err != nil || !ok || l.OwnerID == reporterID {
		return false, err
	}
	sl, err := t.s.shownOne(ctx, reporterID, l)
	if err != nil || sl == nil {
		return false, err
	}
	return sl.rev.ID == r.ID, nil
}

// CanAutoApprove: a hidden link keeps its pending revision for a moderator even when premoderation is switched off.
func (t target) CanAutoApprove(ctx context.Context, targetID uuid.UUID) (bool, error) {
	r, l, ok, err := t.find(ctx, targetID)
	if err != nil || !ok {
		return false, err
	}
	return r.Status == wire.LinkRevisionStatusPending && l.HiddenAt == nil, nil
}

// State is the revision's outcome with its link's hiding and last owner edit.
func (t target) State(ctx context.Context, targetID uuid.UUID) (*ports.TargetState, error) {
	r, l, ok, err := t.find(ctx, targetID)
	if err != nil || !ok {
		return nil, err
	}
	state := stateOf(r, l)
	return &state, nil
}

func stateOf(r revision, l link) ports.TargetState {
	return ports.TargetState{RevisionStatus: ports.TargetRevisionStatus(r.Status), DecidedAt: r.DecidedAt, Note: r.Note,
		HiddenAt: l.HiddenAt, EditedAt: l.UpdatedAt, FlowID: r.FlowID}
}

// Apply: APPROVE publishes a pending revision (an approved one stays as is). REJECT declines a pending revision or
// withdraws an approved one, so others fall back to the previous approved content. HIDE and RESTORE set and clear the
// link's hidden_at (after has the rule of all four).
func (t target) Apply(ctx context.Context, action wire.ModerationAction, targetID uuid.UUID, decision ports.ModerationDecision) error {
	r, l, err := t.revision(ctx, targetID)
	if err != nil {
		return err
	}
	switch action {
	case wire.ModerationActionApprove, wire.ModerationActionReject, wire.ModerationActionHide, wire.ModerationActionRestore:
		state, err := after(stateOf(r, l), action, decision)
		if err != nil {
			return err
		}
		return t.write(ctx, r, l, state)
	case wire.ModerationActionDismiss:
		return t.s.reports.DismissAll(ctx, decision)
	case wire.ModerationActionRestrictUser:
		return nil
	case wire.ModerationActionHideAllByUser:
		return t.hideAllBy(ctx, l.OwnerID, targetID, decision)
	}
	return fmt.Errorf("unknown moderation action %s", action)
}

// Revert writes back the revision and link state the decision found, and the reports a DISMISS dismissed.
func (t target) Revert(ctx context.Context, targetID uuid.UUID, decision ports.ModerationDecision) error {
	r, l, err := t.revision(ctx, targetID)
	if err != nil {
		return err
	}
	if decision.Prior == nil {
		return errors.New("a reverted decision has no prior state")
	}
	if err := t.write(ctx, r, l, decision.Prior.Target); err != nil {
		return err
	}
	if decision.Action == wire.ModerationActionDismiss {
		return t.s.reports.RestoreDismissedBy(ctx, decision)
	}
	return nil
}

// ApprovalFlow: a FLOW revision may be approved for another flow of the options its author sent, and an ALL revision
// narrowed to one of them: it becomes a FLOW revision of that flow.
func (t target) ApprovalFlow(ctx context.Context, targetID uuid.UUID, flowID int64) (*int64, error) {
	r, _, err := t.revision(ctx, targetID)
	if err != nil {
		return nil, err
	}
	if r.Visibility == wire.LinkVisibilityPrivate {
		return nil, apierr.InvalidRequestDataf("Only a FLOW or ALL link can be approved for a flow")
	}
	options, err := decodeOptions(r.FlowOptions)
	if err != nil {
		return nil, err
	}
	if options == nil {
		return nil, apierr.InvalidRequestDataf("The link has no flow options")
	}
	found := false
	for _, o := range *options {
		found = found || o.FlowID == flowID
	}
	if !found {
		return nil, apierr.InvalidRequestDataf("The flow must be one of the link's flow options")
	}
	if r.FlowID != nil && *r.FlowID == flowID {
		return nil, nil
	}
	return &flowID, nil
}

func (t target) Describe(ctx context.Context, targetID, viewerID uuid.UUID) (wire.ModerationCaseTarget, error) {
	r, l, err := t.revision(ctx, targetID)
	if err != nil {
		return nil, err
	}
	s := t.s
	owner, err := s.user(ctx, l.OwnerID)
	if err != nil {
		return nil, err
	}
	viewer, err := s.user(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	var history wire.SubmitterHistory
	if history.Approved, err = s.st.countByOwnerAndStatus(ctx, owner.ID, wire.LinkRevisionStatusApproved); err != nil {
		return nil, err
	}
	if history.Rejected, err = s.st.countByOwnerAndStatus(ctx, owner.ID, wire.LinkRevisionStatusRejected); err != nil {
		return nil, err
	}
	if history.DismissedReports, err = s.reports.DismissedCountOf(ctx, owner.ID); err != nil {
		return nil, err
	}
	if history.ActiveRestrictions, err = s.restrictions.ActiveFor(ctx, owner.ID); err != nil {
		return nil, err
	}
	rev, err := revisionWire(r)
	if err != nil {
		return nil, err
	}
	moderated, err := s.moderated(ctx, viewer, l, r)
	if err != nil {
		return nil, err
	}
	author, err := s.privacy.UserDataFor(ctx, viewer, owner)
	if err != nil {
		return nil, err
	}
	reports, err := s.reports.ActiveFor(ctx, targetType, targetID)
	if err != nil {
		return nil, err
	}
	published, err := t.publishedBeside(ctx, viewer, l, r)
	if err != nil {
		return nil, err
	}
	return wire.SubjectLinkTarget{Revision: rev, Link: moderated, Author: author, Reports: reports,
		SubmitterHistory: history, Published: published}, nil
}

// publishedBeside are the other published links of the subject and period, whatever their audience: links to the
// reviewed address first, then by category, score and age.
func (t target) publishedBeside(ctx context.Context, viewer ports.User, l link, reviewed revision) ([]wire.PublishedSubjectLink, error) {
	s := t.s
	candidates, err := s.st.findVisibleCandidates(ctx, l.SubjectID, l.PeriodKey)
	if err != nil {
		return nil, err
	}
	candidates = slices.DeleteFunc(candidates, func(other link) bool { return other.ID == l.ID })
	byID := make(map[uuid.UUID]link, len(candidates))
	ids := make([]uuid.UUID, len(candidates))
	for i, other := range candidates {
		ids[i], byID[other.ID] = other.ID, other
	}
	revisions, err := s.st.latestApprovedIn(ctx, ids)
	if err != nil {
		return nil, err
	}
	same := func(r revision) int {
		if r.NormalizedURL == reviewed.NormalizedURL {
			return 0
		}
		return 1
	}
	categories := wire.LinkCategory("").EnumValues()
	slices.SortFunc(revisions, func(a, b revision) int {
		x, y := byID[a.LinkID], byID[b.LinkID]
		return cmp.Or(cmp.Compare(same(a), same(b)),
			cmp.Compare(slices.Index(categories, string(a.Category)), slices.Index(categories, string(b.Category))),
			cmp.Compare(y.Score, x.Score), x.CreatedAt.Compare(y.CreatedAt), bytes.Compare(x.ID[:], y.ID[:]))
	})
	revisions = revisions[:min(len(revisions), publishedLimit)]
	shown := make([]shownLink, len(revisions))
	for i, r := range revisions {
		shown[i] = shownLink{byID[r.LinkID], r}
	}
	links, err := s.published(ctx, viewer, shown)
	if err != nil {
		return nil, err
	}
	shownIDs := make([]uuid.UUID, len(revisions))
	for i, r := range revisions {
		shownIDs[i] = r.ID
	}
	cases, err := s.cases.DecidableCases(ctx, targetType, shownIDs)
	if err != nil {
		return nil, err
	}
	out := make([]wire.PublishedSubjectLink, len(links))
	for i, published := range links {
		out[i] = wire.PublishedSubjectLink{Link: published, SameURL: same(revisions[i]) == 0}
		if id, ok := cases[revisions[i].ID]; ok {
			out[i].CaseID = &id
		}
	}
	return out, nil
}

func (t target) Summaries(ctx context.Context, targetIDs []uuid.UUID) (map[uuid.UUID]ports.CaseTargetSummary, error) {
	out := map[uuid.UUID]ports.CaseTargetSummary{}
	revisions, links, err := t.withLinks(ctx, targetIDs)
	if err != nil {
		return nil, err
	}
	for _, r := range revisions {
		l := links[r.LinkID]
		rev, err := revisionWire(r)
		if err != nil {
			return nil, err
		}
		out[r.ID] = ports.CaseTargetSummary{
			Revision: &rev,
			Link: &wire.AdminLinkSummary{ID: l.ID, SubjectID: l.SubjectID, SubjectName: l.SubjectName,
				PeriodKey: l.PeriodKey, Score: l.Score, Hidden: l.HiddenAt != nil},
			OwnerID: l.OwnerID,
		}
	}
	return out, nil
}

func (t target) NoticeSubjects(ctx context.Context, targetIDs []uuid.UUID) (map[uuid.UUID]ports.NoticeSubject, error) {
	out := map[uuid.UUID]ports.NoticeSubject{}
	revisions, links, err := t.withLinks(ctx, targetIDs)
	if err != nil {
		return nil, err
	}
	for _, r := range revisions {
		l := links[r.LinkID]
		// Stored URLs are normalized `https://<host>...`, so the host is always there.
		host := r.URL
		if u, err := url.Parse(r.URL); err == nil && u.Hostname() != "" {
			host = u.Hostname()
		}
		out[r.ID] = ports.NoticeSubject{Link: &ports.NoticeSubjectLink{ID: l.ID, SubjectID: l.SubjectID,
			SubjectName: l.SubjectName, PeriodKey: l.PeriodKey, Title: r.Title, Host: host}}
	}
	return out, nil
}

// withLinks are the revisions of ids with their links.
func (t target) withLinks(ctx context.Context, ids []uuid.UUID) ([]revision, map[uuid.UUID]link, error) {
	if len(ids) == 0 {
		return nil, nil, nil
	}
	revisions, err := t.s.st.revisionsByIDs(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	linkIDs := make([]uuid.UUID, len(revisions))
	for i, r := range revisions {
		linkIDs[i] = r.LinkID
	}
	rows, err := t.s.st.linksByIDs(ctx, linkIDs)
	if err != nil {
		return nil, nil, err
	}
	links := map[uuid.UUID]link{}
	for _, l := range rows {
		links[l.ID] = l
	}
	return revisions, links, nil
}

// write stores state on the revision and its link. A new flow of the revision moves the link row too while the owner's
// current content is that revision, so the owner sees the flow others see; a revert moves both back by the same rule.
// Only FLOW and ALL revisions change flow, and the flow decides between them: a flow makes the revision FLOW, none
// makes it ALL again.
func (t target) write(ctx context.Context, r revision, l link, state ports.TargetState) error {
	if !equalPtr(r.FlowID, state.FlowID) {
		visibility := wire.LinkVisibilityAll
		if state.FlowID != nil {
			visibility = wire.LinkVisibilityFlow
		}
		holds := l.Visibility == r.Visibility && equalPtr(l.FlowID, r.FlowID)
		if holds {
			latest, err := t.s.st.latest(ctx, l.ID)
			if err != nil {
				return err
			}
			holds = latest != nil && latest.ID == r.ID
		}
		if holds {
			l.Visibility = visibility
			l.FlowID = state.FlowID
		}
		r.Visibility = visibility
		r.FlowID = state.FlowID
	}
	r.Status = wire.LinkRevisionStatus(state.RevisionStatus)
	r.DecidedAt = state.DecidedAt
	r.Note = state.Note
	l.HiddenAt = state.HiddenAt
	if err := t.s.st.updateRevision(ctx, r); err != nil {
		return err
	}
	return t.s.st.updateLink(ctx, l)
}

// hideAllBy hides every published link of the author and rejects their pending revisions; private drafts stay.
func (t target) hideAllBy(ctx context.Context, ownerID, initiating uuid.UUID, decision ports.ModerationDecision) error {
	s := t.s
	all, err := s.st.findAllByOwner(ctx, ownerID)
	if err != nil {
		return err
	}
	var visible []link
	for _, l := range all {
		if l.HiddenAt == nil {
			visible = append(visible, l)
		}
	}
	if len(visible) > 0 {
		ids := make([]uuid.UUID, len(visible))
		for i, l := range visible {
			ids[i] = l.ID
		}
		approved, err := s.st.latestApprovedIn(ctx, ids)
		if err != nil {
			return err
		}
		published := map[uuid.UUID]bool{}
		for _, r := range approved {
			published[r.LinkID] = true
		}
		for _, l := range visible {
			if published[l.ID] {
				at := decision.CreatedAt
				l.HiddenAt = &at
				if err := s.st.updateLink(ctx, l); err != nil {
					return err
				}
			}
		}
	}
	pending, err := s.st.pendingByOwner(ctx, ownerID)
	if err != nil {
		return err
	}
	for _, r := range pending {
		at := decision.CreatedAt
		r.Status = wire.LinkRevisionStatusRejected
		r.DecidedAt = &at
		r.Note = decision.Note
		if err := s.st.updateRevision(ctx, r); err != nil {
			return err
		}
		// The initiating case stays open for the moderator's next decision.
		if r.ID != initiating {
			d := decision
			if err := s.cases.Withdraw(ctx, targetType, r.ID, &d); err != nil {
				return err
			}
		}
	}
	return nil
}

// after is the state decision leaves when it takes action on state (Kotlin TargetState.after): the single rule by
// which a target applies a revertible action. An APPROVE with a decision flow also moves the revision to that flow.
func after(state ports.TargetState, action wire.ModerationAction, decision ports.ModerationDecision) (ports.TargetState, error) {
	decided := func(status ports.TargetRevisionStatus) ports.TargetState {
		out := state
		at := decision.CreatedAt
		out.RevisionStatus, out.DecidedAt, out.Note = status, &at, decision.Note
		return out
	}
	switch action {
	case wire.ModerationActionApprove:
		var approved ports.TargetState
		switch state.RevisionStatus {
		case ports.TargetRevisionPending:
			approved = decided(ports.TargetRevisionApproved)
		case ports.TargetRevisionApproved:
			approved = state
		default:
			return state, apierr.BusinessRulef("Only a pending revision can be approved")
		}
		if decision.FlowID != nil {
			flow := *decision.FlowID
			approved.FlowID = &flow
		}
		return approved, nil
	case wire.ModerationActionReject:
		switch state.RevisionStatus {
		case ports.TargetRevisionPending, ports.TargetRevisionApproved:
			return decided(ports.TargetRevisionRejected), nil
		}
		return state, apierr.BusinessRulef("Only a pending or approved revision can be rejected")
	case wire.ModerationActionHide:
		if state.HiddenAt == nil {
			at := decision.CreatedAt
			state.HiddenAt = &at
		}
		return state, nil
	case wire.ModerationActionRestore:
		state.HiddenAt = nil
		return state, nil
	case wire.ModerationActionDismiss:
		return state, nil
	}
	return state, fmt.Errorf("%s does not act on one target", action)
}
