package moderation

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// store is the SQL of the moderation tables. Every method runs in the transaction of ctx or, without one, as its own
// statement; the callers decide the transactions.
type store struct {
	db *db.DB
}

// caseRow is one row of moderation_cases.
type caseRow struct {
	ID         uuid.UUID
	TargetType wire.ModerationTargetType
	TargetID   uuid.UUID
	Status     wire.ModerationCaseStatus
	Reason     wire.ModerationCaseReason
	OpenedAt   time.Time
	ResolvedAt *time.Time
	// WithdrawnBy is the HIDE_ALL_BY_USER decision whose sweep withdrew the case; nil for any other case.
	WithdrawnBy *uuid.UUID
}

// decisionNotReverted is the one definition, in SQL, of a decision that stands: the decision d has no revert row. A
// reverted decision is no outcome of moderation, so the queue outcome and the decision statistics read only these.
const decisionNotReverted = `NOT EXISTS (SELECT 1 FROM moderation_decision_reverts dr WHERE dr.decision_id = d.id)`

// restrictionInForce is a restriction r in force at @now: not revoked, started, and not expired. inForceAt is the same
// rule in Go; every query that asks whether a restriction is in force uses this one.
const restrictionInForce = `(r.revoked_at IS NULL AND r.starts_at <= @now AND (r.expires_at IS NULL OR r.expires_at > @now))`

func inForceAt(startsAt time.Time, expiresAt, revokedAt *time.Time, now time.Time) bool {
	return revokedAt == nil && !startsAt.After(now) && (expiresAt == nil || expiresAt.After(now))
}

// lockType takes the transaction-scoped advisory lock of a target type; policy switches, threshold counts and case
// decisions of the type are serialized on it. The key must stay byte-identical with the Kotlin one.
func (s *store) lockType(ctx context.Context, targetType wire.ModerationTargetType) error {
	if err := db.MustTx(ctx); err != nil {
		return err
	}
	_, err := s.db.Q(ctx).Exec(ctx,
		`SELECT 1 FROM pg_advisory_xact_lock(hashtextextended('moderation:' || CAST($1 AS text), 0))`, string(targetType))
	return err
}

const caseColumns = `id, target_type, target_id, status, reason, opened_at, resolved_at, withdrawn_by_decision`

func scanCase(row pgx.CollectableRow) (caseRow, error) {
	var c caseRow
	err := row.Scan(&c.ID, &c.TargetType, &c.TargetID, &c.Status, &c.Reason, &c.OpenedAt, &c.ResolvedAt, &c.WithdrawnBy)
	return c, err
}

func (s *store) cases(ctx context.Context, sql string, args ...any) ([]caseRow, error) {
	rows, err := s.db.Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanCase)
}

func (s *store) oneCase(ctx context.Context, sql string, args ...any) (*caseRow, error) {
	rows, err := s.db.Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	c, err := pgx.CollectOneRow(rows, scanCase)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *store) findOpen(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID) (*caseRow, error) {
	return s.oneCase(ctx, `SELECT `+caseColumns+` FROM moderation_cases
		WHERE target_type = $1 AND target_id = $2 AND status = 'OPEN'`, targetType, targetID)
}

func (s *store) caseByID(ctx context.Context, id uuid.UUID) (*caseRow, error) {
	return s.oneCase(ctx, `SELECT `+caseColumns+` FROM moderation_cases WHERE id = $1`, id)
}

