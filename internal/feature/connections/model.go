package connections

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Client kinds are stored by their enum name (`AGENT`, `MCP`, `WEB`, `APP`) in connections.client and
// connection_pair_challenges.client, and by their wire value in connection_clients.kind.

var clientTypes = []wire.ClientType{wire.ClientTypeAgent, wire.ClientTypeMcp, wire.ClientTypeWeb, wire.ClientTypeApp}

func clientName(c wire.ClientType) string { return strings.ToUpper(string(c)) }

func clientOfName(name string) (wire.ClientType, bool) {
	for _, c := range clientTypes {
		if clientName(c) == name {
			return c, true
		}
	}
	return "", false
}

func knownClient(c wire.ClientType) bool { return slices.Contains(clientTypes, c) }

// legacyClientID is the seeded registry entry a request naming only the kind pairs as; `app` has none.
func legacyClientID(c wire.ClientType) (string, bool) {
	switch c {
	case wire.ClientTypeAgent:
		return "itmo-widgets-agent", true
	case wire.ClientTypeMcp:
		return "itmo-mcp", true
	case wire.ClientTypeWeb:
		return "web", true
	}
	return "", false
}

// legacyKindOf is the kind whose seeded entry id is.
func legacyKindOf(id string) (wire.ClientType, bool) {
	for _, c := range clientTypes {
		if legacy, ok := legacyClientID(c); ok && legacy == id {
			return c, true
		}
	}
	return "", false
}

// legacyKindName is legacyKindOf as the stored name, nil when id is no seeded entry: the SQL then matches no
// legacy row.
func legacyKindName(id string) *string {
	if c, ok := legacyKindOf(id); ok {
		name := clientName(c)
		return &name
	}
	return nil
}

// ITMO statuses are stored by their enum name as well.

func itmoStatusName(s wire.ItmoStatus) string { return strings.ToUpper(string(s)) }

func itmoStatusOfName(name string) wire.ItmoStatus { return wire.ItmoStatus(strings.ToLower(name)) }

func itmoStatusOf(text string) (wire.ItmoStatus, bool) {
	s := wire.ItmoStatus(text)
	return s, slices.Contains(s.EnumValues(), text)
}

// Scopes, in their declaration order: the stored form lists them in this order, comma-separated.

// Both connection and challenge scope columns are varchar(100).
const maxStoredScopes = 100

var scopeOrder = []wire.ConnectionScope{
	wire.ConnectionScopeSport, wire.ConnectionScopeFriendsRead, wire.ConnectionScopeScheduleWrite,
	wire.ConnectionScopeReviewsRead, wire.ConnectionScopeLinksRead, wire.ConnectionScopeSportQueue,
	wire.ConnectionScopeUser,
	wire.ConnectionScopeWatchSchedule, wire.ConnectionScopeWatchMarks, wire.ConnectionScopeWatchBars,
	wire.ConnectionScopeWatchQR,
}

func scopeIndex(s wire.ConnectionScope) int { return slices.Index(scopeOrder, s) }

func scopeOf(text string) (wire.ConnectionScope, bool) {
	s := wire.ConnectionScope(text)
	return s, scopeIndex(s) >= 0
}

// scopeEventTypes are the FCM types an agent holding the scope receives as events.
func scopeEventTypes(s wire.ConnectionScope) []string {
	switch s {
	case wire.ConnectionScopeSport:
		return []string{"SPORT_FREE_SIGN_LESSONS_PAYLOAD", "SPORT_AUTO_SIGN_LESSONS_PAYLOAD"}
	case wire.ConnectionScopeFriendsRead:
		return []string{"FRIENDSHIP_EVENT_PAYLOAD"}
	}
	return nil
}

// formatScopes is the stored form: wire names in declaration order, comma-separated.
func formatScopes(scopes []wire.ConnectionScope) string {
	var parts []string
	for _, s := range scopeOrder {
		if slices.Contains(scopes, s) {
			parts = append(parts, string(s))
		}
	}
	return strings.Join(parts, ",")
}

