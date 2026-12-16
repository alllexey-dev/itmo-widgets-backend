package moderation

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Kotlin ModerationReportServiceTest and CommunityModerationPersistenceTest.

func (f *fixture) restriction(t *testing.T, user uuid.UUID, capability wire.RestrictionCapability, startsAt time.Time,
	expiresAt, revokedAt *time.Time) uuid.UUID {
	t.Helper()
	_, caseID := f.submit(t, f.links, user)
	decision := uuid.New()
	f.exec(t, `INSERT INTO moderation_decisions (id, case_id, actor, action, created_at, moderator_id,
		restriction_capability) VALUES ($1, $2, 'MODERATOR', 'RESTRICT_USER', $3, $4, $5)`,
		decision, caseID, startsAt, f.user(t, wire.UserRoleModerator), capability)
	id := uuid.New()
	f.exec(t, `INSERT INTO user_restrictions (id, user_id, capability, decision_id, reason, starts_at, expires_at, revoked_at)
		VALUES ($1, $2, $3, $4, 'Правила', $5, $6, $7)`, id, user, capability, decision, startsAt, expiresAt, revokedAt)
	return id
}

func TestTheReportRestrictionIsCheckedBeforeAnything(t *testing.T) {
	f := setup(t)
	reporter := f.user(t)
	f.restriction(t, reporter, wire.RestrictionCapabilityReport, start, nil, nil)
	id := f.links.add(t, f.user(t), ports.TargetRevisionApproved)
	_, err := f.s.report(context.Background(), reporter, f.links.typ, id,
		wire.ModerationReportRequest{Reason: wire.ReportReasonBroken, Comment: ptr(strings.Repeat("x", 501))})
	wantError(t, err, apierr.Restricted, "Action restricted by moderation")
	var e *apierr.Error
	if !errors.As(err, &e) || e.Capability != "REPORT" || e.ExpiresAt != nil {
		t.Fatalf("%+v", e)
	}
	if f.count(t, `SELECT count(*) FROM moderation_reports`) != 0 {
		t.Fatal("recorded")
	}
}

func TestATeacherReviewAcceptsOnlyReviewReasons(t *testing.T) {
	f := setup(t)
	reporter := f.user(t)
	// The reason is checked even before the restriction.
	f.restriction(t, reporter, wire.RestrictionCapabilityAll, start, nil, nil)
	id := f.review.add(t, f.user(t), ports.TargetRevisionApproved)
	for _, reason := range []wire.ReportReason{wire.ReportReasonBroken, wire.ReportReasonWrongSubject} {
		_, err := f.s.report(context.Background(), reporter, f.review.typ, id, wire.ModerationReportRequest{Reason: reason})
		wantError(t, err, apierr.InvalidRequestData, "Unsupported report reason")
	}
}

