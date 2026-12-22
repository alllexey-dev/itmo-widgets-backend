package links

import (
	"cmp"
	"context"
	"log/slog"
	"regexp"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/ratelimit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Subject links of one subject and period. The link row holds the owner's current content; every non-private change
// becomes an immutable revision, and other viewers see the latest approved revision. Without premoderation the policy
// approves a revision at once; with it, FLOW and ALL revisions wait for a moderator, and a FLOW revision is also
// queued for the ISU check, which may approve it first (isuQueue). Case targets are revisions.

const (
	targetType    = wire.ModerationTargetTypeSubjectResource
	previousLimit = 10
	// publishedLimit bounds the published links a moderator sees next to a case.
	publishedLimit = 50
	day            = 24 * time.Hour
)

var periodKeyPattern = regexp.MustCompile(`^[0-9]{4}-[12]$`)

// previousYears are the categories worth showing from earlier periods of the subject.
var previousYears = []wire.LinkCategory{
	wire.LinkCategoryMaterials, wire.LinkCategoryTasks, wire.LinkCategoryRecordings, wire.LinkCategoryNotes,
	wire.LinkCategoryExam,
}

type service struct {
	db           *db.DB
	st           *store
	clock        clock.Clock
	log          *slog.Logger
	users        Users
	locker       Locker
	privacy      Privacy
	flows        ports.FlowMembership
	readers      ports.IsuFlowMembers
	kick         ports.IsuVerificationKick
	cases        ports.ModerationCases
	reports      ports.Reports
	restrictions ports.Restrictions
	policies     ports.ModerationPolicies
	fence        func(context.Context) error
	trigger      func(string) (bool, error)
	matchLimit   *ratelimit.Window
	matchSlots   chan struct{}
	fetchMatch   func(context.Context, string, []matchFlow, []ports.FlowMember) []wire.LinkMatchOption
}

// content is what a revision carries; a change of it is a new revision.
type content struct {
	Category      wire.LinkCategory
	URL           string
	NormalizedURL string
	Title         *string
	Visibility    wire.LinkVisibility
	FlowID        *int64
}

func (c content) equal(o content) bool {
	return c.Category == o.Category && c.URL == o.URL && c.NormalizedURL == o.NormalizedURL &&
		equalPtr(c.Title, o.Title) && c.Visibility == o.Visibility && equalPtr(c.FlowID, o.FlowID)
}

func equalPtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func contentOf(l link) content {
	return content{l.Category, l.URL, l.NormalizedURL, l.Title, l.Visibility, l.FlowID}
}

func (l *link) replaceContent(c content) {
	l.Category, l.URL, l.NormalizedURL, l.Title, l.Visibility, l.FlowID =
		c.Category, c.URL, c.NormalizedURL, c.Title, c.Visibility, c.FlowID
}

func (s *service) policy(ctx context.Context) (wire.ModerationPolicy, error) {
	return s.policies.Policy(ctx, targetType)
}

func (s *service) links(ctx context.Context, viewerID uuid.UUID, subjectID int64, periodKey string) (wire.SubjectLinksResponse, error) {
	var out wire.SubjectLinksResponse
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		var err error
		out, err = s.list(ctx, viewerID, subjectID, periodKey)
		return err
	})
	return out, err
}

