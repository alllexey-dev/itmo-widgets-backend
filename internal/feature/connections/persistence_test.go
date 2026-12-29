package connections

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of the Kotlin ConnectionsPersistenceTest: pairing, connections, their tokens, the client_session rule,
// events and liveness on PostgreSQL, committed.

func TestAgentOpenedApprovedClaimedOnce(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	created := h.create(h.request(wire.ClientTypeAgent, "nas", wire.ConnectionScopeSport, wire.ConnectionScopeFriendsRead))
	if !created.ExpiresAt.Equal(pgNow.Add(codeTTL)) {
		t.Fatalf("expiresAt %v", created.ExpiresAt)
	}
	if c, err := h.claim(created); err != nil || !c.waiting || c.opened {
		t.Fatalf("claim before open: %+v %v", c, err)
	}

	preview, err := h.m.pairing.open(h.ctx, phone, strings.ToLower(created.Code), nil)
	must(t, err)
	if preview.Kind != wire.PairKindConnect || preview.Client != wire.ClientTypeAgent || preview.Name != "nas" ||
		*preview.Platform != "linux" || preview.KeyCommitment != pgCommitmentTx || preview.ConnectionID != nil ||
		!preview.ExpiresAt.Equal(pgNow.Add(openedTTL)) {
		t.Fatalf("preview %+v", preview)
	}
	var ids []wire.ConnectionScope
	for _, s := range preview.RequestedScopes {
		ids = append(ids, s.ID)
	}
	if !slices.Equal(ids, []wire.ConnectionScope{wire.ConnectionScopeSport, wire.ConnectionScopeFriendsRead}) ||
		preview.RequestedScopes[0].Title != "Запись на физкультуру" {
		t.Fatalf("requested %+v", preview.RequestedScopes)
	}
	h.clock.Advance(2 * time.Second)
	if c, err := h.claim(created); err != nil || !c.waiting || !c.opened {
		t.Fatalf("claim after open: %+v %v", c, err)
	}

	req := approval(pgBundleTx, []wire.ConnectionScope{wire.ConnectionScopeSport},
		&wire.ItmoSession{Sid: pgSID, ExpiresAt: instant(pgNow.Add(90 * 24 * time.Hour))})
	id, err := h.approve(phone, created.ChallengeID, req)
	must(t, err)
	again, err := h.approve(phone, created.ChallengeID, req)
	must(t, err)
	if again != id {
		t.Fatalf("a repeated approval answers another id")
	}
	var row string
	must(t, h.db.Pool().QueryRow(h.ctx, "SELECT row_to_json(c)::text FROM connection_pair_challenges c WHERE id = $1",
		created.ChallengeID).Scan(&row))
	if strings.Contains(row, created.ClaimSecret) {
		t.Fatalf("the claim secret is stored")
	}

	h.clock.Advance(2 * time.Second)
	c := h.claimed(created)
	if !bytes.Equal(c.sealedBundle, pgBundle) || c.token == nil || !strings.HasPrefix(*c.token, "iwc_") ||
		c.connection.ID != id {
		t.Fatalf("claim %+v", c)
	}
	token := *c.token
	if !slices.Equal(granted(c.connection), []wire.ConnectionScope{wire.ConnectionScopeSport}) {
		t.Fatalf("granted %v", granted(c.connection))
	}
	var allowed []wire.ConnectionScope
	for _, s := range c.connection.Scopes {
		allowed = append(allowed, s.Scope.ID)
	}
	if !slices.Equal(allowed, []wire.ConnectionScope{wire.ConnectionScopeSport, wire.ConnectionScopeFriendsRead,
		wire.ConnectionScopeScheduleWrite}) {
		t.Fatalf("allowed %v", allowed)
	}
	if c.connection.ClientID != "itmo-widgets-agent" || c.connection.App.Name != "ITMO.Widgets agent" ||
		!slices.Equal(c.connection.ItmoGrants, []string{"itmo:refresh:student-personal-cabinet"}) ||
		c.connection.Itmo == nil || c.connection.Itmo.Sid != pgSID ||
		!c.connection.Itmo.ExpiresAt.Equal(pgNow.Add(90*24*time.Hour)) {
		t.Fatalf("connection %+v", c.connection)
	}
	caller := h.resolve(token)
	if caller == nil || caller.UserID != phone || !slices.Equal(caller.Scopes, []string{"sport"}) || caller.Client != "agent" {
		t.Fatalf("caller %+v", caller)
	}
	must(t, h.db.Pool().QueryRow(h.ctx, "SELECT row_to_json(c)::text FROM connections c WHERE id = $1", id).Scan(&row))
	if strings.Contains(row, token) {
		t.Fatalf("the token is stored")
	}
	if h.bundleOf(created.ChallengeID) != nil {
		t.Fatalf("the bundle outlives its claim")
	}
	h.clock.Advance(2 * time.Second)
	_, err = h.claim(created)
	wantCode(t, err, apierr.NotFound)
	h.clock.Advance(2 * time.Second)
	_, err = h.m.pairing.claim(h.ctx, created.ChallengeID, strings.Repeat("c", 43), nil)
	wantCode(t, err, apierr.NotFound)

	logged := h.logs.String()
	if !strings.Contains(logged, created.ChallengeID.String()) {
		t.Fatalf("the challenge id is not logged")
	}
	for _, secret := range []string{created.Code, created.ClaimSecret, pgCommitmentTx, pgBundleTx, token, pgSID, "nas"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("logs carry %q", secret)
		}
	}
}

