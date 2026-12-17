package moderation

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Kotlin RestrictionServiceTest, RestrictionInForceTest and ModerationRevertConcurrencyTest.

func TestEmptyRestrictionsAllowEverythingAndOwnCapabilityOrAllDenies(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	capabilities := []wire.RestrictionCapability{wire.RestrictionCapabilitySubmitResources, wire.RestrictionCapabilityVote,
		wire.RestrictionCapabilityReport, wire.RestrictionCapabilityWriteReviews}
	free := f.user(t)
	for _, c := range capabilities {
		if err := f.s.require(ctx, free, c); err != nil {
			t.Fatal(err)
		}
	}
	for _, restricted := range append(capabilities, wire.RestrictionCapabilityAll) {
		owner := f.user(t)
		expires := start.Add(day)
		f.restriction(t, owner, restricted, start, &expires, nil)
		for _, c := range capabilities {
			err := f.s.require(ctx, owner, c)
			if c != restricted && restricted != wire.RestrictionCapabilityAll {
				if err != nil {
					t.Fatalf("%s blocks %s: %v", restricted, c, err)
				}
				continue
			}
			var e *apierr.Error
			if !errors.As(err, &e) || e.Code != apierr.Restricted || e.Capability != string(restricted) ||
				!e.ExpiresAt.Equal(expires) {
				t.Fatalf("%s, %s: %v", restricted, c, err)
			}
		}
		if active, _ := f.s.activeFor(ctx, owner); len(active) != 1 {
			t.Fatalf("%+v", active)
		}
	}
}

func TestRequireNamesTheLatestRestriction(t *testing.T) {
	f := setup(t)
	owner := f.user(t)
	f.restriction(t, owner, wire.RestrictionCapabilityVote, start.Add(-time.Hour), nil, nil)
	f.restriction(t, owner, wire.RestrictionCapabilityAll, start.Add(-time.Minute), nil, nil)
	var e *apierr.Error
	if err := f.s.require(context.Background(), owner, wire.RestrictionCapabilityVote); !errors.As(err, &e) ||
		e.Capability != "ALL" {
		t.Fatalf("%v", err)
	}
}

func TestEveryQueryKeepsExactlyTheRestrictionsInForce(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	now := f.clock.Now()
	type term struct {
		startsAt           time.Time
		expiresAt, revoked *time.Time
		inForce            bool
	}
	terms := []term{
		{now, nil, nil, true},
		{now.Add(-time.Minute), &now, nil, false},
		{now.Add(-time.Minute), ptr(now.Add(time.Second)), nil, true},
		{now.Add(time.Second), nil, nil, false},
		{now.Add(-time.Minute), nil, ptr(now.Add(-time.Second)), false},
	}
	var all, inForce []uuid.UUID
	for i, c := range terms {
		user := f.userWithISU(t, 973101+i)
		f.exec(t, `UPDATE users SET name = $2 WHERE id = $1`, user, "Synthetic restricted "+string(rune('a'+i)))
		f.restriction(t, user, wire.RestrictionCapabilityVote, c.startsAt, c.expiresAt, c.revoked)
		if inForceAt(c.startsAt, c.expiresAt, c.revoked, now) != c.inForce {
			t.Fatalf("Go rule, term %d", i)
		}
		all = append(all, user)
		if c.inForce {
			inForce = append(inForce, user)
		}
	}
	sorted := func(ids []uuid.UUID) []uuid.UUID {
		out := slices.Clone(ids)
		slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		return out
	}
	var active []uuid.UUID
	for _, u := range all {
		if rows, _ := f.s.active(ctx, u); len(rows) > 0 {
			active = append(active, u)
		}
	}
	if !slices.Equal(sorted(active), sorted(inForce)) {
		t.Fatalf("active: %v, want %v", active, inForce)
	}
	counts, err := f.m.Reads().CountActiveRestrictionsByUsers(ctx, all, now)
	if err != nil {
		t.Fatal(err)
	}
	var counted []uuid.UUID
	for _, c := range counts {
		counted = append(counted, c.UserID)
	}
	if !slices.Equal(sorted(counted), sorted(inForce)) {
		t.Fatalf("counted: %v", counted)
	}
	restricted, err := f.m.Reads().RestrictedUserIDs(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sorted(restricted), sorted(inForce)) {
		t.Fatalf("restricted: %v", restricted)
	}
	rows, total, err := f.m.Reads().RestrictionRows(ctx, nil, true, now, 0, 20, ptr("%synthetic restricted%"), "")
	if err != nil {
		t.Fatal(err)
	}
	var paged []uuid.UUID
	for _, r := range rows {
		paged = append(paged, r.UserID)
	}
	if !slices.Equal(sorted(paged), sorted(inForce)) || total != int64(len(inForce)) {
		t.Fatalf("page: %v %d", paged, total)
	}
}

