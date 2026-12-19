package clients

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// store is the SQL of client_installs and stats_clients_daily. Every method runs in the transaction of ctx or, without
// one, as its own statement.
type store struct {
	db *db.DB
}

// appKinds are the kinds that are app installs, as SQL parameters.
var appKinds = []string{string(client.ClientKindAndroid), string(client.ClientKindIos)}

// upsert creates or updates the instance with what its header said at seenAt. An instance id another user already
// holds stays theirs: the write is skipped, so a client cannot move someone else's row. Returns the rows written.
func (s *store) upsert(ctx context.Context, userID uuid.UUID, kind client.ClientKind, instanceID uuid.UUID, h client.ClientHeader, seenAt time.Time) (int64, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `
		INSERT INTO client_installs (id, user_id, kind, instance_id, version, build, channel, source, commit_sha, base,
			os, browser, custom, first_seen_at, last_seen_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $14)
		ON CONFLICT (kind, instance_id) DO UPDATE SET version = EXCLUDED.version, build = EXCLUDED.build,
			channel = EXCLUDED.channel, source = EXCLUDED.source, commit_sha = EXCLUDED.commit_sha, base = EXCLUDED.base,
			os = EXCLUDED.os, browser = EXCLUDED.browser, custom = EXCLUDED.custom, last_seen_at = EXCLUDED.last_seen_at
		WHERE client_installs.user_id = EXCLUDED.user_id`,
		uuid.New(), userID, string(kind), instanceID, h.Version, h.Build, h.Channel, h.Source, h.Commit, h.Base, h.OS,
		h.Browser, h.Custom(), seenAt)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

const installColumns = `id, user_id, kind, instance_id, version, build, channel, source, commit_sha, base, os, browser,
	custom, first_seen_at, last_seen_at, itmo_sid, push_signed_out_at`

func scanInstall(row pgx.CollectableRow) (ports.ClientInstall, error) {
	var c ports.ClientInstall
	var kind string
	err := row.Scan(&c.ID, &c.UserID, &kind, &c.InstanceID, &c.Version, &c.Build, &c.Channel, &c.Source, &c.Commit,
		&c.Base, &c.OS, &c.Browser, &c.Custom, &c.FirstSeenAt, &c.LastSeenAt, &c.ItmoSid, &c.PushSignedOutAt)
	c.Kind = client.ClientKind(kind)
	c.FirstSeenAt, c.LastSeenAt = c.FirstSeenAt.UTC(), c.LastSeenAt.UTC()
	if c.PushSignedOutAt != nil {
		at := c.PushSignedOutAt.UTC()
		c.PushSignedOutAt = &at
	}
	return c, err
}

// byUser is every instance of the user, most recently seen first.
func (s *store) byUser(ctx context.Context, userID uuid.UUID) ([]ports.ClientInstall, error) {
	rows, err := s.db.Q(ctx).Query(ctx,
		`SELECT `+installColumns+` FROM client_installs WHERE user_id = $1 ORDER BY last_seen_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanInstall)
}

// all is every instance, for tests.
func (s *store) all(ctx context.Context) ([]ports.ClientInstall, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+installColumns+` FROM client_installs`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanInstall)
}

// recordItmoSession stores the ITMO.ID session of the user's own app install; a foreign instance is left alone.
func (s *store) recordItmoSession(ctx context.Context, userID uuid.UUID, kind client.ClientKind, instanceID uuid.UUID, sid string) (int64, error) {
	tag, err := s.db.Q(ctx).Exec(ctx,
		`UPDATE client_installs SET itmo_sid = $4 WHERE user_id = $1 AND kind = $2 AND instance_id = $3`,
		userID, string(kind), instanceID, sid)
	return tag.RowsAffected(), err
}

func (s *store) hasInstallSession(ctx context.Context, sid string) (bool, error) {
	var exists bool
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM client_installs
		WHERE itmo_sid = $1 AND kind = ANY($2))`, sid, appKinds).Scan(&exists)
	return exists, err
}

// markPushSignedOut marks the user's own app install signed out of pushes at at; 0 for an unknown or foreign one.
func (s *store) markPushSignedOut(ctx context.Context, userID, instanceID uuid.UUID, at time.Time) (int64, error) {
	tag, err := s.db.Q(ctx).Exec(ctx,
		`UPDATE client_installs SET push_signed_out_at = $3 WHERE user_id = $1 AND instance_id = $2 AND kind = ANY($4)`,
		userID, instanceID, at, appKinds)
	return tag.RowsAffected(), err
}

