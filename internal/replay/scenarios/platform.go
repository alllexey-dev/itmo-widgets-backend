package scenarios

import (
	"bytes"
	"compress/gzip"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Made-up ISU numbers of this file: 3207xx.
const (
	isuPlatformHTTP = 320701
	isuPlatformBody = 320702
)

// The web origin the web app is served from, and one it is not.
const (
	webOrigin     = "https://widgets.alllexey.dev"
	foreignOrigin = "https://example.invalid"
)

func init() {
	replay.Register(
		replay.Scenario{Name: "platform/http", Run: platformHTTP},
		replay.Scenario{Name: "platform/bodies", Run: platformBodies},
		replay.Scenario{Name: "platform/client-address", Run: platformClientAddress},
	)
}

// platformHTTP is what the filter chain and Spring decide before a controller runs, outside the body: CORS, method
// and path forms, query parameters, encodings, sizes of headers and URLs.
func platformHTTP(s *replay.S) {
	u := s.User(isuPlatformHTTP)
	u.Enroll()
	bearer := u.Bearer()
	anon := replay.Anonymous
	h := func(kv ...string) map[string]string {
		m := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}

	// CORS: Kotlin configures none. A preflight is an anonymous OPTIONS; real requests carry Origin.
	for _, origin := range []string{webOrigin, foreignOrigin} {
		s.Step("CORS preflight on a protected route from "+origin, replay.Req{Method: "OPTIONS", Path: "/api/users/me/data", Auth: anon,
			Header: h("Origin", origin, "Access-Control-Request-Method", "GET", "Access-Control-Request-Headers", "authorization")})
		s.Step("CORS preflight on /api/app from "+origin, replay.Req{Method: "OPTIONS", Path: "/api/app/version-info", Auth: anon,
			Header: h("Origin", origin, "Access-Control-Request-Method", "GET")})
		s.Step("CORS GET from "+origin, replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: bearer,
			Header: h("Origin", origin)})
		s.Step("CORS anonymous GET from "+origin, replay.Req{Method: "GET", Path: "/api/app/version-info", Auth: anon,
			Header: h("Origin", origin)})
		s.Step("CORS PUT from "+origin, replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: bearer,
			JSON: map[string]any{"version": 1}, Header: h("Origin", origin)})
	}

	// Methods and path forms.
	s.Step("HEAD on a protected route, anonymous", replay.Req{Method: "HEAD", Path: "/api/friends", Auth: anon})
	s.Step("HEAD on a list route, enrolled", replay.Req{Method: "HEAD", Path: "/api/friends", Auth: bearer})
	s.Step("trailing slash on /api/app", replay.Req{Method: "GET", Path: "/api/app/version-info/", Auth: anon})
	s.Step("trailing slash, anonymous", replay.Req{Method: "GET", Path: "/api/users/me/data/", Auth: anon})
	s.Step("upper-case prefix, enrolled", replay.Req{Method: "GET", Path: "/API/users/me/data", Auth: bearer, Op: "GET /api/users/me/data"})
	s.Step("upper-case segment, enrolled", replay.Req{Method: "GET", Path: "/api/Users/me/data", Auth: bearer, Op: "GET /api/users/me/data"})
	s.Step("upper-case /api/App, anonymous", replay.Req{Method: "GET", Path: "/api/App/version-info", Auth: anon, Op: "GET /api/app/version-info"})
	s.Step("path ending in a file extension", replay.Req{Method: "GET", Path: "/api/users/320701.0", Auth: bearer, Op: "GET /api/users/{isu}"})
	s.Step("lower-case method name", replay.Req{Method: "get", Path: "/api/app/version-info", Auth: anon})
	s.Step("unknown method", replay.Req{Method: "PROPFIND", Path: "/api/app/version-info", Auth: anon})
	s.Step("TRACE", replay.Req{Method: "TRACE", Path: "/api/app/version-info", Auth: anon})

	// Query parameters: wrong types, repeated, empty, unknown.
	s.Step("enum query of an unknown value", replay.Req{Method: "GET", Path: "/api/app/version-info?platform=XYZ", Auth: anon})
	s.Step("enum query in lower case", replay.Req{Method: "GET", Path: "/api/app/version-info?platform=android", Auth: anon})
	s.Step("enum query repeated", replay.Req{Method: "GET", Path: "/api/app/version-info?platform=ANDROID&platform=IOS", Auth: anon})
	s.Step("enum query empty", replay.Req{Method: "GET", Path: "/api/app/version-info?platform=", Auth: anon})
	s.Step("unknown query parameter", replay.Req{Method: "GET", Path: "/api/app/version-info?x=1", Auth: anon})
	s.Step("int list query, non-numeric", replay.Req{Method: "GET", Path: "/api/teachers/summary-levels?isu=abc", Auth: bearer})
	s.Step("int list query, comma-separated", replay.Req{Method: "GET", Path: "/api/teachers/summary-levels?isu=100001,100002", Auth: bearer})
	s.Step("int list query, repeated", replay.Req{Method: "GET", Path: "/api/teachers/summary-levels?isu=100001&isu=100002", Auth: bearer})
	s.Step("int list query, missing", replay.Req{Method: "GET", Path: "/api/teachers/summary-levels", Auth: bearer})
	s.Step("int list query, empty", replay.Req{Method: "GET", Path: "/api/teachers/summary-levels?isu=", Auth: bearer})
	s.Step("date query repeated", replay.Req{Method: "GET", Path: "/api/schedule/friends?date=2026-12-17&date=2026-12-18", Auth: bearer})
	s.Step("date query empty", replay.Req{Method: "GET", Path: "/api/schedule/friends?date=", Auth: bearer})
	s.Step("int query, non-numeric", replay.Req{Method: "POST", Path: "/api/users/me/pair/ABCD2345/open?protocol=abc", Auth: bearer})
	s.Step("percent-encoded query value", replay.Req{Method: "GET", Path: "/api/app/version-info?platform=%41NDROID", Auth: anon})

	// Encodings of the answer.
	s.Step("Accept-Encoding gzip", replay.Req{Method: "GET", Path: "/api/app/version-info", Auth: anon, Header: h("Accept-Encoding", "gzip")})
	s.Step("Accept-Encoding gzip on a large answer", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: bearer,
		Header: h("Accept-Encoding", "gzip, deflate, br")})
	s.Step("Accept */*", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: bearer, Header: h("Accept", "*/*")})
	s.Step("Accept text/html", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: bearer, Header: h("Accept", "text/html")})
	s.Step("no Accept", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: bearer, Header: h("Accept", "")})
	s.Step("Accept-Language en", replay.Req{Method: "GET", Path: "/api/app/version-info", Auth: anon, Header: h("Accept-Language", "en-US,en;q=0.9")})

	// Sizes: Tomcat refuses request lines and headers over 8 KiB, Go over 64 KiB.
	s.Step("header of 7 KiB", replay.Req{Method: "GET", Path: "/api/app/version-info", Auth: anon, Header: h("X-Pad", strings.Repeat("a", 7<<10))})
	s.Step("header of 9 KiB", replay.Req{Method: "GET", Path: "/api/app/version-info", Auth: anon, Header: h("X-Pad", strings.Repeat("a", 9<<10))})
	s.Step("header of 100 KiB", replay.Req{Method: "GET", Path: "/api/app/version-info", Auth: anon, Header: h("X-Pad", strings.Repeat("a", 100<<10))})
	s.Step("URL of 9 KiB", replay.Req{Method: "GET", Path: "/api/app/version-info?x=" + strings.Repeat("a", 9<<10), Auth: anon, Op: "GET /api/app/version-info"})
	s.Step("bearer of 9 KiB", replay.Req{Method: "GET", Path: "/api/users/me/data", Want: 0,
		Auth: replay.RawAuthorization("Bearer "+strings.Repeat("a", 9<<10), "long bearer")})
}

