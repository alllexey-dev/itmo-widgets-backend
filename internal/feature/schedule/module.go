// Package schedule is the schedule module. It ports the Kotlin package feature/schedule: the snapshot upload of a
// user's MyITMO lessons, the audience-checked reads, what the viewer's friends attend, the schedule flows links use,
// and what uploaded schedules say about teachers.
//
// It has no jobs.
package schedule

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Name is the module name and the switch name.
const Name = "schedule"

// Deps are what the module is built from. The ports of users and social are built after this module, so they are
// looked up at each call.
type Deps struct {
	DB       *db.DB
	Clock    clock.Clock
	Users    func() ports.UserReader
	Locker   func() ports.UserLocker
	Privacy  func() ports.Privacy
	Friends  func() ports.FriendReader
	Accounts func() ports.UserAccounts
	// Log is nil for slog.Default().
	Log *slog.Logger
}

// Module is the schedule feature.
type Module struct {
	svc *service
}

// New builds the module.
func New(deps Deps) *Module {
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	return &Module{svc: &service{db: deps.DB, store: store{db: deps.DB}, clock: deps.Clock, deps: deps}}
}

// Name is the switch name: FEATURE_SCHEDULE_ENABLED.
func (m *Module) Name() string { return Name }

// Jobs are none.
func (m *Module) Jobs() []sched.Job { return nil }

// FlowMembership is the user's schedule flows, for links.
func (m *Module) FlowMembership() ports.FlowMembership { return flowMembership{m.svc.store} }

// TeacherLessons is what the uploaded schedules say about teachers, for reviews.
func (m *Module) TeacherLessons() ports.TeacherLessons { return teacherLessons{m.svc.store} }

// Usage is the SCHEDULE row of the feature-use statistics.
func (m *Module) Usage() stats.UsageSource { return usage{m.svc} }

// Routes registers the four schedule routes; every one requires an authenticated user.
func (m *Module) Routes(r *httpx.Router) {
	r.Handle("POST /api/schedule/lessons/sync", m.syncLessons)
	r.Handle("GET /api/schedule/lessons/user/{isu}", m.userLessons)
	r.Handle("GET /api/schedule/lessons/{pairId}/friends", m.friendsOnLesson)
	r.Handle("GET /api/schedule/friends", m.friendsOnDay)
}

// viewer is the authenticated user (UserService.findUserById), read after the request's parameters, as Spring
// binds them before the controller runs.
func (m *Module) viewer(r *http.Request) (ports.User, error) {
	p, err := auth.Require(r.Context())
	if err != nil {
		return ports.User{}, err
	}
	return m.svc.deps.Users().User(r.Context(), p.UserID)
}

// requiredDate is a required LocalDate query parameter: absent or empty is 400 "Request could not be handled", as
// Spring's missing parameter; a value that is no ISO date is 400 "Invalid request parameter".
func requiredDate(r *http.Request, name string) (jsonx.LocalDate, error) {
	v := httpx.Query(r, name)
	if v == nil || *v == "" {
		return jsonx.LocalDate{}, apierr.Unhandled(http.StatusBadRequest)
	}
	d, err := jsonx.ParseLocalDate(*v)
	if err != nil {
		return jsonx.LocalDate{}, apierr.InvalidParameter()
	}
	return d, nil
}

func (m *Module) syncLessons(w http.ResponseWriter, r *http.Request) error {
	if _, err := auth.Require(r.Context()); err != nil {
		return err
	}
	var req wire.LessonSyncRequest
	if err := httpx.ReadJSON(r, &req); err != nil {
		return err
	}
	user, err := m.viewer(r)
	if err != nil {
		return err
	}
	if err := m.svc.sync(r.Context(), user, req); err != nil {
		return err
	}
	return httpx.OK(w, "Successfully synced")
}

func (m *Module) userLessons(w http.ResponseWriter, r *http.Request) error {
	if _, err := auth.Require(r.Context()); err != nil {
		return err
	}
	isu, err := httpx.PathInt(r, "isu")
	if err != nil {
		return err
	}
	from, err := requiredDate(r, "from")
	if err != nil {
		return err
	}
	to, err := requiredDate(r, "to")
	if err != nil {
		return err
	}
	user, err := m.viewer(r)
	if err != nil {
		return err
	}
	lessons, err := m.svc.lessonsOf(r.Context(), user, isu, from, to)
	if err != nil {
		return err
	}
	return httpx.OK(w, lessons)
}

func (m *Module) friendsOnLesson(w http.ResponseWriter, r *http.Request) error {
	if _, err := auth.Require(r.Context()); err != nil {
		return err
	}
	pairID, err := httpx.PathInt64(r, "pairId")
	if err != nil {
		return err
	}
	date, err := requiredDate(r, "date")
	if err != nil {
		return err
	}
	user, err := m.viewer(r)
	if err != nil {
		return err
	}
	profiles, err := m.svc.friendsOnLesson(r.Context(), user, pairID, date)
	if err != nil {
		return err
	}
	return httpx.OK(w, profiles)
}

