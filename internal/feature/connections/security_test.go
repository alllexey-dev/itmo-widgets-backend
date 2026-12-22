package connections

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of the Kotlin ConnectionsControllerSecurityTest: every connections route under the real chain with this
// module's route policy, the allowed callers and the denied ones (anonymous, the app's bearer where only a connection
// belongs, a connection where only the phone belongs). The consent route is the users feature's.

const cookieFlags = "Secure; HttpOnly; SameSite=Strict"

func cookie(value string) apitest.With {
	return func(_ testing.TB, _ *apitest.Server, r *http.Request) {
		r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: value})
	}
}

func wantStatus(t *testing.T, res *apitest.Result, status int, code string) {
	t.Helper()
	if res.Status != status {
		t.Fatalf("status %d, want %d: %s", res.Status, status, res.Body)
	}
	if code != "" && res.ErrorCode(t) != code {
		t.Fatalf("code %s, want %s", res.ErrorCode(t), code)
	}
}

func TestSecurityAnonymousCreateAndClaimWebCookie(t *testing.T) {
	w := newWebHarness(t, agentConnectionID, "sport")
	const create = `{"kind":"CONNECT","client":"web","keyCommitment":"x","name":"Chrome, macOS","version":"abc"}`
	w.b.created = sampleCreated()
	wantStatus(t, w.s.Do(t, "POST", "/api/pair/challenges", create), 200, "")

	claimPath := "/api/pair/challenges/" + challengeID.String() + "/claim"
	body := `{"claimSecret":"` + sampleSecret + `"}`
	w.b.claimed = claim{waiting: true, opened: true}
	res := w.s.Do(t, "POST", claimPath, body)
	wantStatus(t, res, 202, "")
	var waiting wire.PairingClaimResponse
	res.Data(t, &waiting)
	if waiting.Status != wire.PairingClaimStatusOpened {
		t.Fatalf("status %s", waiting.Status)
	}
	w.b.taken()

	token, sso := "iwc_"+strings.Repeat("A", 43), "iws_"+strings.Repeat("S", 43)
	web := webConnection()
	web.ID = agentConnectionID
	w.b.claimed = claim{userID: w.viewer, kind: wire.PairKindConnect, token: &token, sso: &sso, connection: web}
	res = w.s.Do(t, "POST", claimPath, body, cookie("stale"))
	wantStatus(t, res, 200, "")
	var data map[string]json.RawMessage
	res.Data(t, &data)
	if string(data["status"]) != `"CLAIMED"` || string(data["token"]) != "null" {
		t.Fatalf("web claim %s", res.Body)
	}
	set := res.Header.Values("Set-Cookie")
	if len(set) != 2 || !strings.HasPrefix(set[0], "iw_client="+token+"; Path=/api; Max-Age=34560000;") || !strings.HasSuffix(set[0], cookieFlags) ||
		!strings.HasPrefix(set[1], "iw_sso="+sso+"; Path=/; Max-Age=34560000;") || !strings.HasSuffix(set[1], ssoFlags) {
		t.Fatalf("cookies %q", set)
	}
	if strings.Contains(string(res.Body), sso) {
		t.Fatal("the body carries the iw_sso token")
	}
	wantCalls(t, w.b.taken(), "claim "+challengeID.String()+" "+sampleSecret+" <nil>",
		"connected "+w.viewer.String()+" "+agentConnectionID.String()+" web Chrome, macOS")

	w.b.claimed = claim{userID: w.viewer, kind: wire.PairKindRenew, connection: agentConnection(), sealedBundle: make([]byte, 48)}
	res = w.s.Do(t, "POST", claimPath, body)
	wantStatus(t, res, 200, "")
	res.Data(t, &data)
	if !strings.HasPrefix(string(data["sealedBundle"]), `"`) || res.Header.Get("Set-Cookie") != "" {
		t.Fatalf("renew claim %s", res.Body)
	}
	wantCalls(t, w.b.taken(), "claim "+challengeID.String()+" "+sampleSecret+" <nil>")
}

