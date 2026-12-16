package users

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/fakes"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

var now = time.Date(2026, 9, 15, 10, 0, 0, 0, time.UTC)

// pair is an unordered pair of ISUs.
type pair struct{ a, b int }

func pairOf(x, y int) pair {
	if x > y {
		x, y = y, x
	}
	return pair{x, y}
}

// friendship is one row of the fake friendships: who asked, whether it is accepted, when it was asked.
type friendshipRow struct {
	requester int
	accepted  bool
	createdAt time.Time
}

// fakeSocial is social's ports over a map: FriendReader, a FriendshipMutator that applies the transitions without
// any lock, and a FriendshipNotifier that records what it was handed and whether a transaction was open.
type fakeSocial struct {
	mu     sync.Mutex
	rows   map[pair]friendshipRow
	reads  map[string]int
	clock  func() time.Time
	notice []ports.FriendshipNotice
	inTx   []bool
	failMu error
	// hold, when set, keeps every Deliver waiting until it is closed (a slow FCM).
	hold chan struct{}
}

func newFakeSocial(clock func() time.Time) *fakeSocial {
	return &fakeSocial{rows: map[pair]friendshipRow{}, reads: map[string]int{}, clock: clock}
}

func (f *fakeSocial) set(viewer, other int, state wire.RelationshipState, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch state {
	case wire.RelationshipStateNone:
		delete(f.rows, pairOf(viewer, other))
	case wire.RelationshipStateOutgoing:
		f.rows[pairOf(viewer, other)] = friendshipRow{requester: viewer, createdAt: at}
	case wire.RelationshipStateIncoming:
		f.rows[pairOf(viewer, other)] = friendshipRow{requester: other, createdAt: at}
	case wire.RelationshipStateFriends:
		f.rows[pairOf(viewer, other)] = friendshipRow{requester: viewer, accepted: true, createdAt: at}
	}
}

func (f *fakeSocial) count(name string) {
	f.reads[name]++
}

func (f *fakeSocial) Friends(_ context.Context, isu int) ([]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.count("Friends")
	var out []int
	for p, r := range f.rows {
		if r.accepted && (p.a == isu || p.b == isu) {
			out = append(out, p.a+p.b-isu)
		}
	}
	return out, nil
}

func (f *fakeSocial) pending(isu int, incoming bool) []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []int
	for p, r := range f.rows {
		if r.accepted || (p.a != isu && p.b != isu) {
			continue
		}
		if (r.requester != isu) == incoming {
			out = append(out, p.a+p.b-isu)
		}
	}
	return out
}

func (f *fakeSocial) IncomingRequests(_ context.Context, isu int) ([]int, error) {
	return f.pending(isu, true), nil
}

func (f *fakeSocial) OutgoingRequests(_ context.Context, isu int) ([]int, error) {
	return f.pending(isu, false), nil
}

func (f *fakeSocial) Relation(_ context.Context, viewer, other int) (ports.Relation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.count("Relation")
	if viewer == other {
		return ports.Relation{State: wire.RelationshipStateNone}, nil
	}
	r, ok := f.rows[pairOf(viewer, other)]
	switch {
	case !ok:
		return ports.Relation{State: wire.RelationshipStateNone}, nil
	case r.accepted:
		return ports.Relation{State: wire.RelationshipStateFriends}, nil
	case r.requester == viewer:
		at := r.createdAt
		return ports.Relation{State: wire.RelationshipStateOutgoing, RequestedAt: &at}, nil
	default:
		at := r.createdAt
		return ports.Relation{State: wire.RelationshipStateIncoming, RequestedAt: &at}, nil
	}
}

func (f *fakeSocial) AreFriends(ctx context.Context, a, b int) (bool, error) {
	f.mu.Lock()
	f.count("AreFriends")
	r, ok := f.rows[pairOf(a, b)]
	f.mu.Unlock()
	return a != b && ok && r.accepted, nil
}

func (f *fakeSocial) state(viewer, other int) wire.RelationshipState {
	rel, _ := f.Relation(context.Background(), viewer, other)
	return rel.State
}

