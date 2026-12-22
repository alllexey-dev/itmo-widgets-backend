package schedule

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	flowSubject = 42
	lecture     = 1
	// MyITMO schedule type IDs.
	lab      = 2
	practice = 3
)

var autumn = date("2026-09-07")

func flowLesson(pairID int64, isu int, d jsonx.LocalDate, flowID int64, typeID int, group string, subjectID int64) lesson {
	return lesson{userISU: isu, LessonDto: wire.LessonDto{
		PairID: pairID, Date: d, SubjectID: subjectID, SubjectName: "Synthetic subject", Start: at("10:00"),
		End: at("11:30"), Type: "Synthetic type", TypeID: typeID, GroupName: group, FlowID: flowID, FlowTypeID: typeID,
		Format: "Очно", FormatID: 1,
	}}
}

func lastSeen(t *testing.T, w *world, userID uuid.UUID, period string, flowID int64) jsonx.LocalDate {
	t.Helper()
	var d time.Time
	if err := w.db.Pool().QueryRow(context.Background(), `SELECT last_seen FROM schedule_flows
		WHERE user_id = $1 AND subject_id = $2 AND period_key = $3 AND flow_id = $4`, userID, flowSubject, period, flowID).Scan(&d); err != nil {
		t.Fatal(err)
	}
	return jsonx.DateOf(d)
}

