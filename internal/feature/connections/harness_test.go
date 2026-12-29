package connections

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The persistence scenarios of the Kotlin ConnectionsPersistenceTest, ClientPlatformPersistenceTest and
// ConfidentialClientsPersistenceTest share this harness: the whole module on a fresh database, a fake clock, fakes
// for the ports of other features and the module's log in a buffer.

var (
	pgNow        = time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	pgCommitment = func() []byte {
		b := make([]byte, 32)
		for i := range b {
			b[i] = byte(i)
		}
		return b
	}()
	pgBundle = func() []byte {
		b := make([]byte, 80)
		for i := range b {
			b[i] = byte(i * 3)
		}
		return b
	}()
	pgCommitmentTx = b64(pgCommitment)
	pgBundleTx     = b64(pgBundle)
	nextISU        atomic.Int32
)

const (
	pgIP   = "198.51.100.78"
	pgSID  = "8d1f0c2e-1b6a-4c55-9a43-0f2d7e6b1a01"
	pgSID2 = "8d1f0c2e-1b6a-4c55-9a43-0f2d7e6b1a02"
	sportT = "SPORT_FREE_SIGN_LESSONS_PAYLOAD"
	friend = "FRIENDSHIP_EVENT_PAYLOAD"
)

func init() { nextISU.Store(977000) }