func TestWebWithoutSessionAgentAndMcpWithBoth(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	web := h.open(phone, h.request(wire.ClientTypeWeb, "Chrome, macOS"))
	preview, err := h.m.pairing.open(h.ctx, phone, web.Code, nil)
	must(t, err)
	if len(preview.RequestedScopes) != 1 || preview.RequestedScopes[0].ID != wire.ConnectionScopeUser {
		t.Fatalf("web requests %+v", preview.RequestedScopes)
	}
	_, err = h.approve(phone, web.ChallengeID, approval(pgBundleTx, nil, nil))
	wantCode(t, err, apierr.InvalidRequestData)
	_, err = h.approve(phone, web.ChallengeID, approval("", nil,
		&wire.ItmoSession{Sid: pgSID, ExpiresAt: instant(pgNow.Add(time.Minute))}))
	wantCode(t, err, apierr.InvalidRequestData)
	_, err = h.approve(phone, web.ChallengeID, approval("", nil, nil))
	must(t, err)
	c := h.claimed(web)
	if c.sealedBundle != nil || c.connection.Itmo != nil || c.connection.Client != wire.ClientTypeWeb ||
		!h.resolve(*c.token).FreshForAdmin {
		t.Fatalf("web claim %+v", c)
	}

	mcp := h.open(phone, h.request(wire.ClientTypeMcp, "nas"))
	preview, err = h.m.pairing.open(h.ctx, phone, mcp.Code, nil)
	must(t, err)
	if len(preview.RequestedScopes) != 2 || preview.RequestedScopes[0].ID != wire.ConnectionScopeReviewsRead ||
		preview.RequestedScopes[1].ID != wire.ConnectionScopeLinksRead {
		t.Fatalf("mcp requests %+v", preview.RequestedScopes)
	}
	_, err = h.approve(phone, mcp.ChallengeID, approval("", nil, nil))
	wantCode(t, err, apierr.InvalidRequestData)
	_, err = h.approve(phone, mcp.ChallengeID, approval(pgBundleTx, nil, nil))
	wantCode(t, err, apierr.InvalidRequestData)
	for _, bad := range []string{"", "not a sid", strings.Repeat("x", 65)} {
		_, err = h.approve(phone, mcp.ChallengeID, approval(pgBundleTx, nil,
			&wire.ItmoSession{Sid: bad, ExpiresAt: instant(pgNow.Add(time.Minute))}))
		wantCode(t, err, apierr.InvalidRequestData)
	}
	for _, expires := range []time.Time{pgNow, pgNow.Add(92 * 24 * time.Hour)} {
		_, err = h.approve(phone, mcp.ChallengeID, approval(pgBundleTx, nil, &wire.ItmoSession{Sid: pgSID, ExpiresAt: instant(expires)}))
		wantCode(t, err, apierr.InvalidRequestData)
	}
	_, err = h.approve(phone, mcp.ChallengeID, approval(pgBundleTx, []wire.ConnectionScope{wire.ConnectionScopeSportQueue}, h.itmoSession()))
	wantCode(t, err, apierr.InvalidRequestData)
	_, err = h.approve(phone, mcp.ChallengeID, approval(pgBundleTx, []wire.ConnectionScope{}, h.itmoSession()))
	wantCode(t, err, apierr.InvalidRequestData)
	_, err = h.approve(phone, mcp.ChallengeID, approval(pgBundleTx, []wire.ConnectionScope{wire.ConnectionScopeLinksRead}, h.itmoSession()))
	must(t, err)
	if got := granted(h.claimed(mcp).connection); !slices.Equal(got, []wire.ConnectionScope{wire.ConnectionScopeLinksRead}) {
		t.Fatalf("mcp granted %v", got)
	}
}

