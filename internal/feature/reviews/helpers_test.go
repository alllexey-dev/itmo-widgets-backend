package reviews

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	teacher      = 142415
	otherTeacher = 471029
	thirdTeacher = 471030
	text         = "Объясняет понятно, на вопросы отвечает подробно."
	otherText    = "Строгий, но справедливый; лабораторные принимает вовремя."
	thirdText    = "Лекции интересные, материалы выкладывает заранее."
)

// testNow is 01:30 in Moscow on September 23.
var testNow = time.Date(2026, 9, 22, 22, 30, 0, 0, time.UTC)

// env is the module on a real database with the ports of other features faked in memory: users, moderation (cases,
// reports, restrictions, policies), the Reviews copies on their real table, summaries, lessons, coaches and flows.
type env struct {
	t      *testing.T
	db     *db.DB
	clock  *clock.Fake
	m      *Module
	s      *service
	users  *people
	mod    *moderation
	limits *restrictions
	copies *copies
	sums   *summaries
	lesson *lessons
	coach  *isuSet
	flows  *isuSet
	kicks  atomic.Int32
	nextID atomic.Int64
}

func newEnv(t *testing.T) *env {
	t.Helper()
	d := pgtest.New(t)
	e := &env{t: t, db: d, clock: clock.At(testNow), users: &people{db: d, byID: map[uuid.UUID]ports.User{}},
		limits: &restrictions{by: map[uuid.UUID][]wire.RestrictionCapability{}}, copies: &copies{db: d},
		sums: &summaries{shown: map[int]*wire.TeacherSummary{}, levels: map[int]wire.SummaryLevel{}},
		lesson: &lessons{known: map[int64]bool{}, subjects: map[int64][]string{}, flows: map[int64][]int64{},
			recent: map[uuid.UUID][]int64{}},
		coach: &isuSet{set: map[int]bool{}}, flows: &isuSet{set: map[int]bool{}}}
	e.nextID.Store(965000)
	policy := wire.ModerationPolicy{}
	policy.SetDefaults()
	e.mod = &moderation{db: d, policy: policy, limits: e.limits}
	e.m = New(e.deps())
	e.s = e.m.svc
	e.mod.target = e.m.Target()
	return e
}

func (e *env) deps() Deps {
	return Deps{
		DB: e.db, Clock: e.clock, Users: e.users, Locker: e.users, Privacy: e.users, Cases: e.mod, Reports: e.mod,
		Restrictions: e.limits, Policies: e.mod, Copies: e.copies, Summaries: e.sums, Lessons: e.lesson,
		Coaches: e.coach, FlowTeachers: e.flows, Kick: kickFunc(func(context.Context) error { e.kicks.Add(1); return nil }),
	}
}

func (e *env) ctx() context.Context { return context.Background() }

// user adds a user with the next made-up ISU.
func (e *env) user() ports.User {
	e.t.Helper()
	return e.userWithISU(int(e.nextID.Add(1)))
}

func (e *env) userWithISU(isu int) ports.User {
	e.t.Helper()
	return e.users.add(e.t, isu)
}

type saveOpts struct {
	text      string
	subject   *string
	named     bool
	flows     []int64
	isu       int
	anonymous *bool
}

func (e *env) trySave(author ports.User, o saveOpts) (wire.TeacherReviewsResponse, error) {
	if o.text == "" {
		o.text = text
	}
	if o.isu == 0 {
		o.isu = teacher
	}
	return e.s.save(e.ctx(), author.ID, o.isu, wire.SaveTeacherReviewRequest{SubjectTitle: o.subject, Text: o.text,
		Anonymous: jsonx.StrictBool(!o.named), FlowIDs: o.flows})
}

func (e *env) save(author ports.User, o saveOpts) wire.TeacherReviewsResponse {
	e.t.Helper()
	r, err := e.trySave(author, o)
	if err != nil {
		e.t.Fatalf("save: %v", err)
	}
	return r
}

func (e *env) reviews(viewer ports.User, isu int) wire.TeacherReviewsResponse {
	e.t.Helper()
	r, err := e.s.reviews(e.ctx(), viewer.ID, isu)
	if err != nil {
		e.t.Fatalf("reviews: %v", err)
	}
	return r
}

func (e *env) vote(viewer ports.User, id uuid.UUID, value int) wire.TeacherReviewsResponse {
	e.t.Helper()
	r, err := e.s.vote(e.ctx(), viewer.ID, id, value)
	if err != nil {
		e.t.Fatalf("vote: %v", err)
	}
	return r
}