// lockCase takes the row lock of a case; false when there is none.
func (s *store) lockCase(ctx context.Context, id uuid.UUID) (bool, error) {
	var got uuid.UUID
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT id FROM moderation_cases WHERE id = $1 FOR UPDATE`, id).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// casesByStatus are the cases of status, oldest first.
func (s *store) casesByStatus(ctx context.Context, status wire.ModerationCaseStatus) ([]caseRow, error) {
	return s.cases(ctx, `SELECT `+caseColumns+` FROM moderation_cases WHERE status = $1 ORDER BY opened_at, id`, status)
}

// casePage is a page of the cases of status and, when reason is set, of reason: open ones oldest first, closed ones
// most recently resolved first; and the number of all of them.
func (s *store) casePage(ctx context.Context, status wire.ModerationCaseStatus, reason *wire.ModerationCaseReason,
	page, size int) ([]caseRow, int64, error) {
	order := `opened_at, id`
	if status != wire.ModerationCaseStatusOpen {
		order = `resolved_at DESC, id DESC`
	}
	where := `status = $1 AND ($2::text IS NULL OR reason = $2::text)`
	var r *string
	if reason != nil {
		text := string(*reason)
		r = &text
	}
	rows, err := s.cases(ctx, `SELECT `+caseColumns+` FROM moderation_cases WHERE `+where+
		` ORDER BY `+order+` LIMIT $3 OFFSET $4`, status, r, size, int64(page)*int64(size))
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM moderation_cases WHERE `+where, status, r).Scan(&total); err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func (s *store) countCasesByStatus(ctx context.Context, status wire.ModerationCaseStatus) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM moderation_cases WHERE status = $1`, status).Scan(&n)
	return n, err
}

func (s *store) insertCase(ctx context.Context, c caseRow) error {
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO moderation_cases
		(id, target_type, target_id, status, reason, opened_at, resolved_at, withdrawn_by_decision)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		c.ID, c.TargetType, c.TargetID, c.Status, c.Reason, c.OpenedAt, c.ResolvedAt, c.WithdrawnBy)
	return err
}

// closeCase writes the status, the resolution time and the withdrawing decision of a case.
func (s *store) updateCase(ctx context.Context, c caseRow) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE moderation_cases SET status = $2, resolved_at = $3, withdrawn_by_decision = $4
		WHERE id = $1`, c.ID, c.Status, c.ResolvedAt, c.WithdrawnBy)
	return err
}

// decidableCases is, for each of targetIDs that has one, its open case, else its latest resolved one.
func (s *store) decidableCases(ctx context.Context, targetType wire.ModerationTargetType,
	targetIDs []uuid.UUID) (map[uuid.UUID]uuid.UUID, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT DISTINCT ON (target_id) target_id, id FROM moderation_cases
		WHERE target_type = $1 AND target_id = ANY($2) AND status IN ('OPEN', 'RESOLVED')
		ORDER BY target_id, (status = 'OPEN') DESC, resolved_at DESC, id`, targetType, targetIDs)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]uuid.UUID{}
	var targetID, caseID uuid.UUID
	_, err = pgx.ForEachRow(rows, []any{&targetID, &caseID}, func() error {
		out[targetID] = caseID
		return nil
	})
	return out, err
}

// withdrawals is, for each of caseIDs a HIDE_ALL_BY_USER sweep withdrew, the case of that decision.
func (s *store) withdrawals(ctx context.Context, caseIDs []uuid.UUID) (map[uuid.UUID]uuid.UUID, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT c.id, d.case_id FROM moderation_cases c
		JOIN moderation_decisions d ON d.id = c.withdrawn_by_decision WHERE c.id = ANY($1)`, caseIDs)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]uuid.UUID{}
	var caseID, by uuid.UUID
	_, err = pgx.ForEachRow(rows, []any{&caseID, &by}, func() error {
		out[caseID] = by
		return nil
	})
	return out, err
}

const decisionColumns = `d.id, d.case_id, c.target_type, c.target_id, d.moderator_id, d.action, d.note,
	d.restriction_capability, d.restriction_days, d.created_at, d.actor, d.prior_revision_status, d.prior_decided_at,
	d.prior_note, d.prior_hidden_at, d.prior_edited_at, d.prior_flow_id, d.prior_case_resolved_at, d.flow_id`

func scanDecision(row pgx.CollectableRow) (ports.ModerationDecision, error) {
	var d ports.ModerationDecision
	var priorStatus *ports.TargetRevisionStatus
	var priorDecided, priorHidden, priorEdited, priorResolved *time.Time
	var priorNote *string
	var priorFlow *int64
	err := row.Scan(&d.ID, &d.CaseID, &d.CaseTargetType, &d.CaseTargetID, &d.ModeratorID, &d.Action, &d.Note,
		&d.RestrictionCapability, &d.RestrictionDays, &d.CreatedAt, &d.Actor, &priorStatus, &priorDecided, &priorNote,
		&priorHidden, &priorEdited, &priorFlow, &priorResolved, &d.FlowID)
	if err != nil {
		return d, err
	}
	// The snapshot is all or nothing (ck_moderation_decisions_prior): a status means a prior.
	if priorStatus != nil && priorEdited != nil {
		d.Prior = &ports.DecisionPrior{
			Target: ports.TargetState{
				RevisionStatus: *priorStatus, DecidedAt: priorDecided, Note: priorNote, HiddenAt: priorHidden,
				EditedAt: *priorEdited, FlowID: priorFlow,
			},
			CaseResolvedAt: priorResolved,
		}
	}
	return d, nil
}

