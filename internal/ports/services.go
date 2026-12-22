package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Provider: services (internal/feature/services), the registry of the site's web services and who may open them
// (docs/contracts/services.md).

// WebService is a registry entry.
type WebService struct {
	ID   string
	Path string
	Name string
	// Icon is a data: image.
	Icon       string
	Visibility wire.ServiceVisibility
	Roles      []string
	// ClientID is the connection client whose pairing the role decides; closed services only.
	ClientID *string
}

// WebServiceEntry is a service with the number of people who hold a role in it.
type WebServiceEntry struct {
	Service WebService
	People  int
}

// SavedWebService is the result of a registry save. Secret is the new service's secret, shown once.
type SavedWebService struct {
	Entry   WebServiceEntry
	Created bool
	Changed bool
	Secret  *string
}

// ServiceAccess is one person's role in a service.
type ServiceAccess struct {
	ISU          int
	Role         string
	GrantedByISU int
	GrantedAt    time.Time
}

// RevokedServiceAccess is what a revocation took away: the role and the live connections of the service's client.
type RevokedServiceAccess struct {
	Role        string
	Connections int
}

// ServicesAdmin is what admin reads and changes on services. The writes require the caller's tx (the caller audits
// in it); the in-memory copy reloads after the commit.
//
// Consumer: admin (operations).
type ServicesAdmin interface {
	Services(ctx context.Context) ([]WebServiceEntry, error)
	// SaveService validates and stores the entry whole; an equal one changes nothing.
	SaveService(ctx context.Context, service WebService) (SavedWebService, error)
	// NewSecret replaces the secret of id and returns it; 404 not_found for an unknown service.
	NewSecret(ctx context.Context, id string) (string, error)
	// Access is who holds a role in id, by ISU; 404 not_found for an unknown service.
	Access(ctx context.Context, id string) ([]ServiceAccess, error)
	// Grant gives isu the role, replacing the one they hold; previous is that one, nil for none. The same role
	// changes nothing.
	Grant(ctx context.Context, id string, isu int, role string, byISU int) (access ServiceAccess, previous *string, err error)
	// Revoke takes the role of isu away and revokes their live connections of the service's client; nil when they
	// held none.
	Revoke(ctx context.Context, id string, isu int) (*RevokedServiceAccess, error)
}

// ServicePairing tells whether a user may connect a client app: a client that belongs to a service is only for people
// with a role in it, any other for everyone. Joins the caller's tx and reads the tables, not the in-memory copy, so
// an approval that holds the user row sees the latest committed revocation.
//
// Consumer: connections (pairing).
type ServicePairing interface {
	MayPair(ctx context.Context, userID uuid.UUID, clientID string) (bool, error)
}

// ServicesAccountDeletion is services' part of deleting an account (docs/ops/account-deletion.md).
//
// Consumer: users. Requires the caller's tx.
type ServicesAccountDeletion interface {
	// DeleteAccount deletes the roles of isu and names the placeholder where the account granted one.
	DeleteAccount(ctx context.Context, isu, placeholderISU int) error
}
