package wire

// Enums the admin answers carry whose Kotlin origin is another feature and which no other wire file declares yet.
// Each group names its origin so the integrator can move it into that feature's file.

// Origin: feature/credentials (model/ServiceCredential.kt).

// ServiceCredential is the key of a service credential; also the `{key}` path variable of
// `PUT /api/admin/system/credentials/{key}`.
type ServiceCredential string

const (
	ServiceCredentialMyItmoRefreshToken  ServiceCredential = "MY_ITMO_REFRESH_TOKEN"
	ServiceCredentialMyItmoAccessToken   ServiceCredential = "MY_ITMO_ACCESS_TOKEN"
	ServiceCredentialMyItmoIdToken       ServiceCredential = "MY_ITMO_ID_TOKEN"
	ServiceCredentialIsuKeycloakIdentity ServiceCredential = "ISU_KEYCLOAK_IDENTITY"
	ServiceCredentialGeminiApiKey        ServiceCredential = "GEMINI_API_KEY"
)

func (ServiceCredential) EnumValues() []string {
	return []string{
		"MY_ITMO_REFRESH_TOKEN", "MY_ITMO_ACCESS_TOKEN", "MY_ITMO_ID_TOKEN", "ISU_KEYCLOAK_IDENTITY", "GEMINI_API_KEY",
	}
}

type ServiceCredentialKind string

const (
	ServiceCredentialKindRefreshToken ServiceCredentialKind = "REFRESH_TOKEN"
	ServiceCredentialKindAccessToken  ServiceCredentialKind = "ACCESS_TOKEN"
	ServiceCredentialKindIdToken      ServiceCredentialKind = "ID_TOKEN"
	ServiceCredentialKindCookie       ServiceCredentialKind = "COOKIE"
	ServiceCredentialKindApiKey       ServiceCredentialKind = "API_KEY"
)

func (ServiceCredentialKind) EnumValues() []string {
	return []string{"REFRESH_TOKEN", "ACCESS_TOKEN", "ID_TOKEN", "COOKIE", "API_KEY"}
}

type ServiceCredentialStatus string

const (
	ServiceCredentialStatusMissing ServiceCredentialStatus = "MISSING"
	ServiceCredentialStatusUnknown ServiceCredentialStatus = "UNKNOWN"
	ServiceCredentialStatusOk      ServiceCredentialStatus = "OK"
	ServiceCredentialStatusExpired ServiceCredentialStatus = "EXPIRED"
	ServiceCredentialStatusFailed  ServiceCredentialStatus = "FAILED"
)

func (ServiceCredentialStatus) EnumValues() []string {
	return []string{"MISSING", "UNKNOWN", "OK", "EXPIRED", "FAILED"}
}

type CredentialSource string

const (
	CredentialSourceMigration CredentialSource = "MIGRATION"
	CredentialSourceSeed      CredentialSource = "SEED"
	CredentialSourceRotation  CredentialSource = "ROTATION"
	CredentialSourceAdmin     CredentialSource = "ADMIN"
)

func (CredentialSource) EnumValues() []string {
	return []string{"MIGRATION", "SEED", "ROTATION", "ADMIN"}
}

// Origin: feature/credentials (service/MyItmoResult.kt).

type MyItmoFailureKind string

const (
	MyItmoFailureKindAuth    MyItmoFailureKind = "AUTH"
	MyItmoFailureKindHttp    MyItmoFailureKind = "HTTP"
	MyItmoFailureKindNetwork MyItmoFailureKind = "NETWORK"
	MyItmoFailureKindMapping MyItmoFailureKind = "MAPPING"
)

func (MyItmoFailureKind) EnumValues() []string { return []string{"AUTH", "HTTP", "NETWORK", "MAPPING"} }

// Origin: feature/reviews (model/ExternalReviewSyncStateEntity.kt).

type ReviewSyncOutcome string

const (
	ReviewSyncOutcomeUnchanged ReviewSyncOutcome = "UNCHANGED"
	ReviewSyncOutcomeUpdated   ReviewSyncOutcome = "UPDATED"
	ReviewSyncOutcomeFailed    ReviewSyncOutcome = "FAILED"
)

func (ReviewSyncOutcome) EnumValues() []string { return []string{"UNCHANGED", "UPDATED", "FAILED"} }

// Origin: feature/reviews (model/TeacherSummaryModels.kt).

type SummaryRunOutcome string

