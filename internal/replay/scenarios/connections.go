package scenarios

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// The connections platform (docs/contracts/connections.md): pairing, the client routes, the phone's device routes,
// the web cookie. Made-up ISU numbers of this file: 320230-320259.
const (
	isuClientsConnOwner    = 320230
	isuClientsConnStranger = 320231
	isuClientsConnErrors   = 320232
	isuClientsConnWeb      = 320233
	isuClientsConnP2       = 320234
	isuClientsConnRenew    = 320235
	isuClientsConnClosed   = 320236
)

func init() {
	replay.Register(
		replay.Scenario{Name: "connections/pair-agent", Run: connectionsPairAgent},
		replay.Scenario{Name: "connections/pair-errors", Run: connectionsPairErrors},
		replay.Scenario{Name: "connections/web", Run: connectionsWeb},
		replay.Scenario{Name: "connections/protocol-2", Run: connectionsProtocol2},
		replay.Scenario{Name: "connections/renew", Run: connectionsRenew},
		replay.Scenario{Name: "connections/itmo-session", Run: connectionsClientSessionScenario},
	)
}

func connectionsB64(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func connectionsItmoSession(sid string, in time.Duration) map[string]any {
	return map[string]any{"sid": sid, "expiresAt": time.Now().Add(in).UTC().Format(time.RFC3339)}
}

// connectionsAgo is a moment in the past, the same value for both databases: a time moved before the stand's start must be
// the same text on both sides for the database comparison.
func connectionsAgo(d time.Duration) time.Time { return time.Now().Add(-d).UTC().Truncate(time.Second) }

// connectionsClaimPause keeps two claims of one challenge more than a second apart (the claim's own limit).
func connectionsClaimPause() { time.Sleep(1100 * time.Millisecond) }

// connectionsReleasePairingBudget ages the scenario's unclaimed challenges past the 10 minutes in which at most 10 per client
// address may be open: every request of the stand comes from the forwarder's one address, so a scenario that leaves
// challenges unclaimed would starve the pairings of the scenarios after it. Both databases change the same way.
func connectionsReleasePairingBudget(s *replay.S) {
	s.ExecBoth(`UPDATE connection_pair_challenges SET created_at = $1
		WHERE status IN ('PENDING', 'EXPIRED') AND created_at > $1`, connectionsAgo(11*time.Minute))
}

// connectionsCreateChallenge creates a challenge and keeps <name>.challengeId, .code and .claimSecret.
func connectionsCreateChallenge(s *replay.S, name string, body map[string]any, want int) *replay.Result {
	if _, ok := body["keyCommitment"]; !ok {
		body["keyCommitment"] = connectionsB64(32)
	}
	r := s.Step(name+": create", replay.Req{Method: "POST", Path: "/api/pair/challenges", JSON: body, Want: want})
	if want == 200 {
		r.Capture(name+".challengeId", "data.challengeId").Capture(name+".code", "data.code").
			Capture(name+".claimSecret", "data.claimSecret")
	}
	return r
}

func connectionsClaim(s *replay.S, name, step string, want int) *replay.Result {
	return s.Step(name+": "+step, replay.Req{Method: "POST", Path: "/api/pair/challenges/{{" + name + ".challengeId}}/claim",
		JSON: map[string]any{"claimSecret": "{{" + name + ".claimSecret}}"}, Want: want})
}

func connectionsAgentApproval(scopes []string) map[string]any {
	a := map[string]any{"sealedBundle": connectionsB64(64), "itmo": connectionsItmoSession("replay-agent-sid", 30*24*time.Hour)}
	if scopes != nil {
		a["scopes"] = scopes
	}
	return a
}

func connectionsPairAgent(s *replay.S) {
	owner, stranger := s.User(isuClientsConnOwner), s.User(isuClientsConnStranger)
	owner.Enroll()
	stranger.Enroll()
	ob := owner.Bearer()
	const n = "agent"
	connectionsCreateChallenge(s, n, map[string]any{"kind": "CONNECT", "client": "agent", "name": "  Мой агент  ", "version": "1.4.0",
		"platform": "linux", "scopes": []string{"sport", "friends:read"}}, 200)
	connectionsClaim(s, n, "claim before open", 202)
	open := "/api/users/me/pair/{{" + n + ".code}}/open"
	approve := "/api/users/me/pair/{{" + n + ".challengeId}}/approve"
	s.Step("owner opens", replay.Req{Method: "POST", Path: open, Auth: ob, Want: 200})
	s.Step("owner opens in English", replay.Req{Method: "POST", Path: open, Auth: ob, Header: map[string]string{"Accept-Language": "en"}, Want: 200})
	s.Step("owner opens with protocol=2", replay.Req{Method: "POST", Path: open + "?protocol=2", Auth: ob, Want: 200})
	s.Step("owner opens with protocol=x", replay.Req{Method: "POST", Path: open + "?protocol=x", Auth: ob})
	s.Step("stranger opens the owner's code", replay.Req{Method: "POST", Path: open, Auth: stranger.Bearer(), Want: 404})
	s.Step("stranger approves", replay.Req{Method: "POST", Path: approve, Auth: stranger.Bearer(), JSON: connectionsAgentApproval(nil), Want: 404})
	connectionsClaimPause()
	connectionsClaim(s, n, "claim while opened", 202)

	for _, c := range []struct {
		name string
		body map[string]any
	}{
		{"no bundle", map[string]any{"itmo": connectionsItmoSession("replay-agent-sid", time.Hour)}},
		{"no itmo", map[string]any{"sealedBundle": connectionsB64(64)}},
		{"bundle too short", map[string]any{"sealedBundle": connectionsB64(40), "itmo": connectionsItmoSession("replay-agent-sid", time.Hour)}},
		{"bundle not base64url", map[string]any{"sealedBundle": strings.Repeat("+", 80), "itmo": connectionsItmoSession("replay-agent-sid", time.Hour)}},
		{"bundle padded", map[string]any{"sealedBundle": connectionsB64(63) + "=", "itmo": connectionsItmoSession("replay-agent-sid", time.Hour)}},
		{"sid with a space", map[string]any{"sealedBundle": connectionsB64(64), "itmo": connectionsItmoSession("replay agent", time.Hour)}},
		{"sid 65 characters", map[string]any{"sealedBundle": connectionsB64(64), "itmo": connectionsItmoSession(strings.Repeat("s", 65), time.Hour)}},
		{"session ended", map[string]any{"sealedBundle": connectionsB64(64), "itmo": connectionsItmoSession("replay-agent-sid", -time.Hour)}},
		{"session past 91 days", map[string]any{"sealedBundle": connectionsB64(64), "itmo": connectionsItmoSession("replay-agent-sid", 92*24*time.Hour)}},
		{"expiresAt not a date", map[string]any{"sealedBundle": connectionsB64(64), "itmo": map[string]any{"sid": "x", "expiresAt": "tomorrow"}}},
		{"scope not requested", connectionsAgentApproval([]string{"schedule:write"})},
		{"no scope", connectionsAgentApproval([]string{})},
		{"unknown scope", connectionsAgentApproval([]string{"everything"})},
		{"granted on protocol 1", map[string]any{"sealedBundle": connectionsB64(64), "itmo": connectionsItmoSession("replay-agent-sid", time.Hour),
			"granted": []string{"widgets:sport"}}},
	} {
		s.Step("approve: "+c.name, replay.Req{Method: "POST", Path: approve, Auth: ob, JSON: c.body, Want: 400})
	}
	s.Step("approve with one scope", replay.Req{Method: "POST", Path: approve, Auth: ob, JSON: connectionsAgentApproval([]string{"sport"}), Want: 200}).
		Capture(n+".connectionId", "data.connectionId")
	s.Step("approve again", replay.Req{Method: "POST", Path: approve, Auth: ob, JSON: connectionsAgentApproval([]string{"sport"}), Want: 200})
	s.Step("open after the approval", replay.Req{Method: "POST", Path: open, Auth: ob})
	connectionsClaimPause()
	s.Step("claim with a wrong secret", replay.Req{Method: "POST", Path: "/api/pair/challenges/{{" + n + ".challengeId}}/claim",
		JSON: map[string]any{"claimSecret": connectionsB64(32)}, Want: 404})
	connectionsClaimPause()
	connectionsClaim(s, n, "claim", 200).Capture(n+".token", "data.token")
	connectionsClaimPause()
	connectionsClaim(s, n, "claim again", 404)
	s.Step("claim an unknown challenge", replay.Req{Method: "POST", Path: "/api/pair/challenges/6c0c3f4e-0000-4000-8000-000000000001/claim",
		JSON: map[string]any{"claimSecret": connectionsB64(32)}, Want: 404})
	s.Step("claim a malformed id", replay.Req{Method: "POST", Path: "/api/pair/challenges/nope/claim",
		JSON: map[string]any{"claimSecret": connectionsB64(32)}, Op: "POST /api/pair/challenges/{challengeId}/claim"})

	agent := replay.BearerVar(n + ".token")
	s.Step("client me", replay.Req{Method: "GET", Path: "/api/client/me", Auth: agent, Want: 200})
	s.Step("client me in English", replay.Req{Method: "GET", Path: "/api/client/me", Auth: agent, Header: map[string]string{"Accept-Language": "en-US,en;q=0.9"}, Want: 200})
	s.Step("the app's bearer on client me", replay.Req{Method: "GET", Path: "/api/client/me", Auth: ob, Want: 403})
	s.Step("a scope the agent lacks", replay.Req{Method: "GET", Path: "/api/friends", Auth: agent, Want: 403})
	s.Step("a user route", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: agent, Want: 403})
	s.Step("a phone-only route", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: agent, Want: 403})
	s.Step("an app route", replay.Req{Method: "GET", Path: "/api/app/version-info", Auth: agent, Want: 200})
	s.Step("a token of the wrong shape", replay.Req{Method: "GET", Path: "/api/client/me", Auth: replay.RawAuthorization("Bearer iwc_short", "bad iwc"), Want: 401})
	s.Step("an unknown token", replay.Req{Method: "GET", Path: "/api/client/me", Auth: replay.RawAuthorization("Bearer iwc_"+strings.Repeat("A", 43), "unknown iwc"), Want: 401})

	s.Step("status ok", replay.Req{Method: "PUT", Path: "/api/client/status", Auth: agent, JSON: map[string]any{"itmo": "ok", "version": "1.4.1"}, Want: 200})
	s.Step("status without version", replay.Req{Method: "PUT", Path: "/api/client/status", Auth: agent, JSON: map[string]any{"itmo": "closed"}, Want: 200})
	s.Step("status upper case", replay.Req{Method: "PUT", Path: "/api/client/status", Auth: agent, JSON: map[string]any{"itmo": "OK"}})
	s.Step("status unknown", replay.Req{Method: "PUT", Path: "/api/client/status", Auth: agent, JSON: map[string]any{"itmo": "maybe"}, Want: 400})
	s.Step("status without itmo", replay.Req{Method: "PUT", Path: "/api/client/status", Auth: agent, JSON: map[string]any{}, Want: 400})
	s.Step("status with a long version", replay.Req{Method: "PUT", Path: "/api/client/status", Auth: agent, JSON: map[string]any{"itmo": "ok", "version": strings.Repeat("1", 41)}})
	s.Step("status from the app", replay.Req{Method: "PUT", Path: "/api/client/status", Auth: ob, JSON: map[string]any{"itmo": "ok"}, Want: 403})

	s.Step("devices with the agent", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: ob, Want: 200})
	scopes := "/api/users/me/connections/{{" + n + ".connectionId}}/scopes"
	s.Step("widen from the app", replay.Req{Method: "PUT", Path: scopes, Auth: ob, JSON: map[string]any{"scopes": []string{"sport", "friends:read", "schedule:write"}}, Want: 200})
	s.Step("now friends", replay.Req{Method: "GET", Path: "/api/friends", Auth: agent, Want: 200})
	s.Step("narrow from the app", replay.Req{Method: "PUT", Path: scopes, Auth: ob, JSON: map[string]any{"scopes": []string{"friends:read"}}, Want: 200})
	s.Step("scopes outside the client", replay.Req{Method: "PUT", Path: scopes, Auth: ob, JSON: map[string]any{"scopes": []string{"user"}}, Want: 400})
	s.Step("no scopes", replay.Req{Method: "PUT", Path: scopes, Auth: ob, JSON: map[string]any{"scopes": []string{}}, Want: 400})
	s.Step("unknown scope", replay.Req{Method: "PUT", Path: scopes, Auth: ob, JSON: map[string]any{"scopes": []string{"all"}}, Want: 400})
	s.Step("duplicate scopes", replay.Req{Method: "PUT", Path: scopes, Auth: ob, JSON: map[string]any{"scopes": []string{"sport", "sport"}}})
	s.Step("scopes of a stranger's connection", replay.Req{Method: "PUT", Path: scopes, Auth: stranger.Bearer(), JSON: map[string]any{"scopes": []string{"sport"}}, Want: 404})
	s.Step("scopes of an unknown connection", replay.Req{Method: "PUT", Path: "/api/users/me/connections/6c0c3f4e-0000-4000-8000-000000000002/scopes", Auth: ob,
		JSON: map[string]any{"scopes": []string{"sport"}}, Want: 404})
	s.Step("scopes by the agent itself", replay.Req{Method: "PUT", Path: scopes, Auth: agent, JSON: map[string]any{"scopes": []string{"sport"}}, Want: 403})
	s.Step("sport entries without the sport scope", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: agent})
	s.Step("sport cancel without the sport scope", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/lesson/1/cancel", Auth: agent})

	// Events: the poll and its parameters (the event flow itself is connections/events).
	ev := "/api/client/events"
	s.Step("events", replay.Req{Method: "GET", Path: ev, Auth: agent, Want: 200})
	s.Step("events after 5, itmo ok", replay.Req{Method: "GET", Path: ev + "?after=5&itmo=ok", Auth: agent, Want: 200})
	s.Step("events negative after", replay.Req{Method: "GET", Path: ev + "?after=-1", Auth: agent, Want: 400})
	s.Step("events after not a number", replay.Req{Method: "GET", Path: ev + "?after=x", Auth: agent, Want: 400})
	s.Step("events unknown itmo", replay.Req{Method: "GET", Path: ev + "?itmo=OK", Auth: agent, Want: 400})
	s.Step("events negative wait", replay.Req{Method: "GET", Path: ev + "?wait=-3", Auth: agent})
	s.Step("events wait 1", replay.Req{Method: "GET", Path: ev + "?wait=1", Auth: agent, Want: 200})
	s.Step("events from the app", replay.Req{Method: "GET", Path: ev, Auth: ob, Want: 403})

	// Revocation: the token dies at once, the ITMO session stays until the phone reports it ended.
	conn := "/api/users/me/connections/{{" + n + ".connectionId}}"
	s.Step("itmo-ended on a live connection", replay.Req{Method: "POST", Path: conn + "/itmo-ended", Auth: ob, Want: 409})
	s.Step("a stranger revokes", replay.Req{Method: "POST", Path: conn + "/revoke", Auth: stranger.Bearer(), Want: 404})
	s.Step("the agent revokes through the phone route", replay.Req{Method: "POST", Path: conn + "/revoke", Auth: agent, Want: 403})
	s.Step("revoke", replay.Req{Method: "POST", Path: conn + "/revoke", Auth: ob, Want: 200})
	s.Step("revoke again", replay.Req{Method: "POST", Path: conn + "/revoke", Auth: ob})
	s.Step("the revoked token", replay.Req{Method: "GET", Path: "/api/client/me", Auth: agent, Want: 401})
	s.Step("the revoked token signs out", replay.Req{Method: "DELETE", Path: "/api/client/self", Auth: agent, Want: 401})
	s.Step("devices: the revoked one with its session", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: ob, Want: 200})
	s.Step("the agent's own ITMO session calls as the user", replay.Req{Method: "GET", Path: "/api/users/me/data", Want: 403,
		Auth: owner.BearerWith("bearer of the agent's sid", func(c map[string]any) { c["sid"] = "replay-agent-sid" })})
	s.Step("scopes of a revoked connection", replay.Req{Method: "PUT", Path: scopes, Auth: ob, JSON: map[string]any{"scopes": []string{"sport"}}})
	s.Step("itmo-closed on a revoked connection", replay.Req{Method: "POST", Path: conn + "/itmo-closed", Auth: ob, Want: 409})
	s.Step("a stranger reports itmo-ended", replay.Req{Method: "POST", Path: conn + "/itmo-ended", Auth: stranger.Bearer(), Want: 404})
	s.Step("itmo-ended", replay.Req{Method: "POST", Path: conn + "/itmo-ended", Auth: ob, Want: 200})
	s.Step("itmo-ended again", replay.Req{Method: "POST", Path: conn + "/itmo-ended", Auth: ob})
	s.Step("the session is the user's again", replay.Req{Method: "GET", Path: "/api/users/me/data", Want: 200,
		Auth: owner.BearerWith("bearer of the agent's sid", func(c map[string]any) { c["sid"] = "replay-agent-sid" })})
	s.Step("devices: gone", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: ob, Want: 200})
	s.Step("itmo-ended of an unknown connection", replay.Req{Method: "POST", Path: "/api/users/me/connections/6c0c3f4e-0000-4000-8000-000000000003/itmo-ended", Auth: ob, Want: 404})
	s.Step("revoke a malformed id", replay.Req{Method: "POST", Path: "/api/users/me/connections/x/revoke", Auth: ob,
		Op: "POST /api/users/me/connections/{id}/revoke"})

	// An MCP server signs itself out.
	mcp := owner.ConnectMCP("agent-mcp", nil)
	s.Step("mcp me", replay.Req{Method: "GET", Path: "/api/client/me", Auth: mcp, Want: 200})
	s.Step("mcp status", replay.Req{Method: "PUT", Path: "/api/client/status", Auth: mcp, JSON: map[string]any{"itmo": "ok"}, Want: 200})
	s.Step("mcp events", replay.Req{Method: "GET", Path: ev, Auth: mcp, Want: 403})
	s.Step("mcp reviews summary levels", replay.Req{Method: "GET", Path: "/api/teachers/summary-levels?isu=320299", Auth: mcp, Want: 200})
	s.Step("mcp sport limits without sport:queue", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/limits", Auth: mcp, Want: 403})
	s.Step("mcp signs out", replay.Req{Method: "DELETE", Path: "/api/client/self", Auth: mcp, Want: 200})
	s.Step("mcp signs out again", replay.Req{Method: "DELETE", Path: "/api/client/self", Auth: mcp, Want: 401})
	s.Step("devices at the end", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: ob, Want: 200})
}

