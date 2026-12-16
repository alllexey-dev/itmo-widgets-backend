package scenarios

import (
	"fmt"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Made-up ISU numbers of this file: 320630-320659; the coach 320659 is no user. Sport catalog ids 920630-920632.
const (
	isuAdminAAdmin = 320630 + iota
	isuAdminASecondAdmin
	isuAdminAModerator
	isuAdminAOtherModerator
	isuAdminAAuthor
	isuAdminAReviewer1
	isuAdminAReviewer2
	isuAdminAReviewer3
	isuAdminAPlain
	isuAdminACoach  = 320659
	adminASportBase = 920630
	adminASubject   = 920640
)

func init() {
	replay.Register(
		replay.Scenario{Name: "admin/users-and-roles", Run: adminUsersAndRoles},
		replay.Scenario{Name: "admin/system", Run: adminSystem},
		replay.Scenario{Name: "admin/moderation", Run: adminModeration},
		replay.Scenario{Name: "admin/reviews", Run: adminReviews},
	)
}

func adminUsersAndRoles(s *replay.S) {
	admin, second := s.User(isuAdminAAdmin), s.User(isuAdminASecondAdmin)
	plain := s.User(isuAdminAPlain)
	for _, u := range []*replay.Actor{admin, second, plain} {
		u.Enroll()
	}
	admin.GrantRole("ADMIN")
	second.GrantRole("ADMIN")
	a := admin.Bearer()
	role := func(isu int, name string) string { return fmt.Sprintf("/api/admin/users/%d/roles/%s", isu, name) }

	s.Step("grant moderator", replay.Req{Method: "PUT", Path: role(isuAdminAPlain, "MODERATOR"), Auth: a, Want: 200})
	s.Step("grant moderator again", replay.Req{Method: "PUT", Path: role(isuAdminAPlain, "MODERATOR"), Auth: a, Want: 200})
	s.Step("the new moderator reads the queue", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases", Auth: plain.Bearer(), Want: 200})
	s.Step("the new moderator reads users", replay.Req{Method: "GET", Path: "/api/admin/users", Auth: plain.Bearer(), Want: 403})
	s.Step("card with the role", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/admin/users/%d", isuAdminAPlain), Auth: a, Want: 200})
	s.Step("moderators", replay.Req{Method: "GET", Path: "/api/admin/users?role=MODERATOR&query=3206", Auth: a, Want: 200})
	s.Step("revoke moderator", replay.Req{Method: "DELETE", Path: role(isuAdminAPlain, "MODERATOR"), Auth: a, Want: 200})
	s.Step("revoke moderator again", replay.Req{Method: "DELETE", Path: role(isuAdminAPlain, "MODERATOR"), Auth: a, Want: 200})
	s.Step("the former moderator reads the queue", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases", Auth: plain.Bearer(), Want: 403})
	s.Step("grant ADMIN", replay.Req{Method: "PUT", Path: role(isuAdminAPlain, "ADMIN"), Auth: a, Want: 400})
	s.Step("revoke ADMIN of the second admin", replay.Req{Method: "DELETE", Path: role(isuAdminASecondAdmin, "ADMIN"), Auth: a, Want: 400})
	s.Step("grant an unknown role", replay.Req{Method: "PUT", Path: role(isuAdminAPlain, "OWNER"), Auth: a, Want: 400})
	s.Step("grant a lower-case role", replay.Req{Method: "PUT", Path: role(isuAdminAPlain, "moderator"), Auth: a, Want: 400})
	s.Step("grant to nobody", replay.Req{Method: "PUT", Path: role(999996, "MODERATOR"), Auth: a, Want: 404})
	s.Step("revoke of nobody", replay.Req{Method: "DELETE", Path: role(999996, "MODERATOR"), Auth: a, Want: 404})
	s.Step("grant to a word", replay.Req{Method: "PUT", Path: "/api/admin/users/abc/roles/MODERATOR", Auth: a, Want: 400})
	s.Step("an admin makes themselves a moderator", replay.Req{Method: "PUT", Path: role(isuAdminAAdmin, "MODERATOR"), Auth: a})
	s.Step("an admin drops their moderator role", replay.Req{Method: "DELETE", Path: role(isuAdminAAdmin, "MODERATOR"), Auth: a})
	s.Step("an admin drops their admin role", replay.Req{Method: "DELETE", Path: role(isuAdminAAdmin, "ADMIN"), Auth: a, Want: 400})
	s.Step("the second admin grants", replay.Req{Method: "PUT", Path: role(isuAdminAPlain, "MODERATOR"), Auth: second.Bearer(), Want: 200})
	s.Step("a moderator grants", replay.Req{Method: "PUT", Path: role(isuAdminAAdmin, "MODERATOR"), Auth: plain.Bearer(), Want: 403})
	s.Step("a moderator revokes themselves", replay.Req{Method: "DELETE", Path: role(isuAdminAPlain, "MODERATOR"), Auth: plain.Bearer(), Want: 403})

	agent := func(isu int) string { return fmt.Sprintf("/api/admin/users/%d/agent-access", isu) }
	s.Step("agent access on", replay.Req{Method: "PUT", Path: agent(isuAdminAPlain), Auth: a, JSON: map[string]any{"enabled": true}, Want: 200})
	s.Step("agent access on again", replay.Req{Method: "PUT", Path: agent(isuAdminAPlain), Auth: a, JSON: map[string]any{"enabled": true}, Want: 200})
	s.Step("card with agent access", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/admin/users/%d", isuAdminAPlain), Auth: a, Want: 200})
	s.Step("agent access off", replay.Req{Method: "PUT", Path: agent(isuAdminAPlain), Auth: a, JSON: map[string]any{"enabled": false}, Want: 200})
	s.Step("agent access of oneself", replay.Req{Method: "PUT", Path: agent(isuAdminAAdmin), Auth: a, JSON: map[string]any{"enabled": true}})
	s.Step("agent access of nobody", replay.Req{Method: "PUT", Path: agent(999996), Auth: a, JSON: map[string]any{"enabled": true}, Want: 404})
	s.Step("agent access without a body field", replay.Req{Method: "PUT", Path: agent(isuAdminAPlain), Auth: a, JSON: map[string]any{}})
	s.Step("agent access as a string", replay.Req{Method: "PUT", Path: agent(isuAdminAPlain), Auth: a, Body: `{"enabled":"true"}`})
	s.Step("agent access as null", replay.Req{Method: "PUT", Path: agent(isuAdminAPlain), Auth: a, Body: `{"enabled":null}`})
	s.Step("agent access as a number", replay.Req{Method: "PUT", Path: agent(isuAdminAPlain), Auth: a, Body: `{"enabled":1}`})
	s.Step("agent access without a body", replay.Req{Method: "PUT", Path: agent(isuAdminAPlain), Auth: a, NoContentType: true})
	s.Step("agent access, broken JSON", replay.Req{Method: "PUT", Path: agent(isuAdminAPlain), Auth: a, Body: `{"enabled":`})

	s.Step("audit of the user", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/admin/audit?target=user:%d", isuAdminAPlain), Auth: a, Want: 200})
	s.Step("audit by the second admin", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/admin/audit?actorIsu=%d", isuAdminASecondAdmin), Auth: a, Want: 200})
	s.Step("audit of role grants", replay.Req{Method: "GET", Path: "/api/admin/audit?action=ROLE_GRANTED&targetType=user", Auth: a, Want: 200})
	s.Step("audit of agent access", replay.Req{Method: "GET", Path: "/api/admin/audit?action=AGENT_ACCESS_REVOKED", Auth: a, Want: 200})
	s.Step("audit, page 2 of 2", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/admin/audit?target=user:%d&page=1&size=2", isuAdminAPlain), Auth: a, Want: 200})
	s.Step("audit, today", replay.Req{Method: "GET", Path: "/api/admin/audit?from=" + adminToday() + "&to=" + adminToday(), Auth: a, Want: 200})
	s.Step("audit, from today", replay.Req{Method: "GET", Path: "/api/admin/audit?from=" + adminToday(), Auth: a, Want: 200})
	s.Step("audit, to yesterday", replay.Req{Method: "GET", Path: "/api/admin/audit?to=" + adminDaysAgo(1), Auth: a, Want: 200})
	s.Step("audit, unknown action", replay.Req{Method: "GET", Path: "/api/admin/audit?action=ROLE_STOLEN", Auth: a, Want: 400})
	s.Step("audit, unknown target type", replay.Req{Method: "GET", Path: "/api/admin/audit?targetType=planet", Auth: a, Want: 200})
	s.Step("audit, from after to", replay.Req{Method: "GET", Path: "/api/admin/audit?from=" + adminToday() + "&to=" + adminDaysAgo(2), Auth: a, Want: 400})
	s.Step("audit, unreadable date", replay.Req{Method: "GET", Path: "/api/admin/audit?from=17.12.2026", Auth: a, Want: 400})
	s.Step("audit, a 5-digit year", replay.Req{Method: "GET", Path: "/api/admin/audit?from=%2B10000-01-01", Auth: a})
	s.Step("audit, a 5-digit year in to", replay.Req{Method: "GET", Path: "/api/admin/audit?to=%2B10000-01-01", Auth: a})
	s.Step("audit, a 5-digit year without a sign", replay.Req{Method: "GET", Path: "/api/admin/audit?to=10000-01-01", Auth: a})
	s.Step("audit, actorIsu a word", replay.Req{Method: "GET", Path: "/api/admin/audit?actorIsu=me", Auth: a, Want: 400})
	s.Step("audit, size 100", replay.Req{Method: "GET", Path: "/api/admin/audit?size=100", Auth: a, Want: 200})
	s.Step("audit, size 101", replay.Req{Method: "GET", Path: "/api/admin/audit?size=101", Auth: a, Want: 400})
	s.Step("audit as a moderator", replay.Req{Method: "GET", Path: "/api/admin/audit", Auth: plain.Bearer(), Want: 403})
	s.Step("friends graph as a moderator", replay.Req{Method: "GET", Path: "/api/admin/friends/graph", Auth: plain.Bearer(), Want: 403})
}

func adminSystem(s *replay.S) {
	admin := s.User(isuAdminAAdmin)
	admin.Enroll()
	admin.GrantRole("ADMIN")
	a := admin.Bearer()
	web := admin.ConnectWeb("admsysweb")
	w := web.WithHeader("X-Web-Request", "1")

	// Sport settings: changed, then back to the default value.
	s.Step("sport settings", replay.Req{Method: "GET", Path: "/api/admin/system/sport/settings", Auth: a, Want: 200})
	s.Step("sport limit 15", replay.Req{Method: "PUT", Path: "/api/admin/system/sport/settings", Auth: a, JSON: map[string]any{"autoSignLimit": 15}, Want: 200})
	s.Step("sport limit 15 again", replay.Req{Method: "PUT", Path: "/api/admin/system/sport/settings", Auth: a, JSON: map[string]any{"autoSignLimit": 15}, Want: 200})
	s.Step("sport limits of a user", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/limits", Auth: a, Want: 200})
	for _, b := range []struct{ name, body string }{
		{"sport limit 101", `{"autoSignLimit":101}`},
		{"sport limit -1", `{"autoSignLimit":-1}`},
		{"sport limit 0", `{"autoSignLimit":0}`},
		{"sport limit 100", `{"autoSignLimit":100}`},
		{"sport limit a fraction", `{"autoSignLimit":1.5}`},
		{"sport limit a string", `{"autoSignLimit":"5"}`},
		{"sport limit null", `{"autoSignLimit":null}`},
		{"sport limit missing", `{}`},
		{"sport limit beyond int", `{"autoSignLimit":3000000000}`},
	} {
		s.Step(b.name, replay.Req{Method: "PUT", Path: "/api/admin/system/sport/settings", Auth: a, Body: b.body})
	}
	s.Step("sport limit back to 10", replay.Req{Method: "PUT", Path: "/api/admin/system/sport/settings", Auth: w, JSON: map[string]any{"autoSignLimit": 10}, Want: 200})
	s.Step("sport settings with the cookie", replay.Req{Method: "GET", Path: "/api/admin/system/sport/settings", Auth: web, Want: 200})
	s.Step("sport settings by cookie without X-Web-Request", replay.Req{Method: "PUT", Path: "/api/admin/system/sport/settings", Auth: web,
		JSON: map[string]any{"autoSignLimit": 10}, Want: 403})

	// App versions of both platforms, then back to the values every other scenario expects.
	av := "/api/admin/system/app-version"
	s.Step("android version", replay.Req{Method: "PUT", Path: av, Auth: a, Want: 200,
		JSON: map[string]any{"latest": "2.3.9", "minimum": "2.1", "note": "Новая версия"}})
	s.Step("android version again", replay.Req{Method: "PUT", Path: av + "?platform=ANDROID", Auth: a, Want: 200,
		JSON: map[string]any{"latest": "2.3.9", "minimum": "2.1", "note": "Новая версия"}})
	s.Step("version info", replay.Req{Method: "GET", Path: "/api/app/version-info", Auth: replay.Anonymous, Want: 200})
	s.Step("ios version", replay.Req{Method: "PUT", Path: av + "?platform=IOS", Auth: a, Want: 200,
		JSON: map[string]any{"latest": "1.2.0-beta", "minimum": "1.0"}})
	s.Step("ios version read", replay.Req{Method: "GET", Path: av + "?platform=IOS", Auth: a, Want: 200})
	for _, b := range []struct{ name, body string }{
		{"version, minimum above latest", `{"latest":"2.1","minimum":"2.2","note":""}`},
		{"version, not a version", `{"latest":"latest","minimum":"2.1","note":""}`},
		{"version, a v prefix", `{"latest":"v2.3","minimum":"2.1","note":""}`},
		{"version, blank", `{"latest":"","minimum":"","note":""}`},
		{"version, note of 501", `{"latest":"2.3","minimum":"2.1","note":"` + strings.Repeat("н", 501) + `"}`},
		{"version, note of 500", `{"latest":"2.3","minimum":"2.1","note":"` + strings.Repeat("н", 500) + `"}`},
		{"version, note null", `{"latest":"2.3","minimum":"2.1","note":null}`},
		{"version, minimum missing", `{"latest":"2.3"}`},
		{"version, numbers", `{"latest":2.3,"minimum":2.1}`},
		{"version, 10 and 9", `{"latest":"2.10","minimum":"2.9","note":""}`},
		{"version, suffixes", `{"latest":"2.3-rc1","minimum":"2.3-beta","note":""}`},
	} {
		s.Step(b.name, replay.Req{Method: "PUT", Path: av, Auth: a, Body: b.body})
	}
	s.Step("version, unknown platform", replay.Req{Method: "PUT", Path: av + "?platform=WEB", Auth: a, Want: 400,
		JSON: map[string]any{"latest": "2.3", "minimum": "2.1", "note": ""}})
	s.Step("android version back", replay.Req{Method: "PUT", Path: av, Auth: a, Want: 200,
		JSON: map[string]any{"latest": "2.1", "minimum": "2.1", "note": ""}})
	s.Step("ios version back", replay.Req{Method: "PUT", Path: av + "?platform=IOS", Auth: a, Want: 200,
		JSON: map[string]any{"latest": "2.1", "minimum": "2.1", "note": ""}})
	s.Step("android version after", replay.Req{Method: "GET", Path: av, Auth: a, Want: 200})

	// Credentials: only the Gemini key is replaced, since the other two would set every job of both sides calling
	// the refused outside world for the scenarios after this one.
	cred := "/api/admin/system/credentials/"
	s.Step("gemini key", replay.Req{Method: "PUT", Path: cred + "GEMINI_API_KEY", Auth: a, Want: 200,
		JSON: map[string]any{"value": "  AIzaReplayKeyOfTheStand0123456789  "}})
	s.Step("credentials after", replay.Req{Method: "GET", Path: "/api/admin/system/credentials", Auth: a, Want: 200})
	s.Step("ai summaries with a key", replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries", Auth: a, Want: 200})
	for _, c := range []struct{ name, key, body string }{
		{"credential, unknown key", "GITHUB_TOKEN", `{"value":"abcdefghijklmnopqrstuvwxyz"}`},
		{"credential, lower-case key", "gemini_api_key", `{"value":"abcdefghijklmnopqrstuvwxyz"}`},
		{"credential, not replaceable", "MY_ITMO_ACCESS_TOKEN", `{"value":"abcdefghijklmnopqrstuvwxyz"}`},
		{"credential, too short", "MY_ITMO_REFRESH_TOKEN", `{"value":"short"}`},
		{"credential, 19 after trimming", "ISU_KEYCLOAK_IDENTITY", `{"value":"  abcdefghijklmnopqrs  "}`},
		{"credential, a semicolon", "ISU_KEYCLOAK_IDENTITY", `{"value":"abcdefghij;klmnopqrstuvwxyz"}`},
		{"credential, a comma", "GEMINI_API_KEY", `{"value":"abcdefghij,klmnopqrstuvwxyz"}`},
		{"credential, a quote", "GEMINI_API_KEY", `{"value":"abcdefghij\"klmnopqrstuvwxyz"}`},
		{"credential, a backslash", "GEMINI_API_KEY", `{"value":"abcdefghij\\klmnopqrstuvwxyz"}`},
		{"credential, Cyrillic", "GEMINI_API_KEY", `{"value":"абвгдежзийклмнопрстуф"}`},
		{"credential, inner space", "GEMINI_API_KEY", `{"value":"abcdefghij klmnopqrstuvwxyz"}`},
		{"credential, 8193", "GEMINI_API_KEY", `{"value":"` + strings.Repeat("k", 8193) + `"}`},
		{"credential, missing value", "GEMINI_API_KEY", `{}`},
		{"credential, null value", "GEMINI_API_KEY", `{"value":null}`},
	} {
		s.Step(c.name, replay.Req{Method: "PUT", Path: cred + c.key, Auth: a, Body: c.body})
	}

	// The registry of connected clients: a new agent entry, an update, suspension, and the rules of an entry.
	cc := "/api/admin/connection-clients/"
	entry := func(edit func(m map[string]any)) map[string]any {
		m := map[string]any{"id": "replay-admin-agent", "kind": "agent", "name": "Replay admin agent",
			"homepage": "https://example.invalid/agent", "iconUrl": nil, "deployment": "self_hosted", "auth": "public",
			"status": "active", "maxPerUser": 2, "returnUrl": nil, "keys": []any{},
			"grants": []any{
				map[string]any{"id": "widgets:sport", "required": true, "requestedByDefault": true, "purpose": "Запись на физкультуру"},
				map[string]any{"id": "widgets:friends:read", "required": false, "requestedByDefault": false, "purpose": nil},
			}}
		if edit != nil {
			edit(m)
		}
		return m
	}
	s.Step("new client entry", replay.Req{Method: "PUT", Path: cc + "replay-admin-agent", Auth: a, JSON: entry(nil), Want: 200})
	s.Step("the same entry again", replay.Req{Method: "PUT", Path: cc + "replay-admin-agent", Auth: a, JSON: entry(nil), Want: 200})
	s.Step("entry renamed", replay.Req{Method: "PUT", Path: cc + "replay-admin-agent", Auth: a, Want: 200,
		JSON: entry(func(m map[string]any) { m["name"] = "Replay agent"; m["maxPerUser"] = nil })})
	s.Step("an agent pairs with the entry", replay.Req{Method: "POST", Path: "/api/pair/challenges", Want: 200,
		JSON: map[string]any{"kind": "CONNECT", "clientId": "replay-admin-agent", "name": "Replay", "version": "1.0.0",
			"platform": "linux", "keyCommitment": "qT0o3o2xXkKmJ0R9u3hY3Zt7Hn6yWw3p5c1nH2s9ZxE"}})
	s.Step("a confidential entry with a key", replay.Req{Method: "PUT", Path: cc + "replay-admin-mcp", Auth: a, Want: 200,
		JSON: entry(func(m map[string]any) {
			m["id"], m["kind"], m["auth"], m["deployment"] = "replay-admin-mcp", "mcp", "confidential", "hosted"
			m["grants"] = []any{map[string]any{"id": "widgets:reviews:read", "required": false, "requestedByDefault": true, "purpose": nil}}
			m["keys"] = []any{map[string]any{"kid": "k1", "publicKey": "11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo"}}
		})})
	s.Step("entry suspended", replay.Req{Method: "PUT", Path: cc + "replay-admin-agent", Auth: w, Want: 200,
		JSON: entry(func(m map[string]any) { m["name"] = "Replay agent"; m["maxPerUser"] = nil; m["status"] = "suspended" })})
	s.Step("entries", replay.Req{Method: "GET", Path: "/api/admin/connection-clients", Auth: a, Want: 200})
	for _, c := range []struct {
		name string
		id   string
		edit func(m map[string]any)
	}{
		{"entry, kind changed", "replay-admin-agent", func(m map[string]any) { m["kind"] = "mcp" }},
		{"entry, unknown grant", "replay-admin-agent", func(m map[string]any) {
			m["grants"] = []any{map[string]any{"id": "widgets:everything", "required": true, "requestedByDefault": true, "purpose": nil}}
		}},
		{"entry, no widgets grant", "replay-admin-x1", func(m map[string]any) {
			m["id"] = "replay-admin-x1"
			m["grants"] = []any{map[string]any{"id": "itmo:refresh:student-personal-cabinet", "required": true, "requestedByDefault": true, "purpose": nil}}
		}},
		{"entry, sso on hosted", "replay-admin-x2", func(m map[string]any) {
			m["id"], m["deployment"] = "replay-admin-x2", "hosted"
			m["grants"] = append(m["grants"].([]any), map[string]any{"id": "itmo:sso", "required": false, "requestedByDefault": false, "purpose": nil})
		}},
		{"entry, keys on public", "replay-admin-x3", func(m map[string]any) {
			m["id"] = "replay-admin-x3"
			m["keys"] = []any{map[string]any{"kid": "k1", "publicKey": "11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo"}}
		}},
		{"entry, a bad slug", "Replay_X", func(m map[string]any) { m["id"] = "Replay_X" }},
		{"entry, id differs from the path", "replay-admin-x4", nil},
		{"entry, cap past 32 bits", "replay-admin-x13", func(m map[string]any) { m["id"] = "replay-admin-x13"; m["maxPerUser"] = 3000000000 }},
		{"entry, cap 0", "replay-admin-x5", func(m map[string]any) { m["id"] = "replay-admin-x5"; m["maxPerUser"] = 0 }},
		{"entry, homepage not https", "replay-admin-x6", func(m map[string]any) { m["id"] = "replay-admin-x6"; m["homepage"] = "http://example.invalid" }},
		{"entry, blank name", "replay-admin-x7", func(m map[string]any) { m["id"] = "replay-admin-x7"; m["name"] = " " }},
		{"entry, a short key", "replay-admin-x8", func(m map[string]any) {
			m["id"], m["auth"] = "replay-admin-x8", "confidential"
			m["keys"] = []any{map[string]any{"kid": "k1", "publicKey": "AAAA"}}
		}},
		{"entry, a kid twice", "replay-admin-x9", func(m map[string]any) {
			m["id"], m["auth"] = "replay-admin-x9", "confidential"
			k := map[string]any{"kid": "k1", "publicKey": "11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo"}
			m["keys"] = []any{k, k}
		}},
		{"entry, no keys field", "replay-admin-x10", func(m map[string]any) { m["id"] = "replay-admin-x10"; delete(m, "keys") }},
		{"entry, unknown status", "replay-admin-x11", func(m map[string]any) { m["id"] = "replay-admin-x11"; m["status"] = "paused" }},
		{"entry, web kind with an itmo grant", "replay-admin-x12", func(m map[string]any) {
			m["id"], m["kind"] = "replay-admin-x12", "web"
			m["grants"] = append(m["grants"].([]any), map[string]any{"id": "itmo:refresh:student-personal-cabinet", "required": false, "requestedByDefault": false, "purpose": nil})
		}},
	} {
		s.Step(c.name, replay.Req{Method: "PUT", Path: cc + c.id, Auth: a, JSON: entry(c.edit)})
	}

	// Reviews sync and summaries are disabled on the stand (no REVIEWS_SYNC_ENABLED, AI_SUMMARY_ENABLED): the
	// starts answer their 409 and write no audit entry.
	s.Step("start the reviews sync", replay.Req{Method: "POST", Path: "/api/admin/reviews/sync", Auth: a, Want: 409})
	s.Step("start the reviews sync by cookie", replay.Req{Method: "POST", Path: "/api/admin/reviews/sync", Auth: w, Want: 409})
	s.Step("run the summaries", replay.Req{Method: "POST", Path: "/api/admin/reviews/summaries/run", Auth: a, Want: 409})

	s.Step("audit of the system", replay.Req{Method: "GET", Path: "/api/admin/audit?size=50", Auth: a, Want: 200})
	for _, t := range []string{"sport-settings", "app-version", "credential", "connection-client", "reviews-sync", "ai-summaries"} {
		s.Step("audit of "+t, replay.Req{Method: "GET", Path: "/api/admin/audit?targetType=" + t, Auth: a, Want: 200})
	}
	s.Step("audit of a client entry", replay.Req{Method: "GET", Path: "/api/admin/audit?target=connection-client:replay-admin-agent", Auth: a, Want: 200})
	// A web approval older than 7 days no longer opens the admin routes; the other routes stay open.
	s.SeedSQL(`UPDATE connections SET approved_at = date_trunc('day', now()) - interval '8 days'
		WHERE client = 'WEB' AND revoked_at IS NULL AND user_id = (SELECT id FROM users WHERE isu = $1)`, isuAdminAAdmin)
	s.Step("an old web approval on an admin route", replay.Req{Method: "GET", Path: "/api/admin/dashboard", Auth: web, Want: 401})
	s.Step("an old web approval on a write", replay.Req{Method: "PUT", Path: "/api/admin/system/sport/settings", Auth: w,
		JSON: map[string]any{"autoSignLimit": 10}, Want: 401})
	s.Step("an old web approval on moderation", replay.Req{Method: "GET", Path: "/api/moderation/settings", Auth: web, Want: 401})
	s.Step("an old web approval elsewhere", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: web, Want: 200})
	s.Step("a bearer has no such limit", replay.Req{Method: "GET", Path: "/api/admin/dashboard", Auth: a, Want: 200})
	s.Step("audit of the gemini key", replay.Req{Method: "GET", Path: "/api/admin/audit?action=SERVICE_CREDENTIAL_REPLACED&target=credential:GEMINI_API_KEY", Auth: a, Want: 200})
}

func adminModeration(s *replay.S) {
	admin := s.User(isuAdminAAdmin)
	mod, otherMod := s.User(isuAdminAModerator), s.User(isuAdminAOtherModerator)
	author := s.User(isuAdminAAuthor)
	for _, u := range []*replay.Actor{admin, mod, otherMod, author} {
		u.Enroll()
	}
	admin.GrantRole("ADMIN")
	a := admin.Bearer()
	for _, m := range []int{isuAdminAModerator, isuAdminAOtherModerator} {
		s.Step(fmt.Sprintf("grant moderator %d", m), replay.Req{Method: "PUT", Path: fmt.Sprintf("/api/admin/users/%d/roles/MODERATOR", m), Auth: a, Want: 200})
	}
	link := func(id, url string) replay.Req {
		return replay.Req{Method: "PUT", Path: "/api/links/" + id, Auth: author.Bearer(), Want: 200,
			JSON: map[string]any{"subjectId": adminASubject, "subjectName": "Физика", "periodKey": "2026-1",
				"category": "TASKS", "url": url, "title": "Задачи", "visibility": "ALL"}}
	}
	s.Step("author's first link", link("7b1e2c3d-4f5a-4b6c-8d7e-320634000001", "https://example.invalid/tasks1"))
	s.Step("author's second link", link("7b1e2c3d-4f5a-4b6c-8d7e-320634000002", "https://example.invalid/tasks2"))
	s.Step("moderator's own link", replay.Req{Method: "PUT", Path: "/api/links/7b1e2c3d-4f5a-4b6c-8d7e-320632000001", Auth: mod.Bearer(), Want: 200,
		JSON: map[string]any{"subjectId": adminASubject, "subjectName": "Физика", "periodKey": "2026-1",
			"category": "NOTES", "url": "https://example.invalid/mod", "visibility": "ALL"}})

	cases := "/api/admin/moderation/cases"
	q := "?status=OPEN&reason=SUBMISSION&size=100"
	s.Step("queue", replay.Req{Method: "GET", Path: cases + q, Auth: a, Want: 200})
	// Captured by the link each case holds, so the cases of other scenarios do not shift the ids.
	capture := func(name, linkID string) {
		res := s.Step("find the case of "+name, replay.Req{Method: "GET", Path: cases + q, Auth: a, Want: 200})
		var ids [2]string
		for _, side := range replay.Sides {
			for i := 0; ; i++ {
				id := res.Str(side, fmt.Sprintf("data.items.%d.link.id", i))
				if id == "" {
					s.Failf("no open case for link %s on %s", linkID, side)
					break
				}
				if id == linkID {
					ids[side] = res.Str(side, fmt.Sprintf("data.items.%d.id", i))
					break
				}
			}
		}
		s.Set(name, ids[replay.Kotlin], ids[replay.Go])
	}
	capture("c1", "7b1e2c3d-4f5a-4b6c-8d7e-320634000001")
	capture("c2", "7b1e2c3d-4f5a-4b6c-8d7e-320634000002")
	capture("cm", "7b1e2c3d-4f5a-4b6c-8d7e-320632000001")
	dec := func(c string) string { return cases + "/{{" + c + "}}/decisions" }

	s.Step("a moderator decides about their own link", replay.Req{Method: "POST", Path: dec("cm"), Auth: mod.Bearer(), Want: 403,
		JSON: map[string]any{"action": "APPROVE"}})
	s.Step("the admin approves the moderator's link", replay.Req{Method: "POST", Path: dec("cm"), Auth: a, Want: 200,
		JSON: map[string]any{"action": "APPROVE", "note": "ок"}}).Capture("dm", "data.decisions.0.id")
	s.Step("the moderator reverts the admin's decision about their link", replay.Req{Method: "POST",
		Path: cases + "/{{cm}}/decisions/{{dm}}/revert", Auth: mod.Bearer(), Want: 403})
	s.Step("an unknown action", replay.Req{Method: "POST", Path: dec("c1"), Auth: mod.Bearer(), Want: 400, JSON: map[string]any{"action": "PUBLISH"}})
	s.Step("no action", replay.Req{Method: "POST", Path: dec("c1"), Auth: mod.Bearer(), Want: 400, JSON: map[string]any{"note": "x"}})
	s.Step("a decision on an unknown case", replay.Req{Method: "POST", Path: cases + "/00000000-0000-4000-8000-000000000001/decisions",
		Auth: mod.Bearer(), Want: 404, JSON: map[string]any{"action": "APPROVE"}})
	s.Step("the moderator approves", replay.Req{Method: "POST", Path: dec("c1"), Auth: mod.Bearer(), Want: 200,
		JSON: map[string]any{"action": "APPROVE"}}).Capture("d1", "data.decisions.0.id")
	s.Step("another moderator reverts it", replay.Req{Method: "POST", Path: cases + "/{{c1}}/decisions/{{d1}}/revert", Auth: otherMod.Bearer(), Want: 403})
	s.Step("the moderator reverts it", replay.Req{Method: "POST", Path: cases + "/{{c1}}/decisions/{{d1}}/revert", Auth: mod.Bearer(), Want: 200})
	s.Step("reverted twice", replay.Req{Method: "POST", Path: cases + "/{{c1}}/decisions/{{d1}}/revert", Auth: mod.Bearer(), Want: 409})
	s.Step("revert of a decision of another case", replay.Req{Method: "POST", Path: cases + "/{{c2}}/decisions/{{d1}}/revert", Auth: a, Want: 404})
	s.Step("revert of an unknown decision", replay.Req{Method: "POST", Path: cases + "/{{c1}}/decisions/00000000-0000-4000-8000-000000000002/revert", Auth: a, Want: 404})
	s.Step("the reopened case", replay.Req{Method: "GET", Path: cases + "/{{c1}}", Auth: mod.Bearer(), Want: 200})
	s.Step("the moderator rejects", replay.Req{Method: "POST", Path: dec("c1"), Auth: mod.Bearer(), Want: 200,
		JSON: map[string]any{"action": "REJECT", "note": "Ссылка не про предмет"}}).Capture("d1b", "data.decisions.1.id")
	s.Step("the admin reverts the moderator's rejection", replay.Req{Method: "POST", Path: cases + "/{{c1}}/decisions/{{d1b}}/revert", Auth: a, Want: 200})
	s.Step("the moderator approves again", replay.Req{Method: "POST", Path: dec("c1"), Auth: mod.Bearer(), Want: 200,
		JSON: map[string]any{"action": "APPROVE"}})
	s.Step("a decision on a resolved case", replay.Req{Method: "POST", Path: dec("c1"), Auth: mod.Bearer(),
		JSON: map[string]any{"action": "APPROVE"}})

	// Restrictions.
	s.Step("restrict the admin themselves", replay.Req{Method: "POST", Path: dec("c2"), Auth: a,
		JSON: map[string]any{"action": "RESTRICT_USER", "restriction": map[string]any{"capability": "VOTE", "days": 1}}})
	s.Step("restrict without a restriction", replay.Req{Method: "POST", Path: dec("c2"), Auth: mod.Bearer(), Want: 400,
		JSON: map[string]any{"action": "RESTRICT_USER"}})
	s.Step("restrict with an unknown capability", replay.Req{Method: "POST", Path: dec("c2"), Auth: mod.Bearer(), Want: 400,
		JSON: map[string]any{"action": "RESTRICT_USER", "restriction": map[string]any{"capability": "BREATHE", "days": 1}}})
	s.Step("restrict for 0 days", replay.Req{Method: "POST", Path: dec("c2"), Auth: mod.Bearer(),
		JSON: map[string]any{"action": "RESTRICT_USER", "restriction": map[string]any{"capability": "VOTE", "days": 0}}})
	s.Step("restrict for days past 32 bits", replay.Req{Method: "POST", Path: dec("c2"), Auth: mod.Bearer(),
		JSON: map[string]any{"action": "RESTRICT_USER", "restriction": map[string]any{"capability": "VOTE", "days": 3000000000}}})
	s.Step("restrict for 100000 days", replay.Req{Method: "POST", Path: dec("c2"), Auth: mod.Bearer(),
		JSON: map[string]any{"action": "RESTRICT_USER", "restriction": map[string]any{"capability": "VOTE", "days": 100000}}})
	s.Step("restrict the author", replay.Req{Method: "POST", Path: dec("c2"), Auth: mod.Bearer(), Want: 200,
		JSON: map[string]any{"action": "RESTRICT_USER", "note": "спам", "restriction": map[string]any{"capability": "SUBMIT_RESOURCES", "days": 7}}})
	s.Step("restrict the author for ever", replay.Req{Method: "POST", Path: dec("c2"), Auth: a, Want: 200,
		JSON: map[string]any{"action": "RESTRICT_USER", "restriction": map[string]any{"capability": "REPORT"}}})
	s.Step("the author's restrictions", replay.Req{Method: "GET", Path: "/api/users/me/restrictions", Auth: author.Bearer(), Want: 200})
	s.Step("the author's notices", replay.Req{Method: "GET", Path: "/api/users/me/moderation-notices", Auth: author.Bearer(), Want: 200})
	s.Step("restricted users", replay.Req{Method: "GET", Path: "/api/admin/users?restricted=true&query=3206", Auth: a, Want: 200})
	rs := "/api/admin/moderation/restrictions"
	s.Step("restrictions of the author", replay.Req{Method: "GET", Path: fmt.Sprintf("%s?isu=%d", rs, isuAdminAAuthor), Auth: mod.Bearer(), Want: 200}).
		Capture("r1", "data.items.0.id").Capture("r2", "data.items.1.id")
	s.Step("restrictions by name", replay.Req{Method: "GET", Path: rs + "?q=%D0%A2%D0%B5%D1%81%D1%82%D0%BE%D0%B2320634", Auth: a, Want: 200})
	s.Step("revoke a restriction", replay.Req{Method: "POST", Path: rs + "/{{r1}}/revoke", Auth: mod.Bearer(), Want: 200})
	s.Step("revoke it again", replay.Req{Method: "POST", Path: rs + "/{{r1}}/revoke", Auth: a, Want: 200})
	s.Step("revoke an unknown restriction", replay.Req{Method: "POST", Path: rs + "/00000000-0000-4000-8000-000000000003/revoke", Auth: a, Want: 404})
	s.Step("revoke a word", replay.Req{Method: "POST", Path: rs + "/abc/revoke", Auth: a, Want: 400})
	s.Step("active restrictions", replay.Req{Method: "GET", Path: fmt.Sprintf("%s?isu=%d", rs, isuAdminAAuthor), Auth: a, Want: 200})
	s.Step("all restrictions of the author", replay.Req{Method: "GET", Path: fmt.Sprintf("%s?isu=%d&active=false", rs, isuAdminAAuthor), Auth: a, Want: 200})
	s.Step("author's card", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/admin/users/%d", isuAdminAAuthor), Auth: a, Want: 200})
	s.Step("restrict a moderator as a moderator", replay.Req{Method: "POST", Path: dec("c2"), Auth: otherMod.Bearer(),
		JSON: map[string]any{"action": "RESTRICT_USER", "restriction": map[string]any{"capability": "ALL", "days": 1}}})
	s.Step("hide all of the author", replay.Req{Method: "POST", Path: dec("c2"), Auth: a, Want: 200,
		JSON: map[string]any{"action": "HIDE_ALL_BY_USER", "note": "все ссылки"}})
	s.Step("resolved cases", replay.Req{Method: "GET", Path: cases + "?status=RESOLVED&size=100", Auth: a, Want: 200})
	s.Step("withdrawn cases", replay.Req{Method: "GET", Path: cases + "?status=WITHDRAWN&size=100", Auth: a, Want: 200})

	// Settings: link premoderation off approves pending submissions but the admin's own, then back on.
	ms := "/api/admin/moderation/settings"
	policy := func(pre bool) map[string]any {
		return map[string]any{"premoderation": pre, "reportThreshold": 3, "voteThreshold": -3, "dailySubmissionLimit": 20, "dailyReportLimit": 10}
	}
	s.Step("admin's own pending link", replay.Req{Method: "PUT", Path: "/api/links/7b1e2c3d-4f5a-4b6c-8d7e-320630000001", Auth: a, Want: 200,
		JSON: map[string]any{"subjectId": adminASubject, "subjectName": "Физика", "periodKey": "2026-1",
			"category": "EXAM", "url": "https://example.invalid/admin", "visibility": "ALL"}})
	s.Step("other moderator's pending link", replay.Req{Method: "PUT", Path: "/api/links/7b1e2c3d-4f5a-4b6c-8d7e-320633000001", Auth: otherMod.Bearer(), Want: 200,
		JSON: map[string]any{"subjectId": adminASubject, "subjectName": "Физика", "periodKey": "2026-1",
			"category": "EXAM", "url": "https://example.invalid/othermod", "visibility": "ALL"}})
	s.Step("premoderation off", replay.Req{Method: "PUT", Path: ms, Auth: a, Want: 200,
		JSON: map[string]any{"policies": map[string]any{"SUBJECT_RESOURCE": policy(false), "TEACHER_REVIEW": policy(true)}}})
	s.Step("premoderation off again", replay.Req{Method: "PUT", Path: ms, Auth: a, Want: 200,
		JSON: map[string]any{"policies": map[string]any{"SUBJECT_RESOURCE": policy(false), "TEACHER_REVIEW": policy(true)}}})
	s.Step("queue after premoderation off", replay.Req{Method: "GET", Path: cases + q, Auth: a, Want: 200})
	s.Step("review premoderation off", replay.Req{Method: "PUT", Path: ms, Auth: a, Want: 400,
		JSON: map[string]any{"policies": map[string]any{"SUBJECT_RESOURCE": policy(true), "TEACHER_REVIEW": policy(false)}}})
	s.Step("one type only", replay.Req{Method: "PUT", Path: ms, Auth: a,
		JSON: map[string]any{"policies": map[string]any{"SUBJECT_RESOURCE": policy(true)}}})
	s.Step("an unknown type", replay.Req{Method: "PUT", Path: ms, Auth: a,
		JSON: map[string]any{"policies": map[string]any{"SUBJECT_RESOURCE": policy(true), "TEACHER_REVIEW": policy(true), "PHOTO": policy(true)}}})
	s.Step("a negative limit", replay.Req{Method: "PUT", Path: ms, Auth: a,
		JSON: map[string]any{"policies": map[string]any{"SUBJECT_RESOURCE": map[string]any{"premoderation": true, "reportThreshold": 0,
			"voteThreshold": 5, "dailySubmissionLimit": -1, "dailyReportLimit": 10}, "TEACHER_REVIEW": policy(true)}}})
	s.Step("a limit past 32 bits", replay.Req{Method: "PUT", Path: ms, Auth: a,
		JSON: map[string]any{"policies": map[string]any{"SUBJECT_RESOURCE": map[string]any{"premoderation": true, "reportThreshold": 3,
			"voteThreshold": -3, "dailySubmissionLimit": 3000000000, "dailyReportLimit": 10}, "TEACHER_REVIEW": policy(true)}}})
	s.Step("a policy field missing", replay.Req{Method: "PUT", Path: ms, Auth: a,
		JSON: map[string]any{"policies": map[string]any{"SUBJECT_RESOURCE": map[string]any{"premoderation": true}, "TEACHER_REVIEW": policy(true)}}})
	s.Step("settings as a moderator", replay.Req{Method: "PUT", Path: ms, Auth: mod.Bearer(), Want: 403,
		JSON: map[string]any{"policies": map[string]any{"SUBJECT_RESOURCE": policy(true), "TEACHER_REVIEW": policy(true)}}})
	s.Step("legacy settings as a moderator", replay.Req{Method: "PUT", Path: "/api/moderation/settings", Auth: mod.Bearer(), Want: 403,
		JSON: map[string]any{"policies": map[string]any{"SUBJECT_RESOURCE": policy(true), "TEACHER_REVIEW": policy(true)}}})
	s.Step("premoderation back on, legacy route", replay.Req{Method: "PUT", Path: "/api/moderation/settings", Auth: a, Want: 200,
		JSON: map[string]any{"policies": map[string]any{"SUBJECT_RESOURCE": policy(true), "TEACHER_REVIEW": policy(true)}}})
	s.Step("settings after", replay.Req{Method: "GET", Path: ms, Auth: a, Want: 200})
	s.Step("audit of the settings", replay.Req{Method: "GET", Path: "/api/admin/audit?targetType=moderation-settings", Auth: a, Want: 200})
	s.Step("moderation statistics", replay.Req{Method: "GET", Path: "/api/admin/stats/moderation", Auth: a, Want: 200})
}

func adminReviews(s *replay.S) {
	admin := s.User(isuAdminAAdmin)
	revs := []*replay.Actor{s.User(isuAdminAReviewer1), s.User(isuAdminAReviewer2), s.User(isuAdminAReviewer3)}
	admin.Enroll()
	for _, u := range revs {
		u.Enroll()
	}
	admin.GrantRole("ADMIN")
	a := admin.Bearer()
	adminSportCatalog(s, adminASportBase, isuAdminACoach, "Волейбол (replay)")
	for i, u := range revs {
		s.Step(fmt.Sprintf("review %d", i+1), replay.Req{Method: "PUT", Path: fmt.Sprintf("/api/teachers/%d/reviews/mine", isuAdminACoach),
			Auth: u.Bearer(), Want: 200, JSON: map[string]any{"anonymous": i == 2, "flowIds": []int{},
				"subjectTitle": "Физическая культура", "text": fmt.Sprintf("Занятия интересные, тренер всегда помогает с техникой, номер %d.", i+1)}})
	}
	cases := "/api/admin/moderation/cases"
	q := "?status=OPEN&reason=SUBMISSION&size=100"
	res := s.Step("review cases", replay.Req{Method: "GET", Path: cases + q, Auth: a, Want: 200})
	n := 0
	for i := 0; n < 3; i++ {
		if res.Str(replay.Kotlin, fmt.Sprintf("data.items.%d.id", i)) == "" {
			s.Failf("found %d review cases of the coach", n)
			break
		}
		if res.Str(replay.Kotlin, fmt.Sprintf("data.items.%d.review.teacherIsu", i)) != fmt.Sprint(isuAdminACoach) {
			continue
		}
		// Open cases come oldest first on both sides; the same index holds the same review.
		s.Set(fmt.Sprintf("rc%d", n), res.Str(replay.Kotlin, fmt.Sprintf("data.items.%d.id", i)), res.Str(replay.Go, fmt.Sprintf("data.items.%d.id", i)))
		n++
	}
	for i := range 3 {
		s.Step(fmt.Sprintf("approve review %d", i+1), replay.Req{Method: "POST", Path: fmt.Sprintf("%s/{{rc%d}}/decisions", cases, i), Auth: a,
			Want: 200, JSON: map[string]any{"action": "APPROVE"}})
	}
	s.Step("verification", replay.Req{Method: "GET", Path: "/api/admin/reviews/verification", Auth: a, Want: 200})
	s.Step("summaries", replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries", Auth: a, Want: 200})
	s.Step("summary teachers", replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries/teachers", Auth: a, Want: 200})

	sum := fmt.Sprintf("/api/admin/reviews/summaries/%d", isuAdminACoach)
	s.Step("hide without a summary row", replay.Req{Method: "PUT", Path: sum + "/hidden", Auth: a, JSON: map[string]any{"hidden": true}, Want: 404})
	s.Step("regenerate without a summary row", replay.Req{Method: "POST", Path: sum + "/regenerate", Auth: a})
	// The row the summary job would make for the teacher: inputs counted, no content yet.
	s.SeedSQL(`INSERT INTO teacher_summaries (teacher_isu, input_hash, input_count, updated_at)
		VALUES ($1, '0000000000000000000000000000000000000000000000000000000000000000', 3, now()) ON CONFLICT DO NOTHING`, isuAdminACoach)
	s.Step("summary teachers with a row", replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries/teachers", Auth: a, Want: 200})
	s.Step("hide", replay.Req{Method: "PUT", Path: sum + "/hidden", Auth: a, JSON: map[string]any{"hidden": true}, Want: 200})
	s.Step("hide again", replay.Req{Method: "PUT", Path: sum + "/hidden", Auth: a, JSON: map[string]any{"hidden": true}, Want: 200})
	s.Step("hidden teachers", replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries/teachers?status=HIDDEN", Auth: a, Want: 200})
	s.Step("regenerate a hidden summary", replay.Req{Method: "POST", Path: sum + "/regenerate", Auth: a, Want: 409})
	s.Step("show", replay.Req{Method: "PUT", Path: sum + "/hidden", Auth: a, JSON: map[string]any{"hidden": false}, Want: 200})
	s.Step("regenerate with summaries disabled", replay.Req{Method: "POST", Path: sum + "/regenerate", Auth: a, Want: 409})
	s.Step("hide as a string", replay.Req{Method: "PUT", Path: sum + "/hidden", Auth: a, Body: `{"hidden":"true"}`, Want: 400})
	s.Step("hide as a number", replay.Req{Method: "PUT", Path: sum + "/hidden", Auth: a, Body: `{"hidden":1}`, Want: 400})
	s.Step("hide missing", replay.Req{Method: "PUT", Path: sum + "/hidden", Auth: a, Body: `{}`, Want: 400})
	s.Step("hide null", replay.Req{Method: "PUT", Path: sum + "/hidden", Auth: a, Body: `{"hidden":null}`, Want: 400})
	s.Step("hide of an unknown teacher", replay.Req{Method: "PUT", Path: "/api/admin/reviews/summaries/999995/hidden", Auth: a,
		JSON: map[string]any{"hidden": true}, Want: 404})
	s.Step("hide of a word", replay.Req{Method: "PUT", Path: "/api/admin/reviews/summaries/abc/hidden", Auth: a,
		JSON: map[string]any{"hidden": true}, Want: 400})
	s.Step("regenerate of an unknown teacher", replay.Req{Method: "POST", Path: "/api/admin/reviews/summaries/999995/regenerate", Auth: a})
	s.Step("audit of the teacher", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/admin/audit?target=teacher:%d", isuAdminACoach), Auth: a, Want: 200})
	s.Step("audit of summaries", replay.Req{Method: "GET", Path: "/api/admin/audit?targetType=teacher", Auth: a, Want: 200})
	s.Step("audit of hidden summaries", replay.Req{Method: "GET", Path: "/api/admin/audit?action=AI_SUMMARY_HIDDEN", Auth: a, Want: 200})
	s.Step("cases of the coach resolved", replay.Req{Method: "GET", Path: cases + "?status=RESOLVED&size=100", Auth: a, Want: 200})
}