func TestSecurityOnlyPhoneOpensAndApproves(t *testing.T) {
	w := newWebHarness(t, agentConnectionID, "sport")
	w.b.approved = agentConnectionID
	routes := [][2]string{{"POST", "/api/users/me/pair/K7Q2M9AB/open"}, {"POST", "/api/users/me/pair/" + challengeID.String() + "/approve"}}
	do := func(route [2]string, with ...apitest.With) *apitest.Result {
		var body any
		if strings.HasSuffix(route[1], "/approve") {
			body = "{}"
		}
		return w.s.Do(t, route[0], route[1], body, with...)
	}
	for _, r := range routes {
		wantStatus(t, do(r, phone()), 200, "")
		wantStatus(t, do(r), 401, "unauthorized")
		for _, caller := range []apitest.With{asWeb(), asAgent(), asMcp()} {
			wantStatus(t, do(r, caller), 403, "access_denied")
		}
	}
	wantCalls(t, w.b.taken(), "open "+w.viewer.String()+" K7Q2M9AB <nil>",
		"approve "+w.viewer.String()+" "+challengeID.String()+" <nil>")
}

func TestSecurityDevicesRevokeNarrowingSignOut(t *testing.T) {
	w := newWebHarness(t, agentConnectionID, "sport")
	v, c, i := w.viewer.String(), agentConnectionID.String(), installID.String()
	wantStatus(t, w.s.Do(t, "GET", "/api/users/me/devices", nil, phone(),
		apitest.Header("X-Client", "kind=ios; version=2.4.0; install="+i)), 200, "")
	wantStatus(t, w.s.Do(t, "GET", "/api/users/me/devices", nil, asWeb(),
		apitest.Header("X-Client", "kind=web; version=abc; install="+i)), 200, "")
	wantCalls(t, w.b.taken(), "devices "+v+" "+i, "devices "+v+" <nil>")

	scopes := `{"scopes":["sport"]}`
	wantStatus(t, w.s.Do(t, "PUT", "/api/users/me/connections/"+c+"/scopes", scopes, phone()), 200, "")
	wantStatus(t, w.s.Do(t, "PUT", "/api/users/me/connections/"+c+"/scopes", scopes, asWeb()), 200, "")
	wantCalls(t, w.b.taken(), "updateScopes "+v+" "+c+" [sport] true", "updateScopes "+v+" "+c+" [sport] false")

	wantStatus(t, w.s.Do(t, "POST", "/api/users/me/connections/"+c+"/revoke", nil, asWeb()), 200, "")
	wantStatus(t, w.s.Do(t, "POST", "/api/users/me/installs/"+i+"/sign-out", nil, asWeb()), 200, "")
	wantCalls(t, w.b.taken(), "revoke "+v+" "+c, "signOutInstall "+v+" "+i+" <nil>")

	wantStatus(t, w.s.Do(t, "POST", "/api/users/me/connections/"+c+"/itmo-ended", nil, phone()), 200, "")
	wantStatus(t, w.s.Do(t, "POST", "/api/users/me/connections/"+c+"/itmo-ended", nil, asWeb()), 403, "")
	wantCalls(t, w.b.taken(), "itmoEnded "+v+" "+c)

	routes := []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/users/me/devices", nil},
		{"PUT", "/api/users/me/connections/" + c + "/scopes", scopes},
		{"POST", "/api/users/me/connections/" + c + "/revoke", nil},
		{"POST", "/api/users/me/installs/" + i + "/sign-out", nil},
		{"POST", "/api/users/me/connections/" + c + "/itmo-ended", nil},
	}
	for _, r := range routes {
		wantStatus(t, w.s.Do(t, r.method, r.path, r.body), 401, "")
		for _, caller := range []apitest.With{asAgent(), asMcp()} {
			wantStatus(t, w.s.Do(t, r.method, r.path, r.body, caller), 403, "")
		}
	}
	wantCalls(t, w.b.taken())
}

func TestSecurityItmoClosedAndUpdateRequired(t *testing.T) {
	w := newWebHarness(t, agentConnectionID, "sport")
	path := "/api/users/me/connections/" + agentConnectionID.String() + "/itmo-closed"
	wantStatus(t, w.s.Do(t, "POST", path, nil, phone()), 200, "")
	wantCalls(t, w.b.taken(), "itmoClosed "+w.viewer.String()+" "+agentConnectionID.String())
	wantStatus(t, w.s.Do(t, "POST", path, nil), 401, "")
	for _, caller := range []apitest.With{asWeb(), asAgent(), asMcp()} {
		wantStatus(t, w.s.Do(t, "POST", path, nil, caller), 403, "")
	}

	w.b.err = apierr.UpdateRequiredf("Update the app to connect this client")
	wantStatus(t, w.s.Do(t, "POST", "/api/users/me/pair/K7Q2M9AB/open", nil, phone()), 409, "update_required")
	w.b.err = nil
	wantStatus(t, w.s.Do(t, "POST", "/api/users/me/pair/K7Q2M9AB/open?protocol=2", nil, phone()), 200, "")
	calls := w.b.taken()
	if calls[len(calls)-1] != "open "+w.viewer.String()+" K7Q2M9AB 2" {
		t.Fatalf("calls %q", calls)
	}
}

