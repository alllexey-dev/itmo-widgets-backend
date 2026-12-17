package wire

import (
	"bytes"
	"encoding/json"
	"strconv"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// TeacherReviewKind: COMMUNITY is an own review of an ITMO.Widgets user; REVIEWS is a copy from the Reviews project.
type TeacherReviewKind string

const (
	TeacherReviewKindCommunity TeacherReviewKind = "COMMUNITY"
	TeacherReviewKindReviews   TeacherReviewKind = "REVIEWS"
)

func (TeacherReviewKind) EnumValues() []string { return []string{"COMMUNITY", "REVIEWS"} }

// TeacherReviewStatus is the author's view of their own review; everybody else only ever sees published content.
type TeacherReviewStatus string

const (
	TeacherReviewStatusPending   TeacherReviewStatus = "PENDING"
	TeacherReviewStatusPublished TeacherReviewStatus = "PUBLISHED"
	TeacherReviewStatusRejected  TeacherReviewStatus = "REJECTED"
	TeacherReviewStatusHidden    TeacherReviewStatus = "HIDDEN"
)

func (TeacherReviewStatus) EnumValues() []string {
	return []string{"PENDING", "PUBLISHED", "REJECTED", "HIDDEN"}
}

// ReviewRevisionStatus is the review outcome of a submitted review revision.
type ReviewRevisionStatus string

const (
	ReviewRevisionStatusPending   ReviewRevisionStatus = "PENDING"
	ReviewRevisionStatusApproved  ReviewRevisionStatus = "APPROVED"
	ReviewRevisionStatusRejected  ReviewRevisionStatus = "REJECTED"
	ReviewRevisionStatusWithdrawn ReviewRevisionStatus = "WITHDRAWN"
)

func (ReviewRevisionStatus) EnumValues() []string {
	return []string{"PENDING", "APPROVED", "REJECTED", "WITHDRAWN"}
}

// ReviewVerification is whether the teacher taught the author; only VERIFIED is shown to others.
type ReviewVerification string

const (
	ReviewVerificationPending    ReviewVerification = "PENDING"
	ReviewVerificationVerified   ReviewVerification = "VERIFIED"
	ReviewVerificationUnverified ReviewVerification = "UNVERIFIED"
)

func (ReviewVerification) EnumValues() []string { return []string{"PENDING", "VERIFIED", "UNVERIFIED"} }

// ReviewVerificationBasis is what proved a VERIFIED review: an ISU flow, or the teacher's lessons in the sport
// catalog (ADR 0037).
type ReviewVerificationBasis string

const (
	ReviewVerificationBasisISUFlow      ReviewVerificationBasis = "ISU_FLOW"
	ReviewVerificationBasisSportTeacher ReviewVerificationBasis = "SPORT_TEACHER"
)

func (ReviewVerificationBasis) EnumValues() []string { return []string{"ISU_FLOW", "SPORT_TEACHER"} }

// SummaryLevel is the overall tone of a teacher's reviews.
type SummaryLevel string

const (
	SummaryLevelVeryNegative SummaryLevel = "VERY_NEGATIVE"
	SummaryLevelNegative     SummaryLevel = "NEGATIVE"
	SummaryLevelMixed        SummaryLevel = "MIXED"
	SummaryLevelPositive     SummaryLevel = "POSITIVE"
	SummaryLevelVeryPositive SummaryLevel = "VERY_POSITIVE"
)

func (SummaryLevel) EnumValues() []string {
	return []string{"VERY_NEGATIVE", "NEGATIVE", "MIXED", "POSITIVE", "VERY_POSITIVE"}
}

// SummaryConfidence is how much the reviews agree; LOW whenever fewer than five reviews went in.
type SummaryConfidence string

const (
	SummaryConfidenceLow    SummaryConfidence = "LOW"
	SummaryConfidenceMedium SummaryConfidence = "MEDIUM"
	SummaryConfidenceHigh   SummaryConfidence = "HIGH"
)

func (SummaryConfidence) EnumValues() []string { return []string{"LOW", "MEDIUM", "HIGH"} }

// SummaryScaleKind lists the five scales in display order.
type SummaryScaleKind string

const (
	SummaryScaleKindExplains   SummaryScaleKind = "EXPLAINS"
	SummaryScaleKindAttitude   SummaryScaleKind = "ATTITUDE"
	SummaryScaleKindFairness   SummaryScaleKind = "FAIRNESS"
	SummaryScaleKindStrictness SummaryScaleKind = "STRICTNESS"
	SummaryScaleKindWorkload   SummaryScaleKind = "WORKLOAD"
)

func (SummaryScaleKind) EnumValues() []string {
	return []string{"EXPLAINS", "ATTITUDE", "FAIRNESS", "STRICTNESS", "WORKLOAD"}
}

type SummaryScaleValue string

const (
	SummaryScaleValueLow           SummaryScaleValue = "LOW"
	SummaryScaleValueMedium        SummaryScaleValue = "MEDIUM"
	SummaryScaleValueHigh          SummaryScaleValue = "HIGH"
	SummaryScaleValueNotEnoughData SummaryScaleValue = "NOT_ENOUGH_DATA"
)

func (SummaryScaleValue) EnumValues() []string {
	return []string{"LOW", "MEDIUM", "HIGH", "NOT_ENOUGH_DATA"}
}

// SummaryTag is the fixed tag list of the system instruction; clients skip codes they do not know.
type SummaryTag string

const (
	SummaryTagAutomat             SummaryTag = "AUTOMAT"
	SummaryTagManyLabs            SummaryTag = "MANY_LABS"
	SummaryTagHeavyHomework       SummaryTag = "HEAVY_HOMEWORK"
	SummaryTagFrequentTests       SummaryTag = "FREQUENT_TESTS"
	SummaryTagStrictDefense       SummaryTag = "STRICT_DEFENSE"
	SummaryTagSoftDefense         SummaryTag = "SOFT_DEFENSE"
	SummaryTagHardExam            SummaryTag = "HARD_EXAM"
	SummaryTagEasyExam            SummaryTag = "EASY_EXAM"
	SummaryTagAsksTheory          SummaryTag = "ASKS_THEORY"
	SummaryTagStrictDeadlines     SummaryTag = "STRICT_DEADLINES"
	SummaryTagFlexibleDeadlines   SummaryTag = "FLEXIBLE_DEADLINES"
	SummaryTagAttendanceRequired  SummaryTag = "ATTENDANCE_REQUIRED"
	SummaryTagAttendanceOptional  SummaryTag = "ATTENDANCE_OPTIONAL"
	SummaryTagBonusPoints         SummaryTag = "BONUS_POINTS"
	SummaryTagClearRequirements   SummaryTag = "CLEAR_REQUIREMENTS"
	SummaryTagUnclearRequirements SummaryTag = "UNCLEAR_REQUIREMENTS"
	SummaryTagInterestingClasses  SummaryTag = "INTERESTING_CLASSES"
	SummaryTagReadsSlides         SummaryTag = "READS_SLIDES"
	SummaryTagQuickReplies        SummaryTag = "QUICK_REPLIES"
	SummaryTagHardToReach         SummaryTag = "HARD_TO_REACH"
)

func (SummaryTag) EnumValues() []string {
	return []string{
		"AUTOMAT", "MANY_LABS", "HEAVY_HOMEWORK", "FREQUENT_TESTS", "STRICT_DEFENSE", "SOFT_DEFENSE", "HARD_EXAM",
		"EASY_EXAM", "ASKS_THEORY", "STRICT_DEADLINES", "FLEXIBLE_DEADLINES", "ATTENDANCE_REQUIRED",
		"ATTENDANCE_OPTIONAL", "BONUS_POINTS", "CLEAR_REQUIREMENTS", "UNCLEAR_REQUIREMENTS", "INTERESTING_CLASSES",
		"READS_SLIDES", "QUICK_REPLIES", "HARD_TO_REACH",
	}
}

// TeacherReviewsResponse is the reviews of one teacher for one viewer. Reviews holds other authors' published
// reviews and the active Reviews copies, ranked; the viewer's own review comes only in Mine.
type TeacherReviewsResponse struct {
	TeacherISU  int               `json:"teacherIsu"`
	ProviderURL string            `json:"providerUrl"`
	Reviews     []TeacherReview   `json:"reviews"`
	Mine        *OwnTeacherReview `json:"mine"`
	CanWrite    bool              `json:"canWrite"`
	CanVote     bool              `json:"canVote"`
	CanReport   bool              `json:"canReport"`
	// KnownTeacher: the teacher appears in a loaded academic pair, the sport catalog, the ISU flow cache, an active
	// Reviews copy or a published review.
	KnownTeacher bool `json:"knownTeacher"`
	// Summary is the shown AI summary; null without one or while an admin hides it.
	Summary *TeacherSummary `json:"summary"`
}

// TeacherReviewHints is what the review editor offers for a teacher, from data Backend already stores. Subjects are
// subject titles to suggest, most likely first; the sport subject comes first when Coach, the teacher having lessons
// in the sport catalog.
type TeacherReviewHints struct {
	TeacherISU int      `json:"teacherIsu"`
	Coach      bool     `json:"coach"`
	Subjects   []string `json:"subjects"`
}

// TeacherReview is a review as another viewer sees it. Author is set only on a COMMUNITY review written under the
// author's name and is always null on an anonymous one. A REVIEWS copy has no author, verified = false and
// reportedByMe = false. A COMMUNITY review has no SourceTitle, SourceLink or WrittenBeforeYear.
type TeacherReview struct {
	ID           uuid.UUID         `json:"id"`
	Kind         TeacherReviewKind `json:"kind"`
	SubjectTitle *string           `json:"subjectTitle"`
	// WrittenOn is, for a COMMUNITY review, the Moscow date the shown approved revision was sent.
	WrittenOn         *jsonx.LocalDate `json:"writtenOn"`
	WrittenBeforeYear *int             `json:"writtenBeforeYear"`
	Text              string           `json:"text"`
	Score             int              `json:"score"`
	// MyVote is -1, 0 or 1.
	MyVote int `json:"myVote"`
	// Verified: the ISU check proved the teacher taught the author, or the teacher is a coach of the sport catalog.
	Verified     bool      `json:"verified"`
	ReportedByMe bool      `json:"reportedByMe"`
	Author       *UserData `json:"author"`
	SourceTitle  *string   `json:"sourceTitle"`
	SourceLink   *string   `json:"sourceLink"`
}

// OwnTeacherReview is the author's own review with its current content; ReviewNote is set only when Status is
// REJECTED.
type OwnTeacherReview struct {
	ID           uuid.UUID           `json:"id"`
	SubjectTitle *string             `json:"subjectTitle"`
	Text         string              `json:"text"`
	Anonymous    bool                `json:"anonymous"`
	Status       TeacherReviewStatus `json:"status"`
	ReviewNote   *string             `json:"reviewNote"`
	Score        int                 `json:"score"`
	Verified     bool                `json:"verified"`
	// WrittenOn is the Moscow date the author's newest revision was sent.
	WrittenOn jsonx.LocalDate `json:"writtenOn"`
}

// SaveTeacherReviewRequest is the body of `PUT /api/teachers/{isu}/reviews/mine`, which creates or edits the
// caller's review. FlowIDs are candidate ISU flows from the author's schedule history; the server checks them
// against ISU and never trusts them. Anonymous accepts only JSON true and false and is true when absent.
type SaveTeacherReviewRequest struct {
	SubjectTitle *string          `json:"subjectTitle"`
	Text         string           `json:"text" jsonx:"required"`
	Anonymous    jsonx.StrictBool `json:"anonymous"`
	FlowIDs      ReviewFlowIDs    `json:"flowIds"`
}

// ReviewFlowIDs reads a null element as 0, which the service refuses as "Invalid flows" (400
// invalid_request_data): Kotlin checks the nulls Jackson leaves in its List<Long> on purpose. jsonx refuses a null
// element of other number lists as an unreadable body.
type ReviewFlowIDs []int64

func (f *ReviewFlowIDs) UnmarshalJSON(b []byte) error {
	var items []json.RawMessage
	if err := jsonx.Unmarshal(b, &items); err != nil {
		return err
	}
	out := make(ReviewFlowIDs, len(items))
	for i, item := range items {
		if bytes.Equal(bytes.TrimSpace(item), []byte("null")) {
			continue
		}
		if err := jsonx.Unmarshal(item, &out[i]); err != nil {
			return &jsonx.Error{Path: "[" + strconv.Itoa(i) + "]", Msg: "invalid flow id", Err: err}
		}
	}
	*f = out
	return nil
}

func (r *SaveTeacherReviewRequest) SetDefaults() { r.Anonymous = true }

// TeacherReviewRevision is immutable submitted content with its review outcome.
type TeacherReviewRevision struct {
	ID           uuid.UUID            `json:"id"`
	ReviewID     uuid.UUID            `json:"reviewId"`
	Number       int                  `json:"number"`
	SubjectTitle *string              `json:"subjectTitle"`
	Text         string               `json:"text"`
	Status       ReviewRevisionStatus `json:"status"`
	SubmittedAt  jsonx.Instant        `json:"submittedAt"`
	DecidedAt    *jsonx.Instant       `json:"decidedAt"`
	Note         *string              `json:"note"`
}

// ModeratedTeacherReview is what a moderator sees next to a reviewed revision: Shown is the approved content others
// see now, null before the first approval. TeacherName is filled for staff by the admin layer (an active Reviews
// copy, otherwise MyITMO) and is never stored.
type ModeratedTeacherReview struct {
	ID           uuid.UUID              `json:"id"`
	TeacherISU   int                    `json:"teacherIsu"`
	TeacherName  *string                `json:"teacherName"`
	Anonymous    bool                   `json:"anonymous"`
	Status       TeacherReviewStatus    `json:"status"`
	ReviewNote   *string                `json:"reviewNote"`
	Shown        *TeacherReviewRevision `json:"shown"`
	Score        int                    `json:"score"`
	Hidden       bool                   `json:"hidden"`
	Verification ReviewVerification     `json:"verification"`
	// VerifiedBasis is what proved a VERIFIED review; null otherwise.
	VerifiedBasis  *ReviewVerificationBasis `json:"verifiedBasis"`
	VerifiedFlowID *int64                   `json:"verifiedFlowId"`
}

// TeacherSummary is the AI summary shown in a teacher's reviews. ReviewCount is the number of reviews the shown
// summary was built from, at least 3; it may lag behind the current reviews until a new summary is built. Tags are
// codes of the fixed list, which clients skip when unknown. Scales holds all five scales in SummaryScaleKind order.
type TeacherSummary struct {
	ReviewCount int                   `json:"reviewCount"`
	Description string                `json:"description"`
	Pros        []string              `json:"pros"`
	Cons        []string              `json:"cons"`
	Tags        []SummaryTag          `json:"tags"`
	Scales      []TeacherSummaryScale `json:"scales"`
	Level       SummaryLevel          `json:"level"`
	Confidence  SummaryConfidence     `json:"confidence"`
	GeneratedAt jsonx.Instant         `json:"generatedAt"`
}

// TeacherSummaryScale: Reason is null exactly when Value is NOT_ENOUGH_DATA.
type TeacherSummaryScale struct {
	Kind   SummaryScaleKind  `json:"kind"`
	Value  SummaryScaleValue `json:"value"`
	Reason *string           `json:"reason"`
}

// TeacherSummaryLevel is the tone of a shown summary whose confidence is MEDIUM or HIGH.
type TeacherSummaryLevel struct {
	TeacherISU int          `json:"teacherIsu"`
	Level      SummaryLevel `json:"level"`
}