func invalidPair(a, b int) error {
	if a <= 0 || b <= 0 || a == b {
		return apierr.InvalidRequestDataf("Friendship requires two different positive ISUs")
	}
	return nil
}

func (f *fakeSocial) SendRequest(ctx context.Context, from, to int) ([]ports.FriendshipNotice, error) {
	if err := invalidPair(from, to); err != nil {
		return nil, err
	}
	switch f.state(from, to) {
	case wire.RelationshipStateNone:
		f.set(from, to, wire.RelationshipStateOutgoing, f.clock())
		return []ports.FriendshipNotice{{ActorISU: from, Event: wire.FriendshipEventRequestReceived, OccurredAt: f.clock()}}, nil
	case wire.RelationshipStateIncoming:
		f.set(from, to, wire.RelationshipStateFriends, f.clock())
		return []ports.FriendshipNotice{{ActorISU: from, Event: wire.FriendshipEventRequestAccepted, OccurredAt: f.clock()}}, nil
	}
	return nil, nil
}

func (f *fakeSocial) AcceptRequest(ctx context.Context, viewer, other int) ([]ports.FriendshipNotice, error) {
	if err := invalidPair(viewer, other); err != nil {
		return nil, err
	}
	switch f.state(viewer, other) {
	case wire.RelationshipStateFriends:
		return nil, nil
	case wire.RelationshipStateIncoming:
		f.set(viewer, other, wire.RelationshipStateFriends, f.clock())
		return []ports.FriendshipNotice{{ActorISU: viewer, Event: wire.FriendshipEventRequestAccepted, OccurredAt: f.clock()}}, nil
	}
	return nil, apierr.BusinessRulef("No incoming friend request")
}

func (f *fakeSocial) drop(viewer, other int, allowed wire.RelationshipState, message string) ([]ports.FriendshipNotice, error) {
	if err := invalidPair(viewer, other); err != nil {
		return nil, err
	}
	switch f.state(viewer, other) {
	case wire.RelationshipStateNone:
		return nil, nil
	case allowed:
		f.set(viewer, other, wire.RelationshipStateNone, time.Time{})
		return nil, nil
	}
	return nil, apierr.BusinessRulef("%s", message)
}

func (f *fakeSocial) RejectRequest(ctx context.Context, viewer, other int) ([]ports.FriendshipNotice, error) {
	return f.drop(viewer, other, wire.RelationshipStateIncoming, "No incoming friend request")
}

func (f *fakeSocial) CancelRequest(ctx context.Context, viewer, other int) ([]ports.FriendshipNotice, error) {
	return f.drop(viewer, other, wire.RelationshipStateOutgoing, "No outgoing friend request")
}

func (f *fakeSocial) RemoveFriend(ctx context.Context, viewer, other int) ([]ports.FriendshipNotice, error) {
	return f.drop(viewer, other, wire.RelationshipStateFriends, "Users are not friends")
}

func (f *fakeSocial) Deliver(ctx context.Context, n ports.FriendshipNotice) error {
	if f.hold != nil {
		<-f.hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notice = append(f.notice, n)
	f.inTx = append(f.inTx, db.Active(ctx))
	return f.failMu
}

func (f *fakeSocial) delivered() []ports.FriendshipNotice {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ports.FriendshipNotice(nil), f.notice...)
}

// fakeRestrictions answers the restrictions of a user from a map.
type fakeRestrictions struct {
	of map[uuid.UUID][]wire.UserRestriction
}

func (f *fakeRestrictions) ActiveFor(_ context.Context, userID uuid.UUID) ([]wire.UserRestriction, error) {
	return f.of[userID], nil
}

func (f *fakeRestrictions) Require(context.Context, uuid.UUID, wire.RestrictionCapability) error {
	return errors.New("not used")
}

// fakeSessions records the ITMO.ID sessions handed to clients.
type fakeSessions struct {
	mu    sync.Mutex
	calls []recordedSession
}

type recordedSession struct {
	user   uuid.UUID
	header *client.ClientHeader
	sid    string
}

func (f *fakeSessions) RecordItmoSession(_ context.Context, userID uuid.UUID, header *client.ClientHeader, sid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, recordedSession{userID, header, sid})
	return nil
}

