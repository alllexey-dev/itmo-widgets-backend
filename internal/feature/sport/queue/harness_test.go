package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	platformclock "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The PostgreSQL harness of the queue tests (Kotlin SportQueuePersistenceTest): the module over a fresh database,
// test-only SQL implementations of the ports of other features, and fakes for the outside world.

// initialNow is the Kotlin INITIAL_NOW.
var initialNow = time.Date(2026, 9, 21, 6, 0, 0, 0, time.UTC)

type harness struct {
	t        *testing.T
	db       *db.DB
	clock    *clock.Fake
	s        *service
	m        *Module
	push     *fakePush
	events   *fakeEvents
	agents   *fakeAgents
	lease    *fakeLease
	gate     *lockGate
	counters *metrics.DailyCounters

	nextISU    int
	nextLesson int64
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	d := pgtest.New(t)
	c := clock.At(initialNow)
	h := &harness{t: t, db: d, clock: c, push: &fakePush{}, events: &fakeEvents{}, agents: &fakeAgents{live: map[uuid.UUID]bool{}},
		lease: &fakeLease{held: true}, gate: &lockGate{db: d}, counters: metrics.NewDailyCounters(c),
		nextISU: 980001, nextLesson: 980001}
	h.m = New(Deps{
		DB: d, Clock: c, Log: slog.New(slog.DiscardHandler), Counters: h.counters, Lease: h.lease,
		QueueOrder: QueueOrderAlternating, CapShare: 0.5, RetentionBatchSize: 1000, AttemptRetentionDays: 30,
		Lessons: sqlLessons{d}, Users: sqlUsers{db: d}, Locker: h.gate, Settings: sqlSettings{d},
		Devices: sqlDevices{d}, Agents: h.agents, Push: h.push, Events: h.events,
	})
	h.s = h.m.s
	return h
}

func (h *harness) ctx() context.Context { return context.Background() }

func (h *harness) exec(sql string, args ...any) {
	h.t.Helper()
	if _, err := h.db.Pool().Exec(h.ctx(), sql, args...); err != nil {
		h.t.Fatalf("%s: %v", sql, err)
	}
}

func (h *harness) scalar(dest any, sql string, args ...any) {
	h.t.Helper()
	if err := h.db.Pool().QueryRow(h.ctx(), sql, args...).Scan(dest); err != nil {
		h.t.Fatalf("%s: %v", sql, err)
	}
}

func (h *harness) now() time.Time { return h.clock.Now() }

// owner is a new user with a made-up ISU.
func (h *harness) owner() uuid.UUID {
	id := uuid.New()
	h.exec(`INSERT INTO users (id, isu) VALUES ($1, $2)`, id, h.nextISU)
	h.nextISU++
	return id
}

// autoSignLimit stores the monthly limit of everybody as an admin does.
func (h *harness) autoSignLimit(limit int) {
	h.exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, autoSignLimitKey, fmt.Sprint(limit))
}

// registerDevice gives user a delivery target; owners start without one so tests opt in explicitly.
func (h *harness) registerDevice(user uuid.UUID, platform string, alertsAllowed bool) {
	h.exec(`INSERT INTO push_devices (id, user_id, fcm_token, device_name, last_login, platform, alerts_allowed)
		VALUES ($1, $2, $3, 'Synthetic device', $4, $5, $6)`,
		uuid.New(), user, "synthetic-token-"+uuid.NewString(), h.now(), platform, alertsAllowed)
}

type lessonOpt struct {
	start, end         time.Time
	roomID, buildingID int64
	typeID             int64
	places             *int
}

// lesson is a synthetic timetable lesson; zero fields take the Kotlin defaults (three hours from now, one hour long,
// room 10 of building 980001, type 2).
func (h *harness) lesson(o lessonOpt) int64 {
	h.t.Helper()
	if o.start.IsZero() {
		o.start = h.now().Add(3 * time.Hour)
	}
	if o.end.IsZero() {
		o.end = o.start.Add(time.Hour)
	}
	if o.roomID == 0 {
		o.roomID = 10
	}
	if o.buildingID == 0 {
		o.buildingID = 980001
	}
	if o.typeID == 0 {
		o.typeID = 2
	}
	id := h.nextLesson
	h.nextLesson++
	h.exec(`INSERT INTO sport_sections (id, name) VALUES (980001, 'Synthetic section') ON CONFLICT DO NOTHING`)
	if o.buildingID > 0 {
		h.exec(`INSERT INTO sport_buildings (id, name) VALUES ($1, 'Synthetic building') ON CONFLICT DO NOTHING`, o.buildingID)
	}
	h.exec(`INSERT INTO sport_teachers (isu, name) VALUES (980001, 'Synthetic teacher') ON CONFLICT DO NOTHING`)
	h.exec(`INSERT INTO sport_time_slots (id, time_start, time_end) VALUES (980001, '12:00', '13:00') ON CONFLICT DO NOTHING`)
	var building *int64
	if o.buildingID > 0 {
		building = &o.buildingID
	}
	h.exec(`INSERT INTO sport_lessons (id, section_id, section_level, lesson_level, type_id, section_name, time_slot_id,
			building_id, teacher_isu, room_id, room_name, starts_at, ends_at, last_seen_at, places_limit)
		VALUES ($1, 980001, 1, 1, $2, 'Synthetic section', 980001, $3, 980001, $4, 'Synthetic room', $5, $6, $7, $8)`,
		id, o.typeID, building, o.roomID, o.start, o.end, h.now(), o.places)
	return id
}

