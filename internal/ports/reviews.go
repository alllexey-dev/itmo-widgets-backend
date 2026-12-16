package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Provider: reviews (internal/feature/reviews; U8 in features.md): own teacher reviews, revisions, votes and review
// flows, the votes on Reviews copies, the verification queue in `teacher_reviews`, teacher display names and
// TeacherReviewController. Reviews also implements moderation's ModerationTarget for TEACHER_REVIEW (see
// moderation.go). The integrations are reviewsisu, reviewssync and reviewssummary.

// TeacherNames is the one way staff see a teacher's name: the name of an active Reviews copy, otherwise the official
// My ITMO name (at most 10 uncached lookups per call). Nothing is stored.
//
// Consumers: moderation (ModerationNoticeService, the case queue and case page of ModerationAdmin), admin
// (AdminAiSummariesService, AdminAuditPageService). No tx: it may call My ITMO; call it after the caller's tx.
// Mirrors reviews/service/TeacherDisplayNames.of.
type TeacherNames interface {
	// Of are the names of the known teachers among isus; a teacher neither source knows is absent.
	Of(ctx context.Context, isus []int) (map[int]string, error)
}

// VerificationTask is a due ISU check of a review; DueAt identifies the check, so a save by the author meanwhile is
// never overwritten (Kotlin VerificationTask).
type VerificationTask struct {
	ReviewID   uuid.UUID
	AuthorID   uuid.UUID
	AuthorISU  int
	TeacherISU int
	DueAt      time.Time
	Attempts   int
}

// ReviewVerificationQueue is the verification queue in `teacher_reviews` that the ISU job works through. Kotlin
// IsuVerificationService (reviewsisu) uses ReviewVerificationStore over reviews' own tables; the store stays with
// the tables' owner.
//
// Consumer: reviewsisu (IsuVerificationService). Every method commits in its own tx (Kotlin REQUIRES_NEW on the
// class). Mirrors reviews/service/ReviewVerificationStore.kt.
type ReviewVerificationQueue interface {
	// Due are up to limit tasks due at now.
	Due(ctx context.Context, now time.Time, limit int) ([]VerificationTask, error)

	// Candidates are the flows to check, without repeats and at most MAX_CANDIDATES: the author's loaded lessons
	// with the teacher, then the flows sent with the latest save, then the author's schedule flows, the most recently
	// seen first (schedule TeacherLessons).
	Candidates(ctx context.Context, task VerificationTask) ([]int64, error)

	// IsSportTeacher: a coach needs no ISU check, lessons in the sport catalog are enough (ADR 0037; sportcatalog
	// SportCoaches).
	IsSportTeacher(ctx context.Context, task VerificationTask) (bool, error)

	// MarkVerified, MarkSportTeacher and MarkUnverified end the task; false when the author saved meanwhile.
	MarkVerified(ctx context.Context, task VerificationTask, flowID int64, now time.Time) (bool, error)
	MarkSportTeacher(ctx context.Context, task VerificationTask, now time.Time) (bool, error)
	MarkUnverified(ctx context.Context, task VerificationTask, now time.Time) (bool, error)

	// Postpone moves the task to until, counting an attempt when countAttempt.
	Postpone(ctx context.Context, task VerificationTask, until time.Time, countAttempt bool) (bool, error)

	// PostponeAllDue moves every task due at now to until (no ISU session); the tasks moved.
	PostponeAllDue(ctx context.Context, now, until time.Time) (int, error)

	// RescheduleAllPending makes every pending task due now (a new ISU cookie); the tasks moved.
	RescheduleAllPending(ctx context.Context, now time.Time) (int, error)
}

// SummaryCandidate is an own review that may go into a teacher's AI summary: verified by ISU, not hidden, with an
// approved revision whose content is used instead of the author's current text.
type SummaryCandidate struct {
	ReviewID     uuid.UUID
	TeacherISU   int
	SubjectTitle *string
	Text         string
	// SubmittedAt is the approved revision's submission; the summary dates it by the month in the clock's zone.
	SubmittedAt time.Time
}

// SummaryCandidates are the own reviews the AI summaries read.
//
// Consumer: reviewssummary (SummaryInputSource). Joins the caller's tx (read; the summary input is read in one
// read-only tx). Mirrors TeacherReviewRepository.findSummaryCandidates with
// TeacherReviewRevisionRepository.findLatestApprovedIn.
type SummaryCandidates interface {
	// All are the candidates of every teacher.
	All(ctx context.Context) ([]SummaryCandidate, error)

	// ForTeacher are the candidates of one teacher.
	ForTeacher(ctx context.Context, teacherISU int) ([]SummaryCandidate, error)
}

// Admin and statistics (consumed by admin in wave 2).

// ReviewStatsDay is one Europe/Moscow day: own reviews created, and votes on own reviews and on Reviews copies first
// cast on it that still stand.
type ReviewStatsDay struct {
	Day                 jsonx.LocalDate
	NewReviews          int64
	ReviewVotes         int64
	ExternalReviewVotes int64
}

// ReviewStats is the review figures of one period; OwnReviews is every own review now (Kotlin ReviewStats).
type ReviewStats struct {
	OwnReviews int64
	Days       []ReviewStatsDay
}

// ReviewsAdmin is what admin reads on own reviews.
//
// Consumer: admin (AdminModerationStatsService, AdminReviewsService). The caller holds a read-only tx.
type ReviewsAdmin interface {
	// Stats mirrors ReviewStatistics.stats.
	Stats(ctx context.Context, period stats.Period) (ReviewStats, error)
	// CountByVerification mirrors TeacherReviewRepository.countByVerification.
	CountByVerification(ctx context.Context, verification wire.ReviewVerification) (int64, error)
}

// ReviewsAccountDeletion is reviews' part of deleting an account (docs/ops/account-deletion.md).
//
// Consumer: users (account deletion, Kotlin AccountDeletionService). Requires the caller's tx, which already holds
// the moderation lock of TEACHER_REVIEW.
type ReviewsAccountDeletion interface {
	// DeleteAccount deletes the account's votes on own reviews and on Reviews copies and recalculates the scores they
	// counted in; deletes the reviews others do not see now the way an author's delete does (open cases withdrawn,
	// reports removed); and moves the reviews others see to placeholderID, anonymous, with the content of their latest
	// approved revision, a pending revision withdrawn with its case, a pending ISU check ended as UNVERIFIED, no
	// candidate flows and updated_at = now.
	DeleteAccount(ctx context.Context, userID, placeholderID uuid.UUID, now time.Time) error
}
