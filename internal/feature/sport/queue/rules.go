package queue

import (
	"strconv"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The queue rules (Kotlin SportQueueRules): the only definition of when a frozen forecast and a catalog lesson are the
// same lesson. Both sides collapse into one comparable key, so the SQL compares stored keys and never restates the
// predicate. The keys are stored (match_key, slot_key) and shared with the Kotlin image: their text must stay
// byte-identical.

const (
	// predictionPeriod is how far a prototype predicts: the lesson exactly two weeks later, applied once when a
	// snapshot freezes.
	predictionPeriod = 14 * 24 * time.Hour

	// repeatingTypeID is the My ITMO type of a timetable lesson, the only one that repeats. The extra lessons of a
	// term's first weeks (type 5) and one-off ones (type 1) had a lesson two weeks later in 1 of 489 cases in autumn
	// 2026, against 97% for this type, so they forecast nothing.
	repeatingTypeID = 2

	// freeNonForceLead is how long before a lesson starts a non-force free entry stops being eligible.
	freeNonForceLead = time.Hour
)

func repeats(typeID int64) bool { return typeID == repeatingTypeID }

// venueKey: unknown and off-site filter categories cannot prove a venue; room -1 explicitly denotes online.
func venueKey(buildingID *int64, roomID int64) (string, bool) {
	switch {
	case roomID == -1 && (buildingID == nil || *buildingID == -1):
		return "online", true
	case roomID > 0 && buildingID != nil && *buildingID > 0:
		return "b" + strconv.FormatInt(*buildingID, 10), true
	}
	return "", false
}

// keyFields are the fields a match or slot key is made of.
type keyFields struct {
	SectionID, TeacherISU     int64
	BuildingID                *int64
	RoomID                    int64
	SectionLevel, LessonLevel int64
	TypeID, TimeSlotID        int64
}

func lessonFields(l ports.SportLesson) keyFields {
	return keyFields{
		SectionID: l.SectionID, TeacherISU: l.TeacherISU, BuildingID: l.BuildingID, RoomID: l.RoomID,
		SectionLevel: l.SectionLevel, LessonLevel: l.LessonLevel, TypeID: l.TypeID, TimeSlotID: l.TimeSlotID,
	}
}

// join writes the fields and two trailing numbers as the Kotlin listOf(...).joinToString("|").
func (f keyFields) join(venue string, a, b int64) string {
	parts := []string{
		strconv.FormatInt(f.SectionID, 10), strconv.FormatInt(f.TeacherISU, 10), venue, strconv.FormatInt(f.RoomID, 10),
		strconv.FormatInt(f.SectionLevel, 10), strconv.FormatInt(f.LessonLevel, 10), strconv.FormatInt(f.TypeID, 10),
		strconv.FormatInt(f.TimeSlotID, 10), strconv.FormatInt(a, 10), strconv.FormatInt(b, 10),
	}
	return strings.Join(parts, "|")
}

// matchKey is nil when the lesson can never prove an identity: its type does not repeat or its venue is unknown. Such
// a key is stored as NULL, where SQL equality already refuses to match, including against itself. The dates are
// instants (epoch milliseconds), never rendered offsets: one moment written as +03:00 and as Z is one key.
func matchKey(f keyFields, start, end time.Time) *string {
	if !repeats(f.TypeID) {
		return nil
	}
	venue, ok := venueKey(f.BuildingID, f.RoomID)
	if !ok {
		return nil
	}
	key := f.join(venue, start.UnixMilli(), end.UnixMilli())
	return &key
}

// lessonMatchKey is the key of a catalog lesson as it is.
func lessonMatchKey(l ports.SportLesson) *string { return matchKey(lessonFields(l), l.Start, l.End) }

// slotKey is a section slot: the lessons that repeat every two weeks, each one the forecast prototype of the next.
// The match key's fields with the dates reduced to the start's phase in the period and the duration: two lessons
// share a slot exactly when one's forecast matches the other shifted by whole periods. Moscow has no DST, so a phase
// of instants is a weekday, a time and a week parity. Nil where matchKey is nil.
func slotKey(l ports.SportLesson) *string {
	f := lessonFields(l)
	if !repeats(f.TypeID) {
		return nil
	}
	venue, ok := venueKey(f.BuildingID, f.RoomID)
	if !ok {
		return nil
	}
	start, end := l.Start.UnixMilli(), l.End.UnixMilli()
	period := predictionPeriod.Milliseconds()
	phase := ((start % period) + period) % period
	key := f.join(venue, phase, end-start)
	return &key
}

// prediction is the frozen forecast of an auto entry (Kotlin SportPredictionSnapshot): the selected prototype,
// independent of later catalog and dictionary updates. Start and End keep the prototype dates for display; matching
// reads PredictedStart, PredictedEnd and MatchKey, all derived once when it freezes, so no reader repeats the offset
// or the rule. Never updated after the insert.
type prediction struct {
	SectionID      int64
	SectionName    string
	SectionLevel   int64
	LessonLevel    int64
	TypeID         int64
	TimeSlotID     int64
	BuildingID     *int64
	TeacherISU     int64
	TeacherName    string
	RoomID         int64
	RoomName       string
	Start          time.Time
	End            time.Time
	PredictedStart time.Time
	PredictedEnd   time.Time
	MatchKey       *string
}

// predictionOf freezes prototype. The labels are trimmed as Kotlin String.trim does for these ASCII-padded names.
func predictionOf(prototype ports.SportLesson) prediction {
	p := prediction{
		SectionID:    prototype.SectionID,
		SectionName:  strings.TrimSpace(prototype.SectionName),
		SectionLevel: prototype.SectionLevel,
		LessonLevel:  prototype.LessonLevel,
		TypeID:       prototype.TypeID,
		TimeSlotID:   prototype.TimeSlotID,
		BuildingID:   prototype.BuildingID,
		TeacherISU:   prototype.TeacherISU,
		TeacherName:  strings.TrimSpace(prototype.TeacherName),
		RoomID:       prototype.RoomID,
		RoomName:     strings.TrimSpace(prototype.RoomName),
		Start:        prototype.Start,
		End:          prototype.End,
	}
	p.PredictedStart = p.Start.Add(predictionPeriod)
	p.PredictedEnd = p.End.Add(predictionPeriod)
	p.MatchKey = matchKey(p.fields(), p.PredictedStart, p.PredictedEnd)
	return p
}

func (p prediction) fields() keyFields {
	return keyFields{
		SectionID: p.SectionID, TeacherISU: p.TeacherISU, BuildingID: p.BuildingID, RoomID: p.RoomID,
		SectionLevel: p.SectionLevel, LessonLevel: p.LessonLevel, TypeID: p.TypeID, TimeSlotID: p.TimeSlotID,
	}
}

// matches reports that target is the lesson the forecast predicts.
func (p prediction) matches(target ports.SportLesson) bool {
	if p.MatchKey == nil {
		return false
	}
	key := lessonMatchKey(target)
	return key != nil && *key == *p.MatchKey
}

// dto is the prototype as the entry shows it: the frozen labels and the prototype's own dates. Dates are in UTC,
// as Kotlin prints them in production: Hibernate reads timestamptz into the JVM zone, and the image runs with TZ=UTC.
func (p prediction) dto(prototypeLessonID int64) wire.SportLessonDto {
	return wire.SportLessonDto{
		ID:           prototypeLessonID,
		SectionID:    p.SectionID,
		SectionName:  p.SectionName,
		SectionLevel: p.SectionLevel,
		Level:        p.LessonLevel,
		TypeID:       p.TypeID,
		BuildingID:   p.BuildingID,
		RoomName:     p.RoomName,
		Start:        instantODT(p.Start),
		End:          instantODT(p.End),
		TimeSlotID:   p.TimeSlotID,
		TeacherISU:   p.TeacherISU,
		TeacherFio:   p.TeacherName,
	}
}

// lessonDTO is a catalog lesson on the wire (Kotlin SportLesson.toDto), its dates in UTC like dto's.
func lessonDTO(l ports.SportLesson) wire.SportLessonDto {
	return wire.SportLessonDto{
		ID:           l.ID,
		SectionID:    l.SectionID,
		SectionName:  l.SectionName,
		SectionLevel: l.SectionLevel,
		Level:        l.LessonLevel,
		TypeID:       l.TypeID,
		BuildingID:   l.BuildingID,
		RoomName:     l.RoomName,
		Start:        instantODT(l.Start),
		End:          instantODT(l.End),
		TimeSlotID:   l.TimeSlotID,
		TeacherISU:   l.TeacherISU,
		TeacherFio:   l.TeacherName,
	}
}

// freeDeadline: a non-force entry stops one hour before the lesson starts; a force entry stays eligible strictly
// before the lesson ends.
func freeDeadline(force bool, lesson ports.SportLesson) time.Time {
	if force {
		return lesson.End
	}
	return lesson.Start.Add(-freeNonForceLead)
}

// freeExpiryHorizon is the widest start an expired free entry of either kind can have, so discovery selects a superset
// with one comparison instead of restating freeDeadline. Force entries expire at lesson end, which is always later
// than their start, so this bound covers them too.
func freeExpiryHorizon(now time.Time) time.Time { return now.Add(freeNonForceLead) }
