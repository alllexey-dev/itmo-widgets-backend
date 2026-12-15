package outbound

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Redacted stands in for what a text form leaves out.
const Redacted = "<redacted>"

// Target is the form of u that is safe for logs and errors: scheme://host[:port]/path, with ?<redacted> when u has
// a query. Query strings carry session numbers (ISU's p=...:SESSION) and keys, so they never appear; user info and
// the fragment are dropped too. A URL without a host shows <redacted> in its place.
func Target(u *url.URL) string {
	if u == nil {
		return Redacted
	}
	var b strings.Builder
	if u.Scheme != "" {
		b.WriteString(u.Scheme)
		b.WriteString("://")
	}
	host := u.Hostname()
	switch {
	case host == "":
		b.WriteString(Redacted)
	case strings.Contains(host, ":"):
		b.WriteString("[" + host + "]")
	default:
		b.WriteString(host)
	}
	if port := u.Port(); port != "" {
		b.WriteByte(':')
		b.WriteString(port)
	}
	if u.Opaque == "" {
		b.WriteString(u.EscapedPath())
	}
	if u.RawQuery != "" || u.ForceQuery {
		b.WriteString("?" + Redacted)
	}
	return b.String()
}

// HeaderNames is the names of h without the values, sorted (an http.Header has no order): "[Accept, Cookie]".
func HeaderNames(h http.Header) string {
	names := make([]string, 0, len(h))
	for name := range h {
		names = append(names, name)
	}
	slices.Sort(names)
	return "[" + strings.Join(names, ", ") + "]"
}

func bodySize(body []byte) string {
	if body == nil {
		return "none"
	}
	return strconv.Itoa(len(body)) + " bytes"
}
