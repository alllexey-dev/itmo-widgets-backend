package wire

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

type ModerationTargetType string

const (
	ModerationTargetTypeSubjectResource ModerationTargetType = "SUBJECT_RESOURCE"
	ModerationTargetTypeTeacherReview   ModerationTargetType = "TEACHER_REVIEW"
)

func (ModerationTargetType) EnumValues() []string {
	return []string{"SUBJECT_RESOURCE", "TEACHER_REVIEW"}
}

type ModerationCaseStatus string

const (
	ModerationCaseStatusOpen      ModerationCaseStatus = "OPEN"
	ModerationCaseStatusResolved  ModerationCaseStatus = "RESOLVED"
	ModerationCaseStatusWithdrawn ModerationCaseStatus = "WITHDRAWN"
)

func (ModerationCaseStatus) EnumValues() []string { return []string{"OPEN", "RESOLVED", "WITHDRAWN"} }

type ModerationCaseReason string

const (
	ModerationCaseReasonSubmission ModerationCaseReason = "SUBMISSION"
	ModerationCaseReasonReports    ModerationCaseReason = "REPORTS"
	ModerationCaseReasonVotes      ModerationCaseReason = "VOTES"
)

func (ModerationCaseReason) EnumValues() []string { return []string{"SUBMISSION", "REPORTS", "VOTES"} }

// ReportReason is read from an enum name string only. OFFENSIVE, WRONG_TEACHER, SPAM and OTHER are the reasons a
// teacher review can be reported for.
type ReportReason string

const (
	ReportReasonBroken       ReportReason = "BROKEN"
	ReportReasonWrongSubject ReportReason = "WRONG_SUBJECT"
	ReportReasonSpam         ReportReason = "SPAM"
	ReportReasonOther        ReportReason = "OTHER"
	ReportReasonOffensive    ReportReason = "OFFENSIVE"
	ReportReasonWrongTeacher ReportReason = "WRONG_TEACHER"
)

func (ReportReason) EnumValues() []string {
	return []string{"BROKEN", "WRONG_SUBJECT", "SPAM", "OTHER", "OFFENSIVE", "WRONG_TEACHER"}
}

type ModerationActor string

const (
	ModerationActorModerator ModerationActor = "MODERATOR"
	ModerationActorPolicy    ModerationActor = "POLICY"
)

func (ModerationActor) EnumValues() []string { return []string{"MODERATOR", "POLICY"} }

// ModerationAction is read from an enum name string only. RESTRICT_USER and HIDE_ALL_BY_USER leave the case open
// for the next decision; every other action resolves it.
type ModerationAction string

const (
	ModerationActionApprove       ModerationAction = "APPROVE"
	ModerationActionReject        ModerationAction = "REJECT"
	ModerationActionHide          ModerationAction = "HIDE"
	ModerationActionRestore       ModerationAction = "RESTORE"
	ModerationActionDismiss       ModerationAction = "DISMISS"
	ModerationActionRestrictUser  ModerationAction = "RESTRICT_USER"
	ModerationActionHideAllByUser ModerationAction = "HIDE_ALL_BY_USER"
)

func (ModerationAction) EnumValues() []string {
	return []string{"APPROVE", "REJECT", "HIDE", "RESTORE", "DISMISS", "RESTRICT_USER", "HIDE_ALL_BY_USER"}
}

// ModerationOutcome is what a decision the author should know of did to their link or review
// (docs/contracts/notifications.md).
type ModerationOutcome string

const (
	ModerationOutcomeApproved ModerationOutcome = "APPROVED"
	ModerationOutcomeRejected ModerationOutcome = "REJECTED"
	ModerationOutcomeHidden   ModerationOutcome = "HIDDEN"
	ModerationOutcomeRestored ModerationOutcome = "RESTORED"
)

func (ModerationOutcome) EnumValues() []string {
	return []string{"APPROVED", "REJECTED", "HIDDEN", "RESTORED"}
}

// RestrictionCapability is read from an enum name string only.
type RestrictionCapability string

const (
	RestrictionCapabilitySubmitResources RestrictionCapability = "SUBMIT_RESOURCES"
	RestrictionCapabilityVote            RestrictionCapability = "VOTE"
	RestrictionCapabilityReport          RestrictionCapability = "REPORT"
	RestrictionCapabilityWriteReviews    RestrictionCapability = "WRITE_REVIEWS"
	RestrictionCapabilityAll             RestrictionCapability = "ALL"
)

