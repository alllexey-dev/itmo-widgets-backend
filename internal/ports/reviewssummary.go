package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Provider: reviewssummary (internal/feature/reviews/summary; part of U9 in features.md): the AI summaries of teachers
// (`teacher_summaries`, `teacher_summary_state`), the Summarizer providers (Gemini, the host's Codex) behind one interface
// inside the feature, and the summary job (J17).

// TeacherSummaries shows the stored summaries.
//
// Consumer: reviews (TeacherReviewService.reviews and summaryLevels). Joins the caller's tx (read). Mirrors
// reviews/service/TeacherSummaryViews.kt.
type TeacherSummaries interface {
	// Shown is the teacher's summary when it is shown (not hidden, current), nil otherwise. Mirrors
	// TeacherSummaryViews.shown.
	Shown(ctx context.Context, teacherISU int) (*wire.TeacherSummary, error)

	// Levels are the levels in the order of isus; teachers without a shown confident summary are left out. Mirrors
	// TeacherSummaryViews.levels.
	Levels(ctx context.Context, isus []int) ([]wire.TeacherSummaryLevel, error)
}

// Admin (consumed by admin in wave 2).

// TeacherSummaryRow is a `teacher_summaries` row as the admin page reads it (Kotlin TeacherSummaryEntity).
type TeacherSummaryRow struct {
	TeacherISU    int
	InputHash     *string
	InputCount    int
	ContentHash   *string
	ContentCount  *int
	Level         *wire.SummaryLevel
	Confidence    *wire.SummaryConfidence
	Model         *string
	GeneratedAt   *time.Time
	HiddenAt      *time.Time
	HiddenBy      *uuid.UUID
	RequestedAt   *time.Time
	Attempts      int
	LastAttemptAt *time.Time
	LastError     *string
	UpdatedAt     time.Time
	// Content is the stored summary whether shown or not; nil without content or when it is unreadable
	// (TeacherSummaryViews.content).
	Content *wire.TeacherSummary
}

// SummaryRunState is the run state row (Kotlin TeacherSummaryStateEntity).
type SummaryRunState struct {
	RunningSince   *time.Time
	LastStartedAt  *time.Time
	LastFinishedAt *time.Time
	LastTrigger    *wire.SummaryRunTrigger
	LastOutcome    *wire.SummaryRunOutcome
	LastError      *string
	LastGenerated  int
	LastFailed     int
	LastRequests   int
	BudgetDay      *jsonx.LocalDate
	BudgetUsed     int
}

// SummaryProvider is the configured AI provider: its name, the model id or label ("" when not configured) and the
// credential it pays with ("" for none).
type SummaryProvider struct {
	Name  string
	Model string
	Key   wire.ServiceCredential
}

// SummariesAdmin is the admin side of the AI summaries.
//
// Consumer: admin (AdminAiSummariesService).
type SummariesAdmin interface {
	// Provider is who builds the summaries.
	Provider() SummaryProvider

	// State is the run state row. Joins the caller's tx (read).
	State(ctx context.Context) (SummaryRunState, error)

	// CountByStatus is the rows by admin status (READY, PENDING, FAILED, HIDDEN). Joins the caller's tx (read).
	// Mirrors TeacherSummaryRepository.countByStatus.
	CountByStatus(ctx context.Context) ([]LabelCount, error)

	// Page is a page of rows, most reviewed first, filtered by admin status name, and the total. Joins the caller's
	// tx (read). Mirrors TeacherSummaryRepository.findAdminPage.
	Page(ctx context.Context, status *string, page, size int) ([]TeacherSummaryRow, int64, error)

	// Find is the row of the teacher, nil when there is none. Joins the caller's tx (read).
	Find(ctx context.Context, teacherISU int) (*TeacherSummaryRow, error)

	// Request puts the teacher first in the queue with fresh attempts; the rows changed. Joins the caller's tx (the
	// caller audits in it). Mirrors TeacherSummaryRepository.request.
	Request(ctx context.Context, teacherISU int, now time.Time) (int, error)

	// SetHidden hides (hiddenAt and hiddenBy set) or shows (both nil) the summary; the rows changed. Joins the
	// caller's tx (the caller audits in it). Mirrors TeacherSummaryRepository.setHidden.
	SetHidden(ctx context.Context, teacherISU int, hiddenAt *time.Time, hiddenBy *uuid.UUID, now time.Time) (int, error)

	// StartManual claims the run lease for adminID (audited AI_SUMMARIES_RUN_STARTED), gives failed teachers fresh
	// attempts and starts a run in the background; 409 business_rule_violation when disabled or already running. Own
	// tx for the claim; call it with no tx. Mirrors TeacherSummaryService.startManual.
	StartManual(ctx context.Context, adminID uuid.UUID) error

	// RequestTeacher starts a run for a committed request unless one is going (that run picks the teacher up first);
	// nothing when disabled. No tx. Mirrors TeacherSummaryService.requestTeacher.
	RequestTeacher(ctx context.Context, teacherISU int) error
}
