// Package fakes holds in-memory stand-ins for the ports that the security chain needs before any feature provides
// them (users: auth.UserIdentity; connections: auth.ConnectionResolver and auth.ClientSessions), and an ITMO.ID
// realm for tests: a JWKS served by httptest and a signer of access tokens. Tests never reach ITMO.ID.
package fakes

import (
	"context"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
)

// Users is an in-memory auth.UserIdentity: ISU numbers of enrolled users and of users who exist but have not
// turned the services on.
type Users struct {
	mu       sync.Mutex
	enrolled map[int]uuid.UUID
	known    map[int]uuid.UUID
	// Err, when set, is returned by every call (a failing user lookup).
	Err error
}

// NewUsers is an empty user store.
func NewUsers() *Users {
	return &Users{enrolled: map[int]uuid.UUID{}, known: map[int]uuid.UUID{}}
}

// Enroll adds an enrolled user and returns its id.
func (u *Users) Enroll(isu int) uuid.UUID {
	u.mu.Lock()
	defer u.mu.Unlock()
	id := u.idLocked(isu)
	u.enrolled[isu] = id
	return id
}

// Add adds a user who has not turned the services on and returns its id.
func (u *Users) Add(isu int) uuid.UUID {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.idLocked(isu)
}

func (u *Users) idLocked(isu int) uuid.UUID {
	id, ok := u.known[isu]
	if !ok {
		id = uuid.New()
		u.known[isu] = id
	}
	return id
}

// EnrolledIDByISU implements auth.UserIdentity.
func (u *Users) EnrolledIDByISU(_ context.Context, isu int) (uuid.UUID, bool, error) {
	if u.Err != nil {
		return uuid.Nil, false, u.Err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	id, ok := u.enrolled[isu]
	return id, ok, nil
}

// ResolveIDByISU implements auth.UserIdentity: the user's id, created when there is none.
func (u *Users) ResolveIDByISU(_ context.Context, isu int) (uuid.UUID, error) {
	if u.Err != nil {
		return uuid.Nil, u.Err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.idLocked(isu), nil
}

// Connections is an in-memory auth.ConnectionResolver and auth.ClientSessions.
type Connections struct {
	mu       sync.Mutex
	tokens   map[string]*auth.Connection
	sessions map[string]bool
	// Policy decides a request of a known connection. Nil means DefaultPolicy.
	Policy func(c *auth.Connection, method, path string) auth.Decision
}

// NewConnections is an empty connection store.
func NewConnections() *Connections {
	return &Connections{tokens: map[string]*auth.Connection{}, sessions: map[string]bool{}}
}

// Add makes token resolve to c.
func (f *Connections) Add(token string, c *auth.Connection) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens[token] = c
}

// AddSession marks an ITMO.ID sid as a connected client's own session.
func (f *Connections) AddSession(sid string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions[sid] = true
}

// Resolve implements auth.ConnectionResolver.
func (f *Connections) Resolve(_ context.Context, token string) (*auth.Connection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokens[token], nil
}

// Decide implements auth.ConnectionResolver.
func (f *Connections) Decide(_ context.Context, c *auth.Connection, method, path string) (auth.Decision, error) {
	if f.Policy != nil {
		return f.Policy(c, method, path), nil
	}
	return DefaultPolicy(c, method, path), nil
}

// IsClientSession implements auth.ClientSessions.
func (f *Connections) IsClientSession(_ context.Context, sid string, _ int) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions[sid], nil
}

// DefaultPolicy is the fallback of the Kotlin ConnectionRoutePolicy reduced to what the skeleton needs: a web
// connection (scope user) reaches any route outside /api/client/, every other client is denied.
func DefaultPolicy(c *auth.Connection, _, path string) auth.Decision {
	if c.Client == "web" && !strings.HasPrefix(path, "/api/client/") {
		return auth.Allowed
	}
	return auth.Denied
}
