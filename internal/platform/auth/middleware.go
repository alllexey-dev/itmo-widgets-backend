package auth

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
)

const (
	// TokenPrefix starts every connection token.
	TokenPrefix = "iwc_"
	// WebRequestHeader must be `1` on a cookie request other than GET and HEAD.
	WebRequestHeader = "X-Web-Request"
	// CookieName is the web's connection token cookie.
	CookieName = "iw_client"

	bearer           = "Bearer "
	connectionBearer = bearer + TokenPrefix
	webClient        = "web"
	openPrefix       = "/api/app/"
	// navPath answers everyone; a credential adds the caller's own part.
	navPath = "/api/nav"
	// internalPrefix is served to the reverse proxy and the site's services, never to the outside. Those routes read
	// what they need themselves: the proxy forwards the visitor's headers, whose credentials must not decide there.
	internalPrefix = "/internal"
)

var (
	anonymousPrefixes  = []string{"/api/pair/challenges", "/api/pair/jwks", internalPrefix}
	privilegedPrefixes = []string{"/api/admin", "/api/moderation"}
)

func isUnder(path string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

// CanonicalPath answers 404 to a path that is not spelled the one way its decoded form is (`/api/%61dmin`,
// `a%2Fb`). The router matches decoded segments, so another spelling would let the prefix and route policies of the
// chain judge one path and the router serve another. No route has a segment that needs such an encoding. Run it before
// every middleware that looks at the path.
func CanonicalPath() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.RawPath != "" {
				apierr.Write(w, apierr.Unhandled(http.StatusNotFound))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// authorization is the first Authorization header, and whether there is one at all: its presence alone, whatever
// it holds, turns the cookie off.
func authorization(r *http.Request) (string, bool) {
	values := r.Header.Values("Authorization")
	if len(values) == 0 {
		return "", false
	}
	return values[0], true
}

func filterError(w http.ResponseWriter, status int, code apierr.Code, message string) {
	apierr.WriteFilter(w, apierr.New(status, code, message))
}

func reauthRequired(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	filterError(w, http.StatusUnauthorized, apierr.ReauthRequired, "Confirm this browser on the phone again to use admin routes")
}

func internalError(w http.ResponseWriter) { apierr.WriteFilter(w, apierr.Internal()) }

// ConnectionAuth authenticates `Authorization: Bearer iwc_...` (agent, MCP) or, without an Authorization header,
// the `iw_client` cookie (web), before the ITMO.ID middleware, which skips such tokens. An unknown token, a web token
// in the header and any other client's token in the cookie leave the request anonymous (401 on protected routes). The
// checks run in a fixed order: for the cookie, the recent approval on admin and moderation routes (401
// reauth_required) and then `X-Web-Request: 1` on anything but GET and HEAD (403 csrf); then the client type being
// turned off (403 permission_denied), the route policy (403 access_denied) and the rate limit (429); last, the recent
// approval on admin and moderation routes for a token of the header. The anonymous pairing routes and /internal never
// use a credential. With a nil resolver connection tokens authenticate nobody.
func ConnectionAuth(resolver ConnectionResolver, log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.Path // the path the router matches; CanonicalPath let only one spelling of it through
			header, hasHeader := authorization(r)
			token, hasToken, fromCookie := "", false, false
			if strings.HasPrefix(header, connectionBearer) {
				token, hasToken = header[len(bearer):], true
			} else if !hasHeader {
				if cookies := r.CookiesNamed(CookieName); len(cookies) > 0 {
					token, hasToken, fromCookie = cookies[0].Value, true, true
				}
			}
			if !hasToken || resolver == nil || isUnder(path, anonymousPrefixes) {
				next.ServeHTTP(w, r)
				return
			}
			conn, err := resolver.Resolve(r.Context(), token)
			if err != nil {
				log.Error("connection token lookup failed", "cause", apierr.Describe(err), "error", err)
				internalError(w)
				return
			}
			if conn == nil || (conn.Client == webClient) != fromCookie {
				next.ServeHTTP(w, r)
				return
			}
			stale := !conn.FreshForAdmin && isUnder(path, privilegedPrefixes)
			if fromCookie {
				if stale {
					reauthRequired(w)
					return
				}
				if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get(WebRequestHeader) != "1" {
					filterError(w, http.StatusForbidden, apierr.CSRF, WebRequestHeader+": 1 header required")
					return
				}
			}
			decision, err := resolver.Decide(r.Context(), conn, r.Method, path)
			if err != nil {
				log.Error("connection decision failed", "cause", apierr.Describe(err), "error", err)
				internalError(w)
				return
			}
			switch decision {
			case Allowed:
				if stale {
					reauthRequired(w)
					return
				}
				principal := &Principal{UserID: conn.UserID, Connection: conn}
				next.ServeHTTP(w, r.WithContext(With(r.Context(), principal)))
			case Disabled:
				filterError(w, http.StatusForbidden, apierr.PermissionDenied, "This kind of client is turned off for this account")
			case Denied:
				filterError(w, http.StatusForbidden, apierr.AccessDenied, "Access denied")
			case RateLimited:
				filterError(w, http.StatusTooManyRequests, apierr.RateLimited, "Too many requests")
			default:
				log.Error("connection decision is unknown", "decision", int(decision))
				internalError(w)
			}
		})
	}
}

