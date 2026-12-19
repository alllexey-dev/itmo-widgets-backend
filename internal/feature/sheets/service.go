package sheets

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/ratelimit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Reason codes Backend sets itself; the others are the analyzer's statuses.
const (
	reasonDisabled        = "sheet_rules_disabled"
	reasonNotASheet       = "not_a_google_sheet"
	reasonBudgetExhausted = "budget_exhausted"
	reasonNotShared       = "not_shared"
	reasonInvalidRule     = "invalid_rule"
)

// service is the AI rule of the Google sheet behind a link (Kotlin SheetRuleService). Only a link the caller sees
// whose approved content is shared with a flow or everybody qualifies (ADR 0038); any other link is 404, so its
// existence does not leak.
type service struct {
	st      *store
	locker  ownerLocker
	agents  ports.SheetAgentPresence
	links   ports.SharedLinks
	clock   clock.Clock
	enabled bool
	// staleAfter makes a stored verdict due for a new check; limiter counts the analyses one user starts per hour.
	staleAfter time.Duration
	limiter    *ratelimit.Window
	// kick starts a run of the job unless one is going.
	kick func()
}

func (s *service) rule(ctx context.Context, viewerID, linkID uuid.UUID) (wire.SheetRuleResponse, error) {
	id, err := s.sheetID(ctx, viewerID, linkID)
	if err != nil {
		return wire.SheetRuleResponse{}, err
	}
	r, err := s.st.find(ctx, id)
	if err != nil {
		return wire.SheetRuleResponse{}, err
	}
	return response(r), nil
}

// request queues an analysis when there is none or the stored one is due; the per-user limit counts only those.
func (s *service) request(ctx context.Context, viewerID, linkID uuid.UUID) (wire.SheetRuleResponse, error) {
	if !s.enabled {
		return wire.SheetRuleResponse{}, apierr.BusinessRulef("%s", reasonDisabled)
	}
	id, err := s.sheetID(ctx, viewerID, linkID)
	if err != nil {
		return wire.SheetRuleResponse{}, err
	}
	now := s.clock.Now()
	staleBefore := now.Add(-s.staleAfter)
	r, err := s.st.find(ctx, id)
	if err != nil {
		return wire.SheetRuleResponse{}, err
	}
	if r == nil || r.isDue(staleBefore) {
		if !s.limiter.Allow(viewerID.String()) {
			return wire.SheetRuleResponse{}, apierr.TooManyRequestsf("Too many sheet analyses, try again later")
		}
		queued, err := s.st.request(ctx, id, now, staleBefore)
		if err != nil {
			return wire.SheetRuleResponse{}, err
		}
		if queued && s.kick != nil {
			s.kick()
		}
	}
	if r, err = s.st.find(ctx, id); err != nil {
		return wire.SheetRuleResponse{}, err
	}
	return response(r), nil
}

func (s *service) sheetID(ctx context.Context, viewerID, linkID uuid.UUID) (string, error) {
	content, err := s.links.SharedContent(ctx, viewerID, linkID)
	if err != nil {
		return "", err
	}
	if content == nil || (content.Visibility != wire.LinkVisibilityFlow && content.Visibility != wire.LinkVisibilityAll) {
		return "", apierr.NotFoundf("Link not found")
	}
	id := googleSheetID(content.NormalizedURL)
	if id == "" {
		return "", apierr.BusinessRulef("%s", reasonNotASheet)
	}
	return id, nil
}

// response is what clients see of a row: the stored rule as it is, and the last reason unless the rule is READY.
func response(r *row) wire.SheetRuleResponse {
	if r == nil {
		return wire.SheetRuleResponse{Status: wire.SheetRuleStateNone}
	}
	out := wire.SheetRuleResponse{Status: wire.SheetRuleState(r.Status), AnalyzedAt: jsonx.InstantPtr(r.AnalyzedAt)}
	if r.Rule != nil {
		out.Rule = json.RawMessage(*r.Rule)
	}
	if r.Status != wire.SheetRuleStatusReady {
		out.Reason = r.LastError
	}
	return out
}

// noLinks stands in while links is not bound: no link is shown, no sheet is shared.
type noLinks struct{}

func (noLinks) SharedContent(context.Context, uuid.UUID, uuid.UUID) (*ports.SharedLinkContent, error) {
	return nil, nil
}

func (noLinks) IsShared(context.Context, string) (bool, error) { return false, nil }
