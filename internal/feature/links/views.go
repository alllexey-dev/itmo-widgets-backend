package links

import (
	"cmp"
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// shownLink is a link a viewer may see and the approved revision that supplies its content and audience.
type shownLink struct {
	link link
	rev  revision
}

// The viewer-scoped visibility and wire models of subject links (Kotlin SubjectLinkViews). Callers hold the
// transaction.

// shown are the candidates viewerID may see as published content: not hidden, not currently private, with an
// approved revision whose audience includes the viewer. The approved revision's visibility and flow decide the
// audience, so a pending widening to ALL never leaks early. A FLOW audience is the flow's members by ISU; the viewer's
// uploaded schedule only narrows which flows are worth asking ISU about.
func (s *service) shown(ctx context.Context, viewerID uuid.UUID, candidates []link) ([]shownLink, error) {
	var open []link
	for _, l := range candidates {
		if l.HiddenAt == nil && l.Visibility != wire.LinkVisibilityPrivate {
			open = append(open, l)
		}
	}
	if len(open) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, len(open))
	for i, l := range open {
		ids[i] = l.ID
	}
	approvedRows, err := s.st.latestApprovedIn(ctx, ids)
	if err != nil {
		return nil, err
	}
	approved := map[uuid.UUID]revision{}
	for _, r := range approvedRows {
		approved[r.LinkID] = r
	}
	type flowKey struct {
		subject int64
		period  string
		flow    int64
	}
	membership := map[flowKey]bool{}
	var out []shownLink
	for _, l := range open {
		r, ok := approved[l.ID]
		if !ok {
			continue
		}
		visible := l.OwnerID == viewerID
		if !visible {
			switch r.Visibility {
			case wire.LinkVisibilityAll:
				visible = true
			case wire.LinkVisibilityFlow:
				if r.FlowID != nil {
					key := flowKey{l.SubjectID, l.PeriodKey, *r.FlowID}
					member, known := membership[key]
					if !known {
						if member, err = s.flowMember(ctx, viewerID, l.SubjectID, l.PeriodKey, *r.FlowID); err != nil {
							return nil, err
						}
						membership[key] = member
					}
					visible = member
				}
			}
		}
		if visible {
			out = append(out, shownLink{l, r})
		}
	}
	return out, nil
}

// flowMember: the viewer's schedule has the flow and ISU lists the viewer among its members.
func (s *service) flowMember(ctx context.Context, viewerID uuid.UUID, subjectID int64, periodKey string, flowID int64) (bool, error) {
	inSchedule, err := s.flows.IsMember(ctx, viewerID, subjectID, periodKey, flowID)
	if err != nil || !inSchedule {
		return false, err
	}
	return s.readers.IsMember(ctx, viewerID, flowID)
}

func (s *service) shownOne(ctx context.Context, viewerID uuid.UUID, l link) (*shownLink, error) {
	shown, err := s.shown(ctx, viewerID, []link{l})
	if err != nil || len(shown) == 0 {
		return nil, err
	}
	return &shown[0], nil
}

// owned are the owner's own links with their current content and review state.
func (s *service) owned(ctx context.Context, links []link) ([]wire.SubjectLink, error) {
	out := []wire.SubjectLink{}
	if len(links) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, len(links))
	for i, l := range links {
		ids[i] = l.ID
	}
	latestRows, err := s.st.latestIn(ctx, ids)
	if err != nil {
		return nil, err
	}
	latest := map[uuid.UUID]*revision{}
	for i := range latestRows {
		latest[latestRows[i].LinkID] = &latestRows[i]
	}
	labels := s.labels()
	for _, l := range links {
		status := ownerStatus(l, latest[l.ID])
		label, err := labels.of(ctx, l, l.FlowID)
		if err != nil {
			return nil, err
		}
		var note *string
		if r := latest[l.ID]; r != nil && status == wire.SubjectLinkStatusRejected {
			note = r.Note
		}
		out = append(out, wire.SubjectLink{
			ID: l.ID, SubjectID: l.SubjectID, SubjectName: l.SubjectName, PeriodKey: l.PeriodKey, Category: l.Category,
			URL: l.URL, Title: l.Title, Visibility: l.Visibility, FlowID: l.FlowID, AudienceLabel: label, Status: status,
			ReviewNote: note, Score: l.Score, MyVote: 0, IsMine: true, ReportedByMe: false, Author: nil,
			UpdatedAt: jsonx.NewInstant(l.UpdatedAt),
		})
	}
	return out, nil
}

