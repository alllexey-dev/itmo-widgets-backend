package connections

import (
	"crypto/ed25519"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of the Kotlin ConfidentialClientsPersistenceTest: with an identity signing key, a confidential client proving
// itself at create, renewal and claim, the identity grant and its JWT, connections without Widgets scopes.

const devRefresh = "itmo:refresh:student-personal-cabinet-dev"

var identityKey = fixedKey(21)

func newConfidentialHarness(t *testing.T) *harness {
	h := newHarness(t, func(c *config.Connections) {
		c.IdentityPrivateKey = pkcs8Text(t, identityKey)
		c.IdentityKeyID = "test-1"
	})
	h.clock.Set(time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC))
	h.save(*serviceClient())
	return h
}

func (h *harness) userNamed(name *string) uuid.UUID {
	h.t.Helper()
	id := uuid.New()
	if _, err := h.db.Pool().Exec(h.ctx, "INSERT INTO users (id, isu, name, enrolled_at) VALUES ($1, $2, $3, now())", id,
		nextISU.Add(1), name); err != nil {
		h.t.Fatal(err)
	}
	return id
}

// assertion is a client assertion of the synthetic service signed with key (its registered key when nil).
func (h *harness) assertion(jti string, key ed25519.PrivateKey) *string {
	h.t.Helper()
	if jti == "" {
		jti = uuid.NewString()
	}
	if key == nil {
		key = serviceKey
	}
	now := h.clock.Now().Unix()
	type claims struct {
		Iss string `json:"iss"`
		Sub string `json:"sub"`
		Aud string `json:"aud"`
		Jti string `json:"jti"`
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
	}
	type header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
		Typ string `json:"typ"`
	}
	token, err := signJWS(header{"EdDSA", "2026-11", "JWT"},
		claims{"synthetic-service", "synthetic-service", "https://widgets.alllexey.dev", jti, now, now + 60}, key)
	must(h.t, err)
	return &token
}

func (h *harness) serviceRequest(assertion *string, grants *[]wire.GrantRequest) wire.CreateChallengeRequest {
	return wire.CreateChallengeRequest{Kind: wire.PairKindConnect, KeyCommitment: pgCommitmentTx, Name: "Synthetic service",
		ClientID: ptr("synthetic-service"), Grants: grants, ClientAssertion: assertion}
}

func (h *harness) isuOf(user uuid.UUID) int {
	return h.count("SELECT isu FROM users WHERE id = $1", user)
}

// verifyIdentity checks that token verifies against the JWKS and carries exactly these claims.
func (h *harness) verifyIdentity(token *string, isu int, name *string, connectionID uuid.UUID, issuedAt time.Time) {
	h.t.Helper()
	if token == nil {
		h.t.Fatalf("no identity token")
	}
	parsed := parseJWS(*token, 4096)
	key, ok := publicKeyOf(h.m.pairing.identities.jwks.Keys[0].X)
	if parsed == nil || !ok || !parsed.verifiedBy(key) {
		h.t.Fatalf("the identity token does not verify")
	}
	parts := strings.Split(*token, ".")
	header, _ := unb64(parts[0])
	claims, _ := unb64(parts[1])
	if string(header) != `{"alg":"EdDSA","kid":"test-1","typ":"JWT"}` {
		h.t.Fatalf("header %s", header)
	}
	jti, _ := parsed.claims.text("jti")
	if uuid.MustParse(jti).String() != jti {
		h.t.Fatalf("jti %s", jti)
	}
	named := ""
	if name != nil {
		named = fmt.Sprintf(`"name":"%s",`, *name)
	}
	iat := issuedAt.Unix()
	want := fmt.Sprintf(`{"iss":"https://widgets.alllexey.dev","aud":"synthetic-service","sub":"%d","isu":%d,%s"cid":"%s","jti":"%s","iat":%d,"exp":%d}`,
		isu, isu, named, connectionID, jti, iat, iat+300)
	if string(claims) != want {
		h.t.Fatalf("claims\n%s\nwant\n%s", claims, want)
	}
}

func grantsOf(p wire.PairingPreview) []string {
	var out []string
	for _, g := range *p.Grants {
		state := "nil"
		if g.Granted != nil {
			state = fmt.Sprint(*g.Granted)
		}
		out = append(out, fmt.Sprintf("%s/%v/%s", g.ID, g.Required, state))
	}
	return out
}