func (RestrictionCapability) EnumValues() []string {
	return []string{"SUBMIT_RESOURCES", "VOTE", "REPORT", "WRITE_REVIEWS", "ALL"}
}

// ModerationPolicy is the policy of one target type. Wire fields are camelCase.
type ModerationPolicy struct {
	Premoderation        bool `json:"premoderation"`
	ReportThreshold      int  `json:"reportThreshold"`
	VoteThreshold        int  `json:"voteThreshold"`
	DailySubmissionLimit int  `json:"dailySubmissionLimit"`
	DailyReportLimit     int  `json:"dailyReportLimit"`
}

func (p *ModerationPolicy) SetDefaults() {
	p.Premoderation = true
	p.ReportThreshold = 3
	p.VoteThreshold = -3
	p.DailySubmissionLimit = 20
	p.DailyReportLimit = 10
}

// ModerationSettings is both the response and the request body of the settings routes.
type ModerationSettings struct {
	Policies map[ModerationTargetType]ModerationPolicy `json:"policies" jsonx:"required"`
}

// moderationSettingsFields has the fields of ModerationSettings without its methods.
type moderationSettingsFields ModerationSettings

// UnmarshalJSON refuses a policy key that is not a target type, as an enum map key is refused in Kotlin; jsonx does
// not check the keys of a map.
func (s *ModerationSettings) UnmarshalJSON(raw []byte) error { return s.decode(raw, jsonx.Unmarshal) }

// UnmarshalFixture is UnmarshalJSON with unknown keys refused.
func (s *ModerationSettings) UnmarshalFixture(raw []byte) error {
	return s.decode(raw, jsonx.UnmarshalStrict)
}

func (s *ModerationSettings) decode(raw []byte, unmarshal func([]byte, any) error) error {
	var fields moderationSettingsFields
	if err := unmarshal(raw, &fields); err != nil {
		return nested(err)
	}
	for targetType := range fields.Policies {
		if !slices.Contains(targetType.EnumValues(), string(targetType)) {
			return &jsonx.Error{Msg: "policies: unknown enum value"}
		}
	}
	*s = ModerationSettings(fields)
	return nil
}

// nested turns an error of an inner jsonx call into one the outer decoder puts its own path in front of.
func nested(err error) error {
	var je *jsonx.Error
	if errors.As(err, &je) && je.Path != "" {
		return &jsonx.Error{Msg: je.Path + ": " + je.Msg, Err: je.Err}
	}
	return err
}

type ModerationReport struct {
	Reason    ReportReason  `json:"reason"`
	Comment   *string       `json:"comment"`
	CreatedAt jsonx.Instant `json:"createdAt"`
}

type ModerationReportRequest struct {
	Reason  ReportReason `json:"reason" jsonx:"required"`
	Comment *string      `json:"comment"`
}

type UserRestriction struct {
	ID         uuid.UUID             `json:"id"`
	Capability RestrictionCapability `json:"capability"`
	Reason     string                `json:"reason"`
	StartsAt   jsonx.Instant         `json:"startsAt"`
	ExpiresAt  *jsonx.Instant        `json:"expiresAt"`
}

type RestrictionRequest struct {
	Capability RestrictionCapability `json:"capability" jsonx:"required"`
	Days       *int                  `json:"days"`
}

// ModerationDecisionRequest: FlowID only with APPROVE of a FLOW or ALL link revision: one of the revision's flow
// options to show it to instead of the submitted flow, or instead of everyone.
type ModerationDecisionRequest struct {
	Action      ModerationAction    `json:"action" jsonx:"required"`
	Note        *string             `json:"note"`
	Restriction *RestrictionRequest `json:"restriction"`
	FlowID      *int64              `json:"flowId"`
}