// decisionsOf are the decisions of a case, oldest first and ties by id: the last one is the case's latest decision.
func (s *store) decisionsOf(ctx context.Context, caseID uuid.UUID) ([]ports.ModerationDecision, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+decisionColumns+` FROM moderation_decisions d
		JOIN moderation_cases c ON c.id = d.case_id WHERE d.case_id = $1 ORDER BY d.created_at, d.id`, caseID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanDecision)
}

func (s *store) insertDecision(ctx context.Context, d ports.ModerationDecision) error {
	var priorStatus *ports.TargetRevisionStatus
	var priorDecided, priorHidden, priorEdited, priorResolved *time.Time
	var priorNote *string
	var priorFlow *int64
	if p := d.Prior; p != nil {
		status, edited := p.Target.RevisionStatus, p.Target.EditedAt
		priorStatus, priorEdited = &status, &edited
		priorDecided, priorNote, priorHidden, priorFlow = p.Target.DecidedAt, p.Target.Note, p.Target.HiddenAt, p.Target.FlowID
		priorResolved = p.CaseResolvedAt
	}
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO moderation_decisions (id, case_id, moderator_id, actor, action, note,
		restriction_capability, restriction_days, created_at, prior_revision_status, prior_decided_at, prior_note,
		prior_hidden_at, prior_edited_at, prior_case_resolved_at, flow_id, prior_flow_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)`,
		d.ID, d.CaseID, d.ModeratorID, d.Actor, d.Action, d.Note, d.RestrictionCapability, d.RestrictionDays, d.CreatedAt,
		priorStatus, priorDecided, priorNote, priorHidden, priorEdited, priorResolved, d.FlowID, priorFlow)
	return err
}

// revertsOf is when each of decisionIDs that was reverted was reverted.
func (s *store) revertsOf(ctx context.Context, decisionIDs []uuid.UUID) (map[uuid.UUID]time.Time, error) {
	rows, err := s.db.Q(ctx).Query(ctx,
		`SELECT decision_id, reverted_at FROM moderation_decision_reverts WHERE decision_id = ANY($1)`, decisionIDs)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]time.Time{}
	var id uuid.UUID
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&id, &at}, func() error {
		out[id] = at
		return nil
	})
	return out, err
}

func (s *store) reverted(ctx context.Context, decisionID uuid.UUID) (bool, error) {
	var exists bool
	err := s.db.Q(ctx).QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM moderation_decision_reverts WHERE decision_id = $1)`, decisionID).Scan(&exists)
	return exists, err
}

func (s *store) insertRevert(ctx context.Context, decisionID, by uuid.UUID, at time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx,
		`INSERT INTO moderation_decision_reverts (decision_id, reverted_by, reverted_at) VALUES ($1, $2, $3)`,
		decisionID, by, at)
	return err
}

// outcomes is the latest standing decision among the resolving actions of each of caseIDs that has one, with its
// moderator. Every condition a decision must meet to count is a predicate of the WHERE clause.
func (s *store) outcomes(ctx context.Context, caseIDs []uuid.UUID) (map[uuid.UUID]wire.AdminCaseOutcome, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT DISTINCT ON (d.case_id) d.case_id, d.action, d.actor, d.created_at, u.isu, u.name, d.note
		FROM moderation_decisions d LEFT JOIN users u ON u.id = d.moderator_id
		WHERE d.case_id = ANY($1)
		  AND d.action = ANY($2)
		  AND `+decisionNotReverted+`
		ORDER BY d.case_id, d.created_at DESC, d.id DESC`, caseIDs, resolvingActions())
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]wire.AdminCaseOutcome{}
	var caseID uuid.UUID
	var o wire.AdminCaseOutcome
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&caseID, &o.Action, &o.Actor, &at, &o.ModeratorISU, &o.ModeratorName, &o.Note},
		func() error {
			o.DecidedAt = instant(at)
			out[caseID] = o
			return nil
		})
	return out, err
}

// Reports.

const reportColumns = `reason, comment, created_at`

func scanReport(row pgx.CollectableRow) (wire.ModerationReport, error) {
	var r wire.ModerationReport
	var at time.Time
	err := row.Scan(&r.Reason, &r.Comment, &at)
	r.CreatedAt = instant(at)
	return r, err
}

// activeReports are the reports on a target no decision dismissed, oldest first.
func (s *store) activeReports(ctx context.Context, targetType wire.ModerationTargetType,
	targetID uuid.UUID) ([]wire.ModerationReport, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+reportColumns+` FROM moderation_reports
		WHERE target_type = $1 AND target_id = $2 AND dismissed_at IS NULL ORDER BY created_at, id`, targetType, targetID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanReport)
}

func (s *store) countActiveDistinctReporters(ctx context.Context, targetType wire.ModerationTargetType,
	targetID uuid.UUID) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(DISTINCT reporter_id) FROM moderation_reports
		WHERE target_type = $1 AND target_id = $2 AND dismissed_at IS NULL`, targetType, targetID).Scan(&n)
	return n, err
}

