package ops

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The registry of connected client apps for the owner (Kotlin AdminConnectionClientsService,
// docs/contracts/admin.md#connected-client-apps). A write that changes an entry is audited once, in its transaction;
// repeating the same entry changes and records nothing.

func (s *service) connectionClients(ctx context.Context, adminID uuid.UUID) ([]wire.ConnectionClientAdmin, error) {
	if err := s.requireAdmin(ctx, adminID); err != nil {
		return nil, err
	}
	clients, err := s.Connections.Clients(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]wire.ConnectionClientAdmin, len(clients))
	for i, c := range clients {
		out[i] = clientView(c)
	}
	return out, nil
}

// updateConnectionClient creates or replaces the entry id; suspending it revokes the client's live connections.
func (s *service) updateConnectionClient(ctx context.Context, adminID uuid.UUID, id string,
	request wire.ConnectionClientAdmin) (wire.ConnectionClientAdmin, error) {
	var out wire.ConnectionClientAdmin
	err := s.DB.InTx(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		if request.ID != id {
			return apierr.InvalidRequestDataf("The body's id must be the path's")
		}
		existing, err := s.Connections.Client(ctx, id)
		if err != nil {
			return err
		}
		if existing != nil && sameClient(clientView(*existing), request) {
			out = request
			return nil
		}
		saved, err := s.Connections.SaveClient(ctx, clientModel(request, existing))
		if err != nil {
			return err
		}
		created := "updated"
		if saved.Created {
			created = "created"
		}
		details := []string{created, "status " + string(saved.Client.Status)}
		if len(saved.Client.Keys) > 0 {
			kids := make([]string, len(saved.Client.Keys))
			for i, k := range saved.Client.Keys {
				kids[i] = k.Kid
			}
			details = append(details, "keys "+strings.Join(kids, " "))
		}
		if saved.RevokedConnections > 0 {
			details = append(details, fmt.Sprintf("%d connections revoked", saved.RevokedConnections))
		}
		text := strings.Join(details, ", ")
		if err := s.record(ctx, adminID, audit.ConnectionClientChanged, "connection-client:"+id, &text); err != nil {
			return err
		}
		out = clientView(saved.Client)
		return nil
	})
	return out, err
}

func clientView(c ports.ConnectionClient) wire.ConnectionClientAdmin {
	grants := make([]wire.ConnectionClientGrantAdmin, len(c.Grants))
	for i, g := range c.Grants {
		grants[i] = wire.ConnectionClientGrantAdmin{ID: g.ID, Required: g.Required, RequestedByDefault: g.RequestedByDefault,
			Purpose: g.Purpose}
	}
	keys := make([]wire.ConnectionClientKeyAdmin, len(c.Keys))
	for i, k := range c.Keys {
		keys[i] = wire.ConnectionClientKeyAdmin{Kid: k.Kid, PublicKey: k.PublicKey}
	}
	return wire.ConnectionClientAdmin{
		ID: c.ID, Kind: c.Kind, Name: c.Name, Homepage: c.Homepage, IconURL: c.IconURL, Deployment: c.Deployment,
		Auth: c.Auth, Status: c.Status, MaxPerUser: c.MaxPerUser, Grants: grants, ReturnURL: c.ReturnURL, Keys: keys,
	}
}

// sameClient is the equality of two entries as the owner edits them (Kotlin data class equality): pointers compare
// by what they point to, an empty list equals an absent one.
func sameClient(a, b wire.ConnectionClientAdmin) bool {
	a.Grants, b.Grants = orEmpty(a.Grants), orEmpty(b.Grants)
	a.Keys, b.Keys = orEmpty(a.Keys), orEmpty(b.Keys)
	return reflect.DeepEqual(a, b)
}

// clientModel is the entry to save; a new one carries no times of its own, the registry stamps it.
func clientModel(request wire.ConnectionClientAdmin, existing *ports.ConnectionClient) ports.ConnectionClient {
	grants := make([]ports.ClientGrant, len(request.Grants))
	for i, g := range request.Grants {
		grants[i] = ports.ClientGrant{ID: g.ID, Required: g.Required, RequestedByDefault: g.RequestedByDefault, Purpose: g.Purpose}
	}
	keys := make([]ports.ClientKey, len(request.Keys))
	for i, k := range request.Keys {
		keys[i] = ports.ClientKey{Kid: k.Kid, PublicKey: k.PublicKey}
	}
	createdAt, updatedAt := time.Unix(0, 0).UTC(), time.Unix(0, 0).UTC()
	if existing != nil {
		createdAt, updatedAt = existing.CreatedAt, existing.UpdatedAt
	}
	return ports.ConnectionClient{
		ID: request.ID, Kind: request.Kind, Name: request.Name, Homepage: request.Homepage, IconURL: request.IconURL,
		Deployment: request.Deployment, Auth: request.Auth, Status: request.Status, MaxPerUser: request.MaxPerUser,
		Grants: grants, CreatedAt: createdAt, UpdatedAt: updatedAt, ReturnURL: request.ReturnURL, Keys: keys,
	}
}
