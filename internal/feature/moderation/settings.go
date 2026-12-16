package moderation

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The per-type moderation policies (Kotlin ModerationSettingsService and ModerationPolicy). A policy is stored as
// one row per key, `<TYPE>.<key>`; a missing key has its default.

// policyKeys are the stored keys of a policy in the Kotlin toKeys order, which is also the order of the audit.
var policyKeys = []string{
	"premoderation", "report_threshold", "vote_threshold", "daily_submission_limit", "daily_report_limit",
}

// policyTTL is how long a policy read outside a transaction may be served from the cache.
const policyTTL = 30 * time.Second

func defaultPolicy() wire.ModerationPolicy {
	var p wire.ModerationPolicy
	p.SetDefaults()
	return p
}

func validatePolicy(p wire.ModerationPolicy) error {
	if p.ReportThreshold < 1 || p.VoteThreshold > -1 || p.DailySubmissionLimit < 1 || p.DailyReportLimit < 1 {
		return apierr.InvalidRequestDataf("Invalid moderation policy limits")
	}
	return nil
}

// policyValues is p as stored values, by key without the type prefix.
func policyValues(p wire.ModerationPolicy) map[string]string {
	return map[string]string{
		"premoderation":          strconv.FormatBool(p.Premoderation),
		"report_threshold":       strconv.Itoa(p.ReportThreshold),
		"vote_threshold":         strconv.Itoa(p.VoteThreshold),
		"daily_submission_limit": strconv.Itoa(p.DailySubmissionLimit),
		"daily_report_limit":     strconv.Itoa(p.DailyReportLimit),
	}
}

func prefix(t wire.ModerationTargetType) string { return string(t) + "." }

// policyFrom reads the policy of t from its stored rows; a value that is no boolean or number is a broken database
// (500), a stored policy that breaks the limits is refused as Kotlin's validate refuses it.
func policyFrom(t wire.ModerationTargetType, stored map[string]string) (wire.ModerationPolicy, error) {
	defaults := policyValues(defaultPolicy())
	value := func(key string) string {
		if v, ok := stored[prefix(t)+key]; ok {
			return v
		}
		return defaults[key]
	}
	var p wire.ModerationPolicy
	switch value("premoderation") {
	case "true":
		p.Premoderation = true
	case "false":
	default:
		return p, fmt.Errorf("moderation: %s.premoderation is not a boolean", t)
	}
	for key, field := range map[string]*int{
		"report_threshold": &p.ReportThreshold, "vote_threshold": &p.VoteThreshold,
		"daily_submission_limit": &p.DailySubmissionLimit, "daily_report_limit": &p.DailyReportLimit,
	} {
		n, err := strconv.ParseInt(value(key), 10, 32)
		if err != nil {
			return p, fmt.Errorf("moderation: %s.%s is not a number", t, key)
		}
		*field = int(n)
	}
	return p, validatePolicy(p)
}

func (s *service) readPolicy(ctx context.Context, t wire.ModerationTargetType) (wire.ModerationPolicy, error) {
	stored, err := s.store.settingsOf(ctx, prefix(t))
	if err != nil {
		return wire.ModerationPolicy{}, err
	}
	return policyFrom(t, stored)
}

type cachedPolicy struct {
	value     wire.ModerationPolicy
	expiresAt time.Time
}

// policyCache keeps policies read outside a transaction for policyTTL; an update clears it once it commits.
type policyCache struct {
	mu      sync.Mutex
	entries map[wire.ModerationTargetType]cachedPolicy
}

func newPolicyCache() *policyCache {
	return &policyCache{entries: map[wire.ModerationTargetType]cachedPolicy{}}
}

func (c *policyCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.entries)
}

// policy is the policy of t. Inside a transaction it is always read from the database: a write must observe the
// committed policy after taking the type lock, never a cached one. (Kotlin also cached inside read-only
// transactions; Go cannot tell those apart, so it reads them fresh.)
func (s *service) policy(ctx context.Context, t wire.ModerationTargetType) (wire.ModerationPolicy, error) {
	if db.Active(ctx) {
		return s.readPolicy(ctx, t)
	}
	now := s.clock.Now()
	s.policies.mu.Lock()
	cached, ok := s.policies.entries[t]
	s.policies.mu.Unlock()
	if ok && cached.expiresAt.After(now) {
		return cached.value, nil
	}
	p, err := s.readPolicy(ctx, t)
	if err != nil {
		return p, err
	}
	s.policies.mu.Lock()
	s.policies.entries[t] = cachedPolicy{value: p, expiresAt: now.Add(policyTTL)}
	s.policies.mu.Unlock()
	return p, nil
}

// readSettings are the policies of every type, read fresh.
func (s *service) readSettings(ctx context.Context) (wire.ModerationSettings, error) {
	out := wire.ModerationSettings{Policies: map[wire.ModerationTargetType]wire.ModerationPolicy{}}
	for _, t := range targetTypes {
		p, err := s.readPolicy(ctx, t)
		if err != nil {
			return out, err
		}
		out.Policies[t] = p
	}
	return out, nil
}

// settingsFor are the policies for a moderator (Kotlin ModerationSettingsService.settings).
func (s *service) settingsFor(ctx context.Context, moderatorID uuid.UUID) (wire.ModerationSettings, error) {
	var out wire.ModerationSettings
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		if err := s.requireModerator(ctx, moderatorID); err != nil {
			return err
		}
		var err error
		out, err = s.readSettings(ctx)
		return err
	})
	return out, err
}