func (s *store) hasReported(ctx context.Context, targetType wire.ModerationTargetType,
	targetID, reporterID uuid.UUID) (bool, error) {
	var exists bool
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM moderation_reports
		WHERE target_type = $1 AND target_id = $2 AND reporter_id = $3)`, targetType, targetID, reporterID).Scan(&exists)
	return exists, err
}

func (s *store) reportedTargetIDs(ctx context.Context, targetType wire.ModerationTargetType, targetIDs []uuid.UUID,
	reporterID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT target_id FROM moderation_reports
		WHERE target_type = $1 AND target_id = ANY($2) AND reporter_id = $3`, targetType, targetIDs, reporterID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// countReportsSince is the reports reporterID created after since.
func (s *store) countReportsSince(ctx context.Context, reporterID uuid.UUID, since time.Time) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx,
		`SELECT count(*) FROM moderation_reports WHERE reporter_id = $1 AND created_at > $2`, reporterID, since).Scan(&n)
	return n, err
}

func (s *store) countDismissedReports(ctx context.Context, reporterID uuid.UUID) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx,
		`SELECT count(*) FROM moderation_reports WHERE reporter_id = $1 AND dismissed_at IS NOT NULL`, reporterID).Scan(&n)
	return n, err
}

type reportRow struct {
	ID         uuid.UUID
	TargetType wire.ModerationTargetType
	TargetID   uuid.UUID
	ReporterID uuid.UUID
	Reason     wire.ReportReason
	Comment    *string
	CreatedAt  time.Time
}

func (s *store) insertReport(ctx context.Context, r reportRow) error {
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO moderation_reports
		(id, target_type, target_id, reporter_id, reason, comment, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		r.ID, r.TargetType, r.TargetID, r.ReporterID, r.Reason, r.Comment, r.CreatedAt)
	return err
}

// dismissReports dismisses the active reports on the target of decision, recording the decision on each.
func (s *store) dismissReports(ctx context.Context, decision ports.ModerationDecision, now time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE moderation_reports SET dismissed_at = $3, dismissed_decision_id = $4
		WHERE target_type = $1 AND target_id = $2 AND dismissed_at IS NULL`,
		decision.CaseTargetType, decision.CaseTargetID, now, decision.ID)
	return err
}

// restoreDismissedBy makes the reports decision dismissed active again, as they were before it.
func (s *store) restoreDismissedBy(ctx context.Context, decisionID uuid.UUID) error {
	_, err := s.db.Q(ctx).Exec(ctx,
		`UPDATE moderation_reports SET dismissed_at = NULL, dismissed_decision_id = NULL WHERE dismissed_decision_id = $1`,
		decisionID)
	return err
}

func (s *store) deleteReports(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID) error {
	_, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM moderation_reports WHERE target_type = $1 AND target_id = $2`,
		targetType, targetID)
	return err
}

