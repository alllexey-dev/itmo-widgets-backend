package connections

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of the Kotlin ClientPlatformPersistenceTest: the client registry, the protocol-2 pairing with grants and
// taking a client's ITMO access back, on PostgreSQL.

func synthetic(id string) ports.ConnectionClient {
	return ports.ConnectionClient{
		ID: id, Kind: wire.ClientTypeApp, Name: "Synthetic tool", Homepage: ptr("https://example.com"),
		Deployment: wire.ClientDeploymentSelfHosted, Auth: wire.ClientAuthPublic, Status: wire.ClientStatusActive,
		Grants: []ports.ClientGrant{
			{ID: "widgets:links:read", RequestedByDefault: true},
			{ID: grantItmoRefresh, Purpose: ptr("Синтетическая цель")},
		},
	}
}

func grantReqs(ids ...string) *[]wire.GrantRequest {
	out := []wire.GrantRequest{}
	for _, id := range ids {
		out = append(out, wire.GrantRequest{ID: id})
	}
	return &out
}

func (h *harness) clientRequest(clientID string, grants *[]wire.GrantRequest) wire.CreateChallengeRequest {
	version, platform := "1.2.0", "linux"
	return wire.CreateChallengeRequest{Kind: wire.PairKindConnect, KeyCommitment: pgCommitmentTx, Name: "nas",
		Version: &version, Platform: &platform, ClientID: &clientID, Grants: grants}
}

func (h *harness) save(c ports.ConnectionClient) ports.SavedClient {
	h.t.Helper()
	saved, err := h.m.registry.save(h.ctx, c)
	must(h.t, err)
	return saved
}

func (h *harness) entry(id string) ports.ConnectionClient {
	h.t.Helper()
	c, err := h.m.registry.get(h.ctx, id)
	must(h.t, err)
	return *c
}

func (h *harness) protocolOf(c wire.CreatedChallenge) int {
	return h.count("SELECT protocol FROM connection_pair_challenges WHERE id = $1", c.ChallengeID)
}

func (h *harness) requestedOf(c wire.CreatedChallenge) string {
	h.t.Helper()
	var s string
	must(h.t, h.db.Pool().QueryRow(h.ctx, "SELECT requested_grants::text FROM connection_pair_challenges WHERE id = $1",
		c.ChallengeID).Scan(&s))
	return strings.ReplaceAll(s, " ", "")
}

func (h *harness) openV2(phone uuid.UUID, code string) (wire.PairingPreview, error) {
	two := 2
	return h.m.pairing.open(h.ctx, phone, code, &two)
}

// connectClient is a claimed protocol-2 connection (protocol 1 when grants is nil): its token and id.
func (h *harness) connectClient(phone uuid.UUID, clientID string, grants *[]wire.GrantRequest, granted ...string) (string, uuid.UUID) {
	h.t.Helper()
	created := h.create(h.clientRequest(clientID, grants))
	_, err := h.openV2(phone, created.Code)
	must(h.t, err)
	req := wire.ApprovePairingRequest{}
	if slices.ContainsFunc(granted, isItmoGrant) {
		req = approval(pgBundleTx, nil, h.itmoSession())
	}
	if grants != nil {
		req.Granted = &granted
	}
	_, err = h.approve(phone, created.ChallengeID, req)
	must(h.t, err)
	c := h.claimed(created)
	return *c.token, c.connection.ID
}

func withoutTimes(c ports.ConnectionClient) ports.ConnectionClient {
	c.CreatedAt, c.UpdatedAt = time.Time{}, time.Time{}
	if len(c.Keys) == 0 {
		c.Keys = nil
	}
	return c
}

func TestSeededRegistry(t *testing.T) {
	h := newHarness(t)
	all, err := h.m.registry.all(h.ctx)
	must(t, err)
	want := map[string]ports.ConnectionClient{"itmo-widgets-agent": *agentClient(), "itmo-mcp": *mcpClient(), "web": *webClient()}
	if len(all) != len(want) {
		t.Fatalf("registry %+v", all)
	}
	for _, c := range all {
		if !reflect.DeepEqual(withoutTimes(c), want[c.ID]) {
			t.Fatalf("%s: %+v", c.ID, c)
		}
		if got := withoutTimes(h.entry(c.ID)); !reflect.DeepEqual(got, want[c.ID]) {
			t.Fatalf("%s: %+v", c.ID, got)
		}
	}
	if !slices.Equal(clientScopes(agentClient()), []wire.ConnectionScope{wire.ConnectionScopeSport,
		wire.ConnectionScopeFriendsRead, wire.ConnectionScopeScheduleWrite}) ||
		!slices.Equal(clientScopes(webClient()), []wire.ConnectionScope{wire.ConnectionScopeUser}) {
		t.Fatalf("seeded scopes")
	}
}