func TestConfidentialClientProvesItselfAndGetsIdentity(t *testing.T) {
	h := newConfidentialHarness(t)
	name := "Тестов Тест"
	phone := h.userNamed(&name)
	isu := h.isuOf(phone)
	both := grantReqs(grantIdentity, devRefresh)
	_, err := h.m.pairing.create(h.ctx, h.serviceRequest(nil, both), pgIP)
	wantCode(t, err, apierr.InvalidClient)
	_, err = h.m.pairing.create(h.ctx, h.serviceRequest(h.assertion("", randomKey(t)), both), pgIP)
	wantCode(t, err, apierr.InvalidClient)
	first := h.assertion("", nil)
	created := h.create(h.serviceRequest(first, both))
	_, err = h.m.pairing.create(h.ctx, h.serviceRequest(first, both), pgIP)
	wantCode(t, err, apierr.InvalidClient)

	preview, err := h.openV2(phone, created.Code)
	must(t, err)
	service := serviceClient()
	wantApp := wire.ClientAppInfo{ID: service.ID, Name: service.Name, Homepage: service.Homepage, Deployment: service.Deployment,
		Verified: true, ReturnURL: ptr("https://example.com/connected")}
	if *preview.Protocol != 2 || preview.Client != wire.ClientTypeApp || !reflect.DeepEqual(*preview.App, wantApp) {
		t.Fatalf("preview %+v %+v", preview, *preview.App)
	}
	text := identityText(h.ctx)
	grants := *preview.Grants
	if len(grants) != 2 || grants[0].ID != grantIdentity || !grants[0].Required || *grants[0].Title != text.title ||
		*grants[0].Description != text.description || *grants[0].Purpose != *service.Grants[1].Purpose || grants[0].Granted != nil ||
		grants[1].ID != devRefresh || grants[1].Required || grants[1].Title != nil || *grants[1].Purpose != *service.Grants[2].Purpose ||
		len(preview.RequestedScopes) != 0 {
		t.Fatalf("grants %+v", grants)
	}
	_, err = h.approve(phone, created.ChallengeID, wire.ApprovePairingRequest{Granted: &[]string{}})
	wantCode(t, err, apierr.InvalidRequestData)
	id, err := h.approve(phone, created.ChallengeID, wire.ApprovePairingRequest{Granted: &[]string{grantIdentity}})
	must(t, err)

	// The claim checks the assertion against the challenge's client before the claim secret.
	_, err = h.claim(created)
	wantCode(t, err, apierr.InvalidClient)
	h.clock.Advance(2 * time.Second)
	_, err = h.m.pairing.claim(h.ctx, created.ChallengeID, "wrong", nil)
	wantCode(t, err, apierr.InvalidClient)
	h.clock.Advance(2 * time.Second)
	_, err = h.m.pairing.claim(h.ctx, created.ChallengeID, strings.Repeat("a", 43), h.assertion("", nil))
	wantCode(t, err, apierr.NotFound)
	h.clock.Advance(2 * time.Second)
	c, err := h.m.pairing.claim(h.ctx, created.ChallengeID, created.ClaimSecret, h.assertion("", nil))
	must(t, err)
	if c.waiting || c.connection.ID != id || c.sealedBundle != nil || !c.connection.Identity || !c.connection.App.Verified ||
		len(c.connection.Scopes) != 1 || c.connection.Scopes[0].Scope.ID != wire.ConnectionScopeLinksRead || c.connection.Scopes[0].Granted {
		t.Fatalf("claim %+v", c)
	}
	h.verifyIdentity(c.identity, isu, &name, id, h.clock.Now())

	// A connection with identity alone holds a token that reaches the client routes and no scoped route.
	if client := h.resolve(*c.token); len(client.Scopes) != 0 {
		t.Fatalf("scopes %v", client.Scopes)
	}
	if permitted(wire.ClientTypeApp, nil, "GET", "/api/client/me") == nil ||
		permitted(wire.ClientTypeApp, nil, "GET", "/api/subjects/42/links") != nil {
		t.Fatalf("policy of a scopeless app")
	}
	for _, scopes := range [][]wire.ConnectionScope{{wire.ConnectionScopeLinksRead}, {}} {
		_, err := h.m.service.updateScopes(h.ctx, phone, id, scopes, true)
		wantCode(t, err, apierr.InvalidRequestData)
	}

	// A renewal proves itself too; identity asked again comes again, marked as held.
	renew := func(assertion *string, grants ...string) (wire.CreatedChallenge, error) {
		return h.m.pairing.renew(h.ctx, id, wire.RenewChallengeRequest{KeyCommitment: pgCommitmentTx, Grants: grantReqs(grants...),
			ClientAssertion: assertion}, pgIP)
	}
	_, err = renew(nil, grantIdentity)
	wantCode(t, err, apierr.InvalidClient)
	_, err = renew(h.assertion("", nil), "widgets:links:read")
	wantCode(t, err, apierr.InvalidRequestData)
	renewal, err := renew(h.assertion("", nil), grantIdentity)
	must(t, err)
	renewPreview, err := h.openV2(phone, renewal.Code)
	must(t, err)
	if renewPreview.Kind != wire.PairKindRenew || !slices.Equal(grantsOf(renewPreview), []string{"identity/true/true"}) {
		t.Fatalf("renew preview %v", grantsOf(renewPreview))
	}
	_, err = h.approve(phone, renewal.ChallengeID, wire.ApprovePairingRequest{Granted: &[]string{grantIdentity}})
	must(t, err)
	h.clock.Advance(time.Minute)
	renewed, err := h.m.pairing.claim(h.ctx, renewal.ChallengeID, renewal.ClaimSecret, h.assertion("", nil))
	must(t, err)
	if renewed.token != nil {
		t.Fatalf("a renewal hands a token out")
	}
	h.verifyIdentity(renewed.identity, isu, &name, id, h.clock.Now())

	// A renewal for an ITMO grant alone hands no identity over.
	itmo, err := renew(h.assertion("", nil), devRefresh)
	must(t, err)
	itmoPreview, err := h.openV2(phone, itmo.Code)
	must(t, err)
	if !slices.Equal(grantsOf(itmoPreview), []string{devRefresh + "/false/false"}) {
		t.Fatalf("itmo preview %v", grantsOf(itmoPreview))
	}
	req := approval(pgBundleTx, nil, &wire.ItmoSession{Sid: pgSID, ExpiresAt: instant(h.clock.Now().Add(90 * 24 * time.Hour))})
	req.Granted = &[]string{devRefresh}
	_, err = h.approve(phone, itmo.ChallengeID, req)
	must(t, err)
	h.clock.Advance(2 * time.Second)
	sealed, err := h.m.pairing.claim(h.ctx, itmo.ChallengeID, itmo.ClaimSecret, h.assertion("", nil))
	must(t, err)
	if sealed.identity != nil || sealed.sealedBundle == nil || !slices.Equal(sealed.connection.ItmoGrants, []string{devRefresh}) ||
		!sealed.connection.Identity {
		t.Fatalf("sealed %+v", sealed)
	}

	logged := h.logs.String()
	if strings.Contains(logged, (*first)[strings.LastIndex(*first, ".")+1:]) ||
		strings.Contains(logged, (*c.identity)[strings.LastIndex(*c.identity, ".")+1:]) {
		t.Fatalf("logs carry a signature")
	}
	if !strings.Contains(logged, `msg="client assertion rejected"`) || !strings.Contains(logged, "client=synthetic-service") ||
		!strings.Contains(logged, `check="replayed jti"`) {
		t.Fatalf("no replay in the log:\n%s", logged)
	}
}