// updateSettings stores the policies of every type; switching premoderation off approves the open submissions of
// that type the target may publish (Kotlin ModerationSettingsService.update). Requires the caller's tx.
func (s *service) updateSettings(ctx context.Context, moderatorID uuid.UUID, request wire.ModerationSettings) error {
	if err := s.requireModerator(ctx, moderatorID); err != nil {
		return err
	}
	if len(request.Policies) != len(targetTypes) {
		return apierr.InvalidRequestDataf("All moderation target policies are required")
	}
	for _, t := range targetTypes {
		if _, ok := request.Policies[t]; !ok {
			return apierr.InvalidRequestDataf("All moderation target policies are required")
		}
	}
	for _, t := range targetTypes {
		if err := validatePolicy(request.Policies[t]); err != nil {
			return err
		}
	}
	if !request.Policies[wire.ModerationTargetTypeTeacherReview].Premoderation {
		return apierr.InvalidRequestDataf("Teacher reviews are always premoderated")
	}
	if err := s.lockAll(ctx); err != nil {
		return err
	}
	for _, t := range targetTypes {
		next := request.Policies[t]
		before, err := s.readPolicy(ctx, t)
		if err != nil {
			return err
		}
		previous, values := policyValues(before), policyValues(next)
		for _, key := range policyKeys {
			if previous[key] == values[key] {
				continue
			}
			if err := s.store.upsertSetting(ctx, prefix(t)+key, values[key], s.clock.Now(), moderatorID); err != nil {
				return err
			}
		}
		if before.Premoderation && !next.Premoderation {
			if err := s.approveOpenSubmissions(ctx, moderatorID, t); err != nil {
				return err
			}
		}
	}
	// Never publish an uncommitted policy in the process-wide cache.
	db.AfterCommit(ctx, s.policies.clear)
	return nil
}

// approveOpenSubmissions approves, as moderatorID, the open submissions of t the target may publish now. A
// moderator's own submissions wait for someone else; an admin's are approved too (decide).
func (s *service) approveOpenSubmissions(ctx context.Context, moderatorID uuid.UUID, t wire.ModerationTargetType) error {
	open, err := s.store.casesByStatus(ctx, wire.ModerationCaseStatusOpen)
	if err != nil {
		return err
	}
	var target interface {
		CanAutoApprove(context.Context, uuid.UUID) (bool, error)
		OwnerID(context.Context, uuid.UUID) (uuid.UUID, error)
	}
	for _, c := range open {
		if c.TargetType != t || c.Reason != wire.ModerationCaseReasonSubmission {
			continue
		}
		if target == nil {
			if target, err = s.targets.forType(t); err != nil {
				return err
			}
		}
		ok, err := target.CanAutoApprove(ctx, c.TargetID)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		owner, err := target.OwnerID(ctx, c.TargetID)
		if err != nil {
			return err
		}
		if owner == moderatorID {
			admin, err := s.isAdmin(ctx, moderatorID)
			if err != nil {
				return err
			}
			if !admin {
				continue
			}
		}
		note := "Premoderation disabled"
		if _, err := s.decideIn(ctx, moderatorID, c.ID,
			wire.ModerationDecisionRequest{Action: wire.ModerationActionApprove, Note: &note}); err != nil {
			return err
		}
	}
	return nil
}

// updateSettingsAudited is the admin's update: the same locks the update takes, so the recorded "before" is the
// state it replaces, and one audit row naming every changed key with its old and new value (Kotlin
// AdminModerationService.updateSettings). The changes are listed in target type order and, within a type, in key
// order.
func (s *service) updateSettingsAudited(ctx context.Context, adminID uuid.UUID,
	request wire.ModerationSettings) (wire.ModerationSettings, error) {
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.roles.RequireAdmin(ctx, adminID); err != nil {
			return err
		}
		if err := s.lockAll(ctx); err != nil {
			return err
		}
		if err := s.requireModerator(ctx, adminID); err != nil {
			return err
		}
		before, err := s.readSettings(ctx)
		if err != nil {
			return err
		}
		if err := s.updateSettings(ctx, adminID, request); err != nil {
			return err
		}
		var changes []string
		for _, t := range targetTypes {
			next, ok := request.Policies[t]
			if !ok {
				continue
			}
			previous, values := policyValues(before.Policies[t]), policyValues(next)
			for _, key := range policyKeys {
				if previous[key] != values[key] {
					changes = append(changes, fmt.Sprintf("%s%s %s -> %s", prefix(t), key, previous[key], values[key]))
				}
			}
		}
		if len(changes) == 0 {
			return nil
		}
		details := strings.Join(changes, "; ")
		return s.audit.Record(ctx, adminID, audit.ModerationSettingsChanged, "moderation-settings", &details)
	})
	if err != nil {
		return wire.ModerationSettings{}, err
	}
	return request, nil
}

// adminSettings are the policies for an admin.
func (s *service) adminSettings(ctx context.Context, adminID uuid.UUID) (wire.ModerationSettings, error) {
	var out wire.ModerationSettings
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		if err := s.roles.RequireAdmin(ctx, adminID); err != nil {
			return err
		}
		var err error
		out, err = s.settingsFor(ctx, adminID)
		return err
	})
	return out, err
}

// policiesPort is ports.ModerationPolicies.
type policiesPort struct{ s *service }

func (p policiesPort) Policy(ctx context.Context, t wire.ModerationTargetType) (wire.ModerationPolicy, error) {
	return p.s.policy(ctx, t)
}
