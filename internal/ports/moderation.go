package ports

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Provider: moderation (internal/feature/moderation). It owns cases, decisions, reports, restrictions, settings and
// notices; links and reviews own their targets and plug in through the ModerationTarget SPI below. The moderator
// part of admin/service/AdminModerationService.kt moves here (ModerationAdmin), so moderation/web no longer calls
// admin.

// TargetRevisionStatus is the status of a target's revision in the shared machinery; each target maps its own
// revision status onto it (Kotlin moderation/model/TargetState.kt).
type TargetRevisionStatus string

const (
	TargetRevisionPending   TargetRevisionStatus = "PENDING"
	TargetRevisionApproved  TargetRevisionStatus = "APPROVED"
	TargetRevisionRejected  TargetRevisionStatus = "REJECTED"
	TargetRevisionWithdrawn TargetRevisionStatus = "WITHDRAWN"
)

// TargetState is what a single-target decision changes on its target and when the owner last changed it; the
// `prior_*` columns of `moderation_decisions` (Kotlin TargetState).
//
// The rule of the state a decision leaves (Kotlin TargetState.after) is After: a target applies APPROVE, REJECT,
// HIDE and RESTORE by it, and moderation tells by it that nothing changed the target since a decision it reverts.
type TargetState struct {
	RevisionStatus TargetRevisionStatus
	DecidedAt      *time.Time
	Note           *string
	HiddenAt       *time.Time
	// EditedAt is the link's or review's updated_at: only its owner moves it, a decision never does.
	EditedAt time.Time
	// FlowID is the schedule flow a link revision is shown to; nil for other targets and revisions without a flow.
	// For a link revision none means ALL (or PRIVATE, which no decision moves).
	FlowID *int64
}

// After is the state decision leaves when it takes action on s (Kotlin TargetState.after). An APPROVE of a pending
// revision and a REJECT record the decision's time and note; an APPROVE with a FlowID also moves the revision to
// that flow. 409 business_rule_violation when the revision's status refuses the action; RESTRICT_USER and
// HIDE_ALL_BY_USER act on no single target and are a programming error.
func (s TargetState) After(action wire.ModerationAction, decision ModerationDecision) (TargetState, error) {
	decided := func(status TargetRevisionStatus) TargetState {
		next := s
		next.RevisionStatus = status
		at := decision.CreatedAt
		next.DecidedAt = &at
		next.Note = decision.Note
		return next
	}
	switch action {
	case wire.ModerationActionApprove:
		var approved TargetState
		switch s.RevisionStatus {
		case TargetRevisionPending:
			approved = decided(TargetRevisionApproved)
		case TargetRevisionApproved:
			approved = s
		default:
			return s, apierr.BusinessRulef("Only a pending revision can be approved")
		}
		if decision.FlowID != nil {
			flow := *decision.FlowID
			approved.FlowID = &flow
		}
		return approved, nil
	case wire.ModerationActionReject:
		switch s.RevisionStatus {
		case TargetRevisionPending, TargetRevisionApproved:
			return decided(TargetRevisionRejected), nil
		default:
			return s, apierr.BusinessRulef("Only a pending or approved revision can be rejected")
		}
	case wire.ModerationActionHide:
		next := s
		if next.HiddenAt == nil {
			at := decision.CreatedAt
			next.HiddenAt = &at
		}
		return next, nil
	case wire.ModerationActionRestore:
		next := s
		next.HiddenAt = nil
		return next, nil
	case wire.ModerationActionDismiss:
		return s, nil
	default:
		return s, fmt.Errorf("ports: %s does not act on one target", action)
	}
}

// Equal reports whether s and o are the same state: instants compare as instants, pointers by what they point to.
func (s TargetState) Equal(o TargetState) bool {
	return s.RevisionStatus == o.RevisionStatus && sameInstant(s.DecidedAt, o.DecidedAt) && samePtr(s.Note, o.Note) &&
		sameInstant(s.HiddenAt, o.HiddenAt) && s.EditedAt.Equal(o.EditedAt) && samePtr(s.FlowID, o.FlowID)
}

