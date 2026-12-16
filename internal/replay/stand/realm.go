package stand

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// The fake ITMO.ID realm. Its issuer is ITMO.ID's own, because neither backend has a setting for it: inside the
// stand id.itmo.ru is the fake, and outside the stand a token of this key verifies nowhere.
const (
	RealmIssuer  = "https://id.itmo.ru/auth/realms/itmo"
	RealmJWKS    = "/auth/realms/itmo/protocol/openid-connect/certs"
	RealmClient  = "student-personal-cabinet"
	RealmKeyID   = "replay-realm-key"
	realmKeySize = 2048
)

// Realm signs tokens with the realm key and publishes its key set.
type Realm struct {
	Key *rsa.PrivateKey
}

// JWKS is the realm's key set document: the RSA key, base64url without padding as RFC 7518 asks.
func (r *Realm) JWKS() []byte {
	b, _ := json.Marshal(map[string]any{"keys": []map[string]any{{
		"kid": RealmKeyID, "kty": "RSA", "alg": "RS256", "use": "sig",
		"n": base64.RawURLEncoding.EncodeToString(r.Key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(r.Key.E)).Bytes()),
	}}})
	return b
}

// Sign is an RS256 token of the realm with these claims and the realm's key id.
func (r *Realm) Sign(claims map[string]any) string {
	return SignWith(r.Key, RealmKeyID, claims)
}

// SignWith signs claims with any RSA key under key id kid (a wrongly signed token uses another key, same kid).
func SignWith(key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims(claims))
	t.Header["kid"] = kid
	s, err := t.SignedString(key)
	if err != nil {
		panic(err)
	}
	return s
}

// OtherKey is an RSA key the realm does not publish.
func OtherKey() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, realmKeySize)
	if err != nil {
		panic(err)
	}
	return k
}

// AccessClaims are the claims of an ITMO.ID access token for isu: typ Bearer, the allowed client, ten minutes to
// live, signed in authAge ago.
func AccessClaims(isu int, sid string, now time.Time, authAge time.Duration) map[string]any {
	return map[string]any{
		"iss":       RealmIssuer,
		"sub":       "replay-" + sid,
		"exp":       now.Add(10 * time.Minute).Unix(),
		"iat":       now.Unix(),
		"auth_time": now.Add(-authAge).Unix(),
		"typ":       "Bearer",
		"azp":       RealmClient,
		"isu":       isu,
		"sid":       sid,
	}
}
