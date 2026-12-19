package connections

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// fixedKey is the Kotlin TestKeys.fixed(n): the Ed25519 key of the seed n, n+1, ..., n+31.
func fixedKey(n int) ed25519.PrivateKey {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(n + i)
	}
	return ed25519.NewKeyFromSeed(seed)
}

// pkcs8Text is the configuration form of a key: base64 of its PKCS#8 encoding.
func pkcs8Text(t testing.TB, key any) string {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

func publicText(key ed25519.PrivateKey) string { return b64(key.Public().(ed25519.PublicKey)) }

func uuidN(n int) uuid.UUID { return uuid.MustParse(fmt.Sprintf("00000000-0000-4000-8000-%012d", n)) }

type (
	wireClient   = ports.ConnectionClient
	clientGrantT = ports.ClientGrant
	clientKeyT   = ports.ClientKey
)

// The stored token hash: lowercase hex SHA-256 of the whole token, prefix included. The expected value is what
// the Kotlin BackendStartupTest writes for this token (MessageDigest SHA-256, HexFormat).
func TestTokenHash(t *testing.T) {
	token := "iwc_" + strings.Repeat("w", 43)
	if got := sha256Hex(token); got != "3b68b4cea4c4b51637d3456b1fb98e471d81a27edeeab1f7b303859a7db9787d" {
		t.Fatalf("hash %s", got)
	}
	if !secretMatches(token, sha256Hex(token)) || secretMatches(token, strings.Repeat("0", 64)) || secretMatches(token, "") {
		t.Fatal("matches")
	}
	secret := randomSecret()
	if len(secret) != 43 || !wellFormedSecret(secret) || wellFormedSecret(secret+"A") || wellFormedSecret(secret[:42]+"=") {
		t.Fatalf("secret %q", secret)
	}
	if randomSecret() == secret {
		t.Fatal("not random")
	}
}

func TestScopesStoredForm(t *testing.T) {
	if got := formatScopes([]wire.ConnectionScope{wire.ConnectionScopeScheduleWrite, wire.ConnectionScopeSport}); got != "sport,schedule:write" {
		t.Fatal(got)
	}
	got := parseScopes("sport,friends:read,unknown")
	if !slices.Equal(got, []wire.ConnectionScope{wire.ConnectionScopeSport, wire.ConnectionScopeFriendsRead}) {
		t.Fatal(got)
	}
	if len(parseScopes("")) != 0 || formatScopes(nil) != "" {
		t.Fatal("empty")
	}
	if !slices.Equal(scopeEventTypes(wire.ConnectionScopeSport), []string{wire.SportFreeSignLessonsPayloadType, wire.SportAutoSignLessonsPayloadType}) ||
		!slices.Equal(scopeEventTypes(wire.ConnectionScopeFriendsRead), []string{"FRIENDSHIP_EVENT_PAYLOAD"}) {
		t.Fatal("event types")
	}
	if !slices.Equal(scopeOrder, func() []wire.ConnectionScope {
		var out []wire.ConnectionScope
		for _, v := range wire.ConnectionScope("").EnumValues() {
			out = append(out, wire.ConnectionScope(v))
		}
		return out
	}()) {
		t.Fatal("order")
	}
}

func TestStoredNames(t *testing.T) {
	for wireName, stored := range map[wire.ClientType]string{"agent": "AGENT", "mcp": "MCP", "web": "WEB", "app": "APP"} {
		if clientName(wireName) != stored {
			t.Fatal(wireName)
		}
		if c, ok := clientOfName(stored); !ok || c != wireName {
			t.Fatal(stored)
		}
	}
	if itmoStatusName(wire.ItmoStatusOk) != "OK" || itmoStatusOfName("CLOSED") != wire.ItmoStatusClosed {
		t.Fatal("itmo status")
	}
	if id, _ := legacyClientID(wire.ClientTypeAgent); id != "itmo-widgets-agent" {
		t.Fatal(id)
	}
	if _, ok := legacyClientID(wire.ClientTypeApp); ok {
		t.Fatal("app")
	}
	if *legacyKindName("itmo-mcp") != "MCP" || legacyKindName("synthetic-service") != nil {
		t.Fatal("legacy kind")
	}
	// The requested grants as the jsonb column holds them.
	if got := formatRequested([]requestedGrant{{"widgets:sport", false}, {grantItmoRefresh, true}}); got !=
		`[{"id":"widgets:sport","required":false},{"id":"itmo:refresh:student-personal-cabinet","required":true}]` {
		t.Fatal(got)
	}
	back, err := parseRequested([]byte(`[{"id": "identity", "required": true}]`))
	if err != nil || len(back) != 1 || back[0] != (requestedGrant{"identity", true}) {
		t.Fatal(back, err)
	}
}

func TestGrants(t *testing.T) {
	for id, known := range map[string]bool{
		"widgets:sport": true, "widgets:user": true, "identity": true, "itmo:sso": true,
		"itmo:refresh:student-personal-cabinet": true, "itmo:refresh:a": true, "widgets:nope": false, "itmo:other": false,
		"itmo:refresh:": false, "itmo:refresh:UPPER": false, "itmo:refresh:" + strings.Repeat("a", 65): false,
	} {
		if isKnownGrant(id) != known {
			t.Fatal(id)
		}
	}
	if !isWidgetsGrant("identity") || isWidgetsGrant("itmo:sso") || !isItmoGrant("itmo:sso") {
		t.Fatal("kinds")
	}
	web := webClient()
	if policyViolation(web, []string{grantItmoRefresh}) != "A web client has no itmo grants" {
		t.Fatal("web")
	}
	hosted := serviceClient()
	if policyViolation(hosted, []string{grantItmoSSO}) != "itmo:sso is only for self_hosted clients" {
		t.Fatal("sso")
	}
	if policyViolation(mcpClient(), []string{grantItmoSSO}) != "" {
		t.Fatal("mcp")
	}
}

func TestCodeAndTexts(t *testing.T) {
	if !codePattern.MatchString("ABCD2345") || codePattern.MatchString("ABCD234I") || codePattern.MatchString("ABCD23450") ||
		codePattern.MatchString("abcd2345") {
		t.Fatal("code")
	}
	if !sidPattern.MatchString("a.b_c:d-1") || sidPattern.MatchString("a b") || sidPattern.MatchString(strings.Repeat("a", 65)) {
		t.Fatal("sid")
	}
	name, err := cleanText("  nas  ", 60, "name")
	if err != nil || *name != "nas" {
		t.Fatal(name, err)
	}
	if v, err := cleanText("   ", 60, "name"); err != nil || v != nil {
		t.Fatal("blank")
	}
	for _, bad := range []string{strings.Repeat("я", 61), "a\u0007b", "a\u0085b"} {
		_, err := cleanText(bad, 60, "name")
		if apierr.From(err).Message != "name must be at most 60 characters without control characters" {
			t.Fatal(bad, err)
		}
	}
	// Lengths count UTF-16 units: an emoji is two.
	if _, err := cleanText(strings.Repeat("\U0001F600", 31), 60, "name"); err == nil {
		t.Fatal("utf-16")
	}
	commitment := b64(bytesOf(32, 1))
	if b, err := decodeBytes(commitment, 32, 32, "keyCommitment"); err != nil || len(b) != 32 {
		t.Fatal(err)
	}
	for value, message := range map[string]string{
		commitment + "=":        "keyCommitment is not base64url",
		"a+b":                   "keyCommitment is not base64url",
		"A":                     "keyCommitment is not base64url",
		b64(bytesOf(31, 1)):     "keyCommitment must be 32 to 32 bytes",
		strings.Repeat("A", 44): "keyCommitment is not base64url",
	} {
		_, err := decodeBytes(value, 32, 32, "keyCommitment")
		if apierr.From(err).Message != message {
			t.Fatal(value, err)
		}
	}
}

func bytesOf(n int, v byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = v
	}
	return b
}

