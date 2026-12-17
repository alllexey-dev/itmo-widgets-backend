package queue

import (
	"context"
	"math"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Sections (docs/contracts/sport-automation.md, Sections; Kotlin SportSectionService): auto-sign for the auto-sign. A
// subscription never books or notifies itself; it creates an ordinary auto entry per occurrence, so limits, forecast
// matching, transfer, delivery and agents apply unchanged. Every mutation runs under the owner lock, like every queue
// mutation.

const (
	maxSlotLookups   = 50
	shownOccurrences = 3
)

// sectionCap is how many subscribers a lesson's slot admits: capShare of its places, at least one for any lesson with
// places; zero places admit none.
func sectionCap(placesLimit int, capShare float64) int {
	if placesLimit <= 0 {
		return 0
	}
	return max(int(math.Ceil(float64(placesLimit)*capShare)), 1)
}

// cap is the slot cap of lesson, nil while its places are unknown.
func (s *service) cap(ctx context.Context, lessonID int64) (*int, error) {
	places, err := s.lessons.PlacesLimit(ctx, lessonID)
	if err != nil || places == nil {
		return nil, err
	}
	c := sectionCap(*places, s.capShare)
	return &c, nil
}

func (s *service) sectionsMine(ctx context.Context, userID uuid.UUID) ([]wire.MySportSection, error) {
	out := []wire.MySportSection{}
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		subs, err := s.st.activeSubscriptionsOf(ctx, userID)
		if err != nil {
			return err
		}
		for i := range subs {
			m, err := s.sectionModel(ctx, &subs[i])
			if err != nil {
				return err
			}
			out = append(out, m)
		}
		return nil
	})
	return out, err
}

// sectionSlots are counts and the caller's own place only: never who else chose a slot.
func (s *service) sectionSlots(ctx context.Context, userID uuid.UUID, lessonIDs []int64) ([]wire.SportSectionSlot, error) {
	if len(lessonIDs) > maxSlotLookups {
		return nil, apierr.InvalidRequestDataf("At most %d lessons per request", maxSlotLookups)
	}
	out := []wire.SportSectionSlot{}
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		var ids []int64
		for _, id := range lessonIDs {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		lessons, err := s.lessons.LessonsByIDs(ctx, ids)
		if err != nil {
			return err
		}
		slices.SortStableFunc(lessons, func(a, b ports.SportLesson) int { return compareInt64(a.ID, b.ID) })
		for _, l := range lessons {
			key := slotKey(l)
			if key == nil {
				continue
			}
			mine, err := s.st.activeSubscription(ctx, userID, *key)
			if err != nil {
				return err
			}
			subscribers, err := s.st.countActiveSubscriptions(ctx, *key)
			if err != nil {
				return err
			}
			c, err := s.cap(ctx, l.ID)
			if err != nil {
				return err
			}
			slot := wire.SportSectionSlot{
				LessonID: l.ID, Subscribers: subscribers, Cap: c,
				Full: mine == nil && c != nil && subscribers >= *c,
			}
			if mine != nil {
				place, err := s.place(ctx, mine)
				if err != nil {
					return err
				}
				slot.SubscriptionID, slot.Place = &mine.ID, &place
			}
			out = append(out, slot)
		}
		return nil
	})
	return out, err
}

func compareInt64(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func (s *service) subscribe(ctx context.Context, userID uuid.UUID, lessonID int64) (wire.MySportSection, error) {
	var out wire.MySportSection
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockOwner(ctx, userID); err != nil {
			return err
		}
		lesson, err := s.lessons.Lesson(ctx, lessonID)
		if err != nil {
			return err
		}
		if !repeats(lesson.TypeID) {
			return apierr.BusinessRulef("A section requires a lesson of the regular timetable")
		}
		key := slotKey(lesson)
		if key == nil {
			return apierr.BusinessRulef("A section requires an explicit online room or a known venue and room")
		}
		existing, err := s.st.activeSubscription(ctx, userID, *key)
		if err != nil {
			return err
		}
		if existing != nil {
			out, err = s.sectionModel(ctx, existing)
			return err
		}
		booked, err := s.isBookedForSection(ctx, userID, lessonID)
		if err != nil {
			return err
		}
		if !booked {
			return apierr.BusinessRulef("A section starts from a booked lesson")
		}
		c, err := s.cap(ctx, lessonID)
		if err != nil {
			return err
		}
		// The slot's queue grows under each subscriber's own lock: a race at the cap may admit one extra subscriber.
		if c != nil {
			n, err := s.st.countActiveSubscriptions(ctx, *key)
			if err != nil {
				return err
			}
			if n >= *c {
				return apierr.BusinessRulef("No places left in this section")
			}
		}
		now := s.now()
		sub := &subscription{
			UserID: userID, SlotKey: *key, SourceLessonID: lesson.ID, CreatedAt: now, LastOpenedEnd: lesson.End,
			Status: subscriptionActive,
		}
		if err := s.st.insertSubscription(ctx, sub); err != nil {
			return err
		}
		if err := s.open(ctx, sub, lesson, now); err != nil {
			return err
		}
		if err := s.st.updateSubscription(ctx, sub); err != nil {
			return err
		}
		out, err = s.sectionModel(ctx, sub)
		return err
	})
	return out, err
}

