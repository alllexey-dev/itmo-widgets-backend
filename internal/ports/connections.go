package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Provider: connections (internal/feature/connections). Besides these, connections provides auth.ConnectionResolver
// and auth.ClientSessions (see auth.go).

// AgentEvents is the per-user event log agents read (`GET /api/client/events`, long-poll).
//
// Consumer: sportqueue (SportNotificationDeliveryService).
type AgentEvents interface {
	// Append adds an event of typ with payload (written with jsonx.MarshalOmitNull) unless the user already has one
	// with dedupKey; true when it was added. Waiting long-polls wake after commit. Joins the caller's tx (the
	// callers call it with none, so it commits on its own). Mirrors ClientEventService.append.
	Append(ctx context.Context, userID uuid.UUID, typ, dedupKey string, payload any, expiresAt time.Time) (bool, error)
}

// AgentReachability tells whether a user has a live agent connection that holds a scope.
//
// Consumer: sportqueue (SportQueueTransitionService: sport,
// which decides the attempt executor). Joins the caller's tx (read). Mirrors ClientReachability.isLive(userId, scope).
type AgentReachability interface {
	IsLive(ctx context.Context, userID uuid.UUID, scope wire.ConnectionScope) (bool, error)
}

// AgentSportReports rechecks the exact connection and the still-live event
// for an agent reservation. The sport queue calls it under the owner lock.
type AgentSportReports interface {
	CanReportSport(ctx context.Context, owner, connection uuid.UUID, approvedAt, reservedAt time.Time, eventID, eventType string) (bool, error)
}

// ConnectionLastUsed is the connection part of a user's last activity.
//
// Consumer: activity (UserLastSeen). Joins the caller's tx (read).
type ConnectionLastUsed interface {
	// LastUsed is the latest request of any connection of the user, live or revoked; false when none was used.
	// Mirrors ConnectionService.lastUsed.
	LastUsed(ctx context.Context, userID uuid.UUID) (time.Time, bool, error)

	// LastUsedByUser is LastUsed of every user with a used connection, in one query. Mirrors
	// ConnectionService.lastUsedByUser.
	LastUsedByUser(ctx context.Context) (map[uuid.UUID]time.Time, error)
}

// BrowserSession is who an iw_sso cookie belongs to.
type BrowserSession struct {
	UserID uuid.UUID
	ISU    int
}

// BrowserSessions resolves the iw_sso cookie of the site's pages (docs/contracts/connections.md#the-sso-cookie). It
// only says who the visitor is; no route of the API accepts it.
//
// Consumer: services (GET /internal/authz).
type BrowserSessions interface {
	// BrowserSession is the owner of a live web connection the token belongs to, nil for any other token. A visit
	// counts as a use of the connection.
	BrowserSession(ctx context.Context, token string) (*BrowserSession, error)
}

// ClientConnections ends connections from outside the module.
//
// Consumer: services (revoking a role).
type ClientConnections interface {
	// RevokeOfClient revokes every live connection of userID to the registered client and returns their number.
	// Requires the caller's tx, which holds the user row.
	RevokeOfClient(ctx context.Context, userID uuid.UUID, clientID string) (int, error)
}

// Admin and statistics (consumed by admin in wave 2).

// PairingStep is a step of a CONNECT pairing as the pairing counter counts it (Kotlin PairingStep).
type PairingStep string

const (
	PairingStepCreated  PairingStep = "CREATED"
	PairingStepOpened   PairingStep = "OPENED"
	PairingStepApproved PairingStep = "APPROVED"
	PairingStepClaimed  PairingStep = "CLAIMED"
	PairingStepExpired  PairingStep = "EXPIRED"
)

// ConnectionStats is the connection figures of one period, one row per day (Kotlin ConnectionStats).
type ConnectionStats struct {
	Days []ConnectionStatsDay
}

