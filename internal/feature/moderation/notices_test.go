package moderation

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Kotlin ModerationNoticeServiceTest and ModerationNoticeTest.

func (f *fixture) recent(t *testing.T, user uuid.UUID) []wire.ModerationNotice {
	t.Helper()
	out, err := f.s.recentNotices(context.Background(), user)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) claim(t *testing.T) (int, []dueNotice) {
	t.Helper()
	now := f.clock.Now()
	n, pushes, err := f.s.claimDue(context.Background(), now, now.Add(-pushLifetime))
	if err != nil {
		t.Fatal(err)
	}
	return n, pushes
}

func TestARejectedLinkIsToldWithItsNoteOnceTheRevertWindowHasPassed(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	author := f.user(t)
	id, caseID := f.submit(t, f.links, author)
	decision := f.decideWith(t, moderator, caseID, wire.ModerationDecisionRequest{Action: wire.ModerationActionReject,
		Note: ptr("  Не по предмету ")}).Decisions[0]
	rows := f.notices(t)
	if len(rows) != 1 || rows[0].RecipientID != author || !rows[0].DueAt.Equal(start.Add(window+noticeGrace)) {
		t.Fatalf("%+v", rows)
	}
	if len(f.recent(t, author)) != 0 {
		t.Fatal("listed before the revert window has passed")
	}
	if _, pushes := f.claim(t); len(pushes) != 0 {
		t.Fatal("pushed early")
	}

	f.clock.Set(rows[0].DueAt)
	listed := f.recent(t, author)
	if len(listed) != 1 {
		t.Fatalf("%+v", listed)
	}
	n := listed[0]
	want := wire.ModerationNoticeLink{ID: id, SubjectID: 42, SubjectName: "Предмет", PeriodKey: "2026-1",
		Title: ptr("Материалы"), Host: "example.org"}
	if n.ID != decision.ID || n.Outcome != wire.ModerationOutcomeRejected || *n.Note != "Не по предмету" ||
		!n.DecidedAt.Equal(start) || n.Link == nil || n.Link.ID != want.ID || *n.Link.Title != *want.Title ||
		n.Link.Host != want.Host || n.Review != nil {
		t.Fatalf("%+v", n)
	}
	if len(f.recent(t, moderator)) != 0 {
		t.Fatal("another user's notice")
	}
	count, pushes := f.claim(t)
	if count != 1 || len(pushes) != 1 || pushes[0].recipientID != author || pushes[0].notice.ID != n.ID {
		t.Fatalf("%d %+v", count, pushes)
	}
	if sent := f.notices(t)[0].SentAt; sent == nil || !sent.Equal(f.clock.Now()) {
		t.Fatalf("%v", sent)
	}
	if _, pushes := f.claim(t); len(pushes) != 0 {
		t.Fatal("pushed twice")
	}
	if len(f.recent(t, author)) != 1 {
		t.Fatal("the bell lost a sent notice")
	}
}

func TestAnApprovedReviewNamesTheTeacherAndNeverCarriesTheApprovalNote(t *testing.T) {
	f := setup(t)
	f.names.names[142415] = "Преподаватель Тестовый"
	moderator := f.user(t, wire.UserRoleModerator)
	author := f.user(t)
	id, caseID := f.submit(t, f.review, author)
	f.decideWith(t, moderator, caseID, wire.ModerationDecisionRequest{Action: wire.ModerationActionApprove,
		Note: ptr("Проверено")})
	f.clock.Set(start.Add(time.Hour))
	listed := f.recent(t, author)
	if len(listed) != 1 || listed[0].Note != nil || listed[0].Link != nil || listed[0].Review == nil ||
		listed[0].Review.ID != id || *listed[0].Review.TeacherName != "Преподаватель Тестовый" ||
		listed[0].Review.TeacherISU != 142415 {
		t.Fatalf("%+v", listed)
	}
}

func TestARevertInsideTheWindowTakesTheNoticeBack(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	author := f.user(t)
	_, caseID := f.submit(t, f.links, author)
	d := f.decideWith(t, moderator, caseID, wire.ModerationDecisionRequest{Action: wire.ModerationActionReject,
		Note: ptr("Ошибка")}).Decisions[0]
	f.clock.Set(start.Add(window))
	if _, err := f.s.revert(context.Background(), moderator, caseID, d.ID); err != nil {
		t.Fatal(err)
	}
	f.clock.Set(start.Add(time.Hour))
	if len(f.notices(t)) != 0 || len(f.recent(t, author)) != 0 {
		t.Fatal("the notice stays")
	}
}

