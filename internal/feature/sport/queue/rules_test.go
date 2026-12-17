package queue

import (
	"strings"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of the Kotlin SportQueueRulesTest: the forecast rule has exactly one definition, so one suite covers it
// everywhere it is applied. Every field that takes part in matching is mutated; a field dropped from the key fails a
// case. The key text is stored and shared with the Kotlin image, so the exact strings are pinned as well.

var rulesPrototypeStart = time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)

const rulesTwoWeeks = 14 * 24 * time.Hour

// ruleLesson is the Kotlin fixture lesson: the defaults, then mutate adjusts what a case varies.
func ruleLesson(id int64, mutate ...func(*ports.SportLesson)) ports.SportLesson {
	building := int64(3)
	l := ports.SportLesson{
		ID: id, SectionID: 1, SectionName: "Section", SectionLevel: 1, LessonLevel: 2, TypeID: 2,
		TimeSlotID: 6, TimeSlotStart: "10:00", TimeSlotEnd: "11:30", BuildingID: &building, TeacherISU: 7,
		TeacherName: "Teacher", RoomID: 4, RoomName: "Room",
		Start: rulesPrototypeStart, End: rulesPrototypeStart.Add(time.Hour), LastSeenAt: time.Unix(0, 0).UTC(),
	}
	for _, m := range mutate {
		m(&l)
	}
	return l
}

// at moves the lesson to start, keeping its duration.
func ruleAt(start time.Time) func(*ports.SportLesson) {
	return func(l *ports.SportLesson) {
		d := l.End.Sub(l.Start)
		l.Start, l.End = start, start.Add(d)
	}
}

func ruleLasting(minutes int) func(*ports.SportLesson) {
	return func(l *ports.SportLesson) { l.End = l.Start.Add(time.Duration(minutes) * time.Minute) }
}

func ruleVenue(building *int64, room int64) func(*ports.SportLesson) {
	return func(l *ports.SportLesson) { l.BuildingID, l.RoomID = building, room }
}

func ruleInt(v int64) *int64 { return &v }

