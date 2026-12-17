package moderation

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The web moderation queue, re-homed from AdminModerationService: moderators and admins see cases and
// restrictions; the policy is admin-only and audited. Teachers are named after the database transaction.

// checkPage refuses a page outside the admin bounds (Kotlin AdminPage.request).
func checkPage(page, size int) error {
	if page < 0 || size < 1 || size > wire.AdminPageMaxSize {
		return apierr.InvalidRequestDataf("Invalid page")
	}
	return nil
}

// searchMaxLength is the longest admin search text.
const searchMaxLength = 100

// adminSearch is the text of an admin search box, trimmed and ignoring case (Kotlin AdminSearch): pattern is a
// `%...%` LIKE pattern escaped with `!`, so `%` and `_` are literal; isuPrefix matches an ISU as text and is empty,
// matching nothing, unless the text is digits. Nil pattern for an absent or blank text.
func adminSearch(text *string) (pattern *string, isuPrefix string, err error) {
	if text == nil {
		return nil, "", nil
	}
	trimmed := strings.ToLower(strings.TrimSpace(*text))
	if trimmed == "" {
		return nil, "", nil
	}
	if textLength(trimmed) > searchMaxLength {
		return nil, "", apierr.InvalidRequestDataf("Search query is too long")
	}
	escaped := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(trimmed)
	p := "%" + escaped + "%"
	if strings.IndexFunc(trimmed, func(r rune) bool { return !unicode.IsDigit(r) }) < 0 {
		isuPrefix = trimmed + "%"
	}
	return &p, isuPrefix, nil
}

// userSummaries are the stored identities of ids for admin lists, in two queries (Kotlin AdminUserSummaries.of):
// the groups the highest course first, then by name.
func (s *service) userSummaries(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]wire.AdminUserSummary, error) {
	out := map[uuid.UUID]wire.AdminUserSummary{}
	if len(ids) == 0 {
		return out, nil
	}
	seen := map[uuid.UUID]bool{}
	var distinct []uuid.UUID
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			distinct = append(distinct, id)
		}
	}
	rows, err := s.userAdmin.SummaryRows(ctx, distinct)
	if err != nil || len(rows) == 0 {
		return out, err
	}
	rowIDs := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		rowIDs[i] = r.ID
	}
	groupRows, err := s.userAdmin.GroupRows(ctx, rowIDs)
	if err != nil {
		return nil, err
	}
	groups := map[uuid.UUID][]ports.UserGroupRow{}
	for _, g := range groupRows {
		groups[g.UserID] = append(groups[g.UserID], g)
	}
	for _, r := range rows {
		gs := groups[r.ID]
		slices.SortStableFunc(gs, func(a, b ports.UserGroupRow) int {
			if c := cmp.Compare(b.Course, a.Course); c != 0 {
				return c
			}
			return strings.Compare(a.Name, b.Name)
		})
		data := make([]wire.GroupData, len(gs))
		for i, g := range gs {
			data[i] = wire.GroupData{Name: g.Name, Course: g.Course, FacultyShortName: g.FacultyShortName}
		}
		name := ""
		if r.Name != nil {
			name = *r.Name
		}
		out[r.ID] = wire.AdminUserSummary{ISU: r.ISU, Name: name, PictureURL: r.PictureURL, Groups: data}
	}
	return out, nil
}

// casePage is a page of cases: open ones oldest first (the queue order), closed ones most recently resolved first.
// A fixed number of queries in one read-only transaction; teacher names are looked up after it.
func (s *service) casePage(ctx context.Context, moderatorID uuid.UUID, status wire.ModerationCaseStatus,
	reason *wire.ModerationCaseReason, page, size int) (wire.AdminPage[wire.AdminCaseItem], error) {
	var result wire.AdminPage[wire.AdminCaseItem]
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		if err := s.requireModerator(ctx, moderatorID); err != nil {
			return err
		}
		if err := checkPage(page, size); err != nil {
			return err
		}
		rows, total, err := s.store.casePage(ctx, status, reason, page, size)
		if err != nil {
			return err
		}
		items, err := s.caseItems(ctx, rows)
		if err != nil {
			return err
		}
		result = wire.AdminPage[wire.AdminCaseItem]{Items: items, Page: page, Size: size, Total: total}
		return nil
	})
	if err != nil {
		return result, err
	}
	var isus []int
	for _, item := range result.Items {
		if item.Review != nil {
			isus = append(isus, item.Review.TeacherISU)
		}
	}
	if len(isus) == 0 {
		return result, nil
	}
	names, err := s.teacherNamesOf(ctx, isus)
	if err != nil {
		return result, err
	}
	for i, item := range result.Items {
		if item.Review == nil {
			continue
		}
		review := *item.Review
		if name, ok := names[review.TeacherISU]; ok {
			review.TeacherName = &name
		} else {
			review.TeacherName = nil
		}
		result.Items[i].Review = &review
	}
	return result, nil
}

