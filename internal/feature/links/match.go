package links

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	matchesPerHour       = 60
	maxConcurrentMatches = 8
)

// A nil roster is unknown, including a flow for which ISU cannot verify the author.
type matchFlow struct {
	ID      int64
	Depth   int
	Members []ports.FlowMember
}

// A preview has no revision or chosen flow. For queued work these fields come only from the saved revision.
type matchTask struct {
	OwnerID       uuid.UUID
	SubjectID     int64
	PeriodKey     string
	NormalizedURL string
	RevisionID    uuid.UUID
	Status        wire.LinkRevisionStatus
	FlowID        *int64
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
	return s.matchAudiences(ctx, matchTask{OwnerID: viewerID, SubjectID: req.SubjectID,
		PeriodKey: req.PeriodKey, NormalizedURL: resource.NormalizedURL})
}

// needsMatch covers explicit spreadsheets in any category and the scores category, where Drive
// files may be spreadsheets too. A private save never reads rosters or sends a request to Google.
func (c content) needsMatch() bool {
	return c.Visibility != wire.LinkVisibilityPrivate && (c.Category == wire.LinkCategoryScores ||
		(strings.HasPrefix(c.URL, sheetsPrefix) && GoogleSheetID(c.NormalizedURL) != ""))
}

var errMatchBusy = errors.New("no sheet match slot")

// Both paths share the same per-account limit and server-wide concurrency budget. Failure to
// assess a sheet must not prevent a legitimate save or let it bypass a moderator.
func (s *service) matchAudiences(ctx context.Context, t matchTask) ([]wire.LinkMatchOption, error) {
	queued := t.RevisionID != uuid.Nil
	if _, err := s.user(ctx, t.OwnerID); err != nil {
		return nil, err
	}
	options, err := s.audiences(ctx, t.OwnerID, t.SubjectID, t.PeriodKey)
	if err != nil {
		return nil, err
	}
	if len(options) == 0 || len(options) > maxFlowOptions {
		if queued {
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
	if !queued && !s.matchLimit.Allow(t.OwnerID.String()) {
		return nil, apierr.TooManyRequestsf("Too many link previews")
	}
	select {
	case s.matchSlots <- struct{}{}:
		defer func() { <-s.matchSlots }()
	default:
		if queued {
			return nil, errMatchBusy
		}
		return unknownMatch(flows, "UNAVAILABLE"), nil
	}
	// A saturated worker leaves the revision queued without spending its author's limit on every tick.
	if queued && !s.matchLimit.Allow(t.OwnerID.String()) {
		return unknownMatch(flows, "RATE_LIMITED"), nil
	}
	rosters, err := s.readers.MatchMembers(ctx, t.OwnerID, ids)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// A cache read failure is not a verdict. Leave a queued revision
		// for the next run. An absent ISU roster is a successful, partial read.
		if queued {
			return nil, err
		}
		return unknownMatch(flows, "UNAVAILABLE"), nil
	}
	for i, id := range ids {
		flows[i].Members = rosters[id]
	}
	sheetID := GoogleSheetID(t.NormalizedURL)
	if sheetID == "" {
		return unknownMatch(flows, "NOT_GOOGLE"), nil
	}
	if !slices.ContainsFunc(flows, func(f matchFlow) bool { return len(f.Members) >= minMatchPeople }) {
		return unknownMatch(flows, "NO_AUDIENCE"), nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// ISU may have taken several seconds. Do not start a download for a withdrawn submission.
	if queued {
		if current, err := s.st.matchCurrent(ctx, t); err != nil || !current {
			return nil, err
		}
	}
	students, err := s.flows.StudentsOf(ctx, t.SubjectID, t.PeriodKey)
	if err != nil {
		return nil, err
	}
	return s.fetchMatch(ctx, sheetID, flows, students), ctx.Err()
}

// An ISU membership check remains mandatory. Only a positive match for the actual chosen
// flow can proceed to that check; a strong match to a different flow is not sufficient.
func matchesFlow(matches []wire.LinkMatchOption, flowID *int64) bool {
	if flowID == nil {
		return false
	}
	for _, o := range matches {
		if o.FlowID != nil && *o.FlowID == *flowID {
			return o.Level == "STRONG" || o.Level == "PARTIAL"
		}
	}
	return false
}