func connectionsPairErrors(s *replay.S) {
	u := s.User(isuClientsConnErrors)
	u.Enroll()
	ub := u.Bearer()
	create := func(name string, body map[string]any, want int) {
		if _, ok := body["keyCommitment"]; !ok {
			body["keyCommitment"] = connectionsB64(32)
		}
		s.Step("create: "+name, replay.Req{Method: "POST", Path: "/api/pair/challenges", JSON: body, Want: want})
	}
	base := func(extra map[string]any) map[string]any {
		m := map[string]any{"kind": "CONNECT", "client": "agent", "name": "Agent"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	create("no kind", map[string]any{"client": "agent", "name": "A"}, 400)
	create("kind RENEW", base(map[string]any{"kind": "RENEW"}), 400)
	create("kind lower case", base(map[string]any{"kind": "connect"}), 400)
	create("no client nor clientId", map[string]any{"kind": "CONNECT", "name": "A"}, 400)
	create("client and clientId", base(map[string]any{"clientId": "itmo-widgets-agent"}), 400)
	create("unknown client", base(map[string]any{"client": "robot"}), 400)
	create("client app", base(map[string]any{"client": "app"}), 400)
	create("client upper case", base(map[string]any{"client": "AGENT"}), 0)
	create("unknown clientId", map[string]any{"kind": "CONNECT", "clientId": "nobody-client", "name": "A"}, 400)
	create("no name", map[string]any{"kind": "CONNECT", "client": "agent"}, 400)
	create("blank name", base(map[string]any{"name": "   "}), 400)
	create("name 61 characters", base(map[string]any{"name": strings.Repeat("я", 61)}), 400)
	create("name with a control character", base(map[string]any{"name": "Agent\u0007"}), 400)
	create("name with a newline", base(map[string]any{"name": "Agent\nTwo"}), 400)
	create("version 41 characters", base(map[string]any{"version": strings.Repeat("1", 41)}), 400)
	create("platform 17 characters", base(map[string]any{"platform": strings.Repeat("p", 17)}), 400)
	create("commitment 31 bytes", base(map[string]any{"keyCommitment": connectionsB64(31)}), 400)
	create("commitment 33 bytes", base(map[string]any{"keyCommitment": connectionsB64(33)}), 400)
	create("commitment standard base64", base(map[string]any{"keyCommitment": base64.StdEncoding.EncodeToString(make([]byte, 32))}), 0)
	create("no commitment", map[string]any{"kind": "CONNECT", "client": "agent", "name": "A", "keyCommitment": nil}, 400)
	create("scope of another client", base(map[string]any{"scopes": []string{"reviews:read"}}), 400)
	create("unknown scope", base(map[string]any{"scopes": []string{"sport", "nope"}}), 400)
	create("web asks for sport", map[string]any{"kind": "CONNECT", "client": "web", "name": "Web", "scopes": []string{"sport"}}, 400)
	create("scopes and grants", base(map[string]any{"scopes": []string{"sport"}, "grants": []map[string]any{{"id": "widgets:sport"}}}), 400)
	create("grant of another client", base(map[string]any{"grants": []map[string]any{{"id": "widgets:reviews:read"}}}), 400)
	create("grant twice", base(map[string]any{"grants": []map[string]any{{"id": "widgets:sport"}, {"id": "widgets:sport"}}}), 400)
	create("unknown grant", base(map[string]any{"grants": []map[string]any{{"id": "itmo:everything"}}}), 400)
	create("assertion from a public client", base(map[string]any{"clientAssertion": "a.b.c"}), 400)
	s.Step("create: not JSON", replay.Req{Method: "POST", Path: "/api/pair/challenges", Body: `connect`, Want: 400})
	s.Step("create: an array", replay.Req{Method: "POST", Path: "/api/pair/challenges", Body: `[]`, Want: 400})
	s.Step("create: text/plain", replay.Req{Method: "POST", Path: "/api/pair/challenges", Body: `{}`, ContentType: "text/plain"})
	s.Step("create: with the app's bearer, still anonymous", replay.Req{Method: "POST", Path: "/api/pair/challenges", Auth: ub,
		JSON: map[string]any{"kind": "CONNECT", "client": "web", "name": "Web", "keyCommitment": connectionsB64(32)}, Want: 200})

	// Open: unknown codes, wrong shapes; a protocol-1 web challenge opened twice; an expired one.
	open := func(code string) string { return "/api/users/me/pair/" + code + "/open" }
	s.Step("open an unknown code", replay.Req{Method: "POST", Path: open("ZZZZZZZZ"), Auth: ub, Want: 404})
	s.Step("open a short code", replay.Req{Method: "POST", Path: open("AB"), Auth: ub, Op: "POST /api/users/me/pair/{code}/open"})
	s.Step("approve an unknown challenge", replay.Req{Method: "POST", Path: "/api/users/me/pair/6c0c3f4e-0000-4000-8000-000000000004/approve",
		Auth: ub, JSON: map[string]any{}, Want: 404})
	s.Step("approve a malformed id", replay.Req{Method: "POST", Path: "/api/users/me/pair/x/approve", Auth: ub, JSON: map[string]any{},
		Op: "POST /api/users/me/pair/{challengeId}/approve"})
	connectionsCreateChallenge(s, "late", map[string]any{"kind": "CONNECT", "client": "web", "name": "Web"}, 200)
	s.Step("approve before open", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{late.challengeId}}/approve", Auth: ub, JSON: map[string]any{}, Want: 404})
	s.ExecBoth(`UPDATE connection_pair_challenges SET created_at = $1, expires_at = $2 WHERE id = '{{late.challengeId}}'`, connectionsAgo(15*time.Minute), connectionsAgo(time.Second))
	s.Step("open an expired code", replay.Req{Method: "POST", Path: open("{{late.code}}"), Auth: ub, Want: 404})
	connectionsClaim(s, "late", "claim an expired challenge", 404)

	connectionsCreateChallenge(s, "web1", map[string]any{"kind": "CONNECT", "client": "web", "name": "Web"}, 200)
	s.Step("open the web challenge", replay.Req{Method: "POST", Path: open("{{web1.code}}"), Auth: ub, Want: 200})
	approve := "/api/users/me/pair/{{web1.challengeId}}/approve"
	s.Step("approve web with a bundle", replay.Req{Method: "POST", Path: approve, Auth: ub, JSON: map[string]any{"sealedBundle": connectionsB64(64)}, Want: 400})
	s.Step("approve web with a session", replay.Req{Method: "POST", Path: approve, Auth: ub, JSON: map[string]any{"itmo": connectionsItmoSession("x", time.Hour)}, Want: 400})
	s.Step("approve web with scopes", replay.Req{Method: "POST", Path: approve, Auth: ub, JSON: map[string]any{"scopes": []string{"user"}}})
	s.Step("approve web without a body", replay.Req{Method: "POST", Path: approve, Auth: ub})
	// The opened challenge past its 10 minutes: approve and claim end.
	s.ExecBoth(`UPDATE connection_pair_challenges SET created_at = $1, expires_at = $2 WHERE id = '{{web1.challengeId}}'`, connectionsAgo(15*time.Minute), connectionsAgo(time.Second))
	s.Step("approve past expiry", replay.Req{Method: "POST", Path: approve, Auth: ub, JSON: map[string]any{}})

	// An approval may be claimed a minute past expiresAt, not later.
	connectionsCreateChallenge(s, "grace", map[string]any{"kind": "CONNECT", "client": "web", "name": "Web"}, 200)
	s.Step("open grace", replay.Req{Method: "POST", Path: open("{{grace.code}}"), Auth: ub, Want: 200})
	s.Step("approve grace", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{grace.challengeId}}/approve", Auth: ub, JSON: map[string]any{}, Want: 200})
	s.ExecBoth(`UPDATE connection_pair_challenges SET created_at = $1, expires_at = $2 WHERE id = '{{grace.challengeId}}'`, connectionsAgo(15*time.Minute), connectionsAgo(30*time.Second))
	connectionsClaim(s, "grace", "claim within the minute of grace", 200)
	connectionsCreateChallenge(s, "late2", map[string]any{"kind": "CONNECT", "client": "web", "name": "Web"}, 200)
	s.Step("open late2", replay.Req{Method: "POST", Path: open("{{late2.code}}"), Auth: ub, Want: 200})
	s.Step("approve late2", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{late2.challengeId}}/approve", Auth: ub, JSON: map[string]any{}, Want: 200})
	s.ExecBoth(`UPDATE connection_pair_challenges SET created_at = $1, expires_at = $2 WHERE id = '{{late2.challengeId}}'`, connectionsAgo(15*time.Minute), connectionsAgo(2*time.Minute))
	connectionsClaim(s, "late2", "claim past the grace", 404)

	// A not enrolled user cannot open; an expired bearer is 401.
	s.Step("open by a user not enrolled", replay.Req{Method: "POST", Path: open("ZZZZZZZZ"), Auth: s.User(isuClientsConnErrors + 20).Bearer(), Want: 403})
	s.Step("open with an expired bearer", replay.Req{Method: "POST", Path: open("ZZZZZZZZ"), Auth: u.ExpiredBearer(), Want: 401})
	s.Step("open anonymously", replay.Req{Method: "POST", Path: open("ZZZZZZZZ"), Auth: replay.Anonymous, Want: 401})
	connectionsReleasePairingBudget(s)
}

func connectionsWeb(s *replay.S) {
	u := s.User(isuClientsConnWeb)
	u.Enroll()
	web := u.ConnectWeb("cw")
	write := web.WithHeader("X-Web-Request", "1")
	s.Step("web me", replay.Req{Method: "GET", Path: "/api/client/me", Auth: web, Want: 200})
	s.Step("web HEAD me", replay.Req{Method: "HEAD", Path: "/api/client/me", Auth: web})
	s.Step("X-Web-Request 0", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: web.WithHeader("X-Web-Request", "0"),
		JSON: map[string]any{"scheduleVisibility": "FRIENDS", "sportVisibility": "FRIENDS", "friendsVisibility": "FRIENDS"}, Want: 403})
	s.Step("web status", replay.Req{Method: "PUT", Path: "/api/client/status", Auth: write, JSON: map[string]any{"itmo": "ok"}, Want: 403})
	s.Step("web events", replay.Req{Method: "GET", Path: "/api/client/events", Auth: web, Want: 403})
	s.Step("web id-token", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: write, JSON: map[string]any{"idToken": u.IDToken(nil)}, Want: 403})
	s.Step("web pair open", replay.Req{Method: "POST", Path: "/api/users/me/pair/ZZZZZZZZ/open", Auth: write, Want: 403})
	s.Step("web itmo-ended", replay.Req{Method: "POST", Path: "/api/users/me/connections/{{cw.connectionId}}/itmo-ended", Auth: write, Want: 403})
	s.Step("web sport report", replay.Req{Method: "POST", Path: "/api/sport/attempts/report", Auth: write, JSON: map[string]any{}, Want: 403})
	s.Step("web widens its own scope", replay.Req{Method: "PUT", Path: "/api/users/me/connections/{{cw.connectionId}}/scopes", Auth: write,
		JSON: map[string]any{"scopes": []string{"user"}}})
	s.Step("a moderation route", replay.Req{Method: "GET", Path: "/api/moderation/cases", Auth: web, Want: 403})
	s.Step("an unknown cookie", replay.Req{Method: "GET", Path: "/api/client/me", Auth: replay.Auth{Cookie: "iw_client=iwc_" + strings.Repeat("B", 43), Label: "unknown cookie"}, Want: 401})
	s.Step("a malformed cookie", replay.Req{Method: "GET", Path: "/api/client/me", Auth: replay.Auth{Cookie: "iw_client=hello", Label: "malformed cookie"}, Want: 401})
	s.Step("the cookie and a broken bearer", replay.Req{Method: "GET", Path: "/api/client/me",
		Auth: replay.Auth{Cookie: "iw_client={{cw.cookie}}", Authorization: "Bearer nope", Label: "cookie and broken bearer"}})
	s.Step("the cookie on an app route", replay.Req{Method: "GET", Path: "/api/app/version", Auth: web, Want: 200})
	s.Step("the cookie on the pairing route", replay.Req{Method: "POST", Path: "/api/pair/challenges", Auth: web,
		JSON: map[string]any{"kind": "CONNECT", "client": "web", "name": "Web", "keyCommitment": connectionsB64(32)}, Want: 200})

	// Admin routes take a web connection only within 7 days of its approval: an old approval is 401 reauth_required
	// before the role check.
	s.Step("admin dashboard, fresh approval", replay.Req{Method: "GET", Path: "/api/admin/dashboard", Auth: web, Want: 403})
	s.ExecBoth(`UPDATE connections SET approved_at = $1 WHERE id = '{{cw.connectionId}}'`, connectionsAgo(8*24*time.Hour))
	s.Step("admin dashboard, approval 8 days old", replay.Req{Method: "GET", Path: "/api/admin/dashboard", Auth: web, Want: 401})
	s.Step("moderation, approval 8 days old", replay.Req{Method: "GET", Path: "/api/moderation/cases", Auth: web, Want: 401})
	s.Step("a user route, approval 8 days old", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: web, Want: 200})
	s.Step("delete the account from an old approval", replay.Req{Method: "DELETE", Path: "/api/users/me", Auth: write, Want: 403})

	// A renewal moves the approval.
	s.Step("renew", replay.Req{Method: "POST", Path: "/api/client/pair/renew", Auth: write, JSON: map[string]any{"keyCommitment": connectionsB64(32)}, Want: 200}).
		Capture("cwr.challengeId", "data.challengeId").Capture("cwr.code", "data.code").Capture("cwr.claimSecret", "data.claimSecret")
	s.Step("renew without X-Web-Request", replay.Req{Method: "POST", Path: "/api/client/pair/renew", Auth: web, JSON: map[string]any{"keyCommitment": connectionsB64(32)}, Want: 403})
	s.Step("renew with grants", replay.Req{Method: "POST", Path: "/api/client/pair/renew", Auth: write,
		JSON: map[string]any{"keyCommitment": connectionsB64(32), "grants": []map[string]any{{"id": "itmo:sso"}}}, Want: 400})
	s.Step("open the renewal", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{cwr.code}}/open", Auth: u.Bearer(), Want: 200})
	s.Step("approve the renewal", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{cwr.challengeId}}/approve", Auth: u.Bearer(), JSON: map[string]any{}, Want: 200})
	connectionsClaim(s, "cwr", "claim the renewal", 200)
	s.Step("admin dashboard after the renewal", replay.Req{Method: "GET", Path: "/api/admin/dashboard", Auth: web, Want: 403})

	// 30 days without a request end a web connection.
	s.ExecBoth(`UPDATE connections SET last_used_at = $1 WHERE id = '{{cw.connectionId}}'`, connectionsAgo(31*24*time.Hour))
	s.Step("the cookie after 31 idle days", replay.Req{Method: "GET", Path: "/api/client/me", Auth: web, Want: 401})
	s.Step("devices after the idle end", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: u.Bearer(), Want: 200})
	s.Step("sign out of an ended connection", replay.Req{Method: "DELETE", Path: "/api/client/self", Auth: write, Want: 401})

	// A second web connection, revoked from the app.
	web2 := u.ConnectWeb("cw2")
	s.Step("web2 sees the devices", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: web2, Want: 200})
	s.Step("web2 revokes itself through the device route", replay.Req{Method: "POST", Path: "/api/users/me/connections/{{cw2.connectionId}}/revoke",
		Auth: web2.WithHeader("X-Web-Request", "1"), Want: 200})
	s.Step("web2 after the revoke", replay.Req{Method: "GET", Path: "/api/client/me", Auth: web2, Want: 401})
	connectionsReleasePairingBudget(s)
}