func (s *service) caseItems(ctx context.Context, rows []caseRow) ([]wire.AdminCaseItem, error) {
	byType := map[wire.ModerationTargetType][]uuid.UUID{}
	var resolved, withdrawn []uuid.UUID
	for _, c := range rows {
		byType[c.TargetType] = append(byType[c.TargetType], c.TargetID)
		switch c.Status {
		case wire.ModerationCaseStatusResolved:
			resolved = append(resolved, c.ID)
		case wire.ModerationCaseStatusWithdrawn:
			withdrawn = append(withdrawn, c.ID)
		}
	}
	described := map[uuid.UUID]ports.CaseTargetSummary{}
	reportCounts := map[uuid.UUID]int64{}
	for _, t := range targetTypes {
		ids := byType[t]
		if len(ids) == 0 {
			continue
		}
		target, err := s.targets.forType(t)
		if err != nil {
			return nil, err
		}
		summaries, err := target.Summaries(ctx, ids)
		if err != nil {
			return nil, err
		}
		for id, summary := range summaries {
			described[id] = summary
		}
		counts, err := s.store.countActiveReports(ctx, t, ids)
		if err != nil {
			return nil, err
		}
		for id, n := range counts {
			reportCounts[id] = n
		}
	}
	var owners []uuid.UUID
	for _, d := range described {
		owners = append(owners, d.OwnerID)
	}
	authors, err := s.userSummaries(ctx, owners)
	if err != nil {
		return nil, err
	}
	outcomes := map[uuid.UUID]wire.AdminCaseOutcome{}
	if len(resolved) > 0 {
		if outcomes, err = s.store.outcomes(ctx, resolved); err != nil {
			return nil, err
		}
	}
	withdrawals := map[uuid.UUID]uuid.UUID{}
	if len(withdrawn) > 0 {
		if withdrawals, err = s.store.withdrawals(ctx, withdrawn); err != nil {
			return nil, err
		}
	}
	items := make([]wire.AdminCaseItem, len(rows))
	for i, c := range rows {
		item := wire.AdminCaseItem{
			ID: c.ID, TargetType: c.TargetType, Status: c.Status, Reason: c.Reason, OpenedAt: instant(c.OpenedAt),
			ResolvedAt: instantPtr(c.ResolvedAt), ReportCount: reportCounts[c.TargetID],
		}
		if target, ok := described[c.TargetID]; ok {
			item.Revision, item.Link, item.Review = target.Revision, target.Link, target.Review
			if author, ok := authors[target.OwnerID]; ok {
				item.Author = &author
			}
		}
		if o, ok := outcomes[c.ID]; ok {
			item.Outcome = &o
		}
		if by, ok := withdrawals[c.ID]; ok {
			item.WithdrawnByCaseID = &by
		}
		items[i] = item
	}
	return items, nil
}

// withTeacherName names the teacher of a review case.
func (s *service) withTeacherName(ctx context.Context, c wire.ModerationCase) (wire.ModerationCase, error) {
	if c.Target == nil {
		return c, nil
	}
	review, ok := c.Target.Target.(wire.TeacherReviewTarget)
	if !ok {
		return c, nil
	}
	isu := review.Review.TeacherISU
	names, err := s.teacherNamesOf(ctx, []int{isu})
	if err != nil {
		return c, err
	}
	if name, ok := names[isu]; ok {
		review.Review.TeacherName = &name
	} else {
		review.Review.TeacherName = nil
	}
	c.Target = wire.NewModerationCaseTargetBox(review)
	return c, nil
}