const (
	SummaryRunOutcomeCompleted       SummaryRunOutcome = "COMPLETED"
	SummaryRunOutcomeBudgetExhausted SummaryRunOutcome = "BUDGET_EXHAUSTED"
	SummaryRunOutcomeRateLimited     SummaryRunOutcome = "RATE_LIMITED"
	SummaryRunOutcomeNoKey           SummaryRunOutcome = "NO_KEY"
	SummaryRunOutcomeAuthFailed      SummaryRunOutcome = "AUTH_FAILED"
	SummaryRunOutcomeFailed          SummaryRunOutcome = "FAILED"
)

func (SummaryRunOutcome) EnumValues() []string {
	return []string{"COMPLETED", "BUDGET_EXHAUSTED", "RATE_LIMITED", "NO_KEY", "AUTH_FAILED", "FAILED"}
}

type SummaryRunTrigger string

const (
	SummaryRunTriggerSchedule SummaryRunTrigger = "SCHEDULE"
	SummaryRunTriggerAdmin    SummaryRunTrigger = "ADMIN"
)

func (SummaryRunTrigger) EnumValues() []string { return []string{"SCHEDULE", "ADMIN"} }

// Origin: feature/sport (model/SportStats.kt).

type SportEntryOutcome string

const (
	SportEntryOutcomeWaiting         SportEntryOutcome = "WAITING"
	SportEntryOutcomeNotified        SportEntryOutcome = "NOTIFIED"
	SportEntryOutcomeSatisfied       SportEntryOutcome = "SATISFIED"
	SportEntryOutcomeExpired         SportEntryOutcome = "EXPIRED"
	SportEntryOutcomeGaveUpNotifying SportEntryOutcome = "GAVE_UP_NOTIFYING"
	SportEntryOutcomeCancelled       SportEntryOutcome = "CANCELLED"
)

func (SportEntryOutcome) EnumValues() []string {
	return []string{"WAITING", "NOTIFIED", "SATISFIED", "EXPIRED", "GAVE_UP_NOTIFYING", "CANCELLED"}
}

// Origin: feature/sport (model/SportSectionSubscription.kt).

type SportSectionStopReason string

const (
	SportSectionStopReasonUser    SportSectionStopReason = "USER"
	SportSectionStopReasonExpired SportSectionStopReason = "EXPIRED"
)

func (SportSectionStopReason) EnumValues() []string { return []string{"USER", "EXPIRED"} }

// Origin: feature/sport (model/SportUpdateOutcome.kt).

type SportUpdateOutcome string

const (
	SportUpdateOutcomeSuccess SportUpdateOutcome = "SUCCESS"
	SportUpdateOutcomePartial SportUpdateOutcome = "PARTIAL"
	SportUpdateOutcomeFailed  SportUpdateOutcome = "FAILED"
)

func (SportUpdateOutcome) EnumValues() []string { return []string{"SUCCESS", "PARTIAL", "FAILED"} }

// Origin: feature/sport (model/SportUpdateErrorCategory.kt).

type SportUpdateErrorCategory string

const (
	SportUpdateErrorCategoryAuth        SportUpdateErrorCategory = "AUTH"
	SportUpdateErrorCategoryNetwork     SportUpdateErrorCategory = "NETWORK"
	SportUpdateErrorCategoryHttp        SportUpdateErrorCategory = "HTTP"
	SportUpdateErrorCategoryMapping     SportUpdateErrorCategory = "MAPPING"
	SportUpdateErrorCategoryPersistence SportUpdateErrorCategory = "PERSISTENCE"
	SportUpdateErrorCategoryInternal    SportUpdateErrorCategory = "INTERNAL"
)

func (SportUpdateErrorCategory) EnumValues() []string {
	return []string{"AUTH", "NETWORK", "HTTP", "MAPPING", "PERSISTENCE", "INTERNAL"}
}

// Origin: feature/sheets (model/SheetRuleEntity.kt).

// SheetRuleStatus is the stored status of a sheet's rule; SheetRuleState is what clients see of it.
type SheetRuleStatus string

const (
	SheetRuleStatusPending      SheetRuleStatus = "PENDING"
	SheetRuleStatusRunning      SheetRuleStatus = "RUNNING"
	SheetRuleStatusReady        SheetRuleStatus = "READY"
	SheetRuleStatusInsufficient SheetRuleStatus = "INSUFFICIENT"
	SheetRuleStatusFailed       SheetRuleStatus = "FAILED"
)

func (SheetRuleStatus) EnumValues() []string {
	return []string{"PENDING", "RUNNING", "READY", "INSUFFICIENT", "FAILED"}
}
