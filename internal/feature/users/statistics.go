package users

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Statistics is the account figures (ports.UserStatistics, ports.UserAccounts) and the admin reads and role changes
// on users (ports.UserAdmin). Each figure is a fixed number of aggregate queries; the caller holds the read-only
// transaction.
type Statistics struct {
	db *db.DB
}

// account is the condition on `users u` of a row that is an account: the placeholder that keeps the published
// content of a deleted account (a negative ISU) is none.
const account = `u.isu > 0`

func (s *Statistics) count(ctx context.Context, sql string, args ...any) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx, sql, args...).Scan(&n)
	return n, err
}

func (s *Statistics) ids(ctx context.Context, sql string, args ...any) (map[uuid.UUID]struct{}, error) {
	rows, err := s.db.Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]struct{}, len(list))
	for _, id := range list {
		out[id] = struct{}{}
	}
	return out, nil
}

func idList(ids map[uuid.UUID]struct{}) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	return out
}

// Stats is the accounts and their privacy settings now.
func (s *Statistics) Stats(ctx context.Context) (ports.UserStats, error) {
	accounts, err := s.Accounts(ctx)
	if err != nil {
		return ports.UserStats{}, err
	}
	privacy, err := s.privacy(ctx)
	return ports.UserStats{Accounts: accounts, Privacy: privacy}, err
}

func (s *Statistics) Accounts(ctx context.Context) (int64, error) {
	return s.count(ctx, `SELECT COUNT(*) FROM users u WHERE `+account)
}

// CreatedSince is the accounts created at since or later.
func (s *Statistics) CreatedSince(ctx context.Context, since time.Time) (int64, error) {
	return s.count(ctx, `SELECT COUNT(*) FROM users u WHERE `+account+` AND u.created_at >= $1`, since.UTC())
}

// Growth is the accounts created before the period and per Europe/Moscow day of it (only days with one).
func (s *Statistics) Growth(ctx context.Context, period stats.Period) (ports.UserGrowth, error) {
	before, err := s.count(ctx, `SELECT COUNT(*) FROM users u WHERE `+account+` AND u.created_at < $1`, period.Start().UTC())
	if err != nil {
		return ports.UserGrowth{}, err
	}
	created, err := stats.QueryDays(ctx, s.db.Q(ctx), `
		SELECT CAST(u.created_at AT TIME ZONE @zone AS date) AS day, COUNT(*) AS count FROM users u
		WHERE `+account+` AND u.created_at >= @start AND u.created_at < @end
		GROUP BY 1`, period)
	return ports.UserGrowth{Before: before, Created: created}, err
}

// Registrations is the registration time of every account created in [from, until).
func (s *Statistics) Registrations(ctx context.Context, from, until time.Time) (map[uuid.UUID]time.Time, error) {
	rows, err := s.db.Q(ctx).Query(ctx,
		`SELECT u.id, u.created_at FROM users u WHERE `+account+` AND u.created_at >= $1 AND u.created_at < $2`,
		from.UTC(), until.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]time.Time{}
	for rows.Next() {
		var id uuid.UUID
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at.UTC()
	}
	return out, rows.Err()
}

// AccountIDs is the ids of the accounts of isus, for a feature whose rows name their user by ISU.
func (s *Statistics) AccountIDs(ctx context.Context, isus []int) (map[uuid.UUID]struct{}, error) {
	if len(isus) == 0 {
		return map[uuid.UUID]struct{}{}, nil
	}
	return s.ids(ctx, `SELECT u.id FROM users u WHERE `+account+` AND u.isu = ANY($1)`, isus)
}

// AccountsAmong is the accounts among ids: the placeholder that keeps a deleted account's content is no user of
// any feature.
func (s *Statistics) AccountsAmong(ctx context.Context, ids map[uuid.UUID]struct{}) (map[uuid.UUID]struct{}, error) {
	if len(ids) == 0 {
		return map[uuid.UUID]struct{}{}, nil
	}
	return s.ids(ctx, `SELECT u.id FROM users u WHERE `+account+` AND u.id = ANY($1)`, idList(ids))
}

