package wire

import (
	"encoding/json"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// WatchedSheet is the read-only, account-wide plan for an authorised agent.
type WatchedSheet struct {
	SheetID string        `json:"sheetId"`
	Cells   []WatchedCell `json:"cells"`
}

type WatchedCell struct {
	GID        int64  `json:"gid"`
	Column     int    `json:"column"`
	HeaderHash string `json:"headerHash"`
}

// ClientType is the kind of a connected client (docs/contracts/connections.md#clients): the beta switches and the
// client routes go by kind, what a client may request by its entry in the registry. `app` is for client apps
// registered later.
type ClientType string

const (
	ClientTypeAgent ClientType = "agent"
	ClientTypeMcp   ClientType = "mcp"
	ClientTypeWeb   ClientType = "web"
	ClientTypeApp   ClientType = "app"
)

func (ClientType) EnumValues() []string { return []string{"agent", "mcp", "web", "app"} }

// ItmoStatus is the client's own report of its ITMO.ID session: working, closed by ITMO (it waits for a renewal) or
// none.
type ItmoStatus string

const (
	ItmoStatusOk     ItmoStatus = "ok"
	ItmoStatusClosed ItmoStatus = "closed"
	ItmoStatusNone   ItmoStatus = "none"
)

func (ItmoStatus) EnumValues() []string { return []string{"ok", "closed", "none"} }

// ConnectionScope is what a connection may do: the routes it may call and, for an agent, the events it receives
// (docs/contracts/connections.md#scopes). The value is the request and storage name.
type ConnectionScope string

const (
	ConnectionScopeSport         ConnectionScope = "sport"
	ConnectionScopeFriendsRead   ConnectionScope = "friends:read"
	ConnectionScopeScheduleWrite ConnectionScope = "schedule:write"
	ConnectionScopeReviewsRead   ConnectionScope = "reviews:read"
	ConnectionScopeLinksRead     ConnectionScope = "links:read"
	ConnectionScopeSportQueue    ConnectionScope = "sport:queue"
	ConnectionScopeUser          ConnectionScope = "user"
	ConnectionScopeWatchSchedule ConnectionScope = "watch:schedule"
	ConnectionScopeWatchMarks    ConnectionScope = "watch:marks"
	ConnectionScopeWatchBars     ConnectionScope = "watch:bars"
	ConnectionScopeWatchSheets   ConnectionScope = "watch:sheets"
	ConnectionScopeWatchQR       ConnectionScope = "watch:qr"
)

func (ConnectionScope) EnumValues() []string {
	return []string{"sport", "friends:read", "schedule:write", "reviews:read", "links:read", "sport:queue", "user",
		"watch:schedule", "watch:marks", "watch:bars", "watch:sheets", "watch:qr"}
}

// ClientDeployment is where a client app runs: on the user's own machine for that user alone, or as a service
// holding many users' data.
type ClientDeployment string

const (
	ClientDeploymentSelfHosted ClientDeployment = "self_hosted"
	ClientDeploymentHosted     ClientDeployment = "hosted"
)

func (ClientDeployment) EnumValues() []string { return []string{"self_hosted", "hosted"} }

// ClientAuth is how a client app proves itself: `public` cannot, `confidential` signs a client assertion with a key
// of its entry.
type ClientAuth string

const (
	ClientAuthPublic       ClientAuth = "public"
	ClientAuthConfidential ClientAuth = "confidential"
)

func (ClientAuth) EnumValues() []string { return []string{"public", "confidential"} }

// ClientStatus is the state of a registry entry.
type ClientStatus string

const (
	ClientStatusActive    ClientStatus = "active"
	ClientStatusSuspended ClientStatus = "suspended"
)

func (ClientStatus) EnumValues() []string { return []string{"active", "suspended"} }

// PairKind is what a pairing challenge is for: a new connection or the renewal of one.
type PairKind string

const (
	PairKindConnect PairKind = "CONNECT"
	PairKindRenew   PairKind = "RENEW"
)

func (PairKind) EnumValues() []string { return []string{"CONNECT", "RENEW"} }

// GrantRequest is one grant a client asks for (docs/contracts/connections.md#protocol-2): a grant id of its registry
// entry; Required null keeps the registry's, true makes an optional one required.
type GrantRequest struct {
	ID       string `json:"id" jsonx:"required"`
	Required *bool  `json:"required"`
}

// CreateChallengeRequest is a client asking to connect (docs/contracts/connections.md#pairing). KeyCommitment is
// base64url of SHA-256 over the client's key and pairing secret. Exactly one of Client (a kind, protocol 1: its
// seeded registry entry) and ClientID (a registry entry). Scopes within the client's allowed set, its defaults when
// absent or empty; Grants instead of Scopes makes the challenge protocol 2, as does a ClientID of kind `app`.
// ClientAssertion is required from a confidential client and forbidden for a public one.
type CreateChallengeRequest struct {
	Kind            PairKind           `json:"kind" jsonx:"required"`
	Client          *ClientType        `json:"client"`
	KeyCommitment   string             `json:"keyCommitment" jsonx:"required"`
	Name            string             `json:"name" jsonx:"required"`
	Version         *string            `json:"version"`
	Platform        *string            `json:"platform"`
	Scopes          *[]ConnectionScope `json:"scopes"`
	ClientID        *string            `json:"clientId"`
	Grants          *[]GrantRequest    `json:"grants"`
	ClientAssertion *string            `json:"clientAssertion"`
}

// RenewChallengeRequest: Grants (only `itmo:*` ids and `identity`) are what the client wants added by the renewal
// and make it protocol 2; ClientAssertion as on create.
type RenewChallengeRequest struct {
	KeyCommitment   string          `json:"keyCommitment" jsonx:"required"`
	Grants          *[]GrantRequest `json:"grants"`
	ClientAssertion *string         `json:"clientAssertion"`
}

// CreatedChallenge is returned once to the client; only the hash of ClaimSecret is stored, and it never goes into
// the QR.
type CreatedChallenge struct {
	ChallengeID uuid.UUID     `json:"challengeId"`
	Code        string        `json:"code"`
	ClaimSecret string        `json:"claimSecret"`
	ExpiresAt   jsonx.Instant `json:"expiresAt"`
}

// ClientAppInfo is a registered client app as the phone shows it. Verified is whether the client proves itself with
// its key (a confidential entry); ReturnURL, from the registry alone, is where the phone sends the user after
// approving a pairing the client opened on the same phone.
type ClientAppInfo struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	Homepage   *string          `json:"homepage"`
	IconURL    *string          `json:"iconUrl"`
	Deployment ClientDeployment `json:"deployment"`
	Verified   bool             `json:"verified"`
	ReturnURL  *string          `json:"returnUrl"`
}

