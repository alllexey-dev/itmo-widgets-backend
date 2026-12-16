package moderation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// fixture is the module on a fresh database with fake users and two fake targets, one per type, whose rows live in
// a table of the test database so that they commit and roll back with moderation's own.
type fixture struct {
	d      *db.DB
	clock  *testclock.Fake
	m      *Module
	s      *service
	users  *fakeUsers
	links  *fakeTarget
	review *fakeTarget
	push   *fakePush
	names  *fakeNames
	nextID int
}

var start = time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)

const window = 10 * time.Minute

func setup(t *testing.T) *fixture {
	t.Helper()
	d := pgtest.New(t)
	ctx := context.Background()
	if _, err := d.Q(ctx).Exec(ctx, `CREATE TABLE test_targets (
		id uuid PRIMARY KEY,
		target_type text NOT NULL,
		owner_id uuid NOT NULL,
		status text NOT NULL,
		decided_at timestamptz,
		note text,
		hidden_at timestamptz,
		edited_at timestamptz NOT NULL,
		flow_id bigint,
		teacher_isu integer NOT NULL DEFAULT 0,
		reportable boolean NOT NULL DEFAULT true,
		auto_approve boolean NOT NULL DEFAULT true
	)`); err != nil {
		t.Fatal(err)
	}
	f := &fixture{d: d, clock: testclock.At(start), users: &fakeUsers{d: d, groups: map[uuid.UUID][]ports.UserGroupRow{}},
		push: &fakePush{}, names: &fakeNames{names: map[int]string{}}, nextID: 967100}
	f.m = New(Deps{DB: d, Clock: f.clock, Log: slog.New(slog.DiscardHandler), RevertWindow: window, Users: f.users,
		Locker: f.users, Roles: f.users, UserAdmin: f.users, Push: f.push, TeacherNames: f.names})
	f.s = f.m.svc
	f.links = &fakeTarget{typ: wire.ModerationTargetTypeSubjectResource, d: d, reports: f.m.Reports(), cases: f.m.Cases()}
	f.review = &fakeTarget{typ: wire.ModerationTargetTypeTeacherReview, d: d, reports: f.m.Reports(), cases: f.m.Cases()}
	f.m.Registry().Register(f.links)
	f.m.Registry().Register(f.review)
	return f
}

func (f *fixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	if _, err := f.d.Q(ctx).Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
}

// user is a new user with roles; its ISU is the next of a made-up range.
func (f *fixture) user(t *testing.T, roles ...wire.UserRole) uuid.UUID {
	t.Helper()
	f.nextID++
	return f.userWithISU(t, f.nextID, roles...)
}

func (f *fixture) userWithISU(t *testing.T, isu int, roles ...wire.UserRole) uuid.UUID {
	t.Helper()
	id := uuid.New()
	f.exec(t, `INSERT INTO users (id, isu, name, created_at) VALUES ($1, $2, $3, $4)`, id, isu,
		fmt.Sprintf("Synthetic User %d", isu), start)
	for _, r := range roles {
		f.grant(t, id, r)
	}
	return id
}

func (f *fixture) grant(t *testing.T, id uuid.UUID, role wire.UserRole) {
	t.Helper()
	f.exec(t, `INSERT INTO user_roles (user_id, role, granted_at) VALUES ($1, $2, $3)`, id, role, start)
}

func (f *fixture) revoke(t *testing.T, id uuid.UUID, role wire.UserRole) {
	t.Helper()
	f.exec(t, `DELETE FROM user_roles WHERE user_id = $1 AND role = $2`, id, role)
}

// later moves the clock a minute on.
func (f *fixture) later() { f.clock.Advance(time.Minute) }

func (f *fixture) target(typ wire.ModerationTargetType) *fakeTarget {
	if typ == wire.ModerationTargetTypeTeacherReview {
		return f.review
	}
	return f.links
}

