package queue

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Queue transitions of the job passes (Kotlin SportQueueTransitionService). Only ids cross scheduler boundaries;
// every write reloads state after the owner lock, each in its own transaction.

// debounce is the conservative interval for an unreported attempt or an agent.
const debounce = 15 * time.Minute

// intent is a committed reservation, not a promise that FCM has accepted or delivered it.
type intent struct {
	Kind     queueKind
	EntryID  int64
	UserID   uuid.UUID
	LessonID int64
	Attempt  int
	Payload  wire.FcmPayload
	// Deadline is the end of the entry's eligibility for this lesson; the push expires with it.
	Deadline time.Time
	// Lesson is the lesson of Payload, named in the iOS alert.
	Lesson   wire.SportLessonDto
	Executor executor
}

func (in *intent) key() attemptKey {
	return attemptKey{Kind: in.Kind, EntryID: in.EntryID, Attempt: in.Attempt}
}

// fenceFailed makes any failed fence end the pass, not only ErrNotLeader: an instance that cannot prove it holds the
// lease (a lost row or a failed read of it) must not act on the next candidate either.
func fenceFailed(err error) error { return fmt.Errorf("%w: %w", errLeaseLost, err) }

// lockCandidate takes the candidate owner's lock; false when the owner is gone.
func (s *service) lockCandidate(ctx context.Context, c candidate) (bool, error) {
	return s.locker.LockByID(ctx, c.UserID)
}

// prepareAuto reserves an attempt of an auto entry for lessonID, or returns nil when the candidate is obsolete. With
// bindUnresolved the entry must still be an unbound waiting forecast; otherwise it must already be bound to lessonID.
func (s *service) prepareAuto(ctx context.Context, c candidate, lessonID int64, bindUnresolved bool) (*intent, error) {
	var out *intent
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if ok, err := s.lockCandidate(ctx, c); err != nil || !ok {
			return err
		}
		e, err := s.st.findAuto(ctx, c.EntryID)
		if err != nil || e == nil {
			return err
		}
		if e.UserID != c.UserID || e.Cancelled || !notifiable(e.Status) {
			return nil
		}
		if bindUnresolved {
			if e.Status != wire.QueueEntryStatusWaiting || e.RealLessonID != nil {
				return nil
			}
		} else if e.RealLessonID == nil || *e.RealLessonID != lessonID {
			return nil
		}
		lesson, err := s.lessons.FindLesson(ctx, lessonID)
		if err != nil || lesson == nil {
			return err
		}
		if !e.Pred.matches(*lesson) {
			return nil
		}
		now := s.now()
		booked, err := s.lessons.IsBooked(ctx, c.UserID, lessonID)
		if err != nil {
			return err
		}
		if booked {
			e.RealLessonID = &lesson.ID
			e.Status = wire.QueueEntryStatusSatisfied
			e.SatisfiedAt = &now
			return s.st.updateAuto(ctx, e)
		}
		if !lesson.End.After(now) || !e.Pred.PredictedEnd.After(now) {
			e.RealLessonID = &lesson.ID
			expireEntry(&e.entryState, now)
			return s.st.updateAuto(ctx, e)
		}
		ex, exhausted, err := s.nextAttempt(ctx, kindAuto, c, lessonID, e.entryState, now)
		if err != nil {
			return err
		}
		if exhausted {
			if err := s.fence(ctx); err != nil {
				return fenceFailed(err)
			}
			e.Status = wire.QueueEntryStatusGaveUpNotifying
			return s.st.updateAuto(ctx, e)
		}
		if ex == "" {
			return nil
		}
		if err := s.fence(ctx); err != nil {
			return fenceFailed(err)
		}
		e.RealLessonID = &lesson.ID
		reserve(&e.entryState, now)
		if err := s.st.updateAuto(ctx, e); err != nil {
			return err
		}
		dto := lessonDTO(*lesson)
		in := &intent{
			Kind: kindAuto, EntryID: c.EntryID, UserID: c.UserID, LessonID: lessonID, Attempt: e.Attempts,
			Payload:  wire.SportAutoSignLessonsPayload{SportLessons: []wire.SportLessonDto{dto}},
			Deadline: lesson.End, Lesson: dto, Executor: ex,
		}
		if err := s.recordReservation(ctx, in, now); err != nil {
			return err
		}
		out = in
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// prepareFree reserves an attempt of a free entry for lessonID, or returns nil when the candidate is obsolete.
func (s *service) prepareFree(ctx context.Context, c candidate, lessonID int64) (*intent, error) {
	var out *intent
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if ok, err := s.lockCandidate(ctx, c); err != nil || !ok {
			return err
		}
		e, err := s.st.findFree(ctx, c.EntryID)
		if err != nil || e == nil {
			return err
		}
		if e.UserID != c.UserID || e.LessonID != lessonID || e.Cancelled || !notifiable(e.Status) {
			return nil
		}
		lesson, err := s.lessons.Lesson(ctx, e.LessonID)
		if err != nil {
			return err
		}
		now := s.now()
		deadline := freeDeadline(e.ForceSign, lesson)
		if !deadline.After(now) {
			expireEntry(&e.entryState, now)
			return s.st.updateFree(ctx, e)
		}
		ex, exhausted, err := s.nextAttempt(ctx, kindFree, c, lessonID, e.entryState, now)
		if err != nil {
			return err
		}
		if exhausted {
			if err := s.fence(ctx); err != nil {
				return fenceFailed(err)
			}
			e.Status = wire.QueueEntryStatusGaveUpNotifying
			return s.st.updateFree(ctx, e)
		}
		if ex == "" {
			return nil
		}
		if err := s.fence(ctx); err != nil {
			return fenceFailed(err)
		}
		reserve(&e.entryState, now)
		if err := s.st.updateFree(ctx, e); err != nil {
			return err
		}
		dto := lessonDTO(lesson)
		in := &intent{
			Kind: kindFree, EntryID: c.EntryID, UserID: c.UserID, LessonID: lessonID, Attempt: e.Attempts,
			Payload:  wire.SportFreeSignLessonsPayload{SportLessons: []wire.SportLessonDto{dto}},
			Deadline: deadline, Lesson: dto, Executor: ex,
		}
		if err := s.recordReservation(ctx, in, now); err != nil {
			return err
		}
		out = in
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// expireAuto expires an auto entry whose predicted lesson has ended.
func (s *service) expireAuto(ctx context.Context, c candidate) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if ok, err := s.lockCandidate(ctx, c); err != nil || !ok {
			return err
		}
		e, err := s.st.findAuto(ctx, c.EntryID)
		if err != nil || e == nil {
			return err
		}
		if e.UserID != c.UserID || e.Cancelled || !notifiable(e.Status) {
			return nil
		}
		now := s.now()
		if e.Pred.PredictedEnd.After(now) {
			return nil
		}
		expireEntry(&e.entryState, now)
		return s.st.updateAuto(ctx, e)
	})
}

