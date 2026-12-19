package queue

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of the Kotlin SportAutoSignEntryRepositoryTest: the frozen key round-trips through PostgreSQL and the lookup
// returns exactly the unresolved waiting entries, in creation order. The rule itself is covered by rules_test.go. The
// other auto entry queries of the store are pinned at the end: their filters and order.

var (
	repoPrototypeStart = time.Date(2026, 9, 8, 10, 0, 0, 0, time.FixedZone("", 3*3600))
	repoCreatedAt      = time.Date(2026, 9, 1, 9, 0, 0, 0, time.UTC)
)

// The reference rows of the Kotlin fixture: building 1, section 2, teacher 3, time slot 4.
const (
	repoBuilding = 1
	repoSection  = 2
	repoTeacher  = 3
	repoTimeSlot = 4
)

type repoLessonOpt struct {
	building                  *int64
	noBuilding                bool
	section, teacher, slot    int64
	sectionLevel, lessonLevel int64
	typeID, roomID            int64
	start, end                time.Time
	roomName                  string
}

// repoReferences stores the dictionary rows a lesson refers to; the building has no foreign key and needs none.
func (h *harness) repoReferences() {
	h.exec(`INSERT INTO sport_sections (id, name) VALUES (2, 'Section'), (12, 'Other section') ON CONFLICT DO NOTHING`)
	h.exec(`INSERT INTO sport_teachers (isu, name) VALUES (3, 'Teacher'), (13, 'Other teacher') ON CONFLICT DO NOTHING`)
	h.exec(`INSERT INTO sport_time_slots (id, time_start, time_end) VALUES (4, '10:00', '11:00'), (14, '11:00', '12:00')
		ON CONFLICT DO NOTHING`)
}

// repoLesson stores a catalog lesson with the fixture defaults and reads it back as the catalog port does.
func (h *harness) repoLesson(o repoLessonOpt) ports.SportLesson {
	h.t.Helper()
	h.repoReferences()
	var building *int64
	switch {
	case o.noBuilding:
	case o.building != nil:
		building = o.building
	default:
		b := int64(repoBuilding)
		building = &b
	}
	if o.section == 0 {
		o.section = repoSection
	}
	if o.teacher == 0 {
		o.teacher = repoTeacher
	}
	if o.slot == 0 {
		o.slot = repoTimeSlot
	}
	if o.sectionLevel == 0 {
		o.sectionLevel = 1
	}
	if o.lessonLevel == 0 {
		o.lessonLevel = 1
	}
	if o.typeID == 0 {
		o.typeID = 2
	}
	if o.roomID == 0 {
		o.roomID = 10
	}
	if o.start.IsZero() {
		o.start = repoPrototypeStart
	}
	if o.end.IsZero() {
		o.end = o.start.Add(time.Hour)
	}
	if o.roomName == "" {
		o.roomName = "Room"
	}
	id := h.nextLesson
	h.nextLesson++
	h.exec(`INSERT INTO sport_lessons (id, section_id, section_level, lesson_level, type_id, section_name, time_slot_id,
			building_id, teacher_isu, room_id, room_name, starts_at, ends_at, last_seen_at)
		VALUES ($1, $2, $3, $4, $5, 'Section', $6, $7, $8, $9, $10, $11, $12, $13)`,
		id, o.section, o.sectionLevel, o.lessonLevel, o.typeID, o.slot, building, o.teacher, o.roomID, o.roomName,
		o.start, o.end, repoCreatedAt)
	return must(sqlLessons{h.db}.Lesson(h.ctx(), id))
}

type repoEntryOpt struct {
	status    wire.QueueEntryStatus
	createdAt time.Time
	cancelled bool
	real      *int64
	user      *uuid.UUID
}

// repoEntry stores an auto entry of a new owner straight through the store, the frozen prediction taken from
// prototype as the entity constructor took it.
func (h *harness) repoEntry(prototype ports.SportLesson, o repoEntryOpt) int64 {
	h.t.Helper()
	if o.status == "" {
		o.status = wire.QueueEntryStatusWaiting
	}
	if o.createdAt.IsZero() {
		o.createdAt = repoCreatedAt
	}
	user := h.owner()
	if o.user != nil {
		user = *o.user
	}
	e := &autoEntry{UserID: user, PrototypeLessonID: prototype.ID, RealLessonID: o.real, Pred: predictionOf(prototype),
		entryState: entryState{Status: o.status, Cancelled: o.cancelled, CreatedAt: o.createdAt, MaxAttempts: 10}}
	if err := h.s.st.insertAuto(h.ctx(), e); err != nil {
		h.t.Fatal(err)
	}
	return e.ID
}

