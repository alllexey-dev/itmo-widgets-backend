package moderation

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// service is the whole of moderation; the ports are thin views of it (ports.go). Every method that writes runs in
// the transaction of ctx or its own (Kotlin @Transactional joins), and those that call FCM or name teachers run
// outside any.
type service struct {
	db      *db.DB
	store   *store
	clock   clock.Clock
	log     *slog.Logger
	lease   Lease
	window  time.Duration
	targets *registry

	users        Users
	locker       Locker
	roles        ports.Roles
	userAdmin    UserRows
	push         ports.PushSender
	teacherNames ports.TeacherNames
	audit        *audit.Writer
	policies     *policyCache
}

// Access (Kotlin ModeratorAccess).

func (s *service) requireModerator(ctx context.Context, userID uuid.UUID) error {
	return s.roles.RequireModerator(ctx, userID)
}

// isAdmin: admins decide cases about their own content and revert any moderator's decision; a moderator neither.
func (s *service) isAdmin(ctx context.Context, userID uuid.UUID) (bool, error) {
	roles, err := s.roles.RolesOf(ctx, userID)
	if err != nil {
		return false, err
	}
	return hasRole(roles, wire.UserRoleAdmin), nil
}

func (s *service) lockAll(ctx context.Context) error {
	for _, t := range targetTypes {
		if err := s.store.lockType(ctx, t); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) revertibleUntil(d ports.ModerationDecision) time.Time {
	return d.CreatedAt.Add(s.window)
}

// Cases opened and closed by the targets (Kotlin ModerationService).

// openCase is the open case of the target, or a new one opened with reason.
func (s *service) openCase(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID,
	reason wire.ModerationCaseReason) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.store.lockType(ctx, targetType); err != nil {
			return err
		}
		open, err := s.store.findOpen(ctx, targetType, targetID)
		if err != nil {
			return err
		}
		if open != nil {
			id = open.ID
			return nil
		}
		c := caseRow{ID: uuid.New(), TargetType: targetType, TargetID: targetID, Status: wire.ModerationCaseStatusOpen,
			Reason: reason, OpenedAt: s.clock.Now()}
		id = c.ID
		return s.store.insertCase(ctx, c)
	})
	return id, err
}

// approveByPolicy records an automatic approval as a resolved case with a POLICY decision and no moderator.
func (s *service) approveByPolicy(ctx context.Context, targetType wire.ModerationTargetType,
	targetID uuid.UUID) (ports.ModerationDecision, error) {
	var d ports.ModerationDecision
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.store.lockType(ctx, targetType); err != nil {
			return err
		}
		now := s.clock.Now()
		c := caseRow{ID: uuid.New(), TargetType: targetType, TargetID: targetID, Status: wire.ModerationCaseStatusResolved,
			Reason: wire.ModerationCaseReasonSubmission, OpenedAt: now, ResolvedAt: &now}
		if err := s.store.insertCase(ctx, c); err != nil {
			return err
		}
		d = ports.ModerationDecision{ID: uuid.New(), CaseID: c.ID, CaseTargetType: targetType, CaseTargetID: targetID,
			Action: wire.ModerationActionApprove, CreatedAt: now, Actor: wire.ModerationActorPolicy}
		return s.store.insertDecision(ctx, d)
	})
	return d, err
}

// approveOpenByPolicy resolves the open SUBMISSION case of the target with a POLICY approval and note; false when no
// such case is open (a moderator decided first) or the target refuses an automatic approval.
func (s *service) approveOpenByPolicy(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID,
	note string) (bool, error) {
	approved := false
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.store.lockType(ctx, targetType); err != nil {
			return err
		}
		c, err := s.store.findOpen(ctx, targetType, targetID)
		if err != nil || c == nil || c.Reason != wire.ModerationCaseReasonSubmission {
			return err
		}
		target, err := s.targets.forType(targetType)
		if err != nil {
			return err
		}
		if ok, err := target.CanAutoApprove(ctx, targetID); err != nil || !ok {
			return err
		}
		now := s.clock.Now()
		d := ports.ModerationDecision{ID: uuid.New(), CaseID: c.ID, CaseTargetType: targetType, CaseTargetID: targetID,
			Action: wire.ModerationActionApprove, Note: &note, CreatedAt: now, Actor: wire.ModerationActorPolicy}
		if err := s.store.insertDecision(ctx, d); err != nil {
			return err
		}
		if err := target.Apply(ctx, wire.ModerationActionApprove, targetID, d); err != nil {
			return err
		}
		c.Status, c.ResolvedAt = wire.ModerationCaseStatusResolved, &now
		if err := s.store.updateCase(ctx, *c); err != nil {
			return err
		}
		owner, err := target.OwnerID(ctx, targetID)
		if err != nil {
			return err
		}
		// The author was told the submission waits for a check: they hear of the approval at once.
		if err := s.recordNotice(ctx, *c, owner, d, now); err != nil {
			return err
		}
		approved = true
		return nil
	})
	return approved, err
}

