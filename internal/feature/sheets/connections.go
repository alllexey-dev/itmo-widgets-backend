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

// Lock the owner, registry and one claimed agent in that order. Only GET may create
// an empty generation. A stale write can never create one after a disconnect.
// Check the resulting snapshot before commit; a size error rolls back the edit and revision.
func (s *service) withConnections(ctx context.Context, owner uuid.UUID, edit func(context.Context, syncVersion) error) (wire.SheetConnections, error) {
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
		var connected bool
		if s.agents != nil {
			connected, err = s.agents.LockSheetAgent(ctx, owner)
			if err != nil {
				return err
			}
		}
		if !connected {
			if edit != nil {
				return syncConflict("revision")
			}
			out.Entries = []wire.SheetConnectionEntry{}
			return nil
		}
		q := s.st.db.Q(ctx)
		if edit == nil {
			if _, err := q.Exec(ctx, `INSERT INTO sheet_sync(user_id) VALUES ($1) ON CONFLICT DO NOTHING`, owner); err != nil {
				return err
			}
		} else {
			var current syncVersion
			err = q.QueryRow(ctx, `SELECT generation, revision FROM sheet_sync WHERE user_id=$1 FOR UPDATE`, owner).
				Scan(&current.generation, &current.revision)
			if errors.Is(err, pgx.ErrNoRows) {
				return syncConflict("revision")
			}
			if err != nil {
				return err
			}
			if err := edit(ctx, current); err != nil {
				return err
			}
		}
		out, err = s.st.connections(ctx, owner)
		return err
	})
	if err != nil {
		return wire.SheetConnections{}, err
	}
	return out, nil
}

// PUT replaces just one key and DELETE removes it. No client clocks, retries
// or merge rules: only the current snapshot's exact precondition can advance it.
func (s *service) editEntry(ctx context.Context, owner uuid.UUID, expected syncVersion, edit wire.SheetConnectionEntry) (wire.SheetConnections, error) {
	return s.withConnections(ctx, owner, func(ctx context.Context, current syncVersion) error {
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
