package queue

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Ports of the Kotlin SportPredictionSnapshotTest: an auto entry freezes its forecast when it is created, so catalog
// and dictionary updates never retarget it. Kotlin drove the updates through the catalog's applySnapshot; the queue
// has no catalog, so these tests write the rows the catalog would write (names already trimmed, as it stores them).

// predReference is the id of the changed dictionary rows; the harness lessons refer to 980001.
const predReference = 980002

type predFixture struct {
	owner           uuid.UUID
	prototype, real int64
	start, end      time.Time
	candidate       candidate
}

// predForecast is an owner whose auto entry forecasts real, a lesson three hours from now, from its prototype two
// weeks earlier; the owner has a delivery target.
func (h *harness) predForecast(realRoom int64) predFixture {
	h.t.Helper()
	owner := h.owner()
	start := h.now().Add(3 * time.Hour)
	end := start.Add(time.Hour)
	prototype := h.lesson(lessonOpt{start: start.Add(-predictionPeriod), end: end.Add(-predictionPeriod)})
	real := h.lesson(lessonOpt{start: start, end: end, roomID: realRoom})
	c := h.auto(owner, prototype, entryOpt{})
	h.registerDevice(owner, "ANDROID", true)
	return predFixture{owner, prototype, real, start, end, c}
}

// predChangedReferences stores the dictionary rows of predReference, as a catalog filters refresh does.
func (h *harness) predChangedReferences() {
	h.exec(`INSERT INTO sport_sections (id, name) VALUES ($1, 'Changed section') ON CONFLICT DO NOTHING`, predReference)
	h.exec(`INSERT INTO sport_buildings (id, name) VALUES ($1, 'Changed building') ON CONFLICT DO NOTHING`, predReference)
	h.exec(`INSERT INTO sport_teachers (isu, name) VALUES ($1, 'Changed teacher') ON CONFLICT DO NOTHING`, predReference)
	h.exec(`INSERT INTO sport_time_slots (id, time_start, time_end) VALUES ($1, '12:00', '13:00') ON CONFLICT DO NOTHING`,
		predReference)
}

func TestPredictionCatalogUpdatesPreserveOldTargetWhileNewEntryCapturesNewValues(t *testing.T) {
	h := newHarness(t)
	f := h.predForecast(10)
	if must(h.s.prepareAuto(h.ctx(), f.candidate, f.real, true)) == nil {
		t.Fatal("no reservation")
	}
	original := must(h.s.autoEntries(h.ctx(), f.owner))[0].TargetLesson
	originalPred := h.findAuto(f.candidate.EntryID).Pred

	// The original references are renamed; the prototype moves to new references, dates, levels and room.
	h.exec(`UPDATE sport_teachers SET name = 'Renamed original teacher' WHERE isu = 980001`)
	h.exec(`UPDATE sport_sections SET name = 'Renamed original section' WHERE id = 980001`)
	h.predChangedReferences()
	changedStart := f.start.Add(-predictionPeriod + time.Hour)
	changedEnd := f.end.Add(-predictionPeriod + 2*time.Hour)
	// The padded labels stand for the My ITMO values: the snapshot trims what it freezes.
	h.exec(`UPDATE sport_lessons SET section_id = $2, building_id = $2, teacher_isu = $2, time_slot_id = $2,
			section_name = ' Changed section ', section_level = 2, lesson_level = 3, room_id = 25,
			room_name = ' Changed room ', starts_at = $3, ends_at = $4
		WHERE id = $1`, f.prototype, predReference, changedStart, changedEnd)
	h.exec(`UPDATE sport_lessons SET room_name = 'Current actual room' WHERE id = $1`, f.real)

	old := must(h.s.autoEntries(h.ctx(), f.owner))
	if len(old) != 1 || !reflect.DeepEqual(old[0].TargetLesson, original) {
		t.Fatalf("target changed: %+v\nwas %+v", old, original)
	}
	if got := h.findAuto(f.candidate.EntryID).Pred; !reflect.DeepEqual(got, originalPred) {
		t.Fatalf("snapshot columns changed: %+v\nwas %+v", got, originalPred)
	}
	actual := old[0].RealLesson
	if actual == nil || actual.ID != f.real || actual.RoomName != "Current actual room" ||
		actual.TeacherFio != "Renamed original teacher" {
		t.Fatalf("real %+v", actual)
	}

	created := must(h.s.createAuto(h.ctx(), h.owner(), f.prototype))
	target := created.TargetLesson
	if target.ID != f.prototype || target.SectionID != predReference || target.BuildingID == nil ||
		*target.BuildingID != predReference || target.TeacherISU != predReference || target.TimeSlotID != predReference ||
		target.SectionName != "Changed section" || target.TeacherFio != "Changed teacher" ||
		target.RoomName != "Changed room" || target.SectionLevel != 2 || target.Level != 3 ||
		target.TypeID != repeatingTypeID || !target.Start.Equal(changedStart) || !target.End.Equal(changedEnd) {
		t.Fatalf("new target %+v", target)
	}
	if n := h.count(`SELECT target_room_id FROM sport_auto_sign_entries WHERE id = $1`, created.ID); n != 25 {
		t.Fatalf("target room %d", n)
	}
}

