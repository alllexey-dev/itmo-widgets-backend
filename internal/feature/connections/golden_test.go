package connections

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The HTTP fixtures of connections and the client routes, and the DEVICE_CONNECTED_PAYLOAD push, reproduced from the
// values of the Kotlin ContractSamples and HttpContractTest cases: each route is served with the backend answering
// those values, and the answer must equal the fixture.

var (
	agentConnectionID   = uuidN(601)
	mcpConnectionID     = uuidN(602)
	webConnectionID     = uuidN(603)
	serviceConnectionID = uuidN(604)
	installID           = uuidN(701)
	otherInstallID      = uuidN(702)
	challengeID         = uuidN(501)
	sampleCommitment    = b64(bytesOf(32, 1))
	sampleBundle        = b64(bytesOf(48, 7))
)

const (
	pairCode        = "K7Q2M9AB"
	sampleSecret    = "cccccccccccccccccccccccccccccccccccccccccccc"
	sampleSID       = "8d1f0c2e-1b6a-4c55-9a43-0f2d7e6b1a01"
	clientAssertion = "eyJhbGciOiJFZERTQSJ9.eyJpc3MiOiJzeW50aGV0aWMtc2VydmljZSJ9.c2lnbmF0dXJl"
)

func at(t string) jsonx.Instant {
	v, err := time.Parse(time.RFC3339, t)
	if err != nil {
		panic(err)
	}
	return jsonx.NewInstant(v)
}

func atPtr(t string) *jsonx.Instant { v := at(t); return &v }

func sampleGrants(c *ports.ConnectionClient, granted ...wire.ConnectionScope) []wire.ScopeGrant {
	out := []wire.ScopeGrant{}
	for _, s := range clientScopes(c) {
		out = append(out, wire.ScopeGrant{Scope: scopeInfo(context.Background(), s), Granted: slices.Contains(granted, s)})
	}
	return out
}

func agentConnection() wire.ConnectionInfo {
	return wire.ConnectionInfo{
		ID: agentConnectionID, Client: wire.ClientTypeAgent, Name: "nas", Version: ptr("1.2.0"), Platform: ptr("linux"),
		Scopes:    sampleGrants(agentClient(), wire.ConnectionScopeSport, wire.ConnectionScopeFriendsRead),
		CreatedAt: at("2026-10-01T09:00:00Z"), ApprovedAt: at("2026-10-01T09:00:00Z"), LastUsedAt: atPtr("2026-10-05T08:59:00Z"),
		Live: true, Itmo: &wire.ItmoSession{Sid: sampleSID, ExpiresAt: at("2026-12-30T09:00:00Z")}, ItmoStatus: wire.ItmoStatusOk,
		ClientID: "itmo-widgets-agent", App: appInfo(agentClient()), ItmoGrants: []string{grantItmoRefresh},
	}
}

func mcpConnection() wire.ConnectionInfo {
	return wire.ConnectionInfo{
		ID: mcpConnectionID, Client: wire.ClientTypeMcp, Name: "MacBook Air", Version: ptr("0.4.0"),
		Scopes:    sampleGrants(mcpClient(), wire.ConnectionScopeLinksRead),
		CreatedAt: at("2026-09-20T09:00:00Z"), ApprovedAt: at("2026-09-20T09:00:00Z"),
		Itmo:       &wire.ItmoSession{Sid: "8d1f0c2e-1b6a-4c55-9a43-0f2d7e6b1a02", ExpiresAt: at("2026-12-19T09:00:00Z")},
		ItmoStatus: wire.ItmoStatusClosed, RevokedAt: atPtr("2026-10-04T09:00:00Z"), ClientID: "itmo-mcp", App: appInfo(mcpClient()),
		ItmoGrants: []string{grantItmoRefresh, grantItmoSSO},
	}
}

func webConnection() wire.ConnectionInfo {
	return wire.ConnectionInfo{
		ID: webConnectionID, Client: wire.ClientTypeWeb, Name: "Chrome, macOS", Version: ptr("abc123"),
		Scopes:    sampleGrants(webClient(), wire.ConnectionScopeUser),
		CreatedAt: at("2026-10-02T09:00:00Z"), ApprovedAt: at("2026-10-04T09:00:00Z"), LastUsedAt: atPtr("2026-10-05T08:30:00Z"),
		ItmoStatus: wire.ItmoStatusNone, ClientID: "web", App: appInfo(webClient()), ItmoGrants: []string{},
	}
}

