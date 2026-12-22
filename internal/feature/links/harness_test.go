package links

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	testSubject = int64(42)
	testPeriod  = "2026-1"
)

var testNow = time.Date(2026, 9, 22, 9, 0, 0, 0, time.UTC)

// world stands in for the ports of users, schedule, ISU and moderation: users are real rows (the links tables
// reference them) mirrored in memory, flows and ISU members are in memory, and moderation keeps its cases, reports and
// restrictions in memory while it applies its decisions through the real target, as ModerationService does.
type world struct {
	t     testing.TB
	db    *db.DB
	clock *clock.Fake
	m     *Module

	mu      sync.Mutex
	users   map[uuid.UUID]*ports.User
	nextISU int
	// flows are the uploaded schedule flows by user, subject and period.
	flows map[flowKey][]ports.SubjectFlow
	// members are the ISU flow members.
	members map[int64]map[uuid.UUID]bool
	kicks   int

	policy       wire.ModerationPolicy
	cases        []*fakeCase
	decisions    []ports.ModerationDecision
	reports      []*fakeReport
	restrictions map[uuid.UUID][]wire.RestrictionCapability
	moderator    uuid.UUID
}

type flowKey struct {
	user    uuid.UUID
	subject int64
	period  string
}

type fakeCase struct {
	ID       uuid.UUID
	TargetID uuid.UUID
	Reason   wire.ModerationCaseReason
	Status   string
}

type fakeReport struct {
	TargetID  uuid.UUID
	Reporter  uuid.UUID
	Reason    wire.ReportReason
	Comment   *string
	Dismissed *uuid.UUID
}

func newWorld(t testing.TB) *world {
	w := &world{t: t, db: pgtest.New(t), clock: clock.At(testNow), users: map[uuid.UUID]*ports.User{}, nextISU: 962000,
		flows: map[flowKey][]ports.SubjectFlow{}, members: map[int64]map[uuid.UUID]bool{},
		restrictions: map[uuid.UUID][]wire.RestrictionCapability{}}
	w.policy.SetDefaults()
	w.m = New(w.deps())
	w.m.s.fetchMatch = func(context.Context, string, []matchFlow, []ports.FlowMember) []wire.LinkMatchOption {
		t.Fatal("unexpected external workbook read")
		return nil
	}
	w.moderator = w.user().ID
	return w
}

func (w *world) deps() Deps {
	return Deps{DB: w.db, Clock: w.clock, Users: w, Locker: w, Privacy: w, Flows: flowsOf{w}, Readers: readersOf{w},
		Kick: kickOf{w}, Cases: w, Reports: reportsOf{w}, Restrictions: restrictionsOf{w}, Policies: w}
}

func (w *world) ctx() context.Context { return context.Background() }

// user adds a user with the next ISU number.
func (w *world) user() *ports.User {
	w.mu.Lock()
	w.nextISU++
	isu := w.nextISU
	w.mu.Unlock()
	name := "Synthetic user"
	u := &ports.User{ID: uuid.New(), ISU: isu, Name: &name, Groups: []wire.GroupData{}, CreatedAt: testNow}
	if _, err := w.db.Pool().Exec(w.ctx(), `INSERT INTO users (id, isu, name, created_at) VALUES ($1, $2, $3, $4)`,
		u.ID, u.ISU, name, testNow); err != nil {
		w.t.Fatal(err)
	}
	w.mu.Lock()
	w.users[u.ID] = u
	w.mu.Unlock()
	return u
}

// flow puts the flow into the user's uploaded schedule and, unless scheduleOnly, the user into its ISU members.
func (w *world) flow(u *ports.User, flowID int64, typeID int, group string, period string, scheduleOnly bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	key := flowKey{u.ID, testSubject, period}
	depth := 1
	for _, c := range group {
		if c == '.' {
			depth++
		}
	}
	w.flows[key] = append(w.flows[key], ports.SubjectFlow{FlowID: flowID, GroupName: group, TypeID: typeID, Depth: depth})
	if !scheduleOnly {
		if w.members[flowID] == nil {
			w.members[flowID] = map[uuid.UUID]bool{}
		}
		w.members[flowID][u.ID] = true
	}
}

func (w *world) practice(u *ports.User, flowID int64) *ports.User {
	w.flow(u, flowID, 3, "P3119", testPeriod, false)
	return u
}

func (w *world) lecture(u *ports.User, flowID int64, group string) *ports.User {
	w.flow(u, flowID, 1, group, testPeriod, false)
	return u
}

// Users, Locker and Privacy.

