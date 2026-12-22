package ops

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The site's web services and who may open them (docs/contracts/admin.md#services). A write that changes something
// is audited once, in its transaction; repeating it changes and records nothing. The audit names a person as the
// target of a role change, so the deletion of an account reaches it, and never a secret.

func (s *service) services(ctx context.Context, adminID uuid.UUID) ([]wire.AdminService, error) {
	var out []wire.AdminService
	err := s.readOnly(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		list, err := s.Services.Services(ctx)
		if err != nil {
			return err
		}
		out = make([]wire.AdminService, len(list))
		for i, e := range list {
			out[i] = serviceView(e)
		}
		return nil
	})
	return out, err
}

// saveService creates or replaces the entry id.
func (s *service) saveService(ctx context.Context, adminID uuid.UUID, id string, request wire.AdminServiceRequest) (wire.AdminServiceSaved, error) {
	var out wire.AdminServiceSaved
	err := s.DB.InTx(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		saved, err := s.Services.SaveService(ctx, ports.WebService{ID: id, Path: request.Path, Name: request.Name,
			Icon: request.Icon, Visibility: request.Visibility, Roles: orEmpty(request.Roles), ClientID: request.ClientID})
		if err != nil {
			return err
		}
		if saved.Changed {
			action := "updated"
			if saved.Created {
				action = "created"
			}
			w := saved.Entry.Service
			details := []string{action, string(w.Visibility), "path " + w.Path, "roles " + strings.Join(w.Roles, " ")}
			if w.ClientID != nil {
				details = append(details, "client "+*w.ClientID)
			}
			text := strings.Join(details, ", ")
			if err := s.record(ctx, adminID, audit.ServiceChanged, "service:"+id, &text); err != nil {
				return err
			}
		}
		out = wire.AdminServiceSaved{Service: serviceView(saved.Entry), Secret: saved.Secret}
		return nil
	})
	return out, err
}

func (s *service) replaceServiceSecret(ctx context.Context, adminID uuid.UUID, id string) (wire.AdminServiceSecret, error) {
	var out wire.AdminServiceSecret
	err := s.DB.InTx(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		secret, err := s.Services.NewSecret(ctx, id)
		if err != nil {
			return err
		}
		out.Secret = secret
		return s.record(ctx, adminID, audit.ServiceSecretReplaced, "service:"+id, nil)
	})
	return out, err
}

func (s *service) serviceAccess(ctx context.Context, adminID uuid.UUID, id string) ([]wire.AdminServiceAccess, error) {
	var out []wire.AdminServiceAccess
	err := s.readOnly(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		list, err := s.Services.Access(ctx, id)
		if err != nil {
			return err
		}
		out, err = s.accessViews(ctx, list)
		return err
	})
	return out, err
}

func (s *service) grantServiceAccess(ctx context.Context, adminID uuid.UUID, id string, isu int, role string) (wire.AdminServiceAccess, error) {
	var out wire.AdminServiceAccess
	err := s.DB.InTx(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		admins, err := s.Users.SummaryRows(ctx, []uuid.UUID{adminID})
		if err != nil {
			return err
		}
		if len(admins) != 1 {
			return fmt.Errorf("admin: %d summary rows of the caller", len(admins))
		}
		access, previous, err := s.Services.Grant(ctx, id, isu, role, admins[0].ISU)
		if err != nil {
			return err
		}
		if previous == nil || *previous != role {
			details := fmt.Sprintf("service %s, role %s", id, role)
			if previous != nil {
				details = fmt.Sprintf("service %s, role %s -> %s", id, *previous, role)
			}
			if err := s.record(ctx, adminID, audit.ServiceAccessGranted, fmt.Sprintf("user:%d", isu), &details); err != nil {
				return err
			}
		}
		views, err := s.accessViews(ctx, []ports.ServiceAccess{access})
		if err != nil {
			return err
		}
		out = views[0]
		return nil
	})
	return out, err
}

// revokeServiceAccess also ends the person's connections of the service's client, in the same transaction.
func (s *service) revokeServiceAccess(ctx context.Context, adminID uuid.UUID, id string, isu int) (wire.AdminServiceRevocation, error) {
	var out wire.AdminServiceRevocation
	err := s.DB.InTx(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		revoked, err := s.Services.Revoke(ctx, id, isu)
		if err != nil || revoked == nil {
			return err
		}
		out.RevokedConnections = revoked.Connections
		details := fmt.Sprintf("service %s, role %s", id, revoked.Role)
		if revoked.Connections > 0 {
			details += fmt.Sprintf(", %d connections revoked", revoked.Connections)
		}
		return s.record(ctx, adminID, audit.ServiceAccessRevoked, fmt.Sprintf("user:%d", isu), &details)
	})
	return out, err
}

func serviceView(e ports.WebServiceEntry) wire.AdminService {
	w := e.Service
	return wire.AdminService{ID: w.ID, Path: w.Path, Name: w.Name, Icon: w.Icon, Visibility: w.Visibility,
		Roles: orEmpty(w.Roles), ClientID: w.ClientID, People: e.People}
}

// accessViews names the people of a list and who granted them, in two queries.
func (s *service) accessViews(ctx context.Context, list []ports.ServiceAccess) ([]wire.AdminServiceAccess, error) {
	out := make([]wire.AdminServiceAccess, len(list))
	if len(list) == 0 {
		return out, nil
	}
	isus := make([]int, 0, 2*len(list))
	for _, a := range list {
		isus = append(isus, a.ISU, a.GrantedByISU)
	}
	rows, err := s.Users.SummaryRowsByISU(ctx, isus)
	if err != nil {
		return nil, err
	}
	byID, err := s.summariesOfRows(ctx, rows)
	if err != nil {
		return nil, err
	}
	byISU := make(map[int]*wire.AdminUserSummary, len(byID))
	for _, summary := range byID {
		byISU[summary.ISU] = &summary
	}
	for i, a := range list {
		out[i] = wire.AdminServiceAccess{ISU: a.ISU, Role: a.Role, User: byISU[a.ISU], GrantedBy: byISU[a.GrantedByISU],
			GrantedAt: jsonx.NewInstant(a.GrantedAt)}
	}
	return out, nil
}