func connectionsProtocol2(s *replay.S) {
	u := s.User(isuClientsConnP2)
	u.Enroll()
	ub := u.Bearer()
	const n = "p2"
	connectionsCreateChallenge(s, n, map[string]any{"kind": "CONNECT", "clientId": "itmo-mcp", "name": "ITMO MCP", "version": "0.9.0",
		"platform": "macos", "grants": []map[string]any{{"id": "widgets:reviews:read"}, {"id": "itmo:sso", "required": true},
			{"id": "widgets:sport:queue"}}}, 200)
	open := "/api/users/me/pair/{{" + n + ".code}}/open"
	approve := "/api/users/me/pair/{{" + n + ".challengeId}}/approve"
	s.Step("a released app opens it", replay.Req{Method: "POST", Path: open, Auth: ub, Want: 409})
	s.Step("protocol=1", replay.Req{Method: "POST", Path: open + "?protocol=1", Auth: ub, Want: 409})
	s.Step("protocol=2", replay.Req{Method: "POST", Path: open + "?protocol=2", Auth: ub, Want: 200})
	s.Step("protocol=2 in English", replay.Req{Method: "POST", Path: open + "?protocol=2", Auth: ub, Header: map[string]string{"Accept-Language": "en"}, Want: 200})
	s.Step("protocol=3", replay.Req{Method: "POST", Path: open + "?protocol=3", Auth: ub})
	sealed := func(granted []string) map[string]any {
		return map[string]any{"granted": granted, "sealedBundle": connectionsB64(96), "itmo": connectionsItmoSession("replay-p2-sid", 20*24*time.Hour)}
	}
	s.Step("approve without granted", replay.Req{Method: "POST", Path: approve, Auth: ub, JSON: map[string]any{"sealedBundle": connectionsB64(96),
		"itmo": connectionsItmoSession("replay-p2-sid", time.Hour)}, Want: 400})
	s.Step("approve with scopes", replay.Req{Method: "POST", Path: approve, Auth: ub, JSON: map[string]any{"granted": []string{"widgets:reviews:read"},
		"scopes": []string{"reviews:read"}}, Want: 400})
	s.Step("approve without a required grant", replay.Req{Method: "POST", Path: approve, Auth: ub, JSON: map[string]any{"granted": []string{"widgets:reviews:read"}}, Want: 400})
	s.Step("approve a grant not requested", replay.Req{Method: "POST", Path: approve, Auth: ub, JSON: sealed([]string{"itmo:sso", "widgets:links:read"}), Want: 400})
	s.Step("approve an ITMO grant without a bundle", replay.Req{Method: "POST", Path: approve, Auth: ub,
		JSON: map[string]any{"granted": []string{"itmo:sso", "widgets:reviews:read"}}, Want: 400})
	s.Step("approve ITMO alone", replay.Req{Method: "POST", Path: approve, Auth: ub, JSON: sealed([]string{"itmo:sso"}), Want: 400})
	s.Step("approve", replay.Req{Method: "POST", Path: approve, Auth: ub, JSON: sealed([]string{"itmo:sso", "widgets:reviews:read"}), Want: 200}).
		Capture(n+".connectionId", "data.connectionId")
	connectionsClaimPause()
	connectionsClaim(s, n, "claim", 200).Capture(n+".token", "data.token")
	mcp := replay.BearerVar(n + ".token")
	s.Step("mcp me", replay.Req{Method: "GET", Path: "/api/client/me", Auth: mcp, Want: 200})
	s.Step("pairing key set", replay.Req{Method: "GET", Path: "/api/pair/jwks", Auth: mcp, Want: 200})
	s.Step("devices with the protocol-2 connection", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: ub, Want: 200})
	s.Step("itmo-closed", replay.Req{Method: "POST", Path: "/api/users/me/connections/{{" + n + ".connectionId}}/itmo-closed", Auth: ub, Want: 200})
	s.Step("itmo-closed again", replay.Req{Method: "POST", Path: "/api/users/me/connections/{{" + n + ".connectionId}}/itmo-closed", Auth: ub, Want: 200})
	s.Step("devices after itmo-closed", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: ub, Want: 200})

	s.Step("the token after itmo-closed", replay.Req{Method: "GET", Path: "/api/client/me", Auth: mcp, Want: 200})
	connectionsReleasePairingBudget(s)
}