// platformBodies is how request bodies are read: JSON forms, media types, transfer and content encodings, the size
// limit at its boundary.
func platformBodies(s *replay.S) {
	u := s.User(isuPlatformBody)
	u.Enroll()
	bearer := u.Bearer()
	consent := func(name, body string, mod func(*replay.Req)) {
		req := replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: bearer, Body: body}
		if mod != nil {
			mod(&req)
		}
		s.Step(name, req)
	}
	ct := func(v string) func(*replay.Req) { return func(r *replay.Req) { r.ContentType = v } }

	// JSON forms.
	consent("an empty object", `{}`, nil)
	consent("a JSON array", `[{"version":1}]`, nil)
	consent("a JSON string", `"version"`, nil)
	consent("JSON null", `null`, nil)
	consent("a number as a string", `{"version":"1"}`, nil)
	consent("a fraction for an int", `{"version":1.5}`, nil)
	consent("a boolean for an int", `{"version":true}`, nil)
	consent("an object for an int", `{"version":{}}`, nil)
	consent("an int over 32 bits", `{"version":4294967296}`, nil)
	consent("a key in another case", `{"Version":1}`, nil)
	consent("a duplicate key", `{"version":1,"version":2}`, nil)
	consent("whitespace around", " \n\t{\"version\":1}\n ", nil)
	consent("a UTF-8 BOM", "\xef\xbb\xbf{\"version\":1}", nil)
	consent("invalid UTF-8 in a string", "{\"version\":1,\"x\":\"\xff\xfe\"}", nil)
	consent("a comment", `{"version":1 /* c */}`, nil)
	consent("single quotes", `{'version':1}`, nil)
	consent("a trailing comma", `{"version":1,}`, nil)
	consent("NaN", `{"version":NaN}`, nil)
	consent("whitespace only", "   ", nil)
	consent("deeply nested unknown key", `{"version":1,"x":`+strings.Repeat("[", 2000)+strings.Repeat("]", 2000)+`}`, nil)
	s.Step("an object for a list body", replay.Req{Method: "POST", Path: "/api/sport/sign/sync", Auth: bearer, Body: `{"ids":[1]}`})
	s.Step("strings in a list body", replay.Req{Method: "POST", Path: "/api/sport/sign/sync", Auth: bearer, Body: `["a"]`})
	s.Step("null in a list body", replay.Req{Method: "POST", Path: "/api/sport/sign/sync", Auth: bearer, Body: `[null]`})

	// Media types.
	consent("charset utf-8 in upper case", `{"version":1}`, ct("application/json; charset=UTF-8"))
	consent("charset ISO-8859-1", `{"version":1}`, ct("application/json; charset=ISO-8859-1"))
	consent("an unknown charset", `{"version":1}`, ct("application/json; charset=nope"))
	consent("media type in upper case", `{"version":1}`, ct("APPLICATION/JSON"))
	consent("a vendor +json type", `{"version":1}`, ct("application/vnd.api+json"))
	consent("text/json", `{"version":1}`, ct("text/json"))
	consent("form urlencoded", `version=1`, ct("application/x-www-form-urlencoded"))
	consent("multipart", "--b\r\nContent-Disposition: form-data; name=\"version\"\r\n\r\n1\r\n--b--\r\n", ct("multipart/form-data; boundary=b"))
	consent("a malformed media type", `{"version":1}`, ct("json"))

	// Transfer and content encodings.
	consent("chunked", `{"version":1}`, func(r *replay.Req) { r.Chunked = true })
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte(`{"version":1}`))
	_ = zw.Close()
	consent("gzip body", gz.String(), func(r *replay.Req) { r.Header = map[string]string{"Content-Encoding": "gzip"} })
	consent("identity content encoding", `{"version":1}`, func(r *replay.Req) { r.Header = map[string]string{"Content-Encoding": "identity"} })

	// The 2 MiB limit at its boundary: a JSON value padded with spaces to exactly the limit, and one byte more.
	const limit = 2 << 20
	value := `{"version":1}`
	exact := value + strings.Repeat(" ", limit-len(value))
	consent("body of exactly 2 MiB", exact, nil)
	consent("body of 2 MiB and one byte", exact+" ", nil)
	consent("chunked body of exactly 2 MiB", exact, func(r *replay.Req) { r.Chunked = true })
	consent("chunked body of 2 MiB and one byte", exact+" ", func(r *replay.Req) { r.Chunked = true })
	consent("GET with a body over 2 MiB", exact+" ", func(r *replay.Req) { r.Method = "GET"; r.Path = "/api/users/me/data" })
}

