package queue

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The auto-sign queue (Kotlin SportAutoSignService and SportAutoSignSettings).

const (
	// autoSignLimitKey is the app_settings key of the monthly auto-sign limit of every user.
	autoSignLimitKey = "sport.auto_sign_limit"
	// defaultAutoSignLimit applies while the key is absent or holds a value outside the range.
	defaultAutoSignLimit = 10
	// maxAutoSignLimit bounds the range 0..100; zero turns new auto entries off for everybody.
	maxAutoSignLimit = 100
	// limitWindow is the rolling window of the limit.
	limitWindow = 30 * 24 * time.Hour
	// New reservations have a hard ceiling in addition to the unanswered-push limit.
	// Existing entries retain the limit they were created with.
	defaultMaxAttempts = 50
)

// autoSignLimit is the stored limit; a stored value that is not a number in range (only SQL can write one) counts as
// the default.
func (s *service) autoSignLimit(ctx context.Context) (ports.AutoSignLimit, error) {
	stored, err := s.settings.Find(ctx, autoSignLimitKey)
	if err != nil {
		return ports.AutoSignLimit{}, err
	}
	if stored == nil {
		return ports.AutoSignLimit{Limit: defaultAutoSignLimit}, nil
	}
	limit := defaultAutoSignLimit
	if v, err := strconv.ParseInt(stored.Value, 10, 32); err == nil && v >= 0 && v <= maxAutoSignLimit {
		limit = int(v)
	}
	at := stored.UpdatedAt
	return ports.AutoSignLimit{Limit: limit, Overridden: true, UpdatedAt: &at}, nil
}

// storeAutoSignLimit stores limit for everybody; the caller authorizes and audits.
func (s *service) storeAutoSignLimit(ctx context.Context, limit int, actorID uuid.UUID, at time.Time) error {
	if limit < 0 || limit > maxAutoSignLimit {
		return apierr.InvalidRequestDataf("Auto-sign limit must be in 0..100")
	}
	return s.db.InTx(ctx, func(ctx context.Context) error {
		return s.settings.Store(ctx, autoSignLimitKey, strconv.Itoa(limit), actorID, at)
	})
}

// autoLimits: the limit is the same for everybody; usage is the caller's own.
func (s *service) autoLimits(ctx context.Context, userID uuid.UUID) (wire.SportAutoSignLimits, error) {
	var out wire.SportAutoSignLimits
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		if err := s.requireUser(ctx, userID); err != nil {
			return err
		}
		limit, err := s.autoSignLimit(ctx)
		if err != nil {
			return err
		}
		now := s.now()
		cutoff := now.Add(-limitWindow)
		used, err := s.st.countActiveAutoInWindow(ctx, userID, cutoff)
		if err != nil {
			return err
		}
		available := max(limit.Limit-used, 0)
		var next jsonx.OffsetDateTime
		if available > 0 {
			// OffsetDateTime.now(clock): the clock's own zone, Moscow.
			next = offsetTime(now)
		} else {
			oldest, err := s.st.oldestActiveAuto(ctx, userID, cutoff)
			if err != nil {
				return err
			}
			ts := now
			if oldest != nil {
				ts = oldest.CreatedAt
				if oldest.FirstNotifiedAt != nil {
					ts = *oldest.FirstNotifiedAt
				}
			}
			next = instantODT(ts.Add(limitWindow))
		}
		out = wire.SportAutoSignLimits{Limit: limit.Limit, Available: available, NextAvailableAt: next}
		return nil
	})
	return out, err
}

func (s *service) createAuto(ctx context.Context, userID uuid.UUID, prototypeLessonID int64) (wire.SportAutoSignEntry, error) {
	var out wire.SportAutoSignEntry
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockOwner(ctx, userID); err != nil {
			return err
		}
		if err := s.requireUser(ctx, userID); err != nil {
			return err
		}
		curr, err := s.st.notCancelledAuto(ctx, userID, prototypeLessonID)
		if err != nil {
			return err
		}
		if curr != nil && notifiable(curr.Status) {
			out, err = s.autoModel(ctx, curr)
			return err
		}
		limits, err := s.autoLimits(ctx, userID)
		if err != nil {
			return err
		}
		if limits.Available <= 0 {
			return apierr.BusinessRulef("Auto-sign limit reached. Next available slot at %s",
				javaOffsetDateTime(limits.NextAvailableAt.Time))
		}
		prototype, err := s.lessons.Lesson(ctx, prototypeLessonID)
		if err != nil {
			return err
		}
		// A forecast that could never match a future lesson must not reach the queue at all.
		if !repeats(prototype.TypeID) {
			return apierr.BusinessRulef("Auto-sign requires a lesson of the regular timetable")
		}
		pred := predictionOf(prototype)
		if pred.MatchKey == nil {
			return apierr.BusinessRulef("Auto-sign requires an explicit online room or a known venue and room")
		}
		now := s.now()
		if curr != nil {
			// The update releases the partial-unique slot before the insert.
			curr.Cancelled = true
			curr.CancelledAt = &now
			if err := s.st.updateAuto(ctx, curr); err != nil {
				return err
			}
		}
		e := &autoEntry{
			UserID: userID, PrototypeLessonID: prototype.ID, Pred: pred,
			entryState: entryState{Status: wire.QueueEntryStatusWaiting, CreatedAt: now, MaxAttempts: defaultMaxAttempts},
		}
		if err := s.st.insertAuto(ctx, e); err != nil {
			return err
		}
		out, err = s.autoModel(ctx, e)
		return err
	})
	return out, err
}

