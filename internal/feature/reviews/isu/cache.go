package isu

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

const (
	// TeachersTTL is how long the teachers of a flow stay fresh.
	TeachersTTL = 30 * 24 * time.Hour
	// MembersTTL is how long the members of a flow stay fresh.
	MembersTTL = 24 * time.Hour
)

// Cache is the ISU flow lists by flow number (`isu_flows`, `isu_flow_teachers`, `isu_flow_members`). Member names
// expire with their numbers. Every write commits on its own; the ISU requests themselves run outside transactions.
type Cache struct {
	db *db.DB
}

// NewCache is the cache over d.
func NewCache(d *db.DB) *Cache { return &Cache{db: d} }

// checkedAt are the check times of the flow's lists; ok is false when the flow is not cached.
func (c *Cache) checkedAt(ctx context.Context, flowID int64) (teachers, members *time.Time, ok bool, err error) {
	err = c.db.Q(ctx).QueryRow(ctx,
		`SELECT teachers_checked_at, members_checked_at FROM isu_flows WHERE potok_id = $1`, flowID).Scan(&teachers, &members)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, false, nil
	}
	return teachers, members, err == nil, err
}

// Teachers are the cached teachers of the flow; nil when they are unknown or older than TeachersTTL. Own read tx.
func (c *Cache) Teachers(ctx context.Context, flowID int64, now time.Time) ([]int, error) {
	var out []int
	err := c.db.InNewReadTx(ctx, func(ctx context.Context) error {
		checked, _, ok, err := c.checkedAt(ctx, flowID)
		if err != nil || !ok || checked == nil || checked.Before(now.Add(-TeachersTTL)) {
			return err
		}
		out, err = c.ints(ctx, `SELECT teacher_isu FROM isu_flow_teachers WHERE potok_id = $1 ORDER BY teacher_isu`, flowID)
		return err
	})
	return out, err
}

// SaveTeachers replaces the teachers of the flow, checked at now. Own tx.
func (c *Cache) SaveTeachers(ctx context.Context, flowID int64, isus []int, now time.Time) error {
	return c.db.InNewTx(ctx, func(ctx context.Context) error {
		q := c.db.Q(ctx)
		if err := c.ensureFlow(ctx, flowID); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `DELETE FROM isu_flow_teachers WHERE potok_id = $1`, flowID); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `INSERT INTO isu_flow_teachers (potok_id, teacher_isu)
			SELECT $1, unnest($2::integer[]) ON CONFLICT DO NOTHING`, flowID, int32s(isus)); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `UPDATE isu_flows SET teachers_checked_at = $2 WHERE potok_id = $1`, flowID, now)
		return err
	})
}

// IsMember tells whether isu is a cached member of the flow; nil when the members are unknown or older than
// MembersTTL. Own read tx.
func (c *Cache) IsMember(ctx context.Context, flowID int64, isu int, now time.Time) (*bool, error) {
	var out *bool
	err := c.db.InNewReadTx(ctx, func(ctx context.Context) error {
		_, checked, ok, err := c.checkedAt(ctx, flowID)
		if err != nil || !ok || checked == nil || checked.Before(now.Add(-MembersTTL)) {
			return err
		}
		member, err := c.memberExists(ctx, flowID, isu)
		out = &member
		return err
	})
	return out, err
}

// Members are the cached members of the flow; nil when they are unknown or older than MembersTTL. Own read tx.
func (c *Cache) Members(ctx context.Context, flowID int64, now time.Time) ([]int, error) {
	var out []int
	err := c.db.InNewReadTx(ctx, func(ctx context.Context) error {
		_, checked, ok, err := c.checkedAt(ctx, flowID)
		if err != nil || !ok || checked == nil || checked.Before(now.Add(-MembersTTL)) {
			return err
		}
		out, err = c.ints(ctx, `SELECT isu FROM isu_flow_members WHERE potok_id = $1 ORDER BY isu`, flowID)
		return err
	})
	return out, err
}

// SaveMembers replaces the members of the flow, checked at now. Own tx.
func (c *Cache) SaveMembers(ctx context.Context, flowID int64, members []ports.FlowMember, now time.Time) error {
	isus := make([]int32, len(members))
	names, keys := make([]string, len(members)), make([]string, len(members))
	for i, m := range members {
		isus[i], names[i], keys[i] = int32(m.ISU), m.Name, ports.FlowNameKey(m.Name)
	}
	return c.db.InNewTx(ctx, func(ctx context.Context) error {
		q := c.db.Q(ctx)
		if err := c.ensureFlow(ctx, flowID); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `DELETE FROM isu_flow_members WHERE potok_id = $1`, flowID); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `INSERT INTO isu_flow_members (potok_id, isu, full_name, name_key)
			SELECT $1, isu, NULLIF(name, ''), NULLIF(key, '') FROM unnest($2::integer[], $3::text[], $4::text[])
				AS list(isu, name, key) ON CONFLICT DO NOTHING`, flowID, isus, names, keys); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `UPDATE isu_flows SET members_checked_at = $2 WHERE potok_id = $1`, flowID, now)
		return err
	})
}