// PairingGrant is one requested grant, in registry order. Title and Description are Backend's texts of a `widgets:*`
// grant and of `identity`, null for `itmo:*` (the app owns those texts); Purpose is what this client does with it,
// from the registry. Granted only on a renewal and only for an ITMO grant or `identity`: whether the connection
// already holds it.
type PairingGrant struct {
	ID          string  `json:"id"`
	Required    bool    `json:"required"`
	Title       *string `json:"title"`
	Description *string `json:"description"`
	Purpose     *string `json:"purpose"`
	Granted     *bool   `json:"granted"`
}

// PairingPreview is what the phone shows before it approves; ConnectionID only for a renewal. Protocol, App and
// Grants are written only to an app that opens with `?protocol=2`, so a released app reads the protocol-1 preview
// byte for byte.
type PairingPreview struct {
	ChallengeID     uuid.UUID       `json:"challengeId"`
	Kind            PairKind        `json:"kind"`
	Client          ClientType      `json:"client"`
	Name            string          `json:"name"`
	Version         *string         `json:"version"`
	Platform        *string         `json:"platform"`
	RequestedScopes []ScopeInfo     `json:"requestedScopes"`
	KeyCommitment   string          `json:"keyCommitment"`
	ConnectionID    *uuid.UUID      `json:"connectionId"`
	ExpiresAt       jsonx.Instant   `json:"expiresAt"`
	Protocol        *int            `json:"protocol" jsonx:"omitnull"`
	App             *ClientAppInfo  `json:"app" jsonx:"omitnull"`
	Grants          *[]PairingGrant `json:"grants" jsonx:"omitnull"`
}

