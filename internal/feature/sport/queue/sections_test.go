package queue

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of the Kotlin SportSectionPersistenceTest: subscriptions to a slot, the occurrences they queue through
// ordinary auto entries, their places and the alternated order with manual entries.

// sectionStart is the Kotlin `start`: three hours from now.
func (h *harness) sectionStart() time.Time { return h.now().Add(3 * time.Hour) }

// bookedLesson is a lesson at start that user has booked, through the booking sync.
func (h *harness) bookedLesson(user uuid.UUID, start time.Time) int64 {
	h.t.Helper()
	id := h.lesson(lessonOpt{start: start})
	if err := h.syncBookings(user, id); err != nil {
		h.t.Fatal(err)
	}
	return id
}

// runSectionPass is what the catalog refresh does after committing: discovery, then one step per subscription in
// queue order; a failing step fails the test.
func (h *harness) runSectionPass() {
	h.t.Helper()
	for _, step := range must(h.s.pendingSteps(h.ctx())) {
		if err := h.s.processStep(h.ctx(), step); err != nil {
			h.t.Fatal(err)
		}
	}
}

func (h *harness) mySection(user uuid.UUID) wire.MySportSection {
	h.t.Helper()
	list := must(h.s.sectionsMine(h.ctx(), user))
	if len(list) != 1 {
		h.t.Fatalf("%d sections", len(list))
	}
	return list[0]
}

func (h *harness) activeAutos(user uuid.UUID) int { return h.countEntries(autoTable, user, true) }

func (h *harness) subscriptionColumn(id int64, column string) *string {
	var v *string
	h.scalar(&v, `SELECT `+column+` FROM sport_slot_subscriptions WHERE id = $1`, id)
	return v
}

// autoQueueOwners are the owners of prototype's waiting entries in the order of the positions the auto-sign routes
// show.
func (h *harness) autoQueueOwners(prototype int64) []uuid.UUID {
	h.t.Helper()
	type owned struct {
		user     uuid.UUID
		position int
	}
	var list []owned
	for _, e := range must(h.s.st.autoByPrototypes(h.ctx(), []int64{prototype}, []wire.QueueEntryStatus{wire.QueueEntryStatusWaiting})) {
		for _, w := range must(h.s.autoEntries(h.ctx(), e.UserID)) {
			if w.ID == e.ID {
				list = append(list, owned{e.UserID, w.Position})
			}
		}
	}
	slices.SortStableFunc(list, func(a, b owned) int { return a.position - b.position })
	out := []uuid.UUID{}
	for _, o := range list {
		out = append(out, o.user)
	}
	return out
}

func (h *harness) autoPrototype(entryID int64) int64 { return h.findAuto(entryID).PrototypeLessonID }