// withdraw withdraws the open case of the target, if any; by is the HIDE_ALL_BY_USER decision whose sweep withdraws
// it.
func (s *service) withdraw(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID,
	by *ports.ModerationDecision) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.store.lockType(ctx, targetType); err != nil {
			return err
		}
		c, err := s.store.findOpen(ctx, targetType, targetID)
		if err != nil || c == nil {
			return err
		}
		now := s.clock.Now()
		c.Status, c.ResolvedAt = wire.ModerationCaseStatusWithdrawn, &now
		if by != nil {
			id := by.ID
			c.WithdrawnBy = &id
		}
		return s.store.updateCase(ctx, *c)
	})
}

// The moderator's side (Kotlin ModerationService.case, decide and revert).

// caseView is case caseID as viewerID sees it.
func (s *service) caseView(ctx context.Context, viewerID, caseID uuid.UUID) (wire.ModerationCase, error) {
	var out wire.ModerationCase
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		if err := s.requireModerator(ctx, viewerID); err != nil {
			return err
		}
		c, err := s.store.caseByID(ctx, caseID)
		if err != nil {
			return err
		}
		if c == nil {
			return apierr.NotFoundf("Moderation case not found")
		}
		out, err = s.toDto(ctx, *c, viewerID)
		return err
	})
	return out, err
}

// casesByStatus are the cases of status, oldest first, as viewerID sees them (the legacy queue).
func (s *service) casesByStatus(ctx context.Context, viewerID uuid.UUID,
	status wire.ModerationCaseStatus) ([]wire.ModerationCase, error) {
	out := []wire.ModerationCase{}
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		if err := s.requireModerator(ctx, viewerID); err != nil {
			return err
		}
		rows, err := s.store.casesByStatus(ctx, status)
		if err != nil {
			return err
		}
		for _, c := range rows {
			dto, err := s.toDto(ctx, c, viewerID)
			if err != nil {
				return err
			}
			out = append(out, dto)
		}
		return nil
	})
	return out, err
}

func validDecision(r wire.ModerationDecisionRequest) bool {
	restrict := r.Action == wire.ModerationActionRestrictUser
	return !((r.Note != nil && textLength(*r.Note) > maxText) ||
		restrict != (r.Restriction != nil) ||
		(r.Restriction != nil && r.Restriction.Days != nil && *r.Restriction.Days <= 0) ||
		(r.FlowID != nil && r.Action != wire.ModerationActionApprove))
}

// decide records moderatorID's decision on case caseID and carries it out; the case as the moderator sees it then.
func (s *service) decide(ctx context.Context, moderatorID, caseID uuid.UUID,
	request wire.ModerationDecisionRequest) (wire.ModerationCase, error) {
	var out wire.ModerationCase
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		c, err := s.decideIn(ctx, moderatorID, caseID, request)
		if err != nil {
			return err
		}
		out, err = s.toDto(ctx, c, moderatorID)
		return err
	})
	return out, err
}