// parseScopes reads the stored form in its order; unknown names are skipped.
func parseScopes(stored string) []wire.ConnectionScope {
	var out []wire.ConnectionScope
	for _, part := range strings.Split(stored, ",") {
		if s, ok := scopeOf(part); ok && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// sortScopes is scopes in declaration order.
func sortScopes(scopes []wire.ConnectionScope) []wire.ConnectionScope {
	out := slices.Clone(scopes)
	slices.SortFunc(out, func(a, b wire.ConnectionScope) int { return scopeIndex(a) - scopeIndex(b) })
	return out
}

// containsAll reports whether every element of sub is in set.
func containsAll[T comparable](set, sub []T) bool {
	for _, v := range sub {
		if !slices.Contains(set, v) {
			return false
		}
	}
	return true
}

// distinct keeps the first of each value.
func distinct[T comparable](values []T) []T {
	var out []T
	for _, v := range values {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// Grant ids (docs/contracts/connections.md#grants): `widgets:<scope>` for every scope and `identity`, made by
// Backend, and the ITMO grants the phone makes and seals for the client.
const (
	widgetsPrefix     = "widgets:"
	itmoPrefix        = "itmo:"
	itmoRefreshPrefix = "itmo:refresh:"
	grantIdentity     = "identity"
	grantItmoRefresh  = "itmo:refresh:student-personal-cabinet"
	grantItmoSSO      = "itmo:sso"
)

var oidcClient = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

func widgetsGrant(s wire.ConnectionScope) string { return widgetsPrefix + string(s) }

// grantScope is the scope of a `widgets:*` id.
func grantScope(id string) (wire.ConnectionScope, bool) {
	rest, ok := strings.CutPrefix(id, widgetsPrefix)
	if !ok {
		return "", false
	}
	return scopeOf(rest)
}

func isItmoGrant(id string) bool { return strings.HasPrefix(id, itmoPrefix) }

// isWidgetsGrant is a scope or identity; a connection needs at least one.
func isWidgetsGrant(id string) bool {
	_, ok := grantScope(id)
	return ok || id == grantIdentity
}

func isKnownGrant(id string) bool {
	if isWidgetsGrant(id) || id == grantItmoSSO {
		return true
	}
	rest, ok := strings.CutPrefix(id, itmoRefreshPrefix)
	return ok && oidcClient.MatchString(rest)
}

// clientScopes are the Widgets scopes a registry entry may hold, in registry order.
func clientScopes(c *ports.ConnectionClient) []wire.ConnectionScope {
	var out []wire.ConnectionScope
	for _, g := range c.Grants {
		if s, ok := grantScope(g.ID); ok {
			out = append(out, s)
		}
	}
	return out
}

func clientGrant(c *ports.ConnectionClient, id string) *ports.ClientGrant {
	for i := range c.Grants {
		if c.Grants[i].ID == id {
			return &c.Grants[i]
		}
	}
	return nil
}

// policyViolation is the rule every registry write and every pairing checks: the ITMO.ID session cookie only for a
// client on the user's own machine, and the web never gets an ITMO grant. Empty when grantIDs keep it.
func policyViolation(c *ports.ConnectionClient, grantIDs []string) string {
	for _, id := range grantIDs {
		scope, ok := grantScope(id)
		dep, watch := watchDependency(scope)
		if !ok || !watch {
			continue
		}
		if !watchAgent(c) {
			return "Only the self-hosted ITMO.Widgets agent can watch"
		}
		if dep != "" && !slices.Contains(grantIDs, dep) {
			return "A watch grant needs its corresponding ITMO grant"
		}
	}
	switch {
	case slices.Contains(grantIDs, grantItmoSSO) && c.Deployment != wire.ClientDeploymentSelfHosted:
		return "itmo:sso is only for self_hosted clients"
	case c.Kind == wire.ClientTypeWeb && slices.ContainsFunc(grantIDs, isItmoGrant):
		return "A web client has no itmo grants"
	}
	return ""
}

// requestedGrant is one grant a challenge requests; the phone may leave out an optional one.
type requestedGrant struct {
	ID       string `json:"id"`
	Required bool   `json:"required"`
}

// formatRequested is the stored form, connection_pair_challenges.requested_grants.
func formatRequested(grants []requestedGrant) string {
	if grants == nil {
		grants = []requestedGrant{}
	}
	b, err := jsonx.Marshal(grants)
	if err != nil {
		panic(fmt.Sprintf("connections: requested grants: %v", err))
	}
	return string(b)
}

func parseRequested(stored []byte) ([]requestedGrant, error) {
	var out []requestedGrant
	dec := json.NewDecoder(bytes.NewReader(stored))
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("connections: stored requested grants: %w", err)
	}
	return out, nil
}

func grantIDs(grants []requestedGrant) []string {
	out := make([]string, 0, len(grants))
	for _, g := range grants {
		out = append(out, g.ID)
	}
	return out
}

// connection is a row of connections. TokenHash is null until the client claims its approval; ItmoSid and
// ItmoExpiresAt are the client's own ITMO.ID session as the phone reported it, kept on a revoked row until the phone
// ends it or it expires. ClientID is null only on a row an image before V39 wrote.
type connection struct {
	ID            uuid.UUID
	UserID        uuid.UUID
	Client        wire.ClientType
	Name          string
	Version       *string
	Platform      *string
	Scopes        string
	TokenHash     *string
	CreatedAt     time.Time
	ApprovedAt    time.Time
	LastUsedAt    *time.Time
	LastPollAt    *time.Time
	RevokedAt     *time.Time
	ItmoSid       *string
	ItmoExpiresAt *time.Time
	ItmoStatus    wire.ItmoStatus
	ItmoEndedAt   *time.Time
	ClientID      *string
	ItmoGrants    []string
	Identity      bool

	// DeliveryPairingID is set only by an explicit confirmation after a recent protocol-2 ITMO claim.
	DeliveryPairingID *uuid.UUID
}

// registryID is the registry entry; a row from before V39 is the seeded entry of its kind.
func (c *connection) registryID() string {
	if c.ClientID != nil {
		return *c.ClientID
	}
	id, _ := legacyClientID(c.Client)
	return id
}

func (c *connection) scopeSet() []wire.ConnectionScope { return parseScopes(c.Scopes) }

// pairKind and pairStatus are stored by name.
type pairStatus string

const (
	statusPending  pairStatus = "PENDING"
	statusApproved pairStatus = "APPROVED"
	statusClaimed  pairStatus = "CLAIMED"
	statusExpired  pairStatus = "EXPIRED"
)

// challenge is a row of connection_pair_challenges: a new client (CONNECT) or a new approval of a connection
// (RENEW). KeyCommitment is SHA-256 over the client's key and pairing secret, SealedBundle the HPKE ciphertext for the
// client until its claim. ClientID and RequestedGrants are null only on rows an image before V39 wrote.
type challenge struct {
	ID              uuid.UUID
	Kind            wire.PairKind
	Client          wire.ClientType
	Code            string
	ClaimSecretHash string
	KeyCommitment   []byte
	Name            string
	Version         *string
	Platform        *string
	Scopes          string
	Status          pairStatus
	ClientIP        string
	CreatedAt       time.Time
	ExpiresAt       time.Time
	OpenedBy        *uuid.UUID
	OpenedAt        *time.Time
	ApprovedAt      *time.Time
	ConnectionID    *uuid.UUID
	SealedBundle    []byte
	ClientID        *string
	RequestedGrants []byte
	Protocol        int
}

func (c *challenge) registryID() string {
	if c.ClientID != nil {
		return *c.ClientID
	}
	id, _ := legacyClientID(c.Client)
	return id
}

func (c *challenge) scopeSet() []wire.ConnectionScope { return parseScopes(c.Scopes) }
