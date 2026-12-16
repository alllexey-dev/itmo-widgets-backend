package connections

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"regexp"
)

// Connection tokens and claim secrets: 32 random bytes, base64url without padding (43 characters), stored only as
// the lowercase hex SHA-256 of their UTF-8 text. A token is `iwc_` and a secret; its hash covers the prefix too.

var secretPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func randomSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("connections: no randomness: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func wellFormedSecret(secret string) bool { return secretPattern.MatchString(secret) }

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// secretMatches compares a presented secret against a stored hash in constant time.
func secretMatches(secret, hash string) bool {
	return subtle.ConstantTimeCompare([]byte(sha256Hex(secret)), []byte(hash)) == 1
}