type harness struct {
	t        *testing.T
	ctx      context.Context
	db       *db.DB
	clock    *clock.Fake
	m        *Module
	counters *metrics.DailyCounters
	logs     *syncBuffer
	devices  *fakeDevices
	installs *fakeInstalls
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func testConfig() config.Connections {
	return config.Connections{
		AgentEnabled: true, MCPEnabled: true, Liveness: 3 * time.Minute, MaxPerClient: 5,
		WebIdle: 30 * 24 * time.Hour, AdminMaxAge: 7 * 24 * time.Hour, Audience: "https://widgets.alllexey.dev",
		IdentityKeyID: "identity-1",
	}
}

func newHarness(t *testing.T, edit ...func(*config.Connections)) *harness {
	t.Helper()
	cfg := testConfig()
	for _, e := range edit {
		e(&cfg)
	}
	d := pgtest.New(t)
	c := clock.At(pgNow)
	logs := &syncBuffer{}
	h := &harness{
		t: t, ctx: context.Background(), db: d, clock: c, counters: metrics.NewDailyCounters(c), logs: logs,
		devices:  &fakeDevices{byInstall: map[uuid.UUID]ports.InstallDevice{}, unregistered: map[uuid.UUID]int{}},
		installs: &fakeInstalls{},
	}
	users := &dbUsers{db: d}
	h.m = New(Deps{
		DB: d, Clock: c, Log: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Config: cfg, Counters: h.counters, Counts: metrics.NewDailyCounterReader(d),
		Devices: h.devices, Installs: h.installs, Users: users, Locker: users, Push: &fakePush{},
	})
	return h
}

// user inserts an enrolled user with a made-up ISU number.
func (h *harness) user() uuid.UUID {
	h.t.Helper()
	id := uuid.New()
	if _, err := h.db.Pool().Exec(h.ctx, "INSERT INTO users (id, isu, enrolled_at) VALUES ($1, $2, now())", id,
		nextISU.Add(1)); err != nil {
		h.t.Fatal(err)
	}
	return id
}

func (h *harness) request(client wire.ClientType, name string, scopes ...wire.ConnectionScope) wire.CreateChallengeRequest {
	version, platform := "1.2.0", "linux"
	req := wire.CreateChallengeRequest{Kind: wire.PairKindConnect, Client: &client, KeyCommitment: pgCommitmentTx,
		Name: name, Version: &version, Platform: &platform}
	if scopes != nil {
		req.Scopes = &scopes
	}
	return req
}

func (h *harness) create(req wire.CreateChallengeRequest) wire.CreatedChallenge {
	h.t.Helper()
	created, err := h.m.pairing.create(h.ctx, req, pgIP)
	must(h.t, err)
	return created
}

func (h *harness) open(phone uuid.UUID, req wire.CreateChallengeRequest) wire.CreatedChallenge {
	h.t.Helper()
	created := h.create(req)
	_, err := h.m.pairing.open(h.ctx, phone, created.Code, nil)
	must(h.t, err)
	return created
}

func (h *harness) itmoSession() *wire.ItmoSession {
	return &wire.ItmoSession{Sid: pgSID, ExpiresAt: instant(h.clock.Now().Add(90 * 24 * time.Hour))}
}

func approval(bundle string, scopes []wire.ConnectionScope, itmo *wire.ItmoSession) wire.ApprovePairingRequest {
	req := wire.ApprovePairingRequest{Itmo: itmo}
	if bundle != "" {
		req.SealedBundle = &bundle
	}
	if scopes != nil {
		req.Scopes = &scopes
	}
	return req
}

func (h *harness) approve(phone, challenge uuid.UUID, req wire.ApprovePairingRequest) (uuid.UUID, error) {
	return h.m.pairing.approve(h.ctx, phone, challenge, req)
}

func (h *harness) claim(created wire.CreatedChallenge) (claim, error) {
	return h.m.pairing.claim(h.ctx, created.ChallengeID, created.ClaimSecret, nil)
}

func (h *harness) claimed(created wire.CreatedChallenge) claim {
	h.t.Helper()
	c, err := h.claim(created)
	must(h.t, err)
	if c.waiting {
		h.t.Fatalf("the claim still waits")
	}
	return c
}

// connect is a claimed connection: its token and id.
func (h *harness) connect(phone uuid.UUID, client wire.ClientType, scopes ...wire.ConnectionScope) (string, uuid.UUID) {
	h.t.Helper()
	created := h.open(phone, h.request(client, "nas", scopes...))
	req := approval("", nil, nil)
	if client != wire.ClientTypeWeb {
		req = approval(pgBundleTx, scopes, h.itmoSession())
	}
	_, err := h.approve(phone, created.ChallengeID, req)
	must(h.t, err)
	c := h.claimed(created)
	if c.token == nil {
		h.t.Fatalf("a connection without a token")
	}
	return *c.token, c.connection.ID
}

func (h *harness) resolve(token string) *auth.Connection {
	h.t.Helper()
	c, err := h.m.resolver.Resolve(h.ctx, token)
	must(h.t, err)
	return c
}

// isClientSession: a token of some user with this session is refused as a client's.
func (h *harness) isClientSession(sid string) bool {
	h.t.Helper()
	rows, err := h.db.Pool().Query(h.ctx, "SELECT isu FROM users")
	must(h.t, err)
	isus, err := pgx.CollectRows(rows, pgx.RowTo[int])
	must(h.t, err)
	return slices.ContainsFunc(isus, func(isu int) bool { return h.isClientSessionOf(sid, isu) })
}

func (h *harness) isClientSessionOf(sid string, isu int) bool {
	h.t.Helper()
	ok, err := h.m.resolver.IsClientSession(h.ctx, sid, isu)
	must(h.t, err)
	return ok
}

// holdsSession: a connection or a delivery still stores the session id.
func (h *harness) holdsSession(sid string) bool {
	h.t.Helper()
	return h.count(`SELECT (SELECT count(*) FROM connections WHERE itmo_sid = $1 AND itmo_expires_at > $2)
		+ (SELECT count(*) FROM connection_session_deliveries WHERE sid = $1 AND sid_expires_at > $2)`, sid, h.clock.Now()) > 0
}

func (h *harness) expireChallenges() { h.t.Helper(); must(h.t, h.m.jobs.expireChallenges(h.ctx)) }

func (h *harness) purge() { h.t.Helper(); must(h.t, h.m.jobs.retention(h.ctx)) }

func (h *harness) devicesOf(phone uuid.UUID, install *uuid.UUID) wire.UserDevices {
	h.t.Helper()
	d, err := h.m.service.devices(h.ctx, phone, install)
	must(h.t, err)
	return d
}

func (h *harness) bundleOf(challenge uuid.UUID) []byte {
	h.t.Helper()
	var b []byte
	must(h.t, h.db.Pool().QueryRow(h.ctx, "SELECT sealed_bundle FROM connection_pair_challenges WHERE id = $1",
		challenge).Scan(&b))
	return b
}

func (h *harness) count(query string, args ...any) int {
	h.t.Helper()
	var n int
	must(h.t, h.db.Pool().QueryRow(h.ctx, query, args...).Scan(&n))
	return n
}

func granted(c wire.ConnectionInfo) []wire.ConnectionScope {
	var out []wire.ConnectionScope
	for _, s := range c.Scopes {
		if s.Granted {
			out = append(out, s.Scope.ID)
		}
	}
	return out
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%v", err)
	}
}

