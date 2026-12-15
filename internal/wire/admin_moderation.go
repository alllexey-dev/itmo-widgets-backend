package wire

import (
	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// AdminLinkSummary is the link state next to a reviewed revision; the content itself is in the revision.
type AdminLinkSummary struct {
	ID          uuid.UUID `json:"id"`
	SubjectID   int64     `json:"subjectId"`
	SubjectName string    `json:"subjectName"`
	PeriodKey   string    `json:"periodKey"`
	Score       int       `json:"score"`
	Hidden      bool      `json:"hidden"`
}

// AdminReviewSummary is a teacher review in the moderation queue; Excerpt is the first 160 characters of the
// reviewed revision's text and RevisionStatus its status. TeacherName is the name of an active Reviews copy,
// otherwise the official name, resolved after the transaction and never stored; null when unknown or not looked up
// yet.
type AdminReviewSummary struct {
	ID             uuid.UUID            `json:"id"`
	TeacherISU     int                  `json:"teacherIsu"`
	SubjectTitle   *string              `json:"subjectTitle"`
	Excerpt        string               `json:"excerpt"`
	Score          int                  `json:"score"`
	Hidden         bool                 `json:"hidden"`
	Anonymous      bool                 `json:"anonymous"`
	RevisionStatus ReviewRevisionStatus `json:"revisionStatus"`
	TeacherName    *string              `json:"teacherName"`
}

// AdminCaseOutcome is the latest resolving decision of a resolved case; ModeratorISU and ModeratorName are null for
// a POLICY one.
type AdminCaseOutcome struct {
	Action        ModerationAction `json:"action"`
	Actor         ModerationActor  `json:"actor"`
	DecidedAt     jsonx.Instant    `json:"decidedAt"`
	ModeratorISU  *int             `json:"moderatorIsu"`
	ModeratorName *string          `json:"moderatorName"`
	Note          *string          `json:"note"`
}

// AdminCaseItem is a moderation queue row. A subject link row has Revision and Link, a teacher review row has
// Review; the target fields and the author are null when the target was deleted.
type AdminCaseItem struct {
	ID         uuid.UUID            `json:"id"`
	TargetType ModerationTargetType `json:"targetType"`
	Status     ModerationCaseStatus `json:"status"`
	Reason     ModerationCaseReason `json:"reason"`
	OpenedAt   jsonx.Instant        `json:"openedAt"`
	ResolvedAt *jsonx.Instant       `json:"resolvedAt"`
	Revision   *SubjectLinkRevision `json:"revision"`
	Link       *AdminLinkSummary    `json:"link"`
	Review     *AdminReviewSummary  `json:"review"`
	Author     *AdminUserSummary    `json:"author"`
	// ReportCount counts the active (not dismissed) reports on the target.
	ReportCount int64 `json:"reportCount"`
	// Outcome is null for an open or withdrawn case.
	Outcome *AdminCaseOutcome `json:"outcome"`
	// WithdrawnByCaseID is the case whose HIDE_ALL_BY_USER decision withdrew this one; null for any other case.
	WithdrawnByCaseID *uuid.UUID `json:"withdrawnByCaseId"`
}

type AdminRestriction struct {
	ID            uuid.UUID             `json:"id"`
	User          AdminUserSummary      `json:"user"`
	Capability    RestrictionCapability `json:"capability"`
	Reason        string                `json:"reason"`
	StartsAt      jsonx.Instant         `json:"startsAt"`
	ExpiresAt     *jsonx.Instant        `json:"expiresAt"`
	RevokedAt     *jsonx.Instant        `json:"revokedAt"`
	RevokedByISU  *int                  `json:"revokedByIsu"`
	RevokedByName *string               `json:"revokedByName"`
	Active        bool                  `json:"active"`
	// CaseID is the case whose RESTRICT_USER decision created the restriction.
	CaseID uuid.UUID `json:"caseId"`
}
