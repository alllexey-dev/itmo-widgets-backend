package users

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// store is the SQL of users, user_settings, user_roles and the study groups. Every method runs in the transaction of
// ctx or, without one, as its own statement.
type store struct {
	db *db.DB
}

// userColumns are a user with its settings. A user without a settings row (a registration that has not finished)
// reads the SQL defaults of the columns.
const userColumns = `u.id, u.isu, u.name, u.picture_url, u.family_name, u.given_name, u.gender, u.birthday, u.created_at,
	COALESCE(s.schedule_visibility, 'FRIENDS'), COALESCE(s.sport_visibility, 'FRIENDS'),
	COALESCE(s.friends_visibility, 'ALL'), s.birthday_visibility`

const userFrom = ` FROM users u LEFT JOIN user_settings s ON s.user_id = u.id`

func scanUser(row pgx.CollectableRow) (ports.User, error) {
	var u ports.User
	var schedule, sport, friends string
	var birthday *string
	err := row.Scan(&u.ID, &u.ISU, &u.Name, &u.PictureURL, &u.FamilyName, &u.GivenName, &u.Gender, &u.Birthday,
		&u.CreatedAt, &schedule, &sport, &friends, &birthday)
	u.CreatedAt = u.CreatedAt.UTC()
	u.Privacy = wire.UserPrivacySettings{
		ScheduleVisibility: wire.SharingVisibility(schedule),
		SportVisibility:    wire.SharingVisibility(sport),
		FriendsVisibility:  wire.SharingVisibility(friends),
	}
	if birthday != nil {
		v := wire.SharingVisibility(*birthday)
		u.Privacy.BirthdayVisibility = &v
	}
	u.Groups = []wire.GroupData{}
	return u, err
}

// users loads the users matching where with their settings and groups: two queries whatever the number of users.
func (s *store) users(ctx context.Context, where string, args ...any) ([]ports.User, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+userColumns+userFrom+` WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	found, err := pgx.CollectRows(rows, scanUser)
	if err != nil || len(found) == 0 {
		return found, err
	}
	ids := make([]uuid.UUID, len(found))
	for i, u := range found {
		ids[i] = u.ID
	}
	groups, err := s.groupsOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range found {
		if g := groups[found[i].ID]; g != nil {
			found[i].Groups = g
		}
	}
	return found, nil
}

func (s *store) user(ctx context.Context, where string, args ...any) (*ports.User, error) {
	found, err := s.users(ctx, where, args...)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

func (s *store) byID(ctx context.Context, id uuid.UUID) (*ports.User, error) {
	return s.user(ctx, `u.id = $1`, id)
}

func (s *store) byISU(ctx context.Context, isu int) (*ports.User, error) {
	return s.user(ctx, `u.isu = $1`, isu)
}

func (s *store) byISUs(ctx context.Context, isus []int) ([]ports.User, error) {
	if len(isus) == 0 {
		return []ports.User{}, nil
	}
	return s.users(ctx, `u.isu = ANY($1)`, isus)
}

// groupsOf are the stored groups of each user, highest course first and then by name: the ID token lists every group
// the student ever had, and the highest course is the best guess at the current one.
func (s *store) groupsOf(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]wire.GroupData, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT ug.user_id, g.name, g.course, f.short_name
		FROM user_study_groups ug JOIN study_groups g ON g.id = ug.group_id JOIN faculties f ON f.id = g.faculty_id
		WHERE ug.user_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID][]wire.GroupData{}
	for rows.Next() {
		var id uuid.UUID
		var g wire.GroupData
		if err := rows.Scan(&id, &g.Name, &g.Course, &g.FacultyShortName); err != nil {
			return nil, err
		}
		out[id] = append(out[id], g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, groups := range out {
		slices.SortStableFunc(groups, func(a, b wire.GroupData) int {
			if a.Course != b.Course {
				return b.Course - a.Course
			}
			return strings.Compare(a.Name, b.Name)
		})
	}
	return out, nil
}

func (s *store) scalarUUID(ctx context.Context, sql string, args ...any) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := s.db.Q(ctx).QueryRow(ctx, sql, args...).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	return id, err == nil, err
}

// isuOf is the ISU of id without loading the user.
func (s *store) isuOf(ctx context.Context, id uuid.UUID) (int, bool, error) {
	var isu int
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT isu FROM users WHERE id = $1`, id).Scan(&isu)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return isu, err == nil, err
}

func (s *store) idByISU(ctx context.Context, isu int) (uuid.UUID, bool, error) {
	return s.scalarUUID(ctx, `SELECT id FROM users WHERE isu = $1`, isu)
}

// registeredIDByISU is the ISU's user id when the user and its settings row both exist: the single read of a known
// caller.
func (s *store) registeredIDByISU(ctx context.Context, isu int) (uuid.UUID, bool, error) {
	return s.scalarUUID(ctx, `SELECT u.id FROM users u JOIN user_settings s ON s.user_id = u.id WHERE u.isu = $1`, isu)
}

// enrolledIDByISU is the user of isu once enrolled (V25); false for an unknown or not yet enrolled ISU.
func (s *store) enrolledIDByISU(ctx context.Context, isu int) (uuid.UUID, bool, error) {
	return s.scalarUUID(ctx, `
		SELECT u.id FROM users u JOIN user_settings s ON s.user_id = u.id
		WHERE u.isu = $1 AND u.enrolled_at IS NOT NULL`, isu)
}

// Row locks: only the owner row, never joined to its settings.

