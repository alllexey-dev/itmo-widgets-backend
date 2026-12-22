package moderation

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Kotlin ModerationStatisticsTest: synthetic cases in 2032; Moscow is UTC+3, its day starts at 21:00 UTC.

func period(t *testing.T, from, to string) stats.Period {
	t.Helper()
	a, err := jsonx.ParseLocalDate(from)
	if err != nil {
		t.Fatal(err)
	}
	b, err := jsonx.ParseLocalDate(to)
	if err != nil {
		t.Fatal(err)
	}
	p, err := stats.NewPeriod(a, b)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func at(t *testing.T, text string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, text)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (f *fixture) statsCase(t *testing.T, typ wire.ModerationTargetType, reason wire.ModerationCaseReason, opened string,
	status wire.ModerationCaseStatus, closed string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	var resolved *time.Time
	if closed != "" {
		resolved = ptr(at(t, closed))
	}
	f.exec(t, `INSERT INTO moderation_cases (id, target_type, target_id, status, reason, opened_at, resolved_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, typ, uuid.New(), status, reason, at(t, opened), resolved)
	return id
}

func (f *fixture) statsDecision(t *testing.T, caseID uuid.UUID, action wire.ModerationAction, created string,
	moderator *uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	actor := wire.ModerationActorModerator
	if moderator == nil {
		actor = wire.ModerationActorPolicy
	}
	f.exec(t, `INSERT INTO moderation_decisions (id, case_id, moderator_id, actor, action, created_at,
		restriction_capability) VALUES ($1, $2, $3, $4, $5::text, $6,
		CASE WHEN $5::text = 'RESTRICT_USER' THEN 'ALL' END)`, id, caseID, moderator, actor, action, at(t, created))
	return id
}

func (f *fixture) statsReport(t *testing.T, typ wire.ModerationTargetType, target, reporter uuid.UUID,
	reason wire.ReportReason, created string, dismissed bool) {
	t.Helper()
	var dismissedAt *time.Time
	if dismissed {
		dismissedAt = ptr(at(t, "2032-03-06T00:00:00Z"))
	}
	f.exec(t, `INSERT INTO moderation_reports (id, target_type, target_id, reporter_id, reason, created_at, dismissed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, uuid.New(), typ, target, reporter, reason, at(t, created), dismissedAt)
}

func (f *fixture) stats(t *testing.T, p stats.Period) ports.ModerationStats {
	t.Helper()
	out, err := f.m.Reads().Stats(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAnEmptyPeriodHasEveryDayWithAFlatBacklog(t *testing.T) {
	f := setup(t)
	empty := period(t, "2032-07-01", "2032-07-03")
	s := f.stats(t, empty)
	var days []jsonx.LocalDate
	for _, d := range s.Days {
		days = append(days, d.Day)
		if d.CasesOpened != 0 || d.CasesResolved != 0 || d.CasesWithdrawn != 0 || d.Reports != 0 || d.Backlog != 0 {
			t.Fatalf("%+v", d)
		}
	}
	if !slices.Equal(days, empty.Days()) || len(s.Cases) != 0 || len(s.Decisions) != 0 || len(s.Reports) != 0 {
		t.Fatalf("%+v", s)
	}
	usage, err := f.m.Usage().Usage(context.Background(), empty)
	if err != nil || *usage.Events != 0 || len(usage.Users) != 0 {
		t.Fatalf("%+v %v", usage, err)
	}
	if one := f.stats(t, period(t, "2032-03-03", "2032-03-03")); len(one.Days) != 1 {
		t.Fatalf("%+v", one.Days)
	}
}

func TestCasesCountByMoscowDayWithTheBacklogAndByReasonWithTheirDecisionTimes(t *testing.T) {
	f := setup(t)
	moderator := ptr(f.user(t, wire.UserRoleModerator))
	links, reviews := wire.ModerationTargetTypeSubjectResource, wire.ModerationTargetTypeTeacherReview
	open, resolved, withdrawn := wire.ModerationCaseStatusOpen, wire.ModerationCaseStatusResolved, wire.ModerationCaseStatusWithdrawn
	// Open before the period: two still open at its start, one resolved in it.
	f.statsCase(t, links, wire.ModerationCaseReasonReports, "2032-02-20T10:00:00Z", open, "")
	f.statsCase(t, reviews, wire.ModerationCaseReasonSubmission, "2032-02-29T20:59:59Z", open, "")
	earlier := f.statsCase(t, links, wire.ModerationCaseReasonVotes, "2032-02-25T10:00:00Z", resolved, "2032-03-02T10:00:00Z")
	// Opened in the period.
	midnight := f.statsCase(t, links, wire.ModerationCaseReasonSubmission, "2032-02-29T21:00:00Z", resolved, "2032-03-01T21:01:40Z")
	quick := f.statsCase(t, links, wire.ModerationCaseReasonSubmission, "2032-03-01T10:00:00Z", resolved, "2032-03-01T10:10:00Z")
	f.statsCase(t, reviews, wire.ModerationCaseReasonReports, "2032-03-03T12:00:00Z", withdrawn, "2032-03-04T12:00:00Z")
	last := f.statsCase(t, reviews, wire.ModerationCaseReasonReports, "2032-03-05T20:59:59Z", open, "")
	after := f.statsCase(t, reviews, wire.ModerationCaseReasonReports, "2032-03-05T21:00:00Z", open, "")
	f.statsDecision(t, quick, wire.ModerationActionApprove, "2032-03-01T10:10:00Z", moderator)
	f.statsDecision(t, midnight, wire.ModerationActionApprove, "2032-03-01T21:01:40Z", nil)
	f.statsDecision(t, earlier, wire.ModerationActionReject, "2032-03-02T10:00:00Z", moderator)
	f.statsDecision(t, earlier, wire.ModerationActionHide, "2032-02-28T10:00:00Z", moderator)
	f.statsDecision(t, last, wire.ModerationActionHide, "2032-03-05T21:00:00Z", moderator)
	f.statsDecision(t, after, wire.ModerationActionDismiss, "2032-03-06T10:00:00Z", moderator)

	s := f.stats(t, period(t, "2032-03-01", "2032-03-05"))
	column := func(get func(ports.ModerationStatsDay) int64) []int64 {
		var out []int64
		for _, d := range s.Days {
			out = append(out, get(d))
		}
		return out
	}
	for name, c := range map[string]struct{ got, want []int64 }{
		"opened":    {column(func(d ports.ModerationStatsDay) int64 { return d.CasesOpened }), []int64{2, 0, 1, 0, 1}},
		"resolved":  {column(func(d ports.ModerationStatsDay) int64 { return d.CasesResolved }), []int64{1, 2, 0, 0, 0}},
		"withdrawn": {column(func(d ports.ModerationStatsDay) int64 { return d.CasesWithdrawn }), []int64{0, 0, 0, 1, 0}},
		"backlog":   {column(func(d ports.ModerationStatsDay) int64 { return d.Backlog }), []int64{4, 2, 3, 2, 3}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s: %v, want %v", name, c.got, c.want)
		}
	}
	wantCases := []ports.ModerationCaseStats{
		// 86500 s and 600 s.
		{TargetType: links, Reason: wire.ModerationCaseReasonSubmission, Opened: 2, Resolved: 2,
			MedianSecondsToDecision: ptr(int64(43550)), MaxSecondsToDecision: ptr(int64(86500))},
		{TargetType: reviews, Reason: wire.ModerationCaseReasonReports, Opened: 2, Withdrawn: 1},
	}
	if len(s.Cases) != 2 {
		t.Fatalf("%+v", s.Cases)
	}
	for i, c := range s.Cases {
		w := wantCases[i]
		if c.TargetType != w.TargetType || c.Reason != w.Reason || c.Opened != w.Opened || c.Resolved != w.Resolved ||
			c.Withdrawn != w.Withdrawn || !samePtr(c.MedianSecondsToDecision, w.MedianSecondsToDecision) ||
			!samePtr(c.MaxSecondsToDecision, w.MaxSecondsToDecision) {
			t.Fatalf("%d: %+v", i, c)
		}
	}
	wantDecisions := []ports.ModerationDecisionCount{
		{TargetType: links, Action: wire.ModerationActionApprove, Actor: wire.ModerationActorModerator, Count: 1},
		{TargetType: links, Action: wire.ModerationActionApprove, Actor: wire.ModerationActorPolicy, Count: 1},
		{TargetType: links, Action: wire.ModerationActionReject, Actor: wire.ModerationActorModerator, Count: 1},
	}
	if !slices.Equal(s.Decisions, wantDecisions) {
		t.Fatalf("%+v", s.Decisions)
	}
}

// Hiding what was approved long ago is no late decision: the case was closed when it was approved.
func TestADecisionAppendedToAResolvedCaseLeavesItsFirstClosing(t *testing.T) {
	f := setup(t)
	moderator := ptr(f.user(t, wire.UserRoleModerator))
	links := wire.ModerationTargetTypeSubjectResource
	id := f.statsCase(t, links, wire.ModerationCaseReasonSubmission, "2032-03-01T10:00:00Z",
		wire.ModerationCaseStatusResolved, "2032-03-03T10:00:00Z")
	f.statsDecision(t, id, wire.ModerationActionApprove, "2032-03-01T10:10:00Z", moderator)
	hide := f.statsDecision(t, id, wire.ModerationActionHide, "2032-03-03T10:00:00Z", moderator)
	f.exec(t, `UPDATE moderation_decisions SET prior_revision_status = 'APPROVED', prior_edited_at = created_at,
		prior_decided_at = created_at,		prior_case_resolved_at = $2 WHERE id = $1`, hide, at(t, "2032-03-01T10:10:00Z"))
	s := f.stats(t, period(t, "2032-03-01", "2032-03-03"))
	for i, resolved := range []int64{1, 0, 0} {
		if d := s.Days[i]; d.CasesResolved != resolved || d.Backlog != 0 {
			t.Fatalf("%d: %+v", i, d)
		}
	}
	if len(s.Cases) != 1 || *s.Cases[0].MedianSecondsToDecision != 600 || *s.Cases[0].MaxSecondsToDecision != 600 {
		t.Fatalf("%+v", s.Cases)
	}
}

func samePtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func TestARevertedDecisionIsNoOutcomeOfModeration(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	c := f.statsCase(t, wire.ModerationTargetTypeSubjectResource, wire.ModerationCaseReasonSubmission,
		"2032-03-02T10:00:00Z", wire.ModerationCaseStatusResolved, "2032-03-02T10:20:00Z")
	undone := f.statsDecision(t, c, wire.ModerationActionReject, "2032-03-02T10:05:00Z", &moderator)
	f.exec(t, `INSERT INTO moderation_decision_reverts (decision_id, reverted_by, reverted_at) VALUES ($1, $2, $3)`,
		undone, moderator, at(t, "2032-03-02T10:08:00Z"))
	f.statsDecision(t, c, wire.ModerationActionApprove, "2032-03-02T10:20:00Z", &moderator)
	s := f.stats(t, period(t, "2032-03-01", "2032-03-05"))
	want := []ports.ModerationDecisionCount{{TargetType: wire.ModerationTargetTypeSubjectResource,
		Action: wire.ModerationActionApprove, Actor: wire.ModerationActorModerator, Count: 1}}
	if !slices.Equal(s.Decisions, want) {
		t.Fatalf("%+v", s.Decisions)
	}
}

func TestReportsCountByMoscowDayReasonAndDismissalAndTheirReportersUseTheFeature(t *testing.T) {
	f := setup(t)
	first, second, third := f.user(t), f.user(t), f.user(t)
	links, reviews := wire.ModerationTargetTypeSubjectResource, wire.ModerationTargetTypeTeacherReview
	link := uuid.New()
	f.statsReport(t, links, link, first, wire.ReportReasonBroken, "2032-03-01T10:00:00Z", true)
	f.statsReport(t, links, link, second, wire.ReportReasonBroken, "2032-03-01T12:00:00Z", false)
	f.statsReport(t, reviews, uuid.New(), first, wire.ReportReasonOffensive, "2032-03-04T21:00:00Z", false)
	f.statsReport(t, links, uuid.New(), third, wire.ReportReasonSpam, "2032-02-29T20:59:59Z", false)
	f.statsReport(t, links, uuid.New(), third, wire.ReportReasonSpam, "2032-03-05T21:00:00Z", false)
	p := period(t, "2032-03-01", "2032-03-05")
	s := f.stats(t, p)
	var reports []int64
	for _, d := range s.Days {
		reports = append(reports, d.Reports)
	}
	if !slices.Equal(reports, []int64{2, 0, 0, 0, 1}) {
		t.Fatalf("%v", reports)
	}
	want := []ports.ModerationReportStats{
		{TargetType: links, Reason: wire.ReportReasonBroken, Total: 2, Dismissed: 1},
		{TargetType: reviews, Reason: wire.ReportReasonOffensive, Total: 1},
	}
	if !slices.Equal(s.Reports, want) {
		t.Fatalf("%+v", s.Reports)
	}
	u := f.m.Usage()
	usage, err := u.Usage(context.Background(), p)
	if err != nil || *usage.Events != 3 || len(usage.Users) != 2 {
		t.Fatalf("%+v %v", usage, err)
	}
	if _, ok := usage.Users[first]; !ok || u.Feature() != "REPORTS" || !u.OwnAction() {
		t.Fatalf("%+v", usage)
	}
}

func TestCountCasesByStatus(t *testing.T) {
	f := setup(t)
	f.statsCase(t, wire.ModerationTargetTypeSubjectResource, wire.ModerationCaseReasonReports, "2032-02-20T10:00:00Z",
		wire.ModerationCaseStatusOpen, "")
	n, err := f.m.Reads().CountCasesByStatus(context.Background(), wire.ModerationCaseStatusOpen)
	if err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
}