func sectionErrCode(err error) apierr.Code {
	var e *apierr.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func sectionStates(s wire.MySportSection) []string {
	var out []string
	for _, o := range s.Occurrences {
		if o.State == nil {
			out = append(out, "")
		} else {
			out = append(out, string(*o.State))
		}
	}
	return out
}

func TestSectionStartsOnlyFromABookedLessonAndASlotIsSubscribedOnce(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.sectionStart()
	source := h.lesson(lessonOpt{start: start})
	later := h.lesson(lessonOpt{start: start.Add(predictionPeriod)})

	if _, err := h.s.subscribe(h.ctx(), user, source); sectionErrCode(err) != apierr.BusinessRule {
		t.Fatalf("unbooked: %v", err)
	}
	if err := h.syncBookings(user, source); err != nil {
		t.Fatal(err)
	}
	section := must(h.s.subscribe(h.ctx(), user, source))
	if again := must(h.s.subscribe(h.ctx(), user, later)); again.ID != section.ID {
		t.Fatal("the lesson two weeks later is the same slot")
	}
	if section.Lesson.ID != source || section.Place != 1 || section.Subscribers != 1 {
		t.Fatalf("%+v", section)
	}
	if mine := must(h.s.sectionsMine(h.ctx(), user)); len(mine) != 1 || mine[0].ID != section.ID {
		t.Fatalf("mine %+v", mine)
	}
}

func TestSectionLessonOfANonRepeatingTypeIsNoPrototype(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	source := h.bookedLesson(user, h.sectionStart())
	h.exec(`UPDATE sport_lessons SET type_id = 5 WHERE id = $1`, source)

	if _, err := h.s.createAuto(h.ctx(), user, source); sectionErrCode(err) != apierr.BusinessRule {
		t.Fatalf("auto: %v", err)
	}
	if _, err := h.s.subscribe(h.ctx(), user, source); sectionErrCode(err) != apierr.BusinessRule {
		t.Fatalf("section: %v", err)
	}
	if slots := must(h.s.sectionSlots(h.ctx(), user, []int64{source})); len(slots) != 0 {
		t.Fatalf("slots %+v", slots)
	}
	if h.activeAutos(user) != 0 || len(must(h.s.sectionsMine(h.ctx(), user))) != 0 {
		t.Fatal("something was created")
	}
}

func TestSectionOccurrenceAfterAPublishedLessonIsQueuedAtOnceThroughOneEntry(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.sectionStart()
	source := h.bookedLesson(user, start)
	section := must(h.s.subscribe(h.ctx(), user, source))

	next := section.Occurrences[0]
	if next.EntryID == nil || h.autoPrototype(*next.EntryID) != source || !next.Start.Equal(start.Add(predictionPeriod)) {
		t.Fatalf("next %+v", next)
	}
	if got := sectionStates(section); !reflect.DeepEqual(got, []string{"QUEUED", "", ""}) {
		t.Fatalf("states %q", got)
	}
	for range 3 {
		h.runSectionPass()
	}
	if n := h.activeAutos(user); n != 1 {
		t.Fatalf("%d entries", n)
	}
}

func TestSectionEachNewlyPublishedLessonOpensTheNextOccurrence(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.sectionStart()
	must(h.s.subscribe(h.ctx(), user, h.bookedLesson(user, start)))
	next := h.lesson(lessonOpt{start: start.Add(predictionPeriod)})

	h.runSectionPass()

	o := h.mySection(user).Occurrences[1]
	if !o.Start.Equal(start.Add(2*predictionPeriod)) || o.EntryID == nil || h.autoPrototype(*o.EntryID) != next {
		t.Fatalf("%+v", o)
	}
	if n := h.activeAutos(user); n != 2 {
		t.Fatalf("%d entries", n)
	}
}

func TestSectionSubscribersAreQueuedInSubscriptionOrderAndSeeTheirPlace(t *testing.T) {
	h := newHarness(t)
	start := h.sectionStart()
	source := h.lesson(lessonOpt{start: start})
	users := []uuid.UUID{h.owner(), h.owner(), h.owner()}
	for _, u := range users {
		if err := h.syncBookings(u, source); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range users {
		must(h.s.subscribe(h.ctx(), u, source))
	}
	next := h.lesson(lessonOpt{start: start.Add(predictionPeriod)})

	h.runSectionPass()

	var queue []uuid.UUID
	for _, e := range must(h.s.st.autoByPrototypes(h.ctx(), []int64{next}, []wire.QueueEntryStatus{wire.QueueEntryStatusWaiting})) {
		queue = append(queue, e.UserID)
	}
	if !reflect.DeepEqual(queue, users) {
		t.Fatalf("queue %v", queue)
	}
	for i, u := range users {
		if s := h.mySection(u); s.Place != i+1 || s.Subscribers != 3 {
			t.Fatalf("%d: place %d of %d", i, s.Place, s.Subscribers)
		}
	}
}

func TestSectionNoFreeSlotSkipsTheOccurrenceAndKeepsThePlace(t *testing.T) {
	h := newHarness(t)
	h.autoSignLimit(1)
	user := h.owner()
	start := h.sectionStart()
	source := h.bookedLesson(user, start)
	blocking := h.auto(user, h.lesson(lessonOpt{start: start.Add(24 * time.Hour)}), entryOpt{})

	section := must(h.s.subscribe(h.ctx(), user, source))
	if o := section.Occurrences[0]; o.EntryID != nil || o.State == nil || *o.State != wire.SportSectionOccurrenceStateLimit {
		t.Fatalf("%+v", o)
	}

	if err := h.s.cancelAuto(h.ctx(), user, blocking.EntryID); err != nil {
		t.Fatal(err)
	}
	h.lesson(lessonOpt{start: start.Add(predictionPeriod)})
	h.runSectionPass()

	next := h.mySection(user)
	if s := next.Occurrences[0].State; s == nil || *s != wire.SportSectionOccurrenceStateLimit {
		t.Fatal("a skipped occurrence is not retried")
	}
	if o := next.Occurrences[1]; !o.Start.Equal(start.Add(2*predictionPeriod)) || o.EntryID == nil {
		t.Fatalf("%+v", o)
	}
	if next.Place != 1 {
		t.Fatalf("place %d", next.Place)
	}
}

func TestSectionAdoptsTheUsersOwnEntryForAnOccurrence(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	source := h.bookedLesson(user, h.sectionStart())
	own := h.auto(user, source, entryOpt{})

	if id := must(h.s.subscribe(h.ctx(), user, source)).Occurrences[0].EntryID; id == nil || *id != own.EntryID {
		t.Fatalf("entry %v", id)
	}
	if n := h.activeAutos(user); n != 1 {
		t.Fatalf("%d entries", n)
	}
}

func TestSectionCapIsAShareOfThePlacesAndAFullSlotRefusesNewSubscribers(t *testing.T) {
	h := newHarness(t)
	places := 3
	source := h.lesson(lessonOpt{start: h.sectionStart(), places: &places})
	users := []uuid.UUID{h.owner(), h.owner(), h.owner()}
	for _, u := range users {
		if err := h.syncBookings(u, source); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range users[:2] {
		must(h.s.subscribe(h.ctx(), u, source))
	}

	slots := must(h.s.sectionSlots(h.ctx(), users[2], []int64{source}))
	if len(slots) != 1 || slots[0].Cap == nil || *slots[0].Cap != 2 || slots[0].Subscribers != 2 || !slots[0].Full ||
		slots[0].Place != nil {
		t.Fatalf("slot %+v", slots)
	}
	if _, err := h.s.subscribe(h.ctx(), users[2], source); sectionErrCode(err) != apierr.BusinessRule {
		t.Fatalf("full: %v", err)
	}
	own := must(h.s.sectionSlots(h.ctx(), users[1], []int64{source}))
	if len(own) != 1 || own[0].Full || own[0].Place == nil || *own[0].Place != 2 || own[0].SubscriptionID == nil {
		t.Fatalf("own %+v", own)
	}
}

func TestSectionSlotWithoutAPublishedLessonForTwoPeriodsEnds(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	section := must(h.s.subscribe(h.ctx(), user, h.bookedLesson(user, h.sectionStart())))

	end := section.Occurrences[0].End.Time
	h.clock.Set(end.Add(predictionPeriod - time.Minute))
	h.runSectionPass()
	if h.mySection(user).ID != section.ID {
		t.Fatal("ended early")
	}

	h.clock.Set(end.Add(predictionPeriod))
	h.runSectionPass()
	if mine := must(h.s.sectionsMine(h.ctx(), user)); len(mine) != 0 {
		t.Fatalf("mine %+v", mine)
	}
	if r := h.subscriptionColumn(section.ID, "stop_reason"); r == nil || *r != "EXPIRED" {
		t.Fatalf("stop reason %v", r)
	}
}

func TestSectionOnlyTheOwnerStopsASectionAndItsQueuedEntryStays(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.sectionStart()
	section := must(h.s.subscribe(h.ctx(), user, h.bookedLesson(user, start)))

	if err := h.s.stopSection(h.ctx(), h.owner(), section.ID); sectionErrCode(err) != apierr.PermissionDenied {
		t.Fatalf("stranger: %v", err)
	}
	if err := h.s.stopSection(h.ctx(), user, section.ID); err != nil {
		t.Fatal(err)
	}
	h.lesson(lessonOpt{start: start.Add(predictionPeriod)})
	h.runSectionPass()

	if mine := must(h.s.sectionsMine(h.ctx(), user)); len(mine) != 0 {
		t.Fatalf("mine %+v", mine)
	}
	if r := h.subscriptionColumn(section.ID, "stop_reason"); r == nil || *r != "USER" {
		t.Fatalf("stop reason %v", r)
	}
	if n := h.activeAutos(user); n != 1 {
		t.Fatalf("%d entries", n)
	}
}

func TestSectionSkippingAQueuedOccurrenceCancelsItsEntryAndTurningItBackOnQueuesItAgain(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	section := must(h.s.subscribe(h.ctx(), user, h.bookedLesson(user, h.sectionStart())))
	queued := section.Occurrences[0]

	skipped := must(h.s.setSkipped(h.ctx(), user, section.ID, queued.Start.Time, true))
	if o := skipped.Occurrences[0]; o.State == nil || *o.State != wire.SportSectionOccurrenceStateSkipped || o.EntryID != nil {
		t.Fatalf("%+v", o)
	}
	if h.activeAutos(user) != 0 || skipped.Place != 1 {
		t.Fatalf("entries %d place %d", h.activeAutos(user), skipped.Place)
	}
	for range 2 {
		h.runSectionPass()
	}
	if n := h.activeAutos(user); n != 0 {
		t.Fatalf("%d entries after passes", n)
	}

	restored := must(h.s.setSkipped(h.ctx(), user, section.ID, queued.Start.Time, false))
	if o := restored.Occurrences[0]; o.State == nil || *o.State != wire.SportSectionOccurrenceStateQueued || o.EntryID == nil {
		t.Fatalf("%+v", o)
	}
	if n := h.activeAutos(user); n != 1 {
		t.Fatalf("%d entries", n)
	}
}

func TestSectionFutureOccurrenceSkippedBeforeItOpensIsNeverQueued(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.sectionStart()
	section := must(h.s.subscribe(h.ctx(), user, h.bookedLesson(user, start)))
	later := section.Occurrences[1]
	must(h.s.setSkipped(h.ctx(), user, section.ID, later.Start.Time, true))
	h.lesson(lessonOpt{start: start.Add(predictionPeriod)})

	h.runSectionPass()

	if s := h.mySection(user).Occurrences[1].State; s == nil || *s != wire.SportSectionOccurrenceStateSkipped {
		t.Fatalf("state %v", s)
	}
	if n := h.activeAutos(user); n != 1 {
		t.Fatalf("%d entries", n)
	}
	if _, err := h.s.setSkipped(h.ctx(), user, section.ID, later.Start.Add(24*time.Hour), true); sectionErrCode(err) != apierr.InvalidRequestData {
		t.Fatalf("not an occurrence: %v", err)
	}
	if _, err := h.s.setSkipped(h.ctx(), h.owner(), section.ID, later.Start.Time, true); sectionErrCode(err) != apierr.PermissionDenied {
		t.Fatalf("stranger: %v", err)
	}
}

func TestSectionAndManualEntriesTakeTurns(t *testing.T) {
	h := newHarness(t)
	source := h.lesson(lessonOpt{start: h.sectionStart()})
	subscribers := []uuid.UUID{h.owner(), h.owner(), h.owner()}
	for _, u := range subscribers {
		if err := h.syncBookings(u, source); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range subscribers {
		must(h.s.subscribe(h.ctx(), u, source))
	}
	manual := h.owner()
	must(h.s.createAuto(h.ctx(), manual, source))

	want := []uuid.UUID{subscribers[0], manual, subscribers[1], subscribers[2]}
	if got := h.autoQueueOwners(source); !reflect.DeepEqual(got, want) {
		t.Fatalf("queue %v", got)
	}
	var positions, totals []int
	for _, u := range subscribers {
		o := h.mySection(u).Occurrences[0]
		if o.Position == nil || o.Total == nil {
			t.Fatalf("%+v", o)
		}
		positions, totals = append(positions, *o.Position), append(totals, *o.Total)
	}
	if !reflect.DeepEqual(positions, []int{1, 3, 4}) || !reflect.DeepEqual(totals, []int{4, 4, 4}) {
		t.Fatalf("positions %v totals %v", positions, totals)
	}
	if e := must(h.s.autoEntries(h.ctx(), manual)); len(e) != 1 || e[0].Position != 2 {
		t.Fatalf("manual %+v", e)
	}
}

func TestSectionSubscriberTheLimitSkippedIsNotInTheQueue(t *testing.T) {
	h := newHarness(t)
	h.autoSignLimit(1)
	start := h.sectionStart()
	source := h.lesson(lessonOpt{start: start})
	first, blocked, third := h.owner(), h.owner(), h.owner()
	for _, u := range []uuid.UUID{first, blocked, third} {
		if err := h.syncBookings(u, source); err != nil {
			t.Fatal(err)
		}
	}
	h.auto(blocked, h.lesson(lessonOpt{start: start.Add(24 * time.Hour)}), entryOpt{})
	for _, u := range []uuid.UUID{first, blocked, third} {
		must(h.s.subscribe(h.ctx(), u, source))
	}
	manual := h.owner()
	must(h.s.createAuto(h.ctx(), manual, source))

	if got := h.autoQueueOwners(source); !reflect.DeepEqual(got, []uuid.UUID{first, manual, third}) {
		t.Fatalf("queue %v", got)
	}
	s := h.mySection(blocked)
	if st := s.Occurrences[0].State; st == nil || *st != wire.SportSectionOccurrenceStateLimit || s.Occurrences[0].Position != nil {
		t.Fatalf("%+v", s.Occurrences[0])
	}
	if s.Place != 2 {
		t.Fatalf("the skipped subscriber keeps the place in the section queue: %d", s.Place)
	}
}

func TestSectionAttemptsFollowTheAlternatedOrder(t *testing.T) {
	h := newHarness(t)
	start := h.sectionStart()
	source := h.lesson(lessonOpt{start: start})
	subscribers := []uuid.UUID{h.owner(), h.owner()}
	for _, u := range subscribers {
		if err := h.syncBookings(u, source); err != nil {
			t.Fatal(err)
		}
		must(h.s.subscribe(h.ctx(), u, source))
	}
	manual := h.owner()
	must(h.s.createAuto(h.ctx(), manual, source))
	for _, u := range append(slices.Clone(subscribers), manual) {
		h.registerDevice(u, "ANDROID", true)
	}
	target := h.lesson(lessonOpt{start: start.Add(predictionPeriod)})

	// Three places: two attempts for the forecasts, the rest moves to the free queue.
	if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{target: 3}); err != nil {
		t.Fatal(err)
	}

	var attempted []uuid.UUID
	for _, u := range append(slices.Clone(subscribers), manual) {
		if h.count(`SELECT notification_attempts FROM sport_auto_sign_entries WHERE user_id = $1 AND NOT is_cancelled`, u) > 0 {
			attempted = append(attempted, u)
		}
	}
	if !reflect.DeepEqual(attempted, []uuid.UUID{subscribers[0], manual}) {
		t.Fatalf("attempted %v of %v + %v", attempted, subscribers, manual)
	}
}