// The route policy matrix of the Kotlin ConnectionRoutePolicyTest.
func TestRoutePolicy(t *testing.T) {
	cases := `agent | GET | /api/client/me | schedule:write | true
mcp | GET | /api/client/me | links:read | true
web | GET | /api/client/me | user | true
agent | GET | /api/client/events | friends:read | true
mcp | GET | /api/client/events | links:read | false
web | GET | /api/client/events | user | false
agent | PUT | /api/client/status | sport | true
mcp | PUT | /api/client/status | reviews:read | true
web | PUT | /api/client/status | user | false
agent | POST | /api/client/pair/renew | sport | true
web | POST | /api/client/pair/renew | user | true
agent | DELETE | /api/client/self | sport | true
web | DELETE | /api/client/self | user | true
agent | POST | /api/client/self | sport | false
agent | GET | /api/app/version-info | sport | true
agent | GET | /api/sport/free-sign/entry/my | sport | true
agent | POST | /api/sport/auto-sign/lesson/42/cancel | sport | true
agent | POST | /api/sport/free-sign/lesson/42/mark-satisfied | sport | true
agent | POST | /api/sport/sign/sync | sport | true
agent | POST | /api/client/sport/attempts/rejected | sport | true
agent | POST | /api/client/sport/attempts/rejected | sport:queue | false
mcp | POST | /api/client/sport/attempts/rejected | sport | false
web | POST | /api/client/sport/attempts/rejected | user | false
agent | POST | /api/schedule/lessons/sync | schedule:write | true
agent | GET | /api/friends | friends:read | true
agent | GET | /api/friends | sport | false
agent | GET | /api/schedule/friends | friends:read | false
agent | GET | /api/schedule/friends | schedule:write | false
mcp | GET | /api/schedule/friends | friends:read | false
web | GET | /api/schedule/friends | user | true
agent | GET | /api/sport/free-sign/entry/my | friends:read | false
agent | POST | /api/schedule/lessons/sync | sport | false
agent | POST | /api/sport/free-sign/entry/create | sport | false
agent | POST | /api/sport/free-sign/lesson/x/cancel | sport | false
agent | GET | /api/sport/free-sign/entry/my/ | sport | false
mcp | GET | /api/teachers/123/reviews | reviews:read | true
mcp | GET | /api/teachers/summary-levels | reviews:read | true
mcp | GET | /api/teachers/123/reviews | links:read | false
mcp | PUT | /api/teachers/123/reviews/mine | reviews:read | false
mcp | GET | /api/teachers/123/reviews/hints | reviews:read | false
mcp | GET | /api/subjects/77/links | links:read | true
mcp | PUT | /api/links/7c9e | links:read | false
mcp | POST | /api/links/match | links:read | false
agent | POST | /api/links/match | links:read | false
web | POST | /api/links/match | user | true
web | GET | /api/sheets/connections | user | false
web | HEAD | /api/sheets/connections | user | false
web | PUT | /api/sheets/connections/77/2026-1 | user | false
web | DELETE | /api/sheets/connections/77/2026-1 | user | false
agent | GET | /api/sheets/connections | links:read | false
mcp | GET | /api/sheets/connections | links:read | false
mcp | GET | /api/sport/auto-sign/limits | sport:queue | true
mcp | POST | /api/sport/free-sign/entry/create | sport:queue | true
mcp | POST | /api/sport/auto-sign/entry/create | sport:queue | true
mcp | GET | /api/sport/auto-sign/entry/my | sport:queue | true
mcp | POST | /api/sport/auto-sign/entry/9/cancel | sport:queue | true
mcp | POST | /api/sport/free-sign/lesson/42/mark-satisfied | sport:queue | false
mcp | POST | /api/sport/sign/sync | sport:queue | false
mcp | POST | /api/sport/free-sign/entry/create | links:read | false
agent | GET | /api/users/me/devices | sport | false
mcp | POST | /api/users/me/connections/7c9e/revoke | links:read | false
agent | DELETE | /api/users/me | sport | false
agent | GET | /api/admin/users | sport | false
mcp | GET | /api/moderation/cases | reviews:read | false
web | GET | /api/users/me/devices | user | true
web | PUT | /api/users/me/connections/7c9e/scopes | user | true
web | POST | /api/users/me/connections/7c9e/revoke | user | true
web | POST | /api/users/me/installs/7c9e/sign-out | user | true
web | GET | /api/admin/users | user | true
web | GET | /api/moderation/cases | user | true
web | DELETE | /api/users/me | user | true
web | GET | /api/sport/free-sign/entry/my | user | true
web | POST | /api/users/me/connections/7c9e/itmo-ended | user | false
web | POST | /api/users/me/connections/7c9e/itmo-closed | user | false
app | GET | /api/client/me | links:read | true
app | POST | /api/client/pair/renew | links:read | true
app | GET | /api/subjects/42/links | links:read | true
app | PUT | /api/client/status | links:read | false
app | GET | /api/client/events | links:read | false
app | POST | /api/users/me/connections/7c9e/itmo-closed | user | false
web | POST | /api/users/me/pair/ABCD2345/open | user | false
web | POST | /api/users/me/pair/7c9e/approve | user | false
web | PUT | /api/users/me/consent | user | false
web | PUT | /api/users/me/id-token | user | false
web | POST | /api/device/register-device | user | false
web | DELETE | /api/device/current | user | false
web | POST | /api/sport/attempts/report | user | false
agent | POST | /api/sport/attempts/report | sport | false
mcp | POST | /api/sport/attempts/report | sport:queue | false`
	for _, line := range strings.Split(cases, "\n") {
		f := strings.Split(line, "|")
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		scope, _ := scopeOf(f[3])
		got := permitted(wire.ClientType(f[0]), []wire.ConnectionScope{scope}, f[1], f[2]) != nil
		if got != (f[4] == "true") {
			t.Errorf("%s: got %v", line, got)
		}
	}
}

