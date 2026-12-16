package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Provider: links (internal/feature/links). Links also implements moderation's ModerationTarget for
// SUBJECT_RESOURCE (see moderation.go).

// FlowLinkCheck is a due ISU check of a pending FLOW revision; DueAt identifies the check, so a newer save by the
// author is never overwritten (Kotlin FlowLinkCheck).
type FlowLinkCheck struct {
	RevisionID uuid.UUID
	AuthorISU  int
	FlowID     int64
	DueAt      time.Time
	Attempts   int
}

// FlowLinkIsuQueue is the ISU check queue of pending FLOW revisions in `subject_link_revisions`. ISU only ever
// approves: every other outcome leaves the revision to moderators.
//
// Consumer: reviewsisu (IsuVerificationService). Every method commits in its own tx (Kotlin REQUIRES_NEW on the
// class); the ISU job calls it between its ISU requests, with no tx. Mirrors links/service/FlowLinkIsuQueue.kt.
type FlowLinkIsuQueue interface {
	// Due are up to limit checks due at now, oldest due first.
	Due(ctx context.Context, now time.Time, limit int) ([]FlowLinkCheck, error)

	// Approve publishes the revision with a POLICY decision (ModerationCases.ApproveOpenByPolicy) when check is
	// still the one started and its SUBMISSION case is still open; a moderator's decision, a newer revision or a
	// hidden link wins over ISU. flowSize goes into the decision note.
	Approve(ctx context.Context, check FlowLinkCheck, flowSize int) (bool, error)

	// LeaveToModerators ends the check without a decision.
	LeaveToModerators(ctx context.Context, check FlowLinkCheck) (bool, error)

	// Postpone moves the check to until and counts an attempt.
	Postpone(ctx context.Context, check FlowLinkCheck, until time.Time) (bool, error)

	// PostponeAllDue moves every check due at now to until (no ISU session); the checks moved.
	PostponeAllDue(ctx context.Context, now, until time.Time) (int, error)

	// RescheduleAllPending makes every pending check due now with no attempts (a new ISU cookie); the checks moved.
	RescheduleAllPending(ctx context.Context, now time.Time) (int, error)
}

// SharedLinkContent is the approved content of a link a viewer sees (Kotlin SharedLinkContent).
type SharedLinkContent struct {
	Visibility    wire.LinkVisibility
	NormalizedURL string
}

// SharedLinks tells sheets which sheet URLs are shared through links.
//
// Consumer: sheets (SheetRuleService, SheetRuleJob). Joins the caller's tx (read). Mirrors SubjectLinkService.
type SharedLinks interface {
	// SharedContent is the approved content of link id that viewerID sees; nil when the link is missing or not shown
	// to the viewer. Mirrors SubjectLinkService.sharedContent.
	SharedContent(ctx context.Context, viewerID, id uuid.UUID) (*SharedLinkContent, error)

	// IsShared reports whether some link shows normalizedURL to a flow or everybody right now. Mirrors
	// SubjectLinkService.isShared.
	IsShared(ctx context.Context, normalizedURL string) (bool, error)
}

// Admin and statistics (consumed by admin in wave 2).

// LinksAdmin is what admin reads on links.
//
// Consumer: admin (AdminModerationStatsService, AdminDashboardService, AdminUsersService). The caller holds a
// read-only tx. Mirrors LinkStatistics and SubjectLinkRepository.
type LinksAdmin interface {
	// VotesPerDay is the zero-filled votes of the period. Mirrors LinkStatistics.votesPerDay.
	VotesPerDay(ctx context.Context, period stats.Period) ([]stats.DayCount, error)
	CountByOwner(ctx context.Context, ownerID uuid.UUID) (int64, error)
	// CountByOwnerStatus is the links by the status of their newest revision.
	CountByOwnerStatus(ctx context.Context) ([]LabelCount, error)
	// CountCreatedPerDay labels are days of zone (an IANA name) since from.
	CountCreatedPerDay(ctx context.Context, from time.Time, zone string) ([]LabelCount, error)
}

// LinksAccountDeletion is links' part of deleting an account (docs/ops/account-deletion.md).
//
// Consumer: users (account deletion, Kotlin AccountDeletionService). Requires the caller's tx, which already holds
// the moderation lock of SUBJECT_RESOURCE.
type LinksAccountDeletion interface {
	// DeleteAccount deletes the account's votes and recalculates the scores they counted in; deletes the links others
	// do not see now the way an owner's delete does (open cases withdrawn, reports removed); moves the links others
	// see to placeholderID with the content of their latest approved revision, a pending revision withdrawn with its
	// case, no flow options and updated_at = now; and deletes the account's pins. The flows of the moved links are
	// returned: schedule copies them to the placeholder, they label its FLOW links.
	DeleteAccount(ctx context.Context, userID, placeholderID uuid.UUID, now time.Time) ([]ScheduleFlowKey, error)
}