func (w *world) FindByID(_ context.Context, id uuid.UUID) (*ports.User, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	u := w.users[id]
	if u == nil {
		return nil, nil
	}
	c := *u
	return &c, nil
}

func (w *world) LockByID(ctx context.Context, id uuid.UUID) (bool, error) {
	if err := db.MustTx(ctx); err != nil {
		return false, err
	}
	var got uuid.UUID
	err := w.db.Q(ctx).QueryRow(ctx, `SELECT id FROM users WHERE id = $1 FOR UPDATE`, id).Scan(&got)
	if err != nil {
		return false, nil
	}
	return true, nil
}

func (w *world) UserDataFor(_ context.Context, _, owner ports.User) (wire.UserData, error) {
	return wire.UserData{ISU: owner.ISU, Name: *owner.Name, Groups: []wire.GroupData{}}, nil
}

// Schedule and ISU.

type flowsOf struct{ w *world }

func (f flowsOf) FlowsOf(_ context.Context, userID uuid.UUID, subjectID int64, periodKey string) ([]ports.SubjectFlow, error) {
	f.w.mu.Lock()
	defer f.w.mu.Unlock()
	return slices.Clone(f.w.flows[flowKey{userID, subjectID, periodKey}]), nil
}

func (f flowsOf) IsMember(ctx context.Context, userID uuid.UUID, subjectID int64, periodKey string, flowID int64) (bool, error) {
	flows, _ := f.FlowsOf(ctx, userID, subjectID, periodKey)
	return slices.ContainsFunc(flows, func(s ports.SubjectFlow) bool { return s.FlowID == flowID }), nil
}

func (f flowsOf) StudentsOf(_ context.Context, subjectID int64, periodKey string) ([]ports.FlowMember, error) {
	f.w.mu.Lock()
	defer f.w.mu.Unlock()
	var out []ports.FlowMember
	for key := range f.w.flows {
		if key.subject == subjectID && key.period == periodKey {
			out = append(out, ports.FlowMember{ISU: f.w.users[key.user].ISU})
		}
	}
	return out, nil
}

type readersOf struct{ w *world }

func (r readersOf) IsMember(_ context.Context, userID uuid.UUID, flowID int64) (bool, error) {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	return r.w.members[flowID][userID], nil
}

func (r readersOf) MatchMembers(ctx context.Context, userID uuid.UUID, flowIDs []int64) (map[int64][]ports.FlowMember, error) {
	if db.Active(ctx) {
		return nil, errors.New("reader in transaction")
	}
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	out := map[int64][]ports.FlowMember{}
	for _, id := range flowIDs {
		if r.w.members[id][userID] {
			for member := range r.w.members[id] {
				out[id] = append(out[id], ports.FlowMember{ISU: r.w.users[member].ISU})
			}
		}
	}
	return out, nil
}

type kickOf struct{ w *world }

func (k kickOf) Kick(context.Context) error {
	k.w.mu.Lock()
	defer k.w.mu.Unlock()
	k.w.kicks++
	return nil
}

// Moderation: cases, decisions, policies.

func (w *world) Policy(context.Context, wire.ModerationTargetType) (wire.ModerationPolicy, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.policy, nil
}

func (w *world) Lock(ctx context.Context, _ wire.ModerationTargetType) error { return db.MustTx(ctx) }

func (w *world) openCase(targetID uuid.UUID) *fakeCase {
	for _, c := range w.cases {
		if c.TargetID == targetID && c.Status == "OPEN" {
			return c
		}
	}
	return nil
}

