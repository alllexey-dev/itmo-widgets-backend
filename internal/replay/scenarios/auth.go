// Package scenarios holds the replay scenarios, one file per feature area. Each file registers its scenarios in
// init(); cmd/replay imports the package for that. See docs/go-rewrite/replay.md, "Adding a scenario".
package scenarios

import (
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Made-up ISU numbers of this file: 3001xx.
const (
	isuMatrixStranger = 300101 // never enrolled, never even a user (expired and wrongly signed tokens)
	isuMatrixNew      = 300102 // a valid token, not enrolled
	isuMatrixEnrolled = 300103 // enrolled, no role
	isuEdges          = 300104
)

func init() {
	replay.Register(
		replay.Scenario{Name: "auth/matrix-1-anonymous", Run: matrix(func(*replay.S) replay.Auth { return replay.Anonymous })},
		replay.Scenario{Name: "auth/matrix-2-malformed", Run: matrix(func(*replay.S) replay.Auth {
			return replay.RawAuthorization("Bearer not.a-jwt", "malformed bearer")
		})},
		replay.Scenario{Name: "auth/matrix-3-expired", Run: matrix(func(s *replay.S) replay.Auth {
			return s.User(isuMatrixStranger).ExpiredBearer()
		})},
		replay.Scenario{Name: "auth/matrix-4-wrong-key", Run: matrix(func(s *replay.S) replay.Auth {
			return s.User(isuMatrixStranger).WrongKeyBearer()
		})},
		replay.Scenario{Name: "auth/matrix-5-not-enrolled", Run: matrix(func(s *replay.S) replay.Auth {
			return s.User(isuMatrixNew).Bearer()
		})},
		replay.Scenario{Name: "auth/matrix-6-enrolled", Run: matrix(func(s *replay.S) replay.Auth {
			u := s.User(isuMatrixEnrolled)
			u.Enroll()
			return u.Bearer()
		})},
		replay.Scenario{Name: "auth/edges", Run: edges},
	)
}

// Placeholders for path parameters: ids nobody has.
const (
	placeholderUUID = "0f0f0f0f-0000-4000-8000-00000000abcd"
	placeholderInt  = "999999"
	placeholderText = "placeholder"
)

// PathWithPlaceholders fills every {name} of an operation's template by its schema.
func PathWithPlaceholders(op replay.OperationInfo) string {
	p := op.Template
	for name, schema := range op.PathParams {
		v := placeholderText
		switch {
		case schema[1] == "uuid":
			v = placeholderUUID
		case schema[0] == "integer":
			v = placeholderInt
		}
		p = strings.ReplaceAll(p, "{"+name+"}", v)
	}
	return p
}

// matrix calls every operation of docs/openapi.json with one credential, placeholder path parameters and, where
// the operation takes a body, an empty JSON body. The two sides must agree on the status and the error envelope.
func matrix(auth func(s *replay.S) replay.Auth) func(s *replay.S) {
	return func(s *replay.S) {
		a := auth(s)
		for _, op := range s.Operations() {
			req := replay.Req{Method: op.Method, Path: PathWithPlaceholders(op), Auth: a, Op: op.Method + " " + op.Template}
			if op.HasBody {
				req.ContentType = "application/json"
			}
			s.Step(op.Method+" "+op.Template, req)
		}
	}
}

// edges are what any client can hit outside the documented operations.
func edges(s *replay.S) {
	u := s.User(isuEdges)
	u.Enroll()
	bearer := u.Bearer()
	anon := replay.Anonymous

	// Unknown paths: security runs before routing.
	s.Step("unknown /api path, anonymous", replay.Req{Method: "GET", Path: "/api/nope", Auth: anon, Want: 401})
	s.Step("unknown /api path, enrolled", replay.Req{Method: "GET", Path: "/api/nope", Auth: bearer, Want: 404})
	s.Step("unknown /api/app path, anonymous", replay.Req{Method: "GET", Path: "/api/app/nope", Auth: anon, Want: 404})
	s.Step("unknown /api/users path, enrolled", replay.Req{Method: "GET", Path: "/api/users/me/nope/deeper", Auth: bearer})
	s.Step("path outside /api, anonymous", replay.Req{Method: "GET", Path: "/index.html", Auth: anon})
	s.Step("root, anonymous", replay.Req{Method: "GET", Path: "/", Auth: anon})
	s.Step("trailing slash, enrolled", replay.Req{Method: "GET", Path: "/api/users/me/data/", Auth: bearer})
	// Paths Spring Security's firewall rejects before anything else runs.
	for _, p := range []string{"/api//users/me/data", "/api/users/me/data;x=1", "/api/users/./me/data",
		"/api/users/x/../me/data", "/api/users/me%2Fdata", "/api/users/me/data%3B", "/api/users/me/%25data"} {
		s.Step("unusual path "+p+", enrolled", replay.Req{Method: "GET", Path: p, Auth: bearer, Op: "GET /api/users/me/data"})
	}
	s.Step("unusual path, anonymous", replay.Req{Method: "GET", Path: "/api//friends", Auth: anon, Op: "GET /api/friends"})

	// Wrong methods on known paths.
	s.Step("DELETE on an /api/app route", replay.Req{Method: "DELETE", Path: "/api/app/version", Auth: anon})
	s.Step("POST on a GET route, enrolled", replay.Req{Method: "POST", Path: "/api/users/me/data", Auth: bearer, Want: 405})
	s.Step("PATCH on a GET route, enrolled", replay.Req{Method: "PATCH", Path: "/api/friends", Auth: bearer, Want: 405})
	s.Step("POST on a GET route, anonymous", replay.Req{Method: "POST", Path: "/api/users/me/data", Auth: anon})
	s.Step("OPTIONS on an /api/app route", replay.Req{Method: "OPTIONS", Path: "/api/app/version", Auth: anon})
	s.Step("OPTIONS on a protected route, anonymous", replay.Req{Method: "OPTIONS", Path: "/api/friends", Auth: anon})
	s.Step("OPTIONS on a protected route, enrolled", replay.Req{Method: "OPTIONS", Path: "/api/friends", Auth: bearer})
	s.Step("HEAD on an /api/app route", replay.Req{Method: "HEAD", Path: "/api/app/version-info", Auth: anon})
	s.Step("HEAD on a protected route, enrolled", replay.Req{Method: "HEAD", Path: "/api/users/me/data", Auth: bearer})

	// Bodies.
	s.Step("malformed JSON", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: bearer, Body: `{"scheduleVisibility":`, Want: 400})
	s.Step("JSON of the wrong type", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: bearer, Body: `["version"]`, Want: 400})
	s.Step("null for a non-null field", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: bearer, Body: `{"version":null}`, Want: 400})
	s.Step("unknown keys and trailing content are ignored", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: bearer,
		Body: `{"version":1,"extra":true} trailing`})
	s.Step("text/plain body", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: bearer, Body: `{"version":1}`,
		ContentType: "text/plain", Want: 415})
	s.Step("JSON with a charset", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: bearer, Body: `{"version":1}`,
		ContentType: "application/json; charset=utf-8", Want: 200})
	s.Step("a +json media type", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: bearer, Body: `{"version":1}`,
		ContentType: "application/vnd.replay+json", Want: 200})
	s.Step("a body without Content-Type", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: bearer, Body: `{"version":1}`,
		NoContentType: true})
	s.Step("no body and no Content-Type", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: bearer})
	big := `{"version":1,"pad":"` + strings.Repeat("x", 2<<20) + `"}`
	s.Step("body over 2 MiB, enrolled", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: bearer, Body: big, Want: 413})
	s.Step("body over 2 MiB, anonymous", replay.Req{Method: "POST", Path: "/api/pair/challenges", Auth: anon, Body: big, Want: 413})
	s.Step("Accept: application/xml", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: bearer,
		Header: map[string]string{"Accept": "application/xml"}})

	// Path and query values.
	s.Step("non-numeric path int", replay.Req{Method: "GET", Path: "/api/users/abc", Auth: bearer, Want: 400})
	s.Step("path int over 32 bits", replay.Req{Method: "GET", Path: "/api/users/4294967296", Auth: bearer, Want: 400})
	s.Step("non-UUID path id", replay.Req{Method: "DELETE", Path: "/api/links/not-a-uuid", Auth: bearer, Want: 400})
	s.Step("non-date query", replay.Req{Method: "GET", Path: "/api/schedule/friends?date=tomorrow", Auth: bearer, Want: 400})

	// Credentials that are not a valid access token.
	s.Step("lowercase bearer scheme", replay.Req{Method: "GET", Path: "/api/users/me/data", Want: 401,
		Auth: replay.RawAuthorization("bearer "+u.AccessToken(), "lowercase bearer")})
	s.Step("Basic scheme", replay.Req{Method: "GET", Path: "/api/users/me/data", Want: 401,
		Auth: replay.RawAuthorization("Basic cmVwbGF5OnJlcGxheQ==", "basic")})
	s.Step("empty bearer", replay.Req{Method: "GET", Path: "/api/users/me/data", Want: 401,
		Auth: replay.RawAuthorization("Bearer ", "empty bearer")})
	s.Step("ID token as bearer", replay.Req{Method: "GET", Path: "/api/users/me/data", Want: 401,
		Auth: replay.Bearer(u.IDToken(nil), "id token")})
	s.Step("other client (azp)", replay.Req{Method: "GET", Path: "/api/users/me/data", Want: 401,
		Auth: u.BearerWith("azp other", func(c map[string]any) { c["azp"] = "someone-else" })})
	s.Step("no azp", replay.Req{Method: "GET", Path: "/api/users/me/data", Want: 401,
		Auth: u.BearerWith("no azp", func(c map[string]any) { delete(c, "azp") })})
	s.Step("other issuer", replay.Req{Method: "GET", Path: "/api/users/me/data", Want: 401,
		Auth: u.BearerWith("issuer other", func(c map[string]any) { c["iss"] = "https://id.itmo.ru/auth/realms/other" })})
	s.Step("no isu claim", replay.Req{Method: "GET", Path: "/api/users/me/data", Want: 401,
		Auth: u.BearerWith("no isu", func(c map[string]any) { delete(c, "isu") })})
	s.Step("typ in lower case", replay.Req{Method: "GET", Path: "/api/users/me/data", Want: 200,
		Auth: u.BearerWith("typ bearer", func(c map[string]any) { c["typ"] = "bearer" })})
	s.Step("unknown connection token", replay.Req{Method: "GET", Path: "/api/users/me/data", Want: 401,
		Auth: replay.RawAuthorization("Bearer iwc_"+strings.Repeat("A", 43), "unknown iwc")})
	s.Step("unknown web cookie", replay.Req{Method: "GET", Path: "/api/users/me/data", Want: 401,
		Auth: replay.Auth{Cookie: "iw_client=iwc_" + strings.Repeat("B", 43), Label: "unknown cookie"}})
	s.Step("any credential on /api/app", replay.Req{Method: "GET", Path: "/api/app/version", Want: 200,
		Auth: replay.RawAuthorization("Bearer iwc_"+strings.Repeat("A", 43), "unknown iwc")})
}