// published is a review of author with one approved revision.
func (e *env) published(author ports.User, txt string, isu int) uuid.UUID {
	e.t.Helper()
	id := e.save(author, saveOpts{text: txt, isu: isu}).Mine.ID
	e.decide(id, wire.ModerationActionApprove, nil)
	return id
}

// decide takes action on the open case of the review's pending revision.
func (e *env) decide(reviewID uuid.UUID, action wire.ModerationAction, note *string) {
	e.t.Helper()
	x, err := e.s.store.pending(e.ctx(), reviewID)
	if err != nil || x == nil {
		e.t.Fatalf("no pending revision: %v", err)
	}
	c := e.mod.open(x.ID)
	if c == nil {
		e.t.Fatal("no open case")
	}
	e.decideCase(c, action, note)
}

// decideCase is a moderator's decision on c, as ModerationService.decide takes it: under the type lock, through the
// target; an approval or rejection resolves the case.
func (e *env) decideCase(c *fakeCase, action wire.ModerationAction, note *string) {
	e.t.Helper()
	moderator := uuid.New()
	err := e.db.InTx(e.ctx(), func(ctx context.Context) error {
		if err := e.mod.Lock(ctx, targetType); err != nil {
			return err
		}
		return e.m.Target().Apply(ctx, action, c.target, ports.ModerationDecision{ID: uuid.New(), CaseID: c.id,
			CaseTargetType: targetType, CaseTargetID: c.target, ModeratorID: &moderator, Action: action, Note: note,
			CreatedAt: e.clock.Now(), Actor: wire.ModerationActorModerator})
	})
	if err != nil {
		e.t.Fatalf("decide %s: %v", action, err)
	}
	if action == wire.ModerationActionApprove || action == wire.ModerationActionReject {
		e.mod.setStatus(c, "RESOLVED")
	}
}

