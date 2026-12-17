package connections

import (
	"crypto/ed25519"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// identityLifetime is how long an identity token holds.
const identityLifetime = 5 * time.Minute

// identityTokens is the `identity` grant (docs/contracts/connections.md#identity): a JWT Backend signs with its
// Ed25519 key for the client at the claim, `sub` the user's ISU, checked by the client against GET /api/pair/jwks.
// Without a key the grant is unavailable and the JWKS empty. Tokens and the key are never logged.
type identityTokens struct {
	key      ed25519.PrivateKey
	keyID    string
	audience string
	clock    clock.Clock
	jwks     wire.Jwks
}

func newIdentityTokens(key ed25519.PrivateKey, keyID, audience string, c clock.Clock) *identityTokens {
	t := &identityTokens{key: key, keyID: keyID, audience: audience, clock: c, jwks: wire.Jwks{Keys: []wire.Jwk{}}}
	if key != nil {
		jwk := wire.Jwk{X: b64(key.Public().(ed25519.PublicKey)), Kid: keyID}
		jwk.SetDefaults()
		t.jwks.Keys = []wire.Jwk{jwk}
	}
	return t
}

func (t *identityTokens) available() bool { return t.key != nil }

type identityHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

// identityClaims are written in this order; Name is left out when there is none.
type identityClaims struct {
	Iss  string  `json:"iss"`
	Aud  string  `json:"aud"`
	Sub  string  `json:"sub"`
	ISU  int     `json:"isu"`
	Name *string `json:"name" jsonx:"omitnull"`
	Cid  string  `json:"cid"`
	Jti  string  `json:"jti"`
	Iat  int64   `json:"iat"`
	Exp  int64   `json:"exp"`
}

// issue is the identity of the user with isu and name for clientID, the audience, over the connection connectionID.
// Only while available.
func (t *identityTokens) issue(clientID string, isu int, name *string, connectionID, jti uuid.UUID) (string, error) {
	issuedAt := t.clock.Now().Unix()
	claims := identityClaims{
		Iss: t.audience, Aud: clientID, Sub: strconv.Itoa(isu), ISU: isu, Name: name,
		Cid: connectionID.String(), Jti: jti.String(), Iat: issuedAt, Exp: issuedAt + int64(identityLifetime/time.Second),
	}
	return signJWS(identityHeader{Alg: jwsAlg, Kid: t.keyID, Typ: "JWT"}, claims, t.key)
}
