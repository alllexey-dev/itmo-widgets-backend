package scenarios

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// The client registry from the admin routes, client apps of kind app (protocol 2), confidential clients with their
// assertions, the identity grant and suspension (docs/contracts/connections.md#registry). Made-up ISU numbers of this
// file: 320240-320249. The entries are named replay-*, so the seeded ones the other scenarios pair with stay as
// they are.
const (
	isuClientsRegAdmin   = 320240
	isuClientsRegUser    = 320241
	connectionsAssertAud = "https://widgets.alllexey.dev"
)

func init() {
	replay.Register(replay.Scenario{Name: "connections/registry", Run: connectionsRegistry})
}

// connectionsAssertion is a client assertion of clientID signed with key: the same token goes to both sides, and each
// database records its jti once.
func connectionsAssertion(key ed25519.PrivateKey, kid, clientID string, edit func(h, c map[string]any)) string {
	now := time.Now().Unix()
	h := map[string]any{"alg": "EdDSA", "kid": kid, "typ": "JWT"}
	c := map[string]any{"iss": clientID, "sub": clientID, "aud": connectionsAssertAud, "jti": connectionsB64(16), "iat": now, "exp": now + 50}
	if edit != nil {
		edit(h, c)
	}
	hb, _ := json.Marshal(h)
	cb, _ := json.Marshal(c)
	in := base64.RawURLEncoding.EncodeToString(hb) + "." + base64.RawURLEncoding.EncodeToString(cb)
	return in + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(in)))
}

// connectionsJwtClaims are the claims of a compact JWT, nil when it is not one.
func connectionsJwtClaims(token string) map[string]any {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var c map[string]any
	if json.Unmarshal(b, &c) != nil {
		return nil
	}
	return c
}

// connectionsCompareIdentity checks the identity tokens both sides minted at a claim: the opaque rule of the comparison only
// says that both are JWTs, so their claims are compared here, leaving out what is random or per side.
func connectionsCompareIdentity(s *replay.S, r *replay.Result, wantName bool) {
	var claims [2]map[string]any
	for i, side := range replay.Sides {
		claims[i] = connectionsJwtClaims(r.Str(side, "data.identity"))
		if claims[i] == nil {
			s.Failf("identity on %s: no JWT", side)
			return
		}
		iat, _ := claims[i]["iat"].(float64)
		exp, _ := claims[i]["exp"].(float64)
		if exp-iat != 300 {
			s.Failf("identity on %s: exp - iat = %v", side, exp-iat)
		}
		if _, ok := claims[i]["name"]; ok != wantName {
			s.Failf("identity on %s: name present %v", side, ok)
		}
		for _, k := range []string{"jti", "iat", "exp", "cid"} {
			delete(claims[i], k)
		}
	}
	if !maps.EqualFunc(claims[0], claims[1], func(a, b any) bool { return fmt.Sprint(a) == fmt.Sprint(b) }) {
		s.Failf("identity claims differ: kotlin %v, go %v", claims[0], claims[1])
	}
}

