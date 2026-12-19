package wire

import "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"

// SportRejectedAttemptRequest identifies one AGENT reservation by its event ID.
type SportRejectedAttemptRequest struct {
	Attempt  string `json:"attempt" jsonx:"required"`
	LessonID int64  `json:"lessonId" jsonx:"required"`
}

// SportAttemptReportRequest is what a device says happened to one sport attempt (POST /api/sport/attempts/report).
// Diagnostics only: queue state stays with mark-satisfied and cancel. The instants are the device's clock, stored as
// sent.
type SportAttemptReportRequest struct {
	// Attempt is the FCM data key `attempt` of the push: sport-<auto|free>:<entryId>:<attempt>.
	Attempt  string              `json:"attempt" jsonx:"required"`
	LessonID int64               `json:"lessonId"`
	Outcome  SportAttemptOutcome `json:"outcome" jsonx:"required"`
	// Reason is a short machine code, [a-z0-9_]{1,32}; an open set stored as sent.
	Reason *string `json:"reason"`
	// ReceivedAt is when FCM handed the message to the app.
	ReceivedAt jsonx.OffsetDateTime `json:"receivedAt" jsonx:"required"`
	// StartedAt is when the booking work started; null when it never did.
	StartedAt *jsonx.OffsetDateTime `json:"startedAt"`
	// FinishedAt is when the device was done with the attempt.
	FinishedAt jsonx.OffsetDateTime `json:"finishedAt" jsonx:"required"`
	// Priority is the FCM priority the message arrived with (Android RemoteMessage.getPriority()); null on iOS and
	// older apps.
	Priority *SportAttemptPriority `json:"priority"`
	// OriginalPriority is the FCM priority the message was sent with (getOriginalPriority()); null on iOS and older
	// apps.
	OriginalPriority *SportAttemptPriority `json:"originalPriority"`
}

// SportAttemptPriority is a request-only enum: Backend never answers it. Android's RemoteMessage.PRIORITY_*
// constants; UNKNOWN covers anything else the platform reports.
type SportAttemptPriority string

const (
	SportAttemptPriorityHigh    SportAttemptPriority = "HIGH"
	SportAttemptPriorityNormal  SportAttemptPriority = "NORMAL"
	SportAttemptPriorityUnknown SportAttemptPriority = "UNKNOWN"
)

func (SportAttemptPriority) EnumValues() []string {
	return []string{"HIGH", "NORMAL", "UNKNOWN"}
}

// SportAttemptOutcome is a request-only enum: Backend never answers it.
type SportAttemptOutcome string

const (
	// SportAttemptOutcomeBooked: MyITMO booked the lesson.
	SportAttemptOutcomeBooked SportAttemptOutcome = "BOOKED"
	// SportAttemptOutcomeRejected: MyITMO refused explicitly.
	SportAttemptOutcomeRejected SportAttemptOutcome = "REJECTED"
	// SportAttemptOutcomeFull: no place was left.
	SportAttemptOutcomeFull SportAttemptOutcome = "FULL"
	// SportAttemptOutcomeFailed: no answer from MyITMO; the reason says why.
	SportAttemptOutcomeFailed SportAttemptOutcome = "FAILED"
	// SportAttemptOutcomeSkipped: the device decided not to book; the reason says why.
	SportAttemptOutcomeSkipped SportAttemptOutcome = "SKIPPED"
)

func (SportAttemptOutcome) EnumValues() []string {
	return []string{"BOOKED", "REJECTED", "FULL", "FAILED", "SKIPPED"}
}