func TestPredictionMatchingAndVisibilitySurviveThePrototypeMovingAway(t *testing.T) {
	h := newHarness(t)
	f := h.predForecast(10)
	shifted := f.start.Add(-4 * predictionPeriod)
	h.exec(`UPDATE sport_lessons SET starts_at = $2, ends_at = $3, room_id = 999 WHERE id = $1`,
		f.prototype, shifted, shifted.Add(time.Hour))

	if got := h.unresolvedCandidate(f.real, f.candidate.EntryID); got != f.candidate {
		t.Fatalf("%+v", got)
	}
	var ids []int64
	for _, e := range must(h.s.autoEntries(h.ctx(), f.owner)) {
		ids = append(ids, e.ID)
	}
	if !slices.Equal(ids, []int64{f.candidate.EntryID}) {
		t.Fatalf("visible %v", ids)
	}
	if must(h.s.prepareAuto(h.ctx(), f.candidate, f.real, true)) == nil {
		t.Fatal("no reservation")
	}
	if got := h.realLesson(f.candidate); got == nil || *got != f.real {
		t.Fatalf("real %v", got)
	}
}

func TestPredictionMovingThePrototypeLaterCannotExtendTheDeadline(t *testing.T) {
	h := newHarness(t)
	f := h.predForecast(10)
	later := f.start.Add(4 * predictionPeriod)
	h.exec(`UPDATE sport_lessons SET starts_at = $2, ends_at = $3 WHERE id = $1`, f.prototype, later, later.Add(time.Hour))
	h.clock.Set(f.end)

	if !slices.Contains(must(h.s.st.expiredAutoCandidates(h.ctx(), h.now())), f.candidate) {
		t.Fatal("not an expired candidate")
	}
	if err := h.s.expireAuto(h.ctx(), f.candidate); err != nil {
		t.Fatal(err)
	}
	if s := h.status(autoTable, f.candidate); s != "EXPIRED" {
		t.Fatalf("status %s", s)
	}
	if at := h.timestamp(autoTable, f.candidate, "expired_at"); at == nil || !at.Equal(f.end) {
		t.Fatalf("expired at %v", at)
	}
}

func TestPredictionChangedActualCriteriaSuppressBoundRetriesAndNeverRetarget(t *testing.T) {
	changes := map[string]string{
		"building":  `building_id = 980002`,
		"room":      `room_id = 99`,
		"teacher":   `teacher_isu = 980002`,
		"time slot": `time_slot_id = 980002`,
		"start":     `starts_at = starts_at + interval '1 second'`,
		"end":       `ends_at = ends_at + interval '1 second'`,
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			f := h.predForecast(10)
			in := must(h.s.prepareAuto(h.ctx(), f.candidate, f.real, true))
			if in == nil {
				t.Fatal("no reservation")
			}
			h.predChangedReferences()
			h.exec(`UPDATE sport_lessons SET `+change+` WHERE id = $1`, f.real)
			h.clock.Advance(debounce)

			if must(h.s.prepareAuto(h.ctx(), f.candidate, f.real, false)) != nil {
				t.Fatal("a retry was reserved for a changed lesson")
			}
			if must(h.s.isIntentCurrent(h.ctx(), in)) {
				t.Fatal("the intent is still current")
			}
			if err := h.s.deliver(h.ctx(), in); err != nil {
				t.Fatal(err)
			}
			if len(h.push.all()) != 0 || len(h.events.all()) != 0 {
				t.Fatalf("delivered %v %v", h.push.all(), h.events.all())
			}

			// A lesson that now matches the forecast does not take a bound entry over.
			alternative := h.lesson(lessonOpt{start: f.start, end: f.end})
			if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{alternative: 2}); err != nil {
				t.Fatal(err)
			}
			if got := h.realLesson(f.candidate); got == nil || *got != f.real {
				t.Fatalf("real %v", got)
			}
			if h.attempts(autoTable, f.candidate) != 1 || h.status(autoTable, f.candidate) != "NOTIFIED" {
				t.Fatalf("%s %d", h.status(autoTable, f.candidate), h.attempts(autoTable, f.candidate))
			}
			entries := must(h.s.autoEntries(h.ctx(), f.owner))
			if len(entries) != 1 || entries[0].RealLesson == nil || entries[0].RealLesson.ID != f.real {
				t.Fatalf("%+v", entries)
			}
		})
	}
}