// book stores a confirmed sign-up.
func (h *harness) book(user uuid.UUID, lessonID int64) {
	h.exec(`INSERT INTO sport_bookings (user_id, lesson_id, created_at) VALUES ($1, $2, $3)`, user, lessonID, h.now())
}

type entryOpt struct {
	status      wire.QueueEntryStatus
	real        *int64
	attempts    int
	maxAttempts int
	force       bool
}

// auto creates an entry through the service and then sets its state as the Kotlin fixture does: an attempt counted
// sixteen minutes ago, so the debounce has passed.
func (h *harness) auto(owner uuid.UUID, prototype int64, o entryOpt) candidate {
	h.t.Helper()
	e, err := h.s.createAuto(h.ctx(), owner, prototype)
	if err != nil {
		h.t.Fatalf("createAuto: %v", err)
	}
	h.setEntry("sport_auto_sign_entries", e.ID, o)
	if o.real != nil {
		h.exec(`UPDATE sport_auto_sign_entries SET real_lesson_id = $2 WHERE id = $1`, e.ID, *o.real)
	}
	return candidate{EntryID: e.ID, UserID: owner}
}

func (h *harness) free(owner uuid.UUID, lessonID int64, o entryOpt) candidate {
	h.t.Helper()
	e, err := h.s.createFree(h.ctx(), owner, lessonID, o.force)
	if err != nil {
		h.t.Fatalf("createFree: %v", err)
	}
	h.setEntry("sport_free_sign_entries", e.ID, o)
	return candidate{EntryID: e.ID, UserID: owner}
}

func (h *harness) setEntry(table string, id int64, o entryOpt) {
	if o.status == "" {
		o.status = wire.QueueEntryStatusWaiting
	}
	if o.maxAttempts == 0 {
		o.maxAttempts = 10
	}
	var notified *time.Time
	if o.attempts > 0 {
		t := h.now().Add(-16 * time.Minute)
		notified = &t
	}
	h.exec(`UPDATE `+table+` SET status = $2, notification_attempts = $3, max_notification_attempts = $4,
		first_notified_at = $5, last_notified_at = $5 WHERE id = $1`, id, string(o.status), o.attempts, o.maxAttempts, notified)
}

func (h *harness) findAuto(id int64) autoEntry {
	h.t.Helper()
	e, err := h.s.st.findAuto(h.ctx(), id)
	if err != nil || e == nil {
		h.t.Fatalf("auto entry %d: %v", id, err)
	}
	return *e
}

func (h *harness) findFree(id int64) freeEntry {
	h.t.Helper()
	e, err := h.s.st.findFree(h.ctx(), id)
	if err != nil || e == nil {
		h.t.Fatalf("free entry %d: %v", id, err)
	}
	return *e
}

func (h *harness) count(sql string, args ...any) int {
	h.t.Helper()
	var n int
	h.scalar(&n, sql, args...)
	return n
}

// The ports of other features, in test-only SQL.

// sqlLessons reads sport_lessons as the catalog does; dates come back in Moscow, as the Kotlin entities read them.
type sqlLessons struct{ d *db.DB }

const lessonSelect = `SELECT l.id, l.section_id, l.section_name, l.section_level, l.lesson_level, l.type_id,
	l.time_slot_id, ts.time_start, ts.time_end, l.building_id, l.teacher_isu,
	COALESCE(t.name, ''), l.room_id, l.room_name, l.starts_at, l.ends_at, l.last_seen_at
	FROM sport_lessons l
	LEFT JOIN sport_time_slots ts ON ts.id = l.time_slot_id
	LEFT JOIN sport_teachers t ON t.isu = l.teacher_isu`