func connectionsRenew(s *replay.S) {
	u, other := s.User(isuClientsConnRenew), s.User(isuClientsConnStranger)
	u.Enroll()
	other.Enroll()
	agent := u.ConnectAgent("rn", []string{"sport", "friends:read"})
	s.Step("renew without a body", replay.Req{Method: "POST", Path: "/api/client/pair/renew", Auth: agent, JSON: map[string]any{}, Want: 400})
	s.Step("renew with a bad commitment", replay.Req{Method: "POST", Path: "/api/client/pair/renew", Auth: agent, JSON: map[string]any{"keyCommitment": "abc"}, Want: 400})
	s.Step("renew", replay.Req{Method: "POST", Path: "/api/client/pair/renew", Auth: agent, JSON: map[string]any{"keyCommitment": connectionsB64(32)}, Want: 200}).
		Capture("rnr.challengeId", "data.challengeId").Capture("rnr.code", "data.code").Capture("rnr.claimSecret", "data.claimSecret")
	s.Step("the app renews", replay.Req{Method: "POST", Path: "/api/client/pair/renew", Auth: u.Bearer(), JSON: map[string]any{"keyCommitment": connectionsB64(32)}, Want: 403})
	connectionsClaim(s, "rnr", "claim the renewal before open", 202)
	s.Step("another user opens the renewal", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{rnr.code}}/open", Auth: other.Bearer(), Want: 404})
	s.Step("open the renewal", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{rnr.code}}/open", Auth: u.Bearer(), Want: 200})
	s.Step("open the renewal with protocol 2", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{rnr.code}}/open?protocol=2", Auth: u.Bearer(), Want: 200})
	s.Step("approve the renewal with scopes", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{rnr.challengeId}}/approve", Auth: u.Bearer(),
		JSON: map[string]any{"scopes": []string{"sport"}, "sealedBundle": connectionsB64(64), "itmo": connectionsItmoSession("replay-rn-sid-2", 10*24*time.Hour)}, Want: 400})
	s.Step("approve the renewal", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{rnr.challengeId}}/approve", Auth: u.Bearer(),
		JSON: map[string]any{"sealedBundle": connectionsB64(64), "itmo": connectionsItmoSession("replay-rn-sid-2", 10*24*time.Hour)}, Want: 200})
	connectionsClaimPause()
	connectionsClaim(s, "rnr", "claim the renewal", 200)
	s.Step("the token still works", replay.Req{Method: "GET", Path: "/api/client/me", Auth: agent, Want: 200})
	s.Step("devices after the renewal", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: u.Bearer(), Want: 200})

	// A pending renewal ends with the revocation.
	s.Step("renew once more", replay.Req{Method: "POST", Path: "/api/client/pair/renew", Auth: agent, JSON: map[string]any{"keyCommitment": connectionsB64(32)}, Want: 200}).
		Capture("rn2.challengeId", "data.challengeId").Capture("rn2.code", "data.code").Capture("rn2.claimSecret", "data.claimSecret")
	s.Step("open it", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{rn2.code}}/open", Auth: u.Bearer(), Want: 200})
	s.Step("revoke the agent", replay.Req{Method: "POST", Path: "/api/users/me/connections/{{rn.connectionId}}/revoke", Auth: u.Bearer(), Want: 200})
	s.Step("approve the renewal of a revoked connection", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{rn2.challengeId}}/approve", Auth: u.Bearer(),
		JSON: map[string]any{"sealedBundle": connectionsB64(64), "itmo": connectionsItmoSession("replay-rn-sid-3", 10*24*time.Hour)}})
	connectionsClaim(s, "rn2", "claim the renewal of a revoked connection", 404)
	connectionsReleasePairingBudget(s)
}