func TestSecurityCookieChangesNeedWebHeader(t *testing.T) {
	w := newWebHarness(t, agentConnectionID, "sport")
	wantStatus(t, w.s.Do(t, "POST", "/api/users/me/connections/"+agentConnectionID.String()+"/revoke", nil, cookie(webToken)),
		403, "csrf")
	wantCalls(t, w.b.taken())
}

func TestSecurityClientRoutesByClientType(t *testing.T) {
	w := newWebHarness(t, agentConnectionID, "sport")
	w.b.info, w.b.isu = agentConnection(), 970001
	for _, caller := range []apitest.With{asWeb(), asAgent(), asMcp()} {
		wantStatus(t, w.s.Do(t, "GET", "/api/client/me", nil, caller), 200, "")
	}
	wantStatus(t, w.s.Do(t, "GET", "/api/client/me", nil, phone()), 403, "access_denied")
	wantStatus(t, w.s.Do(t, "GET", "/api/client/me", nil), 401, "")
	w.b.taken()

	wantStatus(t, w.s.Do(t, "PUT", "/api/client/status", `{"itmo":"closed"}`, asMcp()), 200, "")
	wantCalls(t, w.b.taken(), "reportStatus "+agentConnectionID.String()+" closed <nil>")
	wantStatus(t, w.s.Do(t, "PUT", "/api/client/status", `{"itmo":"none"}`, asWeb()), 403, "")

	wantStatus(t, w.s.Do(t, "POST", "/api/client/pair/renew", `{"keyCommitment":"x"}`, asAgent()), 200, "")
	wantStatus(t, w.s.Do(t, "POST", "/api/client/pair/renew", `{"keyCommitment":"x"}`, phone()), 403, "")
	w.b.taken()

	wantStatus(t, w.s.Do(t, "GET", "/api/client/events", nil, asMcp()), 403, "")
	wantStatus(t, w.s.Do(t, "GET", "/api/client/events", nil, asWeb()), 403, "")
	wantCalls(t, w.b.taken())

	res := w.s.Do(t, "DELETE", "/api/client/self", nil, asWeb())
	wantStatus(t, res, 200, "")
	if set := res.Header.Values("Set-Cookie"); len(set) != 2 || !strings.HasPrefix(set[0], "iw_client=; Path=/api; Max-Age=0;") ||
		!strings.HasSuffix(set[0], cookieFlags) || !strings.HasPrefix(set[1], "iw_sso=; Path=/; Max-Age=0;") {
		t.Fatalf("cookies %q", set)
	}
	wantCalls(t, w.b.taken(), "revoke "+w.viewer.String()+" "+agentConnectionID.String())
	wantStatus(t, w.s.Do(t, "DELETE", "/api/client/self", nil, phone()), 403, "")
}

func TestSecurityJwksPublicBareCacheable(t *testing.T) {
	w := newWebHarness(t, agentConnectionID, "sport")
	w.b.keys = wire.Jwks{Keys: []wire.Jwk{{Kty: "OKP", Crv: "Ed25519", X: strings.Repeat("x", 43), Kid: "identity-1", Use: "sig", Alg: "EdDSA"}}}
	want := `{"keys":[{"kty":"OKP","crv":"Ed25519","x":"` + strings.Repeat("x", 43) + `","kid":"identity-1","use":"sig","alg":"EdDSA"}]}`
	for _, with := range [][]apitest.With{nil, {asAgent()}, {asWeb()}, {phone()}} {
		res := w.s.Do(t, "GET", "/api/pair/jwks", nil, with...)
		wantStatus(t, res, 200, "")
		if string(res.Body) != want || res.Header.Get("Cache-Control") != "public, max-age=3600" {
			t.Fatalf("jwks %s %v", res.Body, res.Header)
		}
	}
	wantStatus(t, w.s.Do(t, "POST", "/api/pair/jwks", nil), 401, "")
}

