package wire

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// AdminUserSummary is the stored identity for admin lists: groups come from the ID token, highest course first.
type AdminUserSummary struct {
	ISU        int         `json:"isu"`
	Name       string      `json:"name"`
	PictureURL *string     `json:"pictureUrl"`
	Groups     []GroupData `json:"groups"`
}

// AdminUserItem is a row of the user search. ActiveRestrictions counts the restrictions in force now: not revoked,
// started and not expired.
type AdminUserItem struct {
	ISU                int           `json:"isu"`
	Name               string        `json:"name"`
	PictureURL         *string       `json:"pictureUrl"`
	Groups             []GroupData   `json:"groups"`
	Roles              []string      `json:"roles"`
	CreatedAt          jsonx.Instant `json:"createdAt"`
	ActiveRestrictions int           `json:"activeRestrictions"`
}

// AdminDevice: the `app*` fields are the build the device last reported in `X-App-Version` and when; all null for a
// device that never reported one (Android 2.2 and older).
type AdminDevice struct {
	Name             string         `json:"name"`
	LastLogin        jsonx.Instant  `json:"lastLogin"`
	AppVersion       *string        `json:"appVersion"`
	AppBuild         *int           `json:"appBuild"`
	AppPlatform      *AppPlatform   `json:"appPlatform"`
	AppDistribution  *string        `json:"appDistribution"`
	AppVersionSeenAt *jsonx.Instant `json:"appVersionSeenAt"`
	Platform         AppPlatform    `json:"platform"`
}

// AdminClient is one client of the user from `X-Client` (ADR 0034): an app install or a connection. Name is the
// connection's name, null for an app install. Custom marks a fork or self-built client.
type AdminClient struct {
	Kind        client.ClientKind `json:"kind"`
	Name        *string           `json:"name"`
	Version     string            `json:"version"`
	Build       *string           `json:"build"`
	Channel     *string           `json:"channel"`
	Source      *string           `json:"source"`
	Commit      *string           `json:"commit"`
	Base        *string           `json:"base"`
	Custom      bool              `json:"custom"`
	OS          *string           `json:"os"`
	Browser     *string           `json:"browser"`
	FirstSeenAt jsonx.Instant     `json:"firstSeenAt"`
	LastSeenAt  jsonx.Instant     `json:"lastSeenAt"`
}

// AdminUserDetail: User and Groups carry every group the ID token ever listed. LastSeen is the latest device login,
// connection use or client request. Clients are the user's clients, most recently seen first. AgentAccess is the
// stored grant of the closed agent beta; it is deprecated and decides nothing since agents are open to everyone.
type AdminUserDetail struct {
	User         AdminUserSummary   `json:"user"`
	Roles        []string           `json:"roles"`
	Groups       []GroupData        `json:"groups"`
	CreatedAt    jsonx.Instant      `json:"createdAt"`
	Devices      []AdminDevice      `json:"devices"`
	FriendsCount int64              `json:"friendsCount"`
	LinksCount   int64              `json:"linksCount"`
	Restrictions []AdminRestriction `json:"restrictions"`
	LastSeen     *jsonx.Instant     `json:"lastSeen"`
	AgentAccess  bool               `json:"agentAccess"`
	Clients      []AdminClient      `json:"clients"`
}

// AdminAgentAccess is both the body and the answer of the deprecated `PUT /api/admin/users/{isu}/agent-access`: the
// inert grant of the closed agent beta, stored and audited.
type AdminAgentAccess struct {
	Enabled bool `json:"enabled"`
}