// decideIn is decide without the view: the case after the decision. Requires the caller's tx.
func (s *service) decideIn(ctx context.Context, moderatorID, caseID uuid.UUID,
	request wire.ModerationDecisionRequest) (caseRow, error) {
	if err := s.requireModerator(ctx, moderatorID); err != nil {
		return caseRow{}, err
	}
	if !validDecision(request) {
		return caseRow{}, apierr.InvalidRequestDataf("Invalid moderation decision")
	}
	// Every supported type is locked in a stable order before the case is read.
	if err := s.lockAll(ctx); err != nil {
		return caseRow{}, err
	}
	c, err := s.lockedCase(ctx, caseID)
	if err != nil {
		return caseRow{}, err
	}
	if c.Status != wire.ModerationCaseStatusOpen &&
		!(c.Status == wire.ModerationCaseStatusResolved && request.Action == wire.ModerationActionRestore) {
		return caseRow{}, apierr.BusinessRulef("Moderation case is already closed")
	}
	if err := s.requireUser(ctx, moderatorID); err != nil {
		return caseRow{}, err
	}
	target, err := s.targets.forType(c.TargetType)
	if err != nil {
		return caseRow{}, err
	}
	ownerID, err := target.OwnerID(ctx, c.TargetID)
	if err != nil {
		return caseRow{}, err
	}
	restrict := request.Action == wire.ModerationActionRestrictUser
	if ownerID == moderatorID {
		admin, err := s.isAdmin(ctx, moderatorID)
		if err != nil {
			return caseRow{}, err
		}
		if !admin {
			return caseRow{}, apierr.PermissionDeniedf("Moderators cannot decide cases about their own content")
		}
		if restrict {
			return caseRow{}, apierr.PermissionDeniedf("An admin cannot restrict themselves")
		}
	}
	if restrict {
		ownerRoles, err := s.roles.RolesOf(ctx, ownerID)
		if err != nil {
			return caseRow{}, err
		}
		if len(ownerRoles) > 0 {
			admin, err := s.isAdmin(ctx, moderatorID)
			if err != nil {
				return caseRow{}, err
			}
			if !admin {
				return caseRow{}, apierr.PermissionDeniedf("Only an admin can restrict a moderator or an admin")
			}
		}
	}
	var flowID *int64
	if request.FlowID != nil {
		if flowID, err = target.ApprovalFlow(ctx, c.TargetID, *request.FlowID); err != nil {
			return caseRow{}, err
		}
	}
	// A revertible decision records what it replaces, so its revert restores exactly that.
	var prior *ports.DecisionPrior
	if revertible(request.Action) {
		state, err := target.State(ctx, c.TargetID)
		if err != nil {
			return caseRow{}, err
		}
		if state == nil {
			return caseRow{}, apierr.NotFoundf("Moderation target not found")
		}
		prior = &ports.DecisionPrior{Target: *state, CaseResolvedAt: c.ResolvedAt}
	}
	moderator := moderatorID
	d := ports.ModerationDecision{
		ID: uuid.New(), CaseID: c.ID, CaseTargetType: c.TargetType, CaseTargetID: c.TargetID, ModeratorID: &moderator,
		Action: request.Action, Note: trimmedOrNil(request.Note), CreatedAt: s.clock.Now(),
		Actor: wire.ModerationActorModerator, Prior: prior, FlowID: flowID,
	}
	if r := request.Restriction; r != nil {
		capability := r.Capability
		d.RestrictionCapability, d.RestrictionDays = &capability, r.Days
	}
	if err := s.store.insertDecision(ctx, d); err != nil {
		return caseRow{}, err
	}
	if restrict {
		if err := s.requireUser(ctx, ownerID); err != nil {
			return caseRow{}, err
		}
		reason := defaultRestrictionReason
		if d.Note != nil {
			reason = *d.Note
		}
		if err := s.restrict(ctx, d, ownerID, request.Restriction.Capability, request.Restriction.Days, reason); err != nil {
			return caseRow{}, err
		}
	}
	if err := target.Apply(ctx, request.Action, c.TargetID, d); err != nil {
		return caseRow{}, err
	}
	if ownerID != moderatorID {
		if err := s.recordNotice(ctx, c, ownerID, d, s.revertibleUntil(d).Add(noticeGrace)); err != nil {
			return caseRow{}, err
		}
	}
	if resolvesCase(request.Action) {
		now := s.clock.Now()
		c.Status, c.ResolvedAt = wire.ModerationCaseStatusResolved, &now
		if err := s.store.updateCase(ctx, c); err != nil {
			return caseRow{}, err
		}
	}
	return c, nil
}

// lockedCase takes the row lock of case id and reads it; 404 when there is none.
func (s *service) lockedCase(ctx context.Context, id uuid.UUID) (caseRow, error) {
	ok, err := s.store.lockCase(ctx, id)
	if err != nil {
		return caseRow{}, err
	}
	if !ok {
		return caseRow{}, apierr.NotFoundf("Moderation case not found")
	}
	c, err := s.store.caseByID(ctx, id)
	if err != nil {
		return caseRow{}, err
	}
	if c == nil {
		return caseRow{}, apierr.NotFoundf("Moderation case not found")
	}
	return *c, nil
}

// requireUser fails with 404 "User not found" unless the user exists.
func (s *service) requireUser(ctx context.Context, id uuid.UUID) error {
	u, err := s.users.FindByID(ctx, id)
	if err != nil {
		return err
	}
	if u == nil {
		return apierr.NotFoundf("User not found")
	}
	return nil
}