func serviceConnection() wire.ConnectionInfo {
	return wire.ConnectionInfo{
		ID: serviceConnectionID, Client: wire.ClientTypeApp, Name: "Synthetic service", Scopes: sampleGrants(serviceClient()),
		CreatedAt: at("2026-10-05T09:00:00Z"), ApprovedAt: at("2026-10-05T09:00:00Z"), ItmoStatus: wire.ItmoStatusNone,
		ClientID: "synthetic-service", App: appInfo(serviceClient()), ItmoGrants: []string{}, Identity: true,
	}
}

func sampleCreated() wire.CreatedChallenge {
	return wire.CreatedChallenge{ChallengeID: challengeID, Code: pairCode, ClaimSecret: sampleSecret,
		ExpiresAt: jsonx.NewInstant(webNow.Add(120 * time.Second))}
}

func sampleTokens() *identityTokens {
	return newIdentityTokens(fixedKey(2), "identity-1", "https://widgets.alllexey.dev", clock.At(webNow))
}

// golden serves one route and compares the answer with the fixture.
func (w *webHarness) golden(t *testing.T, file, method, target string, body any, with ...apitest.With) {
	t.Helper()
	res := w.s.Do(t, method, target, body, with...)
	if res.Status != 200 {
		t.Fatalf("%s: %d %s", file, res.Status, res.Body)
	}
	if err := contract.Equal(contract.Read(t, file), res.Body); err != nil {
		t.Fatalf("%s: %v\n%s", file, err, res.Body)
	}
}

func wantCalls(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("calls\n%q\nwant\n%q", got, want)
	}
}

func TestGoldenPairing(t *testing.T) {
	w := newWebHarness(t, agentConnectionID, "sport", "friends:read")
	v := w.viewer.String()

	w.b.created = sampleCreated()
	w.golden(t, "http/connections/createPairChallenge.json", "POST", "/api/pair/challenges",
		`{"kind":"CONNECT","client":"agent","keyCommitment":"`+sampleCommitment+`","name":"nas","version":"1.2.0","platform":"linux","scopes":["sport"]}`)
	wantCalls(t, w.b.taken(), "create <nil> 192.0.2.1")

	w.b.claimed = claim{userID: w.viewer, kind: wire.PairKindConnect, token: ptr("iwc_" + strings.Repeat("A", 43)),
		connection: agentConnection(), sealedBundle: bytesOf(48, 7)}
	w.golden(t, "http/connections/claimPairChallenge.json", "POST", "/api/pair/challenges/"+challengeID.String()+"/claim",
		`{"claimSecret":"`+sampleSecret+`"}`)
	wantCalls(t, w.b.taken(), "claim "+challengeID.String()+" "+sampleSecret+" <nil>",
		"connected "+v+" "+agentConnectionID.String()+" agent nas")

	tokens := sampleTokens()
	identity, err := tokens.issue("synthetic-service", viewerISU, ptr("Студент Тестовый"), serviceConnectionID, uuidN(801))
	must(t, err)
	w.b.claimed = claim{userID: w.viewer, kind: wire.PairKindConnect, token: ptr("iwc_" + strings.Repeat("B", 43)),
		connection: serviceConnection(), identity: &identity}
	w.golden(t, "http/connections/claimPairChallengeIdentity.json", "POST", "/api/pair/challenges/"+challengeID.String()+"/claim",
		`{"claimSecret":"`+sampleSecret+`","clientAssertion":"`+clientAssertion+`"}`)
	wantCalls(t, w.b.taken(), "claim "+challengeID.String()+" "+sampleSecret+" "+clientAssertion,
		"connected "+v+" "+serviceConnectionID.String()+" app Synthetic service")

	w.b.keys = tokens.jwks
	res := w.s.Do(t, "GET", "/api/pair/jwks", nil)
	if err := contract.Equal(contract.Read(t, "http/connections/pairJwks.json"), res.Body); err != nil || res.Status != 200 ||
		res.Header.Get("Cache-Control") != "public, max-age=3600" {
		t.Fatalf("jwks %d %v %s", res.Status, err, res.Body)
	}
	w.b.taken()

	w.b.approved = agentConnectionID
	w.golden(t, "http/connections/approvePairing.json", "POST", "/api/users/me/pair/"+challengeID.String()+"/approve",
		`{"sealedBundle":"`+sampleBundle+`","scopes":["sport"],"itmo":{"sid":"`+sampleSID+`","expiresAt":"2027-01-03T09:00:00Z"}}`, phone())
	wantCalls(t, w.b.taken(), "approve "+v+" "+challengeID.String()+" "+sampleBundle)
}