// countActiveReports is the active reports on each of targetIDs that has one.
func (s *store) countActiveReports(ctx context.Context, targetType wire.ModerationTargetType,
	targetIDs []uuid.UUID) (map[uuid.UUID]int64, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT target_id, count(*) FROM moderation_reports
		WHERE target_type = $1 AND target_id = ANY($2) AND dismissed_at IS NULL GROUP BY target_id`, targetType, targetIDs)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]int64{}
	var id uuid.UUID
	var n int64
	_, err = pgx.ForEachRow(rows, []any{&id, &n}, func() error {
		out[id] = n
		return nil
	})
	return out, err
}

// Restrictions.

type restrictionRow struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	Capability wire.RestrictionCapability
	DecisionID uuid.UUID
	Reason     string
	StartsAt   time.Time
	ExpiresAt  *time.Time
	RevokedAt  *time.Time
	RevokedBy  *uuid.UUID
}

const restrictionColumns = `r.id, r.user_id, r.capability, r.decision_id, r.reason, r.starts_at, r.expires_at,
	r.revoked_at, r.revoked_by`

func scanRestriction(row pgx.CollectableRow) (restrictionRow, error) {
	var r restrictionRow
	err := row.Scan(&r.ID, &r.UserID, &r.Capability, &r.DecisionID, &r.Reason, &r.StartsAt, &r.ExpiresAt, &r.RevokedAt,
		&r.RevokedBy)
	return r, err
}

func (r restrictionRow) wire() wire.UserRestriction {
	return wire.UserRestriction{ID: r.ID, Capability: r.Capability, Reason: r.Reason, StartsAt: instant(r.StartsAt),
		ExpiresAt: instantPtr(r.ExpiresAt)}
}

// activeRestrictions are the user's restrictions in force at now, the latest start first.
func (s *store) activeRestrictions(ctx context.Context, userID uuid.UUID, now time.Time) ([]restrictionRow, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+restrictionColumns+` FROM user_restrictions r
		WHERE r.user_id = @user AND `+restrictionInForce+` ORDER BY r.starts_at DESC, r.id`,
		pgx.NamedArgs{"user": userID, "now": now})
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanRestriction)
}

func (s *store) restrictionByID(ctx context.Context, id uuid.UUID) (*restrictionRow, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+restrictionColumns+` FROM user_restrictions r WHERE r.id = $1`, id)
	if err != nil {
		return nil, err
	}
	r, err := pgx.CollectOneRow(rows, scanRestriction)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *store) insertRestriction(ctx context.Context, r restrictionRow) error {
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO user_restrictions
		(id, user_id, capability, decision_id, reason, starts_at, expires_at, revoked_at, revoked_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		r.ID, r.UserID, r.Capability, r.DecisionID, r.Reason, r.StartsAt, r.ExpiresAt, r.RevokedAt, r.RevokedBy)
	return err
}

func (s *store) revokeRestriction(ctx context.Context, id, by uuid.UUID, at time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE user_restrictions SET revoked_at = $2, revoked_by = $3 WHERE id = $1`,
		id, at, by)
	return err
}

// restrictionFilter is the WHERE clause of the admin restriction list: a nil @isu matches every user, a nil
// @pattern (a lowercase `%...%` LIKE pattern escaped with `!`) matches every name, else a part of the user's name or
// @prefix their ISU as text; @active keeps restrictions in force at @now.
const restrictionFilter = `(CAST(@isu AS integer) IS NULL OR u.isu = @isu)
	AND (CAST(@pattern AS text) IS NULL OR CAST(u.isu AS text) LIKE @prefix OR LOWER(u.name) LIKE @pattern ESCAPE '!')
	AND (NOT @active OR ` + restrictionInForce + `)`

// restrictionRows is a page of restriction rows, newest first, and the number of all that match.
func (s *store) restrictionRows(ctx context.Context, isu *int, activeOnly bool, now time.Time, page, size int,
	pattern *string, isuPrefix string) ([]ports.AdminRestrictionRow, int64, error) {
	args := pgx.NamedArgs{"isu": isu, "pattern": pattern, "prefix": isuPrefix, "active": activeOnly, "now": now,
		"limit": size, "offset": int64(page) * int64(size)}
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT r.id, u.id, r.capability, r.reason, r.starts_at, r.expires_at, r.revoked_at, rb.isu, rb.name, d.case_id
		FROM user_restrictions r JOIN users u ON u.id = r.user_id JOIN moderation_decisions d ON d.id = r.decision_id
		LEFT JOIN users rb ON rb.id = r.revoked_by
		WHERE `+restrictionFilter+`
		ORDER BY r.starts_at DESC, r.id DESC
		LIMIT @limit OFFSET @offset`, args)
	if err != nil {
		return nil, 0, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.AdminRestrictionRow, error) {
		var r ports.AdminRestrictionRow
		err := row.Scan(&r.ID, &r.UserID, &r.Capability, &r.Reason, &r.StartsAt, &r.ExpiresAt, &r.RevokedAt,
			&r.RevokedByISU, &r.RevokedByName, &r.CaseID)
		return r, err
	})
	if err != nil {
		return nil, 0, err
	}
	var total int64
	err = s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM user_restrictions r JOIN users u ON u.id = r.user_id
		WHERE `+restrictionFilter, args).Scan(&total)
	return list, total, err
}

