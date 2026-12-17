package connections

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
)

// Request values are checked as the Kotlin code did: lengths count UTF-16 units and trimming drops what Kotlin's
// String.trim drops.

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// kotlinSpace is Char.isWhitespace: Java's isWhitespace or isSpaceChar.
func kotlinSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', 0x1C, 0x1D, 0x1E, 0x1F:
		return true
	}
	return unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp)
}

func kotlinTrim(s string) string { return strings.TrimFunc(s, kotlinSpace) }

// isoControl is Char.isISOControl.
func isoControl(r rune) bool { return r <= 0x1F || (r >= 0x7F && r <= 0x9F) }

// cleanText is value trimmed, at most max characters and without control characters; nil when blank.
func cleanText(value string, max int, field string) (*string, error) {
	trimmed := kotlinTrim(value)
	if utf16Len(trimmed) > max || strings.ContainsFunc(trimmed, isoControl) {
		return nil, apierr.InvalidRequestDataf("%s must be at most %d characters without control characters", field, max)
	}
	if trimmed == "" {
		return nil, nil
	}
	return &trimmed, nil
}

var base64URLPlus = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// decodeBytes is base64url without padding of min to max bytes; the length is checked before decoding.
func decodeBytes(value string, min, max int, field string) ([]byte, error) {
	if len(value) > (max*4+2)/3 || !base64URLPlus.MatchString(value) {
		return nil, apierr.InvalidRequestDataf("%s is not base64url", field)
	}
	b, ok := unb64(value)
	if !ok {
		return nil, apierr.InvalidRequestDataf("%s is not base64url", field)
	}
	if len(b) < min || len(b) > max {
		return nil, apierr.InvalidRequestDataf("%s must be %d to %d bytes", field, min, max)
	}
	return b, nil
}