func TestIdentityOnlyWhenGrantedAndNameless(t *testing.T) {
	h := newConfidentialHarness(t)
	entry := *serviceClient()
	entry.Grants = []ports.ClientGrant{{ID: "widgets:links:read", RequestedByDefault: true}, {ID: grantIdentity, RequestedByDefault: true}}
	h.save(entry)
	phone := h.userNamed(nil)
	declined := h.create(h.serviceRequest(h.assertion("", nil), nil))
	preview, err := h.openV2(phone, declined.Code)
	must(t, err)
	if !slices.Equal(grantsOf(preview), []string{"widgets:links:read/false/nil", "identity/false/nil"}) {
		t.Fatalf("grants %v", grantsOf(preview))
	}
	_, err = h.approve(phone, declined.ChallengeID, wire.ApprovePairingRequest{Granted: &[]string{"widgets:links:read"}})
	must(t, err)
	bare, err := h.m.pairing.claim(h.ctx, declined.ChallengeID, declined.ClaimSecret, h.assertion("", nil))
	must(t, err)
	if bare.identity != nil || bare.connection.Identity ||
		!slices.Equal(granted(bare.connection), []wire.ConnectionScope{wire.ConnectionScopeLinksRead}) {
		t.Fatalf("bare %+v", bare.connection)
	}
	renew := func() wire.CreatedChallenge {
		c, err := h.m.pairing.renew(h.ctx, bare.connection.ID, wire.RenewChallengeRequest{KeyCommitment: pgCommitmentTx,
			Grants: grantReqs(grantIdentity), ClientAssertion: h.assertion("", nil)}, pgIP)
		must(t, err)
		return c
	}
	// A renewal may add identity later; it is never taken away.
	added := renew()
	addedPreview, err := h.openV2(phone, added.Code)
	must(t, err)
	if !slices.Equal(grantsOf(addedPreview), []string{"identity/false/false"}) {
		t.Fatalf("added %v", grantsOf(addedPreview))
	}
	_, err = h.approve(phone, added.ChallengeID, wire.ApprovePairingRequest{Granted: &[]string{grantIdentity}})
	must(t, err)
	later, err := h.m.pairing.claim(h.ctx, added.ChallengeID, added.ClaimSecret, h.assertion("", nil))
	must(t, err)
	h.verifyIdentity(later.identity, h.isuOf(phone), nil, bare.connection.ID, h.clock.Now())
	h.clock.Advance(time.Minute)
	kept := renew()
	_, err = h.openV2(phone, kept.Code)
	must(t, err)
	_, err = h.approve(phone, kept.ChallengeID, wire.ApprovePairingRequest{Granted: &[]string{}})
	must(t, err)
	info, err := h.m.service.get(h.ctx, bare.connection.ID)
	must(t, err)
	if !info.Identity {
		t.Fatalf("a renewal took identity away")
	}

	// A public client never sends an assertion.
	mcp := wire.ClientTypeMcp
	public := wire.CreateChallengeRequest{Kind: wire.PairKindConnect, Client: &mcp, KeyCommitment: pgCommitmentTx, Name: "nas",
		ClientAssertion: h.assertion("", nil)}
	_, err = h.m.pairing.create(h.ctx, public, pgIP)
	wantCode(t, err, apierr.InvalidRequestData)
	public.ClientAssertion = nil
	legacy := h.create(public)
	_, err = h.m.pairing.claim(h.ctx, legacy.ChallengeID, legacy.ClaimSecret, h.assertion("", nil))
	wantCode(t, err, apierr.InvalidRequestData)
}

func TestUsedAssertionIdsExpire(t *testing.T) {
	h := newConfidentialHarness(t)
	count := func() int {
		return h.count("SELECT count(*) FROM connection_client_assertions WHERE client_id = 'synthetic-service'")
	}
	h.create(h.serviceRequest(h.assertion("kept-for-a-while", nil), grantReqs(grantIdentity, devRefresh)))
	if count() != 1 {
		t.Fatalf("assertions %d", count())
	}
	h.clock.Advance(80 * time.Second)
	h.expireChallenges()
	if count() != 1 {
		t.Fatalf("an unexpired assertion id went")
	}
	h.clock.Advance(20 * time.Second)
	h.expireChallenges()
	if count() != 0 {
		t.Fatalf("an expired assertion id stays")
	}
}

func TestJwksCarriesConfiguredKey(t *testing.T) {
	h := newConfidentialHarness(t)
	keys := h.m.pairing.identities.jwks.Keys
	if len(keys) != 1 || keys[0] != (wire.Jwk{Kty: "OKP", Crv: "Ed25519", X: publicText(identityKey), Kid: "test-1", Use: "sig", Alg: "EdDSA"}) {
		t.Fatalf("jwks %+v", keys)
	}
}
