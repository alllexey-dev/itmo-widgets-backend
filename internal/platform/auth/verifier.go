package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/golang-jwt/jwt/v5"
)

// Token is a verified ITMO.ID token with the claims Backend reads. A claim that is absent or of another JSON type
// is nil: `isu` must be a JSON integer that fits 32 bits, `auth_time` a JSON integer (epoch seconds), `sid`, `azp`
// and `typ` strings.
type Token struct {
	ISU      *int
	SID      *string
	AZP      *string
	Typ      *string
	AuthTime *time.Time // when the user last entered credentials at ITMO.ID; a refreshed token keeps it
	Claims   map[string]any
}

// ErrNotAccessToken: the token is of the realm but is not an access token (an ID token, a missing `typ`).
var ErrNotAccessToken = errors.New("auth: the ITMO.ID token is not an access token")

// ErrClientNotAllowed: the token's client (`azp`) is outside the allowlist and the policy enforces it.
var ErrClientNotAllowed = errors.New("auth: the ITMO.ID client is not allowed")

// Verifier checks ITMO.ID tokens: RS256 with the key of the token's `kid`, the exact issuer, 60 s of leeway on
// exp, nbf and iat (each checked only when present; ITMO.ID always sends exp). The audience is not checked.
type Verifier struct {
	keys   *KeySet
	policy *ClientPolicy
	parser *jwt.Parser
}

// Leeway is the clock skew accepted on exp, nbf and iat.
const Leeway = 60 * time.Second

// NewVerifier verifies tokens of issuer with keys; policy counts and, when enforcing, restricts their clients.
func NewVerifier(keys *KeySet, issuer string, policy *ClientPolicy) *Verifier {
	return &Verifier{keys: keys, policy: policy, parser: jwt.NewParser(
		jwt.WithValidMethods([]string{"RS256"}),
		jwt.WithIssuer(issuer),
		jwt.WithLeeway(Leeway),
		jwt.WithIssuedAt(),
		jwt.WithJSONNumber(),
	)}
}

// VerifyAndDecode is the verified token of any type (access or ID token). Every error means the token
// authenticates nobody: malformed, bad signature, expired, wrong issuer, unknown key, key set unreachable.
func (v *Verifier) VerifyAndDecode(ctx context.Context, raw string) (*Token, error) {
	claims := jwt.MapClaims{}
	_, err := v.parser.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return v.keys.Key(ctx, kid)
	})
	if err != nil {
		return nil, err
	}
	token := &Token{Claims: claims}
	if n, ok := integer(claims["isu"]); ok && n >= math.MinInt32 && n <= math.MaxInt32 {
		isu := int(n)
		token.ISU = &isu
	}
	if n, ok := integer(claims["auth_time"]); ok {
		at := time.Unix(n, 0).UTC()
		token.AuthTime = &at
	}
	token.SID = text(claims["sid"])
	token.AZP = text(claims["azp"])
	token.Typ = text(claims["typ"])
	return token, nil
}

// VerifyAccessToken is VerifyAndDecode for a bearer access token: `typ` must be Bearer (any case), and the client
// policy counts the token's client and, when enforcing, rejects one outside the allowlist.
func (v *Verifier) VerifyAccessToken(ctx context.Context, raw string) (*Token, error) {
	token, err := v.VerifyAndDecode(ctx, raw)
	if err != nil {
		return nil, err
	}
	if token.Typ == nil || !strings.EqualFold(*token.Typ, "Bearer") {
		return nil, ErrNotAccessToken
	}
	if err := v.policy.Check(token.AZP); err != nil {
		return nil, err
	}
	return token, nil
}

// integer is a claim written as a JSON integer (no fraction, no exponent) that fits 64 bits.
func integer(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := strconv.ParseInt(string(n), 10, 64)
	return i, err == nil
}