func TestSecurityConfidentialAssertionAndCodes(t *testing.T) {
	w := newWebHarness(t, agentConnectionID, "sport")
	const create = `{"kind":"CONNECT","client":"web","keyCommitment":"x","name":"Chrome, macOS","version":"abc"`
	w.b.err = apierr.InvalidClientf("Client authentication failed")
	wantStatus(t, w.s.Do(t, "POST", "/api/pair/challenges", create+`,"clientAssertion":"a.b.c"}`), 401, "invalid_client")
	wantCalls(t, w.b.taken(), "create a.b.c 192.0.2.1")
	w.b.err = apierr.IdentityUnavailablef("identity is not available")
	wantStatus(t, w.s.Do(t, "POST", "/api/pair/challenges", create+`}`), 409, "identity_unavailable")
	w.b.err = nil
	w.b.taken()

	token := "iwc_" + strings.Repeat("A", 43)
	w.b.claimed = claim{userID: w.viewer, kind: wire.PairKindConnect, token: &token, connection: serviceConnection(),
		identity: ptr("identity.jwt.x")}
	res := w.s.Do(t, "POST", "/api/pair/challenges/"+challengeID.String()+"/claim",
		`{"claimSecret":"`+sampleSecret+`","clientAssertion":"a.b.c"}`)
	wantStatus(t, res, 200, "")
	var got wire.PairingClaimResponse
	res.Data(t, &got)
	if *got.Identity != "identity.jwt.x" || *got.Token != token || !got.Connection.Identity || !got.Connection.App.Verified ||
		*got.Connection.App.ReturnURL != "https://example.com/connected" {
		t.Fatalf("claim %s", res.Body)
	}
	w.b.taken()

	wantStatus(t, w.s.Do(t, "POST", "/api/client/pair/renew", `{"keyCommitment":"x","clientAssertion":"a.b.c"}`, asAgent()), 200, "")
	wantCalls(t, w.b.taken(), "renew "+agentConnectionID.String()+" x a.b.c 192.0.2.1")
}

func TestSecurityTextsFollowAcceptLanguage(t *testing.T) {
	w := newWebHarness(t, agentConnectionID, "sport")
	w.b.preview = func(ctx context.Context) wire.PairingPreview {
		// The texts read the language this way: anything but en is the Russian fallback.
		lang := "ru"
		if languageOf(ctx) == "en" {
			lang = "en"
		}
		return wire.PairingPreview{Kind: wire.PairKindConnect, Client: wire.ClientTypeApp, Name: lang + " " + identityText(ctx).title,
			RequestedScopes: []wire.ScopeInfo{}}
	}
	open := func(with ...apitest.With) string {
		res := w.s.Do(t, "POST", "/api/users/me/pair/K7Q2M9AB/open?protocol=2", nil, append(with, phone())...)
		var p wire.PairingPreview
		res.Data(t, &p)
		return p.Name
	}
	if got := open(); got != "ru Имя и номер ИСУ" {
		t.Fatalf("no header: %s", got)
	}
	if got := open(apitest.Header("Accept-Language", "en-US,en;q=0.9")); got != "en Name and ISU number" {
		t.Fatalf("en: %s", got)
	}
	if got := open(apitest.Header("Accept-Language", "ru")); got != "ru Имя и номер ИСУ" {
		t.Fatalf("ru: %s", got)
	}
}

const ssoFlags = "; Secure; HttpOnly; SameSite=Lax"

// Only a connected browser gets iw_sso, with the header of every cookie request; the token is in the cookie alone.
func TestSecuritySSOCookieIsForTheWeb(t *testing.T) {
	w := newWebHarness(t, webConnectionID, "sport")
	w.b.sso = "iws_" + strings.Repeat("S", 43)
	path := "/api/client/sso"
	held := func(_ testing.TB, _ *apitest.Server, r *http.Request) {
		r.AddCookie(&http.Cookie{Name: auth.SSOCookieName, Value: "iws_held"})
	}

	wantStatus(t, w.s.Do(t, "POST", path, nil), 401, "unauthorized")
	for _, who := range []apitest.With{asAgent(), asMcp(), phone()} {
		wantStatus(t, w.s.Do(t, "POST", path, nil, who), 403, "")
	}
	wantStatus(t, w.s.Do(t, "POST", path, nil, cookie(webToken)), 403, "csrf")
	wantCalls(t, w.b.taken())

	res := w.s.Do(t, "POST", path, nil, asWeb(), held)
	wantStatus(t, res, 200, "")
	if set := res.Header.Values("Set-Cookie"); len(set) != 1 || !strings.HasPrefix(set[0], "iw_sso="+w.b.sso+"; Path=/; Max-Age=34560000;") ||
		!strings.HasSuffix(set[0], ssoFlags) || strings.Contains(string(res.Body), w.b.sso) {
		t.Fatalf("cookies %q, body %s", set, res.Body)
	}
	wantCalls(t, w.b.taken(), "ensureSSO "+webConnectionID.String()+" iws_held")
}