type ModerationDecision struct {
	ID          uuid.UUID           `json:"id"`
	ModeratorID *uuid.UUID          `json:"moderatorId"`
	Action      ModerationAction    `json:"action"`
	Note        *string             `json:"note"`
	Restriction *RestrictionRequest `json:"restriction"`
	CreatedAt   jsonx.Instant       `json:"createdAt"`
	Actor       ModerationActor     `json:"actor"`
	// RevertedAt is when the decision was reverted; a reverted decision stays in the list.
	RevertedAt *jsonx.Instant `json:"revertedAt"`
	// RevertibleUntil is the end of the revert window, set only while the caller may still revert this decision.
	RevertibleUntil *jsonx.Instant `json:"revertibleUntil"`
	// FlowID is the flow an APPROVE moved a FLOW link or narrowed an ALL link to, one of the revision's
	// `flowOptions`; null otherwise.
	FlowID *int64 `json:"flowId"`
}

type SubmitterHistory struct {
	Approved           int64             `json:"approved"`
	Rejected           int64             `json:"rejected"`
	DismissedReports   int64             `json:"dismissedReports"`
	ActiveRestrictions []UserRestriction `json:"activeRestrictions"`
}

// ModerationCaseTarget is what a case is about: a SubjectLinkTarget or a TeacherReviewTarget. On the wire the
// object carries the type id property `targetType`, the case's target type, as its first key; a field holds the
// target in a ModerationCaseTargetBox, which writes and reads that key.
type ModerationCaseTarget interface {
	TargetType() ModerationTargetType
	moderationCaseTarget()
}

// SubjectLinkTarget is a subject link revision under review. Link shows the content other students currently see
// and the owner-side status; Revision is the exact content the case is about.
type SubjectLinkTarget struct {
	Revision         SubjectLinkRevision `json:"revision"`
	Link             SubjectLink         `json:"link"`
	Author           UserData            `json:"author"`
	Reports          []ModerationReport  `json:"reports"`
	SubmitterHistory SubmitterHistory    `json:"submitterHistory"`
	// Published are the other links students of the subject and period see now, so a moderator can spot a repeat:
	// links to the same address first.
	Published []PublishedSubjectLink `json:"published"`
}

// PublishedSubjectLink is a published link next to a reviewed one. SameURL tells that both open the same address by
// the URL policy. CaseID is the case a moderator hides the link through: the open one of its shown revision, else the
// latest resolved one; null when it has none.
type PublishedSubjectLink struct {
	Link    SubjectLink `json:"link"`
	SameURL bool        `json:"sameUrl"`
	CaseID  *uuid.UUID  `json:"caseId"`
}

func (SubjectLinkTarget) TargetType() ModerationTargetType {
	return ModerationTargetTypeSubjectResource
}
func (SubjectLinkTarget) moderationCaseTarget() {}

// TeacherReviewTarget is a teacher review revision under review. Author is shown to moderators and admins even for
// an anonymous review; Review carries the content others currently see and the author-side status.
type TeacherReviewTarget struct {
	Revision         TeacherReviewRevision  `json:"revision"`
	Review           ModeratedTeacherReview `json:"review"`
	Author           UserData               `json:"author"`
	Reports          []ModerationReport     `json:"reports"`
	SubmitterHistory SubmitterHistory       `json:"submitterHistory"`
}

func (TeacherReviewTarget) TargetType() ModerationTargetType {
	return ModerationTargetTypeTeacherReview
}
func (TeacherReviewTarget) moderationCaseTarget() {}

// ModerationCaseTargetBox holds a ModerationCaseTarget in a field: it writes `targetType` first and then the fields
// of the target, and reads the target `targetType` names. Target is a SubjectLinkTarget or a TeacherReviewTarget
// value and is never nil; a nullable target is a nil *ModerationCaseTargetBox.
type ModerationCaseTargetBox struct {
	Target ModerationCaseTarget
}

// NewModerationCaseTargetBox boxes target; a nil target is a nil box, written as null.
func NewModerationCaseTargetBox(target ModerationCaseTarget) *ModerationCaseTargetBox {
	if target == nil {
		return nil
	}
	return &ModerationCaseTargetBox{Target: target}
}

func (b ModerationCaseTargetBox) MarshalJSON() ([]byte, error) {
	if b.Target == nil {
		return nil, errors.New("wire: a moderation case target box without a target")
	}
	body, err := jsonx.Marshal(b.Target)
	if err != nil {
		return nil, err
	}
	if len(body) < 2 || body[0] != '{' {
		return nil, errors.New("wire: a moderation case target is not an object")
	}
	id, err := jsonx.Marshal(b.Target.TargetType())
	if err != nil {
		return nil, err
	}
	out := append([]byte(`{"targetType":`), id...)
	if len(body) > 2 {
		out = append(out, ',')
	}
	return append(out, body[1:]...), nil
}