func sameInstant(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func samePtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// DecisionPrior is what a revertible decision replaced: its target's state and its case's resolvedAt (nil when the
// case was open).
type DecisionPrior struct {
	Target         TargetState
	CaseResolvedAt *time.Time
}

// ModerationDecision is a moderation decision as targets see it (Kotlin ModerationDecisionEntity, immutable).
// CaseTargetType and CaseTargetID are its case's target (decision.case.targetType and targetId in Kotlin).
type ModerationDecision struct {
	ID                    uuid.UUID
	CaseID                uuid.UUID
	CaseTargetType        wire.ModerationTargetType
	CaseTargetID          uuid.UUID
	ModeratorID           *uuid.UUID
	Action                wire.ModerationAction
	Note                  *string
	RestrictionCapability *wire.RestrictionCapability
	RestrictionDays       *int
	CreatedAt             time.Time
	Actor                 wire.ModerationActor
	// Prior is set on a revertible decision by a moderator.
	Prior *DecisionPrior
	// FlowID is the flow an APPROVE moved a FLOW link revision to; nil for every other decision.
	FlowID *int64
}

// NoticeSubject is the link or the review a notice is about, as it is now (Kotlin NoticeSubject); exactly one is set.
type NoticeSubject struct {
	Link   *NoticeSubjectLink
	Review *NoticeSubjectReview
}

// NoticeSubjectLink is a link of a notice; Title and Host are of the decided revision.
type NoticeSubjectLink struct {
	ID          uuid.UUID
	SubjectID   int64
	SubjectName string
	PeriodKey   string
	Title       *string
	Host        string
}

// NoticeSubjectReview is a review of a notice; SubjectTitle is of the decided revision. Moderation names the
// teacher after its tx (reviews TeacherNames).
type NoticeSubjectReview struct {
	ID           uuid.UUID
	TeacherISU   int
	SubjectTitle *string
}

// CaseTargetSummary is what a queue row shows about one target; moderation resolves OwnerID with the other authors
// of the page (Kotlin CaseTargetSummary).
type CaseTargetSummary struct {
	Revision *wire.SubjectLinkRevision
	Link     *wire.AdminLinkSummary
	OwnerID  uuid.UUID
	Review   *wire.AdminReviewSummary
}

// ModerationTarget is one kind of case target. The shared machinery owns cases, decisions, the revert window,
// authorization and the audit; each target owns its rows: Apply carries a decision out on them and Revert undoes a
// revertible one.
//
// This is moderation's SPI: moderation consumes it (ModerationService, ModerationReportService,
// ModerationNoticeService, the admin case queue), links implements it for SUBJECT_RESOURCE (SubjectLinkService) and
// reviews for TEACHER_REVIEW (TeacherReviewService). A target reaches moderation through ModerationTargetRegistry;
// moderation looks it up by type at the call (Kotlin ModerationTargets.forType: a type nobody registered is 400
// invalid_request_data "Unsupported moderation target"). Every method joins moderation's tx, which holds the advisory
// lock of the target type.
type ModerationTarget interface {
	TargetType() wire.ModerationTargetType

	// OwnerID is the author of the target.
	OwnerID(ctx context.Context, targetID uuid.UUID) (uuid.UUID, error)

	IsReportable(ctx context.Context, targetID, reporterID uuid.UUID) (bool, error)

	// State is what a revertible decision would change on the target; nil when it was deleted.
	State(ctx context.Context, targetID uuid.UUID) (*TargetState, error)

	// Apply carries decision's action out on the target's rows (DISMISS dismisses the reports through Reports;
	// HIDE_ALL_BY_USER hides the owner's published targets and withdraws their other cases).
	Apply(ctx context.Context, action wire.ModerationAction, targetID uuid.UUID, decision ModerationDecision) error

	// ApprovalFlow is the flow an APPROVE records when a moderator asks to show the target to flowID instead: nil
	// when it already has that flow. 400 invalid_request_data when flowID is not one the author could pick; a target
	// without flows always refuses ("The target has no flow to change", the Kotlin default).
	ApprovalFlow(ctx context.Context, targetID uuid.UUID, flowID int64) (*int64, error)

	// Revert undoes the revertible decision: the target takes back decision.Prior.Target and whatever else Apply
	// changed returns too. Moderation holds the locks and has checked that State is still what the decision left.
	Revert(ctx context.Context, targetID uuid.UUID, decision ModerationDecision) error

	// CanAutoApprove: whether a POLICY approval may publish the target now (Kotlin default true).
	CanAutoApprove(ctx context.Context, targetID uuid.UUID) (bool, error)

	// Describe is the target as the case page shows it to viewerID.
	Describe(ctx context.Context, targetID, viewerID uuid.UUID) (wire.ModerationCaseTarget, error)

	// Summaries are queue rows of the existing targets among targetIDs in a fixed number of queries; deleted
	// targets are absent (Kotlin default: empty).
	Summaries(ctx context.Context, targetIDs []uuid.UUID) (map[uuid.UUID]CaseTargetSummary, error)

	// NoticeSubjects are what the author's notices name, in a fixed number of queries; deleted targets are absent
	// (Kotlin default: empty).
	NoticeSubjects(ctx context.Context, targetIDs []uuid.UUID) (map[uuid.UUID]NoticeSubject, error)
}

// ModerationTargetRegistry is where a feature hands moderation its ModerationTarget. Moderation is built before links
// and reviews (internal/app/modules.go), so the target's wire file registers it after building its own module:
//
//	if r := provided[ports.ModerationTargetRegistry](a); r != nil {
//		r.Register(m.ModerationTarget())
//	}
//
// A nil registry means moderation is switched off: nothing to register. Moderation looks targets up only when a
// request or a job needs one, never while modules are built.
//
// Provider: moderation. Consumers: the wire files of links (SUBJECT_RESOURCE) and reviews (TEACHER_REVIEW).
type ModerationTargetRegistry interface {
	// Register makes target the one of its TargetType. A second target of the same type panics: two modules claim it.
	Register(target ModerationTarget)
}

// ModerationCases opens and closes the cases of a target.
//
// Consumers: links (SubjectLinkService, FlowLinkIsuQueue), reviews (TeacherReviewService). Mirrors ModerationService.
type ModerationCases interface {
	// Lock takes the advisory transaction lock of the target type (`hashtextextended('moderation:' || type, 0)`),
	// which serializes submissions, votes, reports and decisions of that type. Requires the caller's tx.
	Lock(ctx context.Context, targetType wire.ModerationTargetType) error

	// OpenCase returns the open case of the target, or opens one with reason; the id of the case. Joins the
	// caller's tx (takes Lock).
	OpenCase(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID,
		reason wire.ModerationCaseReason) (uuid.UUID, error)

	// ApproveByPolicy records an automatic approval as a resolved SUBMISSION case with a POLICY decision and no
	// moderator; the caller has already published the target. Joins the caller's tx (takes Lock).
	ApproveByPolicy(ctx context.Context, targetType wire.ModerationTargetType,
		targetID uuid.UUID) (ModerationDecision, error)

	// ApproveOpenByPolicy resolves the open SUBMISSION case of the target with a POLICY approval and note, applies
	// it through the target and queues the author's notice due now. False when no such case is open (a moderator
	// decided first) or the target refuses an automatic approval. Joins the caller's tx (takes Lock; links calls it
	// in its own tx per check).
	ApproveOpenByPolicy(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID,
		note string) (bool, error)

	// Withdraw withdraws the open case of the target, if any; by is the HIDE_ALL_BY_USER decision whose sweep
	// withdraws it, nil otherwise. Joins the caller's tx (takes Lock).
	Withdraw(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID, by *ModerationDecision) error

	// DecidableCases is, for each of targetIDs that has one, the case a moderator can still decide: the open one,
	// else the latest resolved one, which takes HIDE and RESTORE. Withdrawn cases take nothing and do not count.
	DecidableCases(ctx context.Context, targetType wire.ModerationTargetType,
		targetIDs []uuid.UUID) (map[uuid.UUID]uuid.UUID, error)
}

// Reports are the user reports on targets.
//
// Consumers: links (SubjectLinkService, SubjectLinkViews), reviews (TeacherReviewService, TeacherReviewViews).
// Every method joins the caller's tx. Mirrors ModerationReportService and the ModerationReportRepository queries the
// targets call directly.
type Reports interface {
	// Report records reporterID's report and opens a REPORTS case at the threshold; the target's active reports.
	// Checks the REPORT restriction, the reason for reviews, the comment length, the daily limit, IsReportable and
	// a repeated report (Kotlin ModerationReportService.report; takes Lock and the reporter's row lock).
	Report(ctx context.Context, reporterID uuid.UUID, targetType wire.ModerationTargetType, targetID uuid.UUID,
		request wire.ModerationReportRequest) ([]wire.ModerationReport, error)

	// DismissAll dismisses the active reports on decision's target, recording the decision on each.
	DismissAll(ctx context.Context, decision ModerationDecision) error

	// RestoreDismissedBy undoes DismissAll of decision: exactly the reports it dismissed become active again.
	RestoreDismissedBy(ctx context.Context, decision ModerationDecision) error

	// DeleteAllFor deletes every report on the target.
	DeleteAllFor(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID) error

	// ActiveFor are the target's active reports.
	ActiveFor(ctx context.Context, targetType wire.ModerationTargetType,
		targetID uuid.UUID) ([]wire.ModerationReport, error)

	// DismissedCountOf is the reports of reporterID a decision dismissed (SubmitterHistory.dismissedReports).
	// Mirrors ModerationReportRepository.countByReporterIdAndDismissedAtIsNotNull.
	DismissedCountOf(ctx context.Context, reporterID uuid.UUID) (int64, error)

	// HasReported mirrors ModerationReportRepository.existsByTargetAndReporter.
	HasReported(ctx context.Context, targetType wire.ModerationTargetType, targetID, reporterID uuid.UUID) (bool, error)

	// ReportedTargetIDs are the targets among targetIDs reporterID has reported. Mirrors
	// ModerationReportRepository.findReportedTargetIds.
	ReportedTargetIDs(ctx context.Context, targetType wire.ModerationTargetType, targetIDs []uuid.UUID,
		reporterID uuid.UUID) ([]uuid.UUID, error)
}

// Restrictions are the restrictions a moderator put on users.
//
// Consumers: links (SubjectLinkService), reviews (TeacherReviewService), users (UserController: capabilities of
// `/api/users/me`). Joins the caller's tx (read). Mirrors RestrictionService.
type Restrictions interface {
	// ActiveFor are the user's restrictions in force. Mirrors RestrictionService.activeFor.
	ActiveFor(ctx context.Context, userID uuid.UUID) ([]wire.UserRestriction, error)

	// Require fails with 403 restricted (the capability and the expiry in the details) while capability or ALL is
	// in force. Mirrors RestrictionService.require.
	Require(ctx context.Context, userID uuid.UUID, capability wire.RestrictionCapability) error
}

// ModerationPolicies are the per-type moderation settings.
//
// Consumers: links (SubjectLinkService), reviews (TeacherReviewService). Joins the caller's tx (read). Mirrors
// ModerationSettingsService.policy.
type ModerationPolicies interface {
	Policy(ctx context.Context, targetType wire.ModerationTargetType) (wire.ModerationPolicy, error)
}

// Admin and statistics (consumed by admin in wave 2).

// ModerationAdmin is the moderator and admin page of moderation, re-homed from AdminModerationService. Each method
// authorizes the caller itself (moderator for cases and restrictions, admin for settings). Teacher names are
// looked up after the database tx (reviews TeacherNames).
//
// Consumers: admin (AdminModerationController), and moderation's own ModerationController (`PUT
// /api/moderation/settings`, the legacy route, which called AdminModerationService.updateSettings in Kotlin).
type ModerationAdmin interface {
	// Cases is a page of cases: open ones oldest first (the queue), closed ones most recently resolved first. Own
	// read-only tx, then the teacher names; call it with no tx. Mirrors AdminModerationService.cases.
	Cases(ctx context.Context, moderatorID uuid.UUID, status wire.ModerationCaseStatus, reason *wire.ModerationCaseReason,
		page, size int) (wire.AdminPage[wire.AdminCaseItem], error)

	// Case mirrors AdminModerationService.case (ModerationService.case plus the teacher name). No tx.
	Case(ctx context.Context, moderatorID, caseID uuid.UUID) (wire.ModerationCase, error)

	// Decide mirrors AdminModerationService.decide (ModerationService.decide in its own tx, then the teacher name).
	Decide(ctx context.Context, moderatorID, caseID uuid.UUID,
		request wire.ModerationDecisionRequest) (wire.ModerationCase, error)

	// Revert mirrors AdminModerationService.revert (ModerationService.revert in its own tx, then the teacher name).
	Revert(ctx context.Context, moderatorID, caseID, decisionID uuid.UUID) (wire.ModerationCase, error)

	// Restrictions is a page of restrictions, newest first; query matches an ISU prefix or a part of the user's
	// name. Joins the caller's tx (read). Mirrors AdminModerationService.restrictions.
	Restrictions(ctx context.Context, moderatorID uuid.UUID, isu *int, query *string, activeOnly bool,
		page, size int) (wire.AdminPage[wire.AdminRestriction], error)

	// RevokeRestriction mirrors RestrictionService.revoke. Joins the caller's tx.
	RevokeRestriction(ctx context.Context, moderatorID, restrictionID uuid.UUID) error

	// Settings mirrors AdminModerationService.settings (admin only). Joins the caller's tx (read).
	Settings(ctx context.Context, adminID uuid.UUID) (wire.ModerationSettings, error)

	// UpdateSettings stores the policies under the locks of every target type and audits every changed key with
	// its old and new value (admin only). Joins the caller's tx. Mirrors AdminModerationService.updateSettings.
	UpdateSettings(ctx context.Context, adminID uuid.UUID,
		request wire.ModerationSettings) (wire.ModerationSettings, error)
}

// ModerationStatsDay is one Europe/Moscow day of the moderation figures (Kotlin ModerationStatsDay).
type ModerationStatsDay struct {
	Day            jsonx.LocalDate
	CasesOpened    int64
	CasesResolved  int64
	CasesWithdrawn int64
	Backlog        int64
	Reports        int64
}

// ModerationCaseStats is the cases of one target type and reason opened in the period and how they ended so far.
type ModerationCaseStats struct {
	TargetType              wire.ModerationTargetType
	Reason                  wire.ModerationCaseReason
	Opened                  int64
	Resolved                int64
	Withdrawn               int64
	MedianSecondsToDecision *int64
	MaxSecondsToDecision    *int64
}

// ModerationDecisionCount is the decisions of one target type, action and actor made in the period.
type ModerationDecisionCount struct {
	TargetType wire.ModerationTargetType
	Action     wire.ModerationAction
	Actor      wire.ModerationActor
	Count      int64
}

// ModerationReportStats is the reports of one target type and reason created in the period, and how many are
// dismissed now.
type ModerationReportStats struct {
	TargetType wire.ModerationTargetType
	Reason     wire.ReportReason
	Total      int64
	Dismissed  int64
}

// ModerationStats is the moderation figures of one period (Kotlin ModerationStats).
type ModerationStats struct {
	Days      []ModerationStatsDay
	Cases     []ModerationCaseStats
	Decisions []ModerationDecisionCount
	Reports   []ModerationReportStats
}

// UserCountRow is a count per user (Kotlin AdminRows.kt UserCountRow).
type UserCountRow struct {
	UserID uuid.UUID
	Count  int64
}

// AdminRestrictionRow is a restriction of an admin list (Kotlin AdminRows.kt AdminRestrictionRow).
type AdminRestrictionRow struct {
	ID            uuid.UUID
	UserID        uuid.UUID
	Capability    wire.RestrictionCapability
	Reason        string
	StartsAt      time.Time
	ExpiresAt     *time.Time
	RevokedAt     *time.Time
	RevokedByISU  *int
	RevokedByName *string
	CaseID        uuid.UUID
}

// ModerationReads is what other admin pages read on moderation.
//
// Consumer: admin (AdminModerationStatsService, AdminDashboardService, AdminUsersService). The caller holds a
// read-only tx.
type ModerationReads interface {
	// Stats mirrors ModerationStatistics.stats.
	Stats(ctx context.Context, period stats.Period) (ModerationStats, error)
	// CountCasesByStatus mirrors ModerationCaseRepository.countByStatus.
	CountCasesByStatus(ctx context.Context, status wire.ModerationCaseStatus) (int64, error)
	// CountActiveRestrictionsByUsers mirrors UserRestrictionRepository.countActiveByUsers.
	CountActiveRestrictionsByUsers(ctx context.Context, userIDs []uuid.UUID, now time.Time) ([]UserCountRow, error)
	// RestrictedUserIDs are the users with a restriction in force at now (the `restricted` filter of the admin user
	// list, UserSearch.RestrictedIDs).
	RestrictedUserIDs(ctx context.Context, now time.Time) ([]uuid.UUID, error)
	// RestrictionRows is a page of restriction rows (newest first) and the total, filtered by isu, a name pattern or
	// an ISU prefix. Mirrors UserRestrictionRepository.findAdminPage (AdminUsersService reads the history of one user).
	RestrictionRows(ctx context.Context, isu *int, activeOnly bool, now time.Time, page, size int, pattern *string,
		isuPrefix string) ([]AdminRestrictionRow, int64, error)
}

// ModerationAccountDeletion is moderation's part of deleting an account (docs/ops/account-deletion.md).
//
// Consumer: users (account deletion, Kotlin AccountDeletionService). Requires the caller's tx.
type ModerationAccountDeletion interface {
	// DeleteAccount keeps the history whole under placeholderID (the reports the account filed, its decisions and
	// reverts, the restrictions it revoked, the settings it changed), then deletes the notices the account was told
	// of and the restrictions put on it.
	DeleteAccount(ctx context.Context, userID, placeholderID uuid.UUID) error
}