func (s *service) list(ctx context.Context, viewerID uuid.UUID, subjectID int64, periodKey string) (wire.SubjectLinksResponse, error) {
	var none wire.SubjectLinksResponse
	if err := requireScope(subjectID, periodKey); err != nil {
		return none, err
	}
	viewer, err := s.user(ctx, viewerID)
	if err != nil {
		return none, err
	}
	ownedRows, err := s.st.findOwned(ctx, viewerID, subjectID, periodKey)
	if err != nil {
		return none, err
	}
	mine, err := s.owned(ctx, ownedRows)
	if err != nil {
		return none, err
	}
	candidates, err := s.st.findVisibleCandidates(ctx, subjectID, periodKey)
	if err != nil {
		return none, err
	}
	others := candidates[:0:0]
	for _, l := range candidates {
		if l.OwnerID != viewerID {
			others = append(others, l)
		}
	}
	sharedShown, err := s.shown(ctx, viewerID, others)
	if err != nil {
		return none, err
	}
	sharedShown = collapseDuplicates(sharedShown)
	// FLOW links first, then the best scored, then the oldest.
	slices.SortStableFunc(sharedShown, func(a, b shownLink) int {
		return cmp.Or(
			compareBool(a.rev.Visibility == wire.LinkVisibilityAll, b.rev.Visibility == wire.LinkVisibilityAll),
			cmp.Compare(b.link.Score, a.link.Score),
			a.link.CreatedAt.Compare(b.link.CreatedAt),
			compareJavaUUID(a.link.ID, b.link.ID),
		)
	})
	previousRows, err := s.st.findPrevious(ctx, subjectID, periodKey, previousYears, previousLimit)
	if err != nil {
		return none, err
	}
	previousShown, err := s.shown(ctx, viewerID, previousRows)
	if err != nil {
		return none, err
	}
	kept := previousShown[:0:0]
	for _, sl := range previousShown {
		if sl.rev.Visibility == wire.LinkVisibilityAll && slices.Contains(previousYears, sl.rev.Category) {
			kept = append(kept, sl)
		}
	}
	previousShown = collapseDuplicates(kept)
	pin, err := s.st.findPin(ctx, viewerID, subjectID, periodKey)
	if err != nil {
		return none, err
	}
	var pinned *uuid.UUID
	if pin != nil {
		listed := slices.ContainsFunc(mine, func(l wire.SubjectLink) bool { return l.ID == *pin }) ||
			slices.ContainsFunc(sharedShown, func(sl shownLink) bool { return sl.link.ID == *pin }) ||
			slices.ContainsFunc(previousShown, func(sl shownLink) bool { return sl.link.ID == *pin })
		if listed {
			pinned = pin
		}
	}
	shared, err := s.published(ctx, viewer, sharedShown)
	if err != nil {
		return none, err
	}
	previous, err := s.published(ctx, viewer, previousShown)
	if err != nil {
		return none, err
	}
	audiences, err := s.audiences(ctx, viewerID, subjectID, periodKey)
	if err != nil {
		return none, err
	}
	policy, err := s.policy(ctx)
	if err != nil {
		return none, err
	}
	return wire.SubjectLinksResponse{
		Mine: mine, Shared: shared, Previous: previous, PinnedID: pinned, Audiences: audiences,
		Premoderation: policy.Premoderation,
	}, nil
}

// sharedContent is the approved content of link id that viewerID sees; nil when the link is missing or not shown to
// the viewer.
func (s *service) sharedContent(ctx context.Context, viewerID, id uuid.UUID) (*ports.SharedLinkContent, error) {
	var out *ports.SharedLinkContent
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		l, err := s.st.findLink(ctx, id)
		if err != nil || l == nil {
			return err
		}
		sl, err := s.shownOne(ctx, viewerID, *l)
		if err != nil || sl == nil {
			return err
		}
		out = &ports.SharedLinkContent{Visibility: sl.rev.Visibility, NormalizedURL: sl.rev.NormalizedURL}
		return nil
	})
	return out, err
}

// isShared: some link shows normalizedURL to a flow or everybody right now, whoever the viewer is.
func (s *service) isShared(ctx context.Context, normalizedURL string) (bool, error) {
	var out bool
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		var err error
		out, err = s.st.existsShared(ctx, normalizedURL)
		return err
	})
	return out, err
}

