package wire_test

import (
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestScheduleFixtures(t *testing.T) {
	contract.RoundTripHTTP[string](t, "http/schedule/syncLessons.json")
	contract.RoundTripHTTP[[]wire.LessonDto](t, "http/schedule/userLessons.json")
	contract.RoundTripHTTP[[]wire.UserProfile](t, "http/schedule/friendsOnLesson.json")
	contract.RoundTripHTTP[[]wire.FriendDay](t, "http/schedule/friendsOnDay.json")
}

func TestScheduleRequests(t *testing.T) {
	got := contract.Request[wire.LessonSyncRequest](t, "requests/LessonSyncRequest.json")
	if len(got.Lessons) != 2 {
		t.Fatalf("LessonSyncRequest: %d lessons, want 2", len(got.Lessons))
	}
	if want := (jsonx.LocalTime{Hour: 8, Minute: 20}); got.Lessons[0].Start != want {
		t.Errorf("LessonSyncRequest: start = %v, want %v", got.Lessons[0].Start, want)
	}
	// The second lesson is sent without its nullable fields.
	if l := got.Lessons[1]; l.Note != nil || l.TeacherISU != nil || l.TeacherFio != nil || l.Room != nil ||
		l.Building != nil || l.BuildingID != nil || l.MainBuildingID != nil {
		t.Errorf("LessonSyncRequest: an absent nullable field is not null: %+v", l)
	}
}

func TestLessonSyncRequestRules(t *testing.T) {
	const lesson = `{"pairId":1,"date":"2026-10-06","start":"08:20","end":"09:50","type":"t","subjectName":"s",` +
		`"groupName":"g","format":"f"}`
	var r wire.LessonSyncRequest
	if err := jsonx.Unmarshal([]byte(`{"lessons":[`+lesson+`],"from":"2026-10-05","to":"2026-10-11"}`), &r); err != nil {
		t.Fatalf("a lesson without primitives and nullable fields: %v", err)
	}

	refused := map[string]string{
		"no lessons":           `{"from":"2026-10-05","to":"2026-10-11"}`,
		"null lessons":         `{"lessons":null,"from":"2026-10-05","to":"2026-10-11"}`,
		"no from":              `{"lessons":[],"to":"2026-10-11"}`,
		"no to":                `{"lessons":[],"from":"2026-10-05"}`,
		"a lesson without end": `{"lessons":[{"pairId":1,"date":"2026-10-06","start":"08:20","type":"t","subjectName":"s","groupName":"g","format":"f"}],"from":"2026-10-05","to":"2026-10-11"}`,
		"a null subject name":  `{"lessons":[{"pairId":1,"date":"2026-10-06","start":"08:20","end":"09:50","type":"t","subjectName":null,"groupName":"g","format":"f"}],"from":"2026-10-05","to":"2026-10-11"}`,
	}
	for name, body := range refused {
		var r wire.LessonSyncRequest
		if err := jsonx.Unmarshal([]byte(body), &r); err == nil {
			t.Errorf("%s was read", name)
		}
	}
}