// clearPushSignedOut clears the mark of markPushSignedOut; returns the rows cleared.
func (s *store) clearPushSignedOut(ctx context.Context, userID, instanceID uuid.UUID) (int64, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE client_installs SET push_signed_out_at = NULL
		WHERE user_id = $1 AND instance_id = $2 AND kind = ANY($3) AND push_signed_out_at IS NOT NULL`,
		userID, instanceID, appKinds)
	return tag.RowsAffected(), err
}

func (s *store) lastSeen(ctx context.Context, userID uuid.UUID) (time.Time, bool, error) {
	var at *time.Time
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT MAX(last_seen_at) FROM client_installs WHERE user_id = $1`, userID).Scan(&at); err != nil {
		return time.Time{}, false, err
	}
	if at == nil {
		return time.Time{}, false, nil
	}
	return at.UTC(), true, nil
}

func (s *store) lastSeenByUser(ctx context.Context) (map[uuid.UUID]time.Time, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT user_id, MAX(last_seen_at) FROM client_installs GROUP BY user_id`)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]time.Time{}
	var id uuid.UUID
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&id, &at}, func() error {
		out[id] = at.UTC()
		return nil
	})
	return out, err
}

func (s *store) countActiveByKind(ctx context.Context, day, week, month time.Time) ([]ports.ClientKindCount, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT kind,
			COUNT(*) FILTER (WHERE last_seen_at >= $1) AS active1d,
			COUNT(*) FILTER (WHERE last_seen_at >= $2) AS active7d,
			COUNT(*) AS active30d
		FROM client_installs WHERE last_seen_at >= $3 GROUP BY kind`, day, week, month)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.ClientKindCount, error) {
		var c ports.ClientKindCount
		return c, row.Scan(&c.Kind, &c.Active1d, &c.Active7d, &c.Active30d)
	})
}

func (s *store) countActiveByBuildGroup(ctx context.Context, week, month time.Time) ([]ports.ClientBuildGroupCount, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT kind, custom, CASE WHEN custom THEN COALESCE(base, version) ELSE version END AS version, channel, source,
			COUNT(*) FILTER (WHERE last_seen_at >= $1) AS active7d, COUNT(*) AS active30d
		FROM client_installs WHERE last_seen_at >= $2
		GROUP BY 1, 2, 3, 4, 5`, week, month)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.ClientBuildGroupCount, error) {
		var c ports.ClientBuildGroupCount
		return c, row.Scan(&c.Kind, &c.Custom, &c.Version, &c.Channel, &c.Source, &c.Active7d, &c.Active30d)
	})
}

func (s *store) countActiveByPlatform(ctx context.Context, month time.Time) ([]ports.ClientPlatformCount, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT kind, COALESCE(browser, os) AS name, COUNT(*) AS active30d
		FROM client_installs WHERE last_seen_at >= $1
		GROUP BY 1, 2`, month)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.ClientPlatformCount, error) {
		var c ports.ClientPlatformCount
		return c, row.Scan(&c.Kind, &c.Name, &c.Active30d)
	})
}

// writeDaily writes the totals per build group as of the three instants under day; a second run on the same day
// replaces them.
func (s *store) writeDaily(ctx context.Context, day jsonx.LocalDate, dayAgo, weekAgo, monthAgo time.Time) (int64, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `
		INSERT INTO stats_clients_daily (day, kind, custom, version, channel, source, active_1d, active_7d, active_30d)
		SELECT CAST($1 AS date), kind, custom, CASE WHEN custom THEN COALESCE(base, version) ELSE version END,
			COALESCE(channel, ''), COALESCE(source, ''),
			COUNT(*) FILTER (WHERE last_seen_at >= $2), COUNT(*) FILTER (WHERE last_seen_at >= $3), COUNT(*)
		FROM client_installs WHERE last_seen_at >= $4
		GROUP BY 1, 2, 3, 4, 5, 6
		ON CONFLICT (day, kind, custom, version, channel, source) DO UPDATE SET active_1d = EXCLUDED.active_1d,
			active_7d = EXCLUDED.active_7d, active_30d = EXCLUDED.active_30d`,
		day.String(), dayAgo, weekAgo, monthAgo)
	return tag.RowsAffected(), err
}

// daily are the totals since from, per kind, official or custom and group version (channels and sources summed).
func (s *store) daily(ctx context.Context, from jsonx.LocalDate) ([]ports.ClientDayCount, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT to_char(day, 'YYYY-MM-DD'), kind, custom, version, SUM(active_1d), SUM(active_7d), SUM(active_30d)
		FROM stats_clients_daily WHERE day >= CAST($1 AS date)
		GROUP BY day, 2, 3, 4 ORDER BY day, 2, 3, 4`, from.String())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.ClientDayCount, error) {
		var c ports.ClientDayCount
		var day string
		if err := row.Scan(&day, &c.Kind, &c.Custom, &c.Version, &c.Active1d, &c.Active7d, &c.Active30d); err != nil {
			return c, err
		}
		d, err := jsonx.ParseLocalDate(day)
		c.Day = d
		return c, err
	})
}

func (s *store) deleteSeenBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM client_installs WHERE last_seen_at < $1`, cutoff)
	return tag.RowsAffected(), err
}