func (b *ModerationCaseTargetBox) UnmarshalJSON(raw []byte) error {
	return b.decode(raw, jsonx.Unmarshal)
}

// UnmarshalFixture is UnmarshalJSON with unknown keys refused.
func (b *ModerationCaseTargetBox) UnmarshalFixture(raw []byte) error {
	return b.decode(raw, jsonx.UnmarshalStrict)
}

func (b *ModerationCaseTargetBox) decode(raw []byte, unmarshal func([]byte, any) error) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil || members == nil {
		return &jsonx.Error{Msg: "expected an object"}
	}
	id, ok := members["targetType"]
	if !ok {
		return &jsonx.Error{Msg: "targetType: missing"}
	}
	var targetType string
	if err := json.Unmarshal(id, &targetType); err != nil {
		return &jsonx.Error{Msg: "targetType: expected an enum name"}
	}
	delete(members, "targetType")
	fields, err := json.Marshal(members)
	if err != nil {
		return &jsonx.Error{Msg: "malformed JSON", Err: err}
	}
	switch ModerationTargetType(targetType) {
	case ModerationTargetTypeSubjectResource:
		var target SubjectLinkTarget
		if err := unmarshal(fields, &target); err != nil {
			return nested(err)
		}
		b.Target = target
	case ModerationTargetTypeTeacherReview:
		var target TeacherReviewTarget
		if err := unmarshal(fields, &target); err != nil {
			return nested(err)
		}
		b.Target = target
	default:
		return &jsonx.Error{Msg: "targetType: unknown enum value"}
	}
	return nil
}

type ModerationCase struct {
	ID         uuid.UUID            `json:"id"`
	TargetType ModerationTargetType `json:"targetType"`
	Status     ModerationCaseStatus `json:"status"`
	Reason     ModerationCaseReason `json:"reason"`
	OpenedAt   jsonx.Instant        `json:"openedAt"`
	// Target is null for a deleted target: the case and its append-only decisions stay available without retaining
	// link content.
	Target    *ModerationCaseTargetBox `json:"target"`
	Decisions []ModerationDecision     `json:"decisions"`
}

// ModerationNotice is what the author of a link or a teacher review is told about a moderation decision on it: an
// entry of `GET /api/users/me/moderation-notices` and the payload of MODERATION_NOTICE_PAYLOAD
// (docs/contracts/notifications.md#moderation-notices). Exactly one of Link and Review is set.
type ModerationNotice struct {
	// ID is the decision's id: stable, so the bell tells a notice it has seen.
	ID      uuid.UUID         `json:"id"`
	Outcome ModerationOutcome `json:"outcome"`
	// Note is the moderator's note of a rejection; null for other outcomes.
	Note      *string                 `json:"note"`
	DecidedAt jsonx.Instant           `json:"decidedAt"`
	Link      *ModerationNoticeLink   `json:"link"`
	Review    *ModerationNoticeReview `json:"review"`
}

// ModerationNoticeType is the FCM `type` of a ModerationNotice payload.
const ModerationNoticeType = "MODERATION_NOTICE_PAYLOAD"

// FcmType makes ModerationNotice an FcmPayload; the type goes into the envelope and never into the payload.
func (ModerationNotice) FcmType() string { return ModerationNoticeType }

// ModerationNoticeLink is the link as it is now; Title and Host are of the decided revision.
type ModerationNoticeLink struct {
	ID          uuid.UUID `json:"id"`
	SubjectID   int64     `json:"subjectId"`
	SubjectName string    `json:"subjectName"`
	PeriodKey   string    `json:"periodKey"`
	Title       *string   `json:"title"`
	Host        string    `json:"host"`
}

// ModerationNoticeReview is the review as it is now; SubjectTitle is of the decided revision, TeacherName null when
// it is unknown.
type ModerationNoticeReview struct {
	ID           uuid.UUID `json:"id"`
	TeacherISU   int       `json:"teacherIsu"`
	TeacherName  *string   `json:"teacherName"`
	SubjectTitle *string   `json:"subjectTitle"`
}