// revert reverts decisionID, the latest decision of case caseID, under the locks of a decision: its target and the
// reports it dismissed return to what they were, the case to its status and resolvedAt before it (an open case
// keeps its openedAt, so it returns to its place in the queue), and a revert row records who undid it when. Every
// refusal leaves everything as it was.
func (s *service) revert(ctx context.Context, callerID, caseID, decisionID uuid.UUID) (wire.ModerationCase, error) {
	var out wire.ModerationCase
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.requireModerator(ctx, callerID); err != nil {
			return err
		}
		if err := s.lockAll(ctx); err != nil {
			return err
		}
		c, err := s.lockedCase(ctx, caseID)
		if err != nil {
			return err
		}
		history, err := s.store.decisionsOf(ctx, caseID)
		if err != nil {
			return err
		}
		var decision *ports.ModerationDecision
		for i := range history {
			if history[i].ID == decisionID {
				decision = &history[i]
			}
		}
		if decision == nil {
			return apierr.NotFoundf("Moderation decision not found")
		}
		reverted, err := s.store.reverted(ctx, decisionID)
		if err != nil {
			return err
		}
		if refusal, err := s.revertRefusal(ctx, c, history, *decision, callerID, reverted); err != nil || refusal != nil {
			if refusal != nil {
				return refusal
			}
			return err
		}
		prior := decision.Prior
		target, err := s.targets.forType(c.TargetType)
		if err != nil {
			return err
		}
		if err := target.Revert(ctx, c.TargetID, *decision); err != nil {
			return err
		}
		if err := s.store.deleteNotice(ctx, decision.ID); err != nil {
			return err
		}
		c.Status = wire.ModerationCaseStatusResolved
		if prior.CaseResolvedAt == nil {
			c.Status = wire.ModerationCaseStatusOpen
		}
		c.ResolvedAt = prior.CaseResolvedAt
		if err := s.store.updateCase(ctx, c); err != nil {
			return err
		}
		if err := s.requireUser(ctx, callerID); err != nil {
			return err
		}
		if err := s.store.insertRevert(ctx, decision.ID, callerID, s.clock.Now()); err != nil {
			return err
		}
		out, err = s.toDto(ctx, c, callerID)
		return err
	})
	return out, err
}

// revertRefusal is why callerID may not revert decision now, or nil when they may. history is the decisions of c,
// oldest first. What can be undone and who may undo it come first; the target is read last. The order of the checks
// is part of the contract: a request that breaks two rules hears of the first.
func (s *service) revertRefusal(ctx context.Context, c caseRow, history []ports.ModerationDecision,
	decision ports.ModerationDecision, callerID uuid.UUID, reverted bool) (*apierr.Error, error) {
	if decision.Actor != wire.ModerationActorModerator || !revertible(decision.Action) {
		return apierr.BusinessRulef(
			"Only an APPROVE, REJECT, HIDE, RESTORE or DISMISS decision of a moderator can be reverted"), nil
	}
	if decision.ModeratorID == nil || *decision.ModeratorID != callerID {
		admin, err := s.isAdmin(ctx, callerID)
		if err != nil {
			return nil, err
		}
		if !admin {
			return apierr.PermissionDeniedf("Only the deciding moderator or an admin can revert a decision"), nil
		}
	}
	if reverted {
		return apierr.BusinessRulef("The decision is already reverted"), nil
	}
	prior := decision.Prior
	if prior == nil {
		return apierr.BusinessRulef("The decision was taken before decisions could be reverted"), nil
	}
	if s.clock.Now().After(s.revertibleUntil(decision)) {
		return apierr.BusinessRulef("The revert window has passed"), nil
	}
	if history[len(history)-1].ID != decision.ID {
		return apierr.BusinessRulef("Only the latest decision of a case can be reverted"), nil
	}
	target, err := s.targets.forType(c.TargetType)
	if err != nil {
		return nil, err
	}
	state, err := target.State(ctx, c.TargetID)
	if err != nil {
		return nil, err
	}
	if state == nil {
		return apierr.BusinessRulef("The target was deleted since the decision"), nil
	}
	owner, err := target.OwnerID(ctx, c.TargetID)
	if err != nil {
		return nil, err
	}
	if owner == callerID {
		admin, err := s.isAdmin(ctx, callerID)
		if err != nil {
			return nil, err
		}
		if !admin {
			return apierr.PermissionDeniedf("Moderators cannot decide cases about their own content"), nil
		}
	}
	open, err := s.store.findOpen(ctx, c.TargetType, c.TargetID)
	if err != nil {
		return nil, err
	}
	if open != nil {
		return apierr.BusinessRulef("Another case for the target is open"), nil
	}
	left, err := prior.Target.After(decision.Action, decision)
	if err != nil || !state.Equal(left) {
		// A prior the action refuses cannot be what the decision found: the target changed in a way no decision
		// explains.
		return apierr.BusinessRulef("The target changed since the decision"), nil
	}
	return nil, nil
}

