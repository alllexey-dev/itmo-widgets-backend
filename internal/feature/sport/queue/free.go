package queue

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The free-sign queue (Kotlin SportFreeSignService). Its order is plain FIFO: sections never queue free entries.

func (s *service) freeEntries(ctx context.Context, userID uuid.UUID) ([]wire.SportFreeSignEntry, error) {
	out := []wire.SportFreeSignEntry{}
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		if err := s.requireUser(ctx, userID); err != nil {
			return err
		}
		entries, err := s.st.recentFree(ctx, userID, s.now())
		if err != nil || len(entries) == 0 {
			return err
		}
		var lessonIDs, waitingIDs []int64
		for _, e := range entries {
			if !slices.Contains(lessonIDs, e.LessonID) {
				lessonIDs = append(lessonIDs, e.LessonID)
			}
			if notifiable(e.Status) && !slices.Contains(waitingIDs, e.LessonID) {
				waitingIDs = append(waitingIDs, e.LessonID)
			}
		}
		found, err := s.lessons.LessonsByIDs(ctx, lessonIDs)
		if err != nil {
			return err
		}
		lessons := map[int64]ports.SportLesson{}
		for _, l := range found {
			lessons[l.ID] = l
		}
		all, err := s.st.freeByLessons(ctx, waitingIDs, notifiableStatuses)
		if err != nil {
			return err
		}
		queues := map[int64][]freeEntry{}
		for _, e := range all {
			queues[e.LessonID] = append(queues[e.LessonID], e)
		}
		for i := range entries {
			e := &entries[i]
			position, total := 0, 0
			if notifiable(e.Status) {
				q := queues[e.LessonID]
				position = slices.IndexFunc(q, func(o freeEntry) bool { return o.ID == e.ID }) + 1
				total = len(q)
			}
			// recentFree joins the lesson, so it exists.
			out = append(out, freeWire(e, position, total, lessons[e.LessonID]))
		}
		return nil
	})
	return out, err
}

func (s *service) createFree(ctx context.Context, userID uuid.UUID, lessonID int64, force bool) (wire.SportFreeSignEntry, error) {
	var out wire.SportFreeSignEntry
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockOwner(ctx, userID); err != nil {
			return err
		}
		curr, err := s.st.notCancelledFree(ctx, userID, lessonID)
		if err != nil {
			return err
		}
		if curr != nil && notifiable(curr.Status) {
			out, err = s.freeModel(ctx, curr)
			return err
		}
		if err := s.requireUser(ctx, userID); err != nil {
			return err
		}
		lesson, err := s.lessons.Lesson(ctx, lessonID)
		if err != nil {
			return err
		}
		if !lesson.End.After(s.now()) {
			return apierr.BusinessRulef("Cannot join queue: Lesson has already ended.")
		}
		if err := s.releaseFree(ctx, curr); err != nil {
			return err
		}
		e := &freeEntry{UserID: userID, LessonID: lesson.ID, ForceSign: force, entryState: entryState{
			Status: wire.QueueEntryStatusWaiting, CreatedAt: s.now(), MaxAttempts: defaultMaxAttempts,
		}}
		if err := s.st.insertFree(ctx, e); err != nil {
			return err
		}
		out, err = s.freeModel(ctx, e)
		return err
	})
	return out, err
}

// transferResult is the outcome of moving a forecast to the free queue of its lesson; the expected ones never fail
// the enclosing transaction.
type transferResult int

const (
	transferCreated transferResult = iota
	transferExisting
	transferAlreadySatisfied
	transferLessonEnded
)

// ensureFreeForTransfer runs inside the transfer transaction.
func (s *service) ensureFreeForTransfer(ctx context.Context, userID uuid.UUID, lessonID int64) (transferResult, error) {
	if err := s.lockOwner(ctx, userID); err != nil {
		return 0, err
	}
	if err := s.requireUser(ctx, userID); err != nil {
		return 0, err
	}
	lesson, err := s.lessons.Lesson(ctx, lessonID)
	if err != nil {
		return 0, err
	}
	existing, err := s.st.notCancelledFree(ctx, userID, lessonID)
	if err != nil {
		return 0, err
	}
	if existing != nil && existing.Status == wire.QueueEntryStatusSatisfied {
		return transferAlreadySatisfied, nil
	}
	booked, err := s.lessons.IsBooked(ctx, userID, lessonID)
	if err != nil {
		return 0, err
	}
	if booked {
		return transferAlreadySatisfied, nil
	}
	if !lesson.End.After(s.now()) {
		return transferLessonEnded, nil
	}
	if existing != nil && notifiable(existing.Status) {
		return transferExisting, nil
	}
	if err := s.releaseFree(ctx, existing); err != nil {
		return 0, err
	}
	e := &freeEntry{UserID: userID, LessonID: lessonID, entryState: entryState{
		Status: wire.QueueEntryStatusWaiting, CreatedAt: s.now(), MaxAttempts: defaultMaxAttempts,
	}}
	return transferCreated, s.st.insertFree(ctx, e)
}

// releaseFree cancels e before an insert, releasing its partial-unique slot.
func (s *service) releaseFree(ctx context.Context, e *freeEntry) error {
	if e == nil {
		return nil
	}
	now := s.now()
	e.Cancelled = true
	e.CancelledAt = &now
	return s.st.updateFree(ctx, e)
}