func TestHidingAndRestoringAreToldKeepingAReportAndDismissingAreNot(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	author := f.user(t)
	id, caseID := f.submit(t, f.links, author)
	f.decide(t, moderator, caseID, wire.ModerationActionApprove)
	reportCase := func() uuid.UUID {
		f.later()
		for range 3 {
			f.report(t, f.user(t), f.links, id, wire.ReportReasonBroken)
		}
		return f.openCaseOf(t, f.links.typ, id).ID
	}
	reported := reportCase()
	hide := f.decideWith(t, moderator, reported, wire.ModerationDecisionRequest{Action: wire.ModerationActionHide,
		Note: ptr("Внутренняя заметка")})
	f.later()
	restore := f.decide(t, moderator, reported, wire.ModerationActionRestore)
	kept := f.decide(t, moderator, reportCase(), wire.ModerationActionApprove)
	dismissed := f.decide(t, moderator, reportCase(), wire.ModerationActionDismiss)
	outcomes := map[uuid.UUID]noticeRow{}
	for _, n := range f.notices(t) {
		outcomes[n.DecisionID] = n
	}
	if n := outcomes[hide.Decisions[0].ID]; n.Outcome != wire.ModerationOutcomeHidden || n.Note != nil {
		t.Fatalf("%+v", n)
	}
	if n := outcomes[restore.Decisions[1].ID]; n.Outcome != wire.ModerationOutcomeRestored {
		t.Fatalf("%+v", n)
	}
	if _, ok := outcomes[kept.Decisions[0].ID]; ok {
		t.Fatal("a kept report is told")
	}
	if _, ok := outcomes[dismissed.Decisions[0].ID]; ok {
		t.Fatal("a dismissal is told")
	}
}

func TestAStaleNoticeIsMarkedWithoutAPushAndADeletedTargetIsLeftOut(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	author := f.user(t)
	stale, staleCase := f.submit(t, f.links, author)
	gone, goneCase := f.submit(t, f.links, author)
	f.decide(t, moderator, staleCase, wire.ModerationActionReject)
	f.decide(t, moderator, goneCase, wire.ModerationActionReject)
	f.links.delete(t, gone)
	f.clock.Set(start.Add(4 * day))
	count, pushes := f.claim(t)
	if count != 2 || len(pushes) != 0 {
		t.Fatalf("%d %+v", count, pushes)
	}
	listed := f.recent(t, author)
	if len(listed) != 1 || listed[0].Link.ID != stale {
		t.Fatalf("%+v", listed)
	}
	if n, err := f.s.store.purgeNotices(context.Background(), f.clock.Now()); err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
}

func TestATickPushesEveryDueNoticeAndPurgesOldRows(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	moderator := f.user(t, wire.UserRoleModerator)
	author := f.user(t)
	// More than a batch, so the tick claims twice.
	for range noticeBatch + 1 {
		_, caseID := f.submit(t, f.links, author)
		f.decide(t, moderator, caseID, wire.ModerationActionApprove)
	}
	_, oldCase := f.submit(t, f.links, author)
	oldDecision := f.decide(t, moderator, oldCase, wire.ModerationActionReject).Decisions[0].ID
	f.exec(t, `UPDATE moderation_notices SET due_at = $2, sent_at = $2 WHERE decision_id = $1`, oldDecision,
		start.Add(-31*day))
	f.push.Err = errors.New("FCM is down")
	f.clock.Set(start.Add(time.Hour))
	if err := f.s.noticeJob().Run(ctx); err != nil {
		t.Fatal(err)
	}
	sent := f.push.all()
	if len(sent) != noticeBatch+1 {
		t.Fatalf("%d pushes", len(sent))
	}
	p := sent[0]
	if p.userID != author || p.typ != wire.ModerationNoticeType || p.alert.TitleLocKey != "notification_moderation_link_approved" ||
		!p.expiresAt.Equal(start.Add(window+noticeGrace+pushLifetime)) {
		t.Fatalf("%+v", p)
	}
	if n := f.count(t, `SELECT count(*) FROM moderation_notices WHERE sent_at IS NULL`); n != 0 {
		t.Fatal(n)
	}
	if n := f.count(t, `SELECT count(*) FROM moderation_notices WHERE decision_id = $1`, oldDecision); n != 0 {
		t.Fatal("not purged")
	}
	job := f.s.noticeJob()
	if job.Name != "moderation.notices" || job.Every != time.Minute || job.InitialDelay != time.Minute || job.Cron != "" {
		t.Fatalf("%+v", job)
	}
}

type lostLease struct{ held bool }

func (l *lostLease) Held() bool                  { return l.held }
func (l *lostLease) Fence(context.Context) error { return errors.New("fenced") }

func TestATickWithoutTheLeaseDoesNothing(t *testing.T) {
	f := setup(t)
	moderator := f.user(t, wire.UserRoleModerator)
	_, caseID := f.submit(t, f.links, f.user(t))
	f.decide(t, moderator, caseID, wire.ModerationActionReject)
	f.clock.Set(start.Add(time.Hour))
	f.s.lease = &lostLease{}
	if err := f.s.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Held, but fenced out by a newer term: the claim rolls back.
	f.s.lease = &lostLease{held: true}
	if err := f.s.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.push.all()) != 0 || f.count(t, `SELECT count(*) FROM moderation_notices WHERE sent_at IS NULL`) != 1 {
		t.Fatal("acted without the lease")
	}
}