// save creates the link under the client's UUID or edits the caller's own link.
func (s *service) save(ctx context.Context, viewerID, id uuid.UUID, req wire.SaveSubjectLinkRequest) (wire.SubjectLink, error) {
	var none wire.SubjectLink
	c, err := requestContent(req)
	if err != nil {
		return none, err
	}
	if c.Visibility != wire.LinkVisibilityPrivate {
		if err := requireWellFormed(req.FlowOptions, c.FlowID); err != nil {
			return none, err
		}
	}
	subjectName := trimJava(req.SubjectName)
	if n := utf16Length(subjectName); n == 0 || n > 200 {
		return none, apierr.InvalidRequestDataf("Invalid subject name")
	}
	var out wire.SubjectLink
	err = s.db.InTx(ctx, func(ctx context.Context) error {
		var err error
		out, err = s.saveTx(ctx, viewerID, id, req, c, subjectName)
		return err
	})
	return out, err
}

func (s *service) saveTx(ctx context.Context, viewerID, id uuid.UUID, req wire.SaveSubjectLinkRequest,
	c content, subjectName string) (wire.SubjectLink, error) {
	var none wire.SubjectLink
	if err := s.cases.Lock(ctx, targetType); err != nil {
		return none, err
	}
	if ok, err := s.locker.LockByID(ctx, viewerID); err != nil {
		return none, err
	} else if !ok {
		return none, apierr.NotFoundf("User not found")
	}
	if _, err := s.st.lockLink(ctx, id); err != nil {
		return none, err
	}
	existing, err := s.st.findLink(ctx, id)
	if err != nil {
		return none, err
	}
	if existing != nil && existing.OwnerID != viewerID {
		return none, apierr.PermissionDeniedf("Only the owner can change this link")
	}
	if existing != nil && (existing.SubjectID != req.SubjectID || existing.PeriodKey != req.PeriodKey) {
		return none, apierr.InvalidRequestDataf("The subject and period of a link cannot change")
	}
	if c.Visibility != wire.LinkVisibilityPrivate {
		if err := s.requireSubmission(ctx, viewerID, req.SubjectID, req.PeriodKey, c.FlowID); err != nil {
			return none, err
		}
	}
	changed := existing == nil || !contentOf(*existing).equal(c)
	var options []byte
	if changed && c.Visibility != wire.LinkVisibilityPrivate {
		if options, err = s.encodeOptions(ctx, viewerID, req.SubjectID, req.PeriodKey, req.FlowOptions); err != nil {
			return none, err
		}
	}
	now := s.clock.Now()
	if changed && c.Visibility != wire.LinkVisibilityPrivate {
		count, err := s.st.countByOwnerSince(ctx, viewerID, now.Add(-day))
		if err != nil {
			return none, err
		}
		policy, err := s.policy(ctx)
		if err != nil {
			return none, err
		}
		if count >= int64(policy.DailySubmissionLimit) {
			return none, apierr.BusinessRulef("Daily submission limit reached")
		}
	}
	if _, err := s.user(ctx, viewerID); err != nil {
		return none, err
	}
	var l link
	if existing != nil {
		l = *existing
	} else {
		l = link{ID: id, OwnerID: viewerID, SubjectID: req.SubjectID, SubjectName: subjectName, PeriodKey: req.PeriodKey,
			CreatedAt: now, UpdatedAt: now}
		l.replaceContent(c)
	}
	if changed || l.SubjectName != subjectName {
		l.UpdatedAt = now
	}
	l.SubjectName = subjectName
	l.replaceContent(c)
	if existing != nil {
		err = s.st.updateLink(ctx, l)
	} else {
		err = s.st.insertLink(ctx, l)
	}
	if err != nil {
		return none, err
	}
	if c.Visibility == wire.LinkVisibilityPrivate {
		err = s.withdrawPending(ctx, l.ID, now)
	} else if changed {
		err = s.submit(ctx, l, c, options, now)
	}
	if err != nil {
		return none, err
	}
	out, err := s.owned(ctx, []link{l})
	if err != nil {
		return none, err
	}
	return out[0], nil
}

