package links

import (
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
)

// Resource is a submitted URL after the policy: URL is what clients open, NormalizedURL identifies duplicates.
type Resource struct {
	URL           string
	NormalizedURL string
}

// The URL policy (Kotlin ResourceUrlPolicy) accepts any HTTPS site by syntax only: neither validation nor moderation
// ever dereferences a submitted URL, so the host is not restricted; moderation and reports handle the content. The
// parser follows java.net.URI, which the Kotlin code relied on: the raw path, query and fragment are kept as they were
// sent (non-ASCII characters percent-encoded), only a well-formed host is a host, and an internationalized host is
// converted to Punycode.

const (
	sheetsPrefix = "https://docs.google.com/spreadsheets/d/"
	maxURLLength = 2000
)

var (
	spreadsheetPath = regexp.MustCompile(`^/spreadsheets(?:/u/[0-9]+)?/d/([A-Za-z0-9_-]+)(?:/.*)?$`)
	driveFilePath   = regexp.MustCompile(`^/file(?:/u/[0-9]+)?/d/([A-Za-z0-9_-]{20,128})(?:/.*)?$`)
	driveID         = regexp.MustCompile(`^[A-Za-z0-9_-]{20,128}$`)
	sheetIDPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	digits          = regexp.MustCompile(`^[0-9]+$`)
	domainLabel     = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$`)
	topLabel        = regexp.MustCompile(`^[A-Za-z]([A-Za-z0-9-]*[A-Za-z0-9])?$`)
	idnaProfile     = idna.New(idna.MapForLookup(), idna.StrictDomainName(true), idna.Transitional(true))
)

// GoogleSheetID is the sheet id of a normalized Google Sheets URL (a Drive file included); "" for any other resource.
func GoogleSheetID(normalizedURL string) string {
	id, ok := strings.CutPrefix(normalizedURL, sheetsPrefix)
	if !ok || !sheetIDPattern.MatchString(id) {
		return ""
	}
	return id
}

// GoogleSheetURL is the normalized URL of the Google sheet id.
func GoogleSheetURL(id string) string { return sheetsPrefix + id }

func invalidURL() *apierr.Error {
	return apierr.InvalidRequestDataf("Only HTTPS links without credentials or a custom port are allowed")
}

// Normalize applies the policy to a submitted URL.
func Normalize(raw string) (Resource, error) {
	input := strings.TrimFunc(raw, isWhitespace)
	if input == "" || utf16Length(input) > maxURLLength || strings.IndexFunc(input, isSpaceOrControl) >= 0 {
		return Resource{}, invalidURL()
	}
	u, ok := parseURI(input)
	if !ok || utf16Length(u.ascii()) > maxURLLength {
		return Resource{}, invalidURL()
	}
	if u.host == "" || !strings.EqualFold(u.scheme, "https") || u.userInfo || (u.port != -1 && u.port != 443) {
		return Resource{}, invalidURL()
	}
	host := strings.ToLower(u.host)
	if host == "docs.google.com" {
		if m := spreadsheetPath.FindStringSubmatch(u.path); m != nil && m[1] != "e" {
			base := sheetsPrefix + m[1]
			gid := ""
			for _, part := range append(parts(u.query), parts(u.fragment)...) {
				key, err := partKey(part)
				if err != nil {
					return Resource{}, err
				}
				_, value, _ := strings.Cut(part, "=")
				if key == "gid" && digits.MatchString(value) {
					gid = value
					break
				}
			}
			if gid != "" {
				return Resource{URL: base + "#gid=" + gid, NormalizedURL: base}, nil
			}
			return Resource{URL: base, NormalizedURL: base}, nil
		}
	}
	if host == "drive.google.com" {
		id, err := driveFileID(u)
		if err != nil {
			return Resource{}, err
		}
		if id != "" {
			// A spreadsheet uploaded to Drive (.xlsx) exports at the Sheets address by the same id, so a Drive file
			// is the same resource as that sheet: one duplicate group and one sheet rule.
			return Resource{URL: "https://drive.google.com/file/d/" + id + "/view", NormalizedURL: sheetsPrefix + id}, nil
		}
	}
	var kept []string
	for _, part := range parts(u.query) {
		key, err := partKey(part)
		if err != nil {
			return Resource{}, err
		}
		if !strings.HasPrefix(key, "utm_") && key != "fbclid" {
			kept = append(kept, part)
		}
	}
	link := "https://" + host + strings.TrimRight(u.path, "/")
	if len(kept) > 0 {
		link += "?" + strings.Join(kept, "&")
	}
	if utf16Length(link) > maxURLLength {
		return Resource{}, invalidURL()
	}
	return Resource{URL: link, NormalizedURL: link}, nil
}

// driveFileID is the id of `drive.google.com/file/d/<id>` (also `/file/u/<n>/d/<id>`) or `/open?id=<id>`.
func driveFileID(u uri) (string, error) {
	if m := driveFilePath.FindStringSubmatch(u.path); m != nil {
		return m[1], nil
	}
	if strings.TrimRight(u.path, "/") != "/open" {
		return "", nil
	}
	for _, part := range parts(u.query) {
		key, err := partKey(part)
		if err != nil {
			return "", err
		}
		if key == "id" {
			_, value, _ := strings.Cut(part, "=")
			if driveID.MatchString(value) {
				return value, nil
			}
			return "", nil
		}
	}
	return "", nil
}

// parts are the non-empty `&`-separated parts of a raw query or fragment.
func parts(raw *string) []string {
	if raw == nil {
		return nil
	}
	var out []string
	for _, p := range strings.Split(*raw, "&") {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// partKey is the decoded, lower-cased name of a query part (java.net.URLDecoder: `+` is a space, a broken escape
// is invalid).
func partKey(part string) (string, error) {
	name, _, _ := strings.Cut(part, "=")
	decoded, err := url.QueryUnescape(name)
	if err != nil {
		return "", invalidURL()
	}
	return strings.ToLower(decoded), nil
}

// uri is an absolute hierarchical URI as java.net.URI parses it, its components raw and ASCII. host is empty when
// the authority is not a server (no host, or not a well-formed one); port is -1 when absent.
type uri struct {
	scheme   string
	userInfo bool
	host     string
	port     int
	path     string
	query    *string
	fragment *string
}

func (u uri) ascii() string {
	s := u.scheme + "://" + u.host
	if u.port != -1 {
		s += ":" + strconv.Itoa(u.port)
	}
	s += u.path
	if u.query != nil {
		s += "?" + *u.query
	}
	if u.fragment != nil {
		s += "#" + *u.fragment
	}
	return s
}

// parseURI parses s; false when java.net.URI refuses it or gives it no server authority.
func parseURI(s string) (uri, bool) {
	u := uri{port: -1}
	colon := strings.IndexByte(s, ':')
	if colon <= 0 || !validScheme(s[:colon]) {
		return u, false
	}
	u.scheme = s[:colon]
	rest, ok := strings.CutPrefix(s[colon+1:], "//")
	if !ok {
		return u, false // opaque (mailto:, javascript:) or without an authority
	}
	if hash := strings.IndexByte(rest, '#'); hash >= 0 {
		fragment, ok := encodeComponent(rest[hash+1:])
		if !ok {
			return u, false
		}
		u.fragment = &fragment
		rest = rest[:hash]
	}
	if question := strings.IndexByte(rest, '?'); question >= 0 {
		query, ok := encodeComponent(rest[question+1:])
		if !ok {
			return u, false
		}
		u.query = &query
		rest = rest[:question]
	}
	authority := rest
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		authority = rest[:slash]
		path, ok := encodeComponent(rest[slash:])
		if !ok {
			return u, false
		}
		u.path = path
	}
	if strings.ContainsAny(authority, "%") || authority == "" {
		return u, false
	}
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		u.userInfo = true
		authority = authority[at+1:]
	}
	host, port := authority, ""
	if strings.HasPrefix(authority, "[") {
		end := strings.IndexByte(authority, ']')
		if end < 0 {
			return u, false
		}
		host = authority[:end+1]
		if tail := authority[end+1:]; tail != "" {
			p, ok := strings.CutPrefix(tail, ":")
			if !ok {
				return u, false
			}
			port = p
		}
		if inner := host[1:end]; net.ParseIP(inner) == nil || !strings.Contains(inner, ":") {
			return u, false
		}
	} else if i := strings.IndexByte(authority, ':'); i >= 0 {
		host, port = authority[:i], authority[i+1:]
	}
	if port != "" {
		if !digits.MatchString(port) {
			return u, false
		}
		n, err := strconv.Atoi(port)
		if err != nil {
			return u, false
		}
		u.port = n
	}
	if !strings.HasPrefix(host, "[") {
		ascii, ok := serverHost(host)
		if !ok {
			return u, false
		}
		host = ascii
	}
	u.host = host
	return u, true
}

// serverHost is host as a server name java.net.URI accepts: an IPv4 address or a host name, an internationalized
// name converted to Punycode (java.net.IDN with USE_STD3_ASCII_RULES). An ASCII name outside the grammar fails the
// STD3 rules or the grammar again after them, so it is refused either way.
func serverHost(host string) (string, bool) {
	if isIPv4(host) || isHostName(host) {
		return host, true
	}
	ascii := true
	for i := 0; i < len(host); i++ {
		if host[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if ascii {
		return "", false
	}
	converted, err := idnaProfile.ToASCII(host)
	if err != nil || !isHostName(converted) {
		return "", false
	}
	return converted, true
}

func isIPv4(s string) bool {
	fields := strings.Split(s, ".")
	if len(fields) != 4 {
		return false
	}
	for _, f := range fields {
		if !digits.MatchString(f) || len(f) > 3 {
			return false
		}
		if n, _ := strconv.Atoi(f); n > 255 {
			return false
		}
	}
	return true
}

// isHostName is the RFC 2396 host name grammar java.net.URI uses: labels of letters, digits and inner hyphens, the
// last one starting with a letter, an optional trailing dot.
func isHostName(s string) bool {
	s = strings.TrimSuffix(s, ".")
	labels := strings.Split(s, ".")
	for i, label := range labels {
		if i == len(labels)-1 {
			if !topLabel.MatchString(label) {
				return false
			}
		} else if !domainLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func validScheme(s string) bool {
	for i, r := range s {
		switch {
		case r < utf8.RuneSelf && unicode.IsLetter(r):
		case i > 0 && (r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.'):
		default:
			return false
		}
	}
	return true
}

// encodeComponent checks a raw path, query or fragment the way java.net.URI does and percent-encodes its non-ASCII
// characters as URI.toASCIIString does; false when java.net.URI refuses it.
func encodeComponent(s string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= utf8.RuneSelf:
			const hex = "0123456789ABCDEF"
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		case c == '%':
			if i+2 >= len(s) || !isHex(s[i+1]) || !isHex(s[i+2]) {
				return "", false
			}
			b.WriteString(s[i : i+3])
			i += 2
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			strings.IndexByte("-_.!~*'();/?:@&=+$,", c) >= 0:
			b.WriteByte(c)
		default:
			return "", false
		}
	}
	return b.String(), true
}

func isHex(c byte) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }

// isSpaceOrControl is Kotlin's Char.isWhitespace or Char.isISOControl.
func isSpaceOrControl(r rune) bool { return isWhitespace(r) || r <= 0x1f || r >= 0x7f && r <= 0x9f }

// isWhitespace is Kotlin's Char.isWhitespace: Java whitespace or a Unicode space separator.
func isWhitespace(r rune) bool {
	return r >= '\t' && r <= '\r' || r >= 0x1c && r <= 0x1f || unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp)
}

// utf16Length is the length Kotlin's String.length reports.
func utf16Length(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}