// copy inserts an active Reviews copy of the teacher.
func (e *env) copy(isu int, writtenOn *jsonx.LocalDate) uuid.UUID {
	e.t.Helper()
	id := uuid.New()
	var on *time.Time
	if writtenOn != nil {
		d := time.Date(writtenOn.Year, writtenOn.Month, writtenOn.Day, 0, 0, 0, 0, time.UTC)
		on = &d
	}
	if _, err := e.db.Pool().Exec(e.ctx(), `INSERT INTO external_teacher_reviews (id, provider, external_id, teacher_isu,
		teacher_name, date_raw, written_on, text, first_seen_at, last_seen_at) VALUES ($1, 'REVIEWS_WORK_GD', $2, $3,
		'Synthetic teacher', '', $4, 'Synthetic copied review', $5, $5)`, id, e.nextID.Add(1), isu, on, testNow); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.db.Pool().Exec(e.ctx(), sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) row(id uuid.UUID) review {
	e.t.Helper()
	r, err := e.s.store.reviewByID(e.ctx(), id)
	if err != nil || r == nil {
		e.t.Fatalf("review %s: %v", id, err)
	}
	return *r
}

func (e *env) pendingRevision(reviewID uuid.UUID) *revision {
	e.t.Helper()
	x, err := e.s.store.pending(e.ctx(), reviewID)
	if err != nil {
		e.t.Fatal(err)
	}
	return x
}

func (e *env) latestApproved(reviewID uuid.UUID) *revision {
	e.t.Helper()
	x, err := e.s.store.latestApproved(e.ctx(), reviewID)
	if err != nil {
		e.t.Fatal(err)
	}
	return x
}

func (e *env) flowsOf(reviewID uuid.UUID) []int64 {
	e.t.Helper()
	ids, err := e.s.store.flowIDs(e.ctx(), reviewID)
	if err != nil {
		e.t.Fatal(err)
	}
	return ids
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.db.Pool().QueryRow(e.ctx(), sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func code(t *testing.T, err error, want apierr.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want %s", want)
	}
	if got := apierr.From(err).Code; got != want {
		t.Fatalf("error %v, want %s", err, want)
	}
}

func ptr[T any](v T) *T { return &v }

func date(s string) jsonx.LocalDate {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return jsonx.DateOf(d)
}

type kickFunc func(context.Context) error

func (f kickFunc) Kick(ctx context.Context) error { return f(ctx) }

// people are users in memory, mirrored as users rows for the foreign keys; LockByID locks the real row.
type people struct {
	db   *db.DB
	mu   sync.Mutex
	byID map[uuid.UUID]ports.User
}

func (p *people) add(t testing.TB, isu int) ports.User {
	t.Helper()
	name := "Synthetic user " + strconv.Itoa(isu)
	u := ports.User{ID: uuid.New(), ISU: isu, Name: &name, Groups: []wire.GroupData{}}
	if _, err := p.db.Pool().Exec(context.Background(), `INSERT INTO users (id, isu, name) VALUES ($1, $2, $3)`,
		u.ID, isu, name); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.byID[u.ID] = u
	return u
}

func (p *people) User(_ context.Context, id uuid.UUID) (ports.User, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if u, ok := p.byID[id]; ok {
		return u, nil
	}
	return ports.User{}, apierr.NotFoundf("User not found")
}

func (p *people) UsersByISUs(_ context.Context, isus []int) ([]ports.User, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []ports.User
	for _, u := range p.byID {
		if slices.Contains(isus, u.ISU) {
			out = append(out, u)
		}
	}
	return out, nil
}

func (p *people) LockByID(ctx context.Context, id uuid.UUID) (bool, error) {
	var found uuid.UUID
	err := p.db.Q(ctx).QueryRow(ctx, `SELECT id FROM users WHERE id = $1 FOR UPDATE`, id).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (p *people) UserDataFor(_ context.Context, _, owner ports.User) (wire.UserData, error) {
	return wire.UserData{ISU: owner.ISU, Name: *owner.Name, Groups: owner.Groups}, nil
}

func (p *people) UserByISU(context.Context, int) (ports.User, error)        { panic("unused") }
func (p *people) FindByID(context.Context, uuid.UUID) (*ports.User, error)  { panic("unused") }
func (p *people) FindByISU(context.Context, int) (*ports.User, error)       { panic("unused") }
func (p *people) ISUOf(context.Context, uuid.UUID) (int, error)             { panic("unused") }
func (p *people) FindISUByID(context.Context, uuid.UUID) (int, bool, error) { panic("unused") }
func (p *people) LockByISU(context.Context, int) (uuid.UUID, bool, error)   { panic("unused") }
func (p *people) CanViewSchedule(context.Context, ports.User, ports.User) (bool, error) {
	panic("unused")
}
func (p *people) CanViewScheduleOfFriend(context.Context, ports.User, ports.User) (bool, error) {
	panic("unused")
}
func (p *people) CanViewSport(context.Context, ports.User, ports.User) (bool, error) { panic("unused") }
func (p *people) UserDataForFriend(context.Context, ports.User, ports.User) (wire.UserData, error) {
	panic("unused")
}

type fakeCase struct {
	id     uuid.UUID
	target uuid.UUID
	reason wire.ModerationCaseReason
	status string
}

type fakeReport struct {
	reporter, target uuid.UUID
	reason           wire.ReportReason
	active           bool
}

// moderation stands in for the cases, reports and policies of the moderation module. Lock takes the real advisory
// lock of ModerationService.lock, so concurrent calls serialize as in production; cases and reports live in memory.
type moderation struct {
	db     *db.DB
	policy wire.ModerationPolicy
	limits *restrictions
	target ports.ModerationTarget

	mu      sync.Mutex
	cases   []*fakeCase
	reports []*fakeReport
}

func (m *moderation) Lock(ctx context.Context, t wire.ModerationTargetType) error {
	if !db.Active(ctx) {
		return errors.New("moderation lock outside a transaction")
	}
	_, err := m.db.Q(ctx).Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('moderation:' || $1, 0))`, string(t))
	return err
}

func (m *moderation) open(target uuid.UUID) *fakeCase {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.cases {
		if c.target == target && c.status == "OPEN" {
			return c
		}
	}
	return nil
}

func (m *moderation) casesOf(target uuid.UUID) []fakeCase {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []fakeCase
	for _, c := range m.cases {
		if c.target == target {
			out = append(out, *c)
		}
	}
	return out
}

func (m *moderation) setStatus(c *fakeCase, status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.status = status
}

func (m *moderation) OpenCase(ctx context.Context, t wire.ModerationTargetType, target uuid.UUID, reason wire.ModerationCaseReason) (uuid.UUID, error) {
	if err := m.Lock(ctx, t); err != nil {
		return uuid.Nil, err
	}
	if c := m.open(target); c != nil {
		return c.id, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c := &fakeCase{id: uuid.New(), target: target, reason: reason, status: "OPEN"}
	m.cases = append(m.cases, c)
	return c.id, nil
}

func (m *moderation) Withdraw(_ context.Context, _ wire.ModerationTargetType, target uuid.UUID, _ *ports.ModerationDecision) error {
	if c := m.open(target); c != nil {
		m.setStatus(c, "WITHDRAWN")
	}
	return nil
}

func (m *moderation) ApproveByPolicy(context.Context, wire.ModerationTargetType, uuid.UUID) (ports.ModerationDecision, error) {
	panic("unused")
}

func (m *moderation) DecidableCases(context.Context, wire.ModerationTargetType, []uuid.UUID) (map[uuid.UUID]uuid.UUID, error) {
	panic("unused")
}

func (m *moderation) ApproveOpenByPolicy(context.Context, wire.ModerationTargetType, uuid.UUID, string) (bool, error) {
	panic("unused")
}

// Report is the part of ModerationReportService.report the reviews rely on: the REPORT restriction, IsReportable, a
// repeated report and the REPORTS case at the threshold.
func (m *moderation) Report(ctx context.Context, reporter uuid.UUID, t wire.ModerationTargetType, target uuid.UUID,
	request wire.ModerationReportRequest) ([]wire.ModerationReport, error) {
	if err := m.limits.Require(ctx, reporter, wire.RestrictionCapabilityReport); err != nil {
		return nil, err
	}
	if err := m.Lock(ctx, t); err != nil {
		return nil, err
	}
	if ok, err := m.target.IsReportable(ctx, target, reporter); err != nil || !ok {
		if err == nil {
			err = apierr.BusinessRulef("This content cannot be reported")
		}
		return nil, err
	}
	if done, _ := m.HasReported(ctx, t, target, reporter); done {
		return nil, apierr.BusinessRulef("Already reported")
	}
	m.mu.Lock()
	m.reports = append(m.reports, &fakeReport{reporter: reporter, target: target, reason: request.Reason, active: true})
	m.mu.Unlock()
	active, _ := m.ActiveFor(ctx, t, target)
	if len(active) >= m.policy.ReportThreshold {
		if _, err := m.OpenCase(ctx, t, target, wire.ModerationCaseReasonReports); err != nil {
			return nil, err
		}
	}
	return active, nil
}

func (m *moderation) DismissAll(_ context.Context, decision ports.ModerationDecision) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.reports {
		if r.target == decision.CaseTargetID {
			r.active = false
		}
	}
	return nil
}

func (m *moderation) RestoreDismissedBy(context.Context, ports.ModerationDecision) error { return nil }

func (m *moderation) DeleteAllFor(_ context.Context, _ wire.ModerationTargetType, target uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reports = slices.DeleteFunc(m.reports, func(r *fakeReport) bool { return r.target == target })
	return nil
}

func (m *moderation) ActiveFor(_ context.Context, _ wire.ModerationTargetType, target uuid.UUID) ([]wire.ModerationReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []wire.ModerationReport
	for _, r := range m.reports {
		if r.target == target && r.active {
			out = append(out, wire.ModerationReport{Reason: r.reason})
		}
	}
	return out, nil
}

func (m *moderation) DismissedCountOf(context.Context, uuid.UUID) (int64, error) { return 0, nil }

func (m *moderation) HasReported(_ context.Context, _ wire.ModerationTargetType, target, reporter uuid.UUID) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.ContainsFunc(m.reports, func(r *fakeReport) bool { return r.target == target && r.reporter == reporter }), nil
}

func (m *moderation) ReportedTargetIDs(_ context.Context, _ wire.ModerationTargetType, targets []uuid.UUID, reporter uuid.UUID) ([]uuid.UUID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []uuid.UUID
	for _, r := range m.reports {
		if r.reporter == reporter && slices.Contains(targets, r.target) {
			out = append(out, r.target)
		}
	}
	return out, nil
}

func (m *moderation) Policy(context.Context, wire.ModerationTargetType) (wire.ModerationPolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.policy, nil
}

func (m *moderation) setDailyLimit(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.policy.DailySubmissionLimit = n
}

// restrictions are the capabilities each user is restricted in.
type restrictions struct {
	mu sync.Mutex
	by map[uuid.UUID][]wire.RestrictionCapability
}

func (r *restrictions) restrict(user ports.User, c wire.RestrictionCapability) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.by[user.ID] = append(r.by[user.ID], c)
}

func (r *restrictions) ActiveFor(_ context.Context, user uuid.UUID) ([]wire.UserRestriction, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []wire.UserRestriction
	for _, c := range r.by[user] {
		out = append(out, wire.UserRestriction{Capability: c})
	}
	return out, nil
}

func (r *restrictions) Require(_ context.Context, user uuid.UUID, c wire.RestrictionCapability) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, have := range r.by[user] {
		if have == c || have == wire.RestrictionCapabilityAll {
			return apierr.RestrictedBy(string(have), nil, "Restricted")
		}
	}
	return nil
}

// copies are the Reviews copies on their real table, as the sync module keeps them.
type copies struct{ db *db.DB }

const copyColumns = `id, provider, external_id, teacher_isu, teacher_name, subject_title, source_title, source_link, date_raw,
	written_on, written_before_year, text, first_seen_at, last_seen_at, removed_at, score`

func (c *copies) query(ctx context.Context, where string, args ...any) ([]ports.ExternalReview, error) {
	rows, err := c.db.Q(ctx).Query(ctx, `SELECT `+copyColumns+` FROM external_teacher_reviews WHERE removed_at IS NULL AND `+
		where+` ORDER BY external_id`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.ExternalReview, error) {
		var x ports.ExternalReview
		var on *time.Time
		err := row.Scan(&x.ID, &x.Provider, &x.ExternalID, &x.TeacherISU, &x.TeacherName, &x.SubjectTitle, &x.SourceTitle,
			&x.SourceLink, &x.DateRaw, &on, &x.WrittenBeforeYear, &x.Text, &x.FirstSeenAt, &x.LastSeenAt, &x.RemovedAt, &x.Score)
		if on != nil {
			d := jsonx.DateOf(*on)
			x.WrittenOn = &d
		}
		return x, err
	})
}

func (c *copies) ActiveForTeacher(ctx context.Context, isu int) ([]ports.ExternalReview, error) {
	return c.query(ctx, `teacher_isu = $1`, isu)
}

func (c *copies) AllActive(ctx context.Context) ([]ports.ExternalReview, error) {
	return c.query(ctx, `true`)
}

func (c *copies) ActiveCopy(ctx context.Context, id uuid.UUID) (*ports.ExternalReview, error) {
	found, err := c.query(ctx, `id = $1`, id)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

func (c *copies) SetScore(ctx context.Context, id uuid.UUID, score int) error {
	_, err := c.db.Q(ctx).Exec(ctx, `UPDATE external_teacher_reviews SET score = $2 WHERE id = $1`, id, score)
	return err
}

func (c *copies) ActiveTeacherNames(ctx context.Context, isus []int) (map[int]string, error) {
	found, err := c.query(ctx, `teacher_isu = ANY($1)`, isus)
	out := map[int]string{}
	for _, x := range found {
		out[x.TeacherISU] = x.TeacherName
	}
	return out, err
}

func (c *copies) score(t *testing.T, id uuid.UUID) int {
	t.Helper()
	var n int
	if err := c.db.Pool().QueryRow(context.Background(), `SELECT score FROM external_teacher_reviews WHERE id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

type summaries struct {
	mu     sync.Mutex
	shown  map[int]*wire.TeacherSummary
	levels map[int]wire.SummaryLevel
}

func (s *summaries) Shown(_ context.Context, isu int) (*wire.TeacherSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shown[isu], nil
}

func (s *summaries) Levels(_ context.Context, isus []int) ([]wire.TeacherSummaryLevel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []wire.TeacherSummaryLevel
	for _, isu := range isus {
		if l, ok := s.levels[isu]; ok {
			out = append(out, wire.TeacherSummaryLevel{TeacherISU: isu, Level: l})
		}
	}
	return out, nil
}

type lessons struct {
	mu       sync.Mutex
	known    map[int64]bool
	subjects map[int64][]string
	flows    map[int64][]int64 // by teacher, for every author
	recent   map[uuid.UUID][]int64
}

func (l *lessons) TeacherKnown(_ context.Context, isu int64) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.known[isu], nil
}

func (l *lessons) TeacherSubjects(_ context.Context, isu int64, limit int) ([]string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.subjects[isu]
	if len(s) > limit {
		s = s[:limit]
	}
	return append([]string(nil), s...), nil
}

func (l *lessons) TeacherFlows(_ context.Context, _ int, isu int64) ([]int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]int64(nil), l.flows[isu]...), nil
}

func (l *lessons) RecentFlowIDs(_ context.Context, user uuid.UUID, limit int) ([]int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.recent[user]
	if len(s) > limit {
		s = s[:limit]
	}
	return append([]int64(nil), s...), nil
}

// isuSet is the coaches of the sport catalog or the teachers of the ISU flow cache.
type isuSet struct {
	mu  sync.Mutex
	set map[int]bool
}

func (s *isuSet) add(isu int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.set[isu] = true
}

func (s *isuSet) has(isu int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.set[isu]
}

func (s *isuSet) IsCoach(_ context.Context, isu int64) (bool, error) { return s.has(int(isu)), nil }

func (s *isuSet) CoachISUs(context.Context) ([]int64, error) { panic("unused") }

func (s *isuSet) IsFlowTeacher(_ context.Context, isu int) (bool, error) { return s.has(isu), nil }
