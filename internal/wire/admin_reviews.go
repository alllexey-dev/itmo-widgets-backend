package wire

import "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"

// AdminReviewsSync is the Reviews sync state and stored review counts. `last*` describe the latest run;
// UpstreamTeachers and UpstreamReviews are the totals of the latest applied snapshot; the `reviews*` and
// TeachersActive counts are stored rows.
type AdminReviewsSync struct {
	Enabled       bool               `json:"enabled"`
	Running       bool               `json:"running"`
	RunningSince  *jsonx.Instant     `json:"runningSince"`
	LastCheckedAt *jsonx.Instant     `json:"lastCheckedAt"`
	LastChangedAt *jsonx.Instant     `json:"lastChangedAt"`
	LastSuccessAt *jsonx.Instant     `json:"lastSuccessAt"`
	LastOutcome   *ReviewSyncOutcome `json:"lastOutcome"`
	// LastError is a short technical line such as `HTTP 503 /teacher/100123`; null unless the latest run failed.
	LastError        *string `json:"lastError"`
	LastAdded        int     `json:"lastAdded"`
	LastUpdated      int     `json:"lastUpdated"`
	LastRemoved      int     `json:"lastRemoved"`
	UpstreamTeachers int     `json:"upstreamTeachers"`
	UpstreamReviews  int     `json:"upstreamReviews"`
	ReviewsTotal     int64   `json:"reviewsTotal"`
	ReviewsActive    int64   `json:"reviewsActive"`
	ReviewsRemoved   int64   `json:"reviewsRemoved"`
	TeachersActive   int64   `json:"teachersActive"`
}

// AdminReviewVerification counts own teacher reviews by the state of their ISU check.
type AdminReviewVerification struct {
	Pending    int64 `json:"pending"`
	Verified   int64 `json:"verified"`
	Unverified int64 `json:"unverified"`
}

// AdminAiSummaries is AI summaries for the admin: the run state, summary counts by status and the Gemini requests of
// the budget day. BudgetDay is today in the budget zone; BudgetUsed is zero when the stored day is another one.
type AdminAiSummaries struct {
	Enabled      bool           `json:"enabled"`
	Running      bool           `json:"running"`
	RunningSince *jsonx.Instant `json:"runningSince"`
	// Model is null when no model is configured.
	Model *string `json:"model"`
	// KeyStatus is OK for a provider that needs no key.
	KeyStatus      ServiceCredentialStatus `json:"keyStatus"`
	LastStartedAt  *jsonx.Instant          `json:"lastStartedAt"`
	LastFinishedAt *jsonx.Instant          `json:"lastFinishedAt"`
	LastTrigger    *SummaryRunTrigger      `json:"lastTrigger"`
	LastOutcome    *SummaryRunOutcome      `json:"lastOutcome"`
	// LastError is a short technical line such as `RATE_LIMITED 429`; null after a successful run.
	LastError     *string         `json:"lastError"`
	LastGenerated int             `json:"lastGenerated"`
	LastFailed    int             `json:"lastFailed"`
	LastRequests  int             `json:"lastRequests"`
	Ready         int64           `json:"ready"`
	Pending       int64           `json:"pending"`
	Failed        int64           `json:"failed"`
	Hidden        int64           `json:"hidden"`
	BudgetDay     jsonx.LocalDate `json:"budgetDay"`
	BudgetUsed    int             `json:"budgetUsed"`
	DailyBudget   int             `json:"dailyBudget"`
}

// AdminSummaryStatus is the state of one teacher's summary, also the `status` query parameter of
// `GET /api/admin/reviews/summaries/teachers`. READY: the summary matches the reviews; PENDING: waits for a request;
// FAILED: an answer was rejected; HIDDEN: an admin hides it.
type AdminSummaryStatus string

const (
	AdminSummaryStatusReady   AdminSummaryStatus = "READY"
	AdminSummaryStatusPending AdminSummaryStatus = "PENDING"
	AdminSummaryStatusFailed  AdminSummaryStatus = "FAILED"
	AdminSummaryStatusHidden  AdminSummaryStatus = "HIDDEN"
)

func (AdminSummaryStatus) EnumValues() []string {
	return []string{"READY", "PENDING", "FAILED", "HIDDEN"}
}

// AdminTeacherSummary is one teacher's summary for the admin. Summary is the stored content, given even when hidden
// so the admin sees what is hidden; ReviewCount is the count it was built from and InputCount the current one.
type AdminTeacherSummary struct {
	TeacherISU    int                `json:"teacherIsu"`
	TeacherName   *string            `json:"teacherName"`
	Status        AdminSummaryStatus `json:"status"`
	InputCount    int                `json:"inputCount"`
	ReviewCount   *int               `json:"reviewCount"`
	Summary       *TeacherSummary    `json:"summary"`
	Hidden        bool               `json:"hidden"`
	HiddenAt      *jsonx.Instant     `json:"hiddenAt"`
	HiddenByName  *string            `json:"hiddenByName"`
	Attempts      int                `json:"attempts"`
	LastAttemptAt *jsonx.Instant     `json:"lastAttemptAt"`
	// LastError is a rejection code such as `SCHEMA scales`.
	LastError *string `json:"lastError"`
}

// AdminSummaryHiddenRequest is the body of `PUT /api/admin/reviews/summaries/{isu}/hidden`. Hidden reads only true
// and false and must be there: `{}` is 400 invalid_request, as the Kotlin StrictBooleanDeserializer answers.
type AdminSummaryHiddenRequest struct {
	Hidden jsonx.StrictBool `json:"hidden" jsonx:"required"`
}
