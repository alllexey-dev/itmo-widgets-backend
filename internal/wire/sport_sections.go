package wire

import "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"

type SportSectionRequest struct {
	LessonID int64 `json:"lessonId"`
}

// SportSectionOccurrenceRequest turns one predicted occurrence of a section off (skipped = true) or back on.
type SportSectionOccurrenceRequest struct {
	Start   jsonx.OffsetDateTime `json:"start" jsonx:"required"`
	Skipped bool                 `json:"skipped"`
}

// MySportSection is the caller's own section: a slot of the same lesson every two weeks.
type MySportSection struct {
	ID int64 `json:"id"`
	// Lesson is the booked lesson the section was made from: the slot's section, teacher, place, weekday and time.
	Lesson SportLessonDto `json:"lesson"`
	// Occurrences are the next predicted occurrences, earliest first.
	Occurrences []SportSectionDate `json:"occurrences"`
	// Place is the caller's place in the slot's section queue, from 1.
	Place int `json:"place"`
	// Subscribers is everyone in the slot's section queue, the caller included.
	Subscribers int                  `json:"subscribers"`
	CreatedAt   jsonx.OffsetDateTime `json:"createdAt"`
}

// SportSectionOccurrenceState is a handled occurrence: queued, skipped for want of a free slot in the monthly limit,
// or turned off by the user.
type SportSectionOccurrenceState string

const (
	SportSectionOccurrenceStateQueued  SportSectionOccurrenceState = "QUEUED"
	SportSectionOccurrenceStateLimit   SportSectionOccurrenceState = "LIMIT"
	SportSectionOccurrenceStateSkipped SportSectionOccurrenceState = "SKIPPED"
)

func (SportSectionOccurrenceState) EnumValues() []string {
	return []string{"QUEUED", "LIMIT", "SKIPPED"}
}

type SportSectionDate struct {
	Start jsonx.OffsetDateTime `json:"start"`
	End   jsonx.OffsetDateTime `json:"end"`
	// State is null until auto-sign for this date opens (its prototype is published) and the user did not turn it off.
	State *SportSectionOccurrenceState `json:"state"`
	// EntryID is the auto-sign entry of a queued occurrence.
	EntryID *int64 `json:"entryId"`
	// Position is the entry's place in the lesson's auto-sign queue, in the order attempts follow, while it waits.
	Position *int `json:"position"`
	Total    *int `json:"total"`
}

// SportSectionSlot is a lesson's slot as the caller sees it: counts and the caller's own place, never other
// subscribers.
type SportSectionSlot struct {
	LessonID    int64 `json:"lessonId"`
	Subscribers int   `json:"subscribers"`
	// Cap is how many subscribers the slot admits; null while the lesson's places are unknown.
	Cap *int `json:"cap"`
	// Full means the caller cannot subscribe: the cap is reached.
	Full bool `json:"full"`
	// SubscriptionID is the caller's own subscription to this slot.
	SubscriptionID *int64 `json:"subscriptionId"`
	Place          *int   `json:"place"`
}