func connectionsClientSessionScenario(s *replay.S) {
	u := s.User(isuClientsConnClosed)
	u.Enroll()
	agent := u.ConnectAgent("cs", nil)
	sid := "replay-agent-cs"
	asAgentSession := u.BearerWith("bearer of the agent's sid", func(c map[string]any) { c["sid"] = sid })
	s.Step("the agent's ITMO token is refused", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: asAgentSession, Want: 403})
	s.Step("but app routes stay anonymous", replay.Req{Method: "GET", Path: "/api/app/version", Auth: asAgentSession, Want: 200})
	s.Step("and the key set", replay.Req{Method: "GET", Path: "/api/pair/jwks", Auth: asAgentSession})
	s.Step("itmo-closed by the agent", replay.Req{Method: "POST", Path: "/api/users/me/connections/{{cs.connectionId}}/itmo-closed", Auth: agent, Want: 403})
	s.Step("itmo-closed from the app", replay.Req{Method: "POST", Path: "/api/users/me/connections/{{cs.connectionId}}/itmo-closed", Auth: u.Bearer(), Want: 200})
	s.Step("the sid is forgotten", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: asAgentSession, Want: 200})
	s.Step("client me after itmo-closed", replay.Req{Method: "GET", Path: "/api/client/me", Auth: agent, Want: 200})
	s.Step("events after itmo-closed", replay.Req{Method: "GET", Path: "/api/client/events?itmo=closed", Auth: agent, Want: 200})
	s.Step("devices after itmo-closed", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: u.Bearer(), Want: 200})
	// The session's end passed: Backend forgets the sid.
	agent2 := u.ConnectAgent("cs2", nil)
	_ = agent2
	s.ExecBoth(`UPDATE connections SET itmo_expires_at = $1 WHERE id = '{{cs2.connectionId}}'`, connectionsAgo(time.Minute))
	s.Step("a session past its end is the user's", replay.Req{Method: "GET", Path: "/api/users/me/data", Want: 200,
		Auth: u.BearerWith("bearer of cs2's sid", func(c map[string]any) { c["sid"] = "replay-agent-cs2" })})
	s.Step("devices with an ended session", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: u.Bearer(), Want: 200})
}
