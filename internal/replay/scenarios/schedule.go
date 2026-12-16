package scenarios

import (
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// The schedule snapshot upload and its audience-checked reads (docs/contracts/schedule.md). The helpers of this
// file (studyLesson, studyWeek, studySync, studyFriends) also serve links*.go and sheets*.go.
//
// Made-up ISU numbers of the schedule, links, sheets and credentials files: 3203xx.
const (
	isuSchedOwner      = 320301
	isuSchedNotEnrol   = 320302
	isuSchedA          = 320310
	isuSchedFriend     = 320311
	isuSchedStranger   = 320312
	isuSchedShy        = 320313
	isuSchedClassmate  = 320314
	studySubjectPhys   = 9100001 // made-up MyITMO subject ids
	studySubjectMath   = 9100002
	studySubjectProg   = 9100003
	studyFlowLecture   = 9200001 // made-up ISU potok ids
	studyFlowPractice  = 9200002
	studyFlowLab       = 9200003
	studyFlowOtherLab  = 9200004
	studyFlowMath      = 9200010
	studyFlowProg      = 9200020
	studyFlowSpring    = 9200030
	studyFlowSport     = 9200040
	studyTeacherISU    = 320390
	studyTeacherFIO    = "Преподавателев Тест Тестович"
	studyPhysName      = "Физика"
	studyMathName      = "Математический анализ"
	studyProgName      = "Программирование"
	studyLectureGroup  = "ФИЗ ПИИКТ 3"
	studyPracticeGroup = "ФИЗ ПИИКТ 3.2"
	studyLabGroup      = "ФИЗ ПИИКТ 3.2.1"
	studyOtherLabGroup = "ФИЗ ПИИКТ 3.2.2"
)

func init() {
	replay.Register(
		replay.Scenario{Name: "schedule/sync", Run: scheduleSync},
		replay.Scenario{Name: "schedule/sync-invalid", Run: scheduleSyncInvalid},
		replay.Scenario{Name: "schedule/privacy", Run: schedulePrivacy},
	)
}

// studyLesson is a lesson as the app uploads it from MyITMO: one pair of 90 minutes.
func studyLesson(pairID int64, date, start string, subjectID int64, subject string, flowID int64, group string, typeID int) map[string]any {
	types := map[int]string{1: "Лекции", 2: "Лабораторные занятия", 3: "Практические занятия", 5: "Экзамен", 10: "Консультация", 11: "Спорт"}
	st, _ := time.Parse("15:04", start)
	l := map[string]any{
		"pairId": pairID, "date": date, "start": start, "end": st.Add(90 * time.Minute).Format("15:04"),
		"type": types[typeID], "typeId": typeID, "note": nil,
		"subjectName": subject, "subjectId": subjectID, "groupName": group, "flowId": flowID, "flowTypeId": 2,
		"teacherIsu": int64(studyTeacherISU), "teacherFio": studyTeacherFIO,
		"room": "2304", "building": "Кронверкский пр., д.49, лит.А", "buildingId": 18, "mainBuildingId": 13,
		"format": "Очно", "formatId": 1,
	}
	return l
}

// studyWith is a copy of l with fields changed.
func studyWith(l map[string]any, kv ...any) map[string]any {
	out := maps.Clone(l)
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

// studyWeek is one week of a student of the physics flows: a lecture, a practice and a lab of physics, a math lecture
// and a programming lab. base shifts the pair ids so that two weeks never collide.
func studyWeek(base int64, monday time.Time, lab int64, labGroup string) []map[string]any {
	d := func(days int) string { return monday.AddDate(0, 0, days).Format(time.DateOnly) }
	return []map[string]any{
		studyLesson(base+1, d(0), "08:20", studySubjectPhys, studyPhysName, studyFlowLecture, studyLectureGroup, 1),
		studyLesson(base+2, d(0), "10:00", studySubjectMath, studyMathName, studyFlowMath, "МАТ АН 2", 1),
		studyLesson(base+3, d(1), "11:40", studySubjectPhys, studyPhysName, studyFlowPractice, studyPracticeGroup, 3),
		studyLesson(base+4, d(2), "13:30", studySubjectPhys, studyPhysName, lab, labGroup, 2),
		studyLesson(base+5, d(3), "15:20", studySubjectProg, studyProgName, studyFlowProg, "ПРОГ 2.1", 2),
	}
}

// studyWeeks are n weeks from monday, pair ids from base in steps of 10.
func studyWeeks(base int64, monday time.Time, n int, lab int64, labGroup string) []map[string]any {
	var out []map[string]any
	for i := range n {
		out = append(out, studyWeek(base+int64(i)*10, monday.AddDate(0, 0, 7*i), lab, labGroup)...)
	}
	return out
}

func studyDate(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

// studySync uploads lessons from..to as a compared step.
func studySync(s *replay.S, name string, a *replay.Actor, from, to string, lessons []map[string]any, want int) *replay.Result {
	if lessons == nil {
		lessons = []map[string]any{}
	}
	return s.Step(name, replay.Req{Method: "POST", Path: "/api/schedule/lessons/sync", Auth: a.Bearer(), Want: want,
		JSON: map[string]any{"lessons": lessons, "from": from, "to": to}})
}

// studyFriends makes a and b accepted friends.
func studyFriends(s *replay.S, a, b *replay.Actor) {
	s.Step(fmt.Sprintf("%d asks %d", a.ISU, b.ISU), replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/request", b.ISU), Auth: a.Bearer(), Want: 200})
	s.Step(fmt.Sprintf("%d accepts %d", b.ISU, a.ISU), replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/accept", a.ISU), Auth: b.Bearer(), Want: 200})
}

func studyPrivacy(s *replay.S, a *replay.Actor, schedule string) {
	s.Step(fmt.Sprintf("%d schedule visibility %s", a.ISU, schedule), replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: a.Bearer(), Want: 200,
		JSON: map[string]any{"scheduleVisibility": schedule, "sportVisibility": "FRIENDS", "friendsVisibility": "FRIENDS"}})
}

func studyLessonsOf(s *replay.S, name string, viewer *replay.Actor, owner int, from, to string, want int) {
	s.Step(name, replay.Req{Method: "GET", Path: fmt.Sprintf("/api/schedule/lessons/user/%d?from=%s&to=%s", owner, from, to),
		Auth: viewer.Bearer(), Want: want})
}

func scheduleSync(s *replay.S) {
	u := s.User(isuSchedOwner)
	u.Enroll()
	monday := studyDate("2026-12-07")

	// A small upload, then the week read back.
	week := studyWeek(100, monday, studyFlowLab, studyLabGroup)
	studySync(s, "one week", u, "2026-12-07", "2026-12-13", week, 200)
	studyLessonsOf(s, "the week", u, isuSchedOwner, "2026-12-07", "2026-12-13", 200)
	studyLessonsOf(s, "one day of the week", u, isuSchedOwner, "2026-12-09", "2026-12-09", 200)
	studySync(s, "the same week again", u, "2026-12-07", "2026-12-13", week, 200)

	// A semester: 18 weeks of five lessons, as the app uploads after a fresh sign-in.
	semester := studyWeeks(1000, studyDate("2026-09-01"), 18, studyFlowLab, studyLabGroup)
	studySync(s, "a semester", u, "2026-09-01", "2027-01-31", semester, 200)
	studyLessonsOf(s, "the semester", u, isuSchedOwner, "2026-09-01", "2027-01-31", 200)
	studyLessonsOf(s, "the week of the earlier upload is gone", u, isuSchedOwner, "2026-12-07", "2026-12-13", 200)

	// An overlapping upload of two weeks: one lesson moved, one cancelled, one added, a note and a changed room.
	two := studyWeeks(1000+10*14, studyDate("2026-12-08"), 2, studyFlowLab, studyLabGroup)
	two[0] = studyWith(two[0], "start", "10:00", "end", "11:30", "note", "Перенос с 08:20")
	two[1] = studyWith(two[1], "room", "1404", "building", "ул.Ломоносова, д.9, лит. М", "buildingId", 7, "mainBuildingId", 273)
	two = append(two[:2], two[3:]...)
	two = append(two, studyWith(studyLesson(99999, "2026-12-19", "10:00", studySubjectPhys, studyPhysName, studyFlowPractice, studyPracticeGroup, 10),
		"teacherIsu", nil, "teacherFio", nil, "room", nil, "building", nil, "buildingId", nil, "mainBuildingId", nil,
		"format", "Дистанционно", "formatId", 3, "note", "Консультация перед экзаменом"))
	studySync(s, "two overlapping weeks", u, "2026-12-08", "2026-12-21", two, 200)
	studyLessonsOf(s, "december after the overlap", u, isuSchedOwner, "2026-12-01", "2026-12-31", 200)

	// The next period: its flows are recorded under 2026-2.
	spring := []map[string]any{
		studyLesson(50001, "2027-02-08", "08:20", studySubjectPhys, studyPhysName, studyFlowSpring, "ФИЗ ПИИКТ 4", 1),
		studyWith(studyLesson(50002, "2027-02-09", "17:00", 9100099, "Физическая культура", studyFlowSport, "Плавание 1", 11), "flowTypeId", 3),
		studyWith(studyLesson(50003, "2027-02-10", "12:00", 9100098, "Бронирование", 9200050, "Аудитория 1220", 1), "flowTypeId", 5),
	}
	studySync(s, "spring", u, "2027-02-01", "2027-02-28", spring, 200)
	studyLessonsOf(s, "spring read", u, isuSchedOwner, "2027-02-01", "2027-02-28", 200)

	// An empty list clears the range; flows stay.
	studySync(s, "clear the second week of spring", u, "2027-02-09", "2027-02-15", nil, 200)
	studyLessonsOf(s, "spring after the clear", u, isuSchedOwner, "2027-02-01", "2027-02-28", 200)
	studySync(s, "an empty range of one day", u, "2027-03-01", "2027-03-01", nil, 200)

	// 2000 lessons is the limit and passes.
	var big []map[string]any
	start := studyDate("2025-09-01")
	for i := range 2000 {
		day := start.AddDate(0, 0, i/8)
		big = append(big, studyLesson(int64(200000+i), day.Format(time.DateOnly), []string{"08:20", "10:00", "11:40", "13:30", "15:20", "17:00", "18:40", "20:20"}[i%8],
			studySubjectMath, studyMathName, studyFlowMath, "МАТ АН 2", 3))
	}
	studySync(s, "2000 lessons", u, "2025-09-01", "2026-08-31", big, 200)
	studyLessonsOf(s, "a week of the 2000", u, isuSchedOwner, "2026-01-05", "2026-01-11", 200)

	// Reads that are not the happy path.
	s.Step("read without from", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/schedule/lessons/user/%d?to=2026-12-31", isuSchedOwner), Auth: u.Bearer(), Want: 400})
	s.Step("read with an empty from", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/schedule/lessons/user/%d?from=&to=2026-12-31", isuSchedOwner), Auth: u.Bearer(), Want: 400})
	s.Step("read with a bad date", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/schedule/lessons/user/%d?from=2026-13-01&to=2026-12-31", isuSchedOwner), Auth: u.Bearer(), Want: 400})
	s.Step("read with a date-time", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/schedule/lessons/user/%d?from=2026-12-01T00:00:00&to=2026-12-31", isuSchedOwner), Auth: u.Bearer(), Want: 400})
	studyLessonsOf(s, "read with from after to", u, isuSchedOwner, "2026-12-31", "2026-12-01", 0)
	studyLessonsOf(s, "read of an unknown user", u, 999997, "2026-12-01", "2026-12-31", 404)
	s.Step("read of a non-numeric isu", replay.Req{Method: "GET", Path: "/api/schedule/lessons/user/abc?from=2026-12-01&to=2026-12-31", Auth: u.Bearer(), Want: 400})
	s.Step("read of an isu over int", replay.Req{Method: "GET", Path: "/api/schedule/lessons/user/3000000000?from=2026-12-01&to=2026-12-31", Auth: u.Bearer(), Want: 400})
	s.Step("read anonymously", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/schedule/lessons/user/%d?from=2026-12-01&to=2026-12-31", isuSchedOwner), Auth: replay.Anonymous, Want: 401})

	// A signed-in user without consent.
	n := s.User(isuSchedNotEnrol)
	studySync(s, "sync before consent", n, "2026-12-07", "2026-12-13", studyWeek(300, monday, studyFlowLab, studyLabGroup), 0)
	s.Step("consent only", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: n.Bearer(), JSON: map[string]any{"version": 1}, Want: 200})
	studySync(s, "sync after consent, before the id token", n, "2026-12-07", "2026-12-13", studyWeek(300, monday, studyFlowLab, studyLabGroup), 0)
	studyLessonsOf(s, "read own lessons before the id token", n, isuSchedNotEnrol, "2026-12-07", "2026-12-13", 0)
}

func scheduleSyncInvalid(s *replay.S) {
	u := s.User(isuSchedOwner)
	u.Enroll()
	l := studyLesson(7001, "2026-12-10", "10:00", studySubjectPhys, studyPhysName, studyFlowLecture, studyLectureGroup, 1)
	sync := func(name string, body any) {
		s.Step(name, replay.Req{Method: "POST", Path: "/api/schedule/lessons/sync", Auth: u.Bearer(), JSON: body, Want: 400})
	}
	one := func(name string, lesson map[string]any) {
		sync(name, map[string]any{"lessons": []any{lesson}, "from": "2026-12-07", "to": "2026-12-13"})
	}
	without := func(field string) map[string]any {
		out := maps.Clone(l)
		delete(out, field)
		return out
	}

	// The rules of the service.
	sync("from after to", map[string]any{"lessons": []any{}, "from": "2026-12-14", "to": "2026-12-13"})
	sync("a lesson before the range", map[string]any{"lessons": []any{l}, "from": "2026-12-11", "to": "2026-12-13"})
	sync("a lesson after the range", map[string]any{"lessons": []any{l}, "from": "2026-12-01", "to": "2026-12-09"})
	sync("a repeated pair id", map[string]any{"lessons": []any{l, studyWith(l, "date", "2026-12-11")}, "from": "2026-12-07", "to": "2026-12-13"})
	var over []map[string]any
	for i := range 2001 {
		over = append(over, studyLesson(int64(400000+i), "2026-12-10", "10:00", studySubjectMath, studyMathName, studyFlowMath, "МАТ АН 2", 3))
	}
	sync("2001 lessons", map[string]any{"lessons": over, "from": "2026-12-07", "to": "2026-12-13"})
	one("a subject name of 1001 characters", studyWith(l, "subjectName", strings.Repeat("ф", 1001)))
	one("a group name of 1001 characters", studyWith(l, "groupName", strings.Repeat("g", 1001)))
	one("a teacher name of 1001 characters", studyWith(l, "teacherFio", strings.Repeat("т", 1001)))
	one("a room of 1001 characters", studyWith(l, "room", strings.Repeat("1", 1001)))
	one("a building of 1001 characters", studyWith(l, "building", strings.Repeat("д", 1001)))
	one("a note of 2001 characters", studyWith(l, "note", strings.Repeat("n", 2001)))
	one("a type of 101 characters", studyWith(l, "type", strings.Repeat("t", 101)))
	one("a format of 101 characters", studyWith(l, "format", strings.Repeat("f", 101)))
	one("a subject name of 999 characters and an emoji (1001 UTF-16 units)", studyWith(l, "subjectName", strings.Repeat("a", 999)+"😀"))
	s.Step("the longest texts pass", replay.Req{Method: "POST", Path: "/api/schedule/lessons/sync", Auth: u.Bearer(), Want: 200,
		JSON: map[string]any{"from": "2026-12-07", "to": "2026-12-13", "lessons": []any{studyWith(l,
			"subjectName", strings.Repeat("a", 998)+"😀", "groupName", strings.Repeat("g", 1000), "teacherFio", strings.Repeat("т", 1000),
			"room", strings.Repeat("1", 1000), "building", strings.Repeat("д", 1000), "note", strings.Repeat("n", 2000),
			"type", strings.Repeat("t", 100), "format", strings.Repeat("f", 100))}}})
	studyLessonsOf(s, "the longest texts read back", u, isuSchedOwner, "2026-12-07", "2026-12-13", 200)

	// The binding of the body.
	sync("no from", map[string]any{"lessons": []any{}, "to": "2026-12-13"})
	sync("no lessons", map[string]any{"from": "2026-12-07", "to": "2026-12-13"})
	sync("lessons null", map[string]any{"lessons": nil, "from": "2026-12-07", "to": "2026-12-13"})
	sync("lessons an object", map[string]any{"lessons": map[string]any{}, "from": "2026-12-07", "to": "2026-12-13"})
	sync("a null lesson", map[string]any{"lessons": []any{nil}, "from": "2026-12-07", "to": "2026-12-13"})
	sync("from not a date", map[string]any{"lessons": []any{}, "from": "07.12.2026", "to": "2026-12-13"})
	one("no subject name", without("subjectName"))
	one("a null subject name", studyWith(l, "subjectName", nil))
	one("no type", without("type"))
	one("no format", without("format"))
	one("no start", without("start"))
	one("no date", without("date"))
	one("a start of 25:00", studyWith(l, "start", "25:00"))
	one("a start without minutes", studyWith(l, "start", "10"))
	one("a date of February 30", studyWith(l, "date", "2026-02-30"))
	one("a type id over int", studyWith(l, "typeId", 3000000000))
	one("a building id as an object", studyWith(l, "buildingId", map[string]any{}))
	s.Step("not JSON", replay.Req{Method: "POST", Path: "/api/schedule/lessons/sync", Auth: u.Bearer(), Body: `{"lessons":[`, Want: 400})
	s.Step("an empty body", replay.Req{Method: "POST", Path: "/api/schedule/lessons/sync", Auth: u.Bearer(), Body: ``, ContentType: "application/json", Want: 400})
	s.Step("a text body", replay.Req{Method: "POST", Path: "/api/schedule/lessons/sync", Auth: u.Bearer(), ContentType: "text/plain",
		Body: `{"lessons":[],"from":"2026-12-07","to":"2026-12-13"}`})

	// Leniencies: both sides must agree on what they accept.
	lenient := func(name string, body any) {
		s.Step(name, replay.Req{Method: "POST", Path: "/api/schedule/lessons/sync", Auth: u.Bearer(), JSON: body})
	}
	week := func(lesson any) map[string]any {
		return map[string]any{"lessons": []any{lesson}, "from": "2026-12-07", "to": "2026-12-13"}
	}
	// Kotlin's primitives default to 0 when absent or null, and Jackson coerces numbers and strings.
	lenient("no pair id", week(without("pairId")))
	lenient("a null pair id", week(studyWith(l, "pairId", nil)))
	lenient("no type id", week(without("typeId")))
	lenient("no subject id", week(without("subjectId")))
	lenient("no flow id", week(without("flowId")))
	lenient("no format id", week(without("formatId")))
	lenient("a fractional pair id", week(studyWith(l, "pairId", 7001.5)))
	lenient("a pair id as a string", week(studyWith(l, "pairId", "7001")))
	lenient("a pair id as 7001.0", week(studyWith(l, "pairId", 7001.0)))
	lenient("a type id as a string", week(studyWith(l, "typeId", "1")))
	lenient("a teacher isu as a string", week(studyWith(l, "teacherIsu", "320390")))
	lenient("a subject name as a number", week(studyWith(l, "subjectName", 42)))
	lenient("a start with seconds", week(studyWith(l, "start", "10:00:30")))
	lenient("a start with a fraction", week(studyWith(l, "start", "10:00:30.5")))
	lenient("no note, no teacher, no room", week(func() map[string]any {
		out := maps.Clone(l)
		for _, k := range []string{"note", "teacherIsu", "teacherFio", "room", "building", "buildingId", "mainBuildingId"} {
			delete(out, k)
		}
		return out
	}()))
	// Jackson's LocalDate reads date-times (an instant in UTC), epoch days and [year, month, day].
	lenient("from a date-time", map[string]any{"lessons": []any{l}, "from": "2026-12-07T23:30:00", "to": "2026-12-13"})
	lenient("from an instant", map[string]any{"lessons": []any{l}, "from": "2026-12-06T23:30:00Z", "to": "2026-12-13"})
	lenient("from an offset date-time", map[string]any{"lessons": []any{l}, "from": "2026-12-07T00:00:00+03:00", "to": "2026-12-13"})
	lenient("from an epoch day", map[string]any{"lessons": []any{l}, "from": 20429, "to": "2026-12-13"})
	lenient("from an epoch day as text", map[string]any{"lessons": []any{l}, "from": "20429", "to": "2026-12-13"})
	lenient("from an array", map[string]any{"lessons": []any{l}, "from": []int{2026, 12, 7}, "to": "2026-12-13"})
	lenient("a lesson date as an array", week(studyWith(l, "date", []int{2026, 12, 10})))
	lenient("a start as an array", week(studyWith(l, "start", []int{10, 0})))
	lenient("a start as a number", week(studyWith(l, "start", 36000)))
	lenient("from with spaces", map[string]any{"lessons": []any{l}, "from": " 2026-12-07 ", "to": "2026-12-13"})
	lenient("an empty from", map[string]any{"lessons": []any{l}, "from": "", "to": "2026-12-13"})
	lenient("an unknown field", week(studyWith(l, "unknownField", true)))
	lenient("a user isu in the body", week(studyWith(l, "userIsu", isuSchedA)))
	lenient("a negative pair id", week(studyWith(l, "pairId", -5)))
	lenient("a pair id of zero", week(studyWith(l, "pairId", 0)))
	lenient("an empty subject name", week(studyWith(l, "subjectName", "")))
	lenient("an end before the start", week(studyWith(l, "start", "12:00", "end", "10:00")))
	studyLessonsOf(s, "what the lenient uploads left", u, isuSchedOwner, "2026-12-07", "2026-12-13", 200)
}

func schedulePrivacy(s *replay.S) {
	a, friend, stranger, shy, mate := s.User(isuSchedA), s.User(isuSchedFriend), s.User(isuSchedStranger), s.User(isuSchedShy), s.User(isuSchedClassmate)
	for _, u := range []*replay.Actor{a, friend, stranger, shy, mate} {
		u.Enroll()
	}
	studyFriends(s, a, friend)
	studyFriends(s, a, shy)
	studyFriends(s, mate, a)

	monday := studyDate("2026-12-14")
	// a, shy and mate share the lecture and the practice (the same pair ids: one MyITMO occurrence each); the lab of
	// mate is another one.
	studySync(s, "a uploads", a, "2026-12-14", "2026-12-20", studyWeek(500, monday, studyFlowLab, studyLabGroup), 200)
	studySync(s, "shy uploads", shy, "2026-12-14", "2026-12-20", studyWeek(500, monday, studyFlowLab, studyLabGroup), 200)
	mateWeek := studyWeek(500, monday, studyFlowOtherLab, studyOtherLabGroup)
	mateWeek[3] = studyWith(mateWeek[3], "pairId", 590)
	studySync(s, "mate uploads", mate, "2026-12-14", "2026-12-20", mateWeek, 200)
	studySync(s, "friend uploads another week", friend, "2026-12-14", "2026-12-20", []map[string]any{
		studyLesson(600, "2026-12-14", "08:20", studySubjectMath, studyMathName, studyFlowMath, "МАТ АН 3", 1),
	}, 200)

	// Reads of a's lessons by each viewer, under each audience.
	read := func(tag string, wantFriend, wantStranger int) {
		studyLessonsOf(s, tag+": a reads own", a, isuSchedA, "2026-12-14", "2026-12-20", 200)
		studyLessonsOf(s, tag+": the friend reads a", friend, isuSchedA, "2026-12-14", "2026-12-20", wantFriend)
		studyLessonsOf(s, tag+": the stranger reads a", stranger, isuSchedA, "2026-12-14", "2026-12-20", wantStranger)
	}
	s.Step("a's default privacy", replay.Req{Method: "GET", Path: "/api/users/me/privacy", Auth: a.Bearer(), Want: 200})
	read("default", 200, 403)
	studyPrivacy(s, a, "NOBODY")
	read("nobody", 403, 403)
	studyPrivacy(s, a, "ALL")
	read("all", 0, 0)
	studyPrivacy(s, a, "FRIENDS")
	read("friends", 200, 403)
	studyPrivacy(s, shy, "NOBODY")

	// Friends on one occurrence and on a day.
	lessonFriends := func(name string, viewer *replay.Actor, pair int, date string, want int) {
		s.Step(name, replay.Req{Method: "GET", Path: fmt.Sprintf("/api/schedule/lessons/%d/friends?date=%s", pair, date), Auth: viewer.Bearer(), Want: want})
	}
	lessonFriends("friends of a on the lecture", a, 501, "2026-12-14", 200)
	lessonFriends("friends of a on the lab (mate has another)", a, 504, "2026-12-16", 200)
	lessonFriends("friends of a on the lecture, wrong date", a, 501, "2026-12-15", 200)
	lessonFriends("friends of mate on the lecture", mate, 501, "2026-12-14", 200)
	lessonFriends("friends of the stranger on the lecture", stranger, 501, "2026-12-14", 200)
	lessonFriends("friends of a on an unknown pair", a, 123456789, "2026-12-14", 200)
	s.Step("friends on a lesson without a date", replay.Req{Method: "GET", Path: "/api/schedule/lessons/501/friends", Auth: a.Bearer(), Want: 400})
	s.Step("friends on a lesson with a bad date", replay.Req{Method: "GET", Path: "/api/schedule/lessons/501/friends?date=2026-14-12", Auth: a.Bearer(), Want: 400})
	s.Step("friends on a lesson with a bad pair id", replay.Req{Method: "GET", Path: "/api/schedule/lessons/x1/friends?date=2026-12-14", Auth: a.Bearer(), Want: 400})

	day := func(name string, viewer *replay.Actor, query string, want int) {
		s.Step(name, replay.Req{Method: "GET", Path: "/api/schedule/friends" + query, Auth: viewer.Bearer(), Want: want})
	}
	day("a's friends on monday", a, "?date=2026-12-14", 200)
	day("a's friends on wednesday", a, "?date=2026-12-16", 200)
	day("a's friends on sunday", a, "?date=2026-12-20", 200)
	day("mate's friends on monday", mate, "?date=2026-12-14", 200)
	day("the friend's friends on monday", friend, "?date=2026-12-14", 200)
	day("the stranger's friends on monday", stranger, "?date=2026-12-14", 200)
	day("a's friends today", a, "", 200)
	day("a's friends with an empty date", a, "?date=", 0)
	day("a's friends with a bad date", a, "?date=2026-12-32", 400)
	// Spring reads a query date in the short style of the request's locale (spring.web.locale=ru without
	// Accept-Language) before ISO; Go reads ISO only. Open: see wave3-s-study.md.
	day("a's friends with a Russian date", a, "?date=14.12.2026", 0)
	studyPrivacy(s, a, "NOBODY")
	day("mate's friends on monday after a hides", mate, "?date=2026-12-14", 200)
	lessonFriends("friends of mate on the lecture after a hides", mate, 501, "2026-12-14", 200)

	// Connected clients: the web reads the day, an agent may not.
	web := a.ConnectWeb("web")
	s.Step("the day through the web", replay.Req{Method: "GET", Path: "/api/schedule/friends?date=2026-12-14", Auth: web, Want: 200})
	s.Step("lessons through the web", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/schedule/lessons/user/%d?from=2026-12-14&to=2026-12-20", isuSchedA), Auth: web, Want: 200})
	s.Step("sync through the web without X-Web-Request", replay.Req{Method: "POST", Path: "/api/schedule/lessons/sync", Auth: web, Want: 403,
		JSON: map[string]any{"lessons": []any{}, "from": "2026-12-14", "to": "2026-12-14"}})
	agent := a.ConnectAgent("agent", nil)
	s.Step("the day through an agent", replay.Req{Method: "GET", Path: "/api/schedule/friends?date=2026-12-14", Auth: agent})
	s.Step("lessons through an agent", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/schedule/lessons/user/%d?from=2026-12-14&to=2026-12-20", isuSchedA), Auth: agent})
	s.Step("sync through an agent", replay.Req{Method: "POST", Path: "/api/schedule/lessons/sync", Auth: agent,
		JSON: map[string]any{"lessons": []any{}, "from": "2026-12-14", "to": "2026-12-14"}})

	// Friendship ends: the day no longer lists a.
	s.Step("mate removes a", replay.Req{Method: "DELETE", Path: fmt.Sprintf("/api/friends/%d", isuSchedA), Auth: mate.Bearer(), Want: 200})
	studyPrivacy(s, a, "FRIENDS")
	day("mate's friends after the removal", mate, "?date=2026-12-14", 200)
	studyLessonsOf(s, "mate reads a after the removal", mate, isuSchedA, "2026-12-14", "2026-12-20", 403)
}