func TestGoldenOpen(t *testing.T) {
	w := newWebHarness(t, agentConnectionID, "sport")
	v := w.viewer.String()
	expires := jsonx.NewInstant(webNow.Add(600 * time.Second))
	bg := context.Background()

	w.b.preview = func(context.Context) wire.PairingPreview {
		return wire.PairingPreview{ChallengeID: challengeID, Kind: wire.PairKindRenew, Client: wire.ClientTypeAgent, Name: "nas",
			Version: ptr("1.2.0"), Platform: ptr("linux"), KeyCommitment: sampleCommitment, ConnectionID: &agentConnectionID,
			RequestedScopes: []wire.ScopeInfo{scopeInfo(bg, wire.ConnectionScopeSport), scopeInfo(bg, wire.ConnectionScopeFriendsRead)},
			ExpiresAt:       expires}
	}
	w.golden(t, "http/connections/openPairing.json", "POST", "/api/users/me/pair/"+pairCode+"/open", nil, phone())
	wantCalls(t, w.b.taken(), "open "+v+" "+pairCode+" <nil>")

	w.b.preview = func(context.Context) wire.PairingPreview {
		reviews := scopeInfo(bg, wire.ConnectionScopeReviewsRead)
		mcp := mcpClient()
		return wire.PairingPreview{ChallengeID: challengeID, Kind: wire.PairKindConnect, Client: wire.ClientTypeMcp, Name: "MacBook Air",
			Version: ptr("0.5.0"), Platform: ptr("macos"), RequestedScopes: []wire.ScopeInfo{reviews}, KeyCommitment: sampleCommitment,
			ExpiresAt: expires, Protocol: ptr(2), App: ptr(appInfo(mcp)), Grants: &[]wire.PairingGrant{
				{ID: "widgets:reviews:read", Required: true, Title: &reviews.Title, Description: &reviews.Description},
				{ID: grantItmoRefresh, Purpose: mcp.Grants[3].Purpose, Granted: ptr(false)},
				{ID: grantItmoSSO, Purpose: mcp.Grants[4].Purpose, Granted: ptr(true)},
			}}
	}
	w.golden(t, "http/connections/openPairingProtocol2.json", "POST", "/api/users/me/pair/"+pairCode+"/open?protocol=2", nil, phone())
	wantCalls(t, w.b.taken(), "open "+v+" "+pairCode+" 2")

	w.b.preview = func(ctx context.Context) wire.PairingPreview {
		if !knowsWatch(ctx) {
			t.Fatal("missing watch negotiation")
		}
		var scopes []wire.ScopeInfo
		grants := []wire.PairingGrant{{ID: grantItmoRefresh, Required: true}, {ID: grantItmoSSO}}
		for _, kind := range []string{"schedule", "marks", "bars", "qr"} {
			info := scopeInfo(ctx, wire.ConnectionScope("watch:"+kind))
			scopes = append(scopes, info)
			grants = append(grants, wire.PairingGrant{ID: widgetsGrant(info.ID), Title: &info.Title, Description: &info.Description})
		}
		return wire.PairingPreview{ChallengeID: challengeID, Kind: wire.PairKindConnect, Client: wire.ClientTypeAgent, Name: "nas",
			Version: ptr("1.2.0"), Platform: ptr("linux"), RequestedScopes: scopes, KeyCommitment: sampleCommitment,
			ExpiresAt: expires, Protocol: ptr(2), App: ptr(appInfo(agentClient())), Grants: &grants}
	}
	w.golden(t, "http/connections/openPairingWatch.json", "POST", "/api/users/me/pair/"+pairCode+"/open?protocol=2&watch=1", nil, phone())
	wantCalls(t, w.b.taken(), "open "+v+" "+pairCode+" 2")

	w.b.preview = func(ctx context.Context) wire.PairingPreview {
		service := serviceClient()
		text := identityText(ctx)
		var grants []wire.PairingGrant
		for _, g := range service.Grants {
			if g.ID == "widgets:links:read" {
				continue
			}
			pg := wire.PairingGrant{ID: g.ID, Required: g.Required, Purpose: g.Purpose}
			if g.ID == grantIdentity {
				pg.Title, pg.Description = &text.title, &text.description
			}
			grants = append(grants, pg)
		}
		return wire.PairingPreview{ChallengeID: challengeID, Kind: wire.PairKindConnect, Client: wire.ClientTypeApp,
			Name: "Synthetic service", RequestedScopes: []wire.ScopeInfo{}, KeyCommitment: sampleCommitment, ExpiresAt: expires,
			Protocol: ptr(2), App: ptr(appInfo(service)), Grants: &grants}
	}
	w.golden(t, "http/connections/openPairingConfidential.json", "POST", "/api/users/me/pair/"+pairCode+"/open?protocol=2", nil, phone())
	wantCalls(t, w.b.taken(), "open "+v+" "+pairCode+" 2")
}