func TestPredictionCorrectedKnownLessonResolvesAWaitingForecast(t *testing.T) {
	h := newHarness(t)
	f := h.predForecast(99)
	key := lessonMatchKey(must(sqlLessons{h.db}.Lesson(h.ctx(), f.real)))
	if key == nil || len(must(h.s.st.unresolvedCandidates(h.ctx(), *key))) != 0 {
		t.Fatal("room 99 must not match")
	}

	h.exec(`UPDATE sport_lessons SET room_id = 10 WHERE id = $1`, f.real)
	if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{f.real: 2}); err != nil {
		t.Fatal(err)
	}
	if got := h.realLesson(f.candidate); got == nil || *got != f.real {
		t.Fatalf("real %v", got)
	}
	if h.status(autoTable, f.candidate) != "NOTIFIED" || h.attempts(autoTable, f.candidate) != 1 {
		t.Fatalf("%s %d", h.status(autoTable, f.candidate), h.attempts(autoTable, f.candidate))
	}
	if sent := h.push.all(); len(sent) != 1 || sent[0].UserID != f.owner {
		t.Fatalf("sent %+v", sent)
	}
}

func TestPredictionBookedForecastIsBoundSatisfiedWithoutSpendingTheSlot(t *testing.T) {
	h := newHarness(t)
	f := h.predForecast(10)
	if err := h.syncBookings(f.owner, f.real); err != nil {
		t.Fatal(err)
	}
	if h.status(autoTable, f.candidate) != "WAITING" || h.realLesson(f.candidate) != nil {
		t.Fatal("an unbound forecast changed on sync")
	}
	waitingOwner := h.owner()
	waiting := h.auto(waitingOwner, f.prototype, entryOpt{})
	h.registerDevice(waitingOwner, "ANDROID", true)

	if err := h.s.reconcileForecasts(h.ctx(), map[int64]int64{f.real: 2}); err != nil {
		t.Fatal(err)
	}
	if h.status(autoTable, f.candidate) != "SATISFIED" || h.attempts(autoTable, f.candidate) != 0 {
		t.Fatalf("%s %d", h.status(autoTable, f.candidate), h.attempts(autoTable, f.candidate))
	}
	if got := h.realLesson(f.candidate); got == nil || *got != f.real {
		t.Fatalf("real %v", got)
	}
	if at := h.timestamp(autoTable, f.candidate, "satisfied_at"); at == nil || !at.Equal(h.now()) {
		t.Fatalf("satisfied at %v", at)
	}
	if h.status(autoTable, waiting) != "NOTIFIED" || h.attempts(autoTable, waiting) != 1 {
		t.Fatalf("waiting %s %d", h.status(autoTable, waiting), h.attempts(autoTable, waiting))
	}
	if sent := h.push.all(); len(sent) != 1 || sent[0].UserID != waitingOwner {
		t.Fatalf("sent %+v", sent)
	}
}

func TestPredictionDeliveryRefusesAConfirmedBookingWithANotifiedRow(t *testing.T) {
	h := newHarness(t)
	f := h.predForecast(10)
	in := must(h.s.prepareAuto(h.ctx(), f.candidate, f.real, true))
	if in == nil {
		t.Fatal("no reservation")
	}
	h.book(f.owner, f.real)
	if h.status(autoTable, f.candidate) != "NOTIFIED" {
		t.Fatal("the booking alone changed the entry")
	}
	if err := h.s.deliver(h.ctx(), in); err != nil {
		t.Fatal(err)
	}
	if len(h.push.all()) != 0 || h.attempts(autoTable, f.candidate) != 1 {
		t.Fatalf("sent %v, attempts %d", h.push.all(), h.attempts(autoTable, f.candidate))
	}
}