func (s *store) lockByID(ctx context.Context, id uuid.UUID) (bool, error) {
	_, ok, err := s.scalarUUID(ctx, `SELECT id FROM users WHERE id = $1 FOR UPDATE`, id)
	return ok, err
}

func (s *store) lockByISU(ctx context.Context, isu int) (uuid.UUID, bool, error) {
	return s.scalarUUID(ctx, `SELECT id FROM users WHERE isu = $1 FOR UPDATE`, isu)
}

// insertIgnore creates the user of isu unless one exists; returns the rows inserted.
func (s *store) insertIgnore(ctx context.Context, id uuid.UUID, isu int, now time.Time) (int64, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO users (id, isu, created_at) VALUES ($1, $2, $3) ON CONFLICT (isu) DO NOTHING`,
		id, isu, now)
	return tag.RowsAffected(), err
}

// insertSettingsIgnore never overwrites a choice, including an unchosen (NULL) audience.
func (s *store) insertSettingsIgnore(ctx context.Context, id uuid.UUID, newAccount bool) (int64, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO user_settings (user_id, birthday_visibility)
		VALUES ($1, CASE WHEN $2 THEN 'FRIENDS' END) ON CONFLICT (user_id) DO NOTHING`, id, newAccount)
	return tag.RowsAffected(), err
}

// enroll sets enrolled_at once; a consentVersion replaces the stored one, nil keeps it.
func (s *store) enroll(ctx context.Context, id uuid.UUID, consentVersion *int, now time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE users SET enrolled_at = COALESCE(enrolled_at, $2),
			consent_version = COALESCE(CAST($3 AS integer), consent_version)
		WHERE id = $1`, id, now, consentVersion)
	return err
}

// updatePrivacy writes the three audiences; a nil birthday keeps the stored one.
func (s *store) updatePrivacy(ctx context.Context, id uuid.UUID, u wire.UserPrivacyUpdate) error {
	var birthday *string
	if u.BirthdayVisibility != nil {
		v := string(*u.BirthdayVisibility)
		birthday = &v
	}
	_, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE user_settings SET schedule_visibility = $2, sport_visibility = $3, friends_visibility = $4,
			birthday_visibility = COALESCE(CAST($5 AS varchar), birthday_visibility)
		WHERE user_id = $1`,
		id, string(u.ScheduleVisibility), string(u.SportVisibility), string(u.FriendsVisibility), birthday)
	return err
}

// profileData is what an ID token sets on the user.
type profileData struct {
	PictureURL *string
	Name       *string
	FamilyName *string
	GivenName  *string
	Email      *string
	Gender     *string
	Birthday   *string
}

func (s *store) updateProfile(ctx context.Context, id uuid.UUID, p profileData) error {
	_, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE users SET picture_url = $2, name = $3, family_name = $4, given_name = $5, email = $6, gender = $7,
			birthday = $8
		WHERE id = $1`, id, p.PictureURL, p.Name, p.FamilyName, p.GivenName, p.Email, p.Gender, p.Birthday)
	return err
}

// idTokenGroup is one group of the ID token's groups claim.
type idTokenGroup struct {
	Name              string
	Course            int
	FacultyID         int64
	FacultyName       string
	FacultyShortName  string
	QualificationCode int64
	QualificationName string
}

// upsertGroups writes the faculties, qualifications and groups of the claim, all in the transaction of ctx.
func (s *store) upsertGroups(ctx context.Context, groups []idTokenGroup, ids []uuid.UUID) error {
	q := s.db.Q(ctx)
	for _, g := range groups {
		if _, err := q.Exec(ctx, `
			INSERT INTO faculties (id, name, short_name) VALUES ($1, $2, $3)
			ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, short_name = EXCLUDED.short_name`,
			g.FacultyID, g.FacultyName, g.FacultyShortName); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `
			INSERT INTO qualifications (code, name) VALUES ($1, $2)
			ON CONFLICT (code) DO UPDATE SET name = EXCLUDED.name`, g.QualificationCode, g.QualificationName); err != nil {
			return err
		}
	}
	for i, g := range groups {
		if _, err := q.Exec(ctx, `
			INSERT INTO study_groups (id, name, course, faculty_id, qualification_id) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, course = EXCLUDED.course,
				faculty_id = EXCLUDED.faculty_id, qualification_id = EXCLUDED.qualification_id`,
			ids[i], g.Name, g.Course, g.FacultyID, g.QualificationCode); err != nil {
			return err
		}
	}
	return nil
}

// setGroups makes ids, as far as they exist, the user's groups.
func (s *store) setGroups(ctx context.Context, userID uuid.UUID, ids []uuid.UUID) error {
	q := s.db.Q(ctx)
	if _, err := q.Exec(ctx, `DELETE FROM user_study_groups WHERE user_id = $1 AND NOT (group_id = ANY($2))`,
		userID, ids); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `
		INSERT INTO user_study_groups (user_id, group_id)
		SELECT $1, g.id FROM study_groups g WHERE g.id = ANY($2)
		ON CONFLICT DO NOTHING`, userID, ids)
	return err
}

// Roles.

func (s *store) rolesOf(ctx context.Context, userID uuid.UUID) ([]wire.UserRole, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT role FROM user_roles WHERE user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (wire.UserRole, error) {
		var role string
		err := row.Scan(&role)
		return wire.UserRole(role), err
	})
}

func (s *store) hasRole(ctx context.Context, userID uuid.UUID, role wire.UserRole) (bool, error) {
	var has bool
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_roles WHERE user_id = $1 AND role = $2)`,
		userID, string(role)).Scan(&has)
	return has, err
}