func TestChallengesCheckedAgainstClientAccessCapOpener(t *testing.T) {
	h := newHarness(t)
	phone, stranger := h.user(), h.user()
	_, err := h.m.pairing.create(h.ctx, h.request(wire.ClientTypeMcp, "nas", wire.ConnectionScopeSport), pgIP)
	wantCode(t, err, apierr.InvalidRequestData)
	_, err = h.m.pairing.create(h.ctx, h.request(wire.ClientTypeWeb, "nas", wire.ConnectionScopeLinksRead), pgIP)
	wantCode(t, err, apierr.InvalidRequestData)
	renew := h.request(wire.ClientTypeAgent, "nas")
	renew.Kind = wire.PairKindRenew
	_, err = h.m.pairing.create(h.ctx, renew, pgIP)
	wantCode(t, err, apierr.InvalidRequestData)
	short := h.request(wire.ClientTypeAgent, "nas")
	short.KeyCommitment = b64(make([]byte, 31))
	_, err = h.m.pairing.create(h.ctx, short, pgIP)
	wantCode(t, err, apierr.InvalidRequestData)
	for _, name := range []string{" ", "a\nb"} {
		_, err = h.m.pairing.create(h.ctx, h.request(wire.ClientTypeAgent, name), pgIP)
		wantCode(t, err, apierr.InvalidRequestData)
	}

	// Agents are open to every enrolled user: no admin grant is needed.
	agent := h.create(h.request(wire.ClientTypeAgent, "nas"))
	_, err = h.m.pairing.open(h.ctx, phone, agent.Code, nil)
	must(t, err)
	_, err = h.m.pairing.open(h.ctx, stranger, agent.Code, nil)
	wantCode(t, err, apierr.NotFound)
	_, err = h.approve(stranger, agent.ChallengeID, approval(pgBundleTx, nil, h.itmoSession()))
	wantCode(t, err, apierr.NotFound)
	preview, err := h.m.pairing.open(h.ctx, phone, agent.Code, nil)
	must(t, err)
	if preview.ChallengeID != agent.ChallengeID {
		t.Fatalf("the opener reopens another challenge")
	}
	_, err = h.m.pairing.open(h.ctx, phone, "NOTACODE", nil)
	wantCode(t, err, apierr.NotFound)
	_, err = h.approve(phone, agent.ChallengeID, approval(b64(make([]byte, 47)), nil, h.itmoSession()))
	wantCode(t, err, apierr.InvalidRequestData)
	_, err = h.approve(phone, agent.ChallengeID, approval("not base64!", nil, h.itmoSession()))
	wantCode(t, err, apierr.InvalidRequestData)

	for range 5 {
		h.connect(phone, wire.ClientTypeAgent)
	}
	_, err = h.approve(phone, agent.ChallengeID, approval(pgBundleTx, nil, h.itmoSession()))
	wantCode(t, err, apierr.BusinessRule)
	// The cap is per client type.
	h.connect(phone, wire.ClientTypeMcp)
}

