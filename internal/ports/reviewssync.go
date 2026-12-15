package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Provider: reviewssync (internal/feature/reviews/sync; part of U9 in features.md): the Reviews project client and the
// sync job (J16) that keeps `external_teacher_reviews` and `external_review_sync_state`. The copies are read and
// voted on by reviews, read by reviewssummary, and named by reviews' TeacherNames; in Kotlin all of them use
// ExternalTeacherReviewRepository directly.

// ReviewProvider is the provider of a review copy (Kotlin ReviewProvider; one provider today).
type ReviewProvider string

const ReviewProviderReviewsWorkGd ReviewProvider = "REVIEWS_WORK_GD"

// ExternalReview is a copy of a provider's teacher review (Kotlin ExternalTeacherReviewEntity). The sync updates it
// in place and sets RemovedAt when the provider drops it; Score is the sum of the votes on it (reviews writes it).
type ExternalReview struct {
	ID           uuid.UUID
	Provider     ReviewProvider
	ExternalID   int64
	TeacherISU   int
	TeacherName  string
	SubjectTitle *string
	SourceTitle  *string
	SourceLink   *string
	// DateRaw is the provider's date as written; empty when it has none.
	DateRaw           string
	WrittenOn         *jsonx.LocalDate
	WrittenBeforeYear *int
	Text              string
	FirstSeenAt       time.Time
	LastSeenAt        time.Time
	RemovedAt         *time.Time
	Score             int
}

// ExternalReviews are the active copies of the current provider (REVIEWS_WORK_GD).
//
// Consumers: reviews (TeacherReviewService, TeacherReviewViews, TeacherDisplayNames), reviewssummary
// (SummaryInputSource). Every method joins the caller's tx.
type ExternalReviews interface {
	// ActiveForTeacher mirrors ExternalTeacherReviewRepository.findAllByProviderAndTeacherIsuAndRemovedAtIsNull.
	ActiveForTeacher(ctx context.Context, teacherISU int) ([]ExternalReview, error)

	// AllActive mirrors ExternalTeacherReviewRepository.findAllByProviderAndRemovedAtIsNull.
	AllActive(ctx context.Context) ([]ExternalReview, error)

	// ActiveCopy is the copy of id while it is active and of the current provider, nil otherwise (Kotlin
	// TeacherReviewService.activeCopy over findById).
	ActiveCopy(ctx context.Context, id uuid.UUID) (*ExternalReview, error)

	// SetScore stores the sum of the votes on the copy after reviews changed one (Kotlin `copy.score = ...;
	// copies.save(copy)`). Joins the caller's tx, which holds the vote write.
	SetScore(ctx context.Context, id uuid.UUID, score int) error

	// ActiveTeacherNames are the teacher names of the active copies among isus. Mirrors
	// ExternalTeacherReviewRepository.findActiveTeacherNames.
	ActiveTeacherNames(ctx context.Context, isus []int) (map[int]string, error)
}

// Admin (consumed by admin in wave 2).

// ReviewSyncState is the sync's state row of the provider (Kotlin ExternalReviewSyncStateEntity, without the ETag).
type ReviewSyncState struct {
	RunningSince  *time.Time
	LastCheckedAt *time.Time
	LastChangedAt *time.Time
	LastSuccessAt *time.Time
	LastOutcome   *wire.ReviewSyncOutcome
	LastError     *string
	LastAdded     int
	LastUpdated   int
	LastRemoved   int
	TeachersTotal int
	ReviewsTotal  int
}

// ReviewCopyCounts are the copies of the provider: all, active, removed, and the teachers with an active one.
type ReviewCopyCounts struct {
	Total          int64
	Active         int64
	Removed        int64
	ActiveTeachers int64
}

// ReviewsSyncAdmin is the admin side of the Reviews sync.
//
// Consumer: admin (AdminReviewsService).
type ReviewsSyncAdmin interface {
	// State is the provider's state row. Joins the caller's tx (read).
	State(ctx context.Context) (ReviewSyncState, error)

	// Counts mirrors the four ExternalTeacherReviewRepository counts. Joins the caller's tx (read).
	Counts(ctx context.Context) (ReviewCopyCounts, error)

	// StartManual claims the sync lease for adminID (audited REVIEWS_SYNC_STARTED) and starts a run in the
	// background; 409 business_rule_violation when the sync is disabled or already running. Own tx for the claim; call it
	// with no tx. Mirrors ReviewsSyncService.startManual.
	StartManual(ctx context.Context, adminID uuid.UUID) error
}
