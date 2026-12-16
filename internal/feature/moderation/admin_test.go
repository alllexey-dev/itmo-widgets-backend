package moderation

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Kotlin AdminModerationServiceTest, the moderator part, with the fake targets.

func caseIDs(items []wire.AdminCaseItem) []uuid.UUID {
	var out []uuid.UUID
	for _, i := range items {
		out = append(out, i.ID)
	}
	return out
}

func TestTheQueuePagesOpenCasesOldestFirstWithTargetAuthorAndActiveReports(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	admin := f.adminPort()
	moderator := f.user(t, wire.UserRoleModerator)
	submissionAuthor := f.userWithISU(t, 975001)
	f.exec(t, `UPDATE users SET name = 'Автор Заявки' WHERE id = $1`, submissionAuthor)
	f.users.groups[submissionAuthor] = []ports.UserGroupRow{
		{UserID: submissionAuthor, Name: "M3100", Course: 1, FacultyShortName: "ФИТиП"},
		{UserID: submissionAuthor, Name: "M3200", Course: 2, FacultyShortName: "ФИТиП"},
		{UserID: submissionAuthor, Name: "A3200", Course: 2, FacultyShortName: "ФИТиП"},
	}
	_, submission := f.submit(t, f.links, submissionAuthor)
	f.later()
	reported := f.links.add(t, f.user(t), ports.TargetRevisionApproved)
	reportedCase, _ := f.s.openCase(ctx, f.links.typ, reported, wire.ModerationCaseReasonReports)
	for i := range 3 {
		f.report(t, f.user(t), f.links, reported, wire.ReportReasonBroken)
		if i == 0 {
			f.exec(t, `UPDATE moderation_reports SET dismissed_at = $1`, start)
		}
	}
	gone := f.statsCase(t, f.links.typ, wire.ModerationCaseReasonVotes, "2026-09-24T09:30:00Z",
		wire.ModerationCaseStatusResolved, "2026-09-24T12:00:00Z")

	open, err := admin.Cases(ctx, moderator, wire.ModerationCaseStatusOpen, nil, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(caseIDs(open.Items), []uuid.UUID{submission, reportedCase}) || open.Total != 2 {
		t.Fatalf("%+v", open)
	}
	first := open.Items[0]
	if first.Author == nil || first.Author.Name != "Автор Заявки" || first.Author.ISU != 975001 || first.ReportCount != 0 ||
		first.Link.SubjectName != "Предмет" || first.Revision == nil {
		t.Fatalf("%+v", first)
	}
	var groups []string
	for _, g := range first.Author.Groups {
		groups = append(groups, g.Name)
	}
	if !slices.Equal(groups, []string{"A3200", "M3200", "M3100"}) {
		t.Fatalf("%v", groups)
	}
	if open.Items[1].ReportCount != 2 || open.Items[1].Reason != wire.ModerationCaseReasonReports {
		t.Fatalf("%+v", open.Items[1])
	}
	reports := wire.ModerationCaseReasonReports
	if p, _ := admin.Cases(ctx, moderator, wire.ModerationCaseStatusOpen, &reports, 0, 20); !slices.Equal(caseIDs(p.Items),
		[]uuid.UUID{reportedCase}) {
		t.Fatalf("%+v", p)
	}
	if p, _ := admin.Cases(ctx, moderator, wire.ModerationCaseStatusOpen, nil, 1, 1); !slices.Equal(caseIDs(p.Items),
		[]uuid.UUID{reportedCase}) || p.Total != 2 || p.Page != 1 || p.Size != 1 {
		t.Fatalf("%+v", p)
	}
	votes := wire.ModerationCaseReasonVotes
	closed, _ := admin.Cases(ctx, moderator, wire.ModerationCaseStatusResolved, &votes, 0, 20)
	if len(closed.Items) != 1 || closed.Items[0].ID != gone || closed.Items[0].Revision != nil ||
		closed.Items[0].Author != nil || closed.Items[0].Outcome != nil {
		t.Fatalf("%+v", closed)
	}
	_, err = admin.Cases(ctx, f.user(t), wire.ModerationCaseStatusOpen, nil, 0, 20)
	wantError(t, err, apierr.PermissionDenied, "Moderator role required")
	for _, bad := range [][2]int{{-1, 20}, {0, 0}, {0, 101}} {
		_, err = admin.Cases(ctx, moderator, wire.ModerationCaseStatusOpen, nil, bad[0], bad[1])
		wantError(t, err, apierr.InvalidRequestData, "Invalid page")
	}
}

func TestAResolvedCaseShowsItsLatestStandingResolvingDecision(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	moderator := f.user(t, wire.UserRoleModerator)
	admin := f.user(t, wire.UserRoleAdmin)
	f.exec(t, `UPDATE users SET name = 'Админ' WHERE id = $1`, admin)
	resolved := wire.ModerationCaseStatusResolved
	hidden := f.statsCase(t, f.links.typ, wire.ModerationCaseReasonReports, "2026-09-24T09:00:00Z", resolved, "2026-09-24T11:00:00Z")
	f.statsDecisionNote(t, hidden, wire.ModerationActionHide, "2026-09-24T10:00:00Z", &moderator, "Спам")
	restore := f.statsDecisionNote(t, hidden, wire.ModerationActionRestore, "2026-09-24T10:10:00Z", &admin, "Ошибка")
	f.statsDecision(t, hidden, wire.ModerationActionRestrictUser, "2026-09-24T10:20:00Z", &moderator)
	byPolicy := f.statsCase(t, f.links.typ, wire.ModerationCaseReasonSubmission, "2026-09-24T09:00:00Z", resolved, "2026-09-24T10:30:00Z")
	f.statsDecision(t, byPolicy, wire.ModerationActionApprove, "2026-09-24T10:30:00Z", nil)
	approved := f.statsCase(t, f.links.typ, wire.ModerationCaseReasonSubmission, "2026-09-24T09:00:00Z", resolved, "2026-09-24T10:40:00Z")
	approval := f.statsDecision(t, approved, wire.ModerationActionApprove, "2026-09-24T10:40:00Z", &moderator)
	f.exec(t, `INSERT INTO moderation_decision_reverts (decision_id, reverted_by, reverted_at) VALUES ($1, $2, $3)`,
		approval, moderator, at(t, "2026-09-24T10:45:00Z"))

	page, err := f.adminPort().Cases(ctx, moderator, resolved, nil, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	// Most recently resolved first.
	if !slices.Equal(caseIDs(page.Items), []uuid.UUID{hidden, approved, byPolicy}) {
		t.Fatalf("%v", caseIDs(page.Items))
	}
	o := page.Items[0].Outcome
	if o == nil || o.Action != wire.ModerationActionRestore || o.Actor != wire.ModerationActorModerator ||
		*o.ModeratorName != "Админ" || *o.Note != "Ошибка" || !o.DecidedAt.Equal(at(t, "2026-09-24T10:10:00Z")) {
		t.Fatalf("%+v", o)
	}
	if page.Items[1].Outcome != nil {
		t.Fatalf("a reverted approval is an outcome: %+v", page.Items[1].Outcome)
	}
	if p := page.Items[2].Outcome; p == nil || p.Actor != wire.ModerationActorPolicy || p.ModeratorISU != nil {
		t.Fatalf("%+v", p)
	}
	// The revert of the RESTORE leaves the HIDE as the outcome.
	f.exec(t, `INSERT INTO moderation_decision_reverts (decision_id, reverted_by, reverted_at) VALUES ($1, $2, $3)`,
		restore, admin, at(t, "2026-09-24T10:15:00Z"))
	page, _ = f.adminPort().Cases(ctx, moderator, resolved, nil, 0, 20)
	if o := page.Items[0].Outcome; o.Action != wire.ModerationActionHide || *o.Note != "Спам" {
		t.Fatalf("%+v", o)
	}
}

func (f *fixture) statsDecisionNote(t *testing.T, caseID uuid.UUID, action wire.ModerationAction, created string,
	moderator *uuid.UUID, note string) uuid.UUID {
	t.Helper()
	id := f.statsDecision(t, caseID, action, created, moderator)
	f.exec(t, `UPDATE moderation_decisions SET note = $2 WHERE id = $1`, id, note)
	return id
}

func (f *fixture) adminPort() ports.ModerationAdmin { return f.m.Admin() }

func TestACaseWithdrawnByAnAuthorWideHidingNamesTheCaseThatWithdrewIt(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	moderator := f.user(t, wire.UserRoleModerator)
	author := f.user(t)
	_, initiating := f.submit(t, f.review, author)
	_, swept := f.submit(t, f.review, author)
	edited, replaced := f.submit(t, f.review, author)
	if err := f.s.withdraw(ctx, f.review.typ, edited, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.adminPort().Decide(ctx, moderator, initiating,
		wire.ModerationDecisionRequest{Action: wire.ModerationActionHideAllByUser}); err != nil {
		t.Fatal(err)
	}
	page, _ := f.adminPort().Cases(ctx, moderator, wire.ModerationCaseStatusWithdrawn, nil, 0, 20)
	by := map[uuid.UUID]*uuid.UUID{}
	for _, i := range page.Items {
		by[i.ID] = i.WithdrawnByCaseID
		if i.Outcome != nil {
			t.Fatal("a withdrawn case has an outcome")
		}
	}
	if by[swept] == nil || *by[swept] != initiating || by[replaced] != nil || len(by) != 2 {
		t.Fatalf("%v", by)
	}
}

func TestTheQueueAndTheCaseNameTheTeacherAfterTheTransaction(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.names.names[142415] = "Преподаватель Тестовый"
	moderator := f.user(t, wire.UserRoleModerator)
	_, caseID := f.submit(t, f.review, f.user(t))
	page, err := f.adminPort().Cases(ctx, moderator, wire.ModerationCaseStatusOpen, nil, 0, 20)
	if err != nil || *page.Items[0].Review.TeacherName != "Преподаватель Тестовый" {
		t.Fatalf("%+v %v", page, err)
	}
	c, err := f.adminPort().Case(ctx, moderator, caseID)
	if err != nil || *c.Target.Target.(wire.TeacherReviewTarget).Review.TeacherName != "Преподаватель Тестовый" {
		t.Fatalf("%+v %v", c, err)
	}
	c, err = f.adminPort().Decide(ctx, moderator, caseID, wire.ModerationDecisionRequest{Action: wire.ModerationActionApprove})
	if err != nil || *c.Target.Target.(wire.TeacherReviewTarget).Review.TeacherName != "Преподаватель Тестовый" {
		t.Fatalf("%+v %v", c, err)
	}
	f.later()
	c, err = f.adminPort().Revert(ctx, moderator, caseID, c.Decisions[0].ID)
	if err != nil || *c.Target.Target.(wire.TeacherReviewTarget).Review.TeacherName != "Преподаватель Тестовый" {
		t.Fatalf("%+v %v", c, err)
	}
	// A teacher nobody knows stays unnamed.
	delete(f.names.names, 142415)
	c, _ = f.adminPort().Case(ctx, moderator, caseID)
	if c.Target.Target.(wire.TeacherReviewTarget).Review.TeacherName != nil {
		t.Fatal("named")
	}
}

func TestRestrictionsFilterByISUAndActivityAndModeratorsRevokeThem(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	admin := f.adminPort()
	moderator := f.user(t, wire.UserRoleModerator)
	author := f.userWithISU(t, 975001)
	f.exec(t, `UPDATE users SET name = 'Нарушитель' WHERE id = $1`, author)
	other := f.userWithISU(t, 975002)
	now := f.clock.Now()
	active := f.restriction(t, author, wire.RestrictionCapabilityAll, now.Add(-100*time.Second), nil, nil)
	f.restriction(t, author, wire.RestrictionCapabilityVote, now.Add(-3*day), ptr(now.Add(-day)), nil)
	f.restriction(t, other, wire.RestrictionCapabilityReport, now.Add(-50*time.Second), nil, nil)
	isu := 975001
	onlyActive, err := admin.Restrictions(ctx, moderator, &isu, nil, true, 0, 20)
	if err != nil || len(onlyActive.Items) != 1 || onlyActive.Items[0].ID != active ||
		onlyActive.Items[0].User.Name != "Нарушитель" || onlyActive.Items[0].ExpiresAt != nil || !onlyActive.Items[0].Active {
		t.Fatalf("%+v %v", onlyActive, err)
	}
	all, _ := admin.Restrictions(ctx, moderator, &isu, nil, false, 0, 20)
	if len(all.Items) != 2 || all.Items[0].Capability != wire.RestrictionCapabilityAll || all.Items[1].Active {
		t.Fatalf("%+v", all)
	}
	everybody, _ := admin.Restrictions(ctx, moderator, nil, nil, true, 0, 20)
	if everybody.Total != 2 {
		t.Fatalf("%+v", everybody)
	}
	f.later()
	if err := admin.RevokeRestriction(ctx, moderator, active); err != nil {
		t.Fatal(err)
	}
	all, _ = admin.Restrictions(ctx, moderator, &isu, nil, false, 0, 20)
	r := all.Items[0]
	if r.ID != active || r.Active || r.RevokedAt == nil || !r.RevokedAt.Equal(f.clock.Now()) || r.RevokedByISU == nil {
		t.Fatalf("%+v", r)
	}
	_, err = admin.Restrictions(ctx, f.user(t), nil, nil, true, 0, 20)
	wantError(t, err, apierr.PermissionDenied, "Moderator role required")
}

func TestRestrictionsSearchANamePartOrAnISUPrefixWithLiteralWildcards(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	moderator := f.user(t, wire.UserRoleModerator)
	admin := f.user(t, wire.UserRoleAdmin)
	f.exec(t, `UPDATE users SET name = 'Админ' WHERE id = $1`, admin)
	first, second, third := f.userWithISU(t, 975001), f.userWithISU(t, 975002), f.userWithISU(t, 975003)
	f.exec(t, `UPDATE users SET name = 'Иванова Анна' WHERE id = $1`, first)
	f.exec(t, `UPDATE users SET name = 'Петров_Пётр' WHERE id = $1`, second)
	f.exec(t, `UPDATE users SET name = 'Сидоров%' WHERE id = $1`, third)
	now := f.clock.Now()
	active := f.restriction(t, first, wire.RestrictionCapabilityAll, now.Add(-300*time.Second), nil, nil)
	expired := f.restriction(t, first, wire.RestrictionCapabilityAll, now.Add(-3*day), ptr(now.Add(-day)), nil)
	revoked := f.restriction(t, second, wire.RestrictionCapabilityAll, now.Add(-200*time.Second), nil, ptr(now.Add(-10*time.Second)))
	f.exec(t, `UPDATE user_restrictions SET revoked_by = $2 WHERE id = $1`, revoked, admin)
	wildcard := f.restriction(t, third, wire.RestrictionCapabilityAll, now.Add(-100*time.Second), nil, nil)
	ids := func(query string, activeOnly bool, isu *int) []uuid.UUID {
		t.Helper()
		page, err := f.adminPort().Restrictions(ctx, moderator, isu, &query, activeOnly, 0, 20)
		if err != nil {
			t.Fatal(err)
		}
		var out []uuid.UUID
		for _, i := range page.Items {
			out = append(out, i.ID)
		}
		return out
	}
	for _, c := range []struct {
		query      string
		activeOnly bool
		isu        *int
		want       []uuid.UUID
	}{
		{"  ИВАНОВА ", false, nil, []uuid.UUID{active, expired}},
		{"анна", true, nil, []uuid.UUID{active}},
		{"в_п", false, nil, []uuid.UUID{revoked}},
		{"_", false, nil, []uuid.UUID{revoked}},
		{"%", false, nil, []uuid.UUID{wildcard}},
		{"975001", false, nil, []uuid.UUID{active, expired}},
		{"97500", false, nil, []uuid.UUID{wildcard, revoked, active, expired}},
		{"97500", true, nil, []uuid.UUID{wildcard, active}},
		{"петров", false, ptr(975002), []uuid.UUID{revoked}},
		{"петров", false, ptr(975001), nil},
		{"Анна Иванова", false, nil, nil},
	} {
		if got := ids(c.query, c.activeOnly, c.isu); !slices.Equal(got, c.want) {
			t.Errorf("%q: %v, want %v", c.query, got, c.want)
		}
	}
	prefix := "97500"
	paged, _ := f.adminPort().Restrictions(ctx, moderator, nil, &prefix, false, 1, 2)
	if len(paged.Items) != 2 || paged.Items[0].ID != active || paged.Total != 4 {
		t.Fatalf("%+v", paged)
	}
	all, _ := f.adminPort().Restrictions(ctx, moderator, nil, &prefix, false, 0, 20)
	for _, r := range all.Items {
		if r.ID == revoked && (*r.RevokedByName != "Админ" || r.RevokedByISU == nil) {
			t.Fatalf("%+v", r)
		}
		if r.ID == active && r.RevokedByName != nil {
			t.Fatalf("%+v", r)
		}
	}
	long := strings.Repeat("9", 101)
	_, err := f.adminPort().Restrictions(ctx, moderator, nil, &long, true, 0, 20)
	wantError(t, err, apierr.InvalidRequestData, "Search query is too long")
}
