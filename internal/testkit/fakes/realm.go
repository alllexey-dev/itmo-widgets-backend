package fakes

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// The realm's fixed values. The issuer is not ITMO.ID's, so a token of the fake realm can never pass production
// verification.
const (
	RealmIssuer = "https://id.itmo.example/auth/realms/itmo"
	RealmClient = "student-personal-cabinet"
	RealmKeyID  = "fake-realm-key"
)

var (
	keyOnce sync.Once
	key     *rsa.PrivateKey
)

func signingKey() *rsa.PrivateKey {
	keyOnce.Do(func() {
		var err error
		if key, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
	})
	return key
}

// Realm is a fake ITMO.ID realm: its JWKS is served by an httptest server for the test's lifetime.
type Realm struct {
	// JWKSURL is where the key set is served; point config.ItmoID.JWKSURL at it.
	JWKSURL string
	// Client fetches the key set (the httptest server's client).
	Client *http.Client

	key *rsa.PrivateKey
}

// NewRealm starts the JWKS server of a fake realm.
func NewRealm(t testing.TB) *Realm {
	t.Helper()
	k := signingKey()
	doc, err := json.Marshal(map[string]any{"keys": []map[string]any{{
		"kty": "RSA", "kid": RealmKeyID, "use": "sig", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(k.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes()),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(doc)
	}))
	t.Cleanup(srv.Close)
	return &Realm{JWKSURL: srv.URL, Client: srv.Client(), key: k}
}

// Claims are the payload of a valid access token of the realm for isu, with session sid: typ Bearer, the allowed
// client, five minutes to live, signed in an hour ago.
func Claims(isu int, sid string) jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{
		"iss":       RealmIssuer,
		"exp":       now.Add(5 * time.Minute).Unix(),
		"iat":       now.Unix(),
		"auth_time": now.Add(-time.Hour).Unix(),
		"typ":       "Bearer",
		"azp":       RealmClient,
		"isu":       isu,
		"sid":       sid,
	}
}

// Sign is an RS256 token of the realm with the given claims.
func (r *Realm) Sign(t testing.TB, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = RealmKeyID
	s, err := tok.SignedString(r.key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Token is a valid access token of the realm for isu with session sid.
func (r *Realm) Token(t testing.TB, isu int, sid string) string {
	t.Helper()
	return r.Sign(t, Claims(isu, sid))
}

// Bearer is the Authorization header value of Token.
func (r *Realm) Bearer(t testing.TB, isu int, sid string) string {
	t.Helper()
	return "Bearer " + r.Token(t, isu, sid)
}