// setSkipped turns one predicted occurrence off or back on; the subscription and its place in the slot's queue stay.
func (s *service) setSkipped(ctx context.Context, userID uuid.UUID, subscriptionID int64, start time.Time, skipped bool) (wire.MySportSection, error) {
	var out wire.MySportSection
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockOwner(ctx, userID); err != nil {
			return err
		}
		sub, err := s.ownedSubscription(ctx, userID, subscriptionID)
		if err != nil {
			return err
		}
		if !sub.active() {
			return apierr.BusinessRulef("The section is stopped")
		}
		source, err := s.lessons.Lesson(ctx, sub.SourceLessonID)
		if err != nil {
			return err
		}
		offset := start.Sub(source.Start)
		if offset <= 0 || offset.Milliseconds()%predictionPeriod.Milliseconds() != 0 {
			return apierr.InvalidRequestDataf("Not an occurrence of this section")
		}
		if !start.After(s.now()) {
			return apierr.BusinessRulef("The occurrence has already started")
		}
		o, err := s.st.findOccurrence(ctx, subscriptionID, start)
		if err != nil {
			return err
		}
		switch {
		case skipped && o == nil:
			o = &occurrence{
				SubscriptionID: sub.ID, Start: start, End: start.Add(source.End.Sub(source.Start)),
				State: wire.SportSectionOccurrenceStateSkipped,
			}
			if err := s.st.insertOccurrence(ctx, o); err != nil {
				return err
			}
		case skipped && o.State != wire.SportSectionOccurrenceStateSkipped:
			if o.EntryID != nil {
				if err := s.cancelAuto(ctx, userID, *o.EntryID); err != nil {
					return err
				}
			}
			o.State = wire.SportSectionOccurrenceStateSkipped
			if err := s.st.updateOccurrence(ctx, o); err != nil {
				return err
			}
		case !skipped && o != nil && o.State == wire.SportSectionOccurrenceStateSkipped:
			candidates, err := s.lessons.LessonsStartingAt(ctx, start.Add(-predictionPeriod))
			if err != nil {
				return err
			}
			i := slices.IndexFunc(candidates, func(l ports.SportLesson) bool {
				k := slotKey(l)
				return k != nil && *k == sub.SlotKey
			})
			if i < 0 {
				// Not opened yet: forget the skip and let the pass queue the date when its prototype is published.
				if err := s.st.deleteOccurrence(ctx, o.ID); err != nil {
					return err
				}
			} else {
				if err := s.decide(ctx, sub.UserID, o, candidates[i]); err != nil {
					return err
				}
				if err := s.st.updateOccurrence(ctx, o); err != nil {
					return err
				}
			}
		}
		out, err = s.sectionModel(ctx, sub)
		return err
	})
	return out, err
}

// stopSection: entries already queued stay, they are ordinary queues the user cancels on their own.
func (s *service) stopSection(ctx context.Context, userID uuid.UUID, subscriptionID int64) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockOwner(ctx, userID); err != nil {
			return err
		}
		sub, err := s.ownedSubscription(ctx, userID, subscriptionID)
		if err != nil {
			return err
		}
		if !sub.active() {
			return nil
		}
		sub.stop(wire.SportSectionStopReasonUser, s.now())
		return s.st.updateSubscription(ctx, sub)
	})
}

// sectionStep is one subscription's pass: the published lessons of its slot, earliest first, each the prototype of
// an occurrence.
type sectionStep struct {
	SubscriptionID     int64
	UserID             uuid.UUID
	PrototypeLessonIDs []int64
}