// countActiveRestrictions is the restrictions in force at now of each of userIDs that has one.
func (s *store) countActiveRestrictions(ctx context.Context, userIDs []uuid.UUID, now time.Time) ([]ports.UserCountRow, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT r.user_id, count(*) FROM user_restrictions r
		WHERE r.user_id = ANY(@users) AND `+restrictionInForce+` GROUP BY r.user_id`,
		pgx.NamedArgs{"users": userIDs, "now": now})
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.UserCountRow, error) {
		var r ports.UserCountRow
		err := row.Scan(&r.UserID, &r.Count)
		return r, err
	})
}

// restrictedUserIDs are the users with a restriction in force at now.
func (s *store) restrictedUserIDs(ctx context.Context, now time.Time) ([]uuid.UUID, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT DISTINCT r.user_id FROM user_restrictions r WHERE `+restrictionInForce,
		pgx.NamedArgs{"now": now})
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// Settings.

// settingsOf are the stored settings whose key starts with prefix.
func (s *store) settingsOf(ctx context.Context, prefix string) (map[string]string, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT key, value FROM moderation_settings WHERE starts_with(key, $1)`, prefix)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	var key, value string
	_, err = pgx.ForEachRow(rows, []any{&key, &value}, func() error {
		out[key] = value
		return nil
	})
	return out, err
}

func (s *store) upsertSetting(ctx context.Context, key, value string, at time.Time, by uuid.UUID) error {
	_, err := s.db.Q(ctx).Exec(ctx, `
		INSERT INTO moderation_settings (key, value, updated_at, updated_by)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value,
			updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by`, key, value, at, by)
	return err
}

// Notices.

// noticeRow is one row of moderation_notices: the author's notice of one decision. Only SentAt changes; a revert
// deletes the row before DueAt, the end of the decision's revert window.
type noticeRow struct {
	DecisionID  uuid.UUID
	RecipientID uuid.UUID
	TargetType  wire.ModerationTargetType
	TargetID    uuid.UUID
	Outcome     wire.ModerationOutcome
	// Note is the moderator's note of a rejection, which the author also sees as `reviewNote`; nil otherwise.
	Note      *string
	DecidedAt time.Time
	DueAt     time.Time
	SentAt    *time.Time
}

const noticeColumns = `decision_id, recipient_id, target_type, target_id, outcome, note, decided_at, due_at, sent_at`

func scanNotice(row pgx.CollectableRow) (noticeRow, error) {
	var n noticeRow
	err := row.Scan(&n.DecisionID, &n.RecipientID, &n.TargetType, &n.TargetID, &n.Outcome, &n.Note, &n.DecidedAt,
		&n.DueAt, &n.SentAt)
	return n, err
}

func (s *store) insertNotice(ctx context.Context, n noticeRow) error {
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO moderation_notices (`+noticeColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		n.DecisionID, n.RecipientID, n.TargetType, n.TargetID, n.Outcome, n.Note, n.DecidedAt, n.DueAt, n.SentAt)
	return err
}

// recentNotices are the recipient's notices due within (since, now], the newest decision first, at most limit.
func (s *store) recentNotices(ctx context.Context, recipientID uuid.UUID, since, now time.Time,
	limit int) ([]noticeRow, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+noticeColumns+` FROM moderation_notices
		WHERE recipient_id = $1 AND due_at > $2 AND due_at <= $3
		ORDER BY decided_at DESC, decision_id DESC LIMIT $4`, recipientID, since, now, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanNotice)
}

// lockDueNotices are unsent notices that are due, oldest first, locked for the caller; a concurrent caller skips
// them.
func (s *store) lockDueNotices(ctx context.Context, now time.Time, limit int) ([]noticeRow, error) {
	if err := db.MustTx(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+noticeColumns+` FROM moderation_notices
		WHERE sent_at IS NULL AND due_at <= $1
		ORDER BY due_at, decision_id
		LIMIT $2
		FOR UPDATE SKIP LOCKED`, now, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanNotice)
}

func (s *store) markNoticesSent(ctx context.Context, decisionIDs []uuid.UUID, at time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE moderation_notices SET sent_at = $2 WHERE decision_id = ANY($1)`,
		decisionIDs, at)
	return err
}

func (s *store) deleteNotice(ctx context.Context, decisionID uuid.UUID) error {
	_, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM moderation_notices WHERE decision_id = $1`, decisionID)
	return err
}

// purgeNotices deletes the notices due before before; the number deleted.
func (s *store) purgeNotices(ctx context.Context, before time.Time) (int64, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM moderation_notices WHERE due_at < $1`, before)
	return tag.RowsAffected(), err
}