func TestScopeTexts(t *testing.T) {
	ru := context.Background()
	for _, s := range scopeOrder {
		info := scopeInfo(ru, s)
		if info.ID != s || info.Title == "" || info.Description == "" {
			t.Fatal(s)
		}
	}
	if scopeInfo(ru, wire.ConnectionScopeSport).Title != "Запись на физкультуру" {
		t.Fatal("sport")
	}
	for header, want := range map[string]scopeText{
		"": russianIdentity, "ru": russianIdentity, "de-DE": russianIdentity, "*": russianIdentity,
		"en": englishIdentity, "en-US,en;q=0.9": englishIdentity, "ru;q=0.5, en;q=0.8": englishIdentity,
		"en;q=0.5, ru;q=0.8": russianIdentity, "EN-gb": englishIdentity, "en;q=0": russianIdentity,
	} {
		ctx := context.WithValue(ru, languageKey{}, preferredLanguage(header))
		if identityText(ctx) != want {
			t.Errorf("%q", header)
		}
		for _, sc := range scopeOrder {
			if isWatch(sc) {
				info := scopeInfo(ctx, sc)
				if info.Title == "" || info.Description == "" || (info == scopeInfo(ru, sc)) != (want == russianIdentity) {
					t.Fatalf("%q %s: missing translation or wrong fallback", header, sc)
				}
			}
		}
		// Earlier scopes still use the Russian fallback.
		if scopeInfo(ctx, wire.ConnectionScopeLinksRead) != scopeInfo(ru, wire.ConnectionScopeLinksRead) {
			t.Errorf("%q scopes", header)
		}
	}
}

