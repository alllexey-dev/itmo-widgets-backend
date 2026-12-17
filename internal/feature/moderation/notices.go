package moderation

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The author's moderation notices (docs/contracts/notifications.md#moderation-notices; Kotlin
// ModerationNoticeService and ModerationNoticeStore): the bell's list, and a push for each notice once it is due,
// from a minute tick. Teachers are named outside the read transactions and FCM is called outside any; logs carry
// counts and error classes only.

const (
	noticeTick = time.Minute
	// noticeBatch is how many due notices one transaction claims.
	noticeBatch = 100
	// noticeListLimit is the length of the bell's list.
	noticeListLimit = 50
	// noticeRetention is how long the bell lists a notice; older rows are deleted.
	noticeRetention = 30 * day
	// pushLifetime: a notice older than this is no longer news for a push; the bell still lists it.
	pushLifetime = 3 * day
)

// recentNotices are the user's notices due in the last noticeRetention, newest first.
func (s *service) recentNotices(ctx context.Context, userID uuid.UUID) ([]wire.ModerationNotice, error) {
	now := s.clock.Now()
	var out []wire.ModerationNotice
	err := s.db.InNewReadTx(ctx, func(ctx context.Context) error {
		rows, err := s.store.recentNotices(ctx, userID, now.Add(-noticeRetention), now, noticeListLimit)
		if err != nil {
			return err
		}
		out, err = s.noticeViews(ctx, rows)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.namedNotices(ctx, out)
}

// noticeViews are rows as the author sees them; a row whose target was deleted is left out. The teacher stays
// unnamed: the caller names it after the transaction.
func (s *service) noticeViews(ctx context.Context, rows []noticeRow) ([]wire.ModerationNotice, error) {
	byType := map[wire.ModerationTargetType][]uuid.UUID{}
	for _, r := range rows {
		byType[r.TargetType] = append(byType[r.TargetType], r.TargetID)
	}
	subjects := map[uuid.UUID]ports.NoticeSubject{}
	for _, t := range targetTypes {
		ids := byType[t]
		if len(ids) == 0 {
			continue
		}
		target, err := s.targets.forType(t)
		if err != nil {
			return nil, err
		}
		found, err := target.NoticeSubjects(ctx, ids)
		if err != nil {
			return nil, err
		}
		for id, subject := range found {
			subjects[id] = subject
		}
	}
	out := []wire.ModerationNotice{}
	for _, r := range rows {
		subject, ok := subjects[r.TargetID]
		if !ok {
			continue
		}
		n := wire.ModerationNotice{ID: r.DecisionID, Outcome: r.Outcome, Note: r.Note, DecidedAt: instant(r.DecidedAt)}
		if l := subject.Link; l != nil {
			n.Link = &wire.ModerationNoticeLink{ID: l.ID, SubjectID: l.SubjectID, SubjectName: l.SubjectName,
				PeriodKey: l.PeriodKey, Title: l.Title, Host: l.Host}
		}
		if rv := subject.Review; rv != nil {
			n.Review = &wire.ModerationNoticeReview{ID: rv.ID, TeacherISU: rv.TeacherISU, SubjectTitle: rv.SubjectTitle}
		}
		out = append(out, n)
	}
	return out, nil
}

// namedNotices names the teachers of review notices; a name that cannot be found stays null.
func (s *service) namedNotices(ctx context.Context, notices []wire.ModerationNotice) ([]wire.ModerationNotice, error) {
	var isus []int
	seen := map[int]bool{}
	for _, n := range notices {
		if n.Review != nil && !seen[n.Review.TeacherISU] {
			seen[n.Review.TeacherISU] = true
			isus = append(isus, n.Review.TeacherISU)
		}
	}
	if len(isus) == 0 {
		return notices, nil
	}
	names, err := s.teacherNamesOf(ctx, isus)
	if err != nil {
		return nil, err
	}
	for i, n := range notices {
		if n.Review == nil {
			continue
		}
		review := *n.Review
		if name, ok := names[review.TeacherISU]; ok {
			review.TeacherName = &name
		}
		notices[i].Review = &review
	}
	return notices, nil
}

// teacherNamesOf are the names of the teachers among isus that are known; none without a TeacherNames port.
func (s *service) teacherNamesOf(ctx context.Context, isus []int) (map[int]string, error) {
	if s.teacherNames == nil || len(isus) == 0 {
		return map[int]string{}, nil
	}
	return s.teacherNames.Of(ctx, isus)
}

// dueNotice is a notice due for a push.
type dueNotice struct {
	recipientID uuid.UUID
	dueAt       time.Time
	notice      wire.ModerationNotice
}

// claimDue marks at most noticeBatch due notices sent and returns how many it claimed and those to push: the ones
// whose target still exists and that were not due before staleBefore (those are marked and skipped). A crash after
// the commit loses the pushes, like any push of Backend; the bell still lists the notices.
func (s *service) claimDue(ctx context.Context, now, staleBefore time.Time) (int, []dueNotice, error) {
	var claimed int
	var pushes []dueNotice
	err := s.db.InNewTx(ctx, func(ctx context.Context) error {
		if s.lease != nil {
			if err := s.lease.Fence(ctx); err != nil {
				return err
			}
		}
		due, err := s.store.lockDueNotices(ctx, now, noticeBatch)
		if err != nil {
			return err
		}
		claimed = len(due)
		if claimed == 0 {
			return nil
		}
		ids := make([]uuid.UUID, len(due))
		var fresh []noticeRow
		for i, r := range due {
			ids[i] = r.DecisionID
			if !r.DueAt.Before(staleBefore) {
				fresh = append(fresh, r)
			}
		}
		if err := s.store.markNoticesSent(ctx, ids, now); err != nil {
			return err
		}
		views, err := s.noticeViews(ctx, fresh)
		if err != nil {
			return err
		}
		byID := make(map[uuid.UUID]wire.ModerationNotice, len(views))
		for _, v := range views {
			byID[v.ID] = v
		}
		for _, r := range fresh {
			if v, ok := byID[r.DecisionID]; ok {
				pushes = append(pushes, dueNotice{recipientID: r.RecipientID, dueAt: r.DueAt, notice: v})
			}
		}
		return nil
	})
	return claimed, pushes, err
}

func (s *service) noticeJob() sched.Job {
	return sched.Job{Name: "moderation.notices", Every: noticeTick, InitialDelay: noticeTick, Run: s.tick}
}

// tick claims the due notices batch by batch and pushes them, then deletes the notices past retention. A failure is
// logged and waits for the next tick, as the Kotlin job swallowed it.
func (s *service) tick(ctx context.Context) error {
	if err := s.pushDue(ctx); err != nil {
		s.log.Error("moderation notices tick failed", "cause", apierr.Describe(err))
	}
	return nil
}

func (s *service) pushDue(ctx context.Context) error {
	for {
		if s.lease != nil && !s.lease.Held() {
			return nil
		}
		now := s.clock.Now()
		claimed, pushes, err := s.claimDue(ctx, now, now.Add(-pushLifetime))
		if err != nil {
			return err
		}
		notices := make([]wire.ModerationNotice, len(pushes))
		for i, p := range pushes {
			notices[i] = p.notice
		}
		if notices, err = s.namedNotices(ctx, notices); err != nil {
			return err
		}
		for i, p := range pushes {
			if s.lease != nil && !s.lease.Held() {
				return nil
			}
			s.pushNotice(ctx, p.recipientID, notices[i], p.dueAt.Add(pushLifetime))
		}
		if claimed < noticeBatch {
			break
		}
	}
	return s.db.InNewTx(ctx, func(ctx context.Context) error {
		if s.lease != nil {
			if err := s.lease.Fence(ctx); err != nil {
				return err
			}
		}
		_, err := s.store.purgeNotices(ctx, s.clock.Now().Add(-noticeRetention))
		return err
	})
}

// pushNotice sends one notice; a failure is logged and the next notice goes on.
func (s *service) pushNotice(ctx context.Context, recipientID uuid.UUID, n wire.ModerationNotice, expiresAt time.Time) {
	if s.push == nil {
		return
	}
	if err := s.push.SendTyped(ctx, recipientID, wire.ModerationNoticeType, n, expiresAt, noticeAlert(n)); err != nil {
		s.log.Warn("moderation notice push failed", "cause", apierr.Describe(err))
	}
}

// noticeAlert is the iOS alert of a notice; Android ignores it and renders from `data`. The title names the kind and
// the outcome; the body names the link (its title, else its host, and the subject) or the review (the teacher, else
// its subject, else a generic line), and a rejection adds the moderator's note.
func noticeAlert(n wire.ModerationNotice) wire.PushAlert {
	var note *string
	if n.Outcome == wire.ModerationOutcomeRejected {
		note = n.Note
	}
	var locKey string
	var args []string
	if l := n.Link; l != nil {
		title := l.Host
		if l.Title != nil && strings.TrimSpace(*l.Title) != "" {
			title = strings.TrimSpace(*l.Title)
		}
		if note != nil {
			locKey, args = wire.PushLocKeysModerationLinkBodyNote, []string{title, l.SubjectName, *note}
		} else {
			locKey, args = wire.PushLocKeysModerationLinkBody, []string{title, l.SubjectName}
		}
	} else {
		name := ""
		if r := n.Review; r != nil {
			// The teacher's name, else the subject: a blank name hides the subject, as in Kotlin.
			switch {
			case r.TeacherName != nil:
				name = strings.TrimSpace(*r.TeacherName)
			case r.SubjectTitle != nil:
				name = strings.TrimSpace(*r.SubjectTitle)
			}
		}
		switch {
		case name != "" && note != nil:
			locKey, args = wire.PushLocKeysModerationReviewBodyNote, []string{name, *note}
		case name != "":
			locKey, args = wire.PushLocKeysModerationReviewBody, []string{name}
		case note != nil:
			locKey, args = wire.PushLocKeysModerationReviewNote, []string{*note}
		default:
			locKey, args = wire.PushLocKeysModerationReviewUnnamed, []string{}
		}
	}
	return wire.PushAlert{
		TitleLocKey:       wire.PushLocKeysModerationTitle(n.Link == nil, string(n.Outcome)),
		LocKey:            locKey,
		LocArgs:           args,
		CollapseID:        "moderation-" + n.ID.String(),
		ThreadID:          "moderation",
		InterruptionLevel: wire.PushAlertInterruptionLevelActive,
	}
}