func TestCodeLifetimesAndClaimGrace(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	unopened := h.create(h.request(wire.ClientTypeWeb, "nas"))
	opened := h.open(phone, h.request(wire.ClientTypeWeb, "nas"))

	h.clock.Advance(3 * time.Minute)
	_, err := h.claim(unopened)
	wantCode(t, err, apierr.NotFound)
	_, err = h.m.pairing.open(h.ctx, phone, unopened.Code, nil)
	wantCode(t, err, apierr.NotFound)
	if c, err := h.claim(opened); err != nil || !c.waiting || !c.opened {
		t.Fatalf("opened claim %+v %v", c, err)
	}

	_, err = h.approve(phone, opened.ChallengeID, approval("", nil, nil))
	must(t, err)
	h.clock.Advance(7*time.Minute + 30*time.Second)
	// Past expiresAt, inside the grace: still claimable.
	h.expireChallenges()
	h.claimed(opened)

	late := h.open(phone, h.request(wire.ClientTypeAgent, "nas"))
	_, err = h.approve(phone, late.ChallengeID, approval(pgBundleTx, nil, h.itmoSession()))
	must(t, err)
	h.clock.Advance(11*time.Minute + time.Second)
	h.expireChallenges()
	if h.bundleOf(late.ChallengeID) != nil {
		t.Fatalf("the bundle outlives the grace")
	}
	_, err = h.claim(late)
	wantCode(t, err, apierr.NotFound)

	// The unclaimed approval is revoked, keeping its session id until the phone ends it.
	h.clock.Advance(5 * time.Minute)
	h.purge()
	var abandoned *wire.ConnectionInfo
	for _, c := range h.devicesOf(phone, nil).Connections {
		if c.Client == wire.ClientTypeAgent {
			abandoned = &c
		}
	}
	if abandoned == nil || abandoned.RevokedAt == nil || abandoned.Itmo == nil || abandoned.Itmo.Sid != pgSID {
		t.Fatalf("abandoned %+v", abandoned)
	}
}

func TestRenewalGoesToOwnerReplacesSession(t *testing.T) {
	h := newHarness(t)
	phone, stranger := h.user(), h.user()
	token, id := h.connect(phone, wire.ClientTypeAgent)
	h.clock.Advance(8 * 24 * time.Hour)
	if h.resolve(token).FreshForAdmin {
		t.Fatalf("an 8 days old approval is fresh")
	}
	renewReq := wire.RenewChallengeRequest{KeyCommitment: pgCommitmentTx}
	renewal, err := h.m.pairing.renew(h.ctx, id, renewReq, pgIP)
	must(t, err)
	_, err = h.m.pairing.open(h.ctx, stranger, renewal.Code, nil)
	wantCode(t, err, apierr.NotFound)
	preview, err := h.m.pairing.open(h.ctx, phone, renewal.Code, nil)
	must(t, err)
	if preview.Kind != wire.PairKindRenew || preview.ConnectionID == nil || *preview.ConnectionID != id {
		t.Fatalf("renewal preview %+v", preview)
	}
	_, err = h.approve(phone, renewal.ChallengeID, approval(pgBundleTx, []wire.ConnectionScope{wire.ConnectionScopeSport}, h.itmoSession()))
	wantCode(t, err, apierr.InvalidRequestData)
	renewed := &wire.ItmoSession{Sid: pgSID2, ExpiresAt: instant(h.clock.Now().Add(90 * 24 * time.Hour))}
	got, err := h.approve(phone, renewal.ChallengeID, approval(pgBundleTx, nil, renewed))
	must(t, err)
	if got != id {
		t.Fatalf("a renewal approves another connection")
	}
	c := h.claimed(renewal)
	if c.token != nil || !bytes.Equal(c.sealedBundle, pgBundle) || *c.connection.Itmo != *renewed ||
		!c.connection.ApprovedAt.Equal(h.clock.Now()) {
		t.Fatalf("renewal claim %+v", c)
	}
	if !h.resolve(token).FreshForAdmin || h.holdsSession(pgSID) || !h.isClientSession(pgSID2) {
		t.Fatalf("the renewal did not replace the approval and session")
	}

	second, err := h.m.pairing.renew(h.ctx, id, renewReq, pgIP)
	must(t, err)
	_, err = h.m.pairing.open(h.ctx, phone, second.Code, nil)
	must(t, err)
	_, err = h.approve(phone, second.ChallengeID, approval(pgBundleTx, nil, renewed))
	must(t, err)
	must(t, h.m.service.revoke(h.ctx, phone, id))
	_, err = h.claim(second)
	wantCode(t, err, apierr.NotFound)
	if h.bundleOf(second.ChallengeID) != nil {
		t.Fatalf("a revoked connection's renewal keeps its bundle")
	}
	_, err = h.m.pairing.renew(h.ctx, id, renewReq, pgIP)
	wantCode(t, err, apierr.NotFound)
}

