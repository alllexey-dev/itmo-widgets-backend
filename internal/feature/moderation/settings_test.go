package moderation

import (
	"context"
	"regexp"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Kotlin ModerationPolicyTest, ModerationSettingsServiceTest and the settings part of AdminModerationServiceTest.

func settingsOf(links, reviews wire.ModerationPolicy) wire.ModerationSettings {
	return wire.ModerationSettings{Policies: map[wire.ModerationTargetType]wire.ModerationPolicy{
		wire.ModerationTargetTypeSubjectResource: links, wire.ModerationTargetTypeTeacherReview: reviews,
	}}
}

func TestMissingAndUnknownKeysKeepDefaultsAndPoliciesRoundTrip(t *testing.T) {
	typ := wire.ModerationTargetTypeSubjectResource
	for _, stored := range []map[string]string{{}, {"SUBJECT_RESOURCE.future": "99"}, {"TEACHER_REVIEW.report_threshold": "7"}} {
		p, err := policyFrom(typ, stored)
		if err != nil || p != defaultPolicy() {
			t.Fatalf("%+v %v", p, err)
		}
	}
	policy := wire.ModerationPolicy{Premoderation: false, ReportThreshold: 7, VoteThreshold: -5, DailySubmissionLimit: 9,
		DailyReportLimit: 20}
	stored := map[string]string{}
	key := regexp.MustCompile(`^[A-Z_]+\.[a-z_]+$`)
	for k, v := range policyValues(policy) {
		if !key.MatchString(prefix(typ) + k) {
			t.Fatal(k)
		}
		stored[prefix(typ)+k] = v
	}
	if p, err := policyFrom(typ, stored); err != nil || p != policy {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := policyFrom(typ, map[string]string{"SUBJECT_RESOURCE.premoderation": "yes"}); err == nil ||
		apierr.From(err).Status != 500 {
		t.Fatalf("%v", err)
	}
}

func TestInvalidThresholdsAndLimitsAreRefused(t *testing.T) {
	for _, change := range []func(*wire.ModerationPolicy){
		func(p *wire.ModerationPolicy) { p.ReportThreshold = 0 },
		func(p *wire.ModerationPolicy) { p.VoteThreshold = 0 },
		func(p *wire.ModerationPolicy) { p.DailySubmissionLimit = 0 },
		func(p *wire.ModerationPolicy) { p.DailyReportLimit = 0 },
	} {
		p := defaultPolicy()
		change(&p)
		wantError(t, validatePolicy(p), apierr.InvalidRequestData, "Invalid moderation policy limits")
	}
}

func TestDisablingPremoderationApprovesOnlyTheSubmissionQueueAsTheAdmin(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	admin := f.user(t, wire.UserRoleAdmin)
	owner := f.user(t)
	submission, submissionCase := f.submit(t, f.links, owner)
	reported := f.links.add(t, owner, ports.TargetRevisionApproved)
	reportsCase, _ := f.s.openCase(ctx, f.links.typ, reported, wire.ModerationCaseReasonReports)
	voted := f.links.add(t, owner, ports.TargetRevisionApproved)
	votesCase, _ := f.s.openCase(ctx, f.links.typ, voted, wire.ModerationCaseReasonVotes)
	_, reviewCase := f.submit(t, f.review, owner)
	refusing, refusingCase := f.submit(t, f.links, owner)
	f.links.set(t, refusing, "auto_approve", false)
	_, ownCase := f.submit(t, f.links, admin)

	if p, _ := f.s.policy(ctx, f.links.typ); !p.Premoderation {
		t.Fatal("premoderated by default")
	}
	off := defaultPolicy()
	off.Premoderation = false
	request := settingsOf(off, defaultPolicy())
	got, err := f.s.updateSettingsAudited(ctx, admin, request)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Policies) != 2 || got.Policies[f.links.typ] != off {
		t.Fatalf("%+v", got)
	}
	for _, c := range []struct {
		id   uuid.UUID
		want wire.ModerationCaseStatus
	}{
		{submissionCase, wire.ModerationCaseStatusResolved}, {reportsCase, wire.ModerationCaseStatusOpen},
		{votesCase, wire.ModerationCaseStatusOpen}, {reviewCase, wire.ModerationCaseStatusOpen},
		{refusingCase, wire.ModerationCaseStatusOpen}, {ownCase, wire.ModerationCaseStatusResolved},
	} {
		if got := f.caseRow(t, c.id); got.Status != c.want {
			t.Fatalf("%s: %s, want %s", got.Reason, got.Status, c.want)
		}
	}
	history, _ := f.s.store.decisionsOf(ctx, submissionCase)
	if len(history) != 1 || history[0].Action != wire.ModerationActionApprove || *history[0].ModeratorID != admin ||
		*history[0].Note != "Premoderation disabled" {
		t.Fatalf("%+v", history)
	}
	if s, _ := f.links.State(ctx, submission); s.RevisionStatus != ports.TargetRevisionApproved {
		t.Fatalf("%+v", s)
	}
	stored := f.rows(t, `SELECT key, value, CAST(updated_by AS text) AS updated_by FROM moderation_settings ORDER BY key`)
	if want := "[map[key:SUBJECT_RESOURCE.premoderation updated_by:" + admin.String() + " value:false]]"; stored != want {
		t.Fatalf("%s", stored)
	}
	if p, _ := f.s.policy(ctx, f.links.typ); p.Premoderation {
		t.Fatal("the cache kept the old policy")
	}
	audit := f.rows(t, `SELECT action, target, details FROM admin_audit ORDER BY created_at`)
	if want := "[map[action:MODERATION_SETTINGS_CHANGED details:SUBJECT_RESOURCE.premoderation true -> false target:moderation-settings]]"; audit != want {
		t.Fatalf("%s", audit)
	}

	// The same request again changes nothing, writes nothing and audits nothing.
	f.later()
	if _, err := f.s.updateSettingsAudited(ctx, admin, request); err != nil {
		t.Fatal(err)
	}
	if again := f.rows(t, `SELECT key, value, CAST(updated_by AS text) AS updated_by FROM moderation_settings ORDER BY key`); again != stored {
		t.Fatal(again)
	}
	if n := f.count(t, `SELECT count(*) FROM admin_audit`); n != 1 {
		t.Fatal(n)
	}
}

func TestDisablingPremoderationLeavesAModeratorsOwnSubmissionsToAnother(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	moderator := f.user(t, wire.UserRoleModerator)
	_, own := f.submit(t, f.links, moderator)
	off := defaultPolicy()
	off.Premoderation = false
	err := f.d.InTx(ctx, func(ctx context.Context) error {
		return f.s.updateSettings(ctx, moderator, settingsOf(off, defaultPolicy()))
	})
	if err != nil {
		t.Fatal(err)
	}
	if c := f.caseRow(t, own); c.Status != wire.ModerationCaseStatusOpen {
		t.Fatal(c.Status)
	}
}

func TestSettingsRefuseIncompleteOrInvalidRequestsAndNonAdmins(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	admin := f.user(t, wire.UserRoleAdmin)
	moderator := f.user(t, wire.UserRoleModerator)
	_, err := f.s.updateSettingsAudited(ctx, admin, wire.ModerationSettings{})
	wantError(t, err, apierr.InvalidRequestData, "All moderation target policies are required")
	_, err = f.s.updateSettingsAudited(ctx, admin, wire.ModerationSettings{Policies: map[wire.ModerationTargetType]wire.ModerationPolicy{
		wire.ModerationTargetTypeSubjectResource: defaultPolicy()}})
	wantError(t, err, apierr.InvalidRequestData, "All moderation target policies are required")
	bad := defaultPolicy()
	bad.VoteThreshold = 1
	_, err = f.s.updateSettingsAudited(ctx, admin, settingsOf(defaultPolicy(), bad))
	wantError(t, err, apierr.InvalidRequestData, "Invalid moderation policy limits")
	open := defaultPolicy()
	open.Premoderation = false
	_, err = f.s.updateSettingsAudited(ctx, admin, settingsOf(defaultPolicy(), open))
	wantError(t, err, apierr.InvalidRequestData, "Teacher reviews are always premoderated")
	_, err = f.s.updateSettingsAudited(ctx, moderator, settingsOf(defaultPolicy(), defaultPolicy()))
	wantError(t, err, apierr.PermissionDenied, "Admin role required")
	_, err = f.s.adminSettings(ctx, moderator)
	wantError(t, err, apierr.PermissionDenied, "Admin role required")
	_, err = f.s.settingsFor(ctx, f.user(t))
	wantError(t, err, apierr.PermissionDenied, "Moderator role required")
	if f.count(t, `SELECT count(*) FROM moderation_settings`)+f.count(t, `SELECT count(*) FROM admin_audit`) != 0 {
		t.Fatal("written")
	}
	got, err := f.s.settingsFor(ctx, moderator)
	if err != nil || len(got.Policies) != 2 || got.Policies[wire.ModerationTargetTypeTeacherReview] != defaultPolicy() {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestTheAuditListsEveryChangedKeyWithItsOldAndNewValue(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	admin := f.user(t, wire.UserRoleAdmin)
	links := defaultPolicy()
	links.DailySubmissionLimit = 5
	reviews := defaultPolicy()
	reviews.ReportThreshold = 4
	reviews.VoteThreshold = -6
	if _, err := f.s.updateSettingsAudited(ctx, admin, settingsOf(links, reviews)); err != nil {
		t.Fatal(err)
	}
	audit := f.rows(t, `SELECT details FROM admin_audit`)
	want := "[map[details:SUBJECT_RESOURCE.daily_submission_limit 20 -> 5; TEACHER_REVIEW.report_threshold 3 -> 4; " +
		"TEACHER_REVIEW.vote_threshold -3 -> -6]]"
	if audit != want {
		t.Fatal(audit)
	}
}

func TestAPolicyReadOutsideATransactionIsCachedForThirtySeconds(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	admin := f.user(t)
	if p, _ := f.s.policy(ctx, f.links.typ); p != defaultPolicy() {
		t.Fatalf("%+v", p)
	}
	f.exec(t, `INSERT INTO moderation_settings (key, value, updated_at, updated_by) VALUES
		('SUBJECT_RESOURCE.report_threshold', '5', $1, $2)`, start, admin)
	if p, _ := f.s.policy(ctx, f.links.typ); p.ReportThreshold != 3 {
		t.Fatal("not cached")
	}
	// A transaction always reads the committed policy.
	_ = f.d.InTx(ctx, func(ctx context.Context) error {
		if p, _ := f.s.policy(ctx, f.links.typ); p.ReportThreshold != 5 {
			t.Fatal("cached in a transaction")
		}
		return nil
	})
	f.clock.Advance(policyTTL)
	if p, _ := f.s.policy(ctx, f.links.typ); p.ReportThreshold != 5 {
		t.Fatal("cached too long")
	}
}