// requireSubmission checks the author's right to submit to this audience, both at save and in the match job.
func (s *service) requireSubmission(ctx context.Context, viewerID uuid.UUID, subjectID int64, periodKey string, flowID *int64) error {
	if err := s.restrictions.Require(ctx, viewerID, wire.RestrictionCapabilitySubmitResources); err != nil {
		return err
	}
	// A FLOW link goes to one of the author's own flows of the subject and period.
	if flowID != nil {
		member, err := s.flows.IsMember(ctx, viewerID, subjectID, periodKey, *flowID)
		if err != nil {
			return err
		}
		if !member {
			return apierr.InvalidRequestDataf("audience_unavailable")
		}
	}
	return nil
}

// requestContent is the validated content of a save: the scope, the title, the audience and the URL policy, in this
// order.
func requestContent(req wire.SaveSubjectLinkRequest) (content, error) {
	if err := requireScope(req.SubjectID, req.PeriodKey); err != nil {
		return content{}, err
	}
	var title *string
	if req.Title != nil {
		if t := trimJava(*req.Title); t != "" {
			if utf16Length(t) > 120 {
				return content{}, apierr.InvalidRequestDataf("Title is too long")
			}
			title = &t
		}
	}
	if (req.Visibility == wire.LinkVisibilityFlow) != (req.FlowID != nil) {
		return content{}, apierr.InvalidRequestDataf("A flow is required with FLOW visibility and only with it")
	}
	normalized, err := Normalize(req.URL)
	if err != nil {
		return content{}, err
	}
	return content{req.Category, normalized.URL, normalized.NormalizedURL, title, req.Visibility, req.FlowID}, nil
}

// delete deletes the caller's own link; open cases of its revisions are withdrawn and their reports removed.
func (s *service) delete(ctx context.Context, viewerID, id uuid.UUID) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.cases.Lock(ctx, targetType); err != nil {
			return err
		}
		if ok, err := s.st.lockLink(ctx, id); err != nil || !ok {
			return err
		}
		l, err := s.st.findLink(ctx, id)
		if err != nil {
			return err
		}
		if l == nil {
			return apierr.NotFoundf("Link not found")
		}
		if l.OwnerID != viewerID {
			return apierr.PermissionDeniedf("Only the owner can delete this link")
		}
		history, err := s.st.revisionsOf(ctx, id)
		if err != nil {
			return err
		}
		for _, r := range history {
			if err := s.cases.Withdraw(ctx, targetType, r.ID, nil); err != nil {
				return err
			}
			if err := s.reports.DeleteAllFor(ctx, targetType, r.ID); err != nil {
				return err
			}
		}
		// Votes and pins cascade in the database.
		return s.st.deleteLink(ctx, id)
	})
}

// pin pins one of the links the caller sees for the subject and period, or clears the pin.
func (s *service) pin(ctx context.Context, viewerID uuid.UUID, subjectID int64, req wire.PinSubjectLinkRequest) (wire.SubjectLinksResponse, error) {
	var out wire.SubjectLinksResponse
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		current, err := s.list(ctx, viewerID, subjectID, req.PeriodKey)
		if err != nil {
			return err
		}
		if req.LinkID == nil {
			if err := s.st.deletePin(ctx, viewerID, subjectID, req.PeriodKey); err != nil {
				return err
			}
			current.PinnedID = nil
			out = current
			return nil
		}
		linkID := *req.LinkID
		has := func(l wire.SubjectLink) bool { return l.ID == linkID }
		if !slices.ContainsFunc(current.Mine, has) && !slices.ContainsFunc(current.Shared, has) &&
			!slices.ContainsFunc(current.Previous, has) {
			return apierr.NotFoundf("Link not found")
		}
		if ok, err := s.locker.LockByID(ctx, viewerID); err != nil {
			return err
		} else if !ok {
			return apierr.NotFoundf("User not found")
		}
		if err := s.st.savePin(ctx, viewerID, subjectID, req.PeriodKey, linkID); err != nil {
			return err
		}
		current.PinnedID = &linkID
		out = current
		return nil
	})
	return out, err
}

