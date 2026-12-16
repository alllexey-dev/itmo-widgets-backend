package credentials

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

var storeNow = time.Date(2026, 9, 8, 21, 0, 0, 123_000_000, time.UTC)

// pausingClock is a fixed clock that can hold the next reads: the store reads the time only while it holds its row
// locks, so a held read keeps a transaction inside its locks.
type pausingClock struct {
	now    time.Time
	mu     sync.Mutex
	pauses []*clockPause
}

type clockPause struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (c *pausingClock) Now() time.Time {
	c.mu.Lock()
	var p *clockPause
	if len(c.pauses) > 0 {
		p, c.pauses = c.pauses[0], c.pauses[1:]
	}
	c.mu.Unlock()
	if p != nil {
		close(p.entered)
		select {
		case <-p.release:
		case <-time.After(10 * time.Second):
		}
	}
	return c.now
}

func (c *pausingClock) pauseNextRead() *clockPause {
	p := &clockPause{entered: make(chan struct{}), release: make(chan struct{})}
	c.mu.Lock()
	c.pauses = append(c.pauses, p)
	c.mu.Unlock()
	return p
}

func (p *clockPause) awaitEntered(t *testing.T) {
	t.Helper()
	select {
	case <-p.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the transaction did not take its row lock")
	}
}

func (p *clockPause) free() { p.once.Do(func() { close(p.release) }) }

type recordedReplacements struct {
	mu     sync.Mutex
	events []wire.ServiceCredential
	inTx   bool
}

func (r *recordedReplacements) CredentialReplaced(ctx context.Context, credential wire.ServiceCredential) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, credential)
	r.inTx = r.inTx || db.Active(ctx)
	return nil
}

type storeHarness struct {
	t            *testing.T
	db           *db.DB
	clock        *pausingClock
	store        *Store
	replacements *recordedReplacements
}

func newStoreHarness(t *testing.T) *storeHarness {
	d := pgtest.New(t)
	c := &pausingClock{now: storeNow}
	r := &recordedReplacements{}
	s := NewStore(d, c, audit.New(d, c), func() []ports.CredentialReplacedListener {
		return []ports.CredentialReplacedListener{r}
	})
	return &storeHarness{t: t, db: d, clock: c, store: s, replacements: r}
}

func (h *storeHarness) exec(sql string, args ...any) {
	h.t.Helper()
	ctx := context.Background()
	if _, err := h.db.Q(ctx).Exec(ctx, sql, args...); err != nil {
		h.t.Fatalf("exec: %v", err)
	}
}

type credentialRow struct {
	status    string
	source    *string
	lastError *string
}

func (r credentialRow) String() string {
	show := func(s *string) string {
		if s == nil {
			return "null"
		}
		return *s
	}
	return fmt.Sprintf("(%s, %s, %s)", r.status, show(r.source), show(r.lastError))
}

func sp(s string) *string { return &s }

func (h *storeHarness) row(c wire.ServiceCredential) credentialRow {
	h.t.Helper()
	ctx := context.Background()
	var r credentialRow
	err := h.db.Q(ctx).QueryRow(ctx, `SELECT status, updated_source, last_error FROM service_credentials WHERE key = $1`,
		string(c)).Scan(&r.status, &r.source, &r.lastError)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h *storeHarness) assertRow(c wire.ServiceCredential, status string, source, lastError *string) {
	h.t.Helper()
	want := credentialRow{status, source, lastError}
	if got := h.row(c); got.String() != want.String() {
		h.t.Fatalf("%s: row %v, want %v", c, got, want)
	}
}

func (h *storeHarness) updatedAt() map[string]time.Time {
	h.t.Helper()
	ctx := context.Background()
	rows, err := h.db.Q(ctx).Query(ctx, `SELECT key, updated_at FROM service_credentials`)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var k string
		var at time.Time
		if err := rows.Scan(&k, &at); err != nil {
			h.t.Fatal(err)
		}
		out[k] = at
	}
	return out
}

func sameTimes(a, b map[string]time.Time) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if !b[k].Equal(v) {
			return false
		}
	}
	return true
}

