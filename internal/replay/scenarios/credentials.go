package scenarios

import (
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Service credentials through the admin API (docs/ops/service-credentials.md, docs/contracts/admin.md "System"):
// the list, replacements of the three replaceable keys, the refusals, the audit, and that no value ever comes back.
//
// The credentials are global state other areas depend on (the sport catalog, the ISU check, AI summaries), so the
// scenario puts every row it replaced back to MISSING in both databases before it ends. The values are made up and
// reach nothing real: the stand has no route out.
const (
	isuCredAdmin = 320380
	isuCredMod   = 320381
	isuCredUser  = 320382

	credValueGemini = "replay-gemini-key-0000000000000000"
	credValueMyItmo = "replay.refresh.token.0000000000000000000000000000"
	credValueISU    = "replay-keycloak-identity-00000000000000000000"
)

func init() {
	replay.Register(replay.Scenario{Name: "credentials/admin", Run: credentialsAdmin})
}

// studyForgetCredential puts a row back as the migration left it: no value, MISSING, nothing used or failed.
func studyForgetCredential(s *replay.S, key string) {
	s.SeedSQL(`UPDATE service_credentials SET value = NULL, status = 'MISSING', expires_at = NULL, last_used_at = NULL,
		last_renewed_at = NULL, last_error_at = NULL, last_error = NULL, updated_source = NULL, updated_by = NULL
		WHERE key = $1`, key)
}

func credentialsAdmin(s *replay.S) {
	admin, mod, user := s.User(isuCredAdmin), s.User(isuCredMod), s.User(isuCredUser)
	user.Enroll()
	studyStaff(s, mod, admin)
	put := func(name string, a replay.Auth, key string, body any, want int) *replay.Result {
		return s.Step(name, replay.Req{Method: "PUT", Path: "/api/admin/system/credentials/" + key, Auth: a, JSON: body, Want: want})
	}
	list := func(name string, want int) {
		s.Step(name, replay.Req{Method: "GET", Path: "/api/admin/system/credentials", Auth: admin.Bearer(), Want: want})
	}
	list("the credentials", 200)
	s.Step("a moderator's credentials", replay.Req{Method: "GET", Path: "/api/admin/system/credentials", Auth: mod.Bearer(), Want: 403})
	s.Step("a user's credentials", replay.Req{Method: "GET", Path: "/api/admin/system/credentials", Auth: user.Bearer(), Want: 403})
	s.Step("anonymous credentials", replay.Req{Method: "GET", Path: "/api/admin/system/credentials", Auth: replay.Anonymous, Want: 401})

	// Refusals: nothing changes.
	b := admin.Bearer()
	put("a key that is not replaceable", b, "MY_ITMO_ACCESS_TOKEN", map[string]any{"value": credValueMyItmo}, 400)
	put("the ID token", b, "MY_ITMO_ID_TOKEN", map[string]any{"value": credValueMyItmo}, 400)
	put("an unknown key", b, "FIREBASE_KEY", map[string]any{"value": credValueGemini}, 400)
	put("a key in lower case", b, "gemini_api_key", map[string]any{"value": credValueGemini}, 400)
	put("a value of 19 characters", b, "GEMINI_API_KEY", map[string]any{"value": strings.Repeat("k", 19)}, 400)
	put("a value of 19 characters and spaces", b, "GEMINI_API_KEY", map[string]any{"value": "  " + strings.Repeat("k", 19) + "  "}, 400)
	put("a value with a semicolon", b, "GEMINI_API_KEY", map[string]any{"value": credValueGemini + ";x"}, 400)
	put("a value with a comma", b, "GEMINI_API_KEY", map[string]any{"value": credValueGemini + ",x"}, 400)
	put("a value with a quote", b, "GEMINI_API_KEY", map[string]any{"value": credValueGemini + `"`}, 400)
	put("a value with a backslash", b, "GEMINI_API_KEY", map[string]any{"value": credValueGemini + `\`}, 400)
	put("a value with a space inside", b, "GEMINI_API_KEY", map[string]any{"value": "replay gemini key 0000000000"}, 400)
	put("a value with Cyrillic", b, "GEMINI_API_KEY", map[string]any{"value": "ключ-ключ-ключ-ключ-ключ"}, 400)
	put("a value of 8193 characters", b, "GEMINI_API_KEY", map[string]any{"value": strings.Repeat("k", 8193)}, 400)
	put("no value", b, "GEMINI_API_KEY", map[string]any{}, 400)
	put("a null value", b, "GEMINI_API_KEY", map[string]any{"value": nil}, 400)
	put("a number", b, "GEMINI_API_KEY", map[string]any{"value": 123456789012345678}, 0)
	put("a moderator replaces", mod.Bearer(), "GEMINI_API_KEY", map[string]any{"value": credValueGemini}, 403)
	put("a user replaces", user.Bearer(), "GEMINI_API_KEY", map[string]any{"value": credValueGemini}, 403)
	list("the credentials after the refusals", 200)

	// The Gemini key: read by the next AI summary request only.
	put("the Gemini key", b, "GEMINI_API_KEY", map[string]any{"value": "  " + credValueGemini + "  "}, 200)
	put("the Gemini key of 8192 characters", b, "GEMINI_API_KEY", map[string]any{"value": strings.Repeat("g", 8192)}, 200)
	list("after the Gemini key", 200)

	// The refresh token clears the access and ID tokens; put back at once, before a sport refresh could use it.
	put("the refresh token", b, "MY_ITMO_REFRESH_TOKEN", map[string]any{"value": credValueMyItmo}, 200)
	studyForgetCredential(s, "MY_ITMO_REFRESH_TOKEN")

	// The ISU cookie starts a run that logs in with it; the stand refuses ISU, so the run fails on both sides.
	web := admin.ConnectWeb("web")
	put("the cookie through the web without X-Web-Request", web, "ISU_KEYCLOAK_IDENTITY", map[string]any{"value": credValueISU}, 403)
	put("the cookie through the web", web.WithHeader("X-Web-Request", "1"), "ISU_KEYCLOAK_IDENTITY", map[string]any{"value": credValueISU}, 200)
	time.Sleep(5 * time.Second) // the login run is asynchronous
	list("after the cookie's login run", 200)
	agent := admin.ConnectAgent("agent", nil)
	put("the cookie through an agent", agent, "ISU_KEYCLOAK_IDENTITY", map[string]any{"value": credValueISU}, 0)

	s.Step("the audit of the replacements", replay.Req{Method: "GET", Path: "/api/admin/audit?action=SERVICE_CREDENTIAL_REPLACED", Auth: b, Want: 200})
	for _, key := range []string{"GEMINI_API_KEY", "ISU_KEYCLOAK_IDENTITY", "MY_ITMO_ACCESS_TOKEN", "MY_ITMO_ID_TOKEN"} {
		studyForgetCredential(s, key)
	}
	list("the credentials put back", 200)
}
