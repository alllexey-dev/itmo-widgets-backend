package sheets

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	maxConnections = 128 // including tombstones, which cannot be evicted safely
	maxOwnerBytes  = 1 << 20
	maxClockSkew   = 5 * time.Minute
)

type ownerLocker interface {
	LockByID(context.Context, uuid.UUID) (bool, error)
}

type sheetWatchRevoker interface {
	RevokeSheetWatch(context.Context, uuid.UUID) error
}

// Enabled checks only the owner's opt-in, not permission to read the data.
func (m *Module) Enabled(ctx context.Context, owner uuid.UUID) (bool, error) {
	var enabled bool
	err := m.s.st.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sheet_connection_sync WHERE user_id = $1)`, owner).Scan(&enabled)
	return enabled, err
}

func syncConflict() error {
	return apierr.New(http.StatusConflict, apierr.Conflict, "sheet_sync_generation")
}

// One statement: the generation and every row come from the same database snapshot,
// even if another device is disabling sync while the query runs.
func (s *store) connections(ctx context.Context, owner uuid.UUID) (wire.SheetConnections, error) {
	out := wire.SheetConnections{Entries: []wire.SheetConnectionEntry{}}
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT s.generation, coalesce(e.subject_id, 0), coalesce(e.period_key, ''),
		coalesce(e.updated_at, 0), e.connection FROM sheet_connection_sync s
		LEFT JOIN sheet_connections e USING (user_id) WHERE s.user_id = $1
		ORDER BY e.subject_id, e.period_key`, owner)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var generation uuid.UUID
		var e wire.SheetConnectionEntry
		if err := rows.Scan(&generation, &e.SubjectID, &e.PeriodKey, &e.UpdatedAt, &e.Connection); err != nil {
			return out, err
		}
		out.Enabled, out.Generation = true, &generation
		if e.SubjectID != 0 {
			out.Entries = append(out.Entries, e)
		}
	}
	return out, rows.Err()
}

// The owner lock also serializes with account deletion. Do not lock just the
// generation or the individual entry: neither exists on the first write.
func (s *service) editConnections(ctx context.Context, owner uuid.UUID, edit func(context.Context, *uuid.UUID) error) error {
	return s.st.db.InTx(ctx, func(ctx context.Context) error {
		if s.locker == nil {
			return apierr.Denied()
		}
		found, err := s.locker.LockByID(ctx, owner)
		if err != nil {
			return err
		}
		if !found {
			return apierr.Denied()
		}
		var current uuid.UUID
		err = s.st.db.Q(ctx).QueryRow(ctx, `SELECT generation FROM sheet_connection_sync WHERE user_id = $1`, owner).Scan(&current)
		if errors.Is(err, pgx.ErrNoRows) {
			return edit(ctx, nil)
		}
		if err != nil {
			return err
		}
		return edit(ctx, &current)
	})
}

func (s *service) setSync(ctx context.Context, owner uuid.UUID, req wire.SheetSyncRequest) (wire.SheetConnections, error) {
	var out wire.SheetConnections
	err := s.editConnections(ctx, owner, func(ctx context.Context, current *uuid.UUID) error {
		if req.Generation != nil && (current == nil || *req.Generation != *current) {
			return syncConflict()
		}
		q := s.st.db.Q(ctx)
		switch {
		case !req.Enabled:
			if req.Generation == nil {
				return syncConflict()
			}
			if s.revoker != nil {
				if err := s.revoker.RevokeSheetWatch(ctx, owner); err != nil {
					return err
				}
			}
			// The foreign key removes all configurations and tombstones in this generation.
			if _, err := q.Exec(ctx, `DELETE FROM sheet_connection_sync WHERE user_id = $1`, owner); err != nil {
				return err
			}
		case current == nil:
			if _, err := q.Exec(ctx, `INSERT INTO sheet_connection_sync (user_id) VALUES ($1)`, owner); err != nil {
				return err
			}
		}
		var err error
		out, err = s.st.connections(ctx, owner)
		return err
	})
	return out, err
}

// Both PUT and DELETE return the winner, including for a stale or repeated request.
// The version check runs under the same lock as the write, including for a delete.
func (s *service) editEntry(ctx context.Context, owner, generation uuid.UUID, edit wire.SheetConnectionEntry) (wire.SheetConnectionEntry, error) {
	if edit.UpdatedAt <= 0 || edit.UpdatedAt > s.clock.Now().Add(maxClockSkew).UnixMilli() {
		return wire.SheetConnectionEntry{}, apierr.InvalidRequestDataf("sheet_sync_time")
	}
	winner := edit
	err := s.editConnections(ctx, owner, func(ctx context.Context, current *uuid.UUID) error {
		if current == nil || generation != *current {
			return syncConflict()
		}
		q := s.st.db.Q(ctx)
		old := wire.SheetConnectionEntry{SubjectID: edit.SubjectID, PeriodKey: edit.PeriodKey}
		var supported bool
		err := q.QueryRow(ctx, `SELECT updated_at, connection,
			connection IS NULL OR coalesce((connection->'format')::text = '2', false)
			FROM sheet_connections WHERE user_id = $1 AND subject_id = $2 AND period_key = $3`,
			owner, edit.SubjectID, edit.PeriodKey).Scan(&old.UpdatedAt, &old.Connection, &supported)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			// Record a deletion even when its matching PUT has not arrived yet.
		case err != nil:
			return err
		case !supported:
			return apierr.New(http.StatusConflict, apierr.Conflict, "sheet_sync_format")
		case old.UpdatedAt > edit.UpdatedAt || old.UpdatedAt == edit.UpdatedAt && (old.Connection == nil || edit.Connection != nil):
			winner = old
			return nil
		}

		_, err = q.Exec(ctx, `INSERT INTO sheet_connections(user_id,subject_id,period_key,updated_at,connection)
			VALUES ($1,$2,$3,$4,$5) ON CONFLICT (user_id,subject_id,period_key)
			DO UPDATE SET updated_at = excluded.updated_at, connection = excluded.connection`,
			owner, edit.SubjectID, edit.PeriodKey, edit.UpdatedAt, edit.Connection)
		if err != nil {
			return err
		}
		// Check the resulting set, not just the incoming entry. Returning an error rolls back the edit.
		var count, size int
		if err := q.QueryRow(ctx, `SELECT count(*), coalesce(sum(octet_length(connection::text)),0)
			FROM sheet_connections WHERE user_id = $1`, owner).Scan(&count, &size); err != nil {
			return err
		}
		if count > maxConnections || size > maxOwnerBytes {
			return apierr.New(http.StatusConflict, apierr.Conflict, "sheet_sync_limit")
		}
		return nil
	})
	return winner, err
}
