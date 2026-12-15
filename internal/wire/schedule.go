package wire

import "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"

// LessonSyncRequest is the body of `POST /api/schedule/lessons/sync`: the caller's lessons of the days From to To.
type LessonSyncRequest struct {
	Lessons []LessonDto     `json:"lessons" jsonx:"required"`
	From    jsonx.LocalDate `json:"from" jsonx:"required"`
	To      jsonx.LocalDate `json:"to" jsonx:"required"`
}

// LessonDto is a MyITMO schedule lesson as the app uploads it; the numeric IDs are MyITMO's.
type LessonDto struct {
	PairID int64           `json:"pairId"`
	Date   jsonx.LocalDate `json:"date" jsonx:"required"`
	Start  jsonx.LocalTime `json:"start" jsonx:"required"`
	End    jsonx.LocalTime `json:"end" jsonx:"required"`
	// Type is MyITMO `Lesson.workType`.
	Type string `json:"type" jsonx:"required"`
	// TypeID is MyITMO `Lesson.workTypeId`: 1 lecture, 2 lab, 3 practice, 5 exam, 6 credit, 10 consultation, 11 sport.
	TypeID      int     `json:"typeId"`
	Note        *string `json:"note"`
	SubjectName string  `json:"subjectName" jsonx:"required"`
	SubjectID   int64   `json:"subjectId"`
	GroupName   string  `json:"groupName" jsonx:"required"`
	FlowID      int64   `json:"flowId"`
	// FlowTypeID is 2 lessons, 3 sport, 5 room booking.
	FlowTypeID int     `json:"flowTypeId"`
	TeacherISU *int64  `json:"teacherIsu"`
	TeacherFio *string `json:"teacherFio"`
	Room       *string `json:"room"`
	Building   *string `json:"building"`
	BuildingID *int    `json:"buildingId"`
	// MainBuildingID is 13 Kronverksky, 273 Lomonosova, 5 Vyazemsky, 319 virtual rooms.
	MainBuildingID *int   `json:"mainBuildingId"`
	Format         string `json:"format" jsonx:"required"`
	// FormatID is 1 in person, 2 hybrid, 3 remote.
	FormatID int `json:"formatId"`
}

// FriendDay is an accepted friend whose schedule audience admits the viewer, with the friend's lessons of one day
// ordered by start.
type FriendDay struct {
	User    UserData    `json:"user"`
	Lessons []LessonDto `json:"lessons"`
}