func TestRegistryWriteValidatedAndReplacesGrants(t *testing.T) {
	h := newHarness(t)
	key, otherKey := publicText(fixedKey(11)), publicText(fixedKey(12))
	app := synthetic("synthetic-tool")
	confidential := synthetic("synthetic-keyed")
	confidential.Auth, confidential.Deployment = wire.ClientAuthConfidential, wire.ClientDeploymentHosted
	first := h.save(app)
	if !first.Created || !reflect.DeepEqual(h.entry(app.ID).Grants, app.Grants) {
		t.Fatalf("first save %+v", first)
	}

	changed := app
	changed.Name = "Synthetic tool 2"
	changed.Grants = []ports.ClientGrant{app.Grants[0]}
	changed.MaxPerUser = ptr(3)
	if h.save(changed).Created {
		t.Fatalf("an update creates")
	}
	got := h.entry(app.ID)
	if !reflect.DeepEqual(got.Grants, changed.Grants) || got.Name != "Synthetic tool 2" || !got.CreatedAt.Equal(first.Client.CreatedAt) {
		t.Fatalf("updated %+v", got)
	}

	with := func(base ports.ConnectionClient, edit func(*ports.ConnectionClient)) ports.ConnectionClient {
		base.Grants = slices.Clone(base.Grants)
		edit(&base)
		return base
	}
	extra := func(id string) func(*ports.ConnectionClient) {
		return func(c *ports.ConnectionClient) { c.Grants = append(c.Grants, ports.ClientGrant{ID: id}) }
	}
	keys := func(k ...ports.ClientKey) func(*ports.ConnectionClient) {
		return func(c *ports.ConnectionClient) { c.Keys = k }
	}
	web := *webClient()
	rejected := []ports.ConnectionClient{
		with(app, func(c *ports.ConnectionClient) { c.ID = "Bad Id" }),
		with(app, func(c *ports.ConnectionClient) { c.ID = "-leading" }),
		with(app, func(c *ports.ConnectionClient) { c.Name = " " }),
		with(app, func(c *ports.ConnectionClient) { c.Name = strings.Repeat("x", 61) }),
		with(app, func(c *ports.ConnectionClient) { c.Name = " padded " }),
		with(app, func(c *ports.ConnectionClient) { c.Homepage = ptr("http://example.com") }),
		with(app, func(c *ports.ConnectionClient) { c.IconURL = ptr("https://") }),
		with(app, func(c *ports.ConnectionClient) { c.Homepage = ptr("https://example.com/" + strings.Repeat("x", 200)) }),
		with(app, func(c *ports.ConnectionClient) { c.MaxPerUser = ptr(0) }),
		with(app, func(c *ports.ConnectionClient) { c.MaxPerUser = ptr(101) }),
		with(app, func(c *ports.ConnectionClient) { c.Grants = append(c.Grants, c.Grants[0]) }),
		with(app, extra("widgets:unknown")),
		with(app, extra("itmo:refresh:Another_Client")),
		with(app, extra("itmo:refresh:")),
		with(app, extra("itmo:unknown")),
		with(app, extra("identity:name")),
		with(app, func(c *ports.ConnectionClient) { c.Grants = c.Grants[1:] }),
		with(app, func(c *ports.ConnectionClient) { c.ReturnURL = ptr("http://example.com/back") }),
		with(app, func(c *ports.ConnectionClient) { c.ReturnURL = ptr("https://example.com/" + strings.Repeat("x", 200)) }),
		// Keys only for a confidential client, each a distinct well-formed kid with a raw 32-byte key.
		with(app, keys(ports.ClientKey{Kid: "k1", PublicKey: key})),
		with(confidential, keys(ports.ClientKey{Kid: "k1", PublicKey: key}, ports.ClientKey{Kid: "k1", PublicKey: otherKey})),
		with(confidential, keys(ports.ClientKey{Kid: "bad kid", PublicKey: key})),
		with(confidential, keys(ports.ClientKey{Kid: strings.Repeat("k", 65), PublicKey: key})),
		with(confidential, keys(ports.ClientKey{Kid: "k1", PublicKey: key[:len(key)-1]})),
		with(confidential, keys(ports.ClientKey{Kid: "k1", PublicKey: key + "="})),
		with(confidential, keys(ports.ClientKey{Kid: "k1", PublicKey: b64(make([]byte, 33))})),
		with(app, func(c *ports.ConnectionClient) {
			for i := range c.Grants {
				c.Grants[i].Purpose = ptr("")
			}
		}),
		with(app, func(c *ports.ConnectionClient) {
			for i := range c.Grants {
				c.Grants[i].Purpose = ptr(strings.Repeat("x", 201))
			}
		}),
		// The SSO cookie only for a self-hosted client, never an ITMO grant for the web.
		with(app, func(c *ports.ConnectionClient) {
			c.Deployment = wire.ClientDeploymentHosted
			c.Grants = append(c.Grants, ports.ClientGrant{ID: grantItmoSSO})
		}),
		with(web, extra(grantItmoRefresh)),
		// A registered client keeps its kind.
		with(changed, func(c *ports.ConnectionClient) { c.Kind = wire.ClientTypeMcp }),
	}
	for i, bad := range rejected {
		_, err := h.m.registry.save(h.ctx, bad)
		var e *apierr.Error
		if !errors.As(err, &e) || e.Code != apierr.InvalidRequestData {
			t.Fatalf("rejected[%d] %+v: %v", i, bad, err)
		}
	}
	if !reflect.DeepEqual(h.entry(app.ID).Grants, changed.Grants) {
		t.Fatalf("a rejected save changed the entry")
	}
	h.save(with(app, func(c *ports.ConnectionClient) {
		c.Grants = append(c.Grants, ports.ClientGrant{ID: grantItmoSSO, Purpose: ptr("Синтетика")})
	}))
	if g := h.entry(app.ID).Grants; g[len(g)-1].ID != grantItmoSSO {
		t.Fatalf("grants %+v", g)
	}

	// Any ITMO OIDC client and identity are grant ids; identity alone is enough for an entry, of any kind.
	identityOnly := with(app, func(c *ports.ConnectionClient) {
		c.Grants = []ports.ClientGrant{{ID: grantIdentity, RequestedByDefault: true},
			{ID: "itmo:refresh:student-personal-cabinet-dev", RequestedByDefault: true}}
		c.ReturnURL = ptr("https://example.com/back")
	})
	h.save(identityOnly)
	if got := withoutTimes(h.entry(app.ID)); !reflect.DeepEqual(got, withoutTimes(identityOnly)) {
		t.Fatalf("identity only %+v", got)
	}
	h.save(with(web, func(c *ports.ConnectionClient) {
		c.ID = "synthetic-web"
		c.Grants = []ports.ClientGrant{{ID: grantIdentity, Required: true, RequestedByDefault: true}}
	}))

	// PUT replaces the key set.
	h.save(with(confidential, keys(ports.ClientKey{Kid: "k1", PublicKey: key})))
	h.save(with(confidential, keys(ports.ClientKey{Kid: "k1", PublicKey: key}, ports.ClientKey{Kid: "k2.next_-", PublicKey: otherKey})))
	var kids []string
	for _, k := range h.entry(confidential.ID).Keys {
		kids = append(kids, k.Kid)
	}
	if !slices.Equal(kids, []string{"k1", "k2.next_-"}) {
		t.Fatalf("kids %v", kids)
	}
	h.save(with(confidential, keys(ports.ClientKey{Kid: "k2.next_-", PublicKey: otherKey})))
	if k := h.entry(confidential.ID).Keys; len(k) != 1 || k[0] != (ports.ClientKey{Kid: "k2.next_-", PublicKey: otherKey}) {
		t.Fatalf("keys %+v", k)
	}
	h.save(confidential)
	if k := h.entry(confidential.ID).Keys; len(k) != 0 {
		t.Fatalf("keys %+v", k)
	}
	// A key keeps its created_at while it stays.
	h.save(with(confidential, keys(ports.ClientKey{Kid: "k1", PublicKey: key})))
	var before time.Time
	must(t, h.db.Pool().QueryRow(h.ctx, "SELECT created_at FROM connection_client_keys WHERE client_id = $1 AND kid = 'k1'",
		confidential.ID).Scan(&before))
	h.clock.Advance(time.Minute)
	h.save(with(confidential, keys(ports.ClientKey{Kid: "k1", PublicKey: key}, ports.ClientKey{Kid: "k2", PublicKey: otherKey})))
	var after time.Time
	must(t, h.db.Pool().QueryRow(h.ctx, "SELECT created_at FROM connection_client_keys WHERE client_id = $1 AND kid = 'k1'",
		confidential.ID).Scan(&after))
	if !after.Equal(before) {
		t.Fatalf("a kept key changed its created_at")
	}
}

