package ports

import "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"

// The security ports live in internal/platform/auth, which the security middlewares (the ITMO.ID bearer filter and
// the connection-token filter) consume; platform knows no feature. They are re-exported here so a feature that
// implements one finds it next to its other ports.
//
// Provided by users: UserIdentity (Kotlin UserService.enrolledIdByIsu, a single read that never creates a user, and
// UserService.resolveIdByIsu, which registers the user in its own tx on a miss: REQUIRES_NEW in
// UserRegistrationService).
//
// Provided by connections: ConnectionResolver (Kotlin ConnectionAuthService.resolve, @Transactional: it revokes an
// idle web connection and touches last use; and decide, which reads the agent access grant and the rate limiters)
// and ClientSessions (ConnectionAuthService.isClientSession, a read-only lookup of a live connection's ITMO.ID sid).

// UserIdentity maps a verified ITMO.ID caller to a Backend user; provided by users, consumed by the bearer filter.
type UserIdentity = auth.UserIdentity

// ConnectionResolver resolves `iwc_` tokens; provided by connections, consumed by the connection filter.
type ConnectionResolver = auth.ConnectionResolver

// ClientSessions tells whether an ITMO.ID sid belongs to a connected client; provided by connections, consumed by
// the bearer filter (403 client_session).
type ClientSessions = auth.ClientSessions

// Connection is a caller authenticated by a connection token (Kotlin ConnectionAuthentication).
type Connection = auth.Connection

// Decision is what a connection may do with one request (Kotlin ConnectionDecision).
type Decision = auth.Decision
