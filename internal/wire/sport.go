package wire

import "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"

// SportLessonDto is a sport lesson as MyITMO publishes it. Start and End carry the upstream offset (+03:00), not Z.
type SportLessonDto struct {
	ID          int64  `json:"id"`
	SectionID   int64  `json:"sectionId"`
	SectionName string `json:"sectionName"`
	// SectionLevel is 1 for free attendance, 2 for sections with selection.
	SectionLevel int64 `json:"sectionLevel"`
	// Level is 1 free attendance, 2 section (training), 3 section (intermediate), 4 section (team).
	Level int64 `json:"level"`
	// TypeID for level 1: 1 open lesson, 2 free attendance, 5 debt, 6 standards, 7 external, 8 additional.
	TypeID int64 `json:"typeId"`
	// BuildingID is the raw venue ID, not a filter category; null is valid for online lessons.
	BuildingID *int64               `json:"buildingId"`
	RoomName   string               `json:"roomName"`
	Start      jsonx.OffsetDateTime `json:"start"`
	End        jsonx.OffsetDateTime `json:"end"`
	TimeSlotID int64                `json:"timeSlotId"`
	TeacherISU int64                `json:"teacherIsu"`
	TeacherFio string               `json:"teacherFio"`
}

// UserSportBookingsResponse is the confirmed current and upcoming lesson IDs plus the active queue entries,
// authorized together by canViewSport.
type UserSportBookingsResponse struct {
	LessonIDs []int64              `json:"lessonIds"`
	Entries   []AnySportQueueEntry `json:"entries"`
}

// FriendSportBooking is one lesson of a friend. Entry is null when the friend is already signed up.
type FriendSportBooking struct {
	ISU      int                 `json:"isu"`
	LessonID int64               `json:"lessonId"`
	Entry    *AnySportQueueEntry `json:"entry"`
}

type FriendsSportBookingsResponse struct {
	Bookings []FriendSportBooking `json:"bookings"`
}

// The FCM `type` strings of the sport payloads. The type goes into the envelope and never into the payload.
const (
	SportFreeSignLessonsPayloadType = "SPORT_FREE_SIGN_LESSONS_PAYLOAD"
	SportAutoSignLessonsPayloadType = "SPORT_AUTO_SIGN_LESSONS_PAYLOAD"
	SportAgentBookedPayloadType     = "SPORT_AGENT_BOOKED_PAYLOAD"
	SportAgentRejectedPayloadType   = "SPORT_AGENT_REJECTED_PAYLOAD"
)

// SportFreeSignLessonsPayload is the push of a free-sign attempt: the lessons the device should book now.
type SportFreeSignLessonsPayload struct {
	SportLessons []SportLessonDto `json:"sportLessons"`
}

func (SportFreeSignLessonsPayload) FcmType() string { return SportFreeSignLessonsPayloadType }

// SportAutoSignLessonsPayload is the push of an auto-sign attempt: the lessons the device should book now.
type SportAutoSignLessonsPayload struct {
	SportLessons []SportLessonDto `json:"sportLessons"`
}

func (SportAutoSignLessonsPayload) FcmType() string { return SportAutoSignLessonsPayloadType }

// SportAgentBookedPayload is the push to the owner's devices when their self-hosted agent reports a booking.
type SportAgentBookedPayload struct {
	SportLessons []SportLessonDto `json:"sportLessons"`
	AgentName    string           `json:"agentName"`
}

func (SportAgentBookedPayload) FcmType() string { return SportAgentBookedPayloadType }

// SportAgentRejectedPayload contains only the catalog lesson. No agent-supplied reason or text.
type SportAgentRejectedPayload struct {
	SportLessons []SportLessonDto `json:"sportLessons"`
}

func (SportAgentRejectedPayload) FcmType() string { return SportAgentRejectedPayloadType }