func TestTheAlertNamesTheKindAndOutcomeInItsTitleAndTheSubjectInItsBody(t *testing.T) {
	link := &wire.ModerationNoticeLink{ID: uuid.New(), SubjectID: 42, SubjectName: "Математический анализ",
		PeriodKey: "2026-1", Title: ptr("Ведомость"), Host: "docs.google.com"}
	review := &wire.ModerationNoticeReview{ID: uuid.New(), TeacherISU: 142415, SubjectTitle: ptr("Физика")}
	notice := func(outcome wire.ModerationOutcome, note *string, l *wire.ModerationNoticeLink,
		r *wire.ModerationNoticeReview) wire.ModerationNotice {
		return wire.ModerationNotice{ID: uuid.New(), Outcome: outcome, Note: note, Link: l, Review: r}
	}
	check := func(n wire.ModerationNotice, title, key string, args ...string) {
		t.Helper()
		a := noticeAlert(n)
		if a.TitleLocKey != title || a.LocKey != key || !slices.Equal(a.LocArgs, args) || a.LocArgs == nil {
			t.Fatalf("%+v", a)
		}
	}
	rejected := notice(wire.ModerationOutcomeRejected, ptr("Не по предмету"), link, nil)
	check(rejected, "notification_moderation_link_rejected", "notification_moderation_link_body_note",
		"Ведомость", "Математический анализ", "Не по предмету")
	if a := noticeAlert(rejected); a.CollapseID != "moderation-"+rejected.ID.String() || a.ThreadID != "moderation" ||
		a.InterruptionLevel != wire.PushAlertInterruptionLevelActive {
		t.Fatalf("%+v", a)
	}
	untitled := *link
	untitled.Title = ptr(" ")
	check(notice(wire.ModerationOutcomeApproved, nil, &untitled, nil), "notification_moderation_link_approved",
		"notification_moderation_link_body", "docs.google.com", "Математический анализ")
	named := *review
	named.TeacherName = ptr("Преподаватель")
	check(notice(wire.ModerationOutcomeHidden, nil, nil, &named), "notification_moderation_review_hidden",
		"notification_moderation_review_body", "Преподаватель")
	check(notice(wire.ModerationOutcomeRejected, ptr("Оскорбления"), nil, review), "notification_moderation_review_rejected",
		"notification_moderation_review_body_note", "Физика", "Оскорбления")
	nameless := *review
	nameless.SubjectTitle = nil
	check(notice(wire.ModerationOutcomeRejected, ptr("Оскорбления"), nil, &nameless), "notification_moderation_review_rejected",
		"notification_moderation_review_note", "Оскорбления")
	check(notice(wire.ModerationOutcomeApproved, nil, nil, &nameless), "notification_moderation_review_approved",
		"notification_moderation_review_unnamed")
	check(notice(wire.ModerationOutcomeRestored, nil, nil, review), "notification_moderation_review_restored",
		"notification_moderation_review_body", "Физика")
	// A note of another outcome is never in the alert.
	check(notice(wire.ModerationOutcomeHidden, ptr("Внутренняя"), link, nil), "notification_moderation_link_hidden",
		"notification_moderation_link_body", "Ведомость", "Математический анализ")
}

// The pushed notice is the frozen payload: the view of a notice row written as the FCM mapper writes it.
func TestTheNoticePayloadMatchesTheContract(t *testing.T) {
	want := contract.RoundTripFCM[wire.ModerationNotice](t, "fcm/MODERATION_NOTICE_PAYLOAD.json")
	fixture, err := jsonx.MarshalOmitNull(want)
	if err != nil {
		t.Fatal(err)
	}
	f := setup(t)
	linkID := want.Link.ID
	f.links.subjects = map[uuid.UUID]ports.NoticeSubject{linkID: {Link: &ports.NoticeSubjectLink{ID: linkID,
		SubjectID: want.Link.SubjectID, SubjectName: want.Link.SubjectName, PeriodKey: want.Link.PeriodKey,
		Title: want.Link.Title, Host: want.Link.Host}}}
	views, err := f.s.noticeViews(context.Background(), []noticeRow{{DecisionID: want.ID, TargetType: f.links.typ,
		TargetID: linkID, Outcome: want.Outcome, Note: want.Note, DecidedAt: want.DecidedAt.Time}})
	if err != nil || len(views) != 1 {
		t.Fatalf("%+v %v", views, err)
	}
	got, err := jsonx.MarshalOmitNull(views[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := contract.Equal(fixture, got); err != nil {
		t.Fatal(err)
	}
}
