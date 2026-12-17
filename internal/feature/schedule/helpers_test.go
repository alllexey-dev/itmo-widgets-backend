package schedule

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// world stands in for the ports of users and social: users and friend lists in memory, the owner lock and the
// account lookup on the real tables, and the audience rules of UserPrivacyService.
type world struct {
	db *db.DB

	mu      sync.Mutex
	byID    map[uuid.UUID]*ports.User
	byISU   map[int]*ports.User
	friends map[int][]int
	// data replaces what UserDataForFriend answers for an ISU (the golden fixtures' user objects).
	data map[int]wire.UserData

	friendCalls, usersCalls atomic.Int32
	gate                    *ownerGate
}

func newWorld(d *db.DB) *world {
	return &world{db: d, byID: map[uuid.UUID]*ports.User{}, byISU: map[int]*ports.User{}, friends: map[int][]int{},
		data: map[int]wire.UserData{}, gate: &ownerGate{}}
}

func (w *world) deps(c clock.Clock) Deps {
	return Deps{
		DB:       w.db,
		Clock:    c,
		Users:    func() ports.UserReader { return w },
		Locker:   func() ports.UserLocker { return w },
		Privacy:  func() ports.Privacy { return w },
		Friends:  func() ports.FriendReader { return w },
		Accounts: func() ports.UserAccounts { return w },
	}
}

// person adds a user with the schedule and sport audience vis, also as a users row when the world has a database.
func (w *world) person(t testing.TB, isu int, vis wire.SharingVisibility) *ports.User {
	t.Helper()
	return w.personWithID(t, uuid.New(), isu, vis)
}

func (w *world) personWithID(t testing.TB, id uuid.UUID, isu int, vis wire.SharingVisibility) *ports.User {
	t.Helper()
	name := "Synthetic user"
	u := &ports.User{ID: id, ISU: isu, Name: &name, Groups: []wire.GroupData{},
		Privacy: wire.UserPrivacySettings{ScheduleVisibility: vis, SportVisibility: vis, FriendsVisibility: wire.SharingVisibilityFriends}}
	if w.db != nil {
		if _, err := w.db.Pool().Exec(context.Background(), `INSERT INTO users (id, isu, name) VALUES ($1, $2, $3)`,
			id, isu, name); err != nil {
			t.Fatal(err)
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.byID[id] = u
	w.byISU[isu] = u
	return u
}

// befriend makes b a friend of a; each user's friend list is in the order of befriend calls.
func (w *world) befriend(a, b int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.friends[a] = append(w.friends[a], b)
	w.friends[b] = append(w.friends[b], a)
}

func (w *world) areFriends(a, b int) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, f := range w.friends[a] {
		if f == b {
			return true
		}
	}
	return false
}

func (w *world) User(_ context.Context, id uuid.UUID) (ports.User, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if u, ok := w.byID[id]; ok {
		return *u, nil
	}
	return ports.User{}, apierr.NotFoundf("User not found")
}

func (w *world) UserByISU(_ context.Context, isu int) (ports.User, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if u, ok := w.byISU[isu]; ok {
		return *u, nil
	}
	return ports.User{}, apierr.NotFoundf("User not found")
}

func (w *world) FindByID(context.Context, uuid.UUID) (*ports.User, error) { panic("unused") }
func (w *world) FindByISU(context.Context, int) (*ports.User, error)      { panic("unused") }
func (w *world) ISUOf(context.Context, uuid.UUID) (int, error)            { panic("unused") }
func (w *world) FindISUByID(context.Context, uuid.UUID) (int, bool, error) {
	panic("unused")
}

func (w *world) UsersByISUs(_ context.Context, isus []int) ([]ports.User, error) {
	w.usersCalls.Add(1)
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []ports.User
	// Reversed, as the port promises no order.
	for i := len(isus) - 1; i >= 0; i-- {
		if u, ok := w.byISU[isus[i]]; ok {
			out = append(out, *u)
		}
	}
	return out, nil
}

func (w *world) LockByID(context.Context, uuid.UUID) (bool, error) { panic("unused") }

// LockByISU is the real row lock of UserRepository.lockByIsu, through the gate.
func (w *world) LockByISU(ctx context.Context, isu int) (uuid.UUID, bool, error) {
	return w.gate.lock(ctx, w.db, isu, func() (uuid.UUID, bool, error) {
		var id uuid.UUID
		err := w.db.Q(ctx).QueryRow(ctx, `SELECT id FROM users WHERE isu = $1 FOR UPDATE`, isu).Scan(&id)
		if err == pgx.ErrNoRows {
			return uuid.Nil, false, nil
		}
		return id, err == nil, err
	})
}

func (w *world) CanViewSchedule(_ context.Context, viewer, owner ports.User) (bool, error) {
	switch owner.Privacy.ScheduleVisibility {
	case wire.SharingVisibilityAll:
		return true, nil
	case wire.SharingVisibilityFriends:
		return viewer.ID == owner.ID || w.areFriends(viewer.ISU, owner.ISU), nil
	default:
		return viewer.ID == owner.ID, nil
	}
}

func (w *world) CanViewScheduleOfFriend(_ context.Context, _, friend ports.User) (bool, error) {
	return friend.Privacy.ScheduleVisibility != wire.SharingVisibilityNobody, nil
}

func (w *world) CanViewSport(context.Context, ports.User, ports.User) (bool, error) { panic("unused") }
func (w *world) UserDataFor(context.Context, ports.User, ports.User) (wire.UserData, error) {
	panic("unused")
}

func (w *world) UserDataForFriend(_ context.Context, _, friend ports.User) (wire.UserData, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if d, ok := w.data[friend.ISU]; ok {
		return d, nil
	}
	name := ""
	if friend.Name != nil {
		name = *friend.Name
	}
	open := func(v wire.SharingVisibility) bool { return v != wire.SharingVisibilityNobody }
	return wire.UserData{ISU: friend.ISU, Name: name, PictureURL: friend.PictureURL, Groups: friend.Groups,
		Capabilities: wire.UserCapabilities{
			CanViewSchedule: open(friend.Privacy.ScheduleVisibility),
			CanViewSport:    open(friend.Privacy.SportVisibility),
			CanViewFriends:  open(friend.Privacy.FriendsVisibility),
		}}, nil
}

func (w *world) Friends(_ context.Context, isu int) ([]int, error) {
	w.friendCalls.Add(1)
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]int(nil), w.friends[isu]...), nil
}