// repoCandidates looks up the catalog lesson a default prototype predicts: same identity, two weeks later.
func (h *harness) repoCandidates(building *int64, roomID int64) []int64 {
	h.t.Helper()
	predicted := ports.SportLesson{SectionID: repoSection, SectionLevel: 1, LessonLevel: 1, TypeID: 2,
		TimeSlotID: repoTimeSlot, BuildingID: building, TeacherISU: repoTeacher, RoomID: roomID,
		Start: repoPrototypeStart.Add(predictionPeriod), End: repoPrototypeStart.Add(time.Hour + predictionPeriod)}
	key := lessonMatchKey(predicted)
	if key == nil {
		return nil
	}
	var ids []int64
	for _, c := range must(h.s.st.unresolvedCandidates(h.ctx(), *key)) {
		ids = append(ids, c.EntryID)
	}
	return ids
}

func (h *harness) repoDefaultCandidates() []int64 { return h.repoCandidates(ruleInt(repoBuilding), 10) }

func TestRepositoryOnlyUncancelledUnresolvedWaitingInCreationOrder(t *testing.T) {
	h := newHarness(t)
	prototype := h.repoLesson(repoLessonOpt{})
	newer := h.repoEntry(prototype, repoEntryOpt{createdAt: repoCreatedAt.Add(2 * time.Second)})
	older := h.repoEntry(prototype, repoEntryOpt{})
	h.repoEntry(prototype, repoEntryOpt{createdAt: repoCreatedAt.Add(-time.Second), cancelled: true})
	for _, s := range []wire.QueueEntryStatus{wire.QueueEntryStatusNotified, wire.QueueEntryStatusGaveUpNotifying,
		wire.QueueEntryStatusSatisfied, wire.QueueEntryStatusExpired} {
		h.repoEntry(prototype, repoEntryOpt{status: s, createdAt: repoCreatedAt.Add(-3 * time.Second)})
	}
	if got := h.repoDefaultCandidates(); !slices.Equal(got, []int64{older, newer}) {
		t.Fatalf("%v, want %v", got, []int64{older, newer})
	}
}

// Equal creation times fall back to the id.
func TestRepositoryCreationTiesKeepIDOrder(t *testing.T) {
	h := newHarness(t)
	prototype := h.repoLesson(repoLessonOpt{})
	first := h.repoEntry(prototype, repoEntryOpt{})
	second := h.repoEntry(prototype, repoEntryOpt{})
	if got := h.repoDefaultCandidates(); !slices.Equal(got, []int64{first, second}) {
		t.Fatalf("%v", got)
	}
}

func TestRepositoryEntryBoundToARealLessonIsNoCandidate(t *testing.T) {
	h := newHarness(t)
	prototype := h.repoLesson(repoLessonOpt{})
	unresolved := h.repoEntry(prototype, repoEntryOpt{})
	h.repoEntry(prototype, repoEntryOpt{real: &prototype.ID})
	if got := h.repoDefaultCandidates(); !slices.Equal(got, []int64{unresolved}) {
		t.Fatalf("%v", got)
	}
}