// databaseSnapshot reads the three My ITMO rows directly.
func (h *storeHarness) databaseSnapshot() tokenSnapshot {
	h.t.Helper()
	ctx := context.Background()
	rows, err := h.db.Q(ctx).Query(ctx, `SELECT key, value, expires_at FROM service_credentials`)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var s tokenSnapshot
	for rows.Next() {
		var k string
		var v *string
		var at *time.Time
		if err := rows.Scan(&k, &v, &at); err != nil {
			h.t.Fatal(err)
		}
		var exp time.Time
		if at != nil {
			exp = at.UTC()
		}
		switch wire.ServiceCredential(k) {
		case wire.ServiceCredentialMyItmoAccessToken:
			s.accessToken, s.accessExpiresAt = v, exp
		case wire.ServiceCredentialMyItmoRefreshToken:
			s.refreshToken, s.refreshExpiresAt = v, exp
		case wire.ServiceCredentialMyItmoIdToken:
			s.idToken = v
		}
	}
	return s
}

func tokens(label string) tokenSet {
	return tokenSet{
		accessToken:      "synthetic-access-" + label,
		accessExpiresAt:  storeNow.Add(time.Hour),
		refreshToken:     "synthetic-refresh-" + label,
		refreshExpiresAt: storeNow.Add(24 * time.Hour),
		idToken:          "synthetic-id-" + label,
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

func assertBundle(t *testing.T, want tokenSet, got tokenSnapshot) {
	t.Helper()
	if deref(got.accessToken) != want.accessToken || !got.accessExpiresAt.Equal(want.accessExpiresAt) ||
		deref(got.refreshToken) != want.refreshToken || !got.refreshExpiresAt.Equal(want.refreshExpiresAt) ||
		deref(got.idToken) != want.idToken {
		t.Fatalf("bundle %s/%v/%s/%v/%s, want %s/%v/%s/%v/%s", deref(got.accessToken), got.accessExpiresAt,
			deref(got.refreshToken), got.refreshExpiresAt, deref(got.idToken), want.accessToken, want.accessExpiresAt,
			want.refreshToken, want.refreshExpiresAt, want.idToken)
	}
}

func assertTokens(t *testing.T, want tokenSet, got *tokenSet) {
	t.Helper()
	if got == nil {
		t.Fatal("no session")
	}
	if got.accessToken != want.accessToken || !got.accessExpiresAt.Equal(want.accessExpiresAt) ||
		got.refreshToken != want.refreshToken || !got.refreshExpiresAt.Equal(want.refreshExpiresAt) ||
		got.idToken != want.idToken {
		t.Fatalf("session %s/%v/%s/%v/%s, want %+v", got.accessToken, got.accessExpiresAt, got.refreshToken,
			got.refreshExpiresAt, got.idToken, want)
	}
}

// manager is the token manager over the store; its ITMO.ID endpoint is unused unless a test sets one.
func (h *storeHarness) manager() *tokenManager {
	return newTokenManager(h.store, nil, h.clock, "")
}

func (h *storeHarness) rotate(set tokenSet) {
	h.t.Helper()
	if err := h.store.rotateMyItmo(context.Background(), set, nil); err != nil {
		h.t.Fatal(err)
	}
}

func (h *storeHarness) admin() uuid.UUID {
	h.t.Helper()
	id := uuid.New()
	h.exec(`INSERT INTO users (id, isu, name) VALUES ($1, 962101, 'Synthetic admin')`, id)
	h.exec(`INSERT INTO user_settings (user_id) VALUES ($1)`, id)
	return id
}

type auditRow struct{ action, target, details string }

func (h *storeHarness) auditRows(admin uuid.UUID) []auditRow {
	h.t.Helper()
	ctx := context.Background()
	rows, err := h.db.Q(ctx).Query(ctx, `SELECT action, target, coalesce(details, '<null>') FROM admin_audit
		WHERE actor_id = $1 ORDER BY target`, admin)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out []auditRow
	for rows.Next() {
		var r auditRow
		if err := rows.Scan(&r.action, &r.target, &r.details); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func (h *storeHarness) rejectCommits() {
	// A deferred failure proves the write commits before it reports success.
	h.exec(`CREATE FUNCTION token_test_reject_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'Synthetic credential commit rejection' USING ERRCODE = '23514';
		END;
		$$`)
	h.exec(`CREATE CONSTRAINT TRIGGER token_test_reject_commit AFTER UPDATE ON service_credentials
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION token_test_reject_commit()`)
}

func assertCheckViolation(t *testing.T, err error) {
	t.Helper()
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "23514" {
		t.Fatalf("error %v, want the check violation", err)
	}
}

const geminiPrefix = "AIza"

// geminiKey is built from parts, so a search for leaked keys stays empty.
var geminiKey = geminiPrefix + strings.Repeat("0", 35)

func TestRotationCommitsTheWholeBundleDespiteAnOuterRollback(t *testing.T) {
	h := newStoreHarness(t)
	h.rotate(tokens("old"))
	rotated := tokens("rotated")
	ctx := context.Background()

	err := h.db.InTx(ctx, func(ctx context.Context) error {
		if err := h.store.rotateMyItmo(ctx, rotated, nil); err != nil {
			return err
		}
		return errors.New("synthetic failure after rotation")
	})

	if err == nil {
		t.Fatal("the outer transaction committed")
	}
	assertBundle(t, rotated, h.databaseSnapshot())
	snap, err := h.store.myItmoSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assertBundle(t, rotated, snap)
}

func TestSessionIsTheStoredBundleNothingWithoutARefreshTokenAndAPlaceholderBeforeTheFirstRefresh(t *testing.T) {
	h := newStoreHarness(t)
	m := h.manager()
	ctx := context.Background()

	if s, err := m.session(ctx); err != nil || s != nil {
		t.Fatalf("session %v, %v; want none", s, err)
	}

	if err := h.store.InitializeFromBootstrap(ctx, wire.ServiceCredentialMyItmoRefreshToken, sp("synthetic-seed")); err != nil {
		t.Fatal(err)
	}
	seeded, err := m.session(ctx)
	if err != nil || seeded == nil {
		t.Fatalf("session %v, %v", seeded, err)
	}
	if seeded.refreshToken != "synthetic-seed" || !seeded.refreshExpiresAt.Equal(storeNow.Add(30*24*time.Hour)) {
		t.Fatalf("seeded session %s %v", seeded.refreshToken, seeded.refreshExpiresAt)
	}
	// Expired, so the client refreshes before it sends the placeholder anywhere.
	if !seeded.accessExpiresAt.Equal(time.Unix(0, 0)) || seeded.accessToken != notIssued || seeded.idToken != notIssued {
		t.Fatalf("placeholder %s %v %s", seeded.accessToken, seeded.accessExpiresAt, seeded.idToken)
	}

	h.rotate(tokens("rotated"))
	s, err := m.session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assertTokens(t, tokens("rotated"), s)
}

func TestReadOfEmptyRowsIsAnEmptySnapshotAndWritesNothing(t *testing.T) {
	h := newStoreHarness(t)
	ctx := context.Background()
	before := h.updatedAt()

	snap, err := h.store.myItmoSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.accessToken != nil || !snap.accessExpiresAt.IsZero() || snap.refreshToken != nil ||
		!snap.refreshExpiresAt.IsZero() || snap.idToken != nil {
		t.Fatal("the snapshot of empty rows is not empty")
	}
	if v, err := h.store.Value(ctx, wire.ServiceCredentialIsuKeycloakIdentity); err != nil || v != nil {
		t.Fatalf("value %v, %v", v, err)
	}
	if !sameTimes(before, h.updatedAt()) {
		t.Fatal("a read wrote")
	}
}

func TestBlankBootstrapWritesNothing(t *testing.T) {
	h := newStoreHarness(t)
	ctx := context.Background()
	before := h.updatedAt()

	for _, seed := range []*string{nil, sp(" "), sp("")} {
		if err := h.store.InitializeFromBootstrap(ctx, wire.ServiceCredentialMyItmoRefreshToken, seed); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.store.InitializeFromBootstrap(ctx, wire.ServiceCredentialIsuKeycloakIdentity, sp("")); err != nil {
		t.Fatal(err)
	}

	if !sameTimes(before, h.updatedAt()) {
		t.Fatal("a blank seed wrote")
	}
	for _, c := range credentials {
		h.assertRow(c, "MISSING", nil, nil)
	}
}

func TestBootstrapFillsAMissingRefreshTokenWithoutReplacingTheAccessAndIDTokens(t *testing.T) {
	h := newStoreHarness(t)
	partial := tokens("partial")
	h.rotate(partial)
	h.exec(`UPDATE service_credentials SET value = NULL, expires_at = NULL, status = 'MISSING'
		WHERE key = 'MY_ITMO_REFRESH_TOKEN'`)

	if err := h.store.InitializeFromBootstrap(context.Background(), wire.ServiceCredentialMyItmoRefreshToken, sp(" synthetic-first-seed ")); err != nil {
		t.Fatal(err)
	}

	stored := h.databaseSnapshot()
	if deref(stored.accessToken) != partial.accessToken || !stored.accessExpiresAt.Equal(partial.accessExpiresAt) ||
		deref(stored.idToken) != partial.idToken {
		t.Fatal("the seed touched the issued tokens")
	}
	if deref(stored.refreshToken) != "synthetic-first-seed" || !stored.refreshExpiresAt.Equal(storeNow.Add(30*24*time.Hour)) {
		t.Fatalf("seeded %s %v", deref(stored.refreshToken), stored.refreshExpiresAt)
	}
	h.assertRow(wire.ServiceCredentialMyItmoRefreshToken, "UNKNOWN", sp("SEED"), nil)
}

func TestTheGeminiSeedFillsOnlyAnEmptyRow(t *testing.T) {
	h := newStoreHarness(t)
	ctx := context.Background()

	if err := h.store.InitializeFromBootstrap(ctx, wire.ServiceCredentialGeminiApiKey, sp(" "+geminiKey+" ")); err != nil {
		t.Fatal(err)
	}
	h.assertRow(wire.ServiceCredentialGeminiApiKey, "UNKNOWN", sp("SEED"), nil)
	if v, _ := h.store.Value(ctx, wire.ServiceCredentialGeminiApiKey); deref(v) != geminiKey {
		t.Fatal("the trimmed seed is not stored")
	}
	if st, _ := h.store.State(ctx, wire.ServiceCredentialGeminiApiKey); st.ExpiresAt != nil {
		t.Fatal("a Gemini key got an expiry")
	}

	admin := h.admin()
	replaced := geminiPrefix + strings.Repeat("1", 35)
	if err := h.store.Replace(ctx, wire.ServiceCredentialGeminiApiKey, replaced, admin); err != nil {
		t.Fatal(err)
	}
	if err := h.store.InitializeFromBootstrap(ctx, wire.ServiceCredentialGeminiApiKey, &geminiKey); err != nil {
		t.Fatal(err)
	}

	if v, _ := h.store.Value(ctx, wire.ServiceCredentialGeminiApiKey); deref(v) != replaced {
		t.Fatal("the seed replaced a stored key")
	}
	h.assertRow(wire.ServiceCredentialGeminiApiKey, "UNKNOWN", sp("ADMIN"), nil)
	h.assertRow(wire.ServiceCredentialIsuKeycloakIdentity, "MISSING", nil, nil)
}

func TestAStaleBootstrapAndARepeatedSeedKeepTheRotatedBundle(t *testing.T) {
	h := newStoreHarness(t)
	ctx := context.Background()
	if err := h.store.InitializeFromBootstrap(ctx, wire.ServiceCredentialMyItmoRefreshToken, sp("synthetic-old-seed")); err != nil {
		t.Fatal(err)
	}
	rotated := tokens("rotated")
	h.rotate(rotated)

	if err := h.store.InitializeFromBootstrap(ctx, wire.ServiceCredentialMyItmoRefreshToken, sp("synthetic-old-seed")); err != nil {
		t.Fatal(err)
	}
	// A new process seeds again before its first read.
	m := newTokenManager(h.store, nil, h.clock, "synthetic-old-seed")
	s, err := m.session(ctx)
	if err != nil {
		t.Fatal(err)
	}

	assertBundle(t, rotated, h.databaseSnapshot())
	assertTokens(t, rotated, s)
	h.assertRow(wire.ServiceCredentialMyItmoRefreshToken, "OK", sp("ROTATION"), nil)
}

func TestConcurrentBootstrapWritesTheSeedOnce(t *testing.T) {
	h := newStoreHarness(t)
	ctx := context.Background()
	pause := h.clock.pauseNextRead()
	defer pause.free()

	first := make(chan error, 1)
	go func() {
		first <- h.store.InitializeFromBootstrap(ctx, wire.ServiceCredentialMyItmoRefreshToken, sp("synthetic-first-seed"))
	}()
	pause.awaitEntered(t)
	second := make(chan error, 1)
	go func() {
		second <- h.store.InitializeFromBootstrap(ctx, wire.ServiceCredentialMyItmoRefreshToken, sp("synthetic-second-seed"))
	}()
	time.Sleep(100 * time.Millisecond) // the second waits for the first's row lock
	pause.free()
	for _, done := range []chan error{first, second} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}

	snap := h.databaseSnapshot()
	if deref(snap.refreshToken) != "synthetic-first-seed" || !snap.refreshExpiresAt.Equal(storeNow.Add(30*24*time.Hour)) {
		t.Fatalf("stored %s", deref(snap.refreshToken))
	}
	h.assertRow(wire.ServiceCredentialMyItmoRefreshToken, "UNKNOWN", sp("SEED"), nil)
}

func TestConcurrentRotationsAndReadsNeverSeeAMixedBundle(t *testing.T) {
	h := newStoreHarness(t)
	ctx := context.Background()
	m := h.manager()
	original, firstBundle, secondBundle := tokens("original"), tokens("first"), tokens("second")
	h.rotate(original)
	firstPause := h.clock.pauseNextRead()
	secondPause := h.clock.pauseNextRead()
	defer firstPause.free()
	defer secondPause.free()
	read := func() *tokenSet {
		s, err := m.session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	first := make(chan error, 1)
	go func() { first <- h.store.rotateMyItmo(ctx, firstBundle, nil) }()
	firstPause.awaitEntered(t)
	second := make(chan error, 1)
	go func() { second <- h.store.rotateMyItmo(ctx, secondBundle, nil) }()
	time.Sleep(100 * time.Millisecond)
	assertTokens(t, original, read())
	assertBundle(t, original, h.databaseSnapshot())

	firstPause.free()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	secondPause.awaitEntered(t)
	assertTokens(t, firstBundle, read())
	assertBundle(t, firstBundle, h.databaseSnapshot())

	secondPause.free()
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	assertTokens(t, secondBundle, read())
	assertBundle(t, secondBundle, h.databaseSnapshot())
}

func TestSnapshotsAreDetachedAndTheirTextHidesCredentials(t *testing.T) {
	h := newStoreHarness(t)
	ctx := context.Background()
	h.rotate(tokens("old"))
	snap, err := h.store.myItmoSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.rotate(tokens("new"))

	assertBundle(t, tokens("old"), snap)
	now, _ := h.store.myItmoSnapshot(ctx)
	assertBundle(t, tokens("new"), now)
	for _, text := range []string{fmt.Sprint(snap), fmt.Sprintf("%v %+v %#v", snap, snap, snap), fmt.Sprintf("%+v %#v", tokens("x"), tokens("x"))} {
		if strings.Contains(text, "synthetic") {
			t.Fatalf("text shows a token: %s", text)
		}
	}
	if fmt.Sprint(snap) != "MyItmoTokenSnapshot(redacted)" {
		t.Fatal(fmt.Sprint(snap))
	}
}

func TestACommitFailureOfARotationPropagatesAndKeepsTheOldBundle(t *testing.T) {
	h := newStoreHarness(t)
	ctx := context.Background()
	original := tokens("original")
	h.rotate(original)
	h.rejectCommits()

	err := h.store.rotateMyItmo(ctx, tokens("rejected"), nil)

	assertCheckViolation(t, err)
	assertBundle(t, original, h.databaseSnapshot())
	s, _ := h.manager().session(ctx)
	assertTokens(t, original, s)
}

func TestMyItmoRotationMarksTheRefreshTokenUsedRenewedAndClearsTheLastError(t *testing.T) {
	h := newStoreHarness(t)
	ctx := context.Background()
	if err := h.store.InitializeFromBootstrap(ctx, wire.ServiceCredentialMyItmoRefreshToken, sp("synthetic-seed")); err != nil {
		t.Fatal(err)
	}
	if err := h.store.RecordAuthFailure(ctx, "sport"); err != nil {
		t.Fatal(err)
	}
	h.assertRow(wire.ServiceCredentialMyItmoRefreshToken, "FAILED", sp("SEED"), sp("AUTH sport"))

	h.rotate(tokens("rotated"))

	refresh, err := h.store.State(ctx, wire.ServiceCredentialMyItmoRefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if refresh.Status != wire.ServiceCredentialStatusOk || !refresh.LastUsedAt.Equal(storeNow) ||
		!refresh.LastRenewedAt.Equal(storeNow) || refresh.LastError != nil || refresh.UpdatedBy != nil {
		t.Fatalf("state %+v", refresh)
	}
	h.assertRow(wire.ServiceCredentialMyItmoRefreshToken, "OK", sp("ROTATION"), nil)
}

func TestRenewalStoresARotatedValueOnlyWhenThereIsOne(t *testing.T) {
	h := newStoreHarness(t)
	ctx := context.Background()
	isu := wire.ServiceCredentialIsuKeycloakIdentity
	if err := h.store.InitializeFromBootstrap(ctx, isu, sp("synthetic-cookie")); err != nil {
		t.Fatal(err)
	}
	h.assertRow(isu, "UNKNOWN", sp("SEED"), nil)
	if st, _ := h.store.State(ctx, isu); st.ExpiresAt != nil {
		t.Fatal("a seeded cookie got an expiry")
	}

	if err := h.store.RecordRenewal(ctx, isu, nil, nil); err != nil {
		t.Fatal(err)
	}
	st, _ := h.store.State(ctx, isu)
	h.assertRow(isu, "OK", sp("SEED"), nil)
	if !st.LastUsedAt.Equal(storeNow) || !st.LastRenewedAt.Equal(storeNow) {
		t.Fatalf("state %+v", st)
	}
	if v, _ := h.store.Value(ctx, isu); deref(v) != "synthetic-cookie" {
		t.Fatal("the value changed")
	}

	expiresAt := storeNow.Add(90 * 24 * time.Hour)
	if err := h.store.RecordRenewal(ctx, isu, sp("synthetic-cookie-rotated"), &expiresAt); err != nil {
		t.Fatal(err)
	}
	st, _ = h.store.State(ctx, isu)
	h.assertRow(isu, "OK", sp("ROTATION"), nil)
	if st.ExpiresAt == nil || !st.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("expiry %v", st.ExpiresAt)
	}
	if v, _ := h.store.Value(ctx, isu); deref(v) != "synthetic-cookie-rotated" {
		t.Fatal("the rotated value is not stored")
	}
}

func TestUseAndFailuresRecordStatusAndErrorWhileARowWithoutValueStaysMissing(t *testing.T) {
	h := newStoreHarness(t)
	ctx := context.Background()
	isu := wire.ServiceCredentialIsuKeycloakIdentity
	if err := h.store.InitializeFromBootstrap(ctx, isu, sp("synthetic-cookie")); err != nil {
		t.Fatal(err)
	}

	if err := h.store.RecordUse(ctx, isu); err != nil {
		t.Fatal(err)
	}
	h.assertRow(isu, "OK", sp("SEED"), nil)
	if st, _ := h.store.State(ctx, isu); !st.LastUsedAt.Equal(storeNow) {
		t.Fatal("use not recorded")
	}

	if err := h.store.RecordFailure(ctx, isu, wire.ServiceCredentialStatusExpired, "EXPIRED login"); err != nil {
		t.Fatal(err)
	}
	h.assertRow(isu, "EXPIRED", sp("SEED"), sp("EXPIRED login"))
	if st, _ := h.store.State(ctx, isu); !st.LastErrorAt.Equal(storeNow) {
		t.Fatal("error time not recorded")
	}

	if err := h.store.RecordFailure(ctx, isu, wire.ServiceCredentialStatusFailed, "HTTP 503 members/93724"); err != nil {
		t.Fatal(err)
	}
	h.assertRow(isu, "FAILED", sp("SEED"), sp("HTTP 503 members/93724"))

	id := wire.ServiceCredentialMyItmoIdToken
	if err := h.store.RecordUse(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := h.store.RecordFailure(ctx, id, wire.ServiceCredentialStatusFailed, strings.Repeat("x", 400)); err != nil {
		t.Fatal(err)
	}
	h.assertRow(id, "MISSING", nil, sp(strings.Repeat("x", 300)))
	if st, _ := h.store.State(ctx, id); st.LastUsedAt != nil {
		t.Fatal("a missing row was used")
	}
	before := h.updatedAt()
	if err := h.store.RecordFailure(ctx, isu, wire.ServiceCredentialStatusOk, "OK"); err == nil {
		t.Fatal("OK is no failure status")
	}
	if !sameTimes(before, h.updatedAt()) {
		t.Fatal("a refused failure wrote")
	}
}

func TestAdminReplacementOfTheISUCookieIsAuditedOnceAndAnnounced(t *testing.T) {
	h := newStoreHarness(t)
	ctx := context.Background()
	isu := wire.ServiceCredentialIsuKeycloakIdentity
	admin := h.admin()
	if err := h.store.InitializeFromBootstrap(ctx, isu, sp("synthetic-cookie")); err != nil {
		t.Fatal(err)
	}
	if err := h.store.RecordFailure(ctx, isu, wire.ServiceCredentialStatusExpired, "EXPIRED login"); err != nil {
		t.Fatal(err)
	}

	if err := h.store.Replace(ctx, isu, "synthetic-admin-cookie", admin); err != nil {
		t.Fatal(err)
	}

	st, _ := h.store.State(ctx, isu)
	if st.Status != wire.ServiceCredentialStatusUnknown || st.UpdatedBy == nil || *st.UpdatedBy != admin ||
		st.LastError != nil || st.LastErrorAt != nil || st.ExpiresAt != nil {
		t.Fatalf("state %+v", st)
	}
	h.assertRow(isu, "UNKNOWN", sp("ADMIN"), nil)
	if v, _ := h.store.Value(ctx, isu); deref(v) != "synthetic-admin-cookie" {
		t.Fatal("not replaced")
	}
	rows := h.auditRows(admin)
	if len(rows) != 1 || rows[0] != (auditRow{"SERVICE_CREDENTIAL_REPLACED", "credential:ISU_KEYCLOAK_IDENTITY", "<null>"}) {
		t.Fatalf("audit %v", rows)
	}
	if len(h.replacements.events) != 1 || h.replacements.events[0] != isu || h.replacements.inTx {
		t.Fatalf("events %v (in a transaction: %v)", h.replacements.events, h.replacements.inTx)
	}
}

func TestAReplacementInsideAnOuterTransactionCommitsOnItsOwn(t *testing.T) {
	h := newStoreHarness(t)
	ctx := context.Background()
	admin := h.admin()

	err := h.db.InTx(ctx, func(ctx context.Context) error {
		if err := h.store.Replace(ctx, wire.ServiceCredentialGeminiApiKey, geminiKey, admin); err != nil {
			return err
		}
		return errors.New("synthetic failure after the replacement")
	})

	if err == nil {
		t.Fatal("the outer transaction committed")
	}
	if v, _ := h.store.Value(ctx, wire.ServiceCredentialGeminiApiKey); deref(v) != geminiKey {
		t.Fatal("the replacement rolled back with the caller")
	}
	if len(h.auditRows(admin)) != 1 || len(h.replacements.events) != 1 || h.replacements.inTx {
		t.Fatal("the audit or the announcement is missing")
	}
}

func TestReplacingTheMyItmoRefreshTokenClearsTheTokensItIssuedAndOtherKeysAreRefused(t *testing.T) {
	h := newStoreHarness(t)
	ctx := context.Background()
	admin := h.admin()
	h.rotate(tokens("rotated"))

	if err := h.store.Replace(ctx, wire.ServiceCredentialMyItmoRefreshToken, "synthetic-admin-refresh", admin); err != nil {
		t.Fatal(err)
	}

	snap := h.databaseSnapshot()
	if deref(snap.refreshToken) != "synthetic-admin-refresh" || !snap.refreshExpiresAt.Equal(storeNow.Add(30*24*time.Hour)) {
		t.Fatalf("refresh %s %v", deref(snap.refreshToken), snap.refreshExpiresAt)
	}
	h.assertRow(wire.ServiceCredentialMyItmoRefreshToken, "UNKNOWN", sp("ADMIN"), nil)
	h.assertRow(wire.ServiceCredentialMyItmoAccessToken, "MISSING", nil, nil)
	h.assertRow(wire.ServiceCredentialMyItmoIdToken, "MISSING", nil, nil)
	if st, _ := h.store.State(ctx, wire.ServiceCredentialMyItmoAccessToken); st.UpdatedBy != nil || st.ExpiresAt != nil {
		t.Fatalf("access state %+v", st)
	}

	before := h.updatedAt()
	auditBefore := h.auditRows(admin)
	if err := h.store.Replace(ctx, wire.ServiceCredentialMyItmoAccessToken, "synthetic-access", admin); err == nil {
		t.Fatal("the access token was replaced")
	}
	if err := h.store.InitializeFromBootstrap(ctx, wire.ServiceCredentialMyItmoIdToken, sp("synthetic-id")); err == nil {
		t.Fatal("the id token was seeded")
	}
	if !sameTimes(before, h.updatedAt()) || len(h.auditRows(admin)) != len(auditBefore) {
		t.Fatal("a refused call wrote")
	}
	if len(h.replacements.events) != 1 || h.replacements.events[0] != wire.ServiceCredentialMyItmoRefreshToken {
		t.Fatalf("events %v", h.replacements.events)
	}
}

func TestStatesAndRowTextNeverContainValues(t *testing.T) {
	h := newStoreHarness(t)
	ctx := context.Background()
	h.rotate(tokens("visible"))
	if err := h.store.InitializeFromBootstrap(ctx, wire.ServiceCredentialIsuKeycloakIdentity, sp("synthetic-cookie")); err != nil {
		t.Fatal(err)
	}
	if err := h.store.InitializeFromBootstrap(ctx, wire.ServiceCredentialGeminiApiKey, &geminiKey); err != nil {
		t.Fatal(err)
	}

	states, err := h.store.States(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if len(states) != 5 {
		t.Fatalf("%d states", len(states))
	}
	for i, st := range states {
		if st.Credential != credentials[i] || !st.Present {
			t.Fatalf("state %d: %+v", i, st)
		}
	}
	text := fmt.Sprintf("%v %+v", states, states)
	if strings.Contains(text, "synthetic") || strings.Contains(text, geminiKey) {
		t.Fatal("a state shows a value")
	}
	err = h.db.InReadTx(ctx, func(ctx context.Context) error {
		rows, err := h.store.rows(ctx, credentials, false)
		if err != nil {
			return err
		}
		for k, r := range rows {
			if fmt.Sprintf("%v %+v %#v", r, r, r) != strings.Repeat("ServiceCredentialRow("+string(k)+", redacted) ", 2)+"ServiceCredentialRow("+string(k)+", redacted)" {
				t.Fatalf("row text %v", r)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTake(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{{"abc", 2, "ab"}, {"abc", 3, "abc"}, {"", 1, ""}, {"ЖЖЖ", 2, "ЖЖ"}} {
		if got := take(c.in, c.n); got != c.want {
			t.Fatalf("take(%q, %d) = %q", c.in, c.n, got)
		}
	}
}

// The states carry what admin shows of each key: its kind, whether an admin replaces it, its expiring-soon window.
func TestStatesCarryTheKeyFacts(t *testing.T) {
	h := newStoreHarness(t)
	states, err := h.store.States(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[wire.ServiceCredential]ports.ServiceCredentialState{
		wire.ServiceCredentialMyItmoRefreshToken:  {Kind: wire.ServiceCredentialKindRefreshToken, Replaceable: true, ExpiresSoonWithin: 24 * time.Hour},
		wire.ServiceCredentialMyItmoAccessToken:   {Kind: wire.ServiceCredentialKindAccessToken},
		wire.ServiceCredentialMyItmoIdToken:       {Kind: wire.ServiceCredentialKindIdToken},
		wire.ServiceCredentialIsuKeycloakIdentity: {Kind: wire.ServiceCredentialKindCookie, Replaceable: true, ExpiresSoonWithin: 14 * 24 * time.Hour},
		wire.ServiceCredentialGeminiApiKey:        {Kind: wire.ServiceCredentialKindApiKey, Replaceable: true},
	}
	if len(states) != len(want) {
		t.Fatalf("%d states", len(states))
	}
	for _, st := range states {
		w := want[st.Credential]
		if st.Kind != w.Kind || st.Replaceable != w.Replaceable || st.ExpiresSoonWithin != w.ExpiresSoonWithin {
			t.Fatalf("%s: %+v", st.Credential, st)
		}
	}
}