// submit is a new pending target of owner with its open SUBMISSION case; the target's id and the case's.
func (f *fixture) submit(t *testing.T, target *fakeTarget, owner uuid.UUID) (uuid.UUID, uuid.UUID) {
	t.Helper()
	id := target.add(t, owner, ports.TargetRevisionPending)
	c, err := f.s.openCase(context.Background(), target.typ, id, wire.ModerationCaseReasonSubmission)
	if err != nil {
		t.Fatal(err)
	}
	return id, c
}

func (f *fixture) decide(t *testing.T, caller, caseID uuid.UUID, action wire.ModerationAction) wire.ModerationCase {
	t.Helper()
	return f.decideWith(t, caller, caseID, wire.ModerationDecisionRequest{Action: action})
}

func (f *fixture) decideWith(t *testing.T, caller, caseID uuid.UUID, r wire.ModerationDecisionRequest) wire.ModerationCase {
	t.Helper()
	out, err := f.s.decide(context.Background(), caller, caseID, r)
	if err != nil {
		t.Fatalf("decide %s: %v", r.Action, err)
	}
	return out
}

func (f *fixture) report(t *testing.T, reporter uuid.UUID, target *fakeTarget, id uuid.UUID, reason wire.ReportReason) {
	t.Helper()
	if _, err := f.s.report(context.Background(), reporter, target.typ, id,
		wire.ModerationReportRequest{Reason: reason}); err != nil {
		t.Fatalf("report: %v", err)
	}
}

