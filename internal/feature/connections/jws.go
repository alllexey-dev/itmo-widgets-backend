package connections

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// Compact JWS signed with EdDSA over Ed25519: the client assertions of confidential clients and the identity tokens
// Backend signs (docs/contracts/connections.md#confidential-clients). Public keys travel as the raw 32 bytes,
// base64url, as in a JWK's `x`.

const (
	jwsAlg         = "EdDSA"
	signatureBytes = 64
)

var (
	base64URLChars = regexp.MustCompile(`^[A-Za-z0-9_-]*$`)
	integerLiteral = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)
)

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// unb64 is base64url without padding; false when value is not that.
func unb64(value string) ([]byte, bool) {
	if !base64URLChars.MatchString(value) {
		return nil, false
	}
	b, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, false
	}
	return b, true
}

// publicKeyOf is the key of a registry entry's public key text; false when it is not 32 bytes of base64url.
func publicKeyOf(text string) (ed25519.PublicKey, bool) {
	raw, ok := unb64(text)
	if !ok || len(raw) != ed25519.PublicKeySize {
		return nil, false
	}
	return ed25519.PublicKey(raw), true
}

// signJWS signs claims under header, both written as jsonx writes them (Jackson's compact form, fields in order).
func signJWS(header, claims any, key ed25519.PrivateKey) (string, error) {
	h, err := jsonx.Marshal(header)
	if err != nil {
		return "", err
	}
	c, err := jsonx.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := b64(h) + "." + b64(c)
	return input + "." + b64(ed25519.Sign(key, []byte(input))), nil
}

// jwsObject is a JSON object of a token, read but not trusted.
type jwsObject map[string]json.RawMessage

// text is the string value of field; false when absent or not a string.
func (o jwsObject) text(field string) (string, bool) {
	raw, ok := o[field]
	if !ok || len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// seconds is an integral number of field that fits in 64 bits; a fraction or an exponent is none.
func (o jwsObject) seconds(field string) (int64, bool) {
	raw, ok := o[field]
	if !ok || !integerLiteral.Match(raw) {
		return 0, false
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	return n, err == nil
}

// parsedJWS is a token split into its parts, nothing verified yet.
type parsedJWS struct {
	header       jwsObject
	claims       jwsObject
	signingInput []byte
	signature    []byte
}

func (p *parsedJWS) verifiedBy(key ed25519.PublicKey) bool {
	return len(key) == ed25519.PublicKeySize && ed25519.Verify(key, p.signingInput, p.signature)
}

// parseJWS splits a compact JWS of at most maxLength characters; nil when it is not one with JSON-object parts and a
// 64-byte signature.
func parseJWS(token string, maxLength int) *parsedJWS {
	if utf16Len(token) > maxLength {
		return nil
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil
	}
	header := objectOf(parts[0])
	if header == nil {
		return nil
	}
	claims := objectOf(parts[1])
	if claims == nil {
		return nil
	}
	sig, ok := unb64(parts[2])
	if !ok || len(sig) != signatureBytes {
		return nil
	}
	return &parsedJWS{header: header, claims: claims, signingInput: []byte(parts[0] + "." + parts[1]), signature: sig}
}

func objectOf(part string) jwsObject {
	raw, ok := unb64(part)
	if !ok {
		return nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var o jwsObject
	if json.Unmarshal(trimmed, &o) != nil || o == nil {
		return nil
	}
	return o
}
