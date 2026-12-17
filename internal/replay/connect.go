package replay

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"time"
)

func randomB64(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// pair runs a CONNECT pairing as the phone of owner approves it: create (anonymous), open and approve (owner's
// bearer), claim (anonymous). Every request is a compared step. The per-side challenge id, code and claim secret
// are kept as <name>.challengeId, <name>.code and <name>.claimSecret. It returns the claim's result.
func (a *Actor) pair(name string, create map[string]any, approve map[string]any) *Result {
	s := a.s
	// The same key commitment goes to both sides; the backends only store and return it.
	create["keyCommitment"] = randomB64(32)
	s.Step(name+": create challenge", Req{Method: "POST", Path: "/api/pair/challenges", JSON: create, Want: 200}).
		Capture(name+".challengeId", "data.challengeId").
		Capture(name+".code", "data.code").
		Capture(name+".claimSecret", "data.claimSecret")
	s.Step(name+": claim before open", Req{Method: "POST", Path: "/api/pair/challenges/{{" + name + ".challengeId}}/claim",
		JSON: map[string]any{"claimSecret": "{{" + name + ".claimSecret}}"}, Want: 202})
	s.Step(name+": phone opens", Req{Method: "POST", Path: "/api/users/me/pair/{{" + name + ".code}}/open",
		Auth: a.Bearer(), Want: 200})
	s.Step(name+": phone approves", Req{Method: "POST", Path: "/api/users/me/pair/{{" + name + ".challengeId}}/approve",
		Auth: a.Bearer(), JSON: approve, Want: 200}).
		Capture(name+".connectionId", "data.connectionId")
	// The claim is limited to one call a second per challenge.
	time.Sleep(1100 * time.Millisecond)
	return s.Step(name+": claim", Req{Method: "POST", Path: "/api/pair/challenges/{{" + name + ".challengeId}}/claim",
		JSON: map[string]any{"claimSecret": "{{" + name + ".claimSecret}}"}, Want: 200})
}

// ConnectWeb pairs the web version for the actor and returns the iw_client cookie credential (variable
// <name>.cookie). Writes with it need X-Web-Request: 1: use Auth.WithHeader.
func (a *Actor) ConnectWeb(name string) Auth {
	a.pair(name, map[string]any{"kind": "CONNECT", "client": "web", "name": "Replay web"}, map[string]any{}).
		CaptureCookie(name+".cookie", "iw_client")
	return CookieVar(name + ".cookie")
}

// ConnectAgent pairs an agent with the given scopes (nil: the default) and returns its connection token as a
// bearer (variable <name>.token).
func (a *Actor) ConnectAgent(name string, scopes []string) Auth {
	return a.connectClient(name, "agent", scopes)
}

// ConnectMCP pairs an MCP server like ConnectAgent.
func (a *Actor) ConnectMCP(name string, scopes []string) Auth {
	return a.connectClient(name, "mcp", scopes)
}

func (a *Actor) connectClient(name, kind string, scopes []string) Auth {
	create := map[string]any{"kind": "CONNECT", "client": kind, "name": "Replay " + kind, "version": "1.0.0",
		"platform": "linux"}
	if scopes != nil {
		create["scopes"] = scopes
	}
	approve := map[string]any{
		// Relayed unread: any 48 bytes or more.
		"sealedBundle": randomB64(64),
		"itmo": map[string]any{"sid": fmt.Sprintf("replay-%s-%s", kind, name),
			"expiresAt": time.Now().Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)},
	}
	a.pair(name, create, approve).Capture(name+".token", "data.token")
	return BearerVar(name + ".token")
}
