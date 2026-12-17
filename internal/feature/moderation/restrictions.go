package moderation

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The restrictions moderators put on users (Kotlin RestrictionService).

// active are the user's restrictions in force now, the latest start first. The query and the Go rule are the same
// one; the filter keeps a row the clock moved past between the two.
func (s *service) active(ctx context.Context, userID uuid.UUID) ([]restrictionRow, error) {
	now := s.clock.Now()
	rows, err := s.store.activeRestrictions(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	out := rows[:0]
	for _, r := range rows {
		if inForceAt(r.StartsAt, r.ExpiresAt, r.RevokedAt, now) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *service) activeFor(ctx context.Context, userID uuid.UUID) ([]wire.UserRestriction, error) {
	rows, err := s.active(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]wire.UserRestriction, len(rows))
	for i, r := range rows {
		out[i] = r.wire()
	}
	return out, nil
}

// require fails with 403 restricted while capability or ALL is in force; the first such restriction, the latest
// start, names the capability and the expiry.
func (s *service) require(ctx context.Context, userID uuid.UUID, capability wire.RestrictionCapability) error {
	rows, err := s.active(ctx, userID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Capability == capability || r.Capability == wire.RestrictionCapabilityAll {
			return apierr.RestrictedBy(string(r.Capability), r.ExpiresAt, "Action restricted by moderation")
		}
	}
	return nil
}

// restrict puts the restriction of decision on userID, from now for days days or for good.
func (s *service) restrict(ctx context.Context, decision ports.ModerationDecision, userID uuid.UUID,
	capability wire.RestrictionCapability, days *int, reason string) error {
	if (days != nil && *days <= 0) || strings.TrimSpace(reason) == "" || textLength(reason) > maxText {
		return apierr.InvalidRequestDataf("Invalid restriction")
	}
	now := s.clock.Now()
	r := restrictionRow{ID: uuid.New(), UserID: userID, Capability: capability, DecisionID: decision.ID, Reason: reason,
		StartsAt: now}
	if days != nil {
		// In seconds, as Instant.plusSeconds: a time.Duration overflows after 292 years.
		expires := time.Unix(now.Unix()+int64(*days)*int64(day/time.Second), int64(now.Nanosecond())).In(now.Location())
		r.ExpiresAt = &expires
	}
	return s.store.insertRestriction(ctx, r)
}

// revokeRestriction ends a restriction now; revoking it again changes nothing.
func (s *service) revokeRestriction(ctx context.Context, moderatorID, restrictionID uuid.UUID) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.requireModerator(ctx, moderatorID); err != nil {
			return err
		}
		r, err := s.store.restrictionByID(ctx, restrictionID)
		if err != nil {
			return err
		}
		if r == nil {
			return apierr.NotFoundf("Restriction not found")
		}
		if r.RevokedAt != nil {
			return nil
		}
		if err := s.requireUser(ctx, moderatorID); err != nil {
			return err
		}
		return s.store.revokeRestriction(ctx, restrictionID, moderatorID, s.clock.Now())
	})
}

// restrictionsOf are the restrictions in force of the user of isu, for a moderator.
func (s *service) restrictionsOf(ctx context.Context, moderatorID uuid.UUID, isu int) ([]wire.UserRestriction, error) {
	var out []wire.UserRestriction
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		if err := s.requireModerator(ctx, moderatorID); err != nil {
			return err
		}
		u, err := s.users.FindByISU(ctx, isu)
		if err != nil {
			return err
		}
		if u == nil {
			return apierr.NotFoundf("User not found")
		}
		out, err = s.activeFor(ctx, u.ID)
		return err
	})
	return out, err
}

// restrictionsPort is ports.Restrictions.
type restrictionsPort struct{ s *service }

func (p restrictionsPort) ActiveFor(ctx context.Context, userID uuid.UUID) ([]wire.UserRestriction, error) {
	return p.s.activeFor(ctx, userID)
}

func (p restrictionsPort) Require(ctx context.Context, userID uuid.UUID, capability wire.RestrictionCapability) error {
	return p.s.require(ctx, userID, capability)
}
