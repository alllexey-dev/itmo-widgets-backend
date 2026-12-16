package connections

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Client assertions (docs/contracts/connections.md#confidential-clients): a confidential client signs every create,
// renewal and claim with a key of its registry entry, a public client sends none. An assertion is an EdDSA JWS of at
// most a minute for this Backend (the audience), used once: its jti is recorded until it expires. A rejection never
// says which check failed; the log names it, never the token.
const (
	assertionMaxLifetime = 60 * time.Second
	assertionSkew        = 30 * time.Second
	assertionMaxJTI      = 128
	assertionMaxLength   = 4096
)

type clientAssertions struct {
	use      func(ctx context.Context, clientID, jti string, expiresAt time.Time) (bool, error)
	audience string
	clock    clock.Clock
	log      *slog.Logger
}

// require is 400 when a public client sends an assertion, 401 invalid_client when a confidential one sends none or
// one that does not hold. A valid assertion is used up in the caller's transaction.
func (a *clientAssertions) require(ctx context.Context, client *ports.ConnectionClient, assertion *string) error {
	if client.Auth == wire.ClientAuthPublic {
		if assertion != nil {
			return apierr.InvalidRequestDataf("A public client sends no clientAssertion")
		}
		return nil
	}
	problem := "missing"
	if assertion != nil {
		var err error
		if problem, err = a.problem(ctx, client, *assertion); err != nil {
			return err
		}
	}
	if problem != "" {
		a.log.Info("client assertion rejected", "client", client.ID, "check", problem)
		return apierr.InvalidClientf("Client authentication failed")
	}
	return nil
}

// problem is why assertion does not prove client, or empty when it does and its id was free (now used).
func (a *clientAssertions) problem(ctx context.Context, client *ports.ConnectionClient, assertion string) (string, error) {
	token := parseJWS(assertion, assertionMaxLength)
	if token == nil {
		return "malformed", nil
	}
	if alg, _ := token.header.text("alg"); alg != jwsAlg {
		return "alg", nil
	}
	kid, ok := token.header.text("kid")
	if !ok {
		return "no kid", nil
	}
	found := false
	for _, k := range client.Keys {
		if k.Kid != kid {
			continue
		}
		found = true
		key, ok := publicKeyOf(k.PublicKey)
		if !ok {
			return "unknown kid", nil
		}
		if !token.verifiedBy(key) {
			return "signature", nil
		}
		break
	}
	if !found {
		return "unknown kid", nil
	}
	claims := token.claims
	iss, issOK := claims.text("iss")
	sub, subOK := claims.text("sub")
	if !issOK || !subOK || iss != client.ID || sub != client.ID {
		return "iss or sub", nil
	}
	if !a.audienceOf(claims["aud"]) {
		return "aud", nil
	}
	jti, ok := claims.text("jti")
	if !ok || utf16Len(jti) < 1 || utf16Len(jti) > assertionMaxJTI {
		return "jti", nil
	}
	issuedAt, ok := claims.seconds("iat")
	if !ok {
		return "iat", nil
	}
	expires, ok := claims.seconds("exp")
	if !ok {
		return "exp", nil
	}
	maxLife, skew := int64(assertionMaxLifetime/time.Second), int64(assertionSkew/time.Second)
	if expires <= issuedAt || expires-issuedAt > maxLife {
		return "lifetime", nil
	}
	now := a.clock.Now().Unix()
	if now < issuedAt-skew || now > expires+skew {
		return "expired or not yet valid", nil
	}
	used, err := a.use(ctx, client.ID, jti, time.Unix(expires+skew, 0).UTC())
	if err != nil {
		return "", err
	}
	if !used {
		return "replayed jti", nil
	}
	return "", nil
}

func (a *clientAssertions) audienceOf(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	switch raw[0] {
	case '"':
		var s string
		return json.Unmarshal(raw, &s) == nil && s == a.audience
	case '[':
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil {
			return false
		}
		for _, item := range items {
			var s string
			if len(item) > 0 && item[0] == '"' && json.Unmarshal(item, &s) == nil && s == a.audience {
				return true
			}
		}
	}
	return false
}