// platformClientAddress is what each side records as the client address of a pairing challenge (stored, compared
// in the database at the end): the stand's forwarder is a site-local peer, so X-Real-IP is used and X-Forwarded-For
// never.
func platformClientAddress(s *replay.S) {
	// Challenges from the forwarder's own address count against its limit of 10 open ones, which other scenarios share:
	// only those with an X-Real-IP of their own must succeed.
	create := func(name string, header map[string]string) {
		want := 0
		if header["X-Real-IP"] != "" {
			want = 200
		}
		s.Step(name, replay.Req{Method: "POST", Path: "/api/pair/challenges", Auth: replay.Anonymous, Header: header,
			JSON: map[string]any{"kind": "CONNECT", "client": "web", "name": "Replay " + name,
				"keyCommitment": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}, Want: want})
	}
	create("no forwarding header", nil)
	create("X-Real-IP", map[string]string{"X-Real-IP": "203.0.113.7"})
	create("X-Real-IP with spaces", map[string]string{"X-Real-IP": "  203.0.113.8 "})
	create("X-Real-IP IPv6", map[string]string{"X-Real-IP": "2001:db8::1"})
	create("X-Real-IP not an address", map[string]string{"X-Real-IP": "unknown"})
	create("X-Forwarded-For only", map[string]string{"X-Forwarded-For": "203.0.113.9"})
	create("X-Forwarded-For and X-Real-IP", map[string]string{"X-Forwarded-For": "198.51.100.1, 203.0.113.10", "X-Real-IP": "203.0.113.11"})
	create("Forwarded", map[string]string{"Forwarded": "for=203.0.113.12"})
}