func (s *service) autoEntries(ctx context.Context, userID uuid.UUID) ([]wire.SportAutoSignEntry, error) {
	out := []wire.SportAutoSignEntry{}
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		if err := s.requireUser(ctx, userID); err != nil {
			return err
		}
		entries, err := s.st.recentAuto(ctx, userID, s.now())
		if err != nil || len(entries) == 0 {
			return err
		}
		var prototypeIDs []int64
		for _, e := range entries {
			if notifiable(e.Status) && !slices.Contains(prototypeIDs, e.PrototypeLessonID) {
				prototypeIDs = append(prototypeIDs, e.PrototypeLessonID)
			}
		}
		all, err := s.st.autoByPrototypes(ctx, prototypeIDs, notifiableStatuses)
		if err != nil {
			return err
		}
		queues := map[int64][]autoEntry{}
		for _, e := range all {
			queues[e.PrototypeLessonID] = append(queues[e.PrototypeLessonID], e)
		}
		for id, q := range queues {
			if queues[id], err = orderQueue(ctx, s, q, autoID); err != nil {
				return err
			}
		}
		real, err := s.realLessons(ctx, entries)
		if err != nil {
			return err
		}
		for i := range entries {
			e := &entries[i]
			position, total := 0, 0
			if notifiable(e.Status) {
				q := queues[e.PrototypeLessonID]
				position = slices.IndexFunc(q, func(o autoEntry) bool { return o.ID == e.ID }) + 1
				total = len(q)
			}
			out = append(out, autoWire(e, position, total, real))
		}
		return nil
	})
	return out, err
}

func autoID(e autoEntry) int64 { return e.ID }

// realLessons are the bound lessons of entries by id.
func (s *service) realLessons(ctx context.Context, entries []autoEntry) (map[int64]ports.SportLesson, error) {
	var ids []int64
	for _, e := range entries {
		if e.RealLessonID != nil && !slices.Contains(ids, *e.RealLessonID) {
			ids = append(ids, *e.RealLessonID)
		}
	}
	out := map[int64]ports.SportLesson{}
	if len(ids) == 0 {
		return out, nil
	}
	lessons, err := s.lessons.LessonsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, l := range lessons {
		out[l.ID] = l
	}
	return out, nil
}

// autoModel is the entry with its position in its prototype's queue.
func (s *service) autoModel(ctx context.Context, e *autoEntry) (wire.SportAutoSignEntry, error) {
	position, total := 0, 0
	if notifiable(e.Status) {
		q, err := s.st.autoByPrototypes(ctx, []int64{e.PrototypeLessonID}, notifiableStatuses)
		if err != nil {
			return wire.SportAutoSignEntry{}, err
		}
		if q, err = orderQueue(ctx, s, q, autoID); err != nil {
			return wire.SportAutoSignEntry{}, err
		}
		position = slices.IndexFunc(q, func(o autoEntry) bool { return o.ID == e.ID }) + 1
		total = len(q)
	}
	real, err := s.realLessons(ctx, []autoEntry{*e})
	if err != nil {
		return wire.SportAutoSignEntry{}, err
	}
	return autoWire(e, position, total, real), nil
}

func autoWire(e *autoEntry, position, total int, real map[int64]ports.SportLesson) wire.SportAutoSignEntry {
	var realDTO *wire.SportLessonDto
	if e.RealLessonID != nil {
		if l, ok := real[*e.RealLessonID]; ok {
			dto := lessonDTO(l)
			realDTO = &dto
		}
	}
	return wire.SportAutoSignEntry{
		ID:                      e.ID,
		PrototypeLessonID:       e.PrototypeLessonID,
		RealLessonID:            e.RealLessonID,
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
		TargetLesson:            e.Pred.dto(e.PrototypeLessonID),
		RealLesson:              realDTO,
		Type:                    wire.SportQueueTypeAuto,
	}
}