// ConnectionStatsDay is one Europe/Moscow day: connections created and revoked per client, every ClientType a key.
type ConnectionStatsDay struct {
	Day     jsonx.LocalDate
	Created map[wire.ClientType]int64
	Revoked map[wire.ClientType]int64
}

// PairingFunnel is the CONNECT pairings of one client over a period, every PairingStep a key of Steps.
type PairingFunnel struct {
	Client wire.ClientType
	Steps  map[PairingStep]int64
}

// ClientGrant is a grant a registered client may request (Kotlin ClientGrant).
type ClientGrant struct {
	ID                 string
	Required           bool
	RequestedByDefault bool
	Purpose            *string
}

// ClientKey is a public key of a confidential client (Kotlin ClientKey).
type ClientKey struct {
	Kid       string
	PublicKey string
}

// ConnectionClient is a registry entry of a client app (Kotlin ConnectionClient).
type ConnectionClient struct {
	ID         string
	Kind       wire.ClientType
	Name       string
	Homepage   *string
	IconURL    *string
	Deployment wire.ClientDeployment
	Auth       wire.ClientAuth
	Status     wire.ClientStatus
	MaxPerUser *int
	Grants     []ClientGrant
	CreatedAt  time.Time
	UpdatedAt  time.Time
	ReturnURL  *string
	Keys       []ClientKey
}

// SavedClient is the result of a registry save: whether it created the entry, and how many connections a
// suspension or a dropped grant revoked.
type SavedClient struct {
	Client             ConnectionClient
	Created            bool
	RevokedConnections int
}

// ConnectionsAdmin is what admin reads and changes on connections.
//
// Consumer: admin (AdminDashboardService, AdminUsersService, AdminFeatureStatsService,
// AdminConnectionClientsService).
type ConnectionsAdmin interface {
	// Stats mirrors ConnectionStatistics.stats; the caller holds a read-only tx.
	Stats(ctx context.Context, period stats.Period) (ConnectionStats, error)
	// Pairing mirrors ConnectionStatistics.pairing; the caller holds a read-only tx.
	Pairing(ctx context.Context, period stats.Period) ([]PairingFunnel, error)
	// CountCreatedSince mirrors ConnectionService.countCreatedSince; joins the caller's tx (read).
	CountCreatedSince(ctx context.Context, client wire.ClientType, since time.Time) (int64, error)
	// NamesOf is the name of each existing connection among ids; joins the caller's tx (read).
	NamesOf(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error)
	// IsAgentGranted mirrors ClientAccessService.isAgentGranted; joins the caller's tx (read).
	IsAgentGranted(ctx context.Context, userID uuid.UUID) (bool, error)
	// SetAgentGranted sets the inert beta grant; true when it changed. Connections are kept either way. Joins the
	// caller's tx. Mirrors ClientAccessService.setAgentGranted.
	SetAgentGranted(ctx context.Context, userID uuid.UUID, granted bool) (bool, error)
	// Clients is every registry entry. Mirrors ConnectionClientRegistry.all.
	Clients(ctx context.Context) ([]ConnectionClient, error)
	// Client is the entry of id, nil when there is none. Mirrors ConnectionClientRegistry.find.
	Client(ctx context.Context, id string) (*ConnectionClient, error)
	// SaveClient validates and stores client under the registry lock, revoking connections it no longer allows.
	// Joins the caller's tx (the caller audits in it). Mirrors ConnectionClientRegistry.save.
	SaveClient(ctx context.Context, client ConnectionClient) (SavedClient, error)
}

// ConnectionsAccountDeletion is connections' part of deleting an account (docs/ops/account-deletion.md).
//
// Consumer: users (account deletion, Kotlin AccountDeletionService). Requires the caller's tx.
type ConnectionsAccountDeletion interface {
	// DeleteAccount deletes the pairing challenges the account opened, its connections (with the challenges renewing
	// them), its events and its connection user row.
	DeleteAccount(ctx context.Context, userID uuid.UUID) error
}
