package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	testIssuer = "https://id.itmo.example/auth/realms/itmo"
	testClient = "student-personal-cabinet"
	testISU    = 970001
	testKid    = "synthetic-kid"
)

var (
	keyOnce            sync.Once
	signingKey, rogueK *rsa.PrivateKey
)

// keys are two RSA keys generated once per test process: the realm's and an attacker's.
func keys(t testing.TB) (*rsa.PrivateKey, *rsa.PrivateKey) {
	t.Helper()
	keyOnce.Do(func() {
		var err error
		if signingKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
		if rogueK, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
	})
	return signingKey, rogueK
}

// jwkOf is the public JWK of key under kid.
func jwkOf(kid string, key *rsa.PublicKey) map[string]any {
	return map[string]any{
		"kty": "RSA", "kid": kid, "use": "sig", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}
}

// jwksServer serves a JWKS document that a test may replace, counting the fetches. It stands in for ITMO.ID.
type jwksServer struct {
	*httptest.Server
	mu     sync.Mutex
	body   string
	status int
	hits   atomic.Int32
	gate   chan struct{} // when set, each fetch waits for it
}

func newJWKS(t *testing.T, keys ...map[string]any) *jwksServer {
	t.Helper()
	s := &jwksServer{status: http.StatusOK}
	s.setKeys(keys...)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.hits.Add(1)
		s.mu.Lock()
		body, status, gate := s.body, s.status, s.gate
		s.mu.Unlock()
		if gate != nil {
			<-gate
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *jwksServer) setKeys(keys ...map[string]any) {
	if keys == nil {
		keys = []map[string]any{}
	}
	b, err := json.Marshal(map[string]any{"keys": keys})
	if err != nil {
		panic(err)
	}
	s.setBody(http.StatusOK, string(b))
}

func (s *jwksServer) setBody(status int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status, s.body = status, body
}

func (s *jwksServer) fetches() int { return int(s.hits.Load()) }

// claims is a valid ITMO.ID access token's payload; edit sets or (with a nil value) deletes members.
func claims(edit map[string]any) jwt.MapClaims {
	now := time.Now()
	c := jwt.MapClaims{
		"iss":       testIssuer,
		"exp":       now.Add(5 * time.Minute).Unix(),
		"iat":       now.Unix(),
		"auth_time": now.Add(-time.Hour).Unix(),
		"typ":       "Bearer",
		"azp":       testClient,
		"isu":       testISU,
		"sid":       "phone-session",
	}
	for k, v := range edit {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	return c
}

// sign is an RS256 token with the kid header; an empty kid leaves the header out.
func sign(t testing.TB, key *rsa.PrivateKey, kid string, c jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
	if kid != "" {
		tok.Header["kid"] = kid
	}
	s, err := tok.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// realm is a verifier of testIssuer whose key set is served by a jwksServer holding the signing key.
type realm struct {
	jwks     *jwksServer
	keys     *KeySet
	policy   *ClientPolicy
	verifier *Verifier
	key      *rsa.PrivateKey
	rogue    *rsa.PrivateKey
}

func newRealm(t *testing.T, mode string) *realm {
	t.Helper()
	key, rogue := keys(t)
	srv := newJWKS(t, jwkOf(testKid, &key.PublicKey))
	ks := NewKeySet(srv.URL, srv.Client())
	policy, err := NewClientPolicy([]string{testClient}, mode)
	if err != nil {
		t.Fatal(err)
	}
	return &realm{jwks: srv, keys: ks, policy: policy, verifier: NewVerifier(ks, testIssuer, policy), key: key, rogue: rogue}
}

// token is a valid access token of the realm with the edits applied.
func (r *realm) token(t testing.TB, edit map[string]any) string {
	t.Helper()
	return sign(t, r.key, testKid, claims(edit))
}

// logSink keeps every log line as "LEVEL message key=value ...".
type logSink struct {
	mu    sync.Mutex
	lines []string
}

func (s *logSink) Enabled(context.Context, slog.Level) bool { return true }

func (s *logSink) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Level.String() + " " + r.Message)
	r.Attrs(func(a slog.Attr) bool {
		fmt.Fprintf(&b, " %s=%v", a.Key, a.Value)
		return true
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lines = append(s.lines, b.String())
	return nil
}

func (s *logSink) WithAttrs([]slog.Attr) slog.Handler { return s }
func (s *logSink) WithGroup(string) slog.Handler      { return s }

func (s *logSink) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.lines...)
}

func newLog() (*slog.Logger, *logSink) {
	sink := &logSink{}
	return slog.New(sink), sink
}
