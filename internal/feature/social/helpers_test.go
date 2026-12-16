package social

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

var now = time.Date(2026, 9, 15, 10, 0, 0, 0, time.UTC)

const (
	first  = 100001
	second = 100002
)

// locker is ports.UserLocker over the users table, with the lock order it was asked for.
type locker struct {
	d     *db.DB
	mu    sync.Mutex
	order []int
}

func (l *locker) LockByID(ctx context.Context, id uuid.UUID) (bool, error) {
	return false, errors.New("not used")
}

func (l *locker) LockByISU(ctx context.Context, isu int) (uuid.UUID, bool, error) {
	if err := db.MustTx(ctx); err != nil {
		return uuid.Nil, false, err
	}
	l.mu.Lock()
	l.order = append(l.order, isu)
	l.mu.Unlock()
	var id uuid.UUID
	err := l.d.Q(ctx).QueryRow(ctx, `SELECT id FROM users WHERE isu = $1 FOR UPDATE`, isu).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	return id, err == nil, err
}

// users is ports.UserReader over a map.
type users struct {
	byID map[uuid.UUID]ports.User
	err  error
}

func (u *users) User(_ context.Context, id uuid.UUID) (ports.User, error) {
	if u.err != nil {
		return ports.User{}, u.err
	}
	if v, ok := u.byID[id]; ok {
		return v, nil
	}
	return ports.User{}, apierr.NotFoundf("User not found with ID: %s", id)
}

func (u *users) UserByISU(_ context.Context, isu int) (ports.User, error) {
	for _, v := range u.byID {
		if v.ISU == isu {
			return v, nil
		}
	}
	return ports.User{}, apierr.NotFoundf("User not found with isu: %d", isu)
}

func (u *users) FindByID(context.Context, uuid.UUID) (*ports.User, error)  { panic("not used") }
func (u *users) FindByISU(context.Context, int) (*ports.User, error)       { panic("not used") }
func (u *users) UsersByISUs(context.Context, []int) ([]ports.User, error)  { panic("not used") }
func (u *users) ISUOf(context.Context, uuid.UUID) (int, error)             { panic("not used") }
func (u *users) FindISUByID(context.Context, uuid.UUID) (int, bool, error) { panic("not used") }

// privacy is ports.Privacy answering the data of a table, keyed by the owner's ISU.
type privacy struct {
	data map[int]wire.UserData
}

func (p *privacy) UserDataFor(_ context.Context, _, owner ports.User) (wire.UserData, error) {
	return p.data[owner.ISU], nil
}

func (p *privacy) CanViewSchedule(context.Context, ports.User, ports.User) (bool, error) {
	panic("not used")
}

func (p *privacy) CanViewScheduleOfFriend(context.Context, ports.User, ports.User) (bool, error) {
	panic("not used")
}

func (p *privacy) CanViewSport(context.Context, ports.User, ports.User) (bool, error) {
	panic("not used")
}

func (p *privacy) UserDataForFriend(context.Context, ports.User, ports.User) (wire.UserData, error) {
	panic("not used")
}

// sent is one push handed to the sender.
type sent struct {
	user      uuid.UUID
	data      wire.FcmPayload
	expiresAt time.Time
	alert     wire.PushAlert
	inTx      bool
}

type pushes struct {
	mu   sync.Mutex
	sent []sent
	err  error
}

func (p *pushes) SendData(ctx context.Context, userID uuid.UUID, data wire.FcmPayload, expiresAt time.Time, alert wire.PushAlert, _ map[string]string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, sent{userID, data, expiresAt, alert, db.Active(ctx)})
	return p.err
}

func (p *pushes) SendTyped(context.Context, uuid.UUID, string, any, time.Time, wire.PushAlert) error {
	panic("not used")
}

// agents is AgentReachability and AgentEvents: the users with a live friends:read agent, and the appended events.
type agents struct {
	live   map[uuid.UUID]bool
	events []appended
}

type appended struct {
	user      uuid.UUID
	typ, key  string
	payload   any
	expiresAt time.Time
}

func (a *agents) IsLive(_ context.Context, userID uuid.UUID, scope wire.ConnectionScope) (bool, error) {
	return scope == wire.ConnectionScopeFriendsRead && a.live[userID], nil
}

func (a *agents) Append(_ context.Context, userID uuid.UUID, typ, key string, payload any, expiresAt time.Time) (bool, error) {
	a.events = append(a.events, appended{userID, typ, key, payload, expiresAt})
	return true, nil
}

// fixture is the module over a fresh database with two users and fakes for the rest.
type fixture struct {
	d        *db.DB
	clock    *clock.Fake
	counters *metrics.DailyCounters
	locker   *locker
	users    *users
	privacy  *privacy
	pushes   *pushes
	agents   *agents
	m        *Module
	s        *Service
	ids      map[int]uuid.UUID
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		d:       pgtest.New(t),
		clock:   clock.At(now),
		users:   &users{byID: map[uuid.UUID]ports.User{}},
		privacy: &privacy{data: map[int]wire.UserData{}},
		pushes:  &pushes{},
		agents:  &agents{live: map[uuid.UUID]bool{}},
		ids:     map[int]uuid.UUID{},
	}
	f.counters = metrics.NewDailyCounters(f.clock)
	f.locker = &locker{d: f.d}
	f.m = New(Deps{DB: f.d, Clock: f.clock, Counters: f.counters, Locker: f.locker, Users: f.users, Privacy: f.privacy,
		Push: f.pushes, Agents: f.agents, Events: f.agents})
	f.s = f.m.Service()
	f.user(t, first, "Synthetic first")
	f.user(t, second, "Synthetic second")
	return f
}

func (f *fixture) user(t *testing.T, isu int, name string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	f.exec(t, `INSERT INTO users (id, isu, name, created_at) VALUES ($1, $2, $3, $4)`, id, isu, name, now)
	f.ids[isu] = id
	f.users.byID[id] = ports.User{ID: id, ISU: isu, Name: &name}
	f.privacy.data[isu] = wire.UserData{ISU: isu, Name: name, Groups: []wire.GroupData{}}
	return id
}

func (f *fixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	if _, err := f.d.Q(ctx).Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) scalar(t *testing.T, dest any, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	if err := f.d.Q(ctx).QueryRow(ctx, sql, args...).Scan(dest); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) rows(t *testing.T) int {
	t.Helper()
	var n int
	f.scalar(t, &n, `SELECT count(*) FROM friendships`)
	return n
}

func (f *fixture) state(t *testing.T, viewer, other int) wire.RelationshipState {
	t.Helper()
	rel, err := f.s.Relation(context.Background(), viewer, other)
	if err != nil {
		t.Fatal(err)
	}
	return rel.State
}

// counted is what the counters took since the last call, as action -> count.
func (f *fixture) counted() map[string]int64 {
	out := map[string]int64{}
	for k, v := range f.counters.Drain() {
		out[k.Dim1] += v
	}
	return out
}