// fixture is the users module over a fresh database with fakes of every port it consumes, served behind the
// security chain with the module itself as the user identity.
type fixture struct {
	d            *db.DB
	clock        *clock.Fake
	social       *fakeSocial
	restrictions *fakeRestrictions
	sessions     *fakeSessions
	m            *Module
	s            *Service
	srv          *apitest.Server
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		d:            pgtest.New(t),
		clock:        clock.At(now),
		restrictions: &fakeRestrictions{of: map[uuid.UUID][]wire.UserRestriction{}},
		sessions:     &fakeSessions{},
	}
	f.social = newFakeSocial(f.clock.Now)
	realm := fakes.NewRealm(t)
	policy, err := auth.NewClientPolicy([]string{fakes.RealmClient}, "log")
	if err != nil {
		t.Fatal(err)
	}
	f.m = New(Deps{
		DB: f.d, Clock: f.clock, Log: slog.New(slog.DiscardHandler),
		IDTokens:     auth.NewVerifier(auth.NewKeySet(realm.JWKSURL, realm.Client), fakes.RealmIssuer, policy),
		Friends:      f.social,
		Friendships:  f.social,
		Notifier:     f.social,
		Restrictions: f.restrictions,
		Sessions:     f.sessions,
	})
	f.s = f.m.Service()
	f.srv = apitest.NewWith(t, apitest.Options{Users: f.s}, f.m)
	// The ID tokens of the tests are signed by the chain's realm: one key pair serves every fake realm.
	_ = realm
	return f
}

// signIDToken is an ID token of the fake realm with the given extra claims.
func (f *fixture) signIDToken(t *testing.T, isu any, extra map[string]any) string {
	t.Helper()
	claims := jwt.MapClaims{
		"iss": fakes.RealmIssuer,
		"exp": time.Now().Add(5 * time.Minute).Unix(),
		"iat": time.Now().Unix(),
		"typ": "ID",
		"azp": fakes.RealmClient,
	}
	if isu != nil {
		claims["isu"] = isu
	}
	for k, v := range extra {
		claims[k] = v
	}
	return f.srv.Realm.Sign(t, claims)
}

// userOpts are the columns a test sets on a user it inserts.
type userOpts struct {
	name                       string
	schedule, sport, friends   wire.SharingVisibility
	birthday                   *string
	birthdayVisibility         *wire.SharingVisibility
	notEnrolled, withoutConfig bool
	createdAt                  time.Time
}

// insert adds an enrolled user with settings; zero options are the SQL defaults.
func (f *fixture) insert(t *testing.T, isu int, o userOpts) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	id := uuid.New()
	created := o.createdAt
	if created.IsZero() {
		created = now
	}
	var name *string
	if o.name != "" {
		name = &o.name
	}
	var enrolled *time.Time
	if !o.notEnrolled {
		enrolled = &created
	}
	q := f.d.Q(ctx)
	if _, err := q.Exec(ctx, `INSERT INTO users (id, isu, name, birthday, created_at, enrolled_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		id, isu, name, o.birthday, created, enrolled); err != nil {
		t.Fatal(err)
	}
	if o.withoutConfig {
		return id
	}
	if _, err := q.Exec(ctx, `INSERT INTO user_settings (user_id) VALUES ($1)`, id); err != nil {
		t.Fatal(err)
	}
	set := func(column string, v wire.SharingVisibility) {
		if v == "" {
			return
		}
		if _, err := q.Exec(ctx, `UPDATE user_settings SET `+column+` = $2 WHERE user_id = $1`, id, string(v)); err != nil {
			t.Fatal(err)
		}
	}
	set("schedule_visibility", o.schedule)
	set("sport_visibility", o.sport)
	set("friends_visibility", o.friends)
	if o.birthdayVisibility != nil {
		set("birthday_visibility", *o.birthdayVisibility)
	}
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

func vis(v wire.SharingVisibility) *wire.SharingVisibility { return &v }

func str(s string) *string { return &s }

// delivered are the friendship notices sent so far, once the ones in flight have landed.
func (f *fixture) delivered() []ports.FriendshipNotice {
	f.s.WaitNotices()
	return f.social.delivered()
}