// vote: -1 or 1 replaces the caller's vote, 0 removes it. A low score opens a VOTES case on the shown revision.
func (s *service) vote(ctx context.Context, viewerID, id uuid.UUID, value int) (wire.SubjectLink, error) {
	var out wire.SubjectLink
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if value < -1 || value > 1 {
			return apierr.InvalidRequestDataf("Vote must be -1, 0 or 1")
		}
		if err := s.restrictions.Require(ctx, viewerID, wire.RestrictionCapabilityVote); err != nil {
			return err
		}
		if err := s.cases.Lock(ctx, targetType); err != nil {
			return err
		}
		if ok, err := s.st.lockLink(ctx, id); err != nil {
			return err
		} else if !ok {
			return apierr.NotFoundf("Link not found")
		}
		viewer, sl, err := s.othersLink(ctx, viewerID, id)
		if err != nil {
			return err
		}
		existing, err := s.st.findVote(ctx, id, viewerID)
		if err != nil {
			return err
		}
		switch {
		case value == 0:
			if existing != nil {
				err = s.st.deleteVote(ctx, id, viewerID)
			}
		case existing != nil:
			err = s.st.updateVote(ctx, id, viewerID, value)
		default:
			err = s.st.insertVote(ctx, id, viewerID, value, s.clock.Now())
		}
		if err != nil {
			return err
		}
		if sl.link.Score, err = s.st.sumVotes(ctx, id); err != nil {
			return err
		}
		if err := s.st.setScore(ctx, id, sl.link.Score); err != nil {
			return err
		}
		policy, err := s.policy(ctx)
		if err != nil {
			return err
		}
		if sl.link.Score <= policy.VoteThreshold {
			if _, err := s.cases.OpenCase(ctx, targetType, sl.rev.ID, wire.ModerationCaseReasonVotes); err != nil {
				return err
			}
		}
		out, err = s.publishedOne(ctx, viewer, sl)
		return err
	})
	return out, err
}

// report reports the revision the caller currently sees.
func (s *service) report(ctx context.Context, viewerID, id uuid.UUID, req wire.ModerationReportRequest) (wire.SubjectLink, error) {
	var out wire.SubjectLink
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		viewer, sl, err := s.othersLink(ctx, viewerID, id)
		if err != nil {
			return err
		}
		if _, err := s.reports.Report(ctx, viewerID, targetType, sl.rev.ID, req); err != nil {
			return err
		}
		out, err = s.publishedOne(ctx, viewer, sl)
		return err
	})
	return out, err
}

// othersLink is another owner's link the caller currently sees; own and invisible links are refused.
func (s *service) othersLink(ctx context.Context, viewerID, id uuid.UUID) (ports.User, shownLink, error) {
	l, err := s.st.findLink(ctx, id)
	if err != nil {
		return ports.User{}, shownLink{}, err
	}
	if l == nil {
		return ports.User{}, shownLink{}, apierr.NotFoundf("Link not found")
	}
	if l.OwnerID == viewerID {
		return ports.User{}, shownLink{}, apierr.BusinessRulef("Not allowed on own links")
	}
	sl, err := s.shownOne(ctx, viewerID, *l)
	if err != nil {
		return ports.User{}, shownLink{}, err
	}
	if sl == nil {
		return ports.User{}, shownLink{}, apierr.NotFoundf("Link not found")
	}
	viewer, err := s.user(ctx, viewerID)
	return viewer, *sl, err
}