func TestGoldenDevicesAndConnections(t *testing.T) {
	w := newWebHarness(t, agentConnectionID, "sport")
	v := w.viewer.String()
	xClient := apitest.Header("X-Client", "kind=android; version=2.4.0; install="+installID.String())

	w.b.devs = wire.UserDevices{
		Connections: []wire.ConnectionInfo{agentConnection(), webConnection(), mcpConnection()},
		Installs: []wire.InstallInfo{
			{InstanceID: installID, Platform: wire.AppPlatform("ANDROID"), DeviceName: ptr("Google Pixel 8"), OS: ptr("36"), Version: "2.4.0",
				FirstSeenAt: at("2026-09-01T09:00:00Z"), LastSeenAt: jsonx.NewInstant(webNow), PushEnabled: true,
				Sid: ptr("8d1f0c2e-1b6a-4c55-9a43-0f2d7e6b1a03"), Current: true},
			{InstanceID: otherInstallID, Platform: wire.AppPlatform("IOS"), Version: "2.4.0", FirstSeenAt: at("2026-09-10T09:00:00Z"),
				LastSeenAt: at("2026-10-03T21:40:00Z"), SignedOutAt: atPtr("2026-10-04T12:00:00Z")},
		},
	}
	w.golden(t, "http/connections/userDevices.json", "GET", "/api/users/me/devices", nil, phone(), xClient)
	wantCalls(t, w.b.taken(), "devices "+v+" "+installID.String())

	w.b.info = agentConnection()
	w.golden(t, "http/connections/updateConnectionScopes.json", "PUT", "/api/users/me/connections/"+agentConnectionID.String()+"/scopes",
		`{"scopes":["sport"]}`, phone())
	wantCalls(t, w.b.taken(), "updateScopes "+v+" "+agentConnectionID.String()+" [sport] true")

	w.golden(t, "http/connections/revokeConnection.json", "POST", "/api/users/me/connections/"+agentConnectionID.String()+"/revoke", nil, phone())
	wantCalls(t, w.b.taken(), "revoke "+v+" "+agentConnectionID.String())
	w.golden(t, "http/connections/connectionItmoEnded.json", "POST", "/api/users/me/connections/"+mcpConnectionID.String()+"/itmo-ended", nil, phone())
	wantCalls(t, w.b.taken(), "itmoEnded "+v+" "+mcpConnectionID.String())
	w.golden(t, "http/connections/connectionItmoClosed.json", "POST", "/api/users/me/connections/"+mcpConnectionID.String()+"/itmo-closed", nil, phone())
	wantCalls(t, w.b.taken(), "itmoClosed "+v+" "+mcpConnectionID.String())
	w.golden(t, "http/connections/signOutInstall.json", "POST", "/api/users/me/installs/"+otherInstallID.String()+"/sign-out", nil,
		phone(), xClient)
	wantCalls(t, w.b.taken(), "signOutInstall "+v+" "+otherInstallID.String()+" "+installID.String())
}

const sampleHeaderHash = "1111111111111111111111111111111111111111111111111111111111111111"

func sampleWatchPlan() []wire.WatchedSheet {
	return []wire.WatchedSheet{{SheetID: "synthetic_sheet_id_42",
		Cells: []wire.WatchedCell{{GID: 1, Column: 3, HeaderHash: sampleHeaderHash}}}}
}

func TestGoldenWatchSheets(t *testing.T) {
	w := newWebHarness(t, agentConnectionID, "watch:marks")
	w.b.watched = sampleWatchPlan()
	w.golden(t, "http/client/clientSheets.json", "GET", watchSheetPath, nil, asAgent())
	wantCalls(t, w.b.taken(), "watchSheets "+agentConnectionID.String())
}