// expireFree expires a free entry past its deadline.
func (s *service) expireFree(ctx context.Context, c candidate) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if ok, err := s.lockCandidate(ctx, c); err != nil || !ok {
			return err
		}
		e, err := s.st.findFree(ctx, c.EntryID)
		if err != nil || e == nil {
			return err
		}
		if e.UserID != c.UserID || e.Cancelled || !notifiable(e.Status) {
			return nil
		}
		lesson, err := s.lessons.Lesson(ctx, e.LessonID)
		if err != nil {
			return err
		}
		now := s.now()
		if freeDeadline(e.ForceSign, lesson).After(now) {
			return nil
		}
		expireEntry(&e.entryState, now)
		return s.st.updateFree(ctx, e)
	})
}

// isIntentCurrent re-reads the entry after the reservation committed: an attempt superseded meanwhile (cancelled,
// satisfied, expired, booked) is not delivered.
func (s *service) isIntentCurrent(ctx context.Context, in *intent) (bool, error) {
	if in.Attempt <= 0 {
		return false, nil
	}
	current := false
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		now := s.now()
		switch in.Kind {
		case kindAuto:
			e, err := s.st.findAuto(ctx, in.EntryID)
			if err != nil || e == nil || e.RealLessonID == nil {
				return err
			}
			if e.UserID != in.UserID || e.Cancelled || *e.RealLessonID != in.LessonID ||
				!isReservedAttempt(e.Status, e.Attempts, e.MaxAttempts, in) {
				return nil
			}
			lesson, err := s.lessons.FindLesson(ctx, in.LessonID)
			if err != nil || lesson == nil {
				return err
			}
			if !e.Pred.matches(*lesson) {
				return nil
			}
			booked, err := s.lessons.IsBooked(ctx, in.UserID, in.LessonID)
			if err != nil {
				return err
			}
			current = !booked && lesson.End.After(now) && e.Pred.PredictedEnd.After(now)
		case kindFree:
			e, err := s.st.findFree(ctx, in.EntryID)
			if err != nil || e == nil {
				return err
			}
			if e.UserID != in.UserID || e.Cancelled || e.LessonID != in.LessonID ||
				!isReservedAttempt(e.Status, e.Attempts, e.MaxAttempts, in) {
				return nil
			}
			lesson, err := s.lessons.Lesson(ctx, e.LessonID)
			if err != nil {
				return err
			}
			current = freeDeadline(e.ForceSign, lesson).After(now)
		}
		return nil
	})
	return current, err
}

// executor is who would execute an attempt now, or "" when nobody would: without a device or an agent an attempt can
// only burn the owner's quota, so the entry keeps waiting under the same owner lock until a registration appears. An
// agent live for sport takes the attempt instead of the devices; an iOS device with alerts off counts as none.
func (s *service) executor(ctx context.Context, userID uuid.UUID) (executor, error) {
	live, err := s.agents.IsLive(ctx, userID, wire.ConnectionScopeSport)
	if err != nil {
		return "", err
	}
	if live {
		return executorAgent, nil
	}
	deliverable, err := s.devices.HasDeliverableDevice(ctx, userID)
	if err != nil || !deliverable {
		return "", err
	}
	return executorPush, nil
}

func notificationStatus(attempts, maximum int) wire.QueueEntryStatus {
	if attempts >= maximum {
		return wire.QueueEntryStatusGaveUpNotifying
	}
	return wire.QueueEntryStatusNotified
}

func isReservedAttempt(status wire.QueueEntryStatus, attempts, maximum int, in *intent) bool {
	return attempts == in.Attempt && (status == wire.QueueEntryStatusNotified ||
		(status == wire.QueueEntryStatusGaveUpNotifying && attempts == maximum))
}

// reserve counts one more attempt of e at now.
func reserve(e *entryState, now time.Time) {
	e.Attempts++
	if e.FirstNotifiedAt == nil {
		e.FirstNotifiedAt = &now
	}
	e.LastNotifiedAt = &now
	e.Status = notificationStatus(e.Attempts, e.MaxAttempts)
}

func expireEntry(e *entryState, now time.Time) {
	e.Status = wire.QueueEntryStatusExpired
	e.ExpiredAt = &now
}