func (l sqlLessons) list(ctx context.Context, where string, args ...any) ([]ports.SportLesson, error) {
	rows, err := l.d.Q(ctx).Query(ctx, lessonSelect+" "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ports.SportLesson
	for rows.Next() {
		var x ports.SportLesson
		var tsStart, tsEnd *string
		if err := rows.Scan(&x.ID, &x.SectionID, &x.SectionName, &x.SectionLevel, &x.LessonLevel, &x.TypeID,
			&x.TimeSlotID, &tsStart, &tsEnd, &x.BuildingID, &x.TeacherISU, &x.TeacherName, &x.RoomID, &x.RoomName,
			&x.Start, &x.End, &x.LastSeenAt); err != nil {
			return nil, err
		}
		if tsStart != nil {
			x.TimeSlotStart = *tsStart
		}
		if tsEnd != nil {
			x.TimeSlotEnd = *tsEnd
		}
		x.Start, x.End, x.LastSeenAt = x.Start.In(platformclock.Moscow), x.End.In(platformclock.Moscow), x.LastSeenAt.In(platformclock.Moscow)
		out = append(out, x)
	}
	return out, rows.Err()
}

func (l sqlLessons) Lesson(ctx context.Context, id int64) (ports.SportLesson, error) {
	found, err := l.FindLesson(ctx, id)
	if err != nil {
		return ports.SportLesson{}, err
	}
	if found == nil {
		return ports.SportLesson{}, apierr.NotFoundf("SportLesson not found with ID: %d", id)
	}
	return *found, nil
}

func (l sqlLessons) FindLesson(ctx context.Context, id int64) (*ports.SportLesson, error) {
	list, err := l.list(ctx, "WHERE l.id = $1", id)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

func (l sqlLessons) LessonsByIDs(ctx context.Context, ids []int64) ([]ports.SportLesson, error) {
	return l.list(ctx, "WHERE l.id = ANY($1)", ids)
}

func (l sqlLessons) LessonsStartingAt(ctx context.Context, start time.Time) ([]ports.SportLesson, error) {
	return l.list(ctx, "WHERE l.starts_at = $1", start)
}

func (l sqlLessons) LessonsFrom(ctx context.Context, start time.Time) ([]ports.SportLesson, error) {
	return l.list(ctx, "WHERE l.starts_at >= $1 ORDER BY l.starts_at, l.id", start)
}

func (l sqlLessons) PlacesLimit(ctx context.Context, id int64) (*int, error) {
	var n *int
	err := l.d.Q(ctx).QueryRow(ctx, `SELECT places_limit FROM sport_lessons WHERE id = $1`, id).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return n, err
}

func (l sqlLessons) IsBooked(ctx context.Context, userID uuid.UUID, lessonID int64) (bool, error) {
	var ok bool
	err := l.d.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sport_bookings WHERE user_id = $1 AND lesson_id = $2)`,
		userID, lessonID).Scan(&ok)
	return ok, err
}

// sqlUsers implements the one UserReader method the queues use.
type sqlUsers struct {
	ports.UserReader
	db *db.DB
}

func (u sqlUsers) User(ctx context.Context, id uuid.UUID) (ports.User, error) {
	var user ports.User
	err := u.db.Q(ctx).QueryRow(ctx, `SELECT id, isu FROM users WHERE id = $1`, id).Scan(&user.ID, &user.ISU)
	if errors.Is(err, pgx.ErrNoRows) {
		return user, apierr.NotFoundf("User not found with ID: %s", id)
	}
	return user, err
}

// lockGate is the owner lock, `SELECT ... FOR UPDATE`, with a test-only gate (Kotlin QueueOwnerLockGate): armed for
// one owner, the first transaction holds its lock until release, so a test can prove the second one blocks on it.
type lockGate struct {
	ports.UserLocker
	db *db.DB

	mu           sync.Mutex
	owner        *uuid.UUID
	visits       atomic.Int32
	firstLocked  chan struct{}
	secondArrive chan struct{}
	releaseFirst chan struct{}
	firstPID     atomic.Int32
	secondPID    atomic.Int32
}

func (g *lockGate) arm(id uuid.UUID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.owner = &id
	g.visits.Store(0)
	g.firstLocked = make(chan struct{})
	g.secondArrive = make(chan struct{})
	g.releaseFirst = make(chan struct{})
}

func (g *lockGate) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.releaseFirst != nil {
		select {
		case <-g.releaseFirst:
		default:
			close(g.releaseFirst)
		}
	}
}

func (g *lockGate) LockByID(ctx context.Context, id uuid.UUID) (bool, error) {
	if err := db.MustTx(ctx); err != nil {
		return false, err
	}
	g.mu.Lock()
	armed := g.owner != nil && *g.owner == id
	g.mu.Unlock()
	if !armed {
		return g.lock(ctx, id)
	}
	visit := g.visits.Add(1)
	var pid int32
	if err := g.db.Q(ctx).QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		return false, err
	}
	if visit == 2 {
		g.secondPID.Store(pid)
		close(g.secondArrive)
	}
	ok, err := g.lock(ctx, id)
	if visit == 1 {
		g.firstPID.Store(pid)
		close(g.firstLocked)
		select {
		case <-g.releaseFirst:
		case <-time.After(15 * time.Second):
			return false, errors.New("first owner transaction was not released")
		}
	}
	return ok, err
}

func (g *lockGate) lock(ctx context.Context, id uuid.UUID) (bool, error) {
	var got uuid.UUID
	err := g.db.Q(ctx).QueryRow(ctx, `SELECT id FROM users WHERE id = $1 FOR UPDATE`, id).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// awaitSecondBlocked waits until the second transaction of the armed owner waits on the first one's row lock.
func (g *lockGate) awaitSecondBlocked(t *testing.T) {
	t.Helper()
	select {
	case <-g.firstLocked:
	case <-time.After(10 * time.Second):
		t.Fatal("first owner transaction did not lock")
	}
	select {
	case <-g.secondArrive:
	case <-time.After(10 * time.Second):
		t.Fatal("second owner transaction did not arrive")
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var blocked bool
		if err := g.db.Pool().QueryRow(context.Background(), `SELECT $1 = ANY(pg_blocking_pids($2))`,
			g.firstPID.Load(), g.secondPID.Load()).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("second transaction did not block on the first owner row")
}

type sqlSettings struct{ d *db.DB }

func (s sqlSettings) Find(ctx context.Context, key string) (*ports.AppSetting, error) {
	var v ports.AppSetting
	err := s.d.Q(ctx).QueryRow(ctx, `SELECT key, value, updated_at, updated_by FROM app_settings WHERE key = $1`, key).
		Scan(&v.Key, &v.Value, &v.UpdatedAt, &v.UpdatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &v, err
}

func (s sqlSettings) Store(ctx context.Context, key, value string, actorID uuid.UUID, at time.Time) error {
	_, err := s.d.Q(ctx).Exec(ctx, `INSERT INTO app_settings (key, value, updated_at, updated_by) VALUES ($1, $2, $3, $4)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at,
			updated_by = EXCLUDED.updated_by`, key, value, at, actorID)
	return err
}

type sqlDevices struct{ d *db.DB }

func (s sqlDevices) HasDeliverableDevice(ctx context.Context, userID uuid.UUID) (bool, error) {
	var ok bool
	err := s.d.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM push_devices WHERE user_id = $1
		AND fcm_token IS NOT NULL AND (alerts_allowed OR platform <> 'IOS'))`, userID).Scan(&ok)
	return ok, err
}

