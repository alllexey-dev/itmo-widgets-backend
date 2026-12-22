package connections

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// connectWeb is a claimed browser: its iw_sso token and connection id.
func (h *harness) connectWeb(phone uuid.UUID) (string, uuid.UUID) {
	h.t.Helper()
	created := h.open(phone, h.request(wire.ClientTypeWeb, "Chrome, macOS"))
	_, err := h.approve(phone, created.ChallengeID, approval("", nil, nil))
	must(h.t, err)
	c := h.claimed(created)
	if c.sso == nil {
		h.t.Fatal("a new browser without iw_sso")
	}
	return *c.sso, c.connection.ID
}

func (h *harness) visitor(token string) int {
	h.t.Helper()
	s, err := h.m.BrowserSessions().BrowserSession(h.ctx, token)
	must(h.t, err)
	if s == nil {
		return 0
	}
	return s.ISU
}

func TestSSOTokenComesWithTheBrowserAndDiesWithIt(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	token, id := h.connectWeb(phone)
	if h.visitor(token) != h.isuOf(phone) {
		t.Fatal("the token does not name its owner")
	}
	if h.count("SELECT count(*) FROM sso_sessions WHERE token_hash = $1", sha256Hex(token)) != 1 ||
		h.count("SELECT count(*) FROM sso_sessions WHERE token_hash LIKE 'iws%'") != 0 {
		t.Fatal("not stored as a hash alone")
	}
	if strings.Contains(h.logs.String(), token) {
		t.Fatal("the token is logged")
	}
	for _, bad := range []string{"", "iws_", token + "x", "iws_" + strings.Repeat("A", 43), strings.TrimPrefix(token, "iws_")} {
		if h.visitor(bad) != 0 {
			t.Fatalf("%q names somebody", bad)
		}
	}
	// It is no connection token, and a connection token is no iw_sso.
	if h.resolve(token) != nil {
		t.Fatal("iw_sso opens the API")
	}

	must(t, h.m.service.revoke(h.ctx, phone, id))
	if h.visitor(token) != 0 {
		t.Fatal("the token outlived its connection")
	}
	h.purge()
	if h.count("SELECT count(*) FROM sso_sessions") != 0 {
		t.Fatal("the hash of a revoked connection stayed")
	}
}

func TestSSOTokenIsOnlyForTheWeb(t *testing.T) {
	h := newHarness(t)
	_, id := h.connect(h.user(), wire.ClientTypeAgent, wire.ConnectionScopeSport)
	if h.count("SELECT count(*) FROM sso_sessions WHERE connection_id = $1", id) != 0 {
		t.Fatal("an agent has an iw_sso token")
	}
}

func TestEnsureSSOKeepsAValidTokenAndBoundsTheRest(t *testing.T) {
	h := newHarness(t)
	phone, other := h.user(), h.user()
	token, id := h.connectWeb(phone)
	foreign, _ := h.connectWeb(other)

	kept, err := h.m.service.ensureSSO(h.ctx, id, token)
	must(t, err)
	if kept != token {
		t.Fatal("a valid token was replaced")
	}
	last := ""
	for _, presented := range []string{"", "iws_nonsense", foreign, "", "", "", ""} {
		h.clock.Advance(time.Second)
		last, err = h.m.service.ensureSSO(h.ctx, id, presented)
		must(t, err)
		if last == presented || h.visitor(last) != h.isuOf(phone) {
			t.Fatalf("a token for %q", presented)
		}
	}
	if n := h.count("SELECT count(*) FROM sso_sessions WHERE connection_id = $1", id); n != ssoPerConnection {
		t.Fatalf("%d tokens of one browser", n)
	}
	if h.visitor(token) != 0 || h.visitor(foreign) != h.isuOf(other) {
		t.Fatal("the oldest goes, another browser's stays")
	}
}

// A visit to a service is a use of the browser: it keeps the connection from going idle, with a write at most every
// five minutes; an idle one names nobody.
func TestAVisitKeepsTheBrowserAlive(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	token, id := h.connectWeb(phone)
	used := func() time.Time {
		var at time.Time
		must(t, h.db.Pool().QueryRow(h.ctx, "SELECT COALESCE(last_used_at, approved_at) FROM connections WHERE id = $1", id).Scan(&at))
		return at.UTC()
	}
	h.clock.Advance(4 * time.Minute)
	h.visitor(token)
	if !used().Equal(pgNow) {
		t.Fatal("written before five minutes passed")
	}
	h.clock.Advance(29 * 24 * time.Hour)
	if h.visitor(token) == 0 || !used().Equal(h.clock.Now()) {
		t.Fatal("the visit is not a use")
	}
	h.clock.Advance(29 * 24 * time.Hour)
	if h.visitor(token) == 0 {
		t.Fatal("idle although used 29 days ago")
	}
	h.clock.Advance(30 * 24 * time.Hour)
	if h.visitor(token) != 0 {
		t.Fatal("an idle browser names its owner")
	}
}

func TestRevokeOfClientEndsOnlyThatClientOfThatUser(t *testing.T) {
	h := newHarness(t)
	phone, other := h.user(), h.user()
	_, first := h.connectWeb(phone)
	_, second := h.connectWeb(phone)
	_, theirs := h.connectWeb(other)
	if _, err := h.m.ClientConnections().RevokeOfClient(h.ctx, phone, "web"); err == nil {
		t.Fatal("revoked outside a transaction")
	}
	var n int
	must(t, h.db.InTx(h.ctx, func(ctx context.Context) error {
		var err error
		if n, err = h.m.ClientConnections().RevokeOfClient(ctx, phone, "itmo-mcp"); err != nil || n != 0 {
			t.Fatalf("another client: %d %v", n, err)
		}
		n, err = h.m.ClientConnections().RevokeOfClient(ctx, phone, "web")
		return err
	}))
	live := h.count("SELECT count(*) FROM connections WHERE id = ANY($1) AND revoked_at IS NULL", []uuid.UUID{first, second, theirs})
	if n != 2 || live != 1 {
		t.Fatalf("revoked %d, %d live", n, live)
	}
}