// RFC 8032 test vector 1, through the PKCS#8 form the configuration carries.
func TestIdentityKeyParsing(t *testing.T) {
	seed, _ := hex.DecodeString("9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60")
	prefix, _ := hex.DecodeString("302e020100300506032b657004220420")
	cfg := config.Connections{IdentityPrivateKey: base64.StdEncoding.EncodeToString(append(prefix, seed...))}
	key, err := cfg.IdentityKey()
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(key.Public().(ed25519.PublicKey)); got != "d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a" {
		t.Fatal(got)
	}
	// PEM armour and line breaks are ignored.
	text := pkcs8Text(t, fixedKey(5))
	var pem strings.Builder
	pem.WriteString("-----BEGIN PRIVATE KEY-----\n")
	for i := 0; i < len(text); i += 40 {
		pem.WriteString(text[i:min(i+40, len(text))] + "\n")
	}
	pem.WriteString("-----END PRIVATE KEY-----\n")
	if key, err := (config.Connections{IdentityPrivateKey: pem.String()}).IdentityKey(); err != nil || !key.Equal(fixedKey(5)) {
		t.Fatal(err)
	}
	for _, blank := range []string{"", "  "} {
		if key, err := (config.Connections{IdentityPrivateKey: blank}).IdentityKey(); key != nil || err != nil {
			t.Fatal("blank")
		}
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"not base64!", base64.StdEncoding.EncodeToString(make([]byte, 48)), pkcs8Text(t, rsaKey)} {
		_, err := (config.Connections{IdentityPrivateKey: bad}).IdentityKey()
		if err == nil || strings.Contains(err.Error(), bad) {
			t.Fatalf("%v", err)
		}
	}
}

