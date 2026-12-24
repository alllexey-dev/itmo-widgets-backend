package wire

import (
	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// The admin feature (`/api/admin/**`, docs/contracts/admin.md) is split by page, as its Kotlin models are: this file
// has the page type, the audit log, the dashboard, the friends graph and the registry of connected client apps;
// admin_users.go, admin_moderation.go, admin_reviews.go, admin_stats.go and admin_system.go have the others.

// AdminPage is one page of an admin list; Page is zero-based, Total counts every matching item.
type AdminPage[T any] struct {
	Items []T   `json:"items"`
	Page  int   `json:"page"`
	Size  int   `json:"size"`
	Total int64 `json:"total"`
}

// AdminPageDefaultSize and AdminPageMaxSize bound the `size` query parameter of every paged admin route.
const (
	AdminPageDefaultSize = 20
	AdminPageMaxSize     = 100
)

// AdminAuditAction is what an audit entry records: the `action` query parameter of `GET /api/admin/audit` and the
// value of AdminAuditEntry.Action, which is a plain string on the wire.
type AdminAuditAction string

const (
	AdminAuditActionRoleGranted                    AdminAuditAction = "ROLE_GRANTED"
	AdminAuditActionRoleRevoked                    AdminAuditAction = "ROLE_REVOKED"
	AdminAuditActionModerationSettingsChanged      AdminAuditAction = "MODERATION_SETTINGS_CHANGED"
	AdminAuditActionAppVersionChanged              AdminAuditAction = "APP_VERSION_CHANGED"
	AdminAuditActionSportSettingsChanged           AdminAuditAction = "SPORT_SETTINGS_CHANGED"
	AdminAuditActionReviewsSyncStarted             AdminAuditAction = "REVIEWS_SYNC_STARTED"
	AdminAuditActionServiceCredentialReplaced      AdminAuditAction = "SERVICE_CREDENTIAL_REPLACED"
	AdminAuditActionAiSummariesRunStarted          AdminAuditAction = "AI_SUMMARIES_RUN_STARTED"
	AdminAuditActionAiSummaryHidden                AdminAuditAction = "AI_SUMMARY_HIDDEN"
	AdminAuditActionAiSummaryShown                 AdminAuditAction = "AI_SUMMARY_SHOWN"
	AdminAuditActionAiSummaryRegenerationRequested AdminAuditAction = "AI_SUMMARY_REGENERATION_REQUESTED"
	AdminAuditActionAgentAccessGranted             AdminAuditAction = "AGENT_ACCESS_GRANTED"
	AdminAuditActionAgentAccessRevoked             AdminAuditAction = "AGENT_ACCESS_REVOKED"
	AdminAuditActionConnectionClientChanged        AdminAuditAction = "CONNECTION_CLIENT_CHANGED"
	AdminAuditActionServiceChanged                 AdminAuditAction = "SERVICE_CHANGED"
	AdminAuditActionServiceSecretReplaced          AdminAuditAction = "SERVICE_SECRET_REPLACED"
	AdminAuditActionServiceAccessGranted           AdminAuditAction = "SERVICE_ACCESS_GRANTED"
	AdminAuditActionServiceAccessRevoked           AdminAuditAction = "SERVICE_ACCESS_REVOKED"
	AdminAuditActionRecapModeChanged               AdminAuditAction = "RECAP_MODE_CHANGED"
)

func (AdminAuditAction) EnumValues() []string {
	return []string{
		"ROLE_GRANTED", "ROLE_REVOKED", "MODERATION_SETTINGS_CHANGED", "APP_VERSION_CHANGED", "SPORT_SETTINGS_CHANGED",
		"REVIEWS_SYNC_STARTED", "SERVICE_CREDENTIAL_REPLACED", "AI_SUMMARIES_RUN_STARTED", "AI_SUMMARY_HIDDEN",
		"AI_SUMMARY_SHOWN", "AI_SUMMARY_REGENERATION_REQUESTED", "AGENT_ACCESS_GRANTED", "AGENT_ACCESS_REVOKED",
		"CONNECTION_CLIENT_CHANGED", "SERVICE_CHANGED", "SERVICE_SECRET_REPLACED", "SERVICE_ACCESS_GRANTED",
		"SERVICE_ACCESS_REVOKED", "RECAP_MODE_CHANGED",
	}
}

// AdminAuditEntry is one line of the audit log. TargetName is the stored name of a `user:` target, the teacher's
// name of a `teacher:` target; null otherwise or when unknown.
type AdminAuditEntry struct {
	ID         uuid.UUID     `json:"id"`
	Action     string        `json:"action"`
	Target     string        `json:"target"`
	Details    *string       `json:"details"`
	CreatedAt  jsonx.Instant `json:"createdAt"`
	ActorISU   int           `json:"actorIsu"`
	ActorName  string        `json:"actorName"`
	TargetName *string       `json:"targetName"`
}

// ConnectionClientGrantAdmin is one grant of a registered client (docs/contracts/admin.md#connected-client-apps): a
// grant id, whether the client needs it, whether it is requested when the client names none, and the owner's Russian
// text of what the client does with it.
type ConnectionClientGrantAdmin struct {
	ID                 string  `json:"id" jsonx:"required"`
	Required           bool    `json:"required"`
	RequestedByDefault bool    `json:"requestedByDefault"`
	Purpose            *string `json:"purpose"`
}

// ConnectionClientKeyAdmin is a public key of a confidential client: PublicKey is base64url without padding of the
// raw 32-byte Ed25519 key.
type ConnectionClientKeyAdmin struct {
	Kid       string `json:"kid" jsonx:"required"`
	PublicKey string `json:"publicKey" jsonx:"required"`
}

// ConnectionClientAdmin is a registered client app as the owner edits it; the same shape is read and written whole
// (`PUT /api/admin/connection-clients/{id}` replaces the entry, its grants in their order and its keys). MaxPerUser
// null is the default cap; ReturnURL is where the phone sends the user after a same-device approval; Keys only for a
// confidential client.
type ConnectionClientAdmin struct {
	ID         string                       `json:"id" jsonx:"required"`
	Kind       ClientType                   `json:"kind" jsonx:"required"`
	Name       string                       `json:"name" jsonx:"required"`
	Homepage   *string                      `json:"homepage"`
	IconURL    *string                      `json:"iconUrl"`
	Deployment ClientDeployment             `json:"deployment" jsonx:"required"`
	Auth       ClientAuth                   `json:"auth" jsonx:"required"`
	Status     ClientStatus                 `json:"status" jsonx:"required"`
	MaxPerUser *int                         `json:"maxPerUser"`
	Grants     []ConnectionClientGrantAdmin `json:"grants" jsonx:"required"`
	ReturnURL  *string                      `json:"returnUrl"`
	Keys       []ConnectionClientKeyAdmin   `json:"keys" jsonx:"required"`
}

// AdminDashboardTotals: rolling windows end now; Links has every SubjectLinkStatus key, DevicesByPlatform every
// AppPlatform. WebSessions7d counts web connections created in the window (the name predates them).
type AdminDashboardTotals struct {
	Users                 int64                       `json:"users"`
	NewUsers7d            int64                       `json:"newUsers7d"`
	ActiveDevices7d       int64                       `json:"activeDevices7d"`
	ActiveDevices30d      int64                       `json:"activeDevices30d"`
	DevicesByPlatform     map[AppPlatform]int64       `json:"devicesByPlatform"`
	WebSessions7d         int64                       `json:"webSessions7d"`
	Friendships           int64                       `json:"friendships"`
	Links                 map[SubjectLinkStatus]int64 `json:"links"`
	OpenCases             int64                       `json:"openCases"`
	ActiveAutoSignEntries int64                       `json:"activeAutoSignEntries"`
	ActiveFreeSignEntries int64                       `json:"activeFreeSignEntries"`
}

// AdminDashboardDay is one Europe/Moscow calendar day. ActiveDevices counts devices whose latest login fell on that
// day.
type AdminDashboardDay struct {
	Date          jsonx.LocalDate `json:"date"`
	NewUsers      int64           `json:"newUsers"`
	ActiveDevices int64           `json:"activeDevices"`
	CreatedLinks  int64           `json:"createdLinks"`
}

// AdminDashboard: Days holds exactly 30 consecutive days, oldest first, ending today in Europe/Moscow.
type AdminDashboard struct {
	Totals AdminDashboardTotals `json:"totals"`
	Days   []AdminDashboardDay  `json:"days"`
}

// AdminFriendsGraph is every user and every friendship row in one answer, for the graph of the web admin. Users go
// by ISU. Friendships are accepted, and their direction means nothing once accepted; Requests are pending, from the
// requester to the addressee.
type AdminFriendsGraph struct {
	Users       []AdminGraphUser `json:"users"`
	Friendships []AdminGraphLink `json:"friendships"`
	Requests    []AdminGraphLink `json:"requests"`
}

// AdminGraphUser: Group is the user's current group, the first of AdminUserSummary.Groups; null without a stored
// group.
type AdminGraphUser struct {
	ISU        int        `json:"isu"`
	Name       string     `json:"name"`
	PictureURL *string    `json:"pictureUrl"`
	Group      *GroupData `json:"group"`
}

type AdminGraphLink struct {
	From int `json:"from"`
	To   int `json:"to"`
}
