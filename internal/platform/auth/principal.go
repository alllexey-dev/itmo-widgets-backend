// Package auth is who the caller is: the ITMO.ID bearer token (RS256, checked against the realm's JWKS), the
// connection token of an agent, an MCP server or the web (`Bearer iwc_...` or the `iw_client` cookie), the rule
// which routes need a credential at all, and the principal handlers read (docs/go-rewrite/platform.md, section 3).
//
// The package knows no feature. What it needs from features comes through three small interfaces, bound in
// internal/app: UserIdentity (users), ConnectionResolver and ClientSessions (connections).
package auth

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
)

// UserIdentity maps a verified ITMO.ID caller to a Backend user. Provided by the users feature
// (Kotlin UserService.enrolledIdByIsu and resolveIdByIsu).
type UserIdentity interface {
	// EnrolledIDByISU is the id of the user who has turned the services on, and false when there is none.
	EnrolledIDByISU(ctx context.Context, isu int) (uuid.UUID, bool, error)
	// ResolveIDByISU is the user's id on the enrollment routes; it creates the user when there is none yet.
	ResolveIDByISU(ctx context.Context, isu int) (uuid.UUID, error)
}

// Connection is a caller authenticated by a connection token (Kotlin ConnectionAuthentication).
type Connection struct {
	UserID       uuid.UUID
	ConnectionID uuid.UUID
	Client       string   // the wire client name: agent, mcp, web
	Name         string   // the name the owner sees
	Scopes       []string // the wire scope names
	ApprovedAt   time.Time
	// FreshForAdmin: the last phone approval is recent enough for admin and moderation routes.
	FreshForAdmin bool
}

// Decision is what a connection may do with one request.
type Decision int

const (
	Allowed Decision = iota
	Disabled
	Denied
	RateLimited
)

// ConnectionResolver resolves `iwc_` tokens. Provided by the connections feature (Kotlin ConnectionAuthService).
type ConnectionResolver interface {
	// Resolve is the token's caller, or nil when the token is unknown, revoked or idle. It writes: last use is
	// touched at most every 5 minutes and an idle web connection is revoked.
	Resolve(ctx context.Context, token string) (*Connection, error)
	// Decide applies access, the route policy and the rate limit to path, the one the router matches.
	Decide(ctx context.Context, c *Connection, method, path string) (Decision, error)
}

// ClientSessions tells whether an ITMO.ID session (`sid`) of the person with this ISU number was minted for a connected
// client, also after the client was disconnected. Provided by connections.
type ClientSessions interface {
	IsClientSession(ctx context.Context, sid string, isu int) (bool, error)
}

// Principal is the authenticated caller of a request.
type Principal struct {
	UserID uuid.UUID
	// AuthTime is the ITMO.ID `auth_time` of a bearer caller, when the token carries one.
	AuthTime *time.Time
	// Connection is set for a caller authenticated by a connection token, nil for an ITMO.ID bearer.
	Connection *Connection
}

// IsBearer reports whether the caller came with an ITMO.ID token, as opposed to a connection token.
func (p *Principal) IsBearer() bool { return p != nil && p.Connection == nil }

// RequirePhone is the caller of a route that only the app may use: Require, and 403 access_denied to a connection.
// The route policy refuses connections there first; a handler asks again so one missed pattern opens nothing.
func RequirePhone(ctx context.Context) (*Principal, error) {
	p, err := Require(ctx)
	if err != nil {
		return nil, err
	}
	if !p.IsBearer() {
		return nil, apierr.Denied()
	}
	return p, nil
}

type principalKey struct{}

// With is ctx carrying the principal.
func With(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// From is the principal of ctx, or nil for an anonymous request.
func From(ctx context.Context) *Principal {
	p, _ := ctx.Value(principalKey{}).(*Principal)
	return p
}

// Require is the principal of a protected route. Behind Authorize it is always there; without one the answer is
// 401, as an AuthenticationException thrown in a controller.
func Require(ctx context.Context) (*Principal, error) {
	if p := From(ctx); p != nil {
		return p, nil
	}
	return nil, apierr.AuthenticationFailed()
}

// RequireConnection is the connection of a connection-only route; a bearer caller gets 403 access_denied.
func RequireConnection(ctx context.Context) (*Connection, error) {
	p, err := Require(ctx)
	if err != nil {
		return nil, err
	}
	if p.Connection == nil {
		return nil, apierr.Denied()
	}
	return p.Connection, nil
}

// RequireSignedInWithin requires the caller to have signed in within maxAge: the bearer's ITMO.ID auth_time or the
// connection's last phone approval. Without either, or with an older one, the answer is 403
// recent_sign_in_required.
func (p *Principal) RequireSignedInWithin(maxAge time.Duration, c clock.Clock) error {
	var signedInAt *time.Time
	switch {
	case p == nil:
	case p.Connection != nil:
		signedInAt = &p.Connection.ApprovedAt
	default:
		signedInAt = p.AuthTime
	}
	if signedInAt == nil || signedInAt.Before(c.Now().Add(-maxAge)) {
		return apierr.RecentSignInRequiredf("Sign in again right before this action")
	}
	return nil
}
