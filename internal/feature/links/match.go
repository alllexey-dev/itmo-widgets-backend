package links

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	matchesPerHour       = 12
	maxConcurrentMatches = 4
)

// A nil roster is unknown, including a flow for which ISU cannot verify the author.
type matchFlow struct {
	ID      int64
	Depth   int
	Members []ports.FlowMember
}

// match previews the audiences of a shared submission. There is deliberately no flow id in the
// request: only flows of this caller, subject and period can be proposed, and ISU must corroborate them.
func (s *service) match(ctx context.Context, viewerID uuid.UUID, req wire.LinkMatchRequest) ([]wire.LinkMatchOption, error) {
	if err := requireScope(req.SubjectID, req.PeriodKey); err != nil {
		return nil, err
	}
	resource, err := Normalize(req.URL)
	if err != nil {
		return nil, err
	}
	if err := s.restrictions.Require(ctx, viewerID, wire.RestrictionCapabilitySubmitResources); err != nil {
		return nil, err
	}
	return s.matchAudiences(ctx, viewerID, req.SubjectID, req.PeriodKey, GoogleSheetID(resource.NormalizedURL), false)
}

// needsMatch covers explicit spreadsheets in any category and the scores category, where Drive
// files may be spreadsheets too. A private save never reads rosters or sends a request to Google.
func (c content) needsMatch() bool {
	return c.Visibility != wire.LinkVisibilityPrivate && (c.Category == wire.LinkCategoryScores ||
		(strings.HasPrefix(c.URL, sheetsPrefix) && GoogleSheetID(c.NormalizedURL) != ""))
}

// revisionMatch runs before the write transaction, without holding user or moderation locks.
// The save itself rechecks ownership, restrictions and audience under the locks. Never accept
// counts from the caller or reuse a preview for another revision of a mutable workbook.
func (s *service) revisionMatch(ctx context.Context, viewerID, id uuid.UUID, req wire.SaveSubjectLinkRequest, c content) ([]wire.LinkMatchOption, error) {
	if !c.needsMatch() {
		return nil, nil
	}
	existing, err := s.st.findLink(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.validateSave(ctx, viewerID, existing, req, c); err != nil {
		return nil, err
	}
	if existing != nil && contentOf(*existing).equal(c) {
		// Usually no revision is inserted. If a concurrent edit wins before the lock, fail closed.
		return unknownMatch(nil, "UNAVAILABLE"), nil
	}
	return s.matchAudiences(ctx, viewerID, req.SubjectID, req.PeriodKey, GoogleSheetID(c.NormalizedURL), true)
}

// Both paths share the same per-account limit and server-wide concurrency budget. Failure to
// assess a sheet must not prevent a legitimate save or let it bypass a moderator.
func (s *service) matchAudiences(ctx context.Context, viewerID uuid.UUID, subjectID int64,
	periodKey, sheetID string, saving bool) ([]wire.LinkMatchOption, error) {
	if _, err := s.user(ctx, viewerID); err != nil {
		return nil, err
	}
	options, err := s.audiences(ctx, viewerID, subjectID, periodKey)
	if err != nil {
		return nil, err
	}
	if len(options) == 0 || len(options) > maxFlowOptions {
		if saving {
			return unknownMatch(nil, "NO_AUDIENCE"), nil
		}
		if len(options) == 0 {
			return nil, apierr.PermissionDeniedf("No subject flows")
		}
		return nil, apierr.InvalidRequestDataf("Too many subject flows")
	}
	ids := make([]int64, len(options))
	flows := make([]matchFlow, len(options))
	for i, o := range options {
		ids[i] = o.FlowID
		flows[i] = matchFlow{ID: o.FlowID, Depth: o.Depth}
	}
	if !s.matchLimit.Allow(viewerID.String()) {
		if !saving {
			return nil, apierr.TooManyRequestsf("Too many link previews")
		}
		return unknownMatch(flows, "RATE_LIMITED"), nil
	}
	select {
	case s.matchSlots <- struct{}{}:
		defer func() { <-s.matchSlots }()
	default:
		return unknownMatch(flows, "UNAVAILABLE"), nil
	}
	rosters, err := s.readers.MatchMembers(ctx, viewerID, ids)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return unknownMatch(flows, "UNAVAILABLE"), nil
	}
	for i, id := range ids {
		flows[i].Members = rosters[id]
	}
	if sheetID == "" {
		return unknownMatch(flows, "NOT_GOOGLE"), nil
	}
	if !slices.ContainsFunc(flows, func(f matchFlow) bool { return len(f.Members) >= minMatchPeople }) {
		return unknownMatch(flows, "NO_AUDIENCE"), nil
	}
	return s.fetchMatch(ctx, sheetID, flows), ctx.Err()
}

// An ISU membership check remains mandatory. Only a positive match for the actual chosen
// flow can proceed to that check; a strong match to a different flow is not sufficient.
func (c content) allowISUCheck(matches []wire.LinkMatchOption) bool {
	if c.Visibility != wire.LinkVisibilityFlow {
		return false
	}
	if !c.needsMatch() {
		return true
	}
	for _, o := range matches {
		if o.FlowID != nil && *o.FlowID == *c.FlowID {
			return o.Level == "STRONG" || o.Level == "PARTIAL"
		}
	}
	return false
}
