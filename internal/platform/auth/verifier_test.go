package auth

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestVerifierAcceptsAValidAccessToken(t *testing.T) {
	r := newRealm(t, "enforce")
	authTime := time.Now().Add(-time.Hour).Unix()
	tok, err := r.verifier.VerifyAccessToken(context.Background(), r.token(t, map[string]any{"auth_time": authTime}))
	if err != nil {
		t.Fatal(err)
	}
	if tok.ISU == nil || *tok.ISU != testISU || tok.SID == nil || *tok.SID != "phone-session" ||
		tok.AZP == nil || *tok.AZP != testClient || tok.Typ == nil || *tok.Typ != "Bearer" {
		t.Fatalf("%+v", tok)
	}
	if tok.AuthTime == nil || !tok.AuthTime.Equal(time.Unix(authTime, 0)) || tok.AuthTime.Location() != time.UTC {
		t.Errorf("auth_time %v", tok.AuthTime)
	}
	if tok.Claims["iss"] != testIssuer {
		t.Errorf("claims %v", tok.Claims)
	}
}

func TestVerifierTimeClaimsWithTheLeeway(t *testing.T) {
	r := newRealm(t, "log")
	now := time.Now()
	ctx := context.Background()
	for _, c := range []struct {
		name string
		edit map[string]any
		ok   bool
		kind string
	}{
		{"expired beyond the leeway", map[string]any{"exp": now.Add(-2 * time.Minute).Unix()}, false, "expired"},
		{"expired within the leeway", map[string]any{"exp": now.Add(-30 * time.Second).Unix()}, true, ""},
		{"nbf in the future beyond the leeway", map[string]any{"nbf": now.Add(2 * time.Minute).Unix()}, false, "not valid yet"},
		{"nbf in the future within the leeway", map[string]any{"nbf": now.Add(30 * time.Second).Unix()}, true, ""},
		{"iat in the future beyond the leeway", map[string]any{"iat": now.Add(2 * time.Minute).Unix()}, false, "not valid yet"},
		{"iat in the future within the leeway", map[string]any{"iat": now.Add(30 * time.Second).Unix()}, true, ""},
		{"nbf in the past", map[string]any{"nbf": now.Add(-time.Hour).Unix()}, true, ""},
		// java-jwt checks exp, nbf and iat only when present.
		{"no exp", map[string]any{"exp": nil}, true, ""},
		{"no iat", map[string]any{"iat": nil}, true, ""},
		{"exp as a string", map[string]any{"exp": "tomorrow"}, false, ""},
	} {
		_, err := r.verifier.VerifyAccessToken(ctx, r.token(t, c.edit))
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if c.kind != "" && Describe(err) != c.kind {
			t.Errorf("%s: described %q (%v)", c.name, Describe(err), err)
		}
	}
}