func flowsOf(t *testing.T, m *Module, userID uuid.UUID, subjectID int64, period string) []ports.SubjectFlow {
	t.Helper()
	got, err := m.FlowMembership().FlowsOf(context.Background(), userID, subjectID, period)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func flowIDs(flows []ports.SubjectFlow) []int64 {
	out := []int64{}
	for _, f := range flows {
		out = append(out, f.FlowID)
	}
	return out
}

func member(t *testing.T, m *Module, userID uuid.UUID, subjectID int64, period string, flowID int64) bool {
	t.Helper()
	ok, err := m.FlowMembership().IsMember(context.Background(), userID, subjectID, period, flowID)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestScheduleSyncRecordsFlowsPerSubjectAndPeriod(t *testing.T) {
	w, m := newPG(t)
	student := w.person(t, 961001, wire.SharingVisibilityNobody)
	isu := student.ISU
	if err := m.svc.syncLessons(context.Background(), isu, autumn, autumn.AddDays(7), []lesson{
		flowLesson(1, isu, autumn, 7001, lecture, "P3119, P3120", flowSubject),
		flowLesson(2, isu, autumn.AddDays(1), 7002, practice, "P3119", flowSubject),
		flowLesson(3, isu, autumn.AddDays(7), 7002, practice, "P3119", flowSubject),
		flowLesson(4, isu, autumn, 8001, lab, "P3119", 43),
	}); err != nil {
		t.Fatal(err)
	}

	want := []ports.SubjectFlow{{FlowID: 7001, GroupName: "P3119, P3120", TypeID: lecture, Depth: 1}, {FlowID: 7002, GroupName: "P3119", TypeID: practice, Depth: 1}}
	if got := flowsOf(t, m, student.ID, flowSubject, "2026-1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("flows %+v", got)
	}
	if got := flowsOf(t, m, student.ID, 43, "2026-1"); !reflect.DeepEqual(got, []ports.SubjectFlow{{FlowID: 8001, GroupName: "P3119", TypeID: lab, Depth: 1}}) {
		t.Fatalf("flows %+v", got)
	}
	if got := lastSeen(t, w, student.ID, "2026-1", 7002); got != autumn.AddDays(7) {
		t.Fatalf("last seen %s", got)
	}
	if got := flowsOf(t, m, student.ID, flowSubject, "2025-2"); len(got) != 0 {
		t.Fatalf("flows %+v", got)
	}
}

func TestLessonsOfDifferentSemestersLandInTheirPeriods(t *testing.T) {
	w, m := newPG(t)
	student := w.person(t, 961011, wire.SharingVisibilityNobody)
	spring := date("2026-02-10")
	if err := m.svc.syncLessons(context.Background(), student.ISU, spring, autumn, []lesson{
		flowLesson(1, student.ISU, spring, 6001, practice, "P3119", flowSubject),
		flowLesson(2, student.ISU, autumn, 7002, practice, "P3119", flowSubject),
	}); err != nil {
		t.Fatal(err)
	}

	if got := flowIDs(flowsOf(t, m, student.ID, flowSubject, "2025-2")); !reflect.DeepEqual(got, []int64{6001}) {
		t.Fatalf("spring %v", got)
	}
	if got := flowIDs(flowsOf(t, m, student.ID, flowSubject, "2026-1")); !reflect.DeepEqual(got, []int64{7002}) {
		t.Fatalf("autumn %v", got)
	}
}

func TestALaterSyncWithoutTheLessonKeepsTheFlowAndItsLastSeen(t *testing.T) {
	w, m := newPG(t)
	student := w.person(t, 961021, wire.SharingVisibilityNobody)
	isu, ctx := student.ISU, context.Background()
	steps := []struct {
		from, to jsonx.LocalDate
		lessons  []lesson
	}{
		{autumn, autumn.AddDays(7), []lesson{
			flowLesson(1, isu, autumn, 7001, lecture, "P3119", flowSubject),
			flowLesson(2, isu, autumn.AddDays(7), 7002, practice, "P3119", flowSubject),
		}},
		{autumn, autumn.AddDays(7), []lesson{flowLesson(1, isu, autumn, 7001, lecture, "P3119", flowSubject)}},
		{autumn, autumn, nil},
	}
	for _, s := range steps {
		if err := m.svc.syncLessons(ctx, isu, s.from, s.to, s.lessons); err != nil {
			t.Fatal(err)
		}
	}

	if got := flowIDs(flowsOf(t, m, student.ID, flowSubject, "2026-1")); !reflect.DeepEqual(got, []int64{7001, 7002}) {
		t.Fatalf("flows %v", got)
	}
	if got := lastSeen(t, w, student.ID, "2026-1", 7002); got != autumn.AddDays(7) {
		t.Fatalf("last seen %s", got)
	}
	if !member(t, m, student.ID, flowSubject, "2026-1", 7002) {
		t.Fatal("not a member")
	}
}

func TestNestedFlowNamesGetTheirDepthFromTheTrailingFlowNumber(t *testing.T) {
	w, m := newPG(t)
	student := w.person(t, 961041, wire.SharingVisibilityNobody)
	isu := student.ISU
	if err := m.svc.syncLessons(context.Background(), isu, autumn, autumn, []lesson{
		flowLesson(1, isu, autumn, 7101, lecture, "ФИЗ ПИИКТ 3", flowSubject),
		flowLesson(2, isu, autumn, 7102, practice, "ФИЗ ПИИКТ 3.2", flowSubject),
		flowLesson(3, isu, autumn, 7103, lab, "ФИЗ ПИИКТ 3.2.1", flowSubject),
	}); err != nil {
		t.Fatal(err)
	}

	want := []ports.SubjectFlow{
		{FlowID: 7101, GroupName: "ФИЗ ПИИКТ 3", TypeID: lecture, Depth: 1},
		{FlowID: 7102, GroupName: "ФИЗ ПИИКТ 3.2", TypeID: practice, Depth: 2},
		{FlowID: 7103, GroupName: "ФИЗ ПИИКТ 3.2.1", TypeID: lab, Depth: 3},
	}
	if got := flowsOf(t, m, student.ID, flowSubject, "2026-1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("flows %+v", got)
	}
	var depths []int
	for _, name := range []string{"P3119", "P3119, P3120", "Лекции", "Поток 12.4", "ФИЗ 1.10.2 "} {
		depths = append(depths, depthOf(name))
	}
	if !reflect.DeepEqual(depths, []int{1, 1, 1, 2, 3}) {
		t.Fatalf("depths %v", depths)
	}
}

func TestIsMemberTellsApartTwoIntakesWithTheSameGroupNameByFlowID(t *testing.T) {
	w, m := newPG(t)
	ctx := context.Background()
	current := w.person(t, 961031, wire.SharingVisibilityNobody)
	previous := w.person(t, 961032, wire.SharingVisibilityNobody)
	if err := m.svc.syncLessons(ctx, current.ISU, autumn, autumn,
		[]lesson{flowLesson(1, current.ISU, autumn, 7002, practice, "P3119", flowSubject)}); err != nil {
		t.Fatal(err)
	}
	lastYear := date("2025-09-07")
	if err := m.svc.syncLessons(ctx, previous.ISU, lastYear, lastYear,
		[]lesson{flowLesson(1, previous.ISU, lastYear, 5002, practice, "P3119", flowSubject)}); err != nil {
		t.Fatal(err)
	}

	flows := flowsOf(t, m, previous.ID, flowSubject, "2025-1")
	if len(flows) != 1 || flows[0].GroupName != "P3119" {
		t.Fatalf("flows %+v", flows)
	}
	old := flows[0].FlowID
	for _, c := range []struct {
		user    uuid.UUID
		subject int64
		period  string
		flow    int64
		want    bool
	}{
		{current.ID, flowSubject, "2026-1", old, false},
		{current.ID, flowSubject, "2025-1", old, false},
		{previous.ID, flowSubject, "2025-1", old, true},
		{current.ID, flowSubject, "2026-1", 7002, true},
		{current.ID, flowSubject, "2025-1", 7002, false},
		{current.ID, 43, "2026-1", 7002, false},
	} {
		if got := member(t, m, c.user, c.subject, c.period, c.flow); got != c.want {
			t.Errorf("isMember%v = %v", c, got)
		}
	}
}

func TestAcademicPeriods(t *testing.T) {
	for d, want := range map[string]string{
		// Autumn runs from September through January of the next calendar year.
		"2026-09-01": "2026-1", "2026-12-31": "2026-1", "2027-01-31": "2026-1",
		// Spring runs from February through August and belongs to the previous academic year.
		"2027-02-01": "2026-2", "2027-08-31": "2026-2",
	} {
		if got := periodKey(date(d)); got != want {
			t.Errorf("periodKey(%s) = %s, want %s", d, got, want)
		}
	}
}

func TestUsersWithALessonInThePeriodUseTheSchedule(t *testing.T) {
	w, m := newPG(t)
	ctx := context.Background()
	first := w.person(t, 984600, wire.SharingVisibilityNobody)
	second := w.person(t, 984601, wire.SharingVisibilityNobody)
	w.person(t, 984602, wire.SharingVisibilityNobody)
	pair := int64(984600)
	add := func(isu int, d string) {
		pair++
		if _, err := w.db.Pool().Exec(ctx, `INSERT INTO schedule_lessons (id, user_isu, date, pair_id, subject_id,
			subject_name, start_time, end_time, type, type_id, group_name, flow_id, flow_type_id, format, format_id)
			VALUES ($1, $2, $3, $4, 1, 'Synthetic subject', TIME '10:00', TIME '11:30', 'Lecture', 1, 'P0000', 1, 2,
			'Offline', 1)`, uuid.New(), isu, sqlDate(date(d)), pair); err != nil {
			t.Fatal(err)
		}
	}
	add(984600, "2032-03-01")
	add(984600, "2032-03-03")
	add(984601, "2032-03-03")
	add(984602, "2032-02-29")
	add(984602, "2032-03-04")
	// A lesson of an ISU without an account names nobody.
	add(984603, "2032-03-02")
	// Nor does a placeholder: its negative ISU never matches a lesson's.
	if _, err := w.db.Pool().Exec(ctx, `INSERT INTO users (id, isu, name) VALUES ($1, -984603, 'Deleted account')`, uuid.New()); err != nil {
		t.Fatal(err)
	}
	u := m.Usage()
	use := func(from, to string) stats.FeatureUsage {
		t.Helper()
		var got stats.FeatureUsage
		period, err := stats.NewPeriod(date(from), date(to))
		if err != nil {
			t.Fatal(err)
		}
		if err := w.db.InReadTx(ctx, func(ctx context.Context) error {
			var err error
			got, err = u.Usage(ctx, period)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return got
	}

	if got := use("2032-03-01", "2032-03-03"); got.Events != nil ||
		!reflect.DeepEqual(got.Users, map[uuid.UUID]struct{}{first.ID: {}, second.ID: {}}) {
		t.Fatalf("usage %+v", got)
	}
	if got := use("2032-07-01", "2032-07-01"); got.Events != nil || len(got.Users) != 0 {
		t.Fatalf("usage %+v", got)
	}
	if u.Feature() != "SCHEDULE" || u.OwnAction() {
		t.Fatalf("feature %s own action %v", u.Feature(), u.OwnAction())
	}
}

func TestTeacherLessonsReadAcademicPairsOnly(t *testing.T) {
	w, m := newPG(t)
	ctx := context.Background()
	student := w.person(t, 961201, wire.SharingVisibilityNobody)
	isu := student.ISU
	teach := func(l lesson, teacher int64, subject string, flowType int) lesson {
		l.TeacherISU, l.SubjectName, l.FlowTypeID = &teacher, subject, flowType
		return l
	}
	if err := m.svc.syncLessons(ctx, isu, autumn, autumn.AddDays(7), []lesson{
		teach(flowLesson(1, isu, autumn, 7001, lecture, "P3119", flowSubject), 300001, "Анализ", 2),
		teach(flowLesson(2, isu, autumn.AddDays(7), 7002, practice, "P3119", flowSubject), 300001, "Алгебра", 2),
		// A room booking names who booked it as its teacher.
		teach(flowLesson(3, isu, autumn.AddDays(7), 7003, practice, "P3119", flowSubject), 300002, "Бронь", 5),
	}); err != nil {
		t.Fatal(err)
	}
	tl := m.TeacherLessons()

	for teacher, want := range map[int64]bool{300001: true, 300002: false, 300003: false} {
		if got, err := tl.TeacherKnown(ctx, teacher); err != nil || got != want {
			t.Errorf("TeacherKnown(%d) = %v, %v", teacher, got, err)
		}
	}
	if got, err := tl.TeacherSubjects(ctx, 300001, 5); err != nil || !reflect.DeepEqual(got, []string{"Алгебра", "Анализ"}) {
		t.Errorf("subjects %v, %v", got, err)
	}
	if got, err := tl.TeacherSubjects(ctx, 300002, 5); err != nil || got == nil || len(got) != 0 {
		t.Errorf("subjects of a booking %v, %v", got, err)
	}
	if got, err := tl.TeacherFlows(ctx, isu, 300001); err != nil || !reflect.DeepEqual(got, []int64{7002, 7001}) {
		t.Errorf("flows %v, %v", got, err)
	}
	if got, err := tl.RecentFlowIDs(ctx, student.ID, 2); err != nil || !reflect.DeepEqual(got, []int64{7002, 7003}) {
		t.Errorf("recent flows %v, %v", got, err)
	}
}

func TestStudentsOfASubjectComeFromEveryFlowButOnlyOncePerPeriod(t *testing.T) {
	w, m := newPG(t)
	ctx := context.Background()
	first, second, gone := w.person(t, 961051, wire.SharingVisibilityNobody), w.person(t, 961052, wire.SharingVisibilityNobody),
		w.person(t, 961053, wire.SharingVisibilityNobody)
	for _, l := range [][]lesson{
		{flowLesson(1, first.ISU, autumn, 7001, lecture, "1", flowSubject), flowLesson(2, first.ISU, autumn, 7002, practice, "1.1", flowSubject)},
		{flowLesson(1, second.ISU, autumn, 7009, lecture, "2", flowSubject), flowLesson(2, second.ISU, autumn, 8001, lab, "2", 43)},
		{flowLesson(1, gone.ISU, autumn, 7009, lecture, "2", flowSubject)},
	} {
		if err := m.svc.syncLessons(ctx, l[0].userISU, autumn, autumn, l); err != nil {
			t.Fatal(err)
		}
	}
	// A deleted account leaves its flows to a placeholder with a negative ISU.
	if _, err := w.db.Pool().Exec(ctx, `UPDATE users SET isu = -7 WHERE id = $1`, gone.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Pool().Exec(ctx, `UPDATE users SET name = NULL WHERE id = $1`, second.ID); err != nil {
		t.Fatal(err)
	}
	students, err := m.FlowMembership().StudentsOf(ctx, flowSubject, "2026-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(students) != 2 || students[0].ISU != first.ISU || students[0].Name == "" || students[1] != (ports.FlowMember{ISU: second.ISU}) {
		t.Fatalf("students %+v", students)
	}
	for _, scope := range []struct {
		subject int64
		period  string
	}{{44, "2026-1"}, {flowSubject, "2025-2"}} {
		if got, err := m.FlowMembership().StudentsOf(ctx, scope.subject, scope.period); err != nil || len(got) != 0 {
			t.Fatalf("%v: %v %v", scope, got, err)
		}
	}
}