func TestQuotaUnreportableTargetsDuplicatesAndLongCommentsWriteNothing(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	reporter := f.user(t)
	id := f.links.add(t, f.user(t), ports.TargetRevisionApproved)
	request := wire.ModerationReportRequest{Reason: wire.ReportReasonBroken}

	_, err := f.s.report(ctx, reporter, f.links.typ, id, wire.ModerationReportRequest{Reason: wire.ReportReasonBroken,
		Comment: ptr(strings.Repeat("я", 501))})
	wantError(t, err, apierr.InvalidRequestData, "Report comment is too long")
	_, err = f.s.report(ctx, uuid.New(), f.links.typ, id, request)
	wantError(t, err, apierr.NotFound, "User not found")

	f.links.set(t, id, "reportable", false)
	_, err = f.s.report(ctx, reporter, f.links.typ, id, request)
	wantError(t, err, apierr.BusinessRule, "Target cannot be reported")
	f.links.set(t, id, "reportable", true)

	if _, err := f.s.report(ctx, reporter, f.links.typ, id, request); err != nil {
		t.Fatal(err)
	}
	_, err = f.s.report(ctx, reporter, f.links.typ, id, request)
	wantError(t, err, apierr.BusinessRule, "Already reported")

	// The daily limit counts the reporter's reports of the last 86400 seconds on any target.
	f.exec(t, `INSERT INTO moderation_settings (key, value, updated_at, updated_by) VALUES
		('SUBJECT_RESOURCE.daily_report_limit', '2', $1, $2)`, start, reporter)
	other := f.links.add(t, f.user(t), ports.TargetRevisionApproved)
	if _, err := f.s.report(ctx, reporter, f.links.typ, other, request); err != nil {
		t.Fatal(err)
	}
	third := f.links.add(t, f.user(t), ports.TargetRevisionApproved)
	_, err = f.s.report(ctx, reporter, f.links.typ, third, request)
	wantError(t, err, apierr.BusinessRule, "Daily report limit reached")
	f.clock.Set(start.Add(day - time.Microsecond))
	_, err = f.s.report(ctx, reporter, f.links.typ, third, request)
	wantError(t, err, apierr.BusinessRule, "Daily report limit reached")
	f.clock.Set(start.Add(day))
	if _, err := f.s.report(ctx, reporter, f.links.typ, third, request); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT count(*) FROM moderation_reports`); n != 3 {
		t.Fatal(n)
	}
}

func TestTheDistinctReporterThresholdOpensOneCase(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.exec(t, `INSERT INTO moderation_settings (key, value, updated_at, updated_by) VALUES
		('SUBJECT_RESOURCE.report_threshold', '2', $1, $2)`, start, f.user(t))
	id := f.links.add(t, f.user(t), ports.TargetRevisionApproved)
	first := f.user(t)
	got, err := f.s.report(ctx, first, f.links.typ, id, wire.ModerationReportRequest{Reason: wire.ReportReasonBroken,
		Comment: ptr("  Не открывается  ")})
	if err != nil || len(got) != 1 || *got[0].Comment != "Не открывается" || got[0].Reason != wire.ReportReasonBroken {
		t.Fatalf("%+v %v", got, err)
	}
	if f.openCaseOf(t, f.links.typ, id) != nil {
		t.Fatal("opened below the threshold")
	}
	f.later()
	got, err = f.s.report(ctx, f.user(t), f.links.typ, id, wire.ModerationReportRequest{Reason: wire.ReportReasonSpam,
		Comment: ptr("   ")})
	if err != nil || len(got) != 2 || got[1].Comment != nil {
		t.Fatalf("%+v %v", got, err)
	}
	c := f.openCaseOf(t, f.links.typ, id)
	if c == nil || c.Reason != wire.ModerationCaseReasonReports {
		t.Fatalf("%+v", c)
	}
	_, err = f.s.report(ctx, first, f.links.typ, id, wire.ModerationReportRequest{Reason: wire.ReportReasonBroken})
	wantError(t, err, apierr.BusinessRule, "Already reported")
	f.report(t, f.user(t), f.links, id, wire.ReportReasonOther)
	if n := f.count(t, `SELECT count(*) FROM moderation_cases`); n != 1 {
		t.Fatal(n)
	}
}

func TestSimultaneousDistinctReportsCrossTheThresholdExactlyOnce(t *testing.T) {
	f := setup(t)
	id := f.links.add(t, f.user(t), ports.TargetRevisionApproved)
	reporters := []uuid.UUID{f.user(t), f.user(t), f.user(t)}
	var wg sync.WaitGroup
	errs := make([]error, len(reporters))
	gate := make(chan struct{})
	for i, reporter := range reporters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			_, errs[i] = f.s.report(context.Background(), reporter, f.links.typ, id,
				wire.ModerationReportRequest{Reason: wire.ReportReasonBroken})
		}()
	}
	close(gate)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	n, _ := f.s.store.countActiveDistinctReporters(context.Background(), f.links.typ, id)
	if n != 3 {
		t.Fatal(n)
	}
	if c := f.count(t, `SELECT count(*) FROM moderation_cases WHERE target_id = $1 AND reason = 'REPORTS'`, id); c != 1 {
		t.Fatalf("%d cases", c)
	}
}

func TestTheReportsPortDismissesRestoresAndDeletes(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	p := f.m.Reports()
	moderator := f.user(t, wire.UserRoleModerator)
	id, caseID := f.submit(t, f.links, f.user(t))
	reporters := []uuid.UUID{f.user(t), f.user(t)}
	for _, r := range reporters {
		f.report(t, r, f.links, id, wire.ReportReasonBroken)
	}
	ids, err := p.ReportedTargetIDs(ctx, f.links.typ, []uuid.UUID{id, uuid.New()}, reporters[0])
	if err != nil || len(ids) != 1 || ids[0] != id {
		t.Fatalf("%v %v", ids, err)
	}
	if ok, _ := p.HasReported(ctx, f.links.typ, id, moderator); ok {
		t.Fatal("reported by a non-reporter")
	}
	out := f.decide(t, moderator, caseID, wire.ModerationActionReject)
	if active, _ := p.ActiveFor(ctx, f.links.typ, id); len(active) != 0 {
		t.Fatalf("%+v", active)
	}
	if n, _ := p.DismissedCountOf(ctx, reporters[0]); n != 1 {
		t.Fatal(n)
	}
	d := ports.ModerationDecision{ID: out.Decisions[0].ID}
	if err := p.RestoreDismissedBy(ctx, d); err != nil {
		t.Fatal(err)
	}
	if active, _ := p.ActiveFor(ctx, f.links.typ, id); len(active) != 2 {
		t.Fatalf("%+v", active)
	}
	if err := p.DeleteAllFor(ctx, f.links.typ, id); err != nil {
		t.Fatal(err)
	}
	if f.count(t, `SELECT count(*) FROM moderation_reports`) != 0 {
		t.Fatal("not deleted")
	}
}