// freeModel: unlike the auto queue, total is the whole waiting list even when e itself no longer waits.
func (s *service) freeModel(ctx context.Context, e *freeEntry) (wire.SportFreeSignEntry, error) {
	waiting, err := s.st.freeByLessons(ctx, []int64{e.LessonID}, notifiableStatuses)
	if err != nil {
		return wire.SportFreeSignEntry{}, err
	}
	position := 0
	if notifiable(e.Status) {
		position = slices.IndexFunc(waiting, func(o freeEntry) bool { return o.ID == e.ID }) + 1
	}
	lesson, err := s.lessons.Lesson(ctx, e.LessonID)
	if err != nil {
		return wire.SportFreeSignEntry{}, err
	}
	return freeWire(e, position, len(waiting), lesson), nil
}

func freeWire(e *freeEntry, position, total int, lesson ports.SportLesson) wire.SportFreeSignEntry {
	return wire.SportFreeSignEntry{
		ID:                      e.ID,
		LessonID:                lesson.ID,
		Position:                position,
		Total:                   total,
		IsCancelled:             e.Cancelled,
		Status:                  e.Status,
		CreatedAt:               instantODT(e.CreatedAt),
		FirstNotifiedAt:         instantODTPtr(e.FirstNotifiedAt),
		LastNotifiedAt:          instantODTPtr(e.LastNotifiedAt),
		CancelledAt:             instantODTPtr(e.CancelledAt),
		SatisfiedAt:             instantODTPtr(e.SatisfiedAt),
		ExpiredAt:               instantODTPtr(e.ExpiredAt),
		NotificationAttempts:    e.Attempts,
		MaxNotificationAttempts: e.MaxAttempts,
		TargetLesson:            lessonDTO(lesson),
		ForceSign:               e.ForceSign,
		Type:                    wire.SportQueueTypeFree,
	}
}

func (s *service) ownFree(ctx context.Context, userID uuid.UUID, entryID int64) (*freeEntry, error) {
	e, err := s.st.findFree(ctx, entryID)
	if err != nil {
		return nil, err
	}
	if e == nil {
		return nil, apierr.NotFoundf("Entry with id %d not found", entryID)
	}
	if e.UserID != userID {
		return nil, apierr.PermissionDeniedf("Queue entry belongs to another user")
	}
	return e, nil
}

func (s *service) cancelFree(ctx context.Context, userID uuid.UUID, entryID int64) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockOwner(ctx, userID); err != nil {
			return err
		}
		e, err := s.ownFree(ctx, userID, entryID)
		if err != nil {
			return err
		}
		if cancelEntry(&e.entryState, s.now()) {
			return s.st.updateFree(ctx, e)
		}
		return nil
	})
}

func (s *service) cancelFreeByLesson(ctx context.Context, userID uuid.UUID, lessonID int64) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockOwner(ctx, userID); err != nil {
			return err
		}
		e, err := s.st.notCancelledFree(ctx, userID, lessonID)
		if err != nil || e == nil {
			return err
		}
		if cancelEntry(&e.entryState, s.now()) {
			return s.st.updateFree(ctx, e)
		}
		return nil
	})
}

func (s *service) satisfyFree(ctx context.Context, userID uuid.UUID, entryID int64) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockOwner(ctx, userID); err != nil {
			return err
		}
		e, err := s.ownFree(ctx, userID, entryID)
		if err != nil {
			return err
		}
		if satisfyEntry(&e.entryState, s.now()) {
			return s.st.updateFree(ctx, e)
		}
		return nil
	})
}

// satisfyFreeByLesson returns true when an entry became satisfied by this call.
func (s *service) satisfyFreeByLesson(ctx context.Context, userID uuid.UUID, lessonID int64) (bool, error) {
	changed := false
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockOwner(ctx, userID); err != nil {
			return err
		}
		e, err := s.st.notCancelledFree(ctx, userID, lessonID)
		if err != nil || e == nil {
			return err
		}
		if changed = satisfyEntry(&e.entryState, s.now()); changed {
			return s.st.updateFree(ctx, e)
		}
		return nil
	})
	return changed, err
}

func (s *service) currentFreeQueues(ctx context.Context) ([]wire.SportFreeSignQueue, error) {
	var out []wire.SportFreeSignQueue
	err := s.db.InReadTx(ctx, func(ctx context.Context) (err error) {
		out, err = s.st.currentFreeQueues(ctx)
		return err
	})
	return out, err
}

// syncFree mirrors the user's confirmed sign-ups into the free entries. Runs in the caller's transaction.
func (s *service) syncFree(ctx context.Context, userID uuid.UUID, lessonIDs []int64) error {
	if err := s.lockOwner(ctx, userID); err != nil {
		return err
	}
	entries, err := s.st.recentFree(ctx, userID, s.now())
	if err != nil {
		return err
	}
	now := s.now()
	for i := range entries {
		e := &entries[i]
		if syncEntry(&e.entryState, slices.Contains(lessonIDs, e.LessonID), now) {
			if err := s.st.updateFree(ctx, e); err != nil {
				return err
			}
		}
	}
	return nil
}
