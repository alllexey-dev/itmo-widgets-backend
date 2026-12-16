package adminstats

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/admin/page"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// auditFilter is the filters of the audit page (Kotlin AdminAuditFilter); each is optional and they combine by AND.
// from and to are Moscow days, both inclusive.
type auditFilter struct {
	actorISU   *int
	action     *wire.AdminAuditAction
	targetType *string
	target     *string
	from, to   *jsonx.LocalDate
}

const (
	userTarget    = "user:"
	teacherTarget = "teacher:"
)

// audit is the admin-only audit page, newest first. The entries, their actors and the users they name are read in
// one read-only transaction with a fixed number of queries; teachers are named after it, because TeacherNames may
// call My ITMO.
func (s *service) audit(ctx context.Context, adminID uuid.UUID, filter auditFilter, pageNumber, size int) (wire.AdminPage[wire.AdminAuditEntry], error) {
	var result wire.AdminPage[wire.AdminAuditEntry]
	err := s.readTx(ctx, func(ctx context.Context) (err error) {
		result, err = s.auditEntries(ctx, adminID, filter, pageNumber, size)
		return err
	})
	if err != nil {
		return result, err
	}
	var teacherISUs []int
	for _, entry := range result.Items {
		if isu, ok := isuIn(entry.Target, teacherTarget); ok {
			teacherISUs = append(teacherISUs, isu)
		}
	}
	if len(teacherISUs) == 0 {
		return result, nil
	}
	teachers, err := s.deps.TeacherNames.Of(ctx, teacherISUs)
	if err != nil {
		return result, err
	}
	for i, entry := range result.Items {
		if isu, ok := isuIn(entry.Target, teacherTarget); ok {
			result.Items[i].TargetName = nil
			if name, named := teachers[isu]; named {
				result.Items[i].TargetName = &name
			}
		}
	}
	return result, nil
}

func (s *service) auditEntries(ctx context.Context, adminID uuid.UUID, filter auditFilter, pageNumber, size int) (wire.AdminPage[wire.AdminAuditEntry], error) {
	if err := s.deps.Roles.RequireAdmin(ctx, adminID); err != nil {
		return wire.AdminPage[wire.AdminAuditEntry]{}, err
	}
	if filter.from != nil && filter.to != nil && filter.from.After(*filter.to) {
		return wire.AdminPage[wire.AdminAuditEntry]{}, apierr.InvalidRequestDataf("from is after to")
	}
	request, err := page.Of(pageNumber, size)
	if err != nil {
		return wire.AdminPage[wire.AdminAuditEntry]{}, err
	}
	q := auditQuery{filter: filter}
	if filter.actorISU != nil {
		actorID, found, err := s.deps.UserAdmin.IDByISU(ctx, *filter.actorISU)
		if err != nil {
			return wire.AdminPage[wire.AdminAuditEntry]{}, err
		}
		if !found {
			// Nobody has this ISU, so nobody acted under it.
			return page.Result[wire.AdminAuditEntry](request, nil, 0), nil
		}
		q.actorID = &actorID
	}
	total, rows, err := s.audits.page(ctx, q, request)
	if err != nil {
		return wire.AdminPage[wire.AdminAuditEntry]{}, err
	}

	actorIDs := make([]uuid.UUID, 0, len(rows))
	seenActors := map[uuid.UUID]bool{}
	userISUs := []int{}
	seenUsers := map[int]bool{}
	for _, row := range rows {
		if !seenActors[row.actorID] {
			seenActors[row.actorID] = true
			actorIDs = append(actorIDs, row.actorID)
		}
		if isu, ok := isuIn(row.target, userTarget); ok && !seenUsers[isu] {
			seenUsers[isu] = true
			userISUs = append(userISUs, isu)
		}
	}
	var actorRows []ports.UserSummaryRow
	if len(actorIDs) > 0 {
		if actorRows, err = s.deps.UserAdmin.SummaryRows(ctx, actorIDs); err != nil {
			return wire.AdminPage[wire.AdminAuditEntry]{}, err
		}
	}
	type actor struct {
		isu  int
		name string
	}
	actors := make(map[uuid.UUID]actor, len(actorRows))
	for _, a := range actorRows {
		name := ""
		if a.Name != nil {
			name = *a.Name
		}
		actors[a.ID] = actor{a.ISU, name}
	}
	// The stored names of the users the page names, in one query; a user without a name or an account is absent.
	userNames := map[int]string{}
	if len(userISUs) > 0 {
		named, err := s.deps.UserAdmin.SummaryRowsByISU(ctx, userISUs)
		if err != nil {
			return wire.AdminPage[wire.AdminAuditEntry]{}, err
		}
		for _, u := range named {
			if u.Name != nil {
				userNames[u.ISU] = *u.Name
			}
		}
	}

	items := make([]wire.AdminAuditEntry, 0, len(rows))
	for _, row := range rows {
		a, ok := actors[row.actorID]
		if !ok {
			return wire.AdminPage[wire.AdminAuditEntry]{}, fmt.Errorf("adminstats: the actor %s of audit entry %s has no user row", row.actorID, row.id)
		}
		entry := wire.AdminAuditEntry{
			ID: row.id, Action: row.action, Target: row.target, Details: row.details,
			CreatedAt: jsonx.NewInstant(row.createdAt), ActorISU: a.isu, ActorName: a.name,
		}
		if isu, ok := isuIn(row.target, userTarget); ok {
			if name, named := userNames[isu]; named {
				entry.TargetName = &name
			}
		}
		items = append(items, entry)
	}
	return page.Result(request, items, total), nil
}