// wantCode fails unless err is an API error of code.
func wantCode(t testing.TB, err error, code apierr.Code) {
	t.Helper()
	var e *apierr.Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

// dbUsers reads and locks the users table, as the users feature does.
type dbUsers struct {
	ports.UserReader
	db *db.DB
}

func (u *dbUsers) FindByID(ctx context.Context, id uuid.UUID) (*ports.User, error) {
	var out ports.User
	err := u.db.Q(ctx).QueryRow(ctx, "SELECT id, isu, name, created_at FROM users WHERE id = $1", id).
		Scan(&out.ID, &out.ISU, &out.Name, &out.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (u *dbUsers) LockByID(ctx context.Context, id uuid.UUID) (bool, error) {
	var one int
	err := u.db.Q(ctx).QueryRow(ctx, "SELECT 1 FROM users WHERE id = $1 FOR UPDATE", id).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (u *dbUsers) LockByISU(ctx context.Context, isu int) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := u.db.Q(ctx).QueryRow(ctx, "SELECT id FROM users WHERE isu = $1 FOR UPDATE", isu).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	return id, err == nil, err
}

type fakeDevices struct {
	mu           sync.Mutex
	byInstall    map[uuid.UUID]ports.InstallDevice
	unregistered map[uuid.UUID]int
}

func (f *fakeDevices) DevicesByInstall(context.Context, uuid.UUID) (map[uuid.UUID]ports.InstallDevice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[uuid.UUID]ports.InstallDevice{}
	for k, v := range f.byInstall {
		out[k] = v
	}
	return out, nil
}

func (f *fakeDevices) UnregisterInstall(_ context.Context, _ uuid.UUID, install uuid.UUID) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.unregistered[install], nil
}

type fakeInstalls struct {
	mu        sync.Mutex
	installs  []ports.ClientInstall
	signedOut []uuid.UUID
}

func (f *fakeInstalls) Installs(context.Context, uuid.UUID) ([]ports.ClientInstall, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ports.ClientInstall(nil), f.installs...), nil
}

func (f *fakeInstalls) HasInstallSession(_ context.Context, sid string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, install := range f.installs {
		if install.ItmoSid != nil && *install.ItmoSid == sid {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeInstalls) MarkPushSignedOut(_ context.Context, _ uuid.UUID, install uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signedOut = append(f.signedOut, install)
	return nil
}

type sentPush struct {
	user      uuid.UUID
	typ       string
	payload   any
	expiresAt time.Time
	alert     wire.PushAlert
}

type fakePush struct {
	mu   sync.Mutex
	sent []sentPush
	err  error
}

func (f *fakePush) SendData(context.Context, uuid.UUID, wire.FcmPayload, time.Time, wire.PushAlert, map[string]string) error {
	return errors.New("connections sends no FcmPayload")
}

func (f *fakePush) SendTyped(_ context.Context, user uuid.UUID, typ string, payload any, expiresAt time.Time, alert wire.PushAlert) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, sentPush{user, typ, payload, expiresAt, alert})
	return f.err
}

func instant(t time.Time) jsonx.Instant { return jsonx.NewInstant(t) }

func (u *dbUsers) ISUOf(ctx context.Context, id uuid.UUID) (int, error) {
	var isu int
	err := u.db.Q(ctx).QueryRow(ctx, "SELECT isu FROM users WHERE id = $1", id).Scan(&isu)
	return isu, err
}