// The identity JWT of the contract fixture claimPairChallengeIdentity, signed with TestKeys.fixed(2): Ed25519 is
// deterministic, so the token is byte for byte the Kotlin one.
func TestIdentityTokenPinned(t *testing.T) {
	now := time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC)
	tokens := newIdentityTokens(fixedKey(2), "identity-1", "https://widgets.alllexey.dev", clock.At(now))
	name := "Студент Тестовый"
	token, err := tokens.issue("synthetic-service", 100001, &name, uuidN(604), uuidN(801))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Data struct {
			Identity string `json:"identity"`
		} `json:"data"`
	}
	if err := json.Unmarshal(contract.Read(t, "http/connections/claimPairChallengeIdentity.json"), &fixture); err != nil {
		t.Fatal(err)
	}
	if token != fixture.Data.Identity {
		t.Fatalf("token\n%s\nwant\n%s", token, fixture.Data.Identity)
	}
	parsed := parseJWS(token, 4096)
	if parsed == nil || !parsed.verifiedBy(fixedKey(2).Public().(ed25519.PublicKey)) {
		t.Fatal("verify")
	}
	nameless, _ := tokens.issue("synthetic-service", 100001, nil, uuidN(604), uuidN(801))
	if _, has := parseJWS(nameless, 4096).claims["name"]; has {
		t.Fatal("name")
	}
	// The JWKS of that key.
	b, _ := jsonx.Marshal(tokens.jwks)
	if err := contract.Equal(contract.Read(t, "http/connections/pairJwks.json"), b); err != nil {
		t.Fatal(err)
	}
	empty := newIdentityTokens(nil, "identity-1", "https://widgets.alllexey.dev", clock.At(now))
	if b, _ := jsonx.Marshal(empty.jwks); string(b) != `{"keys":[]}` || empty.available() {
		t.Fatal(string(b))
	}
}