// recordNotice queues the author's notice of decision on the target of c, due at dueAt, when the decision changed
// something for them. Only a rejection carries the note: the author sees it as `reviewNote` anyway, while the notes
// of other decisions are for moderators.
func (s *service) recordNotice(ctx context.Context, c caseRow, recipientID uuid.UUID, d ports.ModerationDecision,
	dueAt time.Time) error {
	var prior *ports.TargetState
	if d.Prior != nil {
		prior = &d.Prior.Target
	}
	outcome, ok := outcomeOf(d.Action, prior)
	if !ok {
		return nil
	}
	var note *string
	if outcome == wire.ModerationOutcomeRejected {
		note = d.Note
	}
	return s.store.insertNotice(ctx, noticeRow{
		DecisionID: d.ID, RecipientID: recipientID, TargetType: c.TargetType, TargetID: c.TargetID, Outcome: outcome,
		Note: note, DecidedAt: d.CreatedAt, DueAt: dueAt,
	})
}

// describe is the target of c as viewerID sees it; nil for a deleted target of a closed case. An open case about a
// target that is gone is an error.
func (s *service) describe(ctx context.Context, c caseRow, viewerID uuid.UUID) (wire.ModerationCaseTarget, error) {
	target, err := s.targets.forType(c.TargetType)
	if err != nil {
		return nil, err
	}
	described, err := target.Describe(ctx, c.TargetID, viewerID)
	if err != nil {
		if isNotFound(err) && c.Status != wire.ModerationCaseStatusOpen {
			return nil, nil
		}
		return nil, err
	}
	return described, nil
}

// toDto is c with its history as viewerID sees it: the reverted decisions marked, and the latest one revertible
// while viewerID may still revert it.
func (s *service) toDto(ctx context.Context, c caseRow, viewerID uuid.UUID) (wire.ModerationCase, error) {
	history, err := s.store.decisionsOf(ctx, c.ID)
	if err != nil {
		return wire.ModerationCase{}, err
	}
	revertedAt := map[uuid.UUID]time.Time{}
	if len(history) > 0 {
		ids := make([]uuid.UUID, len(history))
		for i, d := range history {
			ids[i] = d.ID
		}
		if revertedAt, err = s.store.revertsOf(ctx, ids); err != nil {
			return wire.ModerationCase{}, err
		}
	}
	// Only a resolved case can have a revertible decision: it is the latest one, and it resolved the case.
	revertibleID := uuid.Nil
	if len(history) > 0 && c.Status == wire.ModerationCaseStatusResolved {
		last := history[len(history)-1]
		_, reverted := revertedAt[last.ID]
		refusal, err := s.revertRefusal(ctx, c, history, last, viewerID, reverted)
		if err != nil {
			return wire.ModerationCase{}, err
		}
		if refusal == nil {
			revertibleID = last.ID
		}
	}
	target, err := s.describe(ctx, c, viewerID)
	if err != nil {
		return wire.ModerationCase{}, err
	}
	decisions := make([]wire.ModerationDecision, len(history))
	for i, d := range history {
		dto := decisionDto(d)
		if at, ok := revertedAt[d.ID]; ok {
			dto.RevertedAt = instantPtr(&at)
		}
		if d.ID == revertibleID {
			until := s.revertibleUntil(d)
			dto.RevertibleUntil = instantPtr(&until)
		}
		decisions[i] = dto
	}
	return wire.ModerationCase{
		ID: c.ID, TargetType: c.TargetType, Status: c.Status, Reason: c.Reason, OpenedAt: instant(c.OpenedAt),
		Target: wire.NewModerationCaseTargetBox(target), Decisions: decisions,
	}, nil
}

func decisionDto(d ports.ModerationDecision) wire.ModerationDecision {
	var restriction *wire.RestrictionRequest
	if d.RestrictionCapability != nil {
		restriction = &wire.RestrictionRequest{Capability: *d.RestrictionCapability, Days: d.RestrictionDays}
	}
	return wire.ModerationDecision{
		ID: d.ID, ModeratorID: d.ModeratorID, Action: d.Action, Note: d.Note, Restriction: restriction,
		CreatedAt: instant(d.CreatedAt), Actor: d.Actor, FlowID: d.FlowID,
	}
}