func TestPairingStepsCountedOnce(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	h.counters.Drain()

	web := h.create(h.request(wire.ClientTypeWeb, "nas"))
	for range 2 {
		_, err := h.m.pairing.open(h.ctx, phone, web.Code, nil)
		must(t, err)
	}
	for range 2 {
		_, err := h.approve(phone, web.ChallengeID, approval("", nil, nil))
		must(t, err)
	}
	h.claimed(web)
	_, agent := h.connect(phone, wire.ClientTypeAgent)
	renewal, err := h.m.pairing.renew(h.ctx, agent, wire.RenewChallengeRequest{KeyCommitment: pgCommitmentTx}, pgIP)
	must(t, err)
	_, err = h.m.pairing.open(h.ctx, phone, renewal.Code, nil)
	must(t, err)
	_, err = h.approve(phone, renewal.ChallengeID, approval(pgBundleTx, nil, h.itmoSession()))
	must(t, err)
	h.claimed(renewal)
	h.create(h.request(wire.ClientTypeMcp, "nas"))
	h.create(h.request(wire.ClientTypeMcp, "nas"))
	rollback := errors.New("rollback")
	err = h.db.InTx(h.ctx, func(ctx context.Context) error {
		if _, err := h.m.pairing.create(ctx, h.request(wire.ClientTypeWeb, "nas"), pgIP); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("%v", err)
	}
	h.clock.Advance(3 * time.Minute)
	h.expireChallenges()

	got := map[string]int64{}
	for key, n := range h.counters.Drain() {
		if key.Metric != pairingStepMetric || key.Day.String() != "2026-10-12" {
			t.Fatalf("key %+v", key)
		}
		got[key.Dim1+"/"+key.Dim2] = n
	}
	want := map[string]int64{
		"CREATED/WEB": 1, "OPENED/WEB": 1, "APPROVED/WEB": 1, "CLAIMED/WEB": 1,
		"CREATED/AGENT": 1, "OPENED/AGENT": 1, "APPROVED/AGENT": 1, "CLAIMED/AGENT": 1,
		"CREATED/MCP": 2, "EXPIRED/MCP": 2,
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("counted %v, want %v", got, want)
	}
}

func TestConcurrentClaimsTakeApprovalOnce(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	created := h.open(phone, h.request(wire.ClientTypeAgent, "nas"))
	_, err := h.approve(phone, created.ChallengeID, approval(pgBundleTx, nil, h.itmoSession()))
	must(t, err)
	var claimed atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			<-start
			if c, err := h.claim(created); err == nil && !c.waiting {
				claimed.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	if claimed.Load() != 1 {
		t.Fatalf("claimed %d times", claimed.Load())
	}
	if n := h.count("SELECT count(*) FROM connections WHERE user_id = $1 AND token_hash IS NOT NULL", phone); n != 1 {
		t.Fatalf("%d connections with a token", n)
	}
}

func TestClientSessionAfterRevokeUntilEndedOrExpired(t *testing.T) {
	h := newHarness(t)
	phone, other := h.user(), h.user()
	token, id := h.connect(phone, wire.ClientTypeMcp)
	if !h.isClientSession(pgSID) {
		t.Fatalf("a live connection's session is no client session")
	}
	wantCode(t, h.m.service.itmoEnded(h.ctx, phone, id), apierr.BusinessRule)

	wantCode(t, h.m.service.revoke(h.ctx, other, id), apierr.NotFound)
	must(t, h.m.service.revoke(h.ctx, phone, id))
	if h.resolve(token) != nil {
		t.Fatalf("a revoked token resolves")
	}
	wantCode(t, h.m.service.revoke(h.ctx, phone, id), apierr.NotFound)
	if !h.isClientSession(pgSID) {
		t.Fatalf("a revoke ends the session")
	}
	listed := h.devicesOf(phone, nil).Connections
	if len(listed) != 1 || listed[0].RevokedAt == nil || listed[0].Itmo == nil || listed[0].Itmo.Sid != pgSID {
		t.Fatalf("listed %+v", listed)
	}

	wantCode(t, h.m.service.itmoEnded(h.ctx, other, id), apierr.NotFound)
	must(t, h.m.service.itmoEnded(h.ctx, phone, id))
	must(t, h.m.service.itmoEnded(h.ctx, phone, id))
	if h.holdsSession(pgSID) || len(h.devicesOf(phone, nil).Connections) != 0 {
		t.Fatalf("an ended session stays")
	}
	if !h.isClientSession(pgSID) {
		t.Fatalf("the tokens of an ended session pass as the phone's")
	}

	_, second := h.connect(phone, wire.ClientTypeMcp)
	must(t, h.m.service.revoke(h.ctx, phone, second))
	h.clock.Advance(91 * 24 * time.Hour)
	if h.isClientSession(pgSID) {
		t.Fatalf("an expired session is a client session")
	}
	h.purge()
	if n := h.count("SELECT count(*) FROM connections WHERE itmo_sid IS NOT NULL AND user_id = $1", phone); n != 0 {
		t.Fatalf("%d sessions kept", n)
	}
}

func TestScopesNarrowAnywhereWidenOnlyFromApp(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	sport, friends := wire.ConnectionScopeSport, wire.ConnectionScopeFriendsRead
	_, id := h.connect(phone, wire.ClientTypeAgent, sport, friends)
	info, err := h.m.service.updateScopes(h.ctx, phone, id, []wire.ConnectionScope{sport}, false)
	must(t, err)
	if !slices.Equal(granted(info), []wire.ConnectionScope{sport}) {
		t.Fatalf("narrowed %v", granted(info))
	}
	both := []wire.ConnectionScope{sport, wire.ConnectionScopeScheduleWrite}
	_, err = h.m.service.updateScopes(h.ctx, phone, id, both, false)
	wantCode(t, err, apierr.PermissionDenied)
	info, err = h.m.service.updateScopes(h.ctx, phone, id, both, true)
	must(t, err)
	if !slices.Equal(granted(info), both) {
		t.Fatalf("widened %v", granted(info))
	}
	_, err = h.m.service.updateScopes(h.ctx, phone, id, []wire.ConnectionScope{wire.ConnectionScopeSportQueue}, true)
	wantCode(t, err, apierr.InvalidRequestData)
	_, err = h.m.service.updateScopes(h.ctx, phone, id, []wire.ConnectionScope{}, true)
	wantCode(t, err, apierr.InvalidRequestData)
	_, err = h.m.service.updateScopes(h.ctx, h.user(), id, []wire.ConnectionScope{sport}, true)
	wantCode(t, err, apierr.NotFound)
}

func TestWebIdleAndAdminFreshness(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	token, id := h.connect(phone, wire.ClientTypeWeb)
	h.clock.Advance(6 * 24 * time.Hour)
	if !h.resolve(token).FreshForAdmin {
		t.Fatalf("6 days: not fresh")
	}
	h.clock.Advance(2 * 24 * time.Hour)
	if h.resolve(token).FreshForAdmin {
		t.Fatalf("8 days: fresh")
	}
	h.clock.Advance(30 * 24 * time.Hour)
	if h.resolve(token) != nil {
		t.Fatalf("an idle web connection resolves")
	}
	if n := h.count("SELECT count(*) FROM connections WHERE id = $1 AND revoked_at IS NOT NULL", id); n != 1 {
		t.Fatalf("the idle web connection is not revoked")
	}
}

func TestAccessPolicyRateLimitDecide(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	token, _ := h.connect(phone, wire.ClientTypeAgent)
	agent := h.resolve(token)
	decide := func(method, path string) auth.Decision {
		d, err := h.m.resolver.Decide(h.ctx, agent, method, path)
		must(t, err)
		return d
	}
	if decide("GET", "/api/client/me") != auth.Allowed || decide("GET", "/api/users/me/devices") != auth.Denied {
		t.Fatalf("policy")
	}
	// The stored beta grant no longer decides anything.
	_, err := h.m.admin.SetAgentGranted(h.ctx, phone, false)
	must(t, err)
	if decide("GET", "/api/client/me") != auth.Allowed {
		t.Fatalf("the beta grant decides")
	}
	for range routesPerMinute - 2 {
		decide("GET", "/api/client/me")
	}
	if decide("GET", "/api/client/me") != auth.RateLimited {
		t.Fatalf("no rate limit")
	}
	if decide("GET", "/api/client/events") != auth.Allowed {
		t.Fatalf("events share the routes limit")
	}
}

func TestDevicesJoinInstallsAndPush(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	install, other := uuid.New(), uuid.New()
	signedOutAt := pgNow.Add(-time.Minute)
	sid := pgSID
	instance := func(id uuid.UUID, kind client.ClientKind, sid *string, signedOut *time.Time) ports.ClientInstall {
		os := "36"
		return ports.ClientInstall{ID: uuid.New(), UserID: phone, Kind: kind, InstanceID: id, Version: "2.4.0", OS: &os,
			FirstSeenAt: pgNow, LastSeenAt: pgNow, ItmoSid: sid, PushSignedOutAt: signedOut}
	}
	h.installs.installs = []ports.ClientInstall{instance(install, client.ClientKindAndroid, &sid, nil),
		instance(other, client.ClientKindIos, nil, &signedOutAt)}
	h.devices.byInstall[install] = ports.InstallDevice{DeviceName: "Google Pixel 8", PushProvider: ports.PushProviderFCM,
		AlertsAllowed: true, LastLogin: pgNow}

	installs := h.devicesOf(phone, &install).Installs
	if len(installs) != 2 {
		t.Fatalf("installs %+v", installs)
	}
	a, b := installs[0], installs[1]
	if a.InstanceID != install || b.InstanceID != other || a.Platform != wire.AppPlatform("ANDROID") ||
		b.Platform != wire.AppPlatform("IOS") || a.DeviceName == nil || *a.DeviceName != "Google Pixel 8" ||
		b.DeviceName != nil || !a.PushEnabled || b.PushEnabled || a.Sid == nil || *a.Sid != pgSID || b.Sid != nil ||
		!a.Current || b.Current || a.SignedOutAt != nil || b.SignedOutAt == nil || !b.SignedOutAt.Equal(signedOutAt) {
		t.Fatalf("installs %+v", installs)
	}

	wantCode(t, h.m.service.signOutInstall(h.ctx, phone, install, &install), apierr.InvalidRequestData)
	wantCode(t, h.m.service.signOutInstall(h.ctx, phone, uuid.New(), &install), apierr.NotFound)
	// A known install without a registration: nothing was turned off, so nothing is marked.
	must(t, h.m.service.signOutInstall(h.ctx, phone, other, &install))
	if len(h.installs.signedOut) != 0 {
		t.Fatalf("marked %v", h.installs.signedOut)
	}
	h.devices.unregistered[other] = 1
	must(t, h.m.service.signOutInstall(h.ctx, phone, other, &install))
	if !slices.Equal(h.installs.signedOut, []uuid.UUID{other}) {
		t.Fatalf("marked %v", h.installs.signedOut)
	}
}

func TestConcurrentAppendsGapFree(t *testing.T) {
	h := newHarness(t)
	user := h.user()
	var appended atomic.Int32
	var wg sync.WaitGroup
	work := make(chan int)
	for range 8 {
		wg.Go(func() {
			for n := range work {
				added, err := h.m.events.Append(h.ctx, user, friend, fmt.Sprintf("key-%d", n%100),
					map[string]int{"n": n}, pgNow.Add(time.Hour))
				if err != nil {
					t.Errorf("%v", err)
				}
				if added {
					appended.Add(1)
				}
			}
		})
	}
	for n := 1; n <= 120; n++ {
		work <- n
	}
	close(work)
	wg.Wait()
	if appended.Load() != 100 {
		t.Fatalf("appended %d", appended.Load())
	}
	rows, err := h.db.Pool().Query(h.ctx, "SELECT seq FROM connection_events WHERE user_id = $1 ORDER BY seq", user)
	must(t, err)
	var seqs []int64
	for rows.Next() {
		var s int64
		must(t, rows.Scan(&s))
		seqs = append(seqs, s)
	}
	rows.Close()
	for i, s := range seqs {
		if s != int64(i+1) {
			t.Fatalf("seqs %v", seqs)
		}
	}
	if len(seqs) != 100 || h.count("SELECT last_event_seq FROM connection_users WHERE user_id = $1", user) != 100 {
		t.Fatalf("seqs %d", len(seqs))
	}
}

func TestPageHoldsScopeTypesAndRetentionGap(t *testing.T) {
	h := newHarness(t)
	user := h.user()
	appendEvent := func(typ, key string, payload any) {
		_, err := h.m.events.Append(h.ctx, user, typ, key, payload, pgNow.Add(time.Hour))
		must(t, err)
	}
	appendEvent(sportT, "sport-free:1:1", map[string]any{"sportLessons": []any{}, "absent": nil})
	for i := range 101 {
		appendEvent(friend, fmt.Sprintf("friend-%d", i), map[string]int{"n": i})
	}
	appendEvent(sportT, "sport-free:1:2", map[string]any{"sportLessons": []any{}})

	slice := func(after int64, scope wire.ConnectionScope) eventsSlice {
		s, err := h.m.events.slice(h.ctx, user, after, scopeEventTypes(scope))
		must(t, err)
		return s
	}
	sport := slice(0, wire.ConnectionScopeSport)
	if len(sport.events) != 2 || sport.events[0].Seq != 1 || sport.events[1].Seq != 103 {
		t.Fatalf("sport %+v", sport.events)
	}
	if got := strings.ReplaceAll(sport.events[0].Payload, " ", ""); got != `{"sportLessons":[]}` {
		t.Fatalf("payload %s", got)
	}
	friends := slice(0, wire.ConnectionScopeFriendsRead)
	if len(friends.events) != 100 || !friends.hasMore {
		t.Fatalf("friends %d %v", len(friends.events), friends.hasMore)
	}
	if next := slice(friends.nextCursor, wire.ConnectionScopeFriendsRead); len(next.events) != 1 || next.events[0].Seq != 102 {
		t.Fatalf("next %+v", next.events)
	}

	_, err := h.db.Pool().Exec(h.ctx, "UPDATE connection_events SET expires_at = $1 WHERE user_id = $2 AND seq <= 2", pgNow, user)
	must(t, err)
	h.purge()
	if !slice(0, wire.ConnectionScopeFriendsRead).gap || slice(2, wire.ConnectionScopeFriendsRead).gap {
		t.Fatalf("gap")
	}
}

func TestAgentLiveness(t *testing.T) {
	h := newHarness(t)
	user := h.user()
	token, _ := h.connect(user, wire.ClientTypeAgent, wire.ConnectionScopeSport, wire.ConnectionScopeFriendsRead)
	agent := h.resolve(token)
	live := func(scope wire.ConnectionScope) bool {
		ok, err := h.m.admin.IsLive(h.ctx, user, scope)
		must(t, err)
		return ok
	}
	poll := func(itmo string) {
		_, err := h.m.poller.poll(h.ctx, agent, 0, 0, itmo)
		must(t, err)
	}
	get := func(id uuid.UUID) wire.ConnectionInfo {
		c, err := h.m.service.get(h.ctx, id)
		must(t, err)
		return c
	}
	if live(wire.ConnectionScopeSport) {
		t.Fatalf("live before a poll")
	}
	poll("closed")
	if live(wire.ConnectionScopeSport) || !live(wire.ConnectionScopeFriendsRead) {
		t.Fatalf("closed ITMO session")
	}
	// A changed ITMO state is written at once, inside the one-minute heartbeat step.
	h.clock.Advance(10 * time.Second)
	poll("ok")
	if !live(wire.ConnectionScopeSport) || get(agent.ConnectionID).ItmoStatus != wire.ItmoStatusOk {
		t.Fatalf("ok ITMO session")
	}
	h.clock.Advance(4 * time.Minute)
	if live(wire.ConnectionScopeSport) {
		t.Fatalf("live without polls")
	}
	poll("ok")
	if !live(wire.ConnectionScopeSport) || live(wire.ConnectionScopeScheduleWrite) {
		t.Fatalf("live per scope")
	}

	_, err := h.m.admin.SetAgentGranted(h.ctx, user, false)
	must(t, err)
	if !live(wire.ConnectionScopeSport) {
		t.Fatalf("the beta grant decides liveness")
	}
	version := "1.3.0"
	must(t, h.m.service.reportStatus(h.ctx, agent.ConnectionID, wire.ItmoStatusClosed, &version))
	if live(wire.ConnectionScopeSport) || *get(agent.ConnectionID).Version != "1.3.0" {
		t.Fatalf("reported status")
	}

	// An MCP server is never live, whatever it reports.
	mcpToken, _ := h.connect(user, wire.ClientTypeMcp, wire.ConnectionScopeSportQueue)
	must(t, h.m.service.reportStatus(h.ctx, h.resolve(mcpToken).ConnectionID, wire.ItmoStatusOk, nil))
	if live(wire.ConnectionScopeSport) {
		t.Fatalf("an MCP server is live")
	}
}
