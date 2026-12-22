package services

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

type store struct{ db *db.DB }

func (s *store) q(ctx context.Context) db.Querier { return s.db.Q(ctx) }

const serviceColumns = `id, path, name, icon, visibility, roles, client_id, secret_hash`

func scanEntry(row pgx.Row) (*entry, error) {
	e := &entry{roleOf: map[int]string{}}
	if err := row.Scan(&e.ID, &e.Path, &e.Name, &e.Icon, &e.Visibility, &e.Roles, &e.ClientID, &e.secretHash); err != nil {
		return nil, err
	}
	return e, nil
}

func (s *store) entries(ctx context.Context) ([]*entry, error) {
	rows, err := s.q(ctx).Query(ctx, `SELECT `+serviceColumns+` FROM services ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *store) snapshot(ctx context.Context) (*snapshot, error) {
	list, err := s.entries(ctx)
	if err != nil {
		return nil, err
	}
	out := &snapshot{byID: make(map[string]*entry, len(list)), list: list}
	for _, e := range list {
		out.byID[e.ID] = e
	}
	rows, err := s.q(ctx).Query(ctx, `SELECT service_id, isu, role FROM service_access`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, role string
		var isu int
		if err := rows.Scan(&id, &isu, &role); err != nil {
			return nil, err
		}
		// A service another instance added between the two reads comes with the next reload.
		if e := out.byID[id]; e != nil {
			e.roleOf[isu] = role
		}
	}
	return out, rows.Err()
}

// lock is the stored entry of id without its roles, its row locked; nil when there is none.
func (s *store) lock(ctx context.Context, id string) (*entry, error) {
	e, err := scanEntry(s.q(ctx).QueryRow(ctx, `SELECT `+serviceColumns+` FROM services WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return e, err
}

// insert reports false when the id appeared meanwhile.
func (s *store) insert(ctx context.Context, w ports.WebService, secretHash string) (bool, error) {
	tag, err := s.q(ctx).Exec(ctx, `INSERT INTO services (`+serviceColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (id) DO NOTHING`, w.ID, w.Path, w.Name, w.Icon, string(w.Visibility), w.Roles, w.ClientID, secretHash)
	return err == nil && tag.RowsAffected() == 1, err
}

func (s *store) update(ctx context.Context, w ports.WebService) error {
	_, err := s.q(ctx).Exec(ctx, `UPDATE services SET path = $2, name = $3, icon = $4, visibility = $5, roles = $6,
		client_id = $7 WHERE id = $1`, w.ID, w.Path, w.Name, w.Icon, string(w.Visibility), w.Roles, w.ClientID)
	return err
}

func (s *store) setSecret(ctx context.Context, id, hash string) error {
	_, err := s.q(ctx).Exec(ctx, `UPDATE services SET secret_hash = $2 WHERE id = $1`, id, hash)
	return err
}

// taken names what another service already uses: its path or its client.
func (s *store) taken(ctx context.Context, w ports.WebService) (path, client bool, err error) {
	err = s.q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM services WHERE id <> $1 AND path = $2),
		EXISTS (SELECT 1 FROM services WHERE id <> $1 AND client_id = $3)`, w.ID, w.Path, w.ClientID).Scan(&path, &client)
	return path, client, err
}

func (s *store) clientExists(ctx context.Context, id string) (bool, error) {
	var ok bool
	err := s.q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM connection_clients WHERE id = $1)`, id).Scan(&ok)
	return ok, err
}

// usedRoles are the roles people hold in the service.
func (s *store) usedRoles(ctx context.Context, id string) ([]string, error) {
	rows, err := s.q(ctx).Query(ctx, `SELECT DISTINCT role FROM service_access WHERE service_id = $1 ORDER BY role`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s *store) people(ctx context.Context) (map[string]int, error) {
	rows, err := s.q(ctx).Query(ctx, `SELECT service_id, count(*)::int FROM service_access GROUP BY service_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

func (s *store) access(ctx context.Context, id string) ([]ports.ServiceAccess, error) {
	rows, err := s.q(ctx).Query(ctx, `SELECT isu, role, granted_by, granted_at FROM service_access WHERE service_id = $1
		ORDER BY isu`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ports.ServiceAccess{}
	for rows.Next() {
		var a ports.ServiceAccess
		if err := rows.Scan(&a.ISU, &a.Role, &a.GrantedByISU, &a.GrantedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// accessOf is one person's role; the caller holds the service's row.
func (s *store) accessOf(ctx context.Context, id string, isu int) (*ports.ServiceAccess, error) {
	a := ports.ServiceAccess{ISU: isu}
	err := s.q(ctx).QueryRow(ctx, `SELECT role, granted_by, granted_at FROM service_access WHERE service_id = $1 AND isu = $2`,
		id, isu).Scan(&a.Role, &a.GrantedByISU, &a.GrantedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *store) grant(ctx context.Context, id string, a ports.ServiceAccess) error {
	_, err := s.q(ctx).Exec(ctx, `INSERT INTO service_access (service_id, isu, role, granted_by, granted_at)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT (service_id, isu) DO UPDATE
		SET role = excluded.role, granted_by = excluded.granted_by, granted_at = excluded.granted_at`,
		id, a.ISU, a.Role, a.GrantedByISU, a.GrantedAt)
	return err
}

func (s *store) revoke(ctx context.Context, id string, isu int) error {
	_, err := s.q(ctx).Exec(ctx, `DELETE FROM service_access WHERE service_id = $1 AND isu = $2`, id, isu)
	return err
}

// MayPair is ports.ServicePairing.
func (s *store) MayPair(ctx context.Context, userID uuid.UUID, clientID string) (bool, error) {
	var ok bool
	err := s.q(ctx).QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM services WHERE client_id = $1) OR EXISTS (
		SELECT 1 FROM services s JOIN service_access a ON a.service_id = s.id JOIN users u ON u.isu = a.isu
		WHERE s.client_id = $1 AND u.id = $2)`, clientID, userID).Scan(&ok)
	return ok, err
}

// deleteAccount drops the roles of isu and moves the ones it granted to the placeholder; it reports whether a role
// went, which the memory must learn.
func (s *store) deleteAccount(ctx context.Context, isu, placeholderISU int) (bool, error) {
	tag, err := s.q(ctx).Exec(ctx, `DELETE FROM service_access WHERE isu = $1`, isu)
	if err != nil {
		return false, err
	}
	_, err = s.q(ctx).Exec(ctx, `UPDATE service_access SET granted_by = $2 WHERE granted_by = $1`, isu, placeholderISU)
	return tag.RowsAffected() > 0, err
}