// Purge drops member lists older than MembersTTL, then flows that keep neither fresh teachers nor members (their
// teacher rows cascade). Own tx.
func (c *Cache) Purge(ctx context.Context, now time.Time) error {
	membersCutoff := now.Add(-MembersTTL)
	return c.db.InNewTx(ctx, func(ctx context.Context) error {
		q := c.db.Q(ctx)
		if _, err := q.Exec(ctx, `DELETE FROM isu_flow_members m USING isu_flows p
			WHERE p.potok_id = m.potok_id AND p.members_checked_at < $1`, membersCutoff); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE isu_flows SET members_checked_at = NULL WHERE members_checked_at < $1`,
			membersCutoff); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `DELETE FROM isu_flows p
			WHERE (p.teachers_checked_at IS NULL OR p.teachers_checked_at < $1)
			  AND NOT EXISTS (SELECT 1 FROM isu_flow_members m WHERE m.potok_id = p.potok_id)`, now.Add(-TeachersTTL))
		return err
	})
}

// MembersCheckedAt is when the members of the flow were read; nil when never. Joins the caller's tx.
func (c *Cache) MembersCheckedAt(ctx context.Context, flowID int64) (*time.Time, error) {
	_, members, _, err := c.checkedAt(ctx, flowID)
	return members, err
}

// memberExists joins the caller's tx.
func (c *Cache) memberExists(ctx context.Context, flowID int64, isu int) (bool, error) {
	var exists bool
	err := c.db.Q(ctx).QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM isu_flow_members WHERE potok_id = $1 AND isu = $2)`, flowID, isu).Scan(&exists)
	return exists, err
}

// IsFlowTeacher tells whether some cached flow lists the teacher. Joins the caller's tx.
func (c *Cache) IsFlowTeacher(ctx context.Context, teacherISU int) (bool, error) {
	var exists bool
	err := c.db.Q(ctx).QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM isu_flow_teachers WHERE teacher_isu = $1)`, teacherISU).Scan(&exists)
	return exists, err
}

func (c *Cache) ensureFlow(ctx context.Context, flowID int64) error {
	_, err := c.db.Q(ctx).Exec(ctx, `INSERT INTO isu_flows (potok_id) VALUES ($1) ON CONFLICT DO NOTHING`, flowID)
	return err
}

func (c *Cache) ints(ctx context.Context, sql string, args ...any) ([]int, error) {
	rows, err := c.db.Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	values, err := pgx.CollectRows(rows, pgx.RowTo[int32])
	if err != nil {
		return nil, err
	}
	out := make([]int, len(values))
	for i, v := range values {
		out[i] = int(v)
	}
	return out, nil
}

func int32s(values []int) []int32 {
	out := make([]int32, len(values))
	for i, v := range values {
		out[i] = int32(v)
	}
	return out
}

// staleFlows picks the lists to request together, including ones ISU has never been asked about.
func (c *Cache) staleFlows(ctx context.Context, flowIDs []int64, now time.Time) ([]int64, error) {
	rows, err := c.db.Q(ctx).Query(ctx, `SELECT id FROM unnest($1::bigint[]) AS requested(id)
		LEFT JOIN isu_flows f ON f.potok_id = id
		WHERE f.members_checked_at IS NULL OR f.members_checked_at < $2 ORDER BY id`, flowIDs, now.Add(-MembersTTL))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// matchMembers proves freshness and the viewer's membership in the same statement that reads the roster.
// An uploaded schedule, or a stale list that can still grant read access, does not authorise matching.
func (c *Cache) matchMembers(ctx context.Context, isu int, flowIDs []int64, now time.Time) (map[int64][]ports.FlowMember, error) {
	rows, err := c.db.Q(ctx).Query(ctx, `SELECT m.potok_id, m.isu, COALESCE(m.full_name,''), COALESCE(m.name_key,'')
		FROM isu_flow_members m JOIN isu_flows f ON f.potok_id = m.potok_id
		WHERE m.potok_id = ANY($1) AND f.members_checked_at >= $2
		AND EXISTS (SELECT 1 FROM isu_flow_members a WHERE a.potok_id = m.potok_id AND a.isu = $3)
		ORDER BY m.potok_id,m.isu`, flowIDs, now.Add(-MembersTTL), isu)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64][]ports.FlowMember)
	for rows.Next() {
		var id int64
		var m ports.FlowMember
		if err := rows.Scan(&id, &m.ISU, &m.Name, &m.NameKey); err != nil {
			return nil, err
		}
		out[id] = append(out[id], m)
	}
	return out, rows.Err()
}