// submit records a new revision of the link and its moderation. FLOW is premoderated too: flow membership comes from
// the schedule the author uploaded, so it proves nothing. ISU may approve a FLOW revision instead of a moderator.
func (s *service) submit(ctx context.Context, l link, c content, options []byte, now time.Time) error {
	if err := s.withdrawPending(ctx, l.ID, now); err != nil {
		return err
	}
	policy, err := s.policy(ctx)
	if err != nil {
		return err
	}
	automatic := !policy.Premoderation
	latest, err := s.st.latest(ctx, l.ID)
	if err != nil {
		return err
	}
	number := 1
	if latest != nil {
		number = latest.Number + 1
	}
	r := revision{ID: uuid.New(), LinkID: l.ID, Number: number, Category: c.Category, URL: c.URL,
		NormalizedURL: c.NormalizedURL, Title: c.Title, Visibility: c.Visibility, FlowID: c.FlowID,
		Status: wire.LinkRevisionStatusPending, SubmittedAt: now, FlowOptions: options}
	if c.needsMatch() {
		r.Match = []byte(queuedMatch)
	} else if !automatic && c.Visibility == wire.LinkVisibilityFlow {
		r.IsuCheckDueAt = &now
	}
	if automatic {
		r.Status = wire.LinkRevisionStatusApproved
		r.DecidedAt = &now
	}
	if err := s.st.insertRevision(ctx, r); err != nil {
		return err
	}
	if automatic {
		_, err = s.cases.ApproveByPolicy(ctx, targetType, r.ID)
	} else {
		_, err = s.cases.OpenCase(ctx, targetType, r.ID, wire.ModerationCaseReasonSubmission)
	}
	if err != nil {
		return err
	}
	if r.Match != nil && s.trigger != nil {
		db.AfterCommit(ctx, func() {
			if _, err := s.trigger(matchJob); err != nil {
				s.log.Warn("Sheet match kick failed", "error", apierr.Describe(err))
			}
		})
	}
	if r.IsuCheckDueAt != nil {
		s.kickISUAfterCommit(ctx)
	}
	return nil
}

func (s *service) kickISUAfterCommit(ctx context.Context) {
	if s.kick != nil {
		db.AfterCommit(ctx, func() {
			if err := s.kick.Kick(db.NoTx(context.WithoutCancel(ctx))); err != nil {
				s.log.Warn("Flow link ISU check enqueue failed", "error", apierr.Describe(err))
			}
		})
	}
}

// lockVerification serializes the leader's match and ISU results with owner edits and moderation.
func (s *service) lockVerification(ctx context.Context) error {
	if s.fence != nil {
		if err := s.fence(ctx); err != nil {
			return err
		}
	}
	return s.cases.Lock(ctx, targetType)
}

func (s *service) withdrawPending(ctx context.Context, linkID uuid.UUID, now time.Time) error {
	pending, err := s.st.pending(ctx, linkID)
	if err != nil || pending == nil {
		return err
	}
	pending.Status = wire.LinkRevisionStatusWithdrawn
	pending.DecidedAt = &now
	if err := s.st.updateRevision(ctx, *pending); err != nil {
		return err
	}
	return s.cases.Withdraw(ctx, targetType, pending.ID, nil)
}

// collapseDuplicates shows links with the same normalized URL once: the highest score wins, earlier links break ties.
func collapseDuplicates(shown []shownLink) []shownLink {
	best := map[string]int{}
	for i, sl := range shown {
		j, ok := best[sl.rev.NormalizedURL]
		if !ok {
			best[sl.rev.NormalizedURL] = i
			continue
		}
		b := shown[j]
		if sl.link.Score > b.link.Score || sl.link.Score == b.link.Score && sl.link.CreatedAt.Before(b.link.CreatedAt) {
			best[sl.rev.NormalizedURL] = i
		}
	}
	var out []shownLink
	for i, sl := range shown {
		if best[sl.rev.NormalizedURL] == i {
			out = append(out, sl)
		}
	}
	return out
}

func requireScope(subjectID int64, periodKey string) error {
	if subjectID <= 0 || !periodKeyPattern.MatchString(periodKey) {
		return apierr.InvalidRequestDataf("Invalid subject or period")
	}
	return nil
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

// compareJavaUUID is java.util.UUID.compareTo: the two halves as signed longs.
func compareJavaUUID(a, b uuid.UUID) int {
	return cmp.Or(cmp.Compare(signedHalf(a[:8]), signedHalf(b[:8])), cmp.Compare(signedHalf(a[8:]), signedHalf(b[8:])))
}

func signedHalf(b []byte) int64 {
	var v uint64
	for _, x := range b {
		v = v<<8 | uint64(x)
	}
	return int64(v)
}