func TestParseJWS(t *testing.T) {
	key := fixedKey(9)
	token, err := signJWS(map[string]string{"alg": "EdDSA"}, map[string]string{"sub": "x"}, key)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(token, ".")
	if parseJWS(token, len(token)-1) != nil || parseJWS(token, len(token)) == nil {
		t.Fatal("length")
	}
	for _, bad := range []string{
		"", "a.b", parts[0] + "." + parts[1], token + ".x", parts[0] + "=." + parts[1] + "." + parts[2],
		parts[0] + "." + b64([]byte("[1]")) + "." + parts[2], parts[0] + "." + b64([]byte("not json")) + "." + parts[2],
		parts[0] + "." + parts[1] + "." + b64(make([]byte, 63)),
	} {
		if parseJWS(bad, 4096) != nil {
			t.Fatal(bad)
		}
	}
	tampered := parts[0] + "." + b64([]byte(`{"sub":"y"}`)) + "." + parts[2]
	if parseJWS(tampered, 4096).verifiedBy(key.Public().(ed25519.PublicKey)) {
		t.Fatal("tampered")
	}
	if _, ok := publicKeyOf(b64(make([]byte, 31))); ok {
		t.Fatal("short key")
	}
	if _, ok := unb64("AA=="); ok {
		t.Fatal("padding")
	}
}

// Test registry entries: the V39 seeds and the synthetic confidential service of the Kotlin TestClients.

func agentClient() *wireClient {
	return &wireClient{
		ID: "itmo-widgets-agent", Kind: wire.ClientTypeAgent, Name: "ITMO.Widgets agent", Deployment: wire.ClientDeploymentSelfHosted,
		Auth: wire.ClientAuthPublic, Status: wire.ClientStatusActive,
		Grants: []clientGrantT{
			{ID: "widgets:sport", RequestedByDefault: true},
			{ID: "widgets:friends:read"},
			{ID: "widgets:schedule:write"},
			{ID: grantItmoRefresh, Required: true, RequestedByDefault: true, Purpose: ptr("чтобы записывать вас на физкультуру")},
		},
	}
}

func mcpClient() *wireClient {
	return &wireClient{
		ID: "itmo-mcp", Kind: wire.ClientTypeMcp, Name: "ITMO MCP", Deployment: wire.ClientDeploymentSelfHosted,
		Auth: wire.ClientAuthPublic, Status: wire.ClientStatusActive,
		Grants: []clientGrantT{
			{ID: "widgets:reviews:read", RequestedByDefault: true},
			{ID: "widgets:links:read", RequestedByDefault: true},
			{ID: "widgets:sport:queue"},
			{ID: grantItmoRefresh, RequestedByDefault: true, Purpose: ptr("чтобы ИИ-ассистент видел ваше расписание, зачётку и заявки")},
			{ID: grantItmoSSO, Purpose: ptr("чтобы ИИ-ассистент видел баллы БАРС и входил в другие сервисы ИТМО")},
		},
	}
}

func webClient() *wireClient {
	return &wireClient{
		ID: "web", Kind: wire.ClientTypeWeb, Name: "ITMO.Widgets в браузере", Deployment: wire.ClientDeploymentHosted,
		Auth: wire.ClientAuthPublic, Status: wire.ClientStatusActive,
		Grants: []clientGrantT{{ID: "widgets:user", Required: true, RequestedByDefault: true}},
	}
}

// serviceKey is the key the synthetic service signs with: TestKeys.fixed(1).
var serviceKey = fixedKey(1)

func serviceClient() *wireClient {
	return &wireClient{
		ID: "synthetic-service", Kind: wire.ClientTypeApp, Name: "Synthetic service", Homepage: ptr("https://example.com"),
		Deployment: wire.ClientDeploymentHosted, Auth: wire.ClientAuthConfidential, Status: wire.ClientStatusActive,
		Grants: []clientGrantT{
			{ID: "widgets:links:read"},
			{ID: grantIdentity, Required: true, RequestedByDefault: true, Purpose: ptr("чтобы узнать вас без пароля")},
			{ID: "itmo:refresh:student-personal-cabinet-dev", RequestedByDefault: true, Purpose: ptr("чтобы показывать расписание из тестового My ITMO")},
		},
		ReturnURL: ptr("https://example.com/connected"),
		Keys:      []clientKeyT{{Kid: "2026-11", PublicKey: publicText(serviceKey)}},
	}
}

func ptr[T any](v T) *T { return &v }