func (s sqlDevices) HasAlertingIOSDevice(ctx context.Context, userID uuid.UUID) (bool, error) {
	var ok bool
	err := s.d.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM push_devices WHERE user_id = $1
		AND fcm_token IS NOT NULL AND alerts_allowed AND platform = 'IOS')`, userID).Scan(&ok)
	return ok, err
}

// The outside world.

type sentPush struct {
	UserID    uuid.UUID
	Type      string
	Payload   any
	ExpiresAt time.Time
	Alert     wire.PushAlert
	Extra     map[string]string
}

type fakePush struct {
	mu   sync.Mutex
	sent []sentPush
	err  error
}

func (f *fakePush) SendData(_ context.Context, userID uuid.UUID, data wire.FcmPayload, expiresAt time.Time,
	alert wire.PushAlert, extra map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, sentPush{userID, data.FcmType(), data, expiresAt, alert, extra})
	return f.err
}

func (f *fakePush) SendTyped(_ context.Context, userID uuid.UUID, typ string, payload any, expiresAt time.Time,
	alert wire.PushAlert) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, sentPush{userID, typ, payload, expiresAt, alert, nil})
	return f.err
}

func (f *fakePush) all() []sentPush {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentPush(nil), f.sent...)
}

type agentEvent struct {
	UserID    uuid.UUID
	Type, Key string
	Payload   any
	ExpiresAt time.Time
}

type fakeEvents struct {
	mu     sync.Mutex
	events []agentEvent
}

func (f *fakeEvents) Append(_ context.Context, userID uuid.UUID, typ, key string, payload any, expiresAt time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, agentEvent{userID, typ, key, payload, expiresAt})
	return true, nil
}

func (f *fakeEvents) all() []agentEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agentEvent(nil), f.events...)
}

type fakeAgents struct {
	mu   sync.Mutex
	live map[uuid.UUID]bool
}

func (f *fakeAgents) IsLive(_ context.Context, userID uuid.UUID, scope wire.ConnectionScope) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return scope == wire.ConnectionScopeSport && f.live[userID], nil
}

func (f *fakeAgents) set(userID uuid.UUID, live bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.live[userID] = live
}

type fakeLease struct {
	held     bool
	fenceErr error
	fences   atomic.Int32
}

func (l *fakeLease) Held() bool { return l.held }

func (l *fakeLease) Fence(ctx context.Context) error {
	if err := db.MustTx(ctx); err != nil {
		return err
	}
	l.fences.Add(1)
	return l.fenceErr
}