// ApprovePairingRequest: every key is sent, any may be null. Protocol 1: SealedBundle (HPKE ciphertext, base64url)
// and Itmo are set for an agent or MCP and null for the web; Scopes only on a new connection, a subset of the
// requested ones, null keeps them all; Granted null. Protocol 2: Granted the grant ids the user chose, Scopes null,
// SealedBundle and Itmo iff Granted has an `itmo:*` id.
type ApprovePairingRequest struct {
	SealedBundle *string            `json:"sealedBundle"`
	Scopes       *[]ConnectionScope `json:"scopes"`
	Itmo         *ItmoSession       `json:"itmo"`
	Granted      *[]string          `json:"granted"`
}

// ApprovedPairing is the answer to an approval.
type ApprovedPairing struct {
	ConnectionID uuid.UUID `json:"connectionId"`
}

// ClaimPairingRequest: ClientAssertion is required from a confidential client and forbidden for a public one.
type ClaimPairingRequest struct {
	ClaimSecret     string  `json:"claimSecret" jsonx:"required"`
	ClientAssertion *string `json:"clientAssertion"`
}

// PairingClaimStatus is where a claimed challenge stands.
type PairingClaimStatus string

const (
	PairingClaimStatusPending PairingClaimStatus = "PENDING"
	PairingClaimStatusOpened  PairingClaimStatus = "OPENED"
	PairingClaimStatusClaimed PairingClaimStatus = "CLAIMED"
)

func (PairingClaimStatus) EnumValues() []string { return []string{"PENDING", "OPENED", "CLAIMED"} }

// PairingClaimResponse is the claim's answer: `PENDING` or `OPENED` (202) until the phone approves, then once
// `CLAIMED` (200) with Connection, Token for a new agent or MCP (the web gets a cookie instead), SealedBundle when
// the phone sealed ITMO grants and Identity, Backend's signed JWT, when this approval granted `identity`.
type PairingClaimResponse struct {
	Status       PairingClaimStatus `json:"status"`
	Token        *string            `json:"token"`
	Connection   *ConnectionInfo    `json:"connection"`
	SealedBundle *string            `json:"sealedBundle"`
	Identity     *string            `json:"identity"`
}

// Jwk is one public key Backend signs identity tokens with, as an RFC 8037 JWK.
type Jwk struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
}

// SetDefaults sets the Kotlin defaults: an Ed25519 signing key.
func (j *Jwk) SetDefaults() {
	j.Kty = "OKP"
	j.Crv = "Ed25519"
	j.Use = "sig"
	j.Alg = "EdDSA"
}

// Jwks is `GET /api/pair/jwks`, written as it is, not in the envelope; no keys while identity is unavailable.
type Jwks struct {
	Keys []Jwk `json:"keys"`
}