func TestVerifierRejectsForeignTokens(t *testing.T) {
	r := newRealm(t, "log")
	ctx := context.Background()
	der, err := x509.MarshalPKIXPublicKey(&r.key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	hs := func(secret []byte) string {
		tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims(nil))
		tok.Header["kid"] = testKid
		s, err := tok.SignedString(secret)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	none := func() string {
		tok := jwt.NewWithClaims(jwt.SigningMethodNone, claims(nil))
		tok.Header["kid"] = testKid
		s, err := tok.SignedString(jwt.UnsafeAllowNoneSignatureType)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	rs512 := func() string {
		tok := jwt.NewWithClaims(jwt.SigningMethodRS512, claims(nil))
		tok.Header["kid"] = testKid
		s, err := tok.SignedString(r.key)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	good := r.token(t, nil)
	parts := strings.Split(good, ".")
	for _, c := range []struct {
		name, raw, kind string
	}{
		{"wrong issuer", r.token(t, map[string]any{"iss": "https://id.itmo.example/auth/realms/other"}), "wrong issuer"},
		{"no issuer", r.token(t, map[string]any{"iss": nil}), ""},
		{"HS256 with the public key as the secret", hs(pemKey), "bad signature or algorithm"},
		{"HS256 with the DER key as the secret", hs(der), "bad signature or algorithm"},
		{"alg none", none(), "bad signature or algorithm"},
		{"RS512", rs512(), "bad signature or algorithm"},
		{"signed by another key under the realm's kid", sign(t, r.rogue, testKid, claims(nil)), "bad signature or algorithm"},
		{"tampered payload", parts[0] + "." + strings.TrimRight(parts[1], "A") + "B." + parts[2], ""},
		{"unknown kid", sign(t, r.key, "made-up", claims(nil)), "unknown key id"},
		{"malformed", "not-a-jwt", "malformed"},
		{"two parts", parts[0] + "." + parts[1], "malformed"},
		{"empty", "", "malformed"},
	} {
		if _, err := r.verifier.VerifyAndDecode(ctx, c.raw); err == nil {
			t.Errorf("%s: accepted", c.name)
		} else if c.kind != "" && Describe(err) != c.kind {
			t.Errorf("%s: described %q (%v)", c.name, Describe(err), err)
		}
	}
	// A token without kid is checked against the only key of a one-key set.
	if _, err := r.verifier.VerifyAccessToken(ctx, sign(t, r.key, "", claims(nil))); err != nil {
		t.Errorf("no kid, one key: %v", err)
	}
}

func TestVerifierTokenType(t *testing.T) {
	r := newRealm(t, "log")
	ctx := context.Background()
	for _, c := range []struct {
		name   string
		typ    any
		access bool
	}{
		{"Bearer", "Bearer", true},
		{"bearer in another case", "bEaReR", true},
		{"an ID token", "ID", false},
		{"no typ", nil, false},
		{"typ not a string", 1, false},
		{"Refresh", "Refresh", false},
	} {
		raw := r.token(t, map[string]any{"typ": c.typ})
		_, err := r.verifier.VerifyAccessToken(ctx, raw)
		if (err == nil) != c.access {
			t.Errorf("%s: access token check %v", c.name, err)
		}
		if !c.access && (!errors.Is(err, ErrNotAccessToken) || Describe(err) != "not an access token") {
			t.Errorf("%s: %v", c.name, err)
		}
		if tok, err := r.verifier.VerifyAndDecode(ctx, raw); err != nil || tok.ISU == nil {
			t.Errorf("%s: VerifyAndDecode %v", c.name, err)
		}
	}
	// The policy counts only access tokens.
	drained := r.policy.DrainCounts()
	if len(drained) != 1 || drained[0] != (ClientCount{testClient, 2}) {
		t.Errorf("counts %v", drained)
	}
}

func TestVerifierReadsClaimsOfTheirJSONType(t *testing.T) {
	r := newRealm(t, "log")
	ctx := context.Background()
	intPtr := func(v int) *int { return &v }
	for _, c := range []struct {
		name string
		isu  any
		want *int
	}{
		{"an integer", 409100, intPtr(409100)},
		{"the largest int32", math.MaxInt32, intPtr(math.MaxInt32)},
		{"the smallest int32", math.MinInt32, intPtr(math.MinInt32)},
		{"over 32 bits", int64(1)<<32 + 5, nil},
		{"one over int32", int64(math.MaxInt32) + 1, nil},
		{"over 64 bits", json.Number("18446744073709551621"), nil},
		{"a fraction", 409100.5, nil},
		{"an integral number with a fraction part", json.Number("409100.0"), nil},
		{"an exponent", json.Number("4091e2"), nil},
		{"a string", "409100", nil},
		{"a boolean", true, nil},
		{"missing", nil, nil},
	} {
		tok, err := r.verifier.VerifyAccessToken(ctx, r.token(t, map[string]any{"isu": c.isu}))
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if (tok.ISU == nil) != (c.want == nil) || (tok.ISU != nil && *tok.ISU != *c.want) {
			t.Errorf("%s: isu %v", c.name, tok.ISU)
		}
	}

	tok, err := r.verifier.VerifyAccessToken(ctx, r.token(t, map[string]any{"auth_time": nil, "sid": 5}))
	if err != nil || tok.AuthTime != nil || tok.SID != nil {
		t.Errorf("no auth_time, numeric sid: %v %+v", err, tok)
	}
	tok, err = r.verifier.VerifyAccessToken(ctx, r.token(t, map[string]any{"auth_time": "yesterday"}))
	if err != nil || tok.AuthTime != nil {
		t.Errorf("auth_time as a string: %v %+v", err, tok)
	}
	tok, err = r.verifier.VerifyAccessToken(ctx, r.token(t, map[string]any{"auth_time": 1767225600.5}))
	if err != nil || tok.AuthTime != nil {
		t.Errorf("auth_time with a fraction: %v %+v", err, tok)
	}
}

func TestVerifierClientPolicy(t *testing.T) {
	ctx := context.Background()
	enforce := newRealm(t, "enforce")
	for _, c := range []struct {
		name string
		azp  any
		ok   bool
	}{
		{"the app", testClient, true},
		{"another client", "synthetic-other-client", false},
		{"no client", nil, false},
		{"an empty client", "", false},
	} {
		_, err := enforce.verifier.VerifyAccessToken(ctx, enforce.token(t, map[string]any{"azp": c.azp}))
		if (err == nil) != c.ok || (!c.ok && !errors.Is(err, ErrClientNotAllowed)) {
			t.Errorf("enforce, %s: %v", c.name, err)
		}
	}
	logMode := newRealm(t, "log")
	for _, azp := range []any{"synthetic-other-client", nil} {
		if _, err := logMode.verifier.VerifyAccessToken(ctx, logMode.token(t, map[string]any{"azp": azp})); err != nil {
			t.Errorf("log, %v: %v", azp, err)
		}
	}
	// VerifyAndDecode is not about clients.
	if _, err := enforce.verifier.VerifyAndDecode(ctx, enforce.token(t, map[string]any{"azp": "x"})); err != nil {
		t.Errorf("VerifyAndDecode with another client: %v", err)
	}
}

func TestVerifierWithAnUnreachableKeySet(t *testing.T) {
	r := newRealm(t, "log")
	r.jwks.Close()
	_, err := r.verifier.VerifyAccessToken(context.Background(), r.token(t, nil))
	if Describe(err) != "key set unreachable" {
		t.Errorf("%v", err)
	}
}

func TestClientPolicyCounts(t *testing.T) {
	str := func(s string) *string { return &s }
	p, err := NewClientPolicy([]string{"student-personal-cabinet, student-personal-cabinet-dev"}, "log")
	if err != nil {
		t.Fatal(err)
	}
	for _, azp := range []*string{str(testClient), str(testClient), str("student-personal-cabinet-dev"), str("synthetic-other-client"), nil, str("  ")} {
		if err := p.Check(azp); err != nil {
			t.Errorf("log mode rejected %v", azp)
		}
	}
	want := []ClientCount{{ClientNone, 2}, {testClient, 2}, {"student-personal-cabinet-dev", 1}, {"synthetic-other-client", 1}}
	if got := p.DrainCounts(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("drained %v, want %v", got, want)
	}
	if got := p.DrainCounts(); len(got) != 0 {
		t.Errorf("draining does not restart: %v", got)
	}
	p.Check(str(testClient))
	if got := p.DrainCounts(); len(got) != 1 || got[0] != (ClientCount{testClient, 1}) {
		t.Errorf("after a restart: %v", got)
	}
}

func TestClientPolicyEnforce(t *testing.T) {
	str := func(s string) *string { return &s }
	p, err := NewClientPolicy([]string{"student-personal-cabinet", " student-personal-cabinet-dev ", ""}, " Enforce ")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		azp *string
		ok  bool
	}{
		{str(testClient), true},
		{str("student-personal-cabinet-dev"), true},
		{str("synthetic-other-client"), false},
		{nil, false},
		{str(""), false},
		{str(" student-personal-cabinet"), false}, // the token's value is compared as it is
	} {
		if err := p.Check(c.azp); (err == nil) != c.ok {
			t.Errorf("%v: %v", c.azp, err)
		}
	}
	// Rejected clients are counted too.
	if got := fmt.Sprint(p.DrainCounts()); got != "[{ student-personal-cabinet 1} {(none) 2} {student-personal-cabinet 1} {student-personal-cabinet-dev 1} {synthetic-other-client 1}]" {
		t.Errorf("drained %s", got)
	}
}

func TestClientPolicyBoundsItsLabels(t *testing.T) {
	str := func(s string) *string { return &s }
	p, _ := NewClientPolicy(nil, "log")
	for i := 1; i <= 40; i++ {
		p.Check(str(fmt.Sprintf("synthetic-client-%d", i)))
	}
	drained := p.DrainCounts()
	var total int64
	var other int64
	for _, c := range drained {
		total += c.Count
		if c.Client == ClientOther {
			other = c.Count
		}
	}
	if total != 40 || len(drained) != 33 || other != 8 {
		t.Errorf("total %d, %d labels, other %d", total, len(drained), other)
	}
	// Known labels keep counting past the cap; new ones still go to (other).
	p.Check(str("synthetic-client-1"))
	p.Check(str("synthetic-client-99"))
	if got := fmt.Sprint(p.DrainCounts()); got != "[{(other) 1} {synthetic-client-1 1}]" {
		t.Errorf("after the cap: %s", got)
	}

	long := strings.Repeat("a", 70)
	q, _ := NewClientPolicy(nil, "log")
	q.Check(str(long))
	q.Check(str(strings.Repeat("a", 64) + "b"))
	if got := q.DrainCounts(); len(got) != 1 || got[0] != (ClientCount{strings.Repeat("a", 64), 2}) {
		t.Errorf("long labels: %v", got)
	}
}

func TestClientPolicyMode(t *testing.T) {
	for _, mode := range []string{"log", "LOG", "enforce", " Enforce "} {
		if _, err := NewClientPolicy(nil, mode); err != nil {
			t.Errorf("%q: %v", mode, err)
		}
	}
	_, err := NewClientPolicy(nil, "warn")
	if err == nil || err.Error() != "id.itmo.azp-mode must be log or enforce, was 'warn'" {
		t.Errorf("warn: %v", err)
	}
	if _, err := NewClientPolicy(nil, ""); err == nil {
		t.Error("an empty mode is accepted")
	}
}

func TestClientPolicyLogLine(t *testing.T) {
	str := func(s string) *string { return &s }
	p, _ := NewClientPolicy([]string{testClient}, "log")
	log, sink := newLog()
	p.LogCounts(log)
	if len(sink.all()) != 0 {
		t.Fatalf("a line without tokens: %v", sink.all())
	}
	for range 3 {
		p.Check(str(testClient))
	}
	p.Check(str("student-personal-cabinet-dev"))
	p.LogCounts(log)
	p.LogCounts(log)
	lines := sink.all()
	if len(lines) != 1 || lines[0] != "INFO azp counts: {student-personal-cabinet: 3, student-personal-cabinet-dev: 1}" {
		t.Errorf("%q", lines)
	}
	if LogCountsCron != "0 0 * * * *" {
		t.Error(LogCountsCron)
	}
}