func TestGoldenClientRoutes(t *testing.T) {
	w := newWebHarness(t, webConnectionID, "sport", "friends:read")
	v := w.viewer.String()
	w.b.isu, w.b.info = viewerISU, webConnection()
	w.golden(t, "http/client/clientMe.json", "GET", "/api/client/me", nil, asWeb())
	wantCalls(t, w.b.taken(), "isuOf "+v, "get "+webConnectionID.String())

	// The stored payload of the fixture's event, as the sport feature appended it.
	var fixture struct {
		Data struct {
			Events []struct {
				Payload json.RawMessage `json:"payload"`
			} `json:"events"`
		} `json:"data"`
	}
	must(t, json.Unmarshal(contract.Read(t, "http/client/clientEvents.json"), &fixture))
	var stored bytes.Buffer
	must(t, json.Compact(&stored, fixture.Data.Events[0].Payload))
	w.b.slice = eventsSlice{events: []eventRow{{Seq: 5, DedupKey: "sport-free:11:1", Type: sportT, Payload: stored.String(),
		CreatedAt: webNow, ExpiresAt: webNow.Add(time.Hour)}}, nextCursor: 7}
	w.golden(t, "http/client/clientEvents.json", "GET", "/api/client/events?after=4&wait=0&itmo=ok", nil, asAgent())
	wantCalls(t, w.b.taken(), "poll "+webConnectionID.String()+" 4 0 ok")

	w.golden(t, "http/client/clientSignals.json", "POST", "/api/client/signals", contract.Read(t, "requests/ClientSignalsRequest.json"), asAgent())
	wantCalls(t, w.b.taken(), "signal "+webConnectionID.String()+" [marks qr]")

	w.golden(t, "http/client/updateClientStatus.json", "PUT", "/api/client/status", `{"itmo":"closed","version":"1.2.1"}`, asAgent())
	wantCalls(t, w.b.taken(), "reportStatus "+webConnectionID.String()+" closed 1.2.1")

	w.b.created = sampleCreated()
	w.golden(t, "http/client/renewPairing.json", "POST", "/api/client/pair/renew", `{"keyCommitment":"`+sampleCommitment+`"}`, asAgent())
	wantCalls(t, w.b.taken(), "renew "+webConnectionID.String()+" "+sampleCommitment+" <nil> 192.0.2.1")

	w.golden(t, "http/client/issueClientSso.json", "POST", "/api/client/sso", nil, asWeb())
	wantCalls(t, w.b.taken(), "ensureSSO "+webConnectionID.String()+" ")

	w.golden(t, "http/client/revokeClientSelf.json", "DELETE", "/api/client/self", nil, asAgent())
	wantCalls(t, w.b.taken(), "revoke "+v+" "+webConnectionID.String())
}

func TestGoldenDeviceConnectedPush(t *testing.T) {
	push := &fakePush{}
	n := &notifier{push: push, clock: clock.At(webNow), log: slog.New(slog.DiscardHandler)}
	user := uuid.New()
	n.connected(context.Background(), user, agentConnectionID, wire.ClientTypeAgent, "nas")
	if len(push.sent) != 1 {
		t.Fatalf("sent %+v", push.sent)
	}
	sent := push.sent[0]
	payload, err := jsonx.MarshalOmitNull(sent.payload)
	must(t, err)
	var fixture struct {
		Data struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		} `json:"data"`
	}
	must(t, json.Unmarshal(contract.Read(t, "fcm/DEVICE_CONNECTED_PAYLOAD.json"), &fixture))
	if err := contract.Equal(fixture.Data.Payload, payload); err != nil || sent.typ != fixture.Data.Type || sent.user != user ||
		!sent.expiresAt.Equal(webNow.Add(12*time.Hour)) {
		t.Fatalf("push %+v: %v", sent, err)
	}
	if sent.alert.TitleLocKey != wire.PushLocKeysDeviceConnectedTitle || sent.alert.LocKey != wire.PushLocKeysDeviceConnectedAgent ||
		!slices.Equal(sent.alert.LocArgs, []string{"nas"}) || sent.alert.CollapseID != "connection-"+agentConnectionID.String() {
		t.Fatalf("alert %+v", sent.alert)
	}
	n.connected(context.Background(), user, webConnectionID, wire.ClientTypeWeb, "Chrome, macOS")
	if web := push.sent[1].alert; web.LocKey != wire.PushLocKeysDeviceConnectedWeb || len(web.LocArgs) != 0 {
		t.Fatalf("web alert %+v", web)
	}
}