// enrollment routes turn the services on, and so create the user.
var enrollmentRoutes = [][2]string{{http.MethodPut, "/api/users/me/consent"}, {http.MethodPost, "/api/device/register-device"}}

// JWTAuth authenticates a request by its ITMO.ID bearer token. A token that authenticates nobody leaves the
// request anonymous, so a protected route answers 401; a failure to resolve a verified caller is Backend's own and
// answers 500 here, because an anonymous request would turn it into a 401. A token of a connected client's own
// ITMO.ID session is 403 client_session, and a user who has not turned the services on gets 403 not_enrolled
// outside the enrollment routes; both leave the /api/app/ routes and /api/nav anonymous instead. sessions may be nil.
func JWTAuth(verifier *Verifier, users UserIdentity, sessions ClientSessions, log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header, _ := authorization(r)
			path := r.URL.Path
			// Connection tokens are ConnectionAuth's; they are never verified as ITMO.ID tokens.
			if !strings.HasPrefix(header, bearer) || strings.HasPrefix(header, connectionBearer) ||
				isUnder(path, []string{internalPrefix}) {
				next.ServeHTTP(w, r)
				return
			}
			token, err := verifier.VerifyAccessToken(r.Context(), header[len(bearer):])
			if err != nil {
				// An expired or malformed client token is routine: one line, with the kind of failure only.
				log.Warn("JWT authentication failed", "reason", Describe(err))
				next.ServeHTTP(w, r)
				return
			}
			if token.ISU == nil {
				next.ServeHTTP(w, r)
				return
			}
			open := strings.HasPrefix(path, openPrefix) || path == navPath
			userID, authenticated, answered, err := identify(w, r, token, path, open, users, sessions)
			if err != nil {
				log.Error("JWT identity lookup failed", "cause", apierr.Describe(err), "error", err)
				internalError(w)
				return
			}
			if answered {
				return
			}
			if authenticated {
				principal := &Principal{UserID: userID, AuthTime: token.AuthTime}
				r = r.WithContext(With(r.Context(), principal))
			}
			next.ServeHTTP(w, r)
		})
	}
}

func identify(w http.ResponseWriter, r *http.Request, token *Token, path string, open bool, users UserIdentity, sessions ClientSessions) (id uuid.UUID, authenticated, answered bool, err error) {
	ctx := r.Context()
	if token.SID != nil && sessions != nil {
		client, err := sessions.IsClientSession(ctx, *token.SID, *token.ISU)
		if err != nil {
			return id, false, false, err
		}
		if client {
			if open {
				return id, false, false, nil
			}
			filterError(w, http.StatusForbidden, apierr.ClientSession, "This ITMO.ID session belongs to a connected client; call with its connection token")
			return id, false, true, nil
		}
	}
	if users == nil {
		return id, false, false, fmt.Errorf("auth: no user identity is bound")
	}
	id, enrolled, err := users.EnrolledIDByISU(ctx, *token.ISU)
	if err != nil {
		return id, false, false, err
	}
	if enrolled {
		return id, true, false, nil
	}
	for _, route := range enrollmentRoutes {
		if route[0] == r.Method && route[1] == path {
			id, err = users.ResolveIDByISU(ctx, *token.ISU)
			return id, err == nil, false, err
		}
	}
	if open {
		return id, false, false, nil
	}
	filterError(w, http.StatusForbidden, apierr.NotEnrolled, "Turn the ITMO.Widgets services on in the app first")
	return id, false, true, nil
}