// Groups is every account by the faculty and by the course of its current group (the highest course, then the group
// name), with how many of each are among selected, in one pass. GROUPING(c.course) tells a faculty row (1) from a
// course row (0), since both may hold nulls. Faculties go by accounts descending, then short name; courses by
// course; the row without a group is last in both.
func (s *Statistics) Groups(ctx context.Context, selected map[uuid.UUID]struct{}) (ports.AccountGroups, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `
		WITH current_group AS (
			SELECT DISTINCT ON (ug.user_id) ug.user_id, g.course, g.faculty_id
			FROM user_study_groups ug JOIN study_groups g ON g.id = ug.group_id
			ORDER BY ug.user_id, g.course DESC, g.name
		)
		SELECT f.short_name, f.name, c.course, GROUPING(c.course) AS faculty_row, COUNT(*) AS accounts,
			COUNT(*) FILTER (WHERE u.id = ANY($1)) AS selected
		FROM users u
		LEFT JOIN current_group c ON c.user_id = u.id
		LEFT JOIN faculties f ON f.id = c.faculty_id
		WHERE `+account+`
		GROUP BY GROUPING SETS ((f.id, f.short_name, f.name), (c.course))`, idList(selected))
	if err != nil {
		return ports.AccountGroups{}, err
	}
	defer rows.Close()
	out := ports.AccountGroups{Faculties: []ports.FacultyAccounts{}, Courses: []ports.CourseAccounts{}}
	for rows.Next() {
		var shortName, name *string
		var course *int
		var facultyRow int
		var accounts, inSelected int64
		if err := rows.Scan(&shortName, &name, &course, &facultyRow, &accounts, &inSelected); err != nil {
			return ports.AccountGroups{}, err
		}
		if facultyRow == 1 {
			out.Faculties = append(out.Faculties, ports.FacultyAccounts{ShortName: shortName, Name: name, Accounts: accounts, Selected: inSelected})
		} else {
			out.Courses = append(out.Courses, ports.CourseAccounts{Course: course, Accounts: accounts, Selected: inSelected})
		}
	}
	if err := rows.Err(); err != nil {
		return ports.AccountGroups{}, err
	}
	slices.SortStableFunc(out.Faculties, func(a, b ports.FacultyAccounts) int {
		if c := cmp.Compare(boolRank(a.ShortName == nil), boolRank(b.ShortName == nil)); c != 0 {
			return c
		}
		if c := cmp.Compare(b.Accounts, a.Accounts); c != 0 {
			return c
		}
		return compareNullableStrings(a.ShortName, b.ShortName)
	})
	slices.SortStableFunc(out.Courses, func(a, b ports.CourseAccounts) int {
		if c := cmp.Compare(boolRank(a.Course == nil), boolRank(b.Course == nil)); c != 0 {
			return c
		}
		if a.Course == nil {
			return 0
		}
		return cmp.Compare(*a.Course, *b.Course)
	})
	return out, nil
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// compareNullableStrings orders nil first, as Kotlin's compareBy does.
func compareNullableStrings(a, b *string) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return strings.Compare(*a, *b)
}

// privacy is the accounts per value of each privacy setting in one pass: each grouping set yields rows whose other
// two columns are null (the columns themselves are never null). Every map has every value.
func (s *Statistics) privacy(ctx context.Context) (ports.PrivacyCounts, error) {
	values := wire.SharingVisibility("").EnumValues()
	complete := func() map[wire.SharingVisibility]int64 {
		m := make(map[wire.SharingVisibility]int64, len(values))
		for _, v := range values {
			m[wire.SharingVisibility(v)] = 0
		}
		return m
	}
	out := ports.PrivacyCounts{Schedule: complete(), Sport: complete(), Friends: complete()}
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT s.schedule_visibility, s.sport_visibility, s.friends_visibility, COUNT(*)
		FROM users u JOIN user_settings s ON s.user_id = u.id
		WHERE `+account+`
		GROUP BY GROUPING SETS ((s.schedule_visibility), (s.sport_visibility), (s.friends_visibility))`)
	if err != nil {
		return ports.PrivacyCounts{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var schedule, sport, friends *string
		var n int64
		if err := rows.Scan(&schedule, &sport, &friends, &n); err != nil {
			return ports.PrivacyCounts{}, err
		}
		if schedule != nil {
			out.Schedule[wire.SharingVisibility(*schedule)] = n
		}
		if sport != nil {
			out.Sport[wire.SharingVisibility(*sport)] = n
		}
		if friends != nil {
			out.Friends[wire.SharingVisibility(*friends)] = n
		}
	}
	return out, rows.Err()
}

// UserAdmin.

func (s *Statistics) summaryRows(ctx context.Context, where string, arg any) ([]ports.UserSummaryRow, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT id, isu, name, picture_url, created_at FROM users WHERE `+where, arg)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.UserSummaryRow, error) {
		var r ports.UserSummaryRow
		err := row.Scan(&r.ID, &r.ISU, &r.Name, &r.PictureURL, &r.CreatedAt)
		r.CreatedAt = r.CreatedAt.UTC()
		return r, err
	})
}

// searchFilter is the WHERE clause of the admin user list (Kotlin AdminUserSearchRepository.FILTERS).
const searchFilter = `(CAST(@pattern AS text) IS NULL
		OR CAST(u.isu AS text) LIKE @prefix
		OR LOWER(u.name) LIKE @pattern ESCAPE '!'
		OR EXISTS (SELECT 1 FROM user_study_groups ug JOIN study_groups g ON g.id = ug.group_id
			WHERE ug.user_id = u.id AND LOWER(g.name) LIKE @pattern ESCAPE '!'))
	AND (CAST(@role AS text) IS NULL OR EXISTS (SELECT 1 FROM user_roles ro WHERE ro.user_id = u.id AND ro.role = @role))
	AND (CAST(@restricted AS boolean) IS NULL
		OR (@restricted AND u.id = ANY(@restrictedIDs))
		OR (NOT @restricted AND NOT (u.id = ANY(@restrictedIDs))))`