func (w *world) IncomingRequests(context.Context, int) ([]int, error) { panic("unused") }
func (w *world) OutgoingRequests(context.Context, int) ([]int, error) { panic("unused") }
func (w *world) Relation(context.Context, int, int) (ports.Relation, error) {
	panic("unused")
}

func (w *world) AreFriends(_ context.Context, a, b int) (bool, error) { return w.areFriends(a, b), nil }

// AccountIDs is UserStatistics.accountIds on the users table.
func (w *world) AccountIDs(ctx context.Context, isus []int) (map[uuid.UUID]struct{}, error) {
	rows, err := w.db.Q(ctx).Query(ctx, `SELECT id FROM users WHERE isu = ANY($1)`, isus)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	out := map[uuid.UUID]struct{}{}
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out, err
}

func (w *world) Registrations(context.Context, time.Time, time.Time) (map[uuid.UUID]time.Time, error) {
	panic("unused")
}

// ownerGate holds the first sync of an armed owner right after it took the owner lock, so a test can start a second
// one and watch it wait on PostgreSQL (Kotlin ScheduleOwnerLockGate).
type ownerGate struct {
	mu          sync.Mutex
	owner       int
	visits      int
	firstPID    int32
	secondPID   int32
	firstLocked chan struct{}
	secondTry   chan struct{}
	release     chan struct{}
}

func (g *ownerGate) arm(isu int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.owner, g.visits = isu, 0
	g.firstLocked, g.secondTry, g.release = make(chan struct{}), make(chan struct{}), make(chan struct{})
}

func (g *ownerGate) open() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.release != nil {
		select {
		case <-g.release:
		default:
			close(g.release)
		}
	}
	g.owner = 0
}

func (g *ownerGate) lock(ctx context.Context, d *db.DB, isu int, action func() (uuid.UUID, bool, error)) (uuid.UUID, bool, error) {
	g.mu.Lock()
	if g.owner == 0 || g.owner != isu {
		g.mu.Unlock()
		return action()
	}
	g.visits++
	visit := g.visits
	firstLocked, secondTry, release := g.firstLocked, g.secondTry, g.release
	g.mu.Unlock()
	if !db.Active(ctx) {
		panic("the owner lock is taken outside a transaction")
	}
	var pid int32
	if err := d.Q(ctx).QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		return uuid.Nil, false, err
	}
	if visit == 2 {
		g.mu.Lock()
		g.secondPID = pid
		g.mu.Unlock()
		close(secondTry)
	}
	id, ok, err := action()
	if visit == 1 {
		g.mu.Lock()
		g.firstPID = pid
		g.mu.Unlock()
		close(firstLocked)
		select {
		case <-release:
		case <-time.After(45 * time.Second):
			panic("the first schedule transaction was not released")
		}
	}
	return id, ok, err
}

func (g *ownerGate) awaitFirstLocked(t testing.TB) {
	t.Helper()
	select {
	case <-g.firstLocked:
	case <-time.After(10 * time.Second):
		t.Fatal("the first sync did not take the owner lock")
	}
}

// awaitSecondBlocked waits for an actual PostgreSQL lock wait of the second sync on the first, not just its start.
func (g *ownerGate) awaitSecondBlocked(t testing.TB, d *db.DB) {
	t.Helper()
	select {
	case <-g.secondTry:
	case <-time.After(10 * time.Second):
		t.Fatal("the second sync did not reach the owner lock")
	}
	g.mu.Lock()
	first, second := g.firstPID, g.secondPID
	g.mu.Unlock()
	if first == second {
		t.Fatal("both syncs ran on one connection")
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var blocked bool
		if err := d.Pool().QueryRow(context.Background(), `SELECT $1 = ANY(pg_blocking_pids($2))`, first, second).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the second snapshot did not block on the first owner row")
}

func newPG(t *testing.T) (*world, *Module) {
	t.Helper()
	w := newWorld(pgtest.New(t))
	return w, New(w.deps(clock.System{}))
}

func date(s string) jsonx.LocalDate {
	d, err := jsonx.ParseLocalDate(s)
	if err != nil {
		panic(err)
	}
	return d
}

func at(s string) jsonx.LocalTime {
	t, err := jsonx.ParseLocalTime(s)
	if err != nil {
		panic(err)
	}
	return t
}

func ptr[T any](v T) *T { return &v }