// pendingSteps is scheduler discovery after a catalog refresh, in the slots' queue order. A slot's published lesson
// is the forecast prototype of the occurrence two weeks later, so that occurrence can be queued from this moment on.
func (s *service) pendingSteps(ctx context.Context) ([]sectionStep, error) {
	var out []sectionStep
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		candidates, err := s.st.activeSectionCandidates(ctx)
		if err != nil || len(candidates) == 0 {
			return err
		}
		slots := map[string]bool{}
		for _, c := range candidates {
			slots[c.SlotKey] = true
		}
		lessons, err := s.lessons.LessonsFrom(ctx, s.now())
		if err != nil {
			return err
		}
		prototypes := map[string][]int64{}
		for _, l := range lessons {
			if k := slotKey(l); k != nil && slots[*k] {
				prototypes[*k] = append(prototypes[*k], l.ID)
			}
		}
		for _, c := range candidates {
			out = append(out, sectionStep{SubscriptionID: c.SubscriptionID, UserID: c.UserID,
				PrototypeLessonIDs: prototypes[c.SlotKey]})
		}
		return nil
	})
	return out, err
}

// processStep is one subscription's pass; an old step cannot undo a stop committed after discovery.
func (s *service) processStep(ctx context.Context, step sectionStep) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.lockOwner(ctx, step.UserID); err != nil {
			return err
		}
		sub, err := s.st.findSubscription(ctx, step.SubscriptionID)
		if err != nil || sub == nil || !sub.active() {
			return err
		}
		now := s.now()
		lessons, err := s.lessons.LessonsByIDs(ctx, step.PrototypeLessonIDs)
		if err != nil {
			return err
		}
		slices.SortStableFunc(lessons, func(a, b ports.SportLesson) int { return a.Start.Compare(b.Start) })
		for _, l := range lessons {
			if err := s.open(ctx, sub, l, now); err != nil {
				return err
			}
		}
		// Two periods without a published prototype: the slot left the timetable (a term ended, the lesson moved).
		if !now.Before(sub.LastOpenedEnd.Add(predictionPeriod)) {
			sub.stop(wire.SportSectionStopReasonExpired, now)
		}
		return s.st.updateSubscription(ctx, sub)
	})
}

// processSections runs every pending step; one failing subscription is logged and the pass goes on.
func (s *service) processSections(ctx context.Context) error {
	steps, err := s.pendingSteps(ctx)
	if err != nil {
		return err
	}
	for _, step := range steps {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.processStep(ctx, step); err != nil {
			if stopsPass(err) {
				return err
			}
			s.warn("Sport section failed", err, "subscription", step.SubscriptionID)
		}
	}
	return nil
}

// open: auto-sign for the occurrence prototype forecasts is open; queue it once, unless it is handled already. The
// caller writes sub back.
func (s *service) open(ctx context.Context, sub *subscription, prototype ports.SportLesson, now time.Time) error {
	pred := predictionOf(prototype)
	sub.opened(pred.PredictedEnd)
	if !now.Before(pred.PredictedStart) {
		return nil
	}
	existing, err := s.st.findOccurrence(ctx, sub.ID, pred.PredictedStart)
	if err != nil || existing != nil {
		return err
	}
	o := &occurrence{SubscriptionID: sub.ID, Start: pred.PredictedStart, End: pred.PredictedEnd,
		State: wire.SportSectionOccurrenceStateLimit}
	if err := s.decide(ctx, sub.UserID, o, prototype); err != nil {
		return err
	}
	return s.st.insertOccurrence(ctx, o)
}

// decide queues o through prototype; a full monthly limit skips it and keeps the place in the slot's queue.
func (s *service) decide(ctx context.Context, userID uuid.UUID, o *occurrence, prototype ports.SportLesson) error {
	// Adopting the user's own entry keeps one entry per occurrence; createAuto would replace a terminal one.
	entry, err := s.st.notCancelledAuto(ctx, userID, prototype.ID)
	if err != nil {
		return err
	}
	var entryID *int64
	if entry != nil {
		entryID = &entry.ID
	} else {
		// Checked first: a refused createAuto would fail this transaction.
		limits, err := s.autoLimits(ctx, userID)
		if err != nil {
			return err
		}
		if limits.Available > 0 {
			created, err := s.createAuto(ctx, userID, prototype.ID)
			if err != nil {
				return err
			}
			entryID = &created.ID
		}
	}
	o.EntryID = entryID
	if entryID == nil {
		o.State = wire.SportSectionOccurrenceStateLimit
	} else {
		o.State = wire.SportSectionOccurrenceStateQueued
	}
	return nil
}