// published is published content as viewer sees it; the viewer's own previous-period links stay authorless.
func (s *service) published(ctx context.Context, viewer ports.User, shown []shownLink) ([]wire.SubjectLink, error) {
	out := []wire.SubjectLink{}
	if len(shown) == 0 {
		return out, nil
	}
	linkIDs := make([]uuid.UUID, len(shown))
	revisionIDs := make([]uuid.UUID, len(shown))
	for i, sl := range shown {
		linkIDs[i], revisionIDs[i] = sl.link.ID, sl.rev.ID
	}
	myVotes, err := s.st.votesOf(ctx, viewer.ID, linkIDs)
	if err != nil {
		return nil, err
	}
	reportedIDs, err := s.reports.ReportedTargetIDs(ctx, targetType, revisionIDs, viewer.ID)
	if err != nil {
		return nil, err
	}
	reported := map[uuid.UUID]bool{}
	for _, id := range reportedIDs {
		reported[id] = true
	}
	labels := s.labels()
	authors := map[uuid.UUID]*wire.UserData{}
	for _, sl := range shown {
		l, r := sl.link, sl.rev
		mine := l.OwnerID == viewer.ID
		var author *wire.UserData
		if !mine {
			if author = authors[l.OwnerID]; author == nil {
				data, err := s.author(ctx, viewer, l.OwnerID)
				if err != nil {
					return nil, err
				}
				author = &data
				authors[l.OwnerID] = author
			}
		}
		label, err := labels.of(ctx, l, r.FlowID)
		if err != nil {
			return nil, err
		}
		updated := r.SubmittedAt
		if r.DecidedAt != nil {
			updated = *r.DecidedAt
		}
		out = append(out, wire.SubjectLink{
			ID: l.ID, SubjectID: l.SubjectID, SubjectName: l.SubjectName, PeriodKey: l.PeriodKey, Category: r.Category,
			URL: r.URL, Title: r.Title, Visibility: r.Visibility, FlowID: r.FlowID, AudienceLabel: label,
			Status: wire.SubjectLinkStatusPublished, ReviewNote: nil, Score: l.Score, MyVote: myVotes[l.ID], IsMine: mine,
			ReportedByMe: reported[r.ID], Author: author, UpdatedAt: jsonx.NewInstant(updated),
		})
	}
	return out, nil
}

func (s *service) publishedOne(ctx context.Context, viewer ports.User, sl shownLink) (wire.SubjectLink, error) {
	out, err := s.published(ctx, viewer, []shownLink{sl})
	if err != nil {
		return wire.SubjectLink{}, err
	}
	return out[0], nil
}

// moderated is what a moderator needs next to a reviewed revision: the content others currently see (or the
// reviewed content before the first approval) with the owner-side status.
func (s *service) moderated(ctx context.Context, viewer ports.User, l link, reviewed revision) (wire.SubjectLink, error) {
	content, err := s.st.latestApproved(ctx, l.ID)
	if err != nil {
		return wire.SubjectLink{}, err
	}
	if content == nil {
		content = &reviewed
	}
	latest, err := s.st.latest(ctx, l.ID)
	if err != nil {
		return wire.SubjectLink{}, err
	}
	status := ownerStatus(l, latest)
	var note *string
	if latest != nil && status == wire.SubjectLinkStatusRejected {
		note = latest.Note
	}
	label, err := s.labels().of(ctx, l, content.FlowID)
	if err != nil {
		return wire.SubjectLink{}, err
	}
	votes, err := s.st.votesOf(ctx, viewer.ID, []uuid.UUID{l.ID})
	if err != nil {
		return wire.SubjectLink{}, err
	}
	mine := l.OwnerID == viewer.ID
	reported, err := s.reports.HasReported(ctx, targetType, content.ID, viewer.ID)
	if err != nil {
		return wire.SubjectLink{}, err
	}
	var author *wire.UserData
	if !mine {
		data, err := s.author(ctx, viewer, l.OwnerID)
		if err != nil {
			return wire.SubjectLink{}, err
		}
		author = &data
	}
	updated := content.SubmittedAt
	if content.DecidedAt != nil {
		updated = *content.DecidedAt
	}
	return wire.SubjectLink{
		ID: l.ID, SubjectID: l.SubjectID, SubjectName: l.SubjectName, PeriodKey: l.PeriodKey, Category: content.Category,
		URL: content.URL, Title: content.Title, Visibility: content.Visibility, FlowID: content.FlowID, AudienceLabel: label,
		Status: status, ReviewNote: note, Score: l.Score, MyVote: votes[l.ID], IsMine: mine, ReportedByMe: reported,
		Author: author, UpdatedAt: jsonx.NewInstant(updated),
	}, nil
}