// ScopeInfo is a scope with its title and description in the caller's language; clients send only ID back.
type ScopeInfo struct {
	ID          ConnectionScope `json:"id"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
}

// ScopeGrant is one scope the connection's client type allows, and whether this connection holds it.
type ScopeGrant struct {
	Scope   ScopeInfo `json:"scope"`
	Granted bool      `json:"granted"`
}

// ItmoSession is a client's own ITMO.ID session as the phone reported it at the approval: its id and its end.
type ItmoSession struct {
	Sid       string        `json:"sid" jsonx:"required"`
	ExpiresAt jsonx.Instant `json:"expiresAt" jsonx:"required"`
}

// ConnectionInfo is one connection of the caller (docs/contracts/connections.md#devices). Scopes lists every scope
// its registry entry allows, granted or not. Itmo is null for the web; RevokedAt is set only on a revoked connection
// whose ITMO.ID session the phone has not ended yet. Client is the kind, ClientID and App the registry entry,
// ItmoGrants the ITMO grants the phone sealed for the current session, Identity whether it was granted `identity`.
type ConnectionInfo struct {
	ID         uuid.UUID      `json:"id"`
	Client     ClientType     `json:"client"`
	Name       string         `json:"name"`
	Version    *string        `json:"version"`
	Platform   *string        `json:"platform"`
	Scopes     []ScopeGrant   `json:"scopes"`
	CreatedAt  jsonx.Instant  `json:"createdAt"`
	ApprovedAt jsonx.Instant  `json:"approvedAt"`
	LastUsedAt *jsonx.Instant `json:"lastUsedAt"`
	Live       bool           `json:"live"`
	Itmo       *ItmoSession   `json:"itmo"`
	ItmoStatus ItmoStatus     `json:"itmoStatus"`
	RevokedAt  *jsonx.Instant `json:"revokedAt"`
	ClientID   string         `json:"clientId"`
	App        ClientAppInfo  `json:"app"`
	ItmoGrants []string       `json:"itmoGrants"`
	Identity   bool           `json:"identity"`
}

// InstallInfo is a registered app install of the caller; Current is the install making the request. SignedOutAt is
// when `POST /api/users/me/installs/{instanceId}/sign-out` last dropped its push registration, null for an install
// never signed out this way or registered again since.
type InstallInfo struct {
	InstanceID  uuid.UUID      `json:"instanceId"`
	Platform    AppPlatform    `json:"platform"`
	DeviceName  *string        `json:"deviceName"`
	OS          *string        `json:"os"`
	Version     string         `json:"version"`
	FirstSeenAt jsonx.Instant  `json:"firstSeenAt"`
	LastSeenAt  jsonx.Instant  `json:"lastSeenAt"`
	PushEnabled bool           `json:"pushEnabled"`
	SignedOutAt *jsonx.Instant `json:"signedOutAt"`
	Sid         *string        `json:"sid"`
	Current     bool           `json:"current"`
}

// UserDevices is the devices screen: the caller's connections and app installs.
type UserDevices struct {
	Connections []ConnectionInfo `json:"connections"`
	Installs    []InstallInfo    `json:"installs"`
}

// UpdateScopesRequest: Scopes within the connection's allowed set; widening only from the app.
type UpdateScopesRequest struct {
	Scopes []ConnectionScope `json:"scopes" jsonx:"required"`
}

// ClientStatusRequest is what a connected client reports about itself: its ITMO.ID session state and its version.
type ClientStatusRequest struct {
	Itmo    ItmoStatus `json:"itmo" jsonx:"required"`
	Version *string    `json:"version"`
}

// ClientMe is the caller's ISU and own connection; the web reads the rest from `/api/users/me/data` and
// `/api/users/me/roles`.
type ClientMe struct {
	ISU        int            `json:"isu"`
	Connection ConnectionInfo `json:"connection"`
}

// ClientEvent is one event: Type and Payload are the push envelope of the same message, ID its idempotency key.
// Payload is the stored payload of the push of the same type, nulls already omitted, passed through as it is.
type ClientEvent struct {
	Seq        int64           `json:"seq"`
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	OccurredAt jsonx.Instant   `json:"occurredAt"`
	ExpiresAt  jsonx.Instant   `json:"expiresAt"`
	Payload    json.RawMessage `json:"payload"`
}

// ClientEventsPage is one answer of the agent's long-poll.
type ClientEventsPage struct {
	Events     []ClientEvent `json:"events"`
	NextCursor int64         `json:"nextCursor"`
	HasMore    bool          `json:"hasMore"`
	Gap        bool          `json:"gap"`
}

// DeviceConnectedPayloadType is the FCM `type` of DeviceConnectedPayload.
const DeviceConnectedPayloadType = "DEVICE_CONNECTED_PAYLOAD"

// DeviceConnectedPayload is pushed to the owner's devices after every new connection, as `{type, payload}`. Client
// is the wire string of a ClientType and may gain values.
type DeviceConnectedPayload struct {
	ConnectionID uuid.UUID     `json:"connectionId"`
	Client       string        `json:"client"`
	Name         string        `json:"name"`
	ConnectedAt  jsonx.Instant `json:"connectedAt"`
}

func (DeviceConnectedPayload) FcmType() string { return DeviceConnectedPayloadType }

// ClientSignalsRequest is the agent's batch of source names. The connection supplies the owner.
type ClientSignalsRequest struct {
	Kinds []CheckKind `json:"kinds" jsonx:"required"`
}