// isuIn is the ISU of a `user:<isu>` or `teacher:<isu>` target with that prefix (Kotlin toIntOrNull: an optional
// sign, 32 bits).
func isuIn(target, prefix string) (int, bool) {
	rest, ok := strings.CutPrefix(target, prefix)
	if !ok {
		return 0, false
	}
	isu, err := strconv.ParseInt(rest, 10, 32)
	if err != nil {
		return 0, false
	}
	return int(isu), true
}

type auditQuery struct {
	filter  auditFilter
	actorID *uuid.UUID
}

type auditRow struct {
	id        uuid.UUID
	actorID   uuid.UUID
	action    string
	target    string
	details   *string
	createdAt time.Time
}

// auditFilters is the WHERE of both queries. The target type is the part of the target before its first colon, the
// whole target without one, compared literally. The bounds are typed because PostgreSQL cannot type a null.
const auditFilters = `
	WHERE ($1::uuid IS NULL OR actor_id = $1)
	  AND ($2::text IS NULL OR action = $2)
	  AND ($3::text IS NULL OR split_part(target, ':', 1) = $3)
	  AND ($4::text IS NULL OR target = $4)
	  AND ($5::timestamptz IS NULL OR created_at >= $5)
	  AND ($6::timestamptz IS NULL OR created_at < $6)`

// auditStore reads the audit table, admin's own.
type auditStore interface {
	page(ctx context.Context, q auditQuery, request page.Request) (int64, []auditRow, error)
}

type pgAuditStore struct{ db *db.DB }

// page counts the filtered entries and reads one page of them, newest first; the id breaks ties so pages never
// overlap.
func (s pgAuditStore) page(ctx context.Context, q auditQuery, request page.Request) (int64, []auditRow, error) {
	var action *string
	if q.filter.action != nil {
		a := string(*q.filter.action)
		action = &a
	}
	var from, until *time.Time
	if q.filter.from != nil {
		t := q.filter.from.In(stats.Zone)
		from = &t
	}
	if q.filter.to != nil {
		t := q.filter.to.AddDays(1).In(stats.Zone)
		until = &t
	}
	args := []any{q.actorID, action, q.filter.targetType, q.filter.target, from, until}

	conn := s.db.Q(ctx)
	var total int64
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM admin_audit`+auditFilters, args...).Scan(&total); err != nil {
		return 0, nil, fmt.Errorf("adminstats: count audit entries: %w", err)
	}
	rows, err := conn.Query(ctx, `SELECT id, actor_id, action, target, details, created_at FROM admin_audit`+auditFilters+`
		ORDER BY created_at DESC, id DESC LIMIT $7 OFFSET $8`, append(args, request.Limit(), request.Offset())...)
	if err != nil {
		return 0, nil, fmt.Errorf("adminstats: read audit entries: %w", err)
	}
	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (auditRow, error) {
		var r auditRow
		err := row.Scan(&r.id, &r.actorID, &r.action, &r.target, &r.details, &r.createdAt)
		return r, err
	})
	if err != nil {
		return 0, nil, fmt.Errorf("adminstats: read audit entries: %w", err)
	}
	return total, entries, nil
}