func ruleKeyText(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

func TestRulesForecastMatchesTheLessonExactlyTwoWeeksLater(t *testing.T) {
	p := predictionOf(ruleLesson(1))
	if !p.matches(ruleLesson(2, ruleAt(rulesPrototypeStart.Add(rulesTwoWeeks)))) {
		t.Fatal("two weeks later must match")
	}
}

func TestRulesLessonOneWeekAwayIsADifferentLesson(t *testing.T) {
	p := predictionOf(ruleLesson(1))
	for _, weeks := range []int{1, 3, 0} {
		if p.matches(ruleLesson(2, ruleAt(rulesPrototypeStart.Add(time.Duration(weeks)*7*24*time.Hour)))) {
			t.Fatalf("%d weeks matched", weeks)
		}
	}
}

func TestRulesEveryMatchedFieldSeparatesAForecast(t *testing.T) {
	p := predictionOf(ruleLesson(1))
	target := ruleAt(rulesPrototypeStart.Add(rulesTwoWeeks))
	divergences := map[string]ports.SportLesson{
		"sectionId":    ruleLesson(2, target, func(l *ports.SportLesson) { l.SectionID = 99 }),
		"sectionLevel": ruleLesson(2, target, func(l *ports.SportLesson) { l.SectionLevel = 99 }),
		"lessonLevel":  ruleLesson(2, target, func(l *ports.SportLesson) { l.LessonLevel = 99 }),
		"typeId":       ruleLesson(2, target, func(l *ports.SportLesson) { l.TypeID = 99 }),
		"timeSlotId":   ruleLesson(2, target, func(l *ports.SportLesson) { l.TimeSlotID = 99 }),
		"buildingId":   ruleLesson(2, target, ruleVenue(ruleInt(99), 4)),
		"teacherIsu":   ruleLesson(2, target, func(l *ports.SportLesson) { l.TeacherISU = 99 }),
		"roomId":       ruleLesson(2, target, ruleVenue(ruleInt(3), 99)),
		"end":          ruleLesson(2, target, ruleLasting(90)),
	}
	for field, diverged := range divergences {
		if p.matches(diverged) {
			t.Errorf("%s must separate two lessons", field)
		}
	}
}

func TestRulesSlotIsTheLessonsEveryTwoWeeks(t *testing.T) {
	first := ruleLesson(1)
	slot := slotKey(first)
	if slot == nil {
		t.Fatal("no slot")
	}
	week := 7 * 24 * time.Hour
	for _, weeks := range []int{2, 4, -2, 26} {
		if got := slotKey(ruleLesson(2, ruleAt(rulesPrototypeStart.Add(time.Duration(weeks)*week)))); got == nil || *got != *slot {
			t.Errorf("%d weeks: %s != %s", weeks, ruleKeyText(got), *slot)
		}
	}
	for _, weeks := range []int{1, 3} {
		if got := slotKey(ruleLesson(2, ruleAt(rulesPrototypeStart.Add(time.Duration(weeks)*week)))); got != nil && *got == *slot {
			t.Errorf("%d weeks share the slot", weeks)
		}
	}
	for name, other := range map[string]ports.SportLesson{
		"an hour later": ruleLesson(2, ruleAt(rulesPrototypeStart.Add(time.Hour))),
		"longer":        ruleLesson(2, ruleLasting(90)),
		"another room":  ruleLesson(2, ruleVenue(ruleInt(3), 99)),
	} {
		if got := slotKey(other); got != nil && *got == *slot {
			t.Errorf("%s shares the slot", name)
		}
	}
	if got := slotKey(ruleLesson(2, ruleVenue(ruleInt(0), 4))); got != nil {
		t.Errorf("building 0 has slot %s", *got)
	}
	if !predictionOf(first).matches(ruleLesson(2, ruleAt(rulesPrototypeStart.Add(rulesTwoWeeks)))) {
		t.Error("the next lesson of the slot must match the forecast")
	}
}

func TestRulesOnlyATimetableLessonForecastsARepeat(t *testing.T) {
	for _, typeID := range []int64{1, 5, 8} {
		other := ruleLesson(1, func(l *ports.SportLesson) { l.TypeID = typeID })
		if lessonMatchKey(other) != nil || slotKey(other) != nil || predictionOf(other).MatchKey != nil {
			t.Errorf("type %d has a key", typeID)
		}
		later := ruleLesson(2, ruleAt(rulesPrototypeStart.Add(rulesTwoWeeks)), func(l *ports.SportLesson) { l.TypeID = typeID })
		// The same type two weeks later is still no repeat.
		if predictionOf(other).matches(later) {
			t.Errorf("type %d matched", typeID)
		}
	}
	if lessonMatchKey(ruleLesson(1, func(l *ports.SportLesson) { l.TypeID = repeatingTypeID })) == nil {
		t.Error("the repeating type has no key")
	}
}

func TestRulesLabelsNeverTakePartInMatching(t *testing.T) {
	p := predictionOf(ruleLesson(1))
	renamed := ruleLesson(2, ruleAt(rulesPrototypeStart.Add(rulesTwoWeeks)), func(l *ports.SportLesson) {
		l.SectionName, l.RoomName, l.TeacherName = "Renamed", "Elsewhere", "Someone else"
	})
	if !p.matches(renamed) {
		t.Fatal("labels took part in matching")
	}
}

func TestRulesOneMomentInTwoOffsetsIsOneKey(t *testing.T) {
	utcKey := lessonMatchKey(ruleLesson(1))
	moscowKey := lessonMatchKey(ruleLesson(1, ruleAt(rulesPrototypeStart.In(clock.Moscow))))
	if utcKey == nil || moscowKey == nil || *utcKey != *moscowKey {
		t.Fatalf("%s != %s", ruleKeyText(utcKey), ruleKeyText(moscowKey))
	}
}

func TestRulesExplicitlyOnlineMatchesOnlyOnline(t *testing.T) {
	online := predictionOf(ruleLesson(1, ruleVenue(nil, -1)))
	target := ruleAt(rulesPrototypeStart.Add(rulesTwoWeeks))
	if online.MatchKey == nil {
		t.Fatal("online has no key")
	}
	if !online.matches(ruleLesson(2, target, ruleVenue(ruleInt(-1), -1))) {
		t.Error("building -1 room -1 must be online too")
	}
	if online.matches(ruleLesson(2, target, ruleVenue(ruleInt(3), 4))) {
		t.Error("an offline room matched online")
	}
}

func TestRulesVenueThatProvesNothingHasNoKey(t *testing.T) {
	unusable := []ports.SportLesson{
		ruleLesson(1, ruleVenue(nil, 4)),
		ruleLesson(1, ruleVenue(ruleInt(0), 4)),
		ruleLesson(1, ruleVenue(ruleInt(3), 0)),
		ruleLesson(1, ruleVenue(ruleInt(3), -1)),
		ruleLesson(1, ruleVenue(nil, 0)),
	}
	for i, l := range unusable {
		if k := lessonMatchKey(l); k != nil {
			t.Errorf("%d: key %s", i, *k)
		}
	}
	p := predictionOf(unusable[0])
	if p.MatchKey != nil || p.matches(unusable[0]) {
		t.Error("an unusable venue matched")
	}
}

func TestRulesFrozenKeyDescribesThePredictedLesson(t *testing.T) {
	prototype := ruleLesson(1)
	p := predictionOf(prototype)
	if !p.PredictedStart.Equal(prototype.Start.Add(rulesTwoWeeks)) || !p.PredictedEnd.Equal(prototype.End.Add(rulesTwoWeeks)) ||
		!p.Start.Equal(prototype.Start) {
		t.Fatalf("%+v", p)
	}
	want := lessonMatchKey(ruleLesson(2, ruleAt(prototype.Start.Add(rulesTwoWeeks))))
	if p.MatchKey == nil || *p.MatchKey != *want || *p.MatchKey == *lessonMatchKey(prototype) {
		t.Fatalf("%s", ruleKeyText(p.MatchKey))
	}
}

// The key text is stored in match_key and slot_key, written by the Kotlin image too: byte-identical to its
// listOf(...).joinToString("|") with epoch milliseconds and Math.floorMod for the phase.
func TestRulesKeyTextIsByteIdenticalToKotlin(t *testing.T) {
	cases := []struct {
		name string
		got  *string
		want string
	}{
		{"prototype match key", lessonMatchKey(ruleLesson(1)), "1|7|b3|4|1|2|2|6|1772445600000|1772449200000"},
		{"frozen prediction", predictionOf(ruleLesson(1)).MatchKey, "1|7|b3|4|1|2|2|6|1773655200000|1773658800000"},
		{"moscow offset", lessonMatchKey(ruleLesson(1, ruleAt(rulesPrototypeStart.In(clock.Moscow)))),
			"1|7|b3|4|1|2|2|6|1772445600000|1772449200000"},
		{"online", lessonMatchKey(ruleLesson(1, ruleVenue(nil, -1))), "1|7|online|-1|1|2|2|6|1772445600000|1772449200000"},
		{"online minus one", lessonMatchKey(ruleLesson(1, ruleVenue(ruleInt(-1), -1))),
			"1|7|online|-1|1|2|2|6|1772445600000|1772449200000"},
		{"slot", slotKey(ruleLesson(1)), "1|7|b3|4|1|2|2|6|381600000|3600000"},
		{"slot ninety minutes", slotKey(ruleLesson(1, ruleLasting(90))), "1|7|b3|4|1|2|2|6|381600000|5400000"},
		// floorMod, not the truncated remainder: a start before the epoch still has a phase in [0, period).
		{"slot before the epoch", slotKey(ruleLesson(1, ruleAt(time.Date(1969, 12, 31, 0, 0, 0, 0, time.UTC)))),
			"1|7|b3|4|1|2|2|6|1123200000|3600000"},
	}
	for _, c := range cases {
		if c.got == nil || *c.got != c.want {
			t.Errorf("%s: %s, want %s", c.name, ruleKeyText(c.got), c.want)
		}
	}
}

// Kotlin reads lesson times back from the database into the JVM zone, and its image runs with TZ=UTC: a lesson,
// a frozen prototype and a section's dates are written with Z, whatever zone the catalog keeps them in (replay
// sport/* found +03:00 on Go).
func TestLessonDatesOnTheWireAreUTC(t *testing.T) {
	start := time.Date(2026, 12, 21, 12, 0, 0, 0, clock.Moscow)
	l := ruleLesson(1, func(l *ports.SportLesson) { l.Start, l.End = start, start.Add(90*time.Minute) })
	for name, d := range map[string]wire.SportLessonDto{"lesson": lessonDTO(l), "prototype": predictionOf(l).dto(1)} {
		b, err := jsonx.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"start":"2026-12-21T09:00:00Z"`) || !strings.Contains(string(b), `"end":"2026-12-21T10:30:00Z"`) {
			t.Errorf("%s: %s", name, b)
		}
	}
}
