package wire

import (
	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// LinkCategory is read from an enum name string only.
type LinkCategory string

const (
	LinkCategoryScores     LinkCategory = "SCORES"
	LinkCategoryQueue      LinkCategory = "QUEUE"
	LinkCategoryMaterials  LinkCategory = "MATERIALS"
	LinkCategoryTasks      LinkCategory = "TASKS"
	LinkCategoryRecordings LinkCategory = "RECORDINGS"
	LinkCategoryNotes      LinkCategory = "NOTES"
	LinkCategoryExam       LinkCategory = "EXAM"
	LinkCategoryChat       LinkCategory = "CHAT"
	LinkCategoryOther      LinkCategory = "OTHER"
)

func (LinkCategory) EnumValues() []string {
	return []string{"SCORES", "QUEUE", "MATERIALS", "TASKS", "RECORDINGS", "NOTES", "EXAM", "CHAT", "OTHER"}
}

// LinkVisibility is the owner-selected audience. FLOW is one schedule flow of the author (flowId), ALL is
// premoderated. It is read from an enum name string only: a numeric 3 must never open an ALL audience.
type LinkVisibility string

const (
	LinkVisibilityPrivate LinkVisibility = "PRIVATE"
	LinkVisibilityFlow    LinkVisibility = "FLOW"
	LinkVisibilityAll     LinkVisibility = "ALL"
)

func (LinkVisibility) EnumValues() []string { return []string{"PRIVATE", "FLOW", "ALL"} }

// LinkRevisionStatus is the review outcome of a submitted link revision.
type LinkRevisionStatus string

const (
	LinkRevisionStatusPending   LinkRevisionStatus = "PENDING"
	LinkRevisionStatusApproved  LinkRevisionStatus = "APPROVED"
	LinkRevisionStatusRejected  LinkRevisionStatus = "REJECTED"
	LinkRevisionStatusWithdrawn LinkRevisionStatus = "WITHDRAWN"
)

func (LinkRevisionStatus) EnumValues() []string {
	return []string{"PENDING", "APPROVED", "REJECTED", "WITHDRAWN"}
}

// SubjectLinkStatus: owners see every state of their own link; everybody else only ever sees PUBLISHED content.
type SubjectLinkStatus string

const (
	SubjectLinkStatusPrivate   SubjectLinkStatus = "PRIVATE"
	SubjectLinkStatusPending   SubjectLinkStatus = "PENDING"
	SubjectLinkStatusPublished SubjectLinkStatus = "PUBLISHED"
	SubjectLinkStatusRejected  SubjectLinkStatus = "REJECTED"
	SubjectLinkStatusHidden    SubjectLinkStatus = "HIDDEN"
)

func (SubjectLinkStatus) EnumValues() []string {
	return []string{"PRIVATE", "PENDING", "PUBLISHED", "REJECTED", "HIDDEN"}
}

// SubjectLink: an owner gets the link's current content. Other viewers get the latest approved revision, so an edit
// under review never replaces what they already see. Author is null on own links.
type SubjectLink struct {
	ID          uuid.UUID      `json:"id"`
	SubjectID   int64          `json:"subjectId"`
	SubjectName string         `json:"subjectName"`
	PeriodKey   string         `json:"periodKey"`
	Category    LinkCategory   `json:"category"`
	URL         string         `json:"url"`
	Title       *string        `json:"title"`
	Visibility  LinkVisibility `json:"visibility"`
	// FlowID is the schedule flow of a FLOW link; null otherwise.
	FlowID *int64 `json:"flowId"`
	// AudienceLabel is the schedule name of a FLOW link's flow; null otherwise.
	AudienceLabel *string           `json:"audienceLabel"`
	Status        SubjectLinkStatus `json:"status"`
	ReviewNote    *string           `json:"reviewNote"`
	Score         int               `json:"score"`
	// MyVote is -1, 0 or 1.
	MyVote int `json:"myVote"`
	// IsMine keeps the `is` prefix on the wire; Core reads this exact key.
	IsMine       bool          `json:"isMine"`
	ReportedByMe bool          `json:"reportedByMe"`
	Author       *UserData     `json:"author"`
	UpdatedAt    jsonx.Instant `json:"updatedAt"`
}

// LinkAudience is a schedule flow of the subject the viewer can publish a FLOW link to right now. Label is the
// flow's schedule name, TypeID the schedule lesson type, Depth the nesting level of its number.
type LinkAudience struct {
	FlowID int64  `json:"flowId"`
	Label  string `json:"label" jsonx:"required"`
	TypeID int    `json:"typeId"`
	Depth  int    `json:"depth"`
}

type SubjectLinksResponse struct {
	Mine          []SubjectLink  `json:"mine"`
	Shared        []SubjectLink  `json:"shared"`
	Previous      []SubjectLink  `json:"previous"`
	PinnedID      *uuid.UUID     `json:"pinnedId"`
	Audiences     []LinkAudience `json:"audiences"`
	Premoderation bool           `json:"premoderation"`
}

// SaveSubjectLinkRequest is the body of `PUT /api/links/{id}`, which creates the link under a client UUID or edits
// the caller's own link.
type SaveSubjectLinkRequest struct {
	SubjectID   int64          `json:"subjectId"`
	SubjectName string         `json:"subjectName" jsonx:"required"`
	PeriodKey   string         `json:"periodKey" jsonx:"required"`
	Category    LinkCategory   `json:"category" jsonx:"required"`
	URL         string         `json:"url" jsonx:"required"`
	Title       *string        `json:"title"`
	Visibility  LinkVisibility `json:"visibility" jsonx:"required"`
	// FlowID is required with FLOW and one of the caller's flows of the subject and period; null otherwise.
	FlowID *int64 `json:"flowId"`
	// FlowOptions are the `audiences` the client offered for this link, so a moderator may move a FLOW link to
	// another of them or narrow an ALL link to one; optional, stored with a FLOW or ALL revision. With FLOW it
	// contains FlowID. An element may be null on the wire, so the service refuses `[null]` as invalid options.
	FlowOptions *[]*LinkAudience `json:"flowOptions"`
}

// PinSubjectLinkRequest: a null LinkID clears the pin of this subject and period.
type PinSubjectLinkRequest struct {
	PeriodKey string     `json:"periodKey" jsonx:"required"`
	LinkID    *uuid.UUID `json:"linkId"`
}

// ResourceVoteRequest carries -1, 0 (remove the vote) or 1.
type ResourceVoteRequest struct {
	Value int `json:"value"`
}

// SubjectLinkRevision is submitted content with its review outcome; only a moderator's approval may change its
// audience (FlowID).
type SubjectLinkRevision struct {
	ID          uuid.UUID          `json:"id"`
	LinkID      uuid.UUID          `json:"linkId"`
	Number      int                `json:"number"`
	Category    LinkCategory       `json:"category"`
	URL         string             `json:"url"`
	Title       *string            `json:"title"`
	Visibility  LinkVisibility     `json:"visibility"`
	FlowID      *int64             `json:"flowId"`
	Status      LinkRevisionStatus `json:"status"`
	SubmittedAt jsonx.Instant      `json:"submittedAt"`
	DecidedAt   *jsonx.Instant     `json:"decidedAt"`
	Note        *string            `json:"note"`
	// FlowOptions are the flows the author could pick from when submitting; null when the client sent none.
	FlowOptions *[]LinkAudience `json:"flowOptions"`
	// Match is the submission-time aggregate. Nil on earlier revisions and ordinary links.
	Match *[]LinkMatchOption `json:"match"`
}

// LinkMatchRequest previews a shared link, never a private save. Flows come from the caller's schedule.
type LinkMatchRequest struct {
	URL       string `json:"url" jsonx:"required"`
	SubjectID int64  `json:"subjectId"`
	PeriodKey string `json:"periodKey" jsonx:"required"`
}

// LinkMatchOption is the entire disclosure to the author and moderators. A nil FlowID denotes ALL.
// Unknown counts are null rather than a misleading zero.
type LinkMatchOption struct {
	FlowID       *int64  `json:"flowId"`
	AudienceSize *int    `json:"audienceSize"`
	SheetPeople  *int    `json:"sheetPeople"`
	Matched      *int    `json:"matched"`
	Level        string  `json:"level"`
	Reason       *string `json:"reason"`
	Suggested    bool    `json:"suggested"`
	Tie          bool    `json:"tie"`
}