func (m *Module) friendsOnDay(w http.ResponseWriter, r *http.Request) error {
	if _, err := auth.Require(r.Context()); err != nil {
		return err
	}
	date, err := httpx.QueryDate(r, "date")
	if err != nil {
		return err
	}
	user, err := m.viewer(r)
	if err != nil {
		return err
	}
	days, err := m.svc.friendsOnDay(r.Context(), user, date)
	if err != nil {
		return err
	}
	return httpx.OK(w, days)
}

// flowMembership is the flows of the schedule the user uploaded; they stay after their lessons are removed. The
// client can forge them, so they pick audiences and candidates only.
type flowMembership struct{ store store }

func (f flowMembership) FlowsOf(ctx context.Context, userID uuid.UUID, subjectID int64, periodKey string) ([]ports.SubjectFlow, error) {
	rows, err := f.store.flowsOf(ctx, userID, subjectID, periodKey)
	if err != nil {
		return nil, err
	}
	out := make([]ports.SubjectFlow, len(rows))
	for i, r := range rows {
		out[i] = ports.SubjectFlow{FlowID: r.flowID, GroupName: r.groupName, TypeID: r.typeID, Depth: depthOf(r.groupName)}
	}
	return out, nil
}

func (f flowMembership) IsMember(ctx context.Context, userID uuid.UUID, subjectID int64, periodKey string, flowID int64) (bool, error) {
	return f.store.isMember(ctx, userID, subjectID, periodKey, flowID)
}

func (f flowMembership) StudentsOf(ctx context.Context, subjectID int64, periodKey string) ([]ports.FlowMember, error) {
	return f.store.studentsOf(ctx, subjectID, periodKey)
}

// teacherLessons reads the academic pairs (flow type 2) of uploaded schedules: a room booking lists the person who
// booked it as its teacher.
type teacherLessons struct{ store store }

func (t teacherLessons) TeacherKnown(ctx context.Context, teacherISU int64) (bool, error) {
	var ok bool
	err := t.store.db.Q(ctx).QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM schedule_lessons WHERE teacher_isu = $1 AND flow_type_id = 2)`, teacherISU).Scan(&ok)
	return ok, err
}

func (t teacherLessons) TeacherSubjects(ctx context.Context, teacherISU int64, limit int) ([]string, error) {
	rows, err := t.store.db.Q(ctx).Query(ctx, `SELECT subject_name FROM schedule_lessons
		WHERE teacher_isu = $1 AND flow_type_id = 2
		GROUP BY subject_name
		ORDER BY max(date) DESC, subject_name
		LIMIT $2`, teacherISU, limit)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if out == nil && err == nil {
		out = []string{}
	}
	return out, err
}

func (t teacherLessons) TeacherFlows(ctx context.Context, userISU int, teacherISU int64) ([]int64, error) {
	return t.store.ints(ctx, `SELECT flow_id FROM schedule_lessons
		WHERE user_isu = $1 AND teacher_isu = $2 AND flow_type_id = 2
		GROUP BY flow_id
		ORDER BY MAX(date) DESC, flow_id`, userISU, teacherISU)
}

func (t teacherLessons) RecentFlowIDs(ctx context.Context, userID uuid.UUID, limit int) ([]int64, error) {
	return t.store.ints(ctx, `SELECT flow_id FROM schedule_flows
		WHERE user_id = $1
		GROUP BY flow_id
		ORDER BY MAX(last_seen) DESC, flow_id
		LIMIT $2`, userID, limit)
}

// usage is SCHEDULE, the schedule row of the feature-use statistics: users with an uploaded lesson dated in the
// period. The app uploads the schedule on its own, so the row has no events and is no own action. Lessons name their
// user by ISU, which users resolves to accounts; an ISU without one counts nobody. The caller holds the read-only
// transaction.
type usage struct{ svc *service }

func (usage) Feature() string { return "SCHEDULE" }

func (usage) OwnAction() bool { return false }

func (u usage) Usage(ctx context.Context, period stats.Period) (stats.FeatureUsage, error) {
	found, err := u.svc.store.ints(ctx, `SELECT DISTINCT user_isu::bigint FROM schedule_lessons WHERE date BETWEEN @from AND @to`,
		period.NamedArgs())
	if err != nil {
		return stats.FeatureUsage{}, err
	}
	isus := make([]int, len(found))
	for i, isu := range found {
		isus[i] = int(isu)
	}
	users, err := u.svc.deps.Accounts().AccountIDs(ctx, isus)
	if err != nil {
		return stats.FeatureUsage{}, err
	}
	return stats.FeatureUsage{Users: users}, nil
}