func connectionsRegistry(s *replay.S) {
	admin, u := s.User(isuClientsRegAdmin), s.User(isuClientsRegUser)
	admin.Enroll()
	u.Enroll()
	admin.GrantRole("ADMIN")
	ab, ub := admin.Bearer(), u.Bearer()
	put := func(id string) string { return "/api/admin/connection-clients/" + id }

	s.Step("the seeded registry", replay.Req{Method: "GET", Path: "/api/admin/connection-clients", Auth: ab, Want: 200})
	s.Step("the registry for a user", replay.Req{Method: "GET", Path: "/api/admin/connection-clients", Auth: ub, Want: 403})

	app := map[string]any{"id": "replay-app", "kind": "app", "name": "Replay app", "homepage": "https://example.invalid/app",
		"iconUrl": nil, "deployment": "hosted", "auth": "public", "status": "active", "maxPerUser": 1,
		"returnUrl": "https://example.invalid/back", "keys": []any{},
		"grants": []map[string]any{
			{"id": "widgets:reviews:read", "required": true, "requestedByDefault": true, "purpose": nil},
			{"id": "identity", "required": false, "requestedByDefault": false, "purpose": "чтобы узнать вас"},
			{"id": "itmo:refresh:student-personal-cabinet", "required": false, "requestedByDefault": true, "purpose": "чтобы видеть расписание"},
		}}
	with := func(m map[string]any, k string, v any) map[string]any {
		c := maps.Clone(m)
		c[k] = v
		return c
	}
	for _, c := range []struct {
		name string
		body map[string]any
	}{
		{"no keys", func() map[string]any { c := maps.Clone(app); delete(c, "keys"); return c }()},
		{"another id in the body", with(app, "id", "replay-other")},
		{"a bad slug", with(app, "id", "Replay_App")},
		{"an unknown grant", with(app, "grants", []map[string]any{{"id": "widgets:everything", "required": false, "requestedByDefault": true}})},
		{"no Widgets grant", with(app, "grants", []map[string]any{{"id": "itmo:refresh:student-personal-cabinet", "required": true, "requestedByDefault": true}})},
		{"itmo:sso on a hosted entry", with(app, "grants", []map[string]any{{"id": "widgets:links:read", "required": true, "requestedByDefault": true},
			{"id": "itmo:sso", "required": false, "requestedByDefault": false}})},
		{"a grant twice", with(app, "grants", []map[string]any{{"id": "identity", "required": true, "requestedByDefault": true},
			{"id": "identity", "required": false, "requestedByDefault": false}})},
		{"keys on a public entry", with(app, "keys", []map[string]any{{"kid": "k1", "publicKey": base64.RawURLEncoding.EncodeToString(make([]byte, 32))}})},
		{"an http homepage", with(app, "homepage", "http://example.invalid")},
		{"cap 0", with(app, "maxPerUser", 0)},
		{"cap 101", with(app, "maxPerUser", 101)},
		{"a name of 61", with(app, "name", strings.Repeat("n", 61))},
		{"a purpose of 201", with(app, "grants", []map[string]any{{"id": "identity", "required": true, "requestedByDefault": true, "purpose": strings.Repeat("п", 201)}})},
		{"an unknown kind", with(app, "kind", "robot")},
		{"web with an ITMO grant", with(with(app, "kind", "web"), "grants", []map[string]any{{"id": "widgets:user", "required": true, "requestedByDefault": true},
			{"id": "itmo:refresh:student-personal-cabinet", "required": false, "requestedByDefault": false}})},
	} {
		id := "replay-app"
		if v, ok := c.body["id"].(string); ok && c.name == "a bad slug" {
			id = v
		}
		s.Step("put: "+c.name, replay.Req{Method: "PUT", Path: put(id), Auth: ab, JSON: c.body, Op: "PUT /api/admin/connection-clients/{id}"})
	}
	s.Step("put replay-app", replay.Req{Method: "PUT", Path: put("replay-app"), Auth: ab, JSON: app, Want: 200})
	s.Step("put replay-app again, unchanged", replay.Req{Method: "PUT", Path: put("replay-app"), Auth: ab, JSON: app, Want: 200})
	s.Step("put by a user", replay.Req{Method: "PUT", Path: put("replay-app"), Auth: ub, JSON: app, Want: 403})
	s.Step("change the kind", replay.Req{Method: "PUT", Path: put("replay-app"), Auth: ab, JSON: with(app, "kind", "mcp"), Want: 400})
	s.Step("change an agent's kind", replay.Req{Method: "PUT", Path: put("itmo-widgets-agent"), Auth: ab,
		JSON: with(with(app, "id", "itmo-widgets-agent"), "kind", "app"), Want: 400})

	// An app entry pairs with protocol 2 only; the user picks identity.
	const n = "rapp"
	connectionsCreateChallenge(s, n, map[string]any{"kind": "CONNECT", "clientId": "replay-app", "name": "Replay app on a laptop",
		"grants": []map[string]any{{"id": "identity"}}}, 200)
	open := "/api/users/me/pair/{{" + n + ".code}}/open"
	s.Step("open without protocol", replay.Req{Method: "POST", Path: open, Auth: ub, Want: 409})
	s.Step("open with protocol 2", replay.Req{Method: "POST", Path: open + "?protocol=2", Auth: ub, Want: 200})
	s.Step("approve without the required grant", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{" + n + ".challengeId}}/approve", Auth: ub,
		JSON: map[string]any{"granted": []string{"identity"}}, Want: 400})
	s.Step("approve", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{" + n + ".challengeId}}/approve", Auth: ub,
		JSON: map[string]any{"granted": []string{"identity", "widgets:reviews:read"}}, Want: 200}).Capture(n+".connectionId", "data.connectionId")
	connectionsClaimPause()
	r := connectionsClaim(s, n, "claim with identity", 200).Capture(n+".token", "data.token")
	connectionsCompareIdentity(s, r, true)
	appTok := replay.BearerVar(n + ".token")
	s.Step("app me", replay.Req{Method: "GET", Path: "/api/client/me", Auth: appTok, Want: 200})
	s.Step("app reviews", replay.Req{Method: "GET", Path: "/api/teachers/summary-levels?isu=320299", Auth: appTok, Want: 200})
	s.Step("app status", replay.Req{Method: "PUT", Path: "/api/client/status", Auth: appTok, JSON: map[string]any{"itmo": "ok"}, Want: 403})
	s.Step("devices with the app", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: ub, Want: 200})

	// The cap of the entry is one.
	connectionsCreateChallenge(s, "rapp2", map[string]any{"kind": "CONNECT", "clientId": "replay-app", "name": "Second"}, 200)
	s.Step("open over the cap", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{rapp2.code}}/open?protocol=2", Auth: ub, Want: 409})

	// Renewal of an app connection without grants asks for its ITMO grants (none: the refresh grant).
	s.Step("app renews", replay.Req{Method: "POST", Path: "/api/client/pair/renew", Auth: appTok, JSON: map[string]any{"keyCommitment": connectionsB64(32)}, Want: 200}).
		Capture("rappr.challengeId", "data.challengeId").Capture("rappr.code", "data.code").Capture("rappr.claimSecret", "data.claimSecret")
	s.Step("open the app renewal", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{rappr.code}}/open?protocol=2", Auth: ub, Want: 200})
	s.Step("approve the app renewal", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{rappr.challengeId}}/approve", Auth: ub,
		JSON: map[string]any{"granted": []string{"itmo:refresh:student-personal-cabinet"}, "sealedBundle": connectionsB64(80),
			"itmo": connectionsItmoSession("replay-app-sid", 5*24*time.Hour)}, Want: 200})
	connectionsClaimPause()
	connectionsClaim(s, "rappr", "claim the app renewal", 200)
	s.Step("app renews asking for identity", replay.Req{Method: "POST", Path: "/api/client/pair/renew", Auth: appTok,
		JSON: map[string]any{"keyCommitment": connectionsB64(32), "grants": []map[string]any{{"id": "identity"}}}, Want: 200}).
		Capture("rappi.challengeId", "data.challengeId").Capture("rappi.code", "data.code").Capture("rappi.claimSecret", "data.claimSecret")
	s.Step("open the identity renewal", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{rappi.code}}/open?protocol=2", Auth: ub, Want: 200})
	s.Step("approve the identity renewal", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{rappi.challengeId}}/approve", Auth: ub,
		JSON: map[string]any{"granted": []string{"identity"}}, Want: 200})
	connectionsClaimPause()
	connectionsCompareIdentity(s, connectionsClaim(s, "rappi", "claim the identity renewal", 200), true)
	s.Step("renew with a widgets grant", replay.Req{Method: "POST", Path: "/api/client/pair/renew", Auth: appTok,
		JSON: map[string]any{"keyCommitment": connectionsB64(32), "grants": []map[string]any{{"id": "widgets:reviews:read"}}}, Want: 400})

	// A confidential entry proves itself with an assertion on create, renew and claim.
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	conf := map[string]any{"id": "replay-conf", "kind": "app", "name": "Replay confidential", "homepage": nil, "iconUrl": nil,
		"deployment": "hosted", "auth": "confidential", "status": "active", "maxPerUser": nil, "returnUrl": nil,
		"keys": []map[string]any{{"kid": "replay-k1", "publicKey": base64.RawURLEncoding.EncodeToString(pub)}},
		"grants": []map[string]any{{"id": "identity", "required": true, "requestedByDefault": true, "purpose": nil},
			{"id": "widgets:links:read", "required": false, "requestedByDefault": false, "purpose": nil}}}
	s.Step("put a confidential entry without keys", replay.Req{Method: "PUT", Path: put("replay-conf"), Auth: ab, JSON: with(conf, "keys", []any{}), Want: 200})
	connectionsCreateChallenge(s, "conf0", map[string]any{"kind": "CONNECT", "clientId": "replay-conf", "name": "Conf"}, 401)
	s.Step("put the key", replay.Req{Method: "PUT", Path: put("replay-conf"), Auth: ab, JSON: conf, Want: 200})
	s.Step("put a key twice", replay.Req{Method: "PUT", Path: put("replay-conf"), Auth: ab, Want: 400,
		JSON: with(conf, "keys", []map[string]any{conf["keys"].([]map[string]any)[0], conf["keys"].([]map[string]any)[0]})})
	s.Step("the registry now", replay.Req{Method: "GET", Path: "/api/admin/connection-clients", Auth: ab, Want: 200})
	connectionsCreateChallenge(s, "conf1", map[string]any{"kind": "CONNECT", "clientId": "replay-conf", "name": "Conf"}, 401)
	good := connectionsAssertion(key, "replay-k1", "replay-conf", nil)
	for _, c := range []struct {
		name string
		edit func(h, c map[string]any)
	}{
		{"wrong kid", func(h, _ map[string]any) { h["kid"] = "replay-k2" }},
		{"wrong alg", func(h, _ map[string]any) { h["alg"] = "HS256" }},
		{"wrong iss", func(_, c map[string]any) { c["iss"] = "replay-app" }},
		{"wrong aud", func(_, c map[string]any) { c["aud"] = "https://dev.widgets.alllexey.dev" }},
		{"aud as an array", func(_, c map[string]any) { c["aud"] = []string{"x", connectionsAssertAud} }},
		{"lives 61 s", func(_, c map[string]any) { c["exp"] = c["iat"].(int64) + 61 }},
		{"expired", func(_, c map[string]any) { c["iat"] = time.Now().Unix() - 200; c["exp"] = time.Now().Unix() - 150 }},
		{"from the future", func(_, c map[string]any) { c["iat"] = time.Now().Unix() + 120; c["exp"] = time.Now().Unix() + 160 }},
		{"no jti", func(_, c map[string]any) { delete(c, "jti") }},
		{"iat a string", func(_, c map[string]any) { c["iat"] = fmt.Sprint(c["iat"]) }},
	} {
		s.Step("create: assertion "+c.name, replay.Req{Method: "POST", Path: "/api/pair/challenges",
			JSON: map[string]any{"kind": "CONNECT", "clientId": "replay-conf", "name": "Conf", "keyCommitment": connectionsB64(32),
				"clientAssertion": connectionsAssertion(key, "replay-k1", "replay-conf", c.edit)}})
	}
	s.Step("create: an assertion that is not a JWS", replay.Req{Method: "POST", Path: "/api/pair/challenges", Want: 401,
		JSON: map[string]any{"kind": "CONNECT", "clientId": "replay-conf", "name": "Conf", "keyCommitment": connectionsB64(32), "clientAssertion": "a.b.c"}})
	connectionsCreateChallenge(s, "conf", map[string]any{"kind": "CONNECT", "clientId": "replay-conf", "name": "Conf", "clientAssertion": good}, 200)
	s.Step("the same assertion again", replay.Req{Method: "POST", Path: "/api/pair/challenges", Want: 401,
		JSON: map[string]any{"kind": "CONNECT", "clientId": "replay-conf", "name": "Conf", "keyCommitment": connectionsB64(32), "clientAssertion": good}})
	s.Step("open the confidential pairing", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{conf.code}}/open?protocol=2", Auth: ub, Want: 200})
	s.Step("approve it", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{conf.challengeId}}/approve", Auth: ub,
		JSON: map[string]any{"granted": []string{"identity"}}, Want: 200}).Capture("conf.connectionId", "data.connectionId")
	connectionsClaimPause()
	connectionsClaim(s, "conf", "claim without an assertion", 401)
	connectionsClaimPause()
	s.Step("conf: claim with an assertion of another entry", replay.Req{Method: "POST", Path: "/api/pair/challenges/{{conf.challengeId}}/claim", Want: 401,
		JSON: map[string]any{"claimSecret": "{{conf.claimSecret}}", "clientAssertion": connectionsAssertion(key, "replay-k1", "replay-app", nil)}})
	connectionsClaimPause()
	s.Step("conf: claim with a wrong secret and a good assertion", replay.Req{Method: "POST", Path: "/api/pair/challenges/{{conf.challengeId}}/claim", Want: 404,
		JSON: map[string]any{"claimSecret": connectionsB64(32), "clientAssertion": connectionsAssertion(key, "replay-k1", "replay-conf", nil)}})
	connectionsClaimPause()
	r = s.Step("conf: claim", replay.Req{Method: "POST", Path: "/api/pair/challenges/{{conf.challengeId}}/claim", Want: 200,
		JSON: map[string]any{"claimSecret": "{{conf.claimSecret}}", "clientAssertion": connectionsAssertion(key, "replay-k1", "replay-conf", nil)}}).
		Capture("conf.token", "data.token")
	connectionsCompareIdentity(s, r, true)
	confTok := replay.BearerVar("conf.token")
	s.Step("identity-only me", replay.Req{Method: "GET", Path: "/api/client/me", Auth: confTok, Want: 200})
	s.Step("identity-only on a scoped route", replay.Req{Method: "GET", Path: "/api/teachers/summary-levels?isu=320299", Auth: confTok, Want: 403})
	s.Step("identity-only scopes", replay.Req{Method: "PUT", Path: "/api/users/me/connections/{{conf.connectionId}}/scopes", Auth: ub,
		JSON: map[string]any{"scopes": []string{"links:read"}}})
	s.Step("conf renews without an assertion", replay.Req{Method: "POST", Path: "/api/client/pair/renew", Auth: confTok, JSON: map[string]any{"keyCommitment": connectionsB64(32)}, Want: 401})
	s.Step("conf renews", replay.Req{Method: "POST", Path: "/api/client/pair/renew", Auth: confTok, Want: 200,
		JSON: map[string]any{"keyCommitment": connectionsB64(32), "clientAssertion": connectionsAssertion(key, "replay-k1", "replay-conf", nil)}})
	s.Step("devices with every kind", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: ub, Want: 200})

	// Suspending an entry revokes its connections and ends its challenges.
	s.Step("suspend replay-app", replay.Req{Method: "PUT", Path: put("replay-app"), Auth: ab, JSON: with(app, "status", "suspended"), Want: 200})
	s.Step("the suspended app's token", replay.Req{Method: "GET", Path: "/api/client/me", Auth: appTok, Want: 401})
	connectionsCreateChallenge(s, "rapp3", map[string]any{"kind": "CONNECT", "clientId": "replay-app", "name": "After"}, 403)
	s.Step("open the challenge of a suspended entry", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{rapp2.code}}/open?protocol=2", Auth: ub, Want: 404})
	s.Step("devices after the suspension", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: ub, Want: 200})
	s.Step("the registry at the end", replay.Req{Method: "GET", Path: "/api/admin/connection-clients", Auth: ab, Want: 200})
	connectionsReleasePairingBudget(s)
}