// restrictionPage is a page of restrictions, newest first; query matches an ISU prefix or a part of the user's name,
// as the user search does without groups.
func (s *service) restrictionPage(ctx context.Context, moderatorID uuid.UUID, isu *int, query *string,
	activeOnly bool, page, size int) (wire.AdminPage[wire.AdminRestriction], error) {
	var result wire.AdminPage[wire.AdminRestriction]
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		if err := s.requireModerator(ctx, moderatorID); err != nil {
			return err
		}
		pattern, isuPrefix, err := adminSearch(query)
		if err != nil {
			return err
		}
		if err := checkPage(page, size); err != nil {
			return err
		}
		now := s.clock.Now()
		rows, total, err := s.store.restrictionRows(ctx, isu, activeOnly, now, page, size, pattern, isuPrefix)
		if err != nil {
			return err
		}
		items, err := s.restrictionViews(ctx, rows)
		if err != nil {
			return err
		}
		result = wire.AdminPage[wire.AdminRestriction]{Items: items, Page: page, Size: size, Total: total}
		return nil
	})
	return result, err
}

// restrictionViews are rows with their users resolved in one lookup (Kotlin AdminRestrictionViews).
func (s *service) restrictionViews(ctx context.Context, rows []ports.AdminRestrictionRow) ([]wire.AdminRestriction, error) {
	now := s.clock.Now()
	ids := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		ids[i] = r.UserID
	}
	users, err := s.userSummaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]wire.AdminRestriction, len(rows))
	for i, r := range rows {
		user, ok := users[r.UserID]
		if !ok {
			return nil, apierr.Internal()
		}
		out[i] = wire.AdminRestriction{
			ID: r.ID, User: user, Capability: r.Capability, Reason: r.Reason, StartsAt: instant(r.StartsAt),
			ExpiresAt: instantPtr(r.ExpiresAt), RevokedAt: instantPtr(r.RevokedAt), RevokedByISU: r.RevokedByISU,
			RevokedByName: r.RevokedByName, Active: inForceAt(r.StartsAt, r.ExpiresAt, r.RevokedAt, now), CaseID: r.CaseID,
		}
	}
	return out, nil
}

// adminPort is ports.ModerationAdmin.
type adminPort struct{ s *service }

func (p adminPort) Cases(ctx context.Context, moderatorID uuid.UUID, status wire.ModerationCaseStatus,
	reason *wire.ModerationCaseReason, page, size int) (wire.AdminPage[wire.AdminCaseItem], error) {
	return p.s.casePage(ctx, moderatorID, status, reason, page, size)
}

func (p adminPort) Case(ctx context.Context, moderatorID, caseID uuid.UUID) (wire.ModerationCase, error) {
	c, err := p.s.caseView(ctx, moderatorID, caseID)
	if err != nil {
		return c, err
	}
	return p.s.withTeacherName(ctx, c)
}

func (p adminPort) Decide(ctx context.Context, moderatorID, caseID uuid.UUID,
	request wire.ModerationDecisionRequest) (wire.ModerationCase, error) {
	c, err := p.s.decide(ctx, moderatorID, caseID, request)
	if err != nil {
		return c, err
	}
	return p.s.withTeacherName(ctx, c)
}

func (p adminPort) Revert(ctx context.Context, moderatorID, caseID, decisionID uuid.UUID) (wire.ModerationCase, error) {
	c, err := p.s.revert(ctx, moderatorID, caseID, decisionID)
	if err != nil {
		return c, err
	}
	return p.s.withTeacherName(ctx, c)
}

func (p adminPort) Restrictions(ctx context.Context, moderatorID uuid.UUID, isu *int, query *string, activeOnly bool,
	page, size int) (wire.AdminPage[wire.AdminRestriction], error) {
	return p.s.restrictionPage(ctx, moderatorID, isu, query, activeOnly, page, size)
}

func (p adminPort) RevokeRestriction(ctx context.Context, moderatorID, restrictionID uuid.UUID) error {
	return p.s.revokeRestriction(ctx, moderatorID, restrictionID)
}

func (p adminPort) Settings(ctx context.Context, adminID uuid.UUID) (wire.ModerationSettings, error) {
	return p.s.adminSettings(ctx, adminID)
}

func (p adminPort) UpdateSettings(ctx context.Context, adminID uuid.UUID,
	request wire.ModerationSettings) (wire.ModerationSettings, error) {
	return p.s.updateSettingsAudited(ctx, adminID, request)
}