func TestPermanentRestrictionsAndAnIdempotentRevocation(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	moderator := f.user(t, wire.UserRoleModerator)
	owner := f.user(t)
	_, caseID := f.submit(t, f.links, owner)
	f.decideWith(t, moderator, caseID, wire.ModerationDecisionRequest{Action: wire.ModerationActionRestrictUser,
		Note: ptr(" Спам "), Restriction: &wire.RestrictionRequest{Capability: wire.RestrictionCapabilityVote}})
	active, _ := f.s.activeFor(ctx, owner)
	if len(active) != 1 || active[0].ExpiresAt != nil || !active[0].StartsAt.Equal(start) || active[0].Reason != "Спам" {
		t.Fatalf("%+v", active)
	}
	f.later()
	if err := f.s.revokeRestriction(ctx, moderator, active[0].ID); err != nil {
		t.Fatal(err)
	}
	revokedAt := f.clock.Now()
	f.later()
	if err := f.s.revokeRestriction(ctx, moderator, active[0].ID); err != nil {
		t.Fatal(err)
	}
	r, _ := f.s.store.restrictionByID(ctx, active[0].ID)
	if r.RevokedBy == nil || *r.RevokedBy != moderator || !r.RevokedAt.Equal(revokedAt) {
		t.Fatalf("%+v", r)
	}
	if active, _ := f.s.activeFor(ctx, owner); len(active) != 0 {
		t.Fatal("still in force")
	}
}

func TestInvalidRestrictionsAndUnauthorizedRevocationsWriteNothing(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	owner := f.user(t)
	for _, c := range []struct {
		days   *int
		reason string
	}{{ptr(0), "Правила"}, {ptr(-1), "Правила"}, {nil, "  "}, {nil, strings.Repeat("я", 501)}} {
		err := f.d.InTx(ctx, func(ctx context.Context) error {
			return f.s.restrict(ctx, ports.ModerationDecision{ID: uuid.New()}, owner, wire.RestrictionCapabilityVote, c.days,
				c.reason)
		})
		wantError(t, err, apierr.InvalidRequestData, "Invalid restriction")
	}
	err := f.s.revokeRestriction(ctx, owner, uuid.New())
	wantError(t, err, apierr.PermissionDenied, "Moderator role required")
	err = f.s.revokeRestriction(ctx, f.user(t, wire.UserRoleModerator), uuid.New())
	wantError(t, err, apierr.NotFound, "Restriction not found")
	if f.count(t, `SELECT count(*) FROM user_restrictions`) != 0 {
		t.Fatal("recorded")
	}
}

func TestRestrictionsOfAUserNeedAModeratorAndAKnownISU(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	moderator := f.user(t, wire.UserRoleModerator)
	owner := f.userWithISU(t, 100002)
	f.restriction(t, owner, wire.RestrictionCapabilityVote, start, nil, nil)
	_, err := f.s.restrictionsOf(ctx, owner, 100002)
	wantError(t, err, apierr.PermissionDenied, "Moderator role required")
	_, err = f.s.restrictionsOf(ctx, moderator, 999999)
	wantError(t, err, apierr.NotFound, "User not found")
	got, err := f.s.restrictionsOf(ctx, moderator, 100002)
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestARevertRacingANewDecisionEndsAsIfOneRanFirst(t *testing.T) {
	f := setup(t)
	judge := f.user(t, wire.UserRoleModerator)
	id, caseID := f.submit(t, f.links, f.user(t))
	approval := f.decide(t, judge, caseID, wire.ModerationActionApprove).Decisions[0].ID
	f.later()
	var wg sync.WaitGroup
	gate := make(chan struct{})
	var revertErr, restoreErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-gate
		_, revertErr = f.s.revert(context.Background(), judge, caseID, approval)
	}()
	go func() {
		defer wg.Done()
		<-gate
		_, restoreErr = f.s.decide(context.Background(), judge, caseID,
			wire.ModerationDecisionRequest{Action: wire.ModerationActionRestore})
	}()
	close(gate)
	wg.Wait()
	// A RESTORE is taken on an open case and appended to a resolved one alike.
	if restoreErr != nil {
		t.Fatal(restoreErr)
	}
	s, _ := f.links.State(context.Background(), id)
	reverts := f.count(t, `SELECT count(*) FROM moderation_decision_reverts WHERE decision_id = $1`, approval)
	if revertErr == nil {
		// The revert ran first: the approval is undone, and the RESTORE resolved the reopened case.
		if s.RevisionStatus != ports.TargetRevisionPending || reverts != 1 {
			t.Fatalf("%+v %d", s, reverts)
		}
	} else {
		wantError(t, revertErr, apierr.BusinessRule, "Only the latest decision of a case can be reverted")
		if s.RevisionStatus != ports.TargetRevisionApproved || reverts != 0 {
			t.Fatalf("%+v %d", s, reverts)
		}
	}
	if c := f.caseRow(t, caseID); c.Status != wire.ModerationCaseStatusResolved {
		t.Fatal(c.Status)
	}
	if n := f.count(t, `SELECT count(*) FROM moderation_decisions WHERE case_id = $1`, caseID); n != 2 {
		t.Fatal(n)
	}
}