// author is the owner as viewer may see it.
func (s *service) author(ctx context.Context, viewer ports.User, ownerID uuid.UUID) (wire.UserData, error) {
	owner, err := s.user(ctx, ownerID)
	if err != nil {
		return wire.UserData{}, err
	}
	return s.privacy.UserDataFor(ctx, viewer, owner)
}

// audiences are every flow of the viewer in the subject and period: shallower flows first, then by name.
func (s *service) audiences(ctx context.Context, viewerID uuid.UUID, subjectID int64, periodKey string) ([]wire.LinkAudience, error) {
	flows, err := s.flows.FlowsOf(ctx, viewerID, subjectID, periodKey)
	if err != nil {
		return nil, err
	}
	flows = slices.Clone(flows)
	slices.SortStableFunc(flows, func(a, b ports.SubjectFlow) int {
		return cmp.Or(cmp.Compare(a.Depth, b.Depth), cmp.Compare(a.GroupName, b.GroupName), cmp.Compare(a.FlowID, b.FlowID))
	})
	out := make([]wire.LinkAudience, len(flows))
	for i, f := range flows {
		out[i] = wire.LinkAudience{FlowID: f.FlowID, Label: f.GroupName, TypeID: f.TypeID, Depth: f.Depth}
	}
	return out, nil
}

// revisionWire is the wire form of a revision.
func revisionWire(r revision) (wire.SubjectLinkRevision, error) {
	options, err := decodeOptions(r.FlowOptions)
	if err != nil {
		return wire.SubjectLinkRevision{}, err
	}
	var match *[]wire.LinkMatchOption
	if r.Match != nil && string(r.Match) != queuedMatch {
		if err := jsonx.Unmarshal(r.Match, &match); err != nil {
			return wire.SubjectLinkRevision{}, err
		}
	}
	return wire.SubjectLinkRevision{
		ID: r.ID, LinkID: r.LinkID, Number: r.Number, Category: r.Category, URL: r.URL, Title: r.Title,
		Visibility: r.Visibility, FlowID: r.FlowID, Status: r.Status, SubmittedAt: jsonx.NewInstant(r.SubmittedAt),
		DecidedAt: jsonx.InstantPtr(r.DecidedAt), Note: r.Note, FlowOptions: options, Match: match,
	}, nil
}

// ownerStatus: a pending revision is always the newest one, since a new revision withdraws the previous pending one.
func ownerStatus(l link, latest *revision) wire.SubjectLinkStatus {
	switch {
	case l.HiddenAt != nil:
		return wire.SubjectLinkStatusHidden
	case l.Visibility == wire.LinkVisibilityPrivate || latest == nil:
		return wire.SubjectLinkStatusPrivate
	case latest.Status == wire.LinkRevisionStatusPending:
		return wire.SubjectLinkStatusPending
	case latest.Status == wire.LinkRevisionStatusRejected:
		return wire.SubjectLinkStatusRejected
	default:
		return wire.SubjectLinkStatusPublished
	}
}

// labels name a FLOW link with the schedule name of its flow as the author's schedule has it.
type labels struct {
	s     *service
	cache map[labelKey][]ports.SubjectFlow
}

type labelKey struct {
	owner   uuid.UUID
	subject int64
	period  string
}

func (s *service) labels() *labels { return &labels{s: s, cache: map[labelKey][]ports.SubjectFlow{}} }

func (b *labels) of(ctx context.Context, l link, flowID *int64) (*string, error) {
	if flowID == nil {
		return nil, nil
	}
	key := labelKey{l.OwnerID, l.SubjectID, l.PeriodKey}
	flows, ok := b.cache[key]
	if !ok {
		var err error
		if flows, err = b.s.flows.FlowsOf(ctx, l.OwnerID, l.SubjectID, l.PeriodKey); err != nil {
			return nil, err
		}
		b.cache[key] = flows
	}
	for _, f := range flows {
		if f.FlowID == *flowID {
			name := f.GroupName
			return &name, nil
		}
	}
	return nil, nil
}

// user is the user of id; 404 "User not found" when there is none.
func (s *service) user(ctx context.Context, id uuid.UUID) (ports.User, error) {
	u, err := s.users.FindByID(ctx, id)
	if err != nil {
		return ports.User{}, err
	}
	if u == nil {
		return ports.User{}, apierr.NotFoundf("User not found")
	}
	return *u, nil
}