func text(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

// Unavailable reports whether err says nothing about the token: Backend could not get the realm's keys to check it.
func Unavailable(err error) bool {
	return errors.Is(err, ErrKeysLimited) || errors.Is(err, errKeysNotFetch)
}

// Describe is what the log may say about a rejected token: the kind of failure, never the token or its claims.
func Describe(err error) string {
	switch {
	case errors.Is(err, jwt.ErrTokenExpired):
		return "expired"
	case errors.Is(err, jwt.ErrTokenNotValidYet), errors.Is(err, jwt.ErrTokenUsedBeforeIssued):
		return "not valid yet"
	case errors.Is(err, jwt.ErrTokenInvalidIssuer):
		return "wrong issuer"
	case errors.Is(err, ErrNotAccessToken):
		return "not an access token"
	case errors.Is(err, ErrClientNotAllowed):
		return "client not allowed"
	case errors.Is(err, ErrUnknownKey):
		return "unknown key id"
	case errors.Is(err, ErrNotRSA):
		return "key is not RSA"
	case errors.Is(err, ErrKeysLimited):
		return "key set fetch limit"
	case errors.Is(err, errKeysNotFetch):
		return "key set unreachable"
	case errors.Is(err, jwt.ErrTokenSignatureInvalid):
		return "bad signature or algorithm"
	case errors.Is(err, jwt.ErrTokenMalformed):
		return "malformed"
	default:
		return "invalid"
	}
}

// ClientPolicy is the ITMO.ID clients (`azp`) whose access tokens Backend accepts. Mode `log` accepts every client
// and only counts it; `enforce` rejects a client outside the allowlist, and a token without `azp`. The hourly log
// line carries client ids and counts, never a token or a user.
type ClientPolicy struct {
	allowed map[string]bool
	enforce bool

	mu     sync.Mutex
	counts map[string]int64
}

const (
	// ClientNone and ClientOther are the labels of a token without a client and of the clients past the cap.
	ClientNone  = "(none)"
	ClientOther = "(other)"

	maxClients     = 32
	maxClientLabel = 64
)

// NewClientPolicy reads id.itmo.allowed-clients and id.itmo.azp-mode (`log` or `enforce`, any case). Each entry of
// allowed may itself be the comma-separated property value; blanks around the ids are dropped.
func NewClientPolicy(allowed []string, mode string) (*ClientPolicy, error) {
	p := &ClientPolicy{allowed: map[string]bool{}, counts: map[string]int64{}}
	for _, entry := range allowed {
		for _, client := range strings.Split(entry, ",") {
			if client = strings.TrimSpace(client); client != "" {
				p.allowed[client] = true
			}
		}
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "log":
	case "enforce":
		p.enforce = true
	default:
		return nil, fmt.Errorf("id.itmo.azp-mode must be log or enforce, was '%s'", mode)
	}
	return p, nil
}

// Check counts the verified token's client; when enforcing, a client outside the allowlist fails.
func (p *ClientPolicy) Check(azp *string) error {
	label := ClientNone
	if azp != nil && strings.TrimSpace(*azp) != "" {
		label = *azp
		if utf8.RuneCountInString(label) > maxClientLabel {
			label = string([]rune(label)[:maxClientLabel])
		}
	}
	p.mu.Lock()
	// Verified tokens come from ITMO.ID, so the set of clients is small; the cap keeps the map bounded anyway.
	if _, known := p.counts[label]; !known && len(p.counts) >= maxClients {
		label = ClientOther
	}
	p.counts[label]++
	p.mu.Unlock()
	if p.enforce && (azp == nil || !p.allowed[*azp]) {
		return ErrClientNotAllowed
	}
	return nil
}

// ClientCount is how many verified tokens one client presented.
type ClientCount struct {
	Client string
	Count  int64
}

// DrainCounts is the counts since the previous call, sorted by client; the counters restart from zero.
func (p *ClientPolicy) DrainCounts() []ClientCount {
	p.mu.Lock()
	defer p.mu.Unlock()
	var drained []ClientCount
	for client, count := range p.counts {
		if count > 0 {
			drained = append(drained, ClientCount{Client: client, Count: count})
			p.counts[client] = 0
		}
	}
	sort.Slice(drained, func(i, j int) bool { return drained[i].Client < drained[j].Client })
	return drained
}

// LogCountsCron is when LogCounts runs: at the top of every hour, Europe/Moscow, in every process.
const LogCountsCron = "0 0 * * * *"

// LogCounts writes the drained counts as one line, or nothing when no token was verified.
func (p *ClientPolicy) LogCounts(log *slog.Logger) {
	drained := p.DrainCounts()
	if len(drained) == 0 {
		return
	}
	parts := make([]string, len(drained))
	for i, c := range drained {
		parts[i] = fmt.Sprintf("%s: %d", c.Client, c.Count)
	}
	log.Info("azp counts: {" + strings.Join(parts, ", ") + "}")
}