func (w *world) OpenCase(ctx context.Context, _ wire.ModerationTargetType, targetID uuid.UUID,
	reason wire.ModerationCaseReason) (uuid.UUID, error) {
	if err := db.MustTx(ctx); err != nil {
		return uuid.Nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if c := w.openCase(targetID); c != nil {
		return c.ID, nil
	}
	c := &fakeCase{ID: uuid.New(), TargetID: targetID, Reason: reason, Status: "OPEN"}
	w.cases = append(w.cases, c)
	return c.ID, nil
}

func (w *world) ApproveByPolicy(ctx context.Context, _ wire.ModerationTargetType, targetID uuid.UUID) (ports.ModerationDecision, error) {
	if err := db.MustTx(ctx); err != nil {
		return ports.ModerationDecision{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	c := &fakeCase{ID: uuid.New(), TargetID: targetID, Reason: wire.ModerationCaseReasonSubmission, Status: "RESOLVED"}
	w.cases = append(w.cases, c)
	d := ports.ModerationDecision{ID: uuid.New(), CaseID: c.ID, CaseTargetType: targetType, CaseTargetID: targetID,
		Action: wire.ModerationActionApprove, CreatedAt: w.clock.Now(), Actor: wire.ModerationActorPolicy}
	w.decisions = append(w.decisions, d)
	return d, nil
}

func (w *world) ApproveOpenByPolicy(ctx context.Context, _ wire.ModerationTargetType, targetID uuid.UUID,
	note string) (bool, error) {
	w.mu.Lock()
	c := w.openCase(targetID)
	w.mu.Unlock()
	if c == nil || c.Reason != wire.ModerationCaseReasonSubmission {
		return false, nil
	}
	target := w.m.Target()
	if ok, err := target.CanAutoApprove(ctx, targetID); err != nil || !ok {
		return false, err
	}
	d := ports.ModerationDecision{ID: uuid.New(), CaseID: c.ID, CaseTargetType: targetType, CaseTargetID: targetID,
		Action: wire.ModerationActionApprove, Note: &note, CreatedAt: w.clock.Now(), Actor: wire.ModerationActorPolicy}
	if err := target.Apply(ctx, wire.ModerationActionApprove, targetID, d); err != nil {
		return false, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	c.Status = "RESOLVED"
	w.decisions = append(w.decisions, d)
	return true, nil
}

func (w *world) Withdraw(ctx context.Context, _ wire.ModerationTargetType, targetID uuid.UUID, _ *ports.ModerationDecision) error {
	if err := db.MustTx(ctx); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if c := w.openCase(targetID); c != nil {
		c.Status = "WITHDRAWN"
	}
	return nil
}

func (w *world) DecidableCases(_ context.Context, _ wire.ModerationTargetType, targetIDs []uuid.UUID) (map[uuid.UUID]uuid.UUID, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := map[uuid.UUID]uuid.UUID{}
	for _, c := range w.cases {
		if slices.Contains(targetIDs, c.TargetID) && c.Status != "WITHDRAWN" {
			out[c.TargetID] = c.ID
		}
	}
	return out, nil
}

// decide is a moderator's decision on the open case of targetID, as ModerationService.decide takes it: the approval
// flow first, the prior state, then the target applies it in the same tx.
func (w *world) decide(targetID uuid.UUID, action wire.ModerationAction, note *string, flowID *int64) (ports.ModerationDecision, error) {
	w.mu.Lock()
	c := w.openCase(targetID)
	w.mu.Unlock()
	if c == nil {
		return ports.ModerationDecision{}, errors.New("no open case")
	}
	var d ports.ModerationDecision
	err := w.db.InTx(w.ctx(), func(ctx context.Context) error {
		target := w.m.Target()
		var flow *int64
		if flowID != nil {
			if action != wire.ModerationActionApprove {
				return apierr.InvalidRequestDataf("A flow can be chosen only with APPROVE")
			}
			var err error
			if flow, err = target.ApprovalFlow(ctx, targetID, *flowID); err != nil {
				return err
			}
		}
		state, err := target.State(ctx, targetID)
		if err != nil {
			return err
		}
		moderator := w.moderator
		d = ports.ModerationDecision{ID: uuid.New(), CaseID: c.ID, CaseTargetType: targetType, CaseTargetID: targetID,
			ModeratorID: &moderator, Action: action, Note: note, CreatedAt: w.clock.Now(),
			Actor: wire.ModerationActorModerator, Prior: &ports.DecisionPrior{Target: *state}, FlowID: flow}
		return target.Apply(ctx, action, targetID, d)
	})
	if err != nil {
		return d, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if action != wire.ModerationActionHideAllByUser && action != wire.ModerationActionRestrictUser {
		c.Status = "RESOLVED"
	}
	w.decisions = append(w.decisions, d)
	return d, nil
}

// revert undoes decision d and reopens its case.
func (w *world) revert(d ports.ModerationDecision) error {
	err := w.db.InTx(w.ctx(), func(ctx context.Context) error {
		return w.m.Target().Revert(ctx, d.CaseTargetID, d)
	})
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range w.cases {
		if c.ID == d.CaseID {
			c.Status = "OPEN"
		}
	}
	return nil
}

func (w *world) caseOf(targetID uuid.UUID) *fakeCase {
	w.mu.Lock()
	defer w.mu.Unlock()
	var last *fakeCase
	for _, c := range w.cases {
		if c.TargetID == targetID {
			last = c
		}
	}
	return last
}

func (w *world) openCaseOf(targetID uuid.UUID) *fakeCase {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.openCase(targetID)
}

// Reports.

type reportsOf struct{ w *world }

func (r reportsOf) Report(ctx context.Context, reporterID uuid.UUID, _ wire.ModerationTargetType, targetID uuid.UUID,
	req wire.ModerationReportRequest) ([]wire.ModerationReport, error) {
	if err := (restrictionsOf{r.w}).Require(ctx, reporterID, wire.RestrictionCapabilityReport); err != nil {
		return nil, err
	}
	if ok, err := r.w.m.Target().IsReportable(ctx, targetID, reporterID); err != nil || !ok {
		if err == nil {
			err = apierr.NotFoundf("Report target not found")
		}
		return nil, err
	}
	r.w.mu.Lock()
	r.w.reports = append(r.w.reports, &fakeReport{TargetID: targetID, Reporter: reporterID, Reason: req.Reason, Comment: req.Comment})
	count := 0
	for _, rep := range r.w.reports {
		if rep.TargetID == targetID && rep.Dismissed == nil {
			count++
		}
	}
	threshold := r.w.policy.ReportThreshold
	r.w.mu.Unlock()
	if count >= threshold {
		if _, err := r.w.OpenCase(ctx, targetType, targetID, wire.ModerationCaseReasonReports); err != nil {
			return nil, err
		}
	}
	return r.ActiveFor(ctx, targetType, targetID)
}

func (r reportsOf) DismissAll(_ context.Context, d ports.ModerationDecision) error {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	for _, rep := range r.w.reports {
		if rep.TargetID == d.CaseTargetID && rep.Dismissed == nil {
			id := d.ID
			rep.Dismissed = &id
		}
	}
	return nil
}

func (r reportsOf) RestoreDismissedBy(_ context.Context, d ports.ModerationDecision) error {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	for _, rep := range r.w.reports {
		if rep.Dismissed != nil && *rep.Dismissed == d.ID {
			rep.Dismissed = nil
		}
	}
	return nil
}

func (r reportsOf) DeleteAllFor(_ context.Context, _ wire.ModerationTargetType, targetID uuid.UUID) error {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	r.w.reports = slices.DeleteFunc(r.w.reports, func(rep *fakeReport) bool { return rep.TargetID == targetID })
	return nil
}

func (r reportsOf) ActiveFor(_ context.Context, _ wire.ModerationTargetType, targetID uuid.UUID) ([]wire.ModerationReport, error) {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	out := []wire.ModerationReport{}
	for _, rep := range r.w.reports {
		if rep.TargetID == targetID && rep.Dismissed == nil {
			out = append(out, wire.ModerationReport{Reason: rep.Reason, Comment: rep.Comment, CreatedAt: jsonx.NewInstant(testNow)})
		}
	}
	return out, nil
}

func (r reportsOf) DismissedCountOf(_ context.Context, reporterID uuid.UUID) (int64, error) {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	var n int64
	for _, rep := range r.w.reports {
		if rep.Reporter == reporterID && rep.Dismissed != nil {
			n++
		}
	}
	return n, nil
}

func (r reportsOf) HasReported(_ context.Context, _ wire.ModerationTargetType, targetID, reporterID uuid.UUID) (bool, error) {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	return slices.ContainsFunc(r.w.reports, func(rep *fakeReport) bool {
		return rep.TargetID == targetID && rep.Reporter == reporterID
	}), nil
}

func (r reportsOf) ReportedTargetIDs(ctx context.Context, tt wire.ModerationTargetType, targetIDs []uuid.UUID,
	reporterID uuid.UUID) ([]uuid.UUID, error) {
	var out []uuid.UUID
	for _, id := range targetIDs {
		if ok, _ := r.HasReported(ctx, tt, id, reporterID); ok {
			out = append(out, id)
		}
	}
	return out, nil
}

// Restrictions.

type restrictionsOf struct{ w *world }

func (r restrictionsOf) ActiveFor(_ context.Context, userID uuid.UUID) ([]wire.UserRestriction, error) {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	out := []wire.UserRestriction{}
	for _, c := range r.w.restrictions[userID] {
		out = append(out, wire.UserRestriction{ID: uuid.New(), Capability: c, Reason: "Rules", StartsAt: jsonx.NewInstant(testNow)})
	}
	return out, nil
}

func (r restrictionsOf) Require(_ context.Context, userID uuid.UUID, capability wire.RestrictionCapability) error {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	for _, c := range r.w.restrictions[userID] {
		if c == capability || c == wire.RestrictionCapabilityAll {
			return apierr.RestrictedBy(string(c), nil, "Restricted")
		}
	}
	return nil
}

func (w *world) restrict(u *ports.User, capability wire.RestrictionCapability) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.restrictions[u.ID] = append(w.restrictions[u.ID], capability)
}

func (w *world) setPolicy(f func(p *wire.ModerationPolicy)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f(&w.policy)
}