// Permitted reports whether a route is served without a credential: /api/app/**, POST /api/pair/challenges,
// POST /api/pair/challenges/*/claim, GET /api/pair/jwks, GET /api/nav and /internal/**. Everything else, unknown
// routes and other paths outside /api included, needs one.
func Permitted(method, path string) bool {
	if path == "/api/app" || strings.HasPrefix(path, openPrefix) || strings.HasPrefix(path, internalPrefix+"/") {
		return true
	}
	switch method {
	case http.MethodGet:
		return path == "/api/pair/jwks" || path == navPath
	case http.MethodPost:
		if path == "/api/pair/challenges" {
			return true
		}
		rest, ok := strings.CutPrefix(path, "/api/pair/challenges/")
		if !ok {
			return false
		}
		id, ok := strings.CutSuffix(rest, "/claim")
		return ok && id != "" && !strings.Contains(id, "/")
	}
	return false
}

// Authorize is the rule of SecurityConfig, run before routing: a route that is not permitted answers 401
// unauthorized with `WWW-Authenticate: Bearer` to a request without a principal, whether the route exists or not.
func Authorize() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if From(r.Context()) == nil && !Permitted(r.Method, r.URL.Path) {
				w.Header().Set("WWW-Authenticate", "Bearer")
				filterError(w, http.StatusUnauthorized, apierr.Unauthorized, "Authentication required")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// LimitPeople answers 429 rate_limited once allow refuses the caller's next request. It counts a person, not a session:
// the app and every browser of one user share the allowance. Agents and MCP servers have limits of their own (Decide)
// and a long poll, so they are left out, as are requests nobody signed.
func LimitPeople(allow func(key string) bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := From(r.Context())
			if p != nil && (p.IsBearer() || p.Connection.Client == webClient) && !allow(p.UserID.String()) {
				filterError(w, http.StatusTooManyRequests, apierr.RateLimited, "Too many requests")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// SSOCookieName is the cookie that names the visitor of the site's pages to GET /internal/authz.
const SSOCookieName = "iw_sso"

// cookieMaxAge: browsers cap a cookie at 400 days; the connection's own idle limit ends it earlier.
const cookieMaxAge = 400 * 24 * time.Hour

// IssueCookie is the Set-Cookie value that gives the web its connection token: Path=/api, never readable by
// JavaScript, with the attributes in the order the Kotlin backend wrote them. now is the wall clock.
func IssueCookie(token string, now time.Time) string {
	return fmt.Sprintf("%s=%s; Path=/api; Max-Age=%d; Expires=%s; Secure; HttpOnly; SameSite=Strict",
		CookieName, token, int64(cookieMaxAge/time.Second), now.Add(cookieMaxAge).UTC().Format(http.TimeFormat))
}

// ClearCookie is the Set-Cookie value that removes the web's connection token.
func ClearCookie() string {
	return CookieName + "=; Path=/api; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:00 GMT; Secure; HttpOnly; SameSite=Strict"
}

// IssueSSOCookie is the Set-Cookie value of iw_sso: Path=/ and SameSite=Lax, so it comes with a navigation to any
// page of the site, also from a link elsewhere.
func IssueSSOCookie(token string, now time.Time) string {
	return fmt.Sprintf("%s=%s; Path=/; Max-Age=%d; Expires=%s; Secure; HttpOnly; SameSite=Lax",
		SSOCookieName, token, int64(cookieMaxAge/time.Second), now.Add(cookieMaxAge).UTC().Format(http.TimeFormat))
}

// ClearSSOCookie is the Set-Cookie value that removes iw_sso.
func ClearSSOCookie() string {
	return SSOCookieName + "=; Path=/; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:00 GMT; Secure; HttpOnly; SameSite=Lax"
}