func (s *service) ownedSubscription(ctx context.Context, userID uuid.UUID, id int64) (*subscription, error) {
	sub, err := s.st.findSubscription(ctx, id)
	if err != nil {
		return nil, err
	}
	if sub == nil {
		return nil, apierr.NotFoundf("Section %d not found", id)
	}
	if sub.UserID != userID {
		return nil, apierr.PermissionDeniedf("Section belongs to another user")
	}
	return sub, nil
}

func (s *service) place(ctx context.Context, sub *subscription) (int, error) {
	ahead, err := s.st.countActiveAhead(ctx, sub.SlotKey, sub.CreatedAt, sub.ID)
	return ahead + 1, err
}

// isBookedForSection: a stored booking, or a satisfied queue entry the next booking sync has not confirmed yet.
func (s *service) isBookedForSection(ctx context.Context, userID uuid.UUID, lessonID int64) (bool, error) {
	booked, err := s.lessons.IsBooked(ctx, userID, lessonID)
	if err != nil || booked {
		return booked, err
	}
	autos, err := s.st.notCancelledAutoByRealLesson(ctx, userID, lessonID)
	if err != nil {
		return false, err
	}
	for _, e := range autos {
		if e.Status == wire.QueueEntryStatusSatisfied {
			return true, nil
		}
	}
	free, err := s.st.notCancelledFree(ctx, userID, lessonID)
	if err != nil {
		return false, err
	}
	return free != nil && free.Status == wire.QueueEntryStatusSatisfied, nil
}

func (s *service) sectionModel(ctx context.Context, sub *subscription) (wire.MySportSection, error) {
	now := s.now()
	source, err := s.lessons.Lesson(ctx, sub.SourceLessonID)
	if err != nil {
		return wire.MySportSection{}, err
	}
	handledList, err := s.st.occurrencesEndingAfter(ctx, sub.ID, now)
	if err != nil {
		return wire.MySportSection{}, err
	}
	handled := map[int64]occurrence{}
	var queuedIDs []int64
	for _, o := range handledList {
		handled[o.Start.UnixNano()] = o
		if o.EntryID != nil {
			queuedIDs = append(queuedIDs, *o.EntryID)
		}
	}
	// The same positions the auto-sign routes show, so a date's place moves as manual users join.
	queued := map[int64]wire.SportAutoSignEntry{}
	if len(queuedIDs) > 0 {
		entries, err := s.autoEntries(ctx, sub.UserID)
		if err != nil {
			return wire.MySportSection{}, err
		}
		for _, e := range entries {
			if slices.Contains(queuedIDs, e.ID) && e.Position > 0 {
				queued[e.ID] = e
			}
		}
	}
	duration := source.End.Sub(source.Start)
	// The predicted dates of the slot after the source lesson, from the first one that has not ended.
	first := source.Start.Add(predictionPeriod)
	for !first.Add(duration).After(now) {
		first = first.Add(predictionPeriod)
	}
	dates := make([]wire.SportSectionDate, 0, shownOccurrences)
	for i := range shownOccurrences {
		start := first.Add(time.Duration(i) * predictionPeriod)
		d := wire.SportSectionDate{Start: offsetTime(start), End: offsetTime(start.Add(duration))}
		if o, ok := handled[start.UnixNano()]; ok {
			state := o.State
			d.State = &state
			if o.State == wire.SportSectionOccurrenceStateQueued && o.EntryID != nil {
				id := *o.EntryID
				d.EntryID = &id
				if e, ok := queued[id]; ok {
					position, total := e.Position, e.Total
					d.Position, d.Total = &position, &total
				}
			}
		}
		dates = append(dates, d)
	}
	place, err := s.place(ctx, sub)
	if err != nil {
		return wire.MySportSection{}, err
	}
	subscribers, err := s.st.countActiveSubscriptions(ctx, sub.SlotKey)
	if err != nil {
		return wire.MySportSection{}, err
	}
	return wire.MySportSection{
		ID: sub.ID, Lesson: lessonDTO(source), Occurrences: dates, Place: place, Subscribers: subscribers,
		CreatedAt: instantODT(sub.CreatedAt),
	}, nil
}