// ownAuto loads the caller's entry: 404 when there is none, 403 when it is another user's.
func (s *service) ownAuto(ctx context.Context, userID uuid.UUID, entryID int64) (*autoEntry, error) {
	e, err := s.st.findAuto(ctx, entryID)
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

func (s *service) cancelAuto(ctx context.Context, userID uuid.UUID, entryID int64) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockOwner(ctx, userID); err != nil {
			return err
		}
		e, err := s.ownAuto(ctx, userID, entryID)
		if err != nil {
			return err
		}
		if cancelEntry(&e.entryState, s.now()) {
			return s.st.updateAuto(ctx, e)
		}
		return nil
	})
}

func (s *service) cancelAutoByLesson(ctx context.Context, userID uuid.UUID, lessonID int64) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockOwner(ctx, userID); err != nil {
			return err
		}
		entries, err := s.st.notCancelledAutoByRealLesson(ctx, userID, lessonID)
		if err != nil {
			return err
		}
		for i := range entries {
			if cancelEntry(&entries[i].entryState, s.now()) {
				if err := s.st.updateAuto(ctx, &entries[i]); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *service) satisfyAuto(ctx context.Context, userID uuid.UUID, entryID int64) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockOwner(ctx, userID); err != nil {
			return err
		}
		e, err := s.ownAuto(ctx, userID, entryID)
		if err != nil {
			return err
		}
		if satisfyEntry(&e.entryState, s.now()) {
			return s.st.updateAuto(ctx, e)
		}
		return nil
	})
}

// satisfyAutoByLesson returns true when at least one entry became satisfied by this call.
func (s *service) satisfyAutoByLesson(ctx context.Context, userID uuid.UUID, lessonID int64) (bool, error) {
	any := false
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockOwner(ctx, userID); err != nil {
			return err
		}
		entries, err := s.st.notCancelledAutoByRealLesson(ctx, userID, lessonID)
		if err != nil {
			return err
		}
		for i := range entries {
			if satisfyEntry(&entries[i].entryState, s.now()) {
				any = true
				if err := s.st.updateAuto(ctx, &entries[i]); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return any, err
}

func (s *service) currentAutoQueues(ctx context.Context) ([]wire.SportAutoSignQueue, error) {
	var out []wire.SportAutoSignQueue
	err := s.db.InReadTx(ctx, func(ctx context.Context) (err error) {
		out, err = s.st.currentAutoQueues(ctx)
		return err
	})
	return out, err
}

// syncAuto mirrors the user's confirmed sign-ups into the auto entries: a bound lesson among them satisfies its
// entry, a satisfied entry whose lesson is no longer among them is cancelled. Runs in the caller's transaction.
func (s *service) syncAuto(ctx context.Context, userID uuid.UUID, lessonIDs []int64) error {
	if err := s.lockOwner(ctx, userID); err != nil {
		return err
	}
	entries, err := s.st.recentAuto(ctx, userID, s.now())
	if err != nil {
		return err
	}
	now := s.now()
	for i := range entries {
		e := &entries[i]
		if syncEntry(&e.entryState, e.RealLessonID != nil && slices.Contains(lessonIDs, *e.RealLessonID), now) {
			if err := s.st.updateAuto(ctx, e); err != nil {
				return err
			}
		}
	}
	return nil
}

// cancelEntry cancels e unless it already is; reports a change.
func cancelEntry(e *entryState, now time.Time) bool {
	if e.Cancelled {
		return false
	}
	e.CancelledAt = &now
	e.Cancelled = true
	return true
}

// satisfyEntry marks e satisfied unless it is cancelled, satisfied or expired; reports a change.
func satisfyEntry(e *entryState, now time.Time) bool {
	if e.Cancelled || e.Status == wire.QueueEntryStatusSatisfied || e.Status == wire.QueueEntryStatusExpired {
		return false
	}
	e.Status = wire.QueueEntryStatusSatisfied
	e.SatisfiedAt = &now
	return true
}

// syncEntry applies the sign-up mirror to one entry; booked says its lesson is among the sign-ups. Reports a change.
func syncEntry(e *entryState, booked bool, now time.Time) bool {
	if booked {
		if notifiable(e.Status) || e.Status == wire.QueueEntryStatusGaveUpNotifying {
			e.Status = wire.QueueEntryStatusSatisfied
			e.SatisfiedAt = &now
			return true
		}
		return false
	}
	if e.Status == wire.QueueEntryStatusSatisfied {
		e.Cancelled = true
		e.CancelledAt = &now
		return true
	}
	return false
}
