package connections

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
)

const testAudience = "https://widgets.alllexey.dev"

var assertionNow = time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)

type usedAssertions struct {
	used     map[string]bool
	expiries []time.Time
}

func (u *usedAssertions) use(_ context.Context, clientID, jti string, expiresAt time.Time) (bool, error) {
	u.expiries = append(u.expiries, expiresAt)
	key := clientID + "\x00" + jti
	if u.used[key] {
		return false, nil
	}
	u.used[key] = true
	return true, nil
}

// assertionSpec is a client assertion of the synthetic service; nil fields are left out of the token.
type assertionSpec struct {
	jti   any
	kid   any
	key   ed25519.PrivateKey
	alg   string
	iss   any
	sub   any
	aud   any
	iat   any
	exp   any
	extra string
}

var jtiCounter int

func (s assertionSpec) sign(t testing.TB) string {
	t.Helper()
	jtiCounter++
	if s.jti == nil {
		s.jti = fmt.Sprintf("a-%d", jtiCounter)
	}
	if s.kid == nil {
		s.kid = "2026-11"
	}
	if s.key == nil {
		s.key = serviceKey
	}
	if s.alg == "" {
		s.alg = "EdDSA"
	}
	if s.iss == nil {
		s.iss = "synthetic-service"
	}
	if s.sub == nil {
		s.sub = "synthetic-service"
	}
	if s.aud == nil {
		s.aud = testAudience
	}
	if s.iat == nil {
		s.iat = assertionNow.Unix() - 10
	}
	if s.exp == nil {
		s.exp = assertionNow.Unix() + 50
	}
	header := map[string]any{"alg": s.alg, "typ": "JWT"}
	if s.kid != false {
		header["kid"] = s.kid
	}
	claims := map[string]any{"iss": s.iss, "sub": s.sub, "aud": s.aud, "jti": s.jti, "iat": s.iat, "exp": s.exp}
	if s.extra != "" {
		claims["extra"] = s.extra
	}
	token, err := signJWS(header, claims, s.key)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func newAssertions(t testing.TB) (*clientAssertions, *usedAssertions, *bytes.Buffer) {
	used := &usedAssertions{used: map[string]bool{}}
	var logs bytes.Buffer
	return &clientAssertions{
		use: used.use, audience: testAudience, clock: clock.At(assertionNow),
		log: slog.New(slog.NewTextHandler(&logs, nil)),
	}, used, &logs
}

func randomKey(t testing.TB) ed25519.PrivateKey {
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestAssertionPasses(t *testing.T) {
	a, used, _ := newAssertions(t)
	rotated := randomKey(t)
	client := serviceClient()
	client.Keys = append(client.Keys, clientKeyT{Kid: "2026-12", PublicKey: publicText(rotated)})
	ctx := context.Background()
	now := assertionNow.Unix()
	for _, spec := range []assertionSpec{
		{},
		{jti: "second", kid: "2026-12", key: rotated},
		// At the edges of the skew and the lifetime, an audience among several.
		{jti: "early", iat: now + 30, exp: now + 90},
		{jti: "late", iat: now - 90, exp: now - 30},
		{jti: "list", aud: []string{"https://other.example", testAudience}},
		{jti: strings.Repeat("x", 128)},
	} {
		token := spec.sign(t)
		if err := a.require(ctx, client, &token); err != nil {
			t.Fatalf("%+v: %v", spec.jti, err)
		}
	}
	// The id is kept until 30 seconds past the assertion's end.
	if !used.expiries[0].Equal(time.Unix(now+50+30, 0)) || len(used.used) != 6 {
		t.Fatal(used.expiries[0], len(used.used))
	}
}

func TestAssertionRejections(t *testing.T) {
	a, used, logs := newAssertions(t)
	client := serviceClient()
	ctx := context.Background()
	now := assertionNow.Unix()
	replayed := assertionSpec{jti: "replayed"}.sign(t)
	if err := a.require(ctx, client, &replayed); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	cases := map[string]*string{
		"missing":     nil,
		"malformed":   ptr("not.a.token"),
		"alg":         ptr(assertionSpec{alg: "ES256"}.sign(t)),
		"no kid":      ptr(assertionSpec{kid: false}.sign(t)),
		"unknown kid": ptr(assertionSpec{kid: "2025-01"}.sign(t)),
		"signature":   ptr(assertionSpec{key: randomKey(t)}.sign(t)),
		"signature, the right key of another kid": ptr(assertionSpec{key: randomKey(t)}.sign(t)),
		"iss":            ptr(assertionSpec{iss: "itmo-mcp"}.sign(t)),
		"sub":            ptr(assertionSpec{sub: "itmo-mcp"}.sign(t)),
		"aud":            ptr(assertionSpec{aud: "https://dev.widgets.alllexey.dev"}.sign(t)),
		"aud list":       ptr(assertionSpec{aud: []string{"https://other.example"}}.sign(t)),
		"aud number":     ptr(assertionSpec{aud: 1}.sign(t)),
		"jti empty":      ptr(assertionSpec{jti: ""}.sign(t)),
		"jti too long":   ptr(assertionSpec{jti: strings.Repeat("x", 129)}.sign(t)),
		"jti number":     ptr(assertionSpec{jti: 5}.sign(t)),
		"too long":       ptr(assertionSpec{exp: now + 61}.sign(t)),
		"exp before iat": ptr(assertionSpec{iat: now, exp: now}.sign(t)),
		"iat text":       ptr(assertionSpec{iat: "1"}.sign(t)),
		"iat fraction":   ptr(assertionSpec{iat: 1.5}.sign(t)),
		"expired":        ptr(assertionSpec{iat: now - 91, exp: now - 31}.sign(t)),
		"not yet valid":  ptr(assertionSpec{iat: now + 31, exp: now + 60}.sign(t)),
		"replayed":       &replayed,
		"too large":      ptr(assertionSpec{jti: strings.Repeat("y", 128), extra: strings.Repeat("z", 4096)}.sign(t)),
	}
	for name, token := range cases {
		err := apierr.From(a.require(ctx, client, token))
		if err.Status != http.StatusUnauthorized || err.Code != apierr.InvalidClient || err.Message != "Client authentication failed" {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if n := strings.Count(logs.String(), "client assertion rejected"); n != len(cases) {
		t.Fatalf("%d log lines", n)
	}
	for _, token := range cases {
		if token != nil {
			parts := strings.Split(*token, ".")
			if strings.Contains(logs.String(), parts[len(parts)-1]) {
				t.Fatal("a log carries a token")
			}
		}
	}
	if len(used.used) != 1 {
		t.Fatal(used.used)
	}
}

func TestAssertionPublicAndKeyless(t *testing.T) {
	a, _, _ := newAssertions(t)
	ctx := context.Background()
	if err := a.require(ctx, mcpClient(), nil); err != nil {
		t.Fatal(err)
	}
	token := assertionSpec{}.sign(t)
	if e := apierr.From(a.require(ctx, mcpClient(), &token)); e.Status != http.StatusBadRequest ||
		e.Message != "A public client sends no clientAssertion" {
		t.Fatal(e)
	}
	keyless := serviceClient()
	keyless.Keys = nil
	for _, tok := range []*string{&token, nil} {
		if e := apierr.From(a.require(ctx, keyless, tok)); e.Code != apierr.InvalidClient {
			t.Fatal(e)
		}
	}
}
