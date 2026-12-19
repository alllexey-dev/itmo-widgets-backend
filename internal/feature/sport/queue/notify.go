package queue

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/leader"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The notification passes of the catalog jobs (Kotlin SportAutoSignNotificationService,
// SportFreeSignNotificationService, SportAutoSignTransferService, SportNotificationDeliveryService). They run outside
// any transaction: every reservation commits on its own before its delivery. A failure of one candidate is logged and
// the pass goes on; a lost lease or a stopped job ends the pass before its next action in the world.

// attemptKeyData is the top-level FCM data key, next to recipient_isu, that names the attempt a sport push is.
const attemptKeyData = "attempt"

// stopsPass tells the errors that end a pass from those of one candidate.
func stopsPass(err error) bool {
	return errors.Is(err, errLeaseLost) || errors.Is(err, leader.ErrNotLeader) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func sortedKeys[V any](m map[int64]V) []int64 {
	keys := make([]int64, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func candidateID(c candidate) int64 { return c.EntryID }

// reconcileForecasts revisits the unresolved forecasts of known lessons, zero-capacity ones included: each lesson's
// places but one go to attempts in queue order, the rest of its forecasts move to its free queue.
func (s *service) reconcileForecasts(ctx context.Context, capacities map[int64]int64) error {
	if len(capacities) == 0 {
		return nil
	}
	// One read resolves every key; the rule itself never reaches the database.
	lessons, err := s.lessons.LessonsByIDs(ctx, sortedKeys(capacities))
	if err != nil {
		return err
	}
	keys := map[int64]string{}
	for _, l := range lessons {
		if k := lessonMatchKey(l); k != nil {
			keys[l.ID] = *k
		}
	}
	for _, lessonID := range sortedKeys(capacities) {
		key, ok := keys[lessonID]
		if !ok {
			continue
		}
		// Clamp before subtraction so malformed negative capacities cannot overflow.
		remaining := max(capacities[lessonID], 1) - 1
		found, err := s.st.unresolvedCandidates(ctx, key)
		if err != nil {
			return err
		}
		ordered, err := orderQueue(ctx, s, found, candidateID)
		if err != nil {
			return err
		}
		for _, c := range ordered {
			if err := s.mayAct(ctx); err != nil {
				return err
			}
			err := func() error {
				if remaining > 0 {
					in, err := s.prepareAuto(ctx, c, lessonID, true)
					if err != nil || in == nil {
						return err
					}
					remaining--
					return s.deliver(ctx, in)
				}
				_, _, err := s.transferEntry(ctx, c, lessonID)
				return err
			}()
			if err != nil {
				if stopsPass(err) {
					return err
				}
				s.warn("Failed to reconcile auto entry", err, "entry", c.EntryID, "lesson", lessonID)
			}
		}
	}
	return nil
}

func availableLessons(limits map[int64]ports.MyItmoSportSignLimit) []int64 {
	ids := make([]int64, 0, len(limits))
	for id, limit := range limits {
		if limit.Available > 0 {
			ids = append(ids, id)
		}
	}
	return ids
}

// notifyAuto spends the free places of lessons on their bound auto entries in queue order.
func (s *service) notifyAuto(ctx context.Context, limits map[int64]ports.MyItmoSportSignLimit) error {
	grouped, err := s.st.boundCandidates(ctx, availableLessons(limits))
	if err != nil {
		return err
	}
	for _, lessonID := range sortedKeys(grouped) {
		remaining := limits[lessonID].Available
		found := grouped[lessonID]
		ordered, err := orderQueue(ctx, s, found, candidateID)
		if err != nil {
			return err
		}
		for _, c := range ordered {
			if remaining <= 0 {
				break
			}
			if err := s.mayAct(ctx); err != nil {
				return err
			}
			err := func() error {
				in, err := s.prepareAuto(ctx, c, lessonID, false)
				if err != nil || in == nil {
					return err
				}
				remaining--
				return s.deliver(ctx, in)
			}()
			if err != nil {
				if stopsPass(err) {
					return err
				}
				s.warn("Failed to process auto notification", err, "entry", c.EntryID, "lesson", lessonID)
			}
		}
	}
	return nil
}

// notifyFree spends up to the available places on eligible free entries in FIFO order.
func (s *service) notifyFree(ctx context.Context, limits map[int64]ports.MyItmoSportSignLimit) error {
	grouped, err := s.st.freeCandidates(ctx, availableLessons(limits))
	if err != nil {
		return err
	}
	for _, lessonID := range sortedKeys(grouped) {
		remaining := limits[lessonID].Available
		found := grouped[lessonID]
		for _, c := range found {
			if err := s.mayAct(ctx); err != nil {
				return err
			}
			in, err := s.prepareFree(ctx, c, lessonID)
			if err != nil {
				if stopsPass(err) {
					return err
				}
				s.warn("Failed to prepare free notification", err, "entry", c.EntryID, "lesson", lessonID)
				continue
			}
			if in == nil {
				continue
			}
			// A committed reservation spends a place even if delivery fails.
			remaining--
			if err := s.deliver(ctx, in); err != nil {
				if stopsPass(err) {
					return err
				}
				s.warn("Failed to process free notification", err, "entry", c.EntryID, "lesson", lessonID)
			}
			if remaining == 0 {
				break
			}
		}
	}
	return nil
}

// transferEntry moves an unbound forecast whose lesson has no place for it to that lesson's free queue, in one
// transaction under the owner lock. The forecast ends satisfied when the user already has the lesson, else expired.
// A false second result is an obsolete candidate (Kotlin null), told apart from transferCreated.
func (s *service) transferEntry(ctx context.Context, c candidate, lessonID int64) (transferResult, bool, error) {
	var result transferResult
	done := false
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if ok, err := s.lockCandidate(ctx, c); err != nil || !ok {
			return err
		}
		e, err := s.st.findAuto(ctx, c.EntryID)
		if err != nil || e == nil {
			return err
		}
		if e.UserID != c.UserID || e.Cancelled || e.Status != wire.QueueEntryStatusWaiting || e.RealLessonID != nil {
			return nil
		}
		lesson, err := s.lessons.FindLesson(ctx, lessonID)
		if err != nil || lesson == nil || !e.Pred.matches(*lesson) {
			return err
		}
		if result, err = s.ensureFreeForTransfer(ctx, c.UserID, lessonID); err != nil {
			return err
		}
		now := s.now()
		e.RealLessonID = &lesson.ID
		if result == transferAlreadySatisfied {
			e.Status = wire.QueueEntryStatusSatisfied
			e.SatisfiedAt = &now
		} else {
			expireEntry(&e.entryState, now)
		}
		if err := s.st.updateAuto(ctx, e); err != nil {
			return err
		}
		done = true
		return nil
	})
	if err != nil {
		return 0, false, err
	}
	return result, done, nil
}

// deliver is best effort after the reservation committed; a send already in progress cannot be recalled. One executor
// per attempt, the one recorded with the reservation: an agent gets the event and the devices get no sport push;
// otherwise the devices get the push with the attempt's key in attemptKeyData.
func (s *service) deliver(ctx context.Context, in *intent) error {
	current, err := s.isIntentCurrent(ctx, in)
	if err != nil || !current {
		return err
	}
	if err := s.mayAct(ctx); err != nil {
		return err
	}
	key := in.key().wire()
	switch in.Executor {
	case executorAgent:
		_, err := s.events.Append(ctx, in.UserID, in.Payload.FcmType(), key, in.Payload, in.Deadline)
		return err
	default:
		return s.push.SendData(ctx, in.UserID, in.Payload, in.Deadline, placeFreeAlert(in),
			map[string]string{attemptKeyData: key})
	}
}

// placeFreeAlert: the device books after the push, so Backend cannot know the outcome; it sends a neutral "a place is
// free" alert that the NSE shows when it cannot book and retitles with its outcome otherwise.
func placeFreeAlert(in *intent) wire.PushAlert {
	return wire.PushAlert{
		TitleLocKey:       wire.PushLocKeysSportPlaceFree,
		LocKey:            wire.PushLocKeysSportLesson,
		LocArgs:           []string{in.Lesson.SectionName, startText(in.Lesson.Start.Time)},
		CollapseID:        "sport-" + strconv.FormatInt(in.EntryID, 10),
		ThreadID:          "sport",
		InterruptionLevel: wire.PushAlertInterruptionLevelTimeSensitive,
	}
}

// startText is the lesson start in Moscow, digits only, so the text needs no month names in Backend.
func startText(t time.Time) string { return t.In(clock.Moscow).Format("02.01 15:04") }

// notifyAgentBooked tells the owner's phones that their self-hosted agent booked a lesson; best effort after the
// satisfaction commits, so its failure is only logged, by class.
func (s *service) notifyAgentBooked(ctx context.Context, userID uuid.UUID, lessonID int64, agentName string) {
	err := func() error {
		var lesson *ports.SportLesson
		if err := s.db.InReadTx(ctx, func(ctx context.Context) (err error) {
			lesson, err = s.lessons.FindLesson(ctx, lessonID)
			return err
		}); err != nil || lesson == nil {
			return err
		}
		dto := lessonDTO(*lesson)
		payload := wire.SportAgentBookedPayload{SportLessons: []wire.SportLessonDto{dto}, AgentName: agentName}
		alert := wire.PushAlert{
			TitleLocKey:       wire.PushLocKeysSportSuccess,
			LocKey:            wire.PushLocKeysSportLesson,
			LocArgs:           []string{dto.SectionName, startText(dto.Start.Time)},
			CollapseID:        "sport-booked-" + strconv.FormatInt(dto.ID, 10),
			ThreadID:          "sport",
			InterruptionLevel: wire.PushAlertInterruptionLevelActive,
		}
		return s.push.SendTyped(ctx, userID, wire.SportAgentBookedPayloadType, payload, dto.End.Time, alert)
	}()
	if err != nil {
		s.log.Warn("Agent booking notification failed", "cause", apierr.Describe(err))
	}
}
