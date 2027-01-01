package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Provider: sportcatalog (internal/feature/sport/catalog; U4 in features.md): the My ITMO catalog refresh (jobs J1, J2,
// J3), lessons, sections, teachers, slots, buildings, the users' confirmed bookings (`sport_bookings`), update logs
// and SportController. In Kotlin catalog and queue are one package; the Go split needs the ports below and in
// sportqueue.go.

// SportLesson is a lesson of the catalog with its section, teacher and time slot joined (the Kotlin SportLesson
// entity loads them eagerly). Start and End keep the upstream offset (+03:00).
type SportLesson struct {
	ID            int64
	SectionID     int64
	SectionName   string
	SectionLevel  int64
	LessonLevel   int64
	TypeID        int64
	TimeSlotID    int64
	TimeSlotStart string
	TimeSlotEnd   string
	BuildingID    *int64
	TeacherISU    int64
	TeacherName   string
	RoomID        int64
	RoomName      string
	Start         time.Time
	End           time.Time
	LastSeenAt    time.Time
}

// SportTerm is a sport semester by its first and last day in Moscow.
type SportTerm struct {
	ID       int64
	StartsOn jsonx.LocalDate
	EndsOn   jsonx.LocalDate
}

// SportLessons reads the catalog's lessons and the users' confirmed bookings.
//
// Consumer: sportqueue (SportAutoSignService, SportFreeSignService, SportAutoSignTransferService,
// SportQueueTransitionService, SportSectionService, SportAutoSignNotificationService,
// SportAgentBookedNotificationService). Every method joins the caller's tx (read). Mirrors SportLessonService and
// the SportLessonRepository and UserSportLessonRepository queries the queue calls.
type SportLessons interface {
	// Lesson is the lesson of id; 404 not_found when there is none. Mirrors SportLessonService.findLessonById.
	Lesson(ctx context.Context, id int64) (SportLesson, error)

	// FindLesson is the lesson of id, nil when there is none. Mirrors SportLessonRepository.findById.
	FindLesson(ctx context.Context, id int64) (*SportLesson, error)

	// LessonsByIDs are the existing lessons among ids. Mirrors SportLessonRepository.findAllById.
	LessonsByIDs(ctx context.Context, ids []int64) ([]SportLesson, error)

	// LessonsStartingAt are the lessons that start exactly at start. Mirrors SportLessonRepository.findAllByStart.
	LessonsStartingAt(ctx context.Context, start time.Time) ([]SportLesson, error)

	// LessonsFrom are the lessons that start at or after start, by start then id. Mirrors
	// SportLessonRepository.findAllByStartGreaterThanEqualOrderByStartAscIdAsc.
	LessonsFrom(ctx context.Context, start time.Time) ([]SportLesson, error)

	// PlacesLimit is the stored places limit of the lesson (written by the limits pass), nil when unknown. Mirrors
	// SportLessonRepository.findPlacesLimit.
	PlacesLimit(ctx context.Context, id int64) (*int, error)

	// Term is the latest sport semester My ITMO named as current, nil when none is known yet.
	Term(ctx context.Context) (*SportTerm, error)

	// IsBooked reports that the user's confirmed sign-ups include the lesson. Mirrors
	// UserSportLessonRepository.existsByUserIdAndLessonId.
	IsBooked(ctx context.Context, userID uuid.UUID, lessonID int64) (bool, error)
}

// SportCoaches tells whether a teacher is a coach of the sport catalog (ADR 0037: trusted for reviews). Kotlin
// reviews read SportLessonRepository directly (re-homed here, features.md section 1).
//
// Consumers: reviews (TeacherReviewService, ReviewVerificationStore), reviewssummary (SummaryInputSource). Joins the
// caller's tx (read).
type SportCoaches interface {
	// IsCoach mirrors SportLessonRepository.existsTeacher.
	IsCoach(ctx context.Context, teacherISU int64) (bool, error)

	// CoachISUs mirrors SportLessonRepository.findTeacherIsus.
	CoachISUs(ctx context.Context) ([]int64, error)
}

// Admin (consumed by admin in wave 2).

// SportUpdateLog is one catalog refresh (Kotlin SportUpdateLog, without its new lessons).
type SportUpdateLog struct {
	ID              int64
	UpdateTimestamp time.Time
	Outcome         wire.SportUpdateOutcome
	DurationMillis  int64
	ReceivedLessons int
	NewLessonsAdded int
	UpdatedLessons  int
	SkippedLessons  int
	ErrorCategory   *wire.SportUpdateErrorCategory
}

// SportOutcomeRow is the refreshes of one outcome since a time (Kotlin AdminRows.kt SportOutcomeRow).
type SportOutcomeRow struct {
	Outcome             wire.SportUpdateOutcome
	Count               int64
	TotalDurationMillis int64
}

// SportErrorRow is the failed refreshes of one category since a time (Kotlin AdminRows.kt SportErrorRow).
type SportErrorRow struct {
	Category wire.SportUpdateErrorCategory
	Count    int64
}

// SportCatalogAdmin is what admin reads on the catalog refreshes.
//
// Consumer: admin (AdminSystemService). The caller holds a read-only tx. Mirrors SportUpdateLogRepository.
type SportCatalogAdmin interface {
	CountOutcomesSince(ctx context.Context, since time.Time) ([]SportOutcomeRow, error)
	CountErrorsSince(ctx context.Context, since time.Time) ([]SportErrorRow, error)
	// LastAt is the time of the latest refresh with outcome, nil when there is none.
	LastAt(ctx context.Context, outcome wire.SportUpdateOutcome) (*time.Time, error)
	// Latest are the 50 latest refreshes, newest first.
	Latest(ctx context.Context) ([]SportUpdateLog, error)
}

// SportCatalogAccountDeletion is the sport catalog's part of deleting an account (docs/ops/account-deletion.md).
//
// Consumer: users (account deletion, Kotlin AccountDeletionService). Requires the caller's tx.
type SportCatalogAccountDeletion interface {
	// DeleteAccount deletes the account's confirmed bookings.
	DeleteAccount(ctx context.Context, userID uuid.UUID) error
}
