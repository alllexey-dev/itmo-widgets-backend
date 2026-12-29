package connections

import (
	"context"
	"crypto/rand"
	"log/slog"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/ratelimit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Pairing (docs/contracts/connections.md#pairing): a client creates a challenge with a commitment to its key, the
// phone opens and approves it (with the HPKE bundle and the client's ITMO.ID session when it grants an ITMO grant),
// and the client claims it exactly once with its claim secret. What a client may request comes from its registry
// entry. A protocol-1 request (client, scopes) maps to its seeded entry and the grants the released clients always
// got; a protocol-2 challenge (grants, or a client of kind app) opens only in an app that says ?protocol=2. Backend
// never sees a key, a pairing secret or an ITMO token; logs carry ids, kinds and client types only. Each step of a
// CONNECT pairing is counted per day.

const (
	protocol1 = 1
	protocol2 = 2

	codeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	codeLength   = 8
	codeAttempts = 5
	codeTTL      = 2 * time.Minute
	// openedTTL: a code lives this long after its first open; the phone signs in at ITMO.ID in between.
	openedTTL = 10 * time.Minute
	// claimGrace: a client claiming every second or two may see an approval made in the code's last moment.
	claimGrace       = time.Minute
	pairRateWindow   = 10 * time.Minute
	pairingRetention = 24 * time.Hour
	// maxSession: an ITMO.ID session lives 90 days from its sign-in.
	maxSession            = 91 * 24 * time.Hour
	maxUnclaimedPerWindow = 10
	commitmentBytes       = 32
	// A bundle holds the HPKE enc (32 bytes) and the AEAD tag (16 bytes) at least.
	minBundle         = 48
	maxBundle         = 16384
	maxName           = 60
	maxVersion        = 40
	maxPlatform       = 16
	renewalsPerHour   = 10
	opensPerWindow    = 30
	decisionsPerHour  = 20
	maxClientIPLength = 64
)

var (
	codePattern = whole("[" + codeAlphabet + "]{8}")
	sidPattern  = whole(`[A-Za-z0-9._:-]{1,64}`)
)

// pairingStepMetric is the pairing counter: the step as dim1, the stored client name as dim2.
var pairingStepMetric = metrics.MustDailyMetric("pairing")

var pairingSteps = []ports.PairingStep{
	ports.PairingStepCreated, ports.PairingStepOpened, ports.PairingStepApproved, ports.PairingStepClaimed,
	ports.PairingStepExpired,
}

// claim is a claim's answer: still waiting for the phone (claimed nil), or the one claiming answer.
type claim struct {
	waiting bool
	opened  bool

	userID uuid.UUID
	kind   wire.PairKind
	token  *string
	// sso is the iw_sso token of a new web connection.
	sso          *string
	connection   wire.ConnectionInfo
	sealedBundle []byte
	identity     *string
}

type pairing struct {
	db         *db.DB
	store      *store
	registry   *registry
	service    *service
	access     access
	cfg        config.Connections
	clock      clock.Clock
	log        *slog.Logger
	assertions *clientAssertions
	identities *identityTokens
	users      ports.UserReader
	locker     ports.UserLocker
	steps      *metrics.DailyCounter
	// services is bound after the build (BindServices); nil restricts no client.
	services ports.ServicePairing

	renewLimiter    *ratelimit.Window
	claimLimiter    *ratelimit.Window
	openLimiter     *ratelimit.Window
	decisionLimiter *ratelimit.Window
}

func pairingNotFound() error { return apierr.NotFoundf("Pairing request not found or expired") }

// create is POST /api/pair/challenges: anonymous, limited per address.
func (p *pairing) create(ctx context.Context, req wire.CreateChallengeRequest, clientIP string) (wire.CreatedChallenge, error) {
	var out wire.CreatedChallenge
	if err := p.registry.loaded(ctx); err != nil {
		return out, err
	}
	err := p.db.InTx(ctx, func(ctx context.Context) error {
		if req.Kind != wire.PairKindConnect {
			return apierr.InvalidRequestDataf("Only CONNECT challenges are created here")
		}
		commitment, err := decodeBytes(req.KeyCommitment, commitmentBytes, commitmentBytes, "keyCommitment")
		if err != nil {
			return err
		}
		name, err := cleanText(req.Name, maxName, "name")
		if err != nil {
			return err
		}
		if name == nil {
			return apierr.InvalidRequestDataf("name is required")
		}
		version, err := optionalText(req.Version, maxVersion, "version")
		if err != nil {
			return err
		}
		platform, err := optionalText(req.Platform, maxPlatform, "platform")
		if err != nil {
			return err
		}
		client, err := p.pairingClient(ctx, req)
		if err != nil {
			return err
		}
		if err := p.assertions.require(ctx, client, req.ClientAssertion); err != nil {
			return err
		}
		if req.Grants != nil && req.Scopes != nil {
			return apierr.InvalidRequestDataf("Send grants or scopes, not both")
		}
		protocol := protocol1
		if req.Grants != nil || client.Kind == wire.ClientTypeApp {
			protocol = protocol2
		}
		var requested []requestedGrant
		switch {
		case req.Grants != nil:
			requested, err = requestGrants(client, *req.Grants, false)
		case client.Kind == wire.ClientTypeApp:
			requested, err = appGrants(client, req.Scopes)
		default:
			requested, err = legacyGrants(client, req.Scopes)
		}
		if err != nil {
			return err
		}
		ids := grantIDs(requested)
		if !slices.ContainsFunc(ids, isWidgetsGrant) {
			return apierr.InvalidRequestDataf("A connection requests at least one widgets grant or identity")
		}
		if v := policyViolation(client, ids); v != "" {
			return apierr.InvalidRequestDataf("%s", v)
		}
		if err := p.requireIdentity(requested); err != nil {
			return err
		}
		now := p.clock.Now()
		n, err := p.store.countByClientIPSince(ctx, clientIP, now.Add(-pairRateWindow))
		if err != nil {
			return err
		}
		if n >= maxUnclaimedPerWindow {
			return apierr.TooManyRequestsf("Too many pairing codes, try again later")
		}
		var scopes []wire.ConnectionScope
		for _, g := range requested {
			if s, ok := grantScope(g.ID); ok {
				scopes = append(scopes, s)
			}
		}
		out, err = p.save(ctx, wire.PairKindConnect, client, commitment, *name, version, platform, scopes, requested,
			protocol, clientIP, nil, now)
		if err != nil {
			return err
		}
		p.count(ctx, ports.PairingStepCreated, wire.PairKindConnect, client.Kind)
		return nil
	})
	return out, err
}

func optionalText(value *string, max int, field string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	return cleanText(*value, max, field)
}

// renew is POST /api/client/pair/renew: a new approval for a live connection and, for a client with ITMO grants, a
// new ITMO.ID session. grants (only itmo:* and identity) make it protocol 2; without them a released client gets
// what it always got: the refresh grant for an agent or MCP server, nothing ITMO for the web.
func (p *pairing) renew(ctx context.Context, connectionID uuid.UUID, req wire.RenewChallengeRequest, clientIP string) (wire.CreatedChallenge, error) {
	var out wire.CreatedChallenge
	if err := p.registry.loaded(ctx); err != nil {
		return out, err
	}
	err := p.db.InTx(ctx, func(ctx context.Context) error {
		commitment, err := decodeBytes(req.KeyCommitment, commitmentBytes, commitmentBytes, "keyCommitment")
		if err != nil {
			return err
		}
		c, err := p.store.connection(ctx, connectionID)
		if err != nil {
			return err
		}
		if c == nil || c.RevokedAt != nil {
			return connectionNotFound()
		}
		if c.registryID() == deliveryClient {
			// A new QR and deferred delivery exclude one another. Lock the owner and registry before the
			// connection: the INSERT below also needs the registry FK, while suspension locks it first.
			if found, err := p.locker.LockByID(ctx, c.UserID); err != nil {
				return err
			} else if !found {
				return connectionNotFound()
			}
			if _, err := p.store.deliveryPolicy(ctx); err != nil {
				return err
			}
			c, err = p.service.live(ctx, c.UserID, connectionID)
			if err != nil {
				return err
			}
		}
		if !p.renewLimiter.Allow(connectionID.String()) {
			return apierr.TooManyRequestsf("Too many renewals, try again later")
		}
		client, err := p.registry.get(ctx, c.registryID())
		if err != nil {
			return err
		}
		if err := p.assertions.require(ctx, client, req.ClientAssertion); err != nil {
			return err
		}
		protocol := protocol1
		if req.Grants != nil || client.Kind == wire.ClientTypeApp {
			protocol = protocol2
		}
		var requested []requestedGrant
		switch {
		case req.Grants != nil:
			if requested, err = requestGrants(client, *req.Grants, true); err != nil {
				return err
			}
		case client.Kind == wire.ClientTypeWeb:
		case protocol == protocol1:
			requested = []requestedGrant{{ID: grantItmoRefresh, Required: true}}
		default:
			held := c.ItmoGrants
			if len(held) == 0 {
				held = []string{grantItmoRefresh}
			}
			for _, id := range held {
				if g := clientGrant(client, id); g != nil {
					requested = append(requested, requestedGrant{ID: id, Required: g.Required})
				}
			}
		}
		if v := policyViolation(client, grantIDs(requested)); v != "" {
			return apierr.InvalidRequestDataf("%s", v)
		}
		if err := p.requireIdentity(requested); err != nil {
			return err
		}
		out, err = p.save(ctx, wire.PairKindRenew, client, commitment, c.Name, c.Version, c.Platform, c.scopeSet(), requested,
			protocol, clientIP, &c.ID, p.clock.Now())
		if err == nil && c.DeliveryPairingID != nil {
			return p.store.cancelDelivery(ctx, c.ID)
		}
		return err
	})
	return out, err
}

// open: the first account that opens a code owns it; anyone else gets 404, as for an unknown code. protocol is the
// highest pairing protocol the app knows (nil: 1); a protocol-2 challenge needs 2, else 409 update_required. An app
// that knows 2 also gets the client app and its requested grants.
func (p *pairing) open(ctx context.Context, userID uuid.UUID, code string, protocol *int) (wire.PairingPreview, error) {
	var out wire.PairingPreview
	if err := p.registry.loaded(ctx); err != nil {
		return out, err
	}
	err := p.db.InTx(ctx, func(ctx context.Context) error {
		if !p.openLimiter.Allow(userID.String()) {
			return apierr.TooManyRequestsf("Too many codes opened, try again later")
		}
		now := p.clock.Now()
		normalized := strings.ToUpper(kotlinTrim(code))
		if !codePattern.MatchString(normalized) {
			return pairingNotFound()
		}
		ch, err := p.store.pendingByCode(ctx, normalized, now)
		if err != nil {
			return err
		}
		if ch == nil || (ch.OpenedBy != nil && *ch.OpenedBy != userID) {
			return pairingNotFound()
		}
		knowsGrants := protocol != nil && *protocol >= protocol2
		if err := ch.requireWatchPhone(ctx); err != nil {
			return err
		}
		if ch.Protocol == protocol2 && !knowsGrants {
			return apierr.UpdateRequiredf("Update the app to connect this client")
		}
		if err := p.requireTarget(ctx, userID, ch); err != nil {
			return err
		}
		if ch.OpenedBy == nil {
			n, err := p.store.openChallenge(ctx, ch.ID, userID, now, now.Add(openedTTL))
			if err != nil {
				return err
			}
			if n != 1 {
				return pairingNotFound()
			}
			p.count(ctx, ports.PairingStepOpened, ch.Kind, ch.Client)
		}
		p.log.Info("pairing challenge opened", "challenge", ch.ID, "kind", ch.Kind, "client", clientName(ch.Client), "user", userID)
		opened, err := p.store.challenge(ctx, ch.ID)
		if err != nil {
			return err
		}
		if opened == nil {
			return pairingNotFound()
		}
		requestedScopes := []wire.ScopeInfo{}
		for _, s := range sortScopes(opened.scopeSet()) {
			if isWatch(s) && !knowsWatch(ctx) {
				continue
			}
			requestedScopes = append(requestedScopes, scopeInfo(ctx, s))
		}
		out = wire.PairingPreview{
			ChallengeID: opened.ID, Kind: opened.Kind, Client: opened.Client, Name: opened.Name, Version: opened.Version,
			Platform: opened.Platform, RequestedScopes: requestedScopes, KeyCommitment: b64(opened.KeyCommitment),
			ConnectionID: opened.ConnectionID, ExpiresAt: jsonx.NewInstant(opened.ExpiresAt),
		}
		if knowsGrants {
			return p.withGrants(ctx, &out, opened)
		}
		return nil
	})
	return out, err
}

// decision is what an approval stores: the scopes of a new connection (nil keeps the requested ones), the ITMO grants
// sealed and whether it granted identity.
type decision struct {
	scopes     []wire.ConnectionScope
	keepScopes bool
	itmoGrants []string
	identity   bool
}

// approve: only the opener; a repeated approval is a no-op. A CONNECT creates the connection (its token comes at the
// claim), a RENEW moves its approval time and, when the phone sealed ITMO grants, replaces its ITMO.ID session.
// Protocol 1 takes scopes; protocol 2 takes granted, the requested grant ids the user chose.
func (p *pairing) approve(ctx context.Context, userID, challengeID uuid.UUID, req wire.ApprovePairingRequest) (uuid.UUID, error) {
	var out uuid.UUID
	if err := p.registry.loaded(ctx); err != nil {
		return out, err
	}
	err := p.db.InTx(ctx, func(ctx context.Context) error {
		if !p.decisionLimiter.Allow(userID.String()) {
			return apierr.TooManyRequestsf("Too many pairing decisions, try again later")
		}
		ch, err := p.store.challenge(ctx, challengeID)
		if err != nil {
			return err
		}
		if ch == nil || ch.OpenedBy == nil || *ch.OpenedBy != userID {
			return pairingNotFound()
		}
		if ch.Status == statusApproved && ch.ConnectionID != nil {
			out = *ch.ConnectionID
			return nil
		}
		if ch.Status != statusPending {
			return pairingNotFound()
		}
		requested, err := p.requestedOf(ctx, ch)
		if err != nil {
			return err
		}
		if err := ch.requireWatchPhone(ctx); err != nil {
			return err
		}
		var d decision
		if ch.Protocol == protocol2 {
			d, err = grantedDecision(ch, requested, req)
		} else {
			d, err = legacyDecision(ch, requested, req)
		}
		if err != nil {
			return err
		}
		itmoGranted := len(d.itmoGrants) > 0
		var bundle []byte
		if req.SealedBundle != nil {
			if bundle, err = decodeBytes(*req.SealedBundle, minBundle, maxBundle, "sealedBundle"); err != nil {
				return err
			}
		}
		if (req.SealedBundle != nil) != itmoGranted {
			if itmoGranted {
				return apierr.InvalidRequestDataf("sealedBundle is required")
			}
			return apierr.InvalidRequestDataf("No ITMO grant, so no sealedBundle")
		}
		if (req.Itmo != nil) != itmoGranted {
			if itmoGranted {
				return apierr.InvalidRequestDataf("itmo is required")
			}
			return apierr.InvalidRequestDataf("No ITMO grant, so no itmo")
		}
		now := p.clock.Now()
		if req.Itmo != nil {
			if err := requireSession(*req.Itmo, now); err != nil {
				return err
			}
		}
		found, err := p.locker.LockByID(ctx, userID)
		if err != nil {
			return err
		}
		if !found {
			return apierr.NotFoundf("User not found")
		}
		if err := p.requireTarget(ctx, userID, ch); err != nil {
			return err
		}
		client, err := p.registry.get(ctx, ch.registryID())
		if err != nil {
			return err
		}
		agentID, _ := legacyClientID(wire.ClientTypeAgent)
		agentSSO := ch.Client == wire.ClientTypeAgent && client.ID == agentID && slices.Contains(d.itmoGrants, grantItmoSSO)
		if agentSSO || slices.ContainsFunc(d.scopes, isWatch) {
			if err := p.service.lockWatchRegistry(ctx, agentSSO); err != nil {
				return err
			}
		}
		if v := policyViolation(client, d.itmoGrants); v != "" {
			return apierr.InvalidRequestDataf("%s", v)
		}
		var sid *string
		var expires *time.Time
		if req.Itmo != nil {
			s, e := req.Itmo.Sid, req.Itmo.ExpiresAt.Time
			sid, expires = &s, &e
		}
		var connectionID uuid.UUID
		switch ch.Kind {
		case wire.PairKindConnect:
			if sid != nil {
				if err := p.service.reserveSession(ctx, userID, *sid, *expires, now, nil, true); err != nil {
					return err
				}
			}
			scopes := d.scopes
			if d.keepScopes {
				scopes = ch.scopeSet()
			}
			registryID := ch.registryID()
			c := &connection{
				ID: uuid.New(), UserID: userID, Client: ch.Client, Name: ch.Name, Version: ch.Version, Platform: ch.Platform,
				Scopes: formatScopes(scopes), CreatedAt: now, ApprovedAt: now, ItmoSid: sid, ItmoExpiresAt: expires,
				ItmoStatus: wire.ItmoStatusNone, ClientID: &registryID, ItmoGrants: nonNil(d.itmoGrants), Identity: d.identity,
			}
			if err := p.service.requireWatch(ctx, c, scopes, false); err != nil {
				return err
			}
			if err := p.store.insertConnection(ctx, c); err != nil {
				return err
			}
			connectionID = c.ID
		case wire.PairKindRenew:
			if ch.ConnectionID == nil {
				return pairingNotFound()
			}
			c, err := p.store.connectionForUpdate(ctx, *ch.ConnectionID)
			if err != nil {
				return err
			}
			if c == nil || c.UserID != userID || c.RevokedAt != nil {
				return pairingNotFound()
			}
			if c.DeliveryPairingID != nil {
				slot, err := p.store.deliveryForUpdate(ctx, c.ID)
				if err != nil {
					return err
				}
				// QR approval has no deferred ACK. Do not lose either session on that path.
				if c.ItmoSid != nil {
					return ErrDeliveryCloseRequired
				}
				if slot.sid != nil && slot.sidExpiresAt.After(now) {
					return ErrDeliveryCleanup
				}
			}
			if sid != nil {
				if err := p.service.reserveSession(ctx, userID, *sid, *expires, now, nil, c.DeliveryPairingID == nil); err != nil {
					return err
				}
			}
			if c.registryID() == deliveryClient {
				now = nextApproval(c.ApprovedAt, now)
			}
			c.DeliveryPairingID = nil
			c.ApprovedAt = now
			if d.identity {
				c.Identity = true
			}
			if req.Itmo != nil {
				c.ItmoSid, c.ItmoExpiresAt, c.ItmoEndedAt = sid, expires, nil
				c.ItmoGrants = nonNil(d.itmoGrants)
			}
			if err := p.store.saveConnection(ctx, c); err != nil {
				return err
			}
			connectionID = c.ID
		}
		n, err := p.store.approveChallenge(ctx, challengeID, userID, now, bundle, connectionID)
		if err != nil {
			return err
		}
		if n != 1 {
			return pairingNotFound()
		}
		p.count(ctx, ports.PairingStepApproved, ch.Kind, ch.Client)
		p.log.Info("pairing challenge approved", "challenge", challengeID, "kind", ch.Kind, "client", clientName(ch.Client), "user", userID)
		out = connectionID
		return nil
	})
	return out, err
}

// legacyDecision is protocol 1 as released: scopes narrow a new connection, the ITMO grants are the requested ones.
func legacyDecision(ch *challenge, requested []requestedGrant, req wire.ApprovePairingRequest) (decision, error) {
	if req.Granted != nil {
		return decision{}, apierr.InvalidRequestDataf("granted is only for a protocol-2 pairing")
	}
	d := decision{keepScopes: req.Scopes == nil}
	if req.Scopes != nil {
		scopes := distinct(*req.Scopes)
		if ch.Kind == wire.PairKindRenew || len(scopes) == 0 || !containsAll(ch.scopeSet(), scopes) {
			return decision{}, apierr.InvalidRequestDataf("scopes are a non-empty subset of the requested ones, and only for a new connection")
		}
		d.scopes = scopes
	}
	for _, g := range requested {
		if isItmoGrant(g.ID) {
			d.itmoGrants = append(d.itmoGrants, g.ID)
		}
	}
	return d, nil
}

// grantedDecision is protocol 2: granted is a subset of the requested ids holding every required one and, for a new
// connection, at least one widgets grant or identity; the scopes are its widgets part (empty with identity alone),
// the ITMO grants its itmo part.
func grantedDecision(ch *challenge, requested []requestedGrant, req wire.ApprovePairingRequest) (decision, error) {
	if req.Granted == nil {
		return decision{}, apierr.InvalidRequestDataf("granted is required")
	}
	granted := distinct(*req.Granted)
	if req.Scopes != nil {
		return decision{}, apierr.InvalidRequestDataf("scopes are not sent with granted")
	}
	ids := grantIDs(requested)
	if !containsAll(ids, granted) {
		return decision{}, apierr.InvalidRequestDataf("granted must be among the requested grants")
	}
	for _, g := range requested {
		if g.Required && !slices.Contains(granted, g.ID) {
			return decision{}, apierr.InvalidRequestDataf("granted must hold every required grant")
		}
	}
	var chosen []string
	for _, g := range requested {
		if slices.Contains(granted, g.ID) {
			chosen = append(chosen, g.ID)
		}
	}
	if ch.Kind == wire.PairKindConnect && !slices.ContainsFunc(chosen, isWidgetsGrant) {
		return decision{}, apierr.InvalidRequestDataf("A new connection needs at least one widgets grant or identity")
	}
	var d decision
	if ch.Kind == wire.PairKindConnect {
		d.scopes = []wire.ConnectionScope{}
		for _, id := range chosen {
			if s, ok := grantScope(id); ok {
				d.scopes = append(d.scopes, s)
			}
		}
	} else {
		d.keepScopes = true
	}
	for _, id := range chosen {
		if isItmoGrant(id) {
			d.itmoGrants = append(d.itmoGrants, id)
		}
	}
	d.identity = slices.Contains(chosen, grantIdentity)
	return d, nil
}

// claim is POST /api/pair/challenges/{id}/claim, at most once a second per challenge. The client assertion of a
// confidential client is checked against the challenge's client before anything else, so a leaked claim secret alone
// claims nothing. Exactly one caller turns an approval into a claim: the claim and the deletion of the bundle are one
// conditional update, and a CONNECT token is minted in the same transaction. Unknown, expired and already claimed
// challenges are 404.
func (p *pairing) claim(ctx context.Context, challengeID uuid.UUID, claimSecret string, assertion *string) (claim, error) {
	var out claim
	if err := p.registry.loaded(ctx); err != nil {
		return out, err
	}
	err := p.db.InTx(ctx, func(ctx context.Context) error {
		if !p.claimLimiter.Allow(challengeID.String()) {
			return apierr.TooManyRequestsf("Claim at most once a second")
		}
		ch, err := p.store.challenge(ctx, challengeID)
		if err != nil {
			return err
		}
		if ch == nil {
			return pairingNotFound()
		}
		client, err := p.registry.get(ctx, ch.registryID())
		if err != nil {
			return err
		}
		if err := p.assertions.require(ctx, client, assertion); err != nil {
			return err
		}
		if !wellFormedSecret(claimSecret) || !secretMatches(claimSecret, ch.ClaimSecretHash) {
			return pairingNotFound()
		}
		now := p.clock.Now()
		switch ch.Status {
		case statusPending:
			if !now.Before(ch.ExpiresAt) {
				return pairingNotFound()
			}
			out = claim{waiting: true, opened: ch.OpenedBy != nil}
			return nil
		case statusApproved:
			out, err = p.claimed(ctx, ch, now)
			return err
		}
		return pairingNotFound()
	})
	return out, err
}

func (p *pairing) claimed(ctx context.Context, ch *challenge, now time.Time) (claim, error) {
	if ch.ConnectionID == nil {
		return claim{}, pairingNotFound()
	}
	c, err := p.store.connectionForUpdate(ctx, *ch.ConnectionID)
	if err != nil {
		return claim{}, err
	}
	if c == nil || c.RevokedAt != nil || !now.Before(ch.ExpiresAt.Add(claimGrace)) {
		return claim{}, pairingNotFound()
	}
	if n, err := p.store.markClaimed(ctx, ch.ID, now); err != nil {
		return claim{}, err
	} else if n != 1 {
		return claim{}, pairingNotFound()
	}
	var token, sso *string
	if ch.Kind == wire.PairKindConnect {
		t := auth.TokenPrefix + randomSecret()
		hash := sha256Hex(t)
		c.TokenHash = &hash
		if err := p.store.saveConnection(ctx, c); err != nil {
			return claim{}, err
		}
		token = &t
		if c.Client == wire.ClientTypeWeb {
			s, err := p.service.mintSSO(ctx, c.ID)
			if err != nil {
				return claim{}, err
			}
			sso = &s
		}
	}
	p.log.Info("pairing challenge claimed", "challenge", ch.ID, "kind", ch.Kind, "client", clientName(ch.Client), "user", c.UserID)
	p.count(ctx, ports.PairingStepClaimed, ch.Kind, ch.Client)
	var identity *string
	if c.Identity {
		wanted := ch.Kind == wire.PairKindConnect
		if !wanted {
			requested, err := p.requestedOf(ctx, ch)
			if err != nil {
				return claim{}, err
			}
			wanted = slices.Contains(grantIDs(requested), grantIdentity)
		}
		if wanted {
			if identity, err = p.identityOf(ctx, c); err != nil {
				return claim{}, err
			}
		}
	}
	info, err := p.service.info(ctx, c, true)
	if err != nil {
		return claim{}, err
	}
	return claim{
		userID: c.UserID, kind: ch.Kind, token: token, sso: sso, connection: info, sealedBundle: ch.SealedBundle, identity: identity,
	}, nil
}

// identityOf is the identity JWT of the connection's owner; nil (logged) when the key went away since the approval.
func (p *pairing) identityOf(ctx context.Context, c *connection) (*string, error) {
	if !p.identities.available() {
		p.log.Warn("connection was granted identity, but Backend has no identity key now", "connection", c.ID)
		return nil, nil
	}
	user, err := p.users.FindByID(ctx, c.UserID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, pairingNotFound()
	}
	var name *string
	if user.Name != nil && strings.TrimSpace(*user.Name) != "" {
		name = user.Name
	}
	token, err := p.identities.issue(c.registryID(), user.ISU, name, c.ID, uuid.New())
	if err != nil {
		return nil, err
	}
	return &token, nil
}

func (p *pairing) save(ctx context.Context, kind wire.PairKind, client *ports.ConnectionClient, commitment []byte, name string,
	version, platform *string, scopes []wire.ConnectionScope, requested []requestedGrant, protocol int, clientIP string,
	connectionID *uuid.UUID, now time.Time,
) (wire.CreatedChallenge, error) {
	secret := randomSecret()
	code, err := p.freeCode(ctx)
	if err != nil {
		return wire.CreatedChallenge{}, err
	}
	clientID := client.ID
	ch := &challenge{
		ID: uuid.New(), Kind: kind, Client: client.Kind, Code: code, ClaimSecretHash: sha256Hex(secret),
		KeyCommitment: commitment, Name: name, Version: version, Platform: platform, Scopes: formatScopes(scopes),
		Status: statusPending, ClientIP: takeRunes(clientIP, maxClientIPLength), CreatedAt: now, ExpiresAt: now.Add(codeTTL),
		ConnectionID: connectionID, ClientID: &clientID, RequestedGrants: []byte(formatRequested(requested)), Protocol: protocol,
	}
	if utf16Len(ch.Scopes) > maxStoredScopes {
		return wire.CreatedChallenge{}, apierr.InvalidRequestDataf("Too many scopes")
	}
	if err := p.store.insertChallenge(ctx, ch); err != nil {
		return wire.CreatedChallenge{}, err
	}
	p.log.Info("pairing challenge created", "challenge", ch.ID, "kind", kind, "client", clientName(client.Kind), "protocol", protocol)
	return wire.CreatedChallenge{ChallengeID: ch.ID, Code: code, ClaimSecret: secret, ExpiresAt: jsonx.NewInstant(ch.ExpiresAt)}, nil
}

func takeRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// count counts step of a CONNECT pairing after the commit; renewals are not counted.
func (p *pairing) count(ctx context.Context, step ports.PairingStep, kind wire.PairKind, client wire.ClientType) {
	if kind == wire.PairKindConnect && p.steps != nil {
		p.steps.Inc(ctx, string(step), clientName(client))
	}
}

// requireTarget: CONNECT needs the client kind on and the client active (403), a role in the service the client belongs
// to, if any (403), and a free slot of the client (409);
// RENEW only the live connection's owner.
func (p *pairing) requireTarget(ctx context.Context, userID uuid.UUID, ch *challenge) error {
	switch ch.Kind {
	case wire.PairKindConnect:
		client, err := p.registry.get(ctx, ch.registryID())
		if err != nil {
			return err
		}
		if client.Status != wire.ClientStatusActive || !p.access.enabled(ch.Client) {
			return apierr.PermissionDeniedf("This kind of client is turned off for this account")
		}
		if p.services != nil {
			// The same answer as for a client that is off: it does not tell that a role would help.
			if allowed, err := p.services.MayPair(ctx, userID, client.ID); err != nil {
				return err
			} else if !allowed {
				return apierr.PermissionDeniedf("This kind of client is turned off for this account")
			}
		}
		max := p.cfg.MaxPerClient
		if client.MaxPerUser != nil {
			max = *client.MaxPerUser
		}
		n, err := p.store.countLiveOfClient(ctx, userID, client.ID, legacyKindName(client.ID))
		if err != nil {
			return err
		}
		if n >= int64(max) {
			return apierr.BusinessRulef("At most %d connections of this client; disconnect one first", max)
		}
	case wire.PairKindRenew:
		var c *connection
		if ch.ConnectionID != nil {
			var err error
			if c, err = p.store.connection(ctx, *ch.ConnectionID); err != nil {
				return err
			}
		}
		if c == nil || c.UserID != userID || c.RevokedAt != nil {
			return pairingNotFound()
		}
	}
	return nil
}

// pairingClient is the registry entry a create names: exactly one of a kind (its seeded entry) and an id; active.
func (p *pairing) pairingClient(ctx context.Context, req wire.CreateChallengeRequest) (*ports.ConnectionClient, error) {
	var id string
	switch {
	case req.Client != nil && req.ClientID != nil:
		return nil, apierr.InvalidRequestDataf("Send client or clientId, not both")
	case req.ClientID != nil:
		id = *req.ClientID
	case req.Client != nil:
		legacy, ok := legacyClientID(*req.Client)
		if !ok {
			return nil, apierr.InvalidRequestDataf("This kind of client sends clientId")
		}
		id = legacy
	default:
		return nil, apierr.InvalidRequestDataf("client or clientId is required")
	}
	client, err := p.registry.find(ctx, id)
	if err != nil {
		return nil, err
	}
	if client == nil {
		return nil, apierr.InvalidRequestDataf("Unknown clientId")
	}
	if client.Status != wire.ClientStatusActive {
		return nil, apierr.PermissionDeniedf("This client is suspended")
	}
	return client, nil
}

// requestGrants are the grants a protocol-2 request asks for, in registry order: each a grant of client at most once
// (on a renewal only itmo:* and identity); required may only add a requirement, and every required registry grant is
// requested (on a renewal every required itmo:* one).
func requestGrants(client *ports.ConnectionClient, items []wire.GrantRequest, renewal bool) ([]requestedGrant, error) {
	asked := map[string]wire.GrantRequest{}
	for _, it := range items {
		asked[it.ID] = it
	}
	if len(asked) != len(items) {
		return nil, apierr.InvalidRequestDataf("Each grant at most once")
	}
	if renewal {
		for id := range asked {
			if !isItmoGrant(id) && id != grantIdentity {
				return nil, apierr.InvalidRequestDataf("A renewal requests only itmo grants and identity")
			}
		}
	}
	for id := range asked {
		if clientGrant(client, id) == nil {
			return nil, apierr.InvalidRequestDataf("A requested grant is not registered for this client")
		}
	}
	var out []requestedGrant
	for _, g := range client.Grants {
		it, ok := asked[g.ID]
		if !ok && !(g.Required && (!renewal || isItmoGrant(g.ID))) {
			continue
		}
		required := g.Required || (ok && it.Required != nil && *it.Required)
		if required && mustBeOptional(g.ID) {
			return nil, apierr.InvalidRequestDataf("Watch grants and itmo:sso must be optional")
		}
		out = append(out, requestedGrant{ID: g.ID, Required: required})
	}
	return out, nil
}

// legacyGrants is a protocol-1 request: scopes within the client's widgets grants (its default ones when absent or
// empty) and, for an agent or MCP server, the refresh grant, required, as the released clients always got.
func legacyGrants(client *ports.ConnectionClient, scopes *[]wire.ConnectionScope) ([]requestedGrant, error) {
	chosen, err := chosenScopes(client, scopes)
	if err != nil {
		return nil, err
	}
	var out []requestedGrant
	for _, g := range client.Grants {
		if s, ok := grantScope(g.ID); ok && slices.Contains(chosen, s) {
			out = append(out, requestedGrant{ID: g.ID, Required: g.Required})
		}
	}
	return append(out, legacyItmo(client.Kind)...), nil
}

// appGrants: a client of kind app without grants gets the scopes as for protocol 1 and every other grant of its
// entry that is required or on by default, in registry order.
func appGrants(client *ports.ConnectionClient, scopes *[]wire.ConnectionScope) ([]requestedGrant, error) {
	chosen, err := chosenScopes(client, scopes)
	if err != nil {
		return nil, err
	}
	var out []requestedGrant
	for _, g := range client.Grants {
		keep := g.Required || g.RequestedByDefault
		if s, ok := grantScope(g.ID); ok {
			keep = slices.Contains(chosen, s)
		}
		if keep {
			out = append(out, requestedGrant{ID: g.ID, Required: g.Required})
		}
	}
	return out, nil
}

// chosenScopes are scopes within the client's widgets grants, its default ones when absent or empty.
func chosenScopes(client *ports.ConnectionClient, scopes *[]wire.ConnectionScope) ([]wire.ConnectionScope, error) {
	var chosen []wire.ConnectionScope
	if scopes != nil {
		chosen = distinct(*scopes)
	}
	if len(chosen) == 0 {
		for _, g := range client.Grants {
			if s, ok := grantScope(g.ID); ok && !isWatch(s) && g.RequestedByDefault {
				chosen = append(chosen, s)
			}
		}
		chosen = distinct(chosen)
	}
	if slices.ContainsFunc(chosen, isWatch) {
		return nil, apierr.InvalidRequestDataf("Watch scopes require explicit protocol-2 grants")
	}
	if !containsAll(clientScopes(client), chosen) {
		return nil, apierr.InvalidRequestDataf("scopes must be within %s's allowed scopes", client.Kind)
	}
	return chosen, nil
}

// requireIdentity is 409 identity_unavailable when requested holds identity and Backend has no key to sign it with.
func (p *pairing) requireIdentity(requested []requestedGrant) error {
	if !p.identities.available() && slices.Contains(grantIDs(requested), grantIdentity) {
		return apierr.IdentityUnavailablef("identity is not available on this server")
	}
	return nil
}

func legacyItmo(kind wire.ClientType) []requestedGrant {
	if kind == wire.ClientTypeAgent || kind == wire.ClientTypeMcp {
		return []requestedGrant{{ID: grantItmoRefresh, Required: true}}
	}
	return nil
}

// requestedOf is the stored request; a challenge from before V39 reads as the protocol-1 mapping of its scopes.
func (p *pairing) requestedOf(ctx context.Context, ch *challenge) ([]requestedGrant, error) {
	if ch.RequestedGrants != nil {
		return parseRequested(ch.RequestedGrants)
	}
	var out []requestedGrant
	if ch.Kind == wire.PairKindConnect {
		client, err := p.registry.get(ctx, ch.registryID())
		if err != nil {
			return nil, err
		}
		for _, s := range sortScopes(ch.scopeSet()) {
			required := false
			if g := clientGrant(client, widgetsGrant(s)); g != nil {
				required = g.Required
			}
			out = append(out, requestedGrant{ID: widgetsGrant(s), Required: required})
		}
	}
	return append(out, legacyItmo(ch.Client)...), nil
}

// withGrants adds the protocol-2 part of a preview: the client app and its requested grants with their texts.
func (p *pairing) withGrants(ctx context.Context, preview *wire.PairingPreview, ch *challenge) error {
	client, err := p.registry.get(ctx, ch.registryID())
	if err != nil {
		return err
	}
	var held []string
	renewal := false
	if ch.Kind == wire.PairKindRenew && ch.ConnectionID != nil {
		c, err := p.store.connection(ctx, *ch.ConnectionID)
		if err != nil {
			return err
		}
		if c != nil {
			renewal = true
			held = append(held, c.ItmoGrants...)
			if c.Identity {
				held = append(held, grantIdentity)
			}
		}
	}
	requested, err := p.requestedOf(ctx, ch)
	if err != nil {
		return err
	}
	grants := []wire.PairingGrant{}
	for _, g := range requested {
		item := wire.PairingGrant{ID: g.ID, Required: g.Required}
		if g.ID == grantIdentity {
			t := identityText(ctx)
			item.Title, item.Description = &t.title, &t.description
		} else if s, ok := grantScope(g.ID); ok {
			info := scopeInfo(ctx, s)
			item.Title, item.Description = &info.Title, &info.Description
		}
		if cg := clientGrant(client, g.ID); cg != nil {
			item.Purpose = cg.Purpose
		}
		if renewal && (isItmoGrant(g.ID) || g.ID == grantIdentity) {
			has := slices.Contains(held, g.ID)
			item.Granted = &has
		}
		grants = append(grants, item)
	}
	protocol := ch.Protocol
	app := appInfo(client)
	preview.Protocol, preview.App, preview.Grants = &protocol, &app, &grants
	return nil
}

func requireSession(itmo wire.ItmoSession, now time.Time) error {
	if !sidPattern.MatchString(itmo.Sid) {
		return apierr.InvalidRequestDataf("itmo.sid is not an ITMO.ID session id")
	}
	if !itmo.ExpiresAt.After(now) || itmo.ExpiresAt.After(now.Add(maxSession)) {
		return apierr.InvalidRequestDataf("itmo.expiresAt must be within %d days from now", int(maxSession/(24*time.Hour)))
	}
	return nil
}

// freeCode is a code no pending challenge holds.
func (p *pairing) freeCode(ctx context.Context) (string, error) {
	max := big.NewInt(int64(len(codeAlphabet)))
	for range codeAttempts {
		var b strings.Builder
		for range codeLength {
			n, err := rand.Int(rand.Reader, max)
			if err != nil {
				return "", err
			}
			b.WriteByte(codeAlphabet[n.Int64()])
		}
		taken, err := p.store.pendingCodeExists(ctx, b.String())
		if err != nil {
			return "", err
		}
		if !taken {
			return b.String(), nil
		}
	}
	return "", apierr.BusinessRulef("No free pairing code, try again")
}