func (f *fixture) openCaseOf(t *testing.T, typ wire.ModerationTargetType, id uuid.UUID) *caseRow {
	t.Helper()
	c, err := f.s.store.findOpen(context.Background(), typ, id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (f *fixture) caseRow(t *testing.T, id uuid.UUID) caseRow {
	t.Helper()
	c, err := f.s.store.caseByID(context.Background(), id)
	if err != nil || c == nil {
		t.Fatalf("case %s: %v", id, err)
	}
	return *c
}

// rows is every row of the given tables that the where clause selects, as text, to compare snapshots.
func (f *fixture) rows(t *testing.T, sql string, args ...any) string {
	t.Helper()
	ctx := context.Background()
	rows, err := f.d.Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	all, err := pgx.CollectRows(rows, pgx.RowToMap)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprint(all)
}

func (f *fixture) count(t *testing.T, sql string, args ...any) int64 {
	t.Helper()
	ctx := context.Background()
	var n int64
	if err := f.d.Q(ctx).QueryRow(ctx, sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// wantError fails unless err is the API error of code and message.
func wantError(t *testing.T, err error, code apierr.Code, message string) {
	t.Helper()
	var e *apierr.Error
	if !errors.As(err, &e) {
		t.Fatalf("want %s %q, got %v", code, message, err)
	}
	if e.Code != code || e.Message != message {
		t.Fatalf("want %s %q, got %s %q", code, message, e.Code, e.Message)
	}
}

func ptr[T any](v T) *T { return &v }

// fakeUsers reads the users and user_roles tables; groups are set by the test.
type fakeUsers struct {
	d      *db.DB
	mu     sync.Mutex
	groups map[uuid.UUID][]ports.UserGroupRow
}

func (u *fakeUsers) find(ctx context.Context, where string, arg any) (*ports.User, error) {
	var user ports.User
	err := u.d.Q(ctx).QueryRow(ctx, `SELECT id, isu, name, created_at FROM users WHERE `+where, arg).
		Scan(&user.ID, &user.ISU, &user.Name, &user.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &user, err
}

func (u *fakeUsers) FindByID(ctx context.Context, id uuid.UUID) (*ports.User, error) {
	return u.find(ctx, "id = $1", id)
}

func (u *fakeUsers) FindByISU(ctx context.Context, isu int) (*ports.User, error) {
	return u.find(ctx, "isu = $1", isu)
}

func (u *fakeUsers) LockByID(ctx context.Context, id uuid.UUID) (bool, error) {
	var got uuid.UUID
	err := u.d.Q(ctx).QueryRow(ctx, `SELECT id FROM users WHERE id = $1 FOR UPDATE`, id).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (u *fakeUsers) RolesOf(ctx context.Context, id uuid.UUID) ([]wire.UserRole, error) {
	rows, err := u.d.Q(ctx).Query(ctx, `SELECT role FROM user_roles WHERE user_id = $1 ORDER BY role`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[wire.UserRole])
}

func (u *fakeUsers) RequireModerator(ctx context.Context, id uuid.UUID) error {
	roles, err := u.RolesOf(ctx, id)
	if err != nil {
		return err
	}
	if len(roles) == 0 {
		return apierr.PermissionDeniedf("Moderator role required")
	}
	return nil
}

func (u *fakeUsers) RequireAdmin(ctx context.Context, id uuid.UUID) error {
	roles, err := u.RolesOf(ctx, id)
	if err != nil {
		return err
	}
	if !hasRole(roles, wire.UserRoleAdmin) {
		return apierr.PermissionDeniedf("Admin role required")
	}
	return nil
}

func (u *fakeUsers) SummaryRows(ctx context.Context, ids []uuid.UUID) ([]ports.UserSummaryRow, error) {
	rows, err := u.d.Q(ctx).Query(ctx,
		`SELECT id, isu, name, picture_url, created_at FROM users WHERE id = ANY($1) ORDER BY isu`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.UserSummaryRow, error) {
		var r ports.UserSummaryRow
		err := row.Scan(&r.ID, &r.ISU, &r.Name, &r.PictureURL, &r.CreatedAt)
		return r, err
	})
}

func (u *fakeUsers) GroupRows(_ context.Context, ids []uuid.UUID) ([]ports.UserGroupRow, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []ports.UserGroupRow
	for _, id := range ids {
		out = append(out, u.groups[id]...)
	}
	return out, nil
}

// fakeTarget is a target whose state is a row of test_targets: decisions move it by TargetState.After, DISMISS
// dismisses the reports and HIDE_ALL_BY_USER hides the owner's targets and withdraws their other cases, as the links
// and reviews targets do.
type fakeTarget struct {
	typ     wire.ModerationTargetType
	d       *db.DB
	reports ports.Reports
	cases   ports.ModerationCases

	// subjects, when set, are the notice subjects instead of the made-up ones.
	subjects map[uuid.UUID]ports.NoticeSubject

	mu       sync.Mutex
	applied  []wire.ModerationAction
	reverted []uuid.UUID
}

func (f *fakeTarget) add(t *testing.T, owner uuid.UUID, status ports.TargetRevisionStatus) uuid.UUID {
	t.Helper()
	id := uuid.New()
	ctx := context.Background()
	if _, err := f.d.Q(ctx).Exec(ctx, `INSERT INTO test_targets (id, target_type, owner_id, status, edited_at, teacher_isu)
		VALUES ($1, $2, $3, $4, $5, 142415)`, id, f.typ, owner, status, start); err != nil {
		t.Fatal(err)
	}
	return id
}

// edit is the owner's change of the target.
func (f *fakeTarget) edit(t *testing.T, id uuid.UUID, at time.Time) {
	t.Helper()
	ctx := context.Background()
	if _, err := f.d.Q(ctx).Exec(ctx, `UPDATE test_targets SET edited_at = $2 WHERE id = $1`, id, at); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeTarget) delete(t *testing.T, id uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	if _, err := f.d.Q(ctx).Exec(ctx, `DELETE FROM test_targets WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeTarget) set(t *testing.T, id uuid.UUID, column string, value any) {
	t.Helper()
	ctx := context.Background()
	if _, err := f.d.Q(ctx).Exec(ctx, `UPDATE test_targets SET `+column+` = $2 WHERE id = $1`, id, value); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeTarget) appliedActions() []wire.ModerationAction {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]wire.ModerationAction(nil), f.applied...)
}

func (f *fakeTarget) TargetType() wire.ModerationTargetType { return f.typ }

func (f *fakeTarget) OwnerID(ctx context.Context, id uuid.UUID) (uuid.UUID, error) {
	var owner uuid.UUID
	err := f.d.Q(ctx).QueryRow(ctx, `SELECT owner_id FROM test_targets WHERE id = $1`, id).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, apierr.NotFoundf("Subject link not found")
	}
	return owner, err
}

func (f *fakeTarget) IsReportable(ctx context.Context, id, _ uuid.UUID) (bool, error) {
	var ok bool
	err := f.d.Q(ctx).QueryRow(ctx, `SELECT reportable FROM test_targets WHERE id = $1`, id).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return ok, err
}

func (f *fakeTarget) State(ctx context.Context, id uuid.UUID) (*ports.TargetState, error) {
	var s ports.TargetState
	err := f.d.Q(ctx).QueryRow(ctx, `SELECT status, decided_at, note, hidden_at, edited_at, flow_id FROM test_targets
		WHERE id = $1`, id).Scan(&s.RevisionStatus, &s.DecidedAt, &s.Note, &s.HiddenAt, &s.EditedAt, &s.FlowID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &s, err
}

func (f *fakeTarget) write(ctx context.Context, id uuid.UUID, s ports.TargetState) error {
	_, err := f.d.Q(ctx).Exec(ctx, `UPDATE test_targets SET status = $2, decided_at = $3, note = $4, hidden_at = $5,
		flow_id = $6 WHERE id = $1`, id, s.RevisionStatus, s.DecidedAt, s.Note, s.HiddenAt, s.FlowID)
	return err
}

func (f *fakeTarget) Apply(ctx context.Context, action wire.ModerationAction, id uuid.UUID,
	decision ports.ModerationDecision) error {
	f.mu.Lock()
	f.applied = append(f.applied, action)
	f.mu.Unlock()
	switch action {
	case wire.ModerationActionApprove, wire.ModerationActionReject, wire.ModerationActionHide,
		wire.ModerationActionRestore:
		s, err := f.State(ctx, id)
		if err != nil || s == nil {
			return err
		}
		next, err := s.After(action, decision)
		if err != nil {
			return err
		}
		if action != wire.ModerationActionApprove {
			if err := f.reports.DismissAll(ctx, decision); err != nil {
				return err
			}
		}
		return f.write(ctx, id, next)
	case wire.ModerationActionDismiss:
		return f.reports.DismissAll(ctx, decision)
	case wire.ModerationActionHideAllByUser:
		owner, err := f.OwnerID(ctx, id)
		if err != nil {
			return err
		}
		rows, err := f.d.Q(ctx).Query(ctx, `UPDATE test_targets SET hidden_at = COALESCE(hidden_at, $2)
			WHERE owner_id = $1 AND target_type = $3 RETURNING id`, owner, decision.CreatedAt, f.typ)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, other := range ids {
			if other == id {
				continue
			}
			if err := f.cases.Withdraw(ctx, f.typ, other, &decision); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *fakeTarget) ApprovalFlow(ctx context.Context, id uuid.UUID, flowID int64) (*int64, error) {
	if flowID <= 0 {
		return nil, apierr.InvalidRequestDataf("Unknown flow")
	}
	s, err := f.State(ctx, id)
	if err != nil {
		return nil, err
	}
	if s != nil && s.FlowID != nil && *s.FlowID == flowID {
		return nil, nil
	}
	return &flowID, nil
}

func (f *fakeTarget) Revert(ctx context.Context, id uuid.UUID, decision ports.ModerationDecision) error {
	f.mu.Lock()
	f.reverted = append(f.reverted, decision.ID)
	f.mu.Unlock()
	if err := f.write(ctx, id, decision.Prior.Target); err != nil {
		return err
	}
	return f.reports.RestoreDismissedBy(ctx, decision)
}

func (f *fakeTarget) CanAutoApprove(ctx context.Context, id uuid.UUID) (bool, error) {
	var ok bool
	err := f.d.Q(ctx).QueryRow(ctx, `SELECT auto_approve FROM test_targets WHERE id = $1`, id).Scan(&ok)
	return ok, err
}

func (f *fakeTarget) Describe(ctx context.Context, id, _ uuid.UUID) (wire.ModerationCaseTarget, error) {
	s, err := f.State(ctx, id)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, apierr.NotFoundf("Subject link not found")
	}
	if f.typ == wire.ModerationTargetTypeTeacherReview {
		return wire.TeacherReviewTarget{
			Revision: wire.TeacherReviewRevision{ID: id, Text: "Synthetic review", SubmittedAt: jsonx.NewInstant(start)},
			Review:   wire.ModeratedTeacherReview{ID: id, TeacherISU: 142415, Hidden: s.HiddenAt != nil},
		}, nil
	}
	return wire.SubjectLinkTarget{
		Revision: wire.SubjectLinkRevision{ID: id, URL: "https://example.org/materials", FlowID: s.FlowID,
			SubmittedAt: jsonx.NewInstant(start)},
	}, nil
}

func (f *fakeTarget) Summaries(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]ports.CaseTargetSummary, error) {
	out := map[uuid.UUID]ports.CaseTargetSummary{}
	for _, id := range ids {
		s, err := f.State(ctx, id)
		if err != nil {
			return nil, err
		}
		if s == nil {
			continue
		}
		owner, err := f.OwnerID(ctx, id)
		if err != nil {
			return nil, err
		}
		summary := ports.CaseTargetSummary{OwnerID: owner}
		if f.typ == wire.ModerationTargetTypeTeacherReview {
			summary.Review = &wire.AdminReviewSummary{ID: id, TeacherISU: 142415, Excerpt: "Synthetic review",
				Hidden: s.HiddenAt != nil}
		} else {
			summary.Revision = &wire.SubjectLinkRevision{ID: id, URL: "https://example.org/materials"}
			summary.Link = &wire.AdminLinkSummary{ID: id, SubjectID: 42, SubjectName: "Предмет", PeriodKey: "2026-1",
				Hidden: s.HiddenAt != nil}
		}
		out[id] = summary
	}
	return out, nil
}

func (f *fakeTarget) NoticeSubjects(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]ports.NoticeSubject, error) {
	if f.subjects != nil {
		return f.subjects, nil
	}
	out := map[uuid.UUID]ports.NoticeSubject{}
	for _, id := range ids {
		s, err := f.State(ctx, id)
		if err != nil {
			return nil, err
		}
		if s == nil {
			continue
		}
		if f.typ == wire.ModerationTargetTypeTeacherReview {
			out[id] = ports.NoticeSubject{Review: &ports.NoticeSubjectReview{ID: id, TeacherISU: 142415,
				SubjectTitle: ptr("Предмет")}}
		} else {
			out[id] = ports.NoticeSubject{Link: &ports.NoticeSubjectLink{ID: id, SubjectID: 42, SubjectName: "Предмет",
				PeriodKey: "2026-1", Title: ptr("Материалы"), Host: "example.org"}}
		}
	}
	return out, nil
}

// fakePush records the pushes; Err fails every one.
type fakePush struct {
	mu   sync.Mutex
	sent []sentPush
	Err  error
}

type sentPush struct {
	userID    uuid.UUID
	typ       string
	payload   any
	expiresAt time.Time
	alert     wire.PushAlert
}

func (p *fakePush) SendData(context.Context, uuid.UUID, wire.FcmPayload, time.Time, wire.PushAlert,
	map[string]string) error {
	return errors.New("unexpected SendData")
}

func (p *fakePush) SendTyped(_ context.Context, userID uuid.UUID, typ string, payload any, expiresAt time.Time,
	alert wire.PushAlert) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, sentPush{userID, typ, payload, expiresAt, alert})
	return p.Err
}

func (p *fakePush) all() []sentPush {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]sentPush(nil), p.sent...)
}

// fakeNames names the teachers it knows.
type fakeNames struct {
	mu    sync.Mutex
	names map[int]string
	calls int
}

func (n *fakeNames) Of(_ context.Context, isus []int) (map[int]string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls++
	out := map[int]string{}
	for _, isu := range isus {
		if name, ok := n.names[isu]; ok {
			out[isu] = name
		}
	}
	return out, nil
}
