package wire_test

import (
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestConnectionsFixtures(t *testing.T) {
	contract.RoundTripHTTP[wire.CreatedChallenge](t, "http/connections/createPairChallenge.json")
	contract.RoundTripHTTP[wire.PairingClaimResponse](t, "http/connections/claimPairChallenge.json")
	contract.RoundTripHTTP[wire.PairingClaimResponse](t, "http/connections/claimPairChallengeIdentity.json")
	contract.RoundTrip[wire.Jwks](t, "http/connections/pairJwks.json")
	contract.RoundTripHTTP[wire.ApprovedPairing](t, "http/connections/approvePairing.json")
	contract.RoundTripHTTP[wire.UserDevices](t, "http/connections/userDevices.json")
	contract.RoundTripHTTP[wire.ConnectionInfo](t, "http/connections/updateConnectionScopes.json")
	contract.RoundTripHTTP[struct{}](t, "http/connections/revokeConnection.json")
	contract.RoundTripHTTP[struct{}](t, "http/connections/connectionItmoEnded.json")
	contract.RoundTripHTTP[struct{}](t, "http/connections/connectionItmoClosed.json")
	contract.RoundTripHTTP[struct{}](t, "http/connections/signOutInstall.json")

	// A released app opens without `?protocol=2` and reads no protocol, app or grants key at all.
	v1 := contract.RoundTripHTTP[wire.PairingPreview](t, "http/connections/openPairing.json")
	if v1.Protocol != nil || v1.App != nil || v1.Grants != nil {
		t.Errorf("openPairing: the protocol-1 preview carries protocol-2 fields: %+v", v1)
	}
	for _, file := range []string{"http/connections/openPairingProtocol2.json", "http/connections/openPairingConfidential.json", "http/connections/openPairingWatch.json"} {
		v2 := contract.RoundTripHTTP[wire.PairingPreview](t, file)
		if v2.Protocol == nil || *v2.Protocol != 2 || v2.App == nil || v2.Grants == nil {
			t.Errorf("%s: the protocol-2 preview lacks its fields: %+v", file, v2)
		}
	}
}

func TestClientFixtures(t *testing.T) {
	contract.RoundTripHTTP[struct{}](t, "http/client/clientSignals.json")
	contract.Request[wire.ClientSignalsRequest](t, "requests/ClientSignalsRequest.json")
	contract.RoundTripHTTP[wire.ClientMe](t, "http/client/clientMe.json")
	contract.RoundTripHTTP[wire.CreatedChallenge](t, "http/client/renewPairing.json")
	contract.RoundTripHTTP[struct{}](t, "http/client/revokeClientSelf.json")
	contract.RoundTripHTTP[struct{}](t, "http/client/updateClientStatus.json")

	page := contract.RoundTripHTTP[wire.ClientEventsPage](t, "http/client/clientEvents.json")
	if len(page.Events) != 1 || len(page.Events[0].Payload) == 0 {
		t.Errorf("clientEvents: the payload did not pass through: %+v", page)
	}
}

func TestDeviceConnectedFCMFixture(t *testing.T) {
	payload := contract.RoundTripFCM[wire.DeviceConnectedPayload](t, "fcm/DEVICE_CONNECTED_PAYLOAD.json")
	if got := payload.FcmType(); got != "DEVICE_CONNECTED_PAYLOAD" {
		t.Errorf("FcmType() = %q", got)
	}
	if payload.Client != string(wire.ClientTypeAgent) {
		t.Errorf("client = %q", payload.Client)
	}
}

// The request bodies have no fixtures: these pin the Kotlin constructor rules instead.
func TestConnectionsRequests(t *testing.T) {
	accepted := []struct {
		name string
		body string
		into any
	}{
		{"create, protocol 1", `{"kind":"CONNECT","client":"agent","keyCommitment":"c","name":"nas","version":"1.2.0","platform":"linux","scopes":["sport","friends:read"]}`, &wire.CreateChallengeRequest{}},
		{"create, protocol 2", `{"kind":"CONNECT","keyCommitment":"c","name":"n","clientId":"itmo-mcp","grants":[{"id":"widgets:sport"},{"id":"itmo:sso","required":true}],"clientAssertion":"a.b.c"}`, &wire.CreateChallengeRequest{}},
		{"create, nulls", `{"kind":"RENEW","client":null,"keyCommitment":"c","name":"n","version":null,"platform":null,"scopes":null,"clientId":null,"grants":null,"clientAssertion":null}`, &wire.CreateChallengeRequest{}},
		{"renew", `{"keyCommitment":"c"}`, &wire.RenewChallengeRequest{}},
		{"renew with grants", `{"keyCommitment":"c","grants":[{"id":"identity","required":null}],"clientAssertion":"a"}`, &wire.RenewChallengeRequest{}},
		{"claim", `{"claimSecret":"s"}`, &wire.ClaimPairingRequest{}},
		{"approve, every key null", `{"sealedBundle":null,"scopes":null,"itmo":null,"granted":null}`, &wire.ApprovePairingRequest{}},
		{"approve, no keys", `{}`, &wire.ApprovePairingRequest{}},
		{"approve, protocol 1", `{"sealedBundle":"b","scopes":["sport"],"itmo":{"sid":"s","expiresAt":"2026-12-30T09:00:00Z"}}`, &wire.ApprovePairingRequest{}},
		{"approve, protocol 2", `{"sealedBundle":null,"scopes":null,"itmo":null,"granted":["widgets:sport","identity"]}`, &wire.ApprovePairingRequest{}},
		{"scopes", `{"scopes":[]}`, &wire.UpdateScopesRequest{}},
		{"status", `{"itmo":"closed"}`, &wire.ClientStatusRequest{}},
		{"status with version", `{"itmo":"ok","version":"1.4.0"}`, &wire.ClientStatusRequest{}},
	}
	for _, c := range accepted {
		if err := jsonx.Unmarshal([]byte(c.body), c.into); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}

	refused := []struct {
		name string
		body string
		into any
	}{
		{"create without kind", `{"keyCommitment":"c","name":"n"}`, &wire.CreateChallengeRequest{}},
		{"create without keyCommitment", `{"kind":"CONNECT","name":"n"}`, &wire.CreateChallengeRequest{}},
		{"create without name", `{"kind":"CONNECT","keyCommitment":"c"}`, &wire.CreateChallengeRequest{}},
		{"create with a null name", `{"kind":"CONNECT","keyCommitment":"c","name":null}`, &wire.CreateChallengeRequest{}},
		{"create with a kind in lower case", `{"kind":"connect","keyCommitment":"c","name":"n"}`, &wire.CreateChallengeRequest{}},
		{"create with a client by its constant name", `{"kind":"CONNECT","client":"AGENT","keyCommitment":"c","name":"n"}`, &wire.CreateChallengeRequest{}},
		{"create with an unknown scope", `{"kind":"CONNECT","keyCommitment":"c","name":"n","scopes":["sport","root"]}`, &wire.CreateChallengeRequest{}},
		{"create with a grant without id", `{"kind":"CONNECT","keyCommitment":"c","name":"n","grants":[{"required":true}]}`, &wire.CreateChallengeRequest{}},
		{"renew without keyCommitment", `{"grants":[]}`, &wire.RenewChallengeRequest{}},
		{"claim without claimSecret", `{"clientAssertion":"a"}`, &wire.ClaimPairingRequest{}},
		{"approve with an itmo session without its end", `{"itmo":{"sid":"s"}}`, &wire.ApprovePairingRequest{}},
		{"approve with a null granted id", `{"granted":[null]}`, &wire.ApprovePairingRequest{}},
		{"scopes absent", `{}`, &wire.UpdateScopesRequest{}},
		{"scopes null", `{"scopes":null}`, &wire.UpdateScopesRequest{}},
		{"status without itmo", `{"version":"1.4.0"}`, &wire.ClientStatusRequest{}},
		{"status with an unknown itmo", `{"itmo":"OK"}`, &wire.ClientStatusRequest{}},
	}
	for _, c := range refused {
		if err := jsonx.Unmarshal([]byte(c.body), c.into); err == nil {
			t.Errorf("%s: accepted %s", c.name, c.body)
		}
	}

	var create wire.CreateChallengeRequest
	body := `{"kind":"CONNECT","client":"mcp","keyCommitment":"c","name":"n","scopes":["links:read"],"grants":[{"id":"itmo:sso","required":true}]}`
	if err := jsonx.Unmarshal([]byte(body), &create); err != nil {
		t.Fatal(err)
	}
	if create.Kind != wire.PairKindConnect || create.Client == nil || *create.Client != wire.ClientTypeMcp ||
		create.Scopes == nil || len(*create.Scopes) != 1 || (*create.Scopes)[0] != wire.ConnectionScopeLinksRead ||
		create.Grants == nil || len(*create.Grants) != 1 || (*create.Grants)[0].Required == nil || !*(*create.Grants)[0].Required ||
		create.Version != nil || create.ClientID != nil {
		t.Errorf("create read as %+v", create)
	}
}

func TestJwkDefaults(t *testing.T) {
	key := wire.Jwk{X: "x", Kid: "identity-1"}
	key.SetDefaults()
	got, err := jsonx.Marshal(wire.Jwks{Keys: []wire.Jwk{key}})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"keys":[{"kty":"OKP","crv":"Ed25519","x":"x","kid":"identity-1","use":"sig","alg":"EdDSA"}]}`
	if string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if empty, _ := jsonx.Marshal(wire.Jwks{}); string(empty) != `{"keys":[]}` {
		t.Errorf("no keys written as %s", empty)
	}
}