func TestSuspendingRevokesInSameTransaction(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	client := synthetic("synthetic-suspended")
	h.save(client)
	_, live := h.connectClient(phone, client.ID, grantReqs("widgets:links:read"), "widgets:links:read")
	_, other := h.connectClient(phone, "itmo-mcp", grantReqs("widgets:links:read"), "widgets:links:read")
	pending := h.create(h.clientRequest(client.ID, grantReqs("widgets:links:read")))
	suspended := client
	suspended.Status = wire.ClientStatusSuspended
	get := func(id uuid.UUID) wire.ConnectionInfo {
		c, err := h.m.service.get(h.ctx, id)
		must(t, err)
		return c
	}

	// A rolled-back suspension changes nothing.
	rollback := errors.New("rolled back")
	err := h.db.InTx(h.ctx, func(ctx context.Context) error {
		if _, err := h.m.registry.save(ctx, suspended); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) || get(live).RevokedAt != nil {
		t.Fatalf("rollback: %v", err)
	}
	if c := h.entry(client.ID); c.Status != wire.ClientStatusActive {
		t.Fatalf("the cache took a rolled-back suspension")
	}

	if saved := h.save(suspended); saved.RevokedConnections != 1 {
		t.Fatalf("revoked %d", saved.RevokedConnections)
	}
	if get(live).RevokedAt == nil || get(other).RevokedAt != nil {
		t.Fatalf("suspension revoked the wrong connections")
	}
	var status string
	must(t, h.db.Pool().QueryRow(h.ctx, "SELECT status FROM connection_pair_challenges WHERE id = $1", pending.ChallengeID).Scan(&status))
	if status != "EXPIRED" {
		t.Fatalf("pending challenge %s", status)
	}
	_, err = h.m.pairing.create(h.ctx, h.clientRequest(client.ID, grantReqs("widgets:links:read")), pgIP)
	wantCode(t, err, apierr.PermissionDenied)

	h.save(client)
	again := h.create(h.clientRequest(client.ID, grantReqs("widgets:links:read")))
	h.save(suspended)
	_, err = h.openV2(phone, again.Code)
	wantCode(t, err, apierr.NotFound)
}

func TestProtocol1MapsToSeededClient(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	created := h.create(h.request(wire.ClientTypeMcp, "nas"))
	if h.protocolOf(created) != 1 {
		t.Fatalf("protocol")
	}
	released, err := h.m.pairing.open(h.ctx, phone, created.Code, nil)
	must(t, err)
	if released.Protocol != nil || released.App != nil || released.Grants != nil || len(released.RequestedScopes) != 2 ||
		released.RequestedScopes[0].ID != wire.ConnectionScopeReviewsRead || released.RequestedScopes[1].ID != wire.ConnectionScopeLinksRead {
		t.Fatalf("released preview %+v", released)
	}
	preview, err := h.openV2(phone, created.Code)
	must(t, err)
	if *preview.Protocol != 1 || preview.App.ID != "itmo-mcp" || preview.App.Deployment != wire.ClientDeploymentSelfHosted ||
		preview.App.Verified {
		t.Fatalf("preview %+v", preview)
	}
	reviews := scopeInfo(h.ctx, wire.ConnectionScopeReviewsRead)
	links := scopeInfo(h.ctx, wire.ConnectionScopeLinksRead)
	want := []wire.PairingGrant{
		{ID: "widgets:reviews:read", Title: &reviews.Title, Description: &reviews.Description},
		{ID: "widgets:links:read", Title: &links.Title, Description: &links.Description},
		{ID: grantItmoRefresh, Required: true, Purpose: mcpClient().Grants[3].Purpose},
	}
	if !reflect.DeepEqual(*preview.Grants, want) {
		t.Fatalf("grants %+v", *preview.Grants)
	}
	req := approval(pgBundleTx, nil, h.itmoSession())
	req.Granted = &[]string{grantItmoRefresh}
	_, err = h.approve(phone, created.ChallengeID, req)
	wantCode(t, err, apierr.InvalidRequestData)
	_, err = h.approve(phone, created.ChallengeID, approval(pgBundleTx, nil, h.itmoSession()))
	must(t, err)
	c := h.claimed(created)
	if !slices.Equal(c.connection.ItmoGrants, []string{grantItmoRefresh}) || c.connection.ClientID != "itmo-mcp" ||
		c.connection.Client != wire.ClientTypeMcp {
		t.Fatalf("claim %+v", c.connection)
	}

	// client and clientId name the same seeded entry; one of them, exactly.
	byID := h.request(wire.ClientTypeMcp, "nas")
	byID.Client, byID.ClientID = nil, ptr("itmo-mcp")
	if h.protocolOf(h.create(byID)) != 1 {
		t.Fatalf("by id protocol")
	}
	edit := func(f func(*wire.CreateChallengeRequest)) wire.CreateChallengeRequest {
		r := h.request(wire.ClientTypeMcp, "nas")
		f(&r)
		return r
	}
	for i, bad := range []wire.CreateChallengeRequest{
		edit(func(r *wire.CreateChallengeRequest) { r.ClientID = ptr("itmo-mcp") }),
		edit(func(r *wire.CreateChallengeRequest) { r.Client = nil }),
		h.request(wire.ClientTypeApp, "nas"),
		edit(func(r *wire.CreateChallengeRequest) { r.Client, r.ClientID = nil, ptr("unknown") }),
		h.request(wire.ClientTypeMcp, "nas", wire.ConnectionScopeSport),
		edit(func(r *wire.CreateChallengeRequest) {
			r.Scopes = &[]wire.ConnectionScope{wire.ConnectionScopeLinksRead}
			r.Grants = grantReqs("widgets:links:read")
		}),
	} {
		_, err := h.m.pairing.create(h.ctx, bad, pgIP)
		var e *apierr.Error
		if !errors.As(err, &e) || e.Code != apierr.InvalidRequestData {
			t.Fatalf("bad[%d]: %v", i, err)
		}
	}
}

func TestGrantsCheckedRequiredAdded(t *testing.T) {
	h := newHarness(t)
	required := true
	optional := false
	agent := h.create(h.clientRequest("itmo-widgets-agent", &[]wire.GrantRequest{{ID: "widgets:friends:read", Required: &required}}))
	if h.protocolOf(agent) != 2 || h.requestedOf(agent) !=
		`[{"id":"widgets:friends:read","required":true},{"id":"itmo:refresh:student-personal-cabinet","required":true}]` {
		t.Fatalf("agent %d %s", h.protocolOf(agent), h.requestedOf(agent))
	}
	mcp := h.create(h.clientRequest("itmo-mcp", &[]wire.GrantRequest{{ID: grantItmoSSO},
		{ID: "widgets:reviews:read", Required: &optional}, {ID: grantItmoRefresh}}))
	if got := h.requestedOf(mcp); got != `[{"id":"widgets:reviews:read","required":false},`+
		`{"id":"itmo:refresh:student-personal-cabinet","required":false},{"id":"itmo:sso","required":false}]` {
		t.Fatalf("mcp %s", got)
	}
	web := h.create(h.clientRequest("web", &[]wire.GrantRequest{{ID: "widgets:user", Required: &optional}}))
	if got := h.requestedOf(web); got != `[{"id":"widgets:user","required":true}]` {
		t.Fatalf("web %s", got)
	}
	for i, grants := range []*[]wire.GrantRequest{
		grantReqs("widgets:sport"),
		grantReqs("widgets:reviews:read", "widgets:reviews:read"),
		grantReqs("widgets:reviews:read", "itmo:refresh:another-client"),
		grantReqs(grantItmoRefresh),
		grantReqs(),
	} {
		_, err := h.m.pairing.create(h.ctx, h.clientRequest("itmo-mcp", grants), pgIP)
		var e *apierr.Error
		if !errors.As(err, &e) || e.Code != apierr.InvalidRequestData {
			t.Fatalf("grants[%d]: %v", i, err)
		}
	}
	_, err := h.m.pairing.create(h.ctx, h.clientRequest("web", grantReqs(grantItmoRefresh)), pgIP)
	wantCode(t, err, apierr.InvalidRequestData)

	// A confidential client without keys is stored, but cannot pair.
	keyless := synthetic("synthetic-confidential")
	keyless.Auth = wire.ClientAuthConfidential
	h.save(keyless)
	_, err = h.m.pairing.create(h.ctx, h.clientRequest("synthetic-confidential", grantReqs("widgets:links:read")), pgIP)
	wantCode(t, err, apierr.InvalidClient)
}

func TestIdentityUnavailableWithoutKey(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	entry := synthetic("synthetic-identity")
	entry.Grants = []ports.ClientGrant{{ID: "widgets:links:read", RequestedByDefault: true}, {ID: grantIdentity}}
	h.save(entry)
	if len(h.m.pairing.identities.jwks.Keys) != 0 {
		t.Fatalf("jwks without a key")
	}
	_, err := h.m.pairing.create(h.ctx, h.clientRequest(entry.ID, grantReqs(grantIdentity)), pgIP)
	wantCode(t, err, apierr.IdentityUnavailable)
	_, id := h.connectClient(phone, entry.ID, grantReqs("widgets:links:read"), "widgets:links:read")
	_, err = h.m.pairing.renew(h.ctx, id, wire.RenewChallengeRequest{KeyCommitment: pgCommitmentTx, Grants: grantReqs(grantIdentity)}, pgIP)
	wantCode(t, err, apierr.IdentityUnavailable)
	// A required identity is requested without being asked for, and is unavailable the same way.
	entry.Grants = []ports.ClientGrant{{ID: "widgets:links:read", RequestedByDefault: true},
		{ID: grantIdentity, Required: true, RequestedByDefault: true}}
	h.save(entry)
	_, err = h.m.pairing.create(h.ctx, h.clientRequest(entry.ID, grantReqs("widgets:links:read")), pgIP)
	wantCode(t, err, apierr.IdentityUnavailable)
	legacy := h.request(wire.ClientTypeMcp, "nas")
	legacy.Client, legacy.ClientID = nil, ptr(entry.ID)
	_, err = h.m.pairing.create(h.ctx, legacy, pgIP)
	wantCode(t, err, apierr.IdentityUnavailable)
	info, err := h.m.service.get(h.ctx, id)
	must(t, err)
	if info.Identity {
		t.Fatalf("identity granted")
	}
}

func TestProtocol2NeedsNewAppAndGranted(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	created := h.create(h.clientRequest("itmo-mcp", grantReqs("widgets:reviews:read", grantItmoRefresh, grantItmoSSO)))
	_, err := h.m.pairing.open(h.ctx, phone, created.Code, nil)
	wantCode(t, err, apierr.UpdateRequired)
	one := 1
	_, err = h.m.pairing.open(h.ctx, phone, created.Code, &one)
	wantCode(t, err, apierr.UpdateRequired)
	if c, err := h.claim(created); err != nil || !c.waiting || c.opened {
		t.Fatalf("an update-required open opened: %+v %v", c, err)
	}

	preview, err := h.openV2(phone, created.Code)
	must(t, err)
	var ids []string
	for _, g := range *preview.Grants {
		ids = append(ids, g.ID)
		if g.Granted != nil {
			t.Fatalf("a connect preview holds grants")
		}
	}
	grants := *preview.Grants
	if *preview.Protocol != 2 || !slices.Equal(ids, []string{"widgets:reviews:read", grantItmoRefresh, grantItmoSSO}) ||
		len(preview.RequestedScopes) != 1 || preview.RequestedScopes[0].ID != wire.ConnectionScopeReviewsRead ||
		*grants[2].Purpose != *mcpClient().Grants[4].Purpose {
		t.Fatalf("preview %+v", preview)
	}

	type attempt struct {
		granted []string
		bundle  string
		itmo    *wire.ItmoSession
		scopes  []wire.ConnectionScope
	}
	try := func(a attempt) (uuid.UUID, error) {
		req := approval(a.bundle, a.scopes, a.itmo)
		if a.granted != nil {
			req.Granted = &a.granted
		}
		return h.approve(phone, created.ChallengeID, req)
	}
	s := h.itmoSession()
	for i, a := range []attempt{
		{nil, pgBundleTx, s, nil},
		{[]string{"widgets:reviews:read", grantItmoSSO}, pgBundleTx, s, []wire.ConnectionScope{wire.ConnectionScopeReviewsRead}},
		{[]string{"widgets:reviews:read", "widgets:links:read"}, pgBundleTx, s, nil},
		{[]string{grantItmoSSO}, pgBundleTx, s, nil},
		{[]string{"widgets:reviews:read", grantItmoSSO}, "", s, nil},
		{[]string{"widgets:reviews:read", grantItmoSSO}, pgBundleTx, nil, nil},
		{[]string{"widgets:reviews:read"}, pgBundleTx, s, nil},
		{[]string{"widgets:reviews:read"}, "", s, nil},
	} {
		_, err := try(a)
		var e *apierr.Error
		if !errors.As(err, &e) || e.Code != apierr.InvalidRequestData {
			t.Fatalf("attempt[%d]: %v", i, err)
		}
	}
	id, err := try(attempt{[]string{"widgets:reviews:read", grantItmoSSO, grantItmoSSO}, pgBundleTx, s, nil})
	must(t, err)
	h.clock.Advance(2 * time.Second)
	c := h.claimed(created)
	if c.connection.ID != id || !bytes.Equal(c.sealedBundle, pgBundle) || !slices.Equal(c.connection.ItmoGrants, []string{grantItmoSSO}) ||
		!slices.Equal(granted(c.connection), []wire.ConnectionScope{wire.ConnectionScopeReviewsRead}) || c.connection.Itmo.Sid != pgSID ||
		!slices.Equal(h.resolve(*c.token).Scopes, []string{"reviews:read"}) {
		t.Fatalf("claim %+v", c)
	}

	// Without any ITMO grant: no sign-in, no bundle, no session.
	widgetsOnly := h.create(h.clientRequest("itmo-mcp", grantReqs("widgets:links:read", grantItmoRefresh)))
	_, err = h.openV2(phone, widgetsOnly.Code)
	must(t, err)
	_, err = h.approve(phone, widgetsOnly.ChallengeID, wire.ApprovePairingRequest{Granted: &[]string{"widgets:links:read"}})
	must(t, err)
	bare := h.claimed(widgetsOnly)
	if bare.sealedBundle != nil || bare.connection.Itmo != nil || len(bare.connection.ItmoGrants) != 0 || bare.token == nil {
		t.Fatalf("bare %+v", bare)
	}
	logged := h.logs.String()
	for _, secret := range []string{created.Code, created.ClaimSecret, pgBundleTx, pgSID} {
		if strings.Contains(logged, secret) {
			t.Fatalf("logs carry %q", secret)
		}
	}
}

func TestAppKindAlwaysProtocol2WithOwnCap(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	entry := synthetic("synthetic-app")
	entry.MaxPerUser = ptr(1)
	h.save(entry)
	legacy := h.request(wire.ClientTypeMcp, "nas")
	legacy.Client, legacy.ClientID = nil, ptr("synthetic-app")
	first := h.create(legacy)
	if h.protocolOf(first) != 2 || h.requestedOf(first) != `[{"id":"widgets:links:read","required":false}]` {
		t.Fatalf("first %d %s", h.protocolOf(first), h.requestedOf(first))
	}
	_, err := h.m.pairing.open(h.ctx, phone, first.Code, nil)
	wantCode(t, err, apierr.UpdateRequired)
	preview, err := h.openV2(phone, first.Code)
	must(t, err)
	if preview.Client != wire.ClientTypeApp {
		t.Fatalf("client %s", preview.Client)
	}
	_, err = h.approve(phone, first.ChallengeID, wire.ApprovePairingRequest{Granted: &[]string{"widgets:links:read"}})
	must(t, err)
	h.claimed(first)

	second := h.create(h.clientRequest("synthetic-app", grantReqs("widgets:links:read")))
	_, err = h.openV2(phone, second.Code)
	wantCode(t, err, apierr.BusinessRule)
}

func TestRenewalAsksForItmoGrants(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	token, id := h.connectClient(phone, "itmo-mcp", grantReqs("widgets:links:read", grantItmoRefresh), "widgets:links:read", grantItmoRefresh)
	client := h.resolve(token)
	for i, grants := range []*[]wire.GrantRequest{grantReqs("widgets:links:read"), grantReqs("itmo:refresh:another-client")} {
		_, err := h.m.pairing.renew(h.ctx, client.ConnectionID, wire.RenewChallengeRequest{KeyCommitment: pgCommitmentTx, Grants: grants}, pgIP)
		var e *apierr.Error
		if !errors.As(err, &e) || e.Code != apierr.InvalidRequestData {
			t.Fatalf("renew[%d]: %v", i, err)
		}
	}
	renew := func(grants *[]wire.GrantRequest) wire.CreatedChallenge {
		c, err := h.m.pairing.renew(h.ctx, id, wire.RenewChallengeRequest{KeyCommitment: pgCommitmentTx, Grants: grants}, pgIP)
		must(t, err)
		return c
	}

	renewal := renew(grantReqs(grantItmoRefresh, grantItmoSSO))
	if h.protocolOf(renewal) != 2 {
		t.Fatalf("protocol")
	}
	_, err := h.m.pairing.open(h.ctx, phone, renewal.Code, nil)
	wantCode(t, err, apierr.UpdateRequired)
	preview, err := h.openV2(phone, renewal.Code)
	must(t, err)
	var held []string
	for _, g := range *preview.Grants {
		held = append(held, fmt.Sprintf("%s=%v", g.ID, *g.Granted))
	}
	if preview.Kind != wire.PairKindRenew || len(preview.RequestedScopes) != 1 || preview.RequestedScopes[0].ID != wire.ConnectionScopeLinksRead ||
		!slices.Equal(held, []string{grantItmoRefresh + "=true", grantItmoSSO + "=false"}) {
		t.Fatalf("preview %+v %v", preview, held)
	}
	renewed := &wire.ItmoSession{Sid: pgSID2, ExpiresAt: instant(pgNow.Add(90 * 24 * time.Hour))}
	req := approval(pgBundleTx, nil, renewed)
	req.Granted = &[]string{grantItmoRefresh, grantItmoSSO}
	_, err = h.approve(phone, renewal.ChallengeID, req)
	must(t, err)
	c := h.claimed(renewal)
	both := []string{grantItmoRefresh, grantItmoSSO}
	if c.token != nil || !slices.Equal(c.connection.ItmoGrants, both) || *c.connection.Itmo != *renewed ||
		!slices.Equal(granted(c.connection), []wire.ConnectionScope{wire.ConnectionScopeLinksRead}) {
		t.Fatalf("renewal claim %+v", c)
	}

	// The user may turn every optional ITMO grant off: a fresh approval, the session stays as it was.
	h.clock.Advance(time.Minute)
	declined := renew(grantReqs(grantItmoSSO))
	_, err = h.openV2(phone, declined.Code)
	must(t, err)
	req = approval(pgBundleTx, nil, renewed)
	req.Granted = &[]string{}
	_, err = h.approve(phone, declined.ChallengeID, req)
	wantCode(t, err, apierr.InvalidRequestData)
	_, err = h.approve(phone, declined.ChallengeID, wire.ApprovePairingRequest{Granted: &[]string{}})
	must(t, err)
	kept := h.claimed(declined)
	if !slices.Equal(kept.connection.ItmoGrants, both) || *kept.connection.Itmo != *renewed ||
		!kept.connection.ApprovedAt.Equal(h.clock.Now()) {
		t.Fatalf("kept %+v", kept.connection)
	}

	// A released client renews with protocol 1: the v1 bundle holds the refresh token alone.
	h.clock.Advance(time.Minute)
	legacy := renew(nil)
	if h.protocolOf(legacy) != 1 || h.requestedOf(legacy) != `[{"id":"itmo:refresh:student-personal-cabinet","required":true}]` {
		t.Fatalf("legacy %d %s", h.protocolOf(legacy), h.requestedOf(legacy))
	}
	_, err = h.m.pairing.open(h.ctx, phone, legacy.Code, nil)
	must(t, err)
	_, err = h.approve(phone, legacy.ChallengeID, approval(pgBundleTx, nil, h.itmoSession()))
	must(t, err)
	if got := h.claimed(legacy).connection.ItmoGrants; !slices.Equal(got, []string{grantItmoRefresh}) {
		t.Fatalf("legacy grants %v", got)
	}

	// The web asks for no ITMO grant.
	_, webID := h.connectClient(phone, "web", nil, "widgets:user")
	webRenewal, err := h.m.pairing.renew(h.ctx, webID, wire.RenewChallengeRequest{KeyCommitment: pgCommitmentTx}, pgIP)
	must(t, err)
	if got := h.requestedOf(webRenewal); got != "[]" {
		t.Fatalf("web renewal %s", got)
	}
	_, err = h.m.pairing.renew(h.ctx, webID, wire.RenewChallengeRequest{KeyCommitment: pgCommitmentTx, Grants: grantReqs(grantItmoRefresh)}, pgIP)
	wantCode(t, err, apierr.InvalidRequestData)
}

func TestPhoneTakesItmoAccessBack(t *testing.T) {
	h := newHarness(t)
	phone, stranger := h.user(), h.user()
	token, id := h.connectClient(phone, "itmo-mcp", grantReqs("widgets:links:read", grantItmoSSO), "widgets:links:read", grantItmoSSO)
	if !h.isClientSession(pgSID) {
		t.Fatalf("no client session")
	}
	wantCode(t, h.m.service.itmoClosed(h.ctx, stranger, id), apierr.NotFound)
	wantCode(t, h.m.service.itmoClosed(h.ctx, phone, uuid.New()), apierr.NotFound)

	must(t, h.m.service.itmoClosed(h.ctx, phone, id))
	must(t, h.m.service.itmoClosed(h.ctx, phone, id))
	info, err := h.m.service.get(h.ctx, id)
	must(t, err)
	if info.ItmoStatus != wire.ItmoStatusClosed || len(info.ItmoGrants) != 0 || info.Itmo != nil || info.RevokedAt != nil ||
		h.resolve(token) == nil || h.holdsSession(pgSID) || !h.isClientSession(pgSID) {
		t.Fatalf("closed %+v", info)
	}
	if n := h.count("SELECT count(*) FROM connections WHERE id = $1 AND itmo_sid IS NULL AND itmo_expires_at IS NULL", id); n != 1 {
		t.Fatalf("the session is kept")
	}
	must(t, h.m.service.revoke(h.ctx, phone, id))
	wantCode(t, h.m.service.itmoClosed(h.ctx, phone, id), apierr.BusinessRule)
}
