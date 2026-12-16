package ops

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// service is what the routes call: the Kotlin admin services of this half over the ports of the other features.
type service struct {
	Deps
	log        *slog.Logger
	audit      *audit.Writer
	budgetZone *time.Location
}

// requireAdmin fails with 403 permission_denied unless the caller is an admin (Kotlin AdminAccess.requireAdmin).
func (s *service) requireAdmin(ctx context.Context, adminID uuid.UUID) error {
	return s.Roles.RequireAdmin(ctx, adminID)
}

// readOnly runs fn in a read-only transaction (Kotlin @Transactional(readOnly = true)).
func (s *service) readOnly(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.DB.InReadTx(ctx, fn)
}

// searchMaxLength is the longest admin search text (Kotlin AdminSearch.MAX_LENGTH).
const searchMaxLength = 100

// search is the text of an admin search box, trimmed and ignoring case (Kotlin AdminSearch): pattern is a `%...%`
// LIKE pattern escaped with `!`, so `%` and `_` are literal; isuPrefix matches an ISU as text and is empty, matching
// nothing, unless the text is digits.
type search struct {
	pattern   string
	isuPrefix string
}

// searchOf is nil for an absent or blank text and 400 invalid_request_data for one over searchMaxLength characters
// (UTF-16 units, as Kotlin counts them).
func searchOf(text *string) (*search, error) {
	if text == nil {
		return nil, nil
	}
	trimmed := strings.ToLower(strings.TrimSpace(*text))
	if trimmed == "" {
		return nil, nil
	}
	if utf16Length(trimmed) > searchMaxLength {
		return nil, apierr.InvalidRequestDataf("Search query is too long")
	}
	escaped := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(trimmed)
	out := &search{pattern: "%" + escaped + "%"}
	if strings.IndexFunc(trimmed, func(r rune) bool { return !unicode.IsDigit(r) }) < 0 {
		out.isuPrefix = trimmed + "%"
	}
	return out, nil
}

func utf16Length(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// summariesOf are the stored identities of ids for admin lists, in two queries (Kotlin AdminUserSummaries.of).
func (s *service) summariesOf(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]wire.AdminUserSummary, error) {
	if len(ids) == 0 {
		return map[uuid.UUID]wire.AdminUserSummary{}, nil
	}
	rows, err := s.Users.SummaryRows(ctx, distinct(ids))
	if err != nil {
		return nil, err
	}
	return s.summariesOfRows(ctx, rows)
}

// summariesOfRows is summariesOf for rows already read: one query for their groups.
func (s *service) summariesOfRows(ctx context.Context, rows []ports.UserSummaryRow) (map[uuid.UUID]wire.AdminUserSummary, error) {
	out := make(map[uuid.UUID]wire.AdminUserSummary, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	groupRows, err := s.Users.GroupRows(ctx, distinct(ids))
	if err != nil {
		return nil, err
	}
	groups := groupsByUser(groupRows)
	for _, r := range rows {
		name := ""
		if r.Name != nil {
			name = *r.Name
		}
		out[r.ID] = wire.AdminUserSummary{ISU: r.ISU, Name: name, PictureURL: r.PictureURL, Groups: sortedGroups(groups[r.ID])}
	}
	return out, nil
}

func groupsByUser(rows []ports.UserGroupRow) map[uuid.UUID][]ports.UserGroupRow {
	out := map[uuid.UUID][]ports.UserGroupRow{}
	for _, r := range rows {
		out[r.UserID] = append(out[r.UserID], r)
	}
	return out
}

// sortedGroups is the order of UserPrivacyService.userDataFor: the highest course first, the best guess at the
// current one, then by name.
func sortedGroups(rows []ports.UserGroupRow) []wire.GroupData {
	sorted := slices.Clone(rows)
	slices.SortStableFunc(sorted, func(a, b ports.UserGroupRow) int {
		return cmp.Or(cmp.Compare(b.Course, a.Course), strings.Compare(a.Name, b.Name))
	})
	out := make([]wire.GroupData, len(sorted))
	for i, g := range sorted {
		out[i] = wire.GroupData{Name: g.Name, Course: g.Course, FacultyShortName: g.FacultyShortName}
	}
	return out
}

func distinct(ids []uuid.UUID) []uuid.UUID {
	seen := make(map[uuid.UUID]bool, len(ids))
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// restrictionViews are restriction rows with their users resolved in one lookup (Kotlin AdminRestrictionViews).
func (s *service) restrictionViews(ctx context.Context, rows []ports.AdminRestrictionRow) ([]wire.AdminRestriction, error) {
	now := s.Clock.Now()
	ids := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		ids[i] = r.UserID
	}
	users, err := s.summariesOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]wire.AdminRestriction, len(rows))
	for i, r := range rows {
		out[i] = wire.AdminRestriction{
			ID: r.ID, User: users[r.UserID], Capability: r.Capability, Reason: r.Reason,
			StartsAt: jsonx.NewInstant(r.StartsAt), ExpiresAt: jsonx.InstantPtr(r.ExpiresAt),
			RevokedAt: jsonx.InstantPtr(r.RevokedAt), RevokedByISU: r.RevokedByISU, RevokedByName: r.RevokedByName,
			Active: inForceAt(r.StartsAt, r.ExpiresAt, r.RevokedAt, now), CaseID: r.CaseID,
		}
	}
	return out, nil
}

// inForceAt is a restriction in force at now: not revoked, started and not expired (Kotlin restrictionInForce).
func inForceAt(startsAt time.Time, expiresAt, revokedAt *time.Time, now time.Time) bool {
	return revokedAt == nil && !startsAt.After(now) && (expiresAt == nil || expiresAt.After(now))
}

// teacherNames are the names of the teachers among isus; none when the port is missing. Call it with no tx.
func (s *service) teacherNames(ctx context.Context, isus []int) (map[int]string, error) {
	if s.TeacherNames == nil || len(isus) == 0 {
		return map[int]string{}, nil
	}
	return s.TeacherNames.Of(ctx, isus)
}

// record writes one audit row in the transaction of ctx.
func (s *service) record(ctx context.Context, adminID uuid.UUID, action audit.Action, target string, details *string) error {
	return s.audit.Record(ctx, adminID, action, target, details)
}

func ptr[T any](v T) *T { return &v }