func TestRepositoryEveryLessonCriterionMustMatch(t *testing.T) {
	criteria := map[string]repoLessonOpt{
		"building":      {building: ruleInt(11)},
		"room":          {roomID: 99},
		"section":       {section: 12},
		"teacher":       {teacher: 13},
		"time slot":     {slot: 14},
		"section level": {sectionLevel: 2},
		"lesson level":  {lessonLevel: 2},
		"type":          {typeID: 5},
		"start":         {start: repoPrototypeStart.Add(time.Minute)},
		"end":           {end: repoPrototypeStart.Add(time.Hour + time.Second)},
	}
	h := newHarness(t)
	for name, o := range criteria {
		h.repoEntry(h.repoLesson(o), repoEntryOpt{})
		if got := h.repoDefaultCandidates(); len(got) != 0 {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestRepositoryRenamingTheSameRoomDoesNotPreventMatching(t *testing.T) {
	h := newHarness(t)
	entry := h.repoEntry(h.repoLesson(repoLessonOpt{roomName: "Renamed room"}), repoEntryOpt{})
	if got := h.repoDefaultCandidates(); !slices.Equal(got, []int64{entry}) {
		t.Fatalf("%v", got)
	}
}

func TestRepositoryPrototypeOffsetByAnotherIntervalIsADifferentLesson(t *testing.T) {
	h := newHarness(t)
	week := 7 * 24 * time.Hour
	h.repoEntry(h.repoLesson(repoLessonOpt{start: repoPrototypeStart.Add(week)}), repoEntryOpt{})
	h.repoEntry(h.repoLesson(repoLessonOpt{start: repoPrototypeStart.Add(-2 * week)}), repoEntryOpt{})
	if got := h.repoDefaultCandidates(); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

func TestRepositorySameMomentInAnotherOffsetStillMatches(t *testing.T) {
	h := newHarness(t)
	shifted := repoPrototypeStart.UTC()
	entry := h.repoEntry(h.repoLesson(repoLessonOpt{start: shifted, end: shifted.Add(time.Hour)}), repoEntryOpt{})
	if got := h.repoDefaultCandidates(); !slices.Equal(got, []int64{entry}) {
		t.Fatalf("%v", got)
	}
}

func TestRepositoryVenueThatProvesNothingIsStoredWithoutAKey(t *testing.T) {
	h := newHarness(t)
	h.repoEntry(h.repoLesson(repoLessonOpt{building: ruleInt(0), roomID: 10}), repoEntryOpt{})
	h.repoEntry(h.repoLesson(repoLessonOpt{noBuilding: true, roomID: 10}), repoEntryOpt{})
	h.repoEntry(h.repoLesson(repoLessonOpt{building: ruleInt(1), roomID: -1}), repoEntryOpt{})
	matchable := h.repoEntry(h.repoLesson(repoLessonOpt{}), repoEntryOpt{})

	rows, err := h.db.Pool().Query(h.ctx(), `SELECT match_key FROM sport_auto_sign_entries ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var keys []*string
	for rows.Next() {
		var k *string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k)
	}
	rows.Close()
	if len(keys) != 4 || keys[0] != nil || keys[1] != nil || keys[2] != nil || keys[3] == nil {
		t.Fatalf("stored keys %v", keys)
	}
	// The stored key is the frozen forecast, two weeks after the prototype, as the Kotlin image writes it.
	if *keys[3] != "2|3|b1|10|1|1|2|4|1790060400000|1790064000000" {
		t.Fatalf("stored key %s", *keys[3])
	}
	if got := h.repoDefaultCandidates(); !slices.Equal(got, []int64{matchable}) {
		t.Fatalf("%v", got)
	}
	if got := h.repoCandidates(ruleInt(0), 10); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

func TestRepositoryExplicitOnlineMatchesNullOrMinusOneVenue(t *testing.T) {
	h := newHarness(t)
	online := h.repoEntry(h.repoLesson(repoLessonOpt{noBuilding: true, roomID: -1}), repoEntryOpt{})
	alternate := h.repoEntry(h.repoLesson(repoLessonOpt{building: ruleInt(-1), roomID: -1}), repoEntryOpt{})
	h.repoEntry(h.repoLesson(repoLessonOpt{}), repoEntryOpt{})
	want := []int64{online, alternate}
	if got := h.repoCandidates(nil, -1); !slices.Equal(got, want) {
		t.Fatalf("null building: %v", got)
	}
	if got := h.repoCandidates(ruleInt(-1), -1); !slices.Equal(got, want) {
		t.Fatalf("building -1: %v", got)
	}
}

func TestRepositoryExternalVenueNeedsExactRoomAndVenue(t *testing.T) {
	h := newHarness(t)
	external := h.repoEntry(h.repoLesson(repoLessonOpt{building: ruleInt(335), roomID: 20013}), repoEntryOpt{})
	h.repoEntry(h.repoLesson(repoLessonOpt{building: ruleInt(493), roomID: 20013}), repoEntryOpt{})
	h.repoEntry(h.repoLesson(repoLessonOpt{building: ruleInt(335), roomID: 21765}), repoEntryOpt{})
	if got := h.repoCandidates(ruleInt(335), 20013); !slices.Equal(got, []int64{external}) {
		t.Fatalf("%v", got)
	}
}

// The frozen prediction reads back exactly as it was written, the dates as instants.
func TestRepositoryPredictionRoundTrips(t *testing.T) {
	h := newHarness(t)
	prototype := h.repoLesson(repoLessonOpt{building: ruleInt(335), roomID: 20013})
	id := h.repoEntry(prototype, repoEntryOpt{})
	got, want := h.findAuto(id).Pred, predictionOf(prototype)
	if got.MatchKey == nil || *got.MatchKey != *want.MatchKey || !got.Start.Equal(want.Start) ||
		!got.PredictedEnd.Equal(want.PredictedEnd) || got.Start.Location() != time.UTC || *got.BuildingID != 335 ||
		got.RoomName != "Room" || got.TeacherName != "Teacher" || got.SectionName != "Section" {
		t.Fatalf("%+v\n%+v", got, want)
	}
}

func repoIDs(entries []autoEntry) []int64 {
	ids := make([]int64, len(entries))
	for i, e := range entries {
		ids[i] = e.ID
	}
	return ids
}

func repoCandidateIDs(cs []candidate) []int64 {
	ids := make([]int64, len(cs))
	for i, c := range cs {
		ids[i] = c.EntryID
	}
	return ids
}

// recentAuto: the user's entries whose predicted lesson starts at or after the cutoff, not cancelled, newest first
// with the id breaking ties.
func TestRepositoryRecentAutoFilterAndOrder(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	prototype := h.repoLesson(repoLessonOpt{})
	other := h.repoLesson(repoLessonOpt{roomID: 11})
	third := h.repoLesson(repoLessonOpt{roomID: 12})
	older := h.repoEntry(prototype, repoEntryOpt{user: &user, status: wire.QueueEntryStatusSatisfied})
	tieA := h.repoEntry(other, repoEntryOpt{user: &user, createdAt: repoCreatedAt.Add(time.Second)})
	tieB := h.repoEntry(third, repoEntryOpt{user: &user, createdAt: repoCreatedAt.Add(time.Second)})
	h.repoEntry(prototype, repoEntryOpt{user: &user, cancelled: true})
	h.repoEntry(prototype, repoEntryOpt{})

	predicted := repoPrototypeStart.Add(predictionPeriod)
	if got := repoIDs(must(h.s.st.recentAuto(h.ctx(), user, predicted))); !slices.Equal(got, []int64{tieB, tieA, older}) {
		t.Fatalf("at the start %v", got)
	}
	if got := must(h.s.st.recentAuto(h.ctx(), user, predicted.Add(time.Millisecond))); len(got) != 0 {
		t.Fatalf("after the start %v", repoIDs(got))
	}
}

// autoByPrototypes: the given prototypes and statuses, not cancelled, FIFO.
func TestRepositoryAutoByPrototypesFilterAndOrder(t *testing.T) {
	h := newHarness(t)
	a := h.repoLesson(repoLessonOpt{})
	b := h.repoLesson(repoLessonOpt{roomID: 11})
	c := h.repoLesson(repoLessonOpt{roomID: 12})
	late := h.repoEntry(a, repoEntryOpt{createdAt: repoCreatedAt.Add(time.Minute)})
	notified := h.repoEntry(b, repoEntryOpt{status: wire.QueueEntryStatusNotified})
	early := h.repoEntry(a, repoEntryOpt{createdAt: repoCreatedAt.Add(-time.Minute)})
	h.repoEntry(a, repoEntryOpt{status: wire.QueueEntryStatusSatisfied})
	h.repoEntry(a, repoEntryOpt{cancelled: true})
	h.repoEntry(c, repoEntryOpt{})

	got := repoIDs(must(h.s.st.autoByPrototypes(h.ctx(), []int64{a.ID, b.ID}, notifiableStatuses)))
	if !slices.Equal(got, []int64{early, notified, late}) {
		t.Fatalf("%v", got)
	}
	if got := must(h.s.st.autoByPrototypes(h.ctx(), nil, notifiableStatuses)); got != nil {
		t.Fatalf("no prototypes %v", got)
	}
}

// boundCandidates: bound to the lesson, waiting or notified, not cancelled, FIFO. notCancelledAutoByRealLesson: the
// owner's bound entries in any status.
func TestRepositoryBoundEntriesFilterAndOrder(t *testing.T) {
	h := newHarness(t)
	prototype := h.repoLesson(repoLessonOpt{})
	real := h.repoLesson(repoLessonOpt{start: repoPrototypeStart.Add(predictionPeriod)})
	other := h.repoLesson(repoLessonOpt{roomID: 11})
	user := h.owner()
	notified := h.repoEntry(prototype, repoEntryOpt{real: &real.ID, status: wire.QueueEntryStatusNotified,
		createdAt: repoCreatedAt.Add(time.Second)})
	waiting := h.repoEntry(prototype, repoEntryOpt{real: &real.ID})
	satisfied := h.repoEntry(prototype, repoEntryOpt{user: &user, real: &real.ID, status: wire.QueueEntryStatusSatisfied})
	h.repoEntry(prototype, repoEntryOpt{real: &real.ID, cancelled: true})
	h.repoEntry(prototype, repoEntryOpt{real: &other.ID})
	h.repoEntry(prototype, repoEntryOpt{})

	if got := repoCandidateIDs(must(h.s.st.boundCandidates(h.ctx(), []int64{real.ID}))[real.ID]); !slices.Equal(got, []int64{waiting, notified}) {
		t.Fatalf("%v", got)
	}
	if got := repoIDs(must(h.s.st.notCancelledAutoByRealLesson(h.ctx(), user, real.ID))); !slices.Equal(got, []int64{satisfied}) {
		t.Fatalf("%v", got)
	}
}

// expiredAutoCandidates: waiting or notified, not cancelled, predicted end at or before the cutoff, FIFO.
func TestRepositoryExpiredAutoCandidatesFilterAndOrder(t *testing.T) {
	h := newHarness(t)
	early := h.repoLesson(repoLessonOpt{})
	later := h.repoLesson(repoLessonOpt{start: repoPrototypeStart.Add(time.Hour)})
	second := h.repoEntry(early, repoEntryOpt{status: wire.QueueEntryStatusNotified, createdAt: repoCreatedAt.Add(time.Second)})
	first := h.repoEntry(early, repoEntryOpt{})
	h.repoEntry(early, repoEntryOpt{status: wire.QueueEntryStatusGaveUpNotifying})
	h.repoEntry(early, repoEntryOpt{cancelled: true})
	h.repoEntry(later, repoEntryOpt{})

	cutoff := repoPrototypeStart.Add(time.Hour + predictionPeriod)
	if got := repoCandidateIDs(must(h.s.st.expiredAutoCandidates(h.ctx(), cutoff))); !slices.Equal(got, []int64{first, second}) {
		t.Fatalf("%v", got)
	}
	if got := must(h.s.st.expiredAutoCandidates(h.ctx(), cutoff.Add(-time.Millisecond))); len(got) != 0 {
		t.Fatalf("before the end %v", got)
	}
}

// currentAutoQueues: waiting or notified, not cancelled, grouped by prototype and real lesson, unbound first.
func TestRepositoryCurrentAutoQueues(t *testing.T) {
	h := newHarness(t)
	a := h.repoLesson(repoLessonOpt{})
	b := h.repoLesson(repoLessonOpt{roomID: 11})
	real := h.repoLesson(repoLessonOpt{start: repoPrototypeStart.Add(predictionPeriod)})
	h.repoEntry(b, repoEntryOpt{})
	h.repoEntry(a, repoEntryOpt{real: &real.ID, status: wire.QueueEntryStatusNotified})
	h.repoEntry(a, repoEntryOpt{})
	h.repoEntry(a, repoEntryOpt{})
	h.repoEntry(a, repoEntryOpt{cancelled: true})
	h.repoEntry(a, repoEntryOpt{status: wire.QueueEntryStatusExpired})

	got := must(h.s.st.currentAutoQueues(h.ctx()))
	type row struct {
		lesson, total int64
		real          int64
	}
	var rows []row
	for _, q := range got {
		r := row{lesson: q.LessonID, total: int64(q.Total)}
		if q.RealLessonID != nil {
			r.real = *q.RealLessonID
		}
		if q.Type != wire.SportQueueTypeAuto {
			t.Fatalf("type %v", q.Type)
		}
		rows = append(rows, r)
	}
	want := []row{{a.ID, 2, 0}, {a.ID, 1, real.ID}, {b.ID, 1, 0}}
	if !slices.Equal(rows, want) {
		t.Fatalf("%v, want %v", rows, want)
	}
	if n := must(h.s.st.countActiveAuto(h.ctx())); n != 4 {
		t.Fatalf("active %d", n)
	}
}