// Search is a page of the admin user list, newest first, and the number of all users that match.
func (s *Statistics) Search(ctx context.Context, search ports.UserSearch) ([]ports.UserSummaryRow, int64, error) {
	var role *string
	if search.Role != nil {
		r := string(*search.Role)
		role = &r
	}
	ids := search.RestrictedIDs
	if ids == nil {
		ids = []uuid.UUID{}
	}
	args := pgx.NamedArgs{"pattern": search.Pattern, "prefix": search.ISUPrefix, "role": role,
		"restricted": search.Restricted, "restrictedIDs": ids, "limit": search.Limit, "offset": search.Offset}
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT u.id, u.isu, u.name, u.picture_url, u.created_at FROM users u
		WHERE `+searchFilter+` ORDER BY u.created_at DESC, u.id LIMIT @limit OFFSET @offset`, args)
	if err != nil {
		return nil, 0, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.UserSummaryRow, error) {
		var r ports.UserSummaryRow
		err := row.Scan(&r.ID, &r.ISU, &r.Name, &r.PictureURL, &r.CreatedAt)
		r.CreatedAt = r.CreatedAt.UTC()
		return r, err
	})
	if err != nil {
		return nil, 0, err
	}
	total, err := s.count(ctx, `SELECT COUNT(*) FROM users u WHERE `+searchFilter, args)
	return list, total, err
}

func (s *Statistics) SummaryRows(ctx context.Context, ids []uuid.UUID) ([]ports.UserSummaryRow, error) {
	if len(ids) == 0 {
		return []ports.UserSummaryRow{}, nil
	}
	return s.summaryRows(ctx, `id = ANY($1)`, ids)
}

func (s *Statistics) SummaryRowsByISU(ctx context.Context, isus []int) ([]ports.UserSummaryRow, error) {
	if len(isus) == 0 {
		return []ports.UserSummaryRow{}, nil
	}
	return s.summaryRows(ctx, `isu = ANY($1)`, isus)
}

const groupRowsSQL = `
	SELECT ug.user_id, g.name, g.course, f.short_name
	FROM user_study_groups ug JOIN study_groups g ON g.id = ug.group_id JOIN faculties f ON f.id = g.faculty_id`

func scanGroupRow(row pgx.CollectableRow) (ports.UserGroupRow, error) {
	var r ports.UserGroupRow
	err := row.Scan(&r.UserID, &r.Name, &r.Course, &r.FacultyShortName)
	return r, err
}

func (s *Statistics) GroupRows(ctx context.Context, ids []uuid.UUID) ([]ports.UserGroupRow, error) {
	if len(ids) == 0 {
		return []ports.UserGroupRow{}, nil
	}
	rows, err := s.db.Q(ctx).Query(ctx, groupRowsSQL+` WHERE ug.user_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanGroupRow)
}

func (s *Statistics) AllGroupRows(ctx context.Context) ([]ports.UserGroupRow, error) {
	rows, err := s.db.Q(ctx).Query(ctx, groupRowsSQL)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanGroupRow)
}

// GraphRows is every user by ISU, placeholders included, as the friends graph shows them.
func (s *Statistics) GraphRows(ctx context.Context) ([]ports.GraphUserRow, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT id, isu, name, picture_url FROM users ORDER BY isu`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.GraphUserRow, error) {
		var r ports.GraphUserRow
		err := row.Scan(&r.ID, &r.ISU, &r.Name, &r.PictureURL)
		return r, err
	})
}

func (s *Statistics) IDByISU(ctx context.Context, isu int) (uuid.UUID, bool, error) {
	return (&store{db: s.db}).idByISU(ctx, isu)
}

func (s *Statistics) RoleIDsOf(ctx context.Context, userIDs []uuid.UUID) ([]ports.UserRoleID, error) {
	if len(userIDs) == 0 {
		return []ports.UserRoleID{}, nil
	}
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT user_id, role FROM user_roles WHERE user_id = ANY($1)`, userIDs)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.UserRoleID, error) {
		var r ports.UserRoleID
		var role string
		err := row.Scan(&r.UserID, &role)
		r.Role = wire.UserRole(role)
		return r, err
	})
}

// Grant gives the role unless the user has it; 1 when granted now, 0 when held already.
func (s *Statistics) Grant(ctx context.Context, userID uuid.UUID, role wire.UserRole, now time.Time) (int, error) {
	tag, err := s.db.Q(ctx).Exec(ctx,
		`INSERT INTO user_roles (user_id, role, granted_at) VALUES ($1, $2, $3) ON CONFLICT (user_id, role) DO NOTHING`,
		userID, string(role), now)
	return int(tag.RowsAffected()), err
}

func (s *Statistics) Revoke(ctx context.Context, userID uuid.UUID, role wire.UserRole) (int, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM user_roles WHERE user_id = $1 AND role = $2`, userID, string(role))
	return int(tag.RowsAffected()), err
}
