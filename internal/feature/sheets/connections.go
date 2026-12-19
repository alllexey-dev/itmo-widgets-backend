package sheets

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	maxConnections = 128
	maxOwnerBytes  = 1 << 20
)

type ownerLocker interface {
	LockByID(context.Context, uuid.UUID) (bool, error)
}

type syncVersion struct {
	generation uuid.UUID
	revision   int64
}

// Enabled checks only the owner's opt-in, not permission to read the data.
func (m *Module) Enabled(ctx context.Context, owner uuid.UUID) (bool, error) {
	var enabled bool
	err := m.s.st.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sheet_sync WHERE user_id = $1)`, owner).Scan(&enabled)
	return enabled, err
}

func syncConflict(reason string) error {
	return apierr.New(http.StatusConflict, apierr.Conflict, "sheet_sync_"+reason)
}

// One row is one snapshot. Leave the versioned payloads opaque on reads: an older
// server can return a future format without discarding fields it cannot interpret.
func (s *store) connections(ctx context.Context, owner uuid.UUID) (wire.SheetConnections, error) {
	out := wire.SheetConnections{Entries: []wire.SheetConnectionEntry{}}
	var generation uuid.UUID
	var data []byte
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT generation, revision, settings FROM sheet_sync WHERE user_id=$1`,
		owner).Scan(&generation, &out.Revision, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if len(data) > maxOwnerBytes {
		return out, syncConflict("limit")
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(data, &settings); err != nil {
		return out, syncConflict("format")
	}
	if len(settings) > maxConnections {
		return out, syncConflict("limit")
	}
	out.Enabled, out.Generation = true, &generation
	for key, raw := range settings {
		subject, period, ok := strings.Cut(key, ":")
		id, err := strconv.ParseInt(subject, 10, 64)
		if !ok || err != nil || id < 1 || subject != strconv.FormatInt(id, 10) || !connectionPeriod.MatchString(period) {
			return out, syncConflict("format")
		}
		out.Entries = append(out.Entries, wire.SheetConnectionEntry{SubjectID: id, PeriodKey: period, Connection: raw})
	}
	slices.SortFunc(out.Entries, func(a, b wire.SheetConnectionEntry) int {
		return cmp.Or(cmp.Compare(a.SubjectID, b.SubjectID), cmp.Compare(a.PeriodKey, b.PeriodKey))
	})
	return out, nil
}

// The user lock covers first opt-in, changes, revocation and account deletion.
// Check the resulting snapshot before commit; a size error rolls back the edit and revision.
func (s *service) editConnections(ctx context.Context, owner uuid.UUID, edit func(context.Context, syncVersion) error) (wire.SheetConnections, error) {
	var out wire.SheetConnections
	err := s.st.db.InTx(ctx, func(ctx context.Context) error {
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
		var current syncVersion
		err = s.st.db.Q(ctx).QueryRow(ctx, `SELECT generation, revision FROM sheet_sync WHERE user_id=$1`, owner).
			Scan(&current.generation, &current.revision)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := edit(ctx, current); err != nil {
			return err
		}
		out, err = s.st.connections(ctx, owner)
		return err
	})
	if err != nil {
		return wire.SheetConnections{}, err
	}
	return out, nil
}

func (s *service) setSync(ctx context.Context, owner uuid.UUID, req wire.SheetSyncRequest) (wire.SheetConnections, error) {
	return s.editConnections(ctx, owner, func(ctx context.Context, current syncVersion) error {
		if req.Generation != nil && *req.Generation != current.generation {
			return syncConflict("generation")
		}
		q := s.st.db.Q(ctx)
		if req.Enabled {
			if current.generation != uuid.Nil {
				return nil
			}
			_, err := q.Exec(ctx, `INSERT INTO sheet_sync (user_id) VALUES ($1)`, owner)
			return err
		}
		if req.Generation == nil || current.generation == uuid.Nil {
			return syncConflict("generation")
		}
		if s.revoker != nil {
			if err := s.revoker.RevokeSheetWatch(ctx, owner); err != nil {
				return err
			}
		}
		_, err := q.Exec(ctx, `DELETE FROM sheet_sync WHERE user_id=$1`, owner)
		return err
	})
}

// PUT replaces just one key and DELETE removes it. No client clocks, retries
// or merge rules: only the current snapshot's exact precondition can advance it.
func (s *service) editEntry(ctx context.Context, owner uuid.UUID, expected syncVersion, edit wire.SheetConnectionEntry) (wire.SheetConnections, error) {
	return s.editConnections(ctx, owner, func(ctx context.Context, current syncVersion) error {
		if current.generation == uuid.Nil || expected != current {
			return syncConflict("revision")
		}
		if current.revision == math.MaxInt64 {
			return syncConflict("limit")
		}
		q := s.st.db.Q(ctx)
		key := strconv.FormatInt(edit.SubjectID, 10) + ":" + edit.PeriodKey
		var supported bool
		err := q.QueryRow(ctx, `SELECT NOT EXISTS (
			SELECT 1 FROM sheet_sync, jsonb_each(settings) e
			WHERE user_id=$1 AND (e.value->'format')::text IS DISTINCT FROM '2'
		)`, owner).Scan(&supported)
		if err != nil {
			return err
		}
		if !supported {
			return syncConflict("format")
		}
		if edit.Connection == nil {
			_, err = q.Exec(ctx, `UPDATE sheet_sync SET settings=settings-$2::text, revision=revision+1
				WHERE user_id=$1`, owner, key)
		} else {
			_, err = q.Exec(ctx, `UPDATE sheet_sync SET settings=jsonb_set(settings,ARRAY[$2::text],$3::jsonb),
				revision=revision+1 WHERE user_id=$1`, owner, key, edit.Connection)
		}
		return err
	})
}
