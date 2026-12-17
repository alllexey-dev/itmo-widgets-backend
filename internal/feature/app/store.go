package app

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// Store reads and writes single app_settings rows. The feature that owns a key parses, validates, authorizes and
// audits it; the store only reads and writes the row.
type Store struct {
	db *db.DB
}

var _ ports.AppSettingStore = (*Store)(nil)

// NewStore is the store over d.
func NewStore(d *db.DB) *Store { return &Store{db: d} }

// Find is the row of key, nil when there is none.
func (s *Store) Find(ctx context.Context, key string) (*ports.AppSetting, error) {
	rows, err := s.findAll(ctx, []string{key})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// Store writes the row of key, replacing a stored one whole.
func (s *Store) Store(ctx context.Context, key, value string, actorID uuid.UUID, at time.Time) error {
	return s.storeAll(ctx, []ports.AppSetting{{Key: key, Value: value, UpdatedAt: at, UpdatedBy: &actorID}})
}

func (s *Store) findAll(ctx context.Context, keys []string) ([]ports.AppSetting, error) {
	var out []ports.AppSetting
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		rows, err := s.db.Q(ctx).Query(ctx,
			`SELECT key, value, updated_at, updated_by FROM app_settings WHERE key = ANY($1)`, keys)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.AppSetting, error) {
			var r ports.AppSetting
			err := row.Scan(&r.Key, &r.Value, &r.UpdatedAt, &r.UpdatedBy)
			r.UpdatedAt = r.UpdatedAt.UTC()
			return r, err
		})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return out, err
}

// storeAll writes every row in one transaction; Hibernate's save of an assigned key is a merge, so a stored row is
// replaced whole.
func (s *Store) storeAll(ctx context.Context, settings []ports.AppSetting) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		for _, r := range settings {
			_, err := s.db.Q(ctx).Exec(ctx, `
				INSERT INTO app_settings (key, value, updated_at, updated_by) VALUES ($1, $2, $3, $4)
				ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at,
					updated_by = excluded.updated_by`,
				r.Key, r.Value, r.UpdatedAt, r.UpdatedBy)
			if err != nil {
				return err
			}
		}
		return nil
	})
}
