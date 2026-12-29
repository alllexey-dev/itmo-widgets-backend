package connections

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

type deliveryHTTPWorld struct {
	*harness
	s            *apitest.Server
	owner, conn  uuid.UUID
	isu          int
	phone, agent apitest.With
	token, path  string
}

func deliveryRequest(t *testing.T, name string) []byte {
	t.Helper()
	return contract.Read(t, "requests/"+name+".json")
}

// Exercise the real chain, resolver, QR lifecycle and PostgreSQL transactions. Fix only the
// synthetic challenge id so the exact same offer is usable in the cross-client fixtures.
func newDeliveryHTTP(t *testing.T, enabled bool) *deliveryHTTPWorld {
	t.Helper()
	h := newHarness(t, func(c *config.Connections) { c.AgentDeliveryEnabled = enabled })
	s := apitest.NewWith(t, apitest.Options{Resolver: h.m.Resolver(), Sessions: h.m.Sessions()}, h.m)
	isu := int(nextISU.Add(1))
	owner := s.Enroll(isu)
	_, err := h.db.Pool().Exec(h.ctx, "INSERT INTO users (id, isu, enrolled_at) VALUES ($1,$2,now())", owner, isu)
	must(t, err)
	grants := []string{"widgets:sport", grantItmoRefresh}
	qr := h.create(h.clientRequest(deliveryClient, grantReqs(grants...)))
	reg := contract.Request[wire.RegisterDeliveryRequest](t, "requests/RegisterDeliveryRequest.json")
	_, err = h.db.Pool().Exec(h.ctx, "UPDATE connection_pair_challenges SET id=$1 WHERE id=$2", reg.PairingID, qr.ChallengeID)
	must(t, err)
	qr.ChallengeID = reg.PairingID
	_, err = h.openV2(owner, qr.Code)
	must(t, err)
	req := approval(pgBundleTx, nil, h.itmoSession())
	req.Itmo.Sid = "synthetic-current"
	req.Granted = &grants
	id, err := h.approve(owner, qr.ChallengeID, req)
	must(t, err)
	token := *h.claimed(qr).token
	return &deliveryHTTPWorld{harness: h, s: s, owner: owner, conn: id, isu: isu,
		phone: apitest.Bearer(isu), agent: apitest.Authorization("Bearer " + token), token: token,
		path: strings.Replace(ownerDeliveryPath, "{id}", id.String(), 1)}
}

func (w *deliveryHTTPWorld) call(method, path string, body any, status int, with ...apitest.With) *apitest.Result {
	w.t.Helper()
	res := w.s.Do(w.t, method, path, body, with...)
	if res.Status != status || !strings.Contains(res.Header.Get("Cache-Control"), "no-store") {
		w.t.Fatalf("%s %s: status=%d, want %d with no-store", method, path, res.Status, status)
	}
	return res
}

func (w *deliveryHTTPWorld) golden(file, method, path string, body any, caller apitest.With) {
	w.t.Helper()
	res := w.call(method, path, body, 200, caller)
	if err := contract.Equal(contract.Read(w.t, "http/"+file+".json"), res.Body); err != nil {
		w.t.Fatalf("wrong delivery response: %s", file)
	}
}

func (w *deliveryHTTPWorld) register() {
	w.t.Helper()
	w.golden("client/registerDelivery", "POST", agentDeliveryPath+"/register", deliveryRequest(w.t, "RegisterDeliveryRequest"), w.agent)
}

func (w *deliveryHTTPWorld) publish() {
	w.t.Helper()
	w.golden("connections/publishDelivery", "POST", w.path, deliveryRequest(w.t, "DeliveryOffer"), w.phone)
}

func TestDeliveryHTTPGoldenAndLostResponses(t *testing.T) {
	w := newDeliveryHTTP(t, true)
	w.register()
	w.register()
	var status wire.OwnerDelivery
	w.call("GET", w.path, nil, 200, w.phone).Data(t, &status)
	if status.Receipt.Phase != "EMPTY" || status.Receipt.DeliveryID != nil || status.Receipt.Version != 0 || status.Cleanup != nil {
		t.Fatal("expected an empty slot")
	}
	w.publish()
	w.publish()
	owner := w.call("GET", w.path, nil, 200, w.phone)
	if bytes.Contains(owner.Body, []byte("sealedBlob")) || bytes.Contains(owner.Body, []byte("synthetic-new")) {
		t.Fatal("phone received staged contents")
	}
	for range 2 {
		w.golden("client/agentDelivery", "GET", agentDeliveryPath, nil, w.agent)
	}
	ack := deliveryRequest(t, "DeliveryDecisionRequest")
	for range 2 {
		w.golden("client/decideDelivery", "POST", agentDeliveryPath+"/decision", ack, w.agent)
	}
	var current wire.AgentDelivery
	w.call("GET", agentDeliveryPath, nil, 200, w.agent).Data(t, &current)
	if current.Receipt.Phase != "ACKED" || current.Offer != nil {
		t.Fatal("an ACK retry did not leave a terminal receipt")
	}
	w.golden("connections/ownerDelivery", "GET", w.path, nil, w.phone)
	w.call("POST", w.path+"/cancel", deliveryRequest(t, "CancelDeliveryRequest"), 409, w.phone)
	w.call("POST", w.path+"/closed", `{"sid":"wrong"}`, 409, w.phone)
	w.golden("connections/closeDeliverySession", "POST", w.path+"/closed", deliveryRequest(t, "DeliveryClosedRequest"), w.phone)
	if w.holdsSession("synthetic-current") || !w.isClientSession("synthetic-new") {
		t.Fatal("late closure touched the wrong login")
	}
	w.call("POST", w.path+"/closed", `{"sid":"synthetic-new"}`, 200, w.phone)
	if w.holdsSession("synthetic-new") {
		t.Fatal("active session not closed")
	}
	offer := contract.Request[wire.DeliveryOffer](t, "requests/DeliveryOffer.json")
	for _, s := range []string{w.token, offer.SealedBlob, offer.Itmo.Sid, "synthetic-current"} {
		if strings.Contains(w.logs.String(), s) {
			t.Fatal("logged delivery data")
		}
	}
}

func TestDeliveryHTTPRefusalAndCancellation(t *testing.T) {
	for _, action := range []string{"reject", "cancel", "timeout"} {
		t.Run(action, func(t *testing.T) {
			w := newDeliveryHTTP(t, true)
			w.register()
			w.publish()
			switch action {
			case "cancel":
				for range 2 {
					w.golden("connections/cancelDelivery", "POST", w.path+"/cancel", deliveryRequest(t, "CancelDeliveryRequest"), w.phone)
				}
			case "reject":
				reject := contract.Request[wire.DeliveryDecisionRequest](t, "requests/DeliveryDecisionRequest.json")
				reject.Decision = "REJECT"
				w.call("POST", agentDeliveryPath+"/decision", reject, 200, w.agent)
			case "timeout":
				w.clock.Advance(7 * 24 * time.Hour)
			}
			w.call("POST", agentDeliveryPath+"/decision", deliveryRequest(t, "DeliveryDecisionRequest"), 409, w.agent)
			var status wire.OwnerDelivery
			w.call("GET", w.path, nil, 200, w.phone).Data(t, &status)
			if status.Receipt.Phase != "CANCELLED" || status.Cleanup == nil || status.Cleanup.Sid != "synthetic-new" {
				t.Fatal("missing cancelled session")
			}
			w.call("POST", w.path+"/closed", `{"sid":"synthetic-new"}`, 200, w.phone)
			if !w.isClientSession("synthetic-current") || w.holdsSession("synthetic-new") {
				t.Fatal("refusal changed the active login")
			}
		})
	}
}

func TestDeliveryHTTPAuthorizationEveryRoute(t *testing.T) {
	w := newDeliveryHTTP(t, true)
	w.register()
	w.publish()
	web, _ := w.connect(w.user(), wire.ClientTypeWeb)
	mcp, _ := w.connect(w.user(), wire.ClientTypeMcp)
	other := w.registeredAgent("synthetic-other")
	otherAgent := apitest.Authorization("Bearer " + other.token)
	otherISU := int(nextISU.Add(1))
	_, err := w.db.Pool().Exec(w.ctx, "INSERT INTO users (id, isu, enrolled_at) VALUES ($1,$2,now())", w.s.Enroll(otherISU), otherISU)
	must(t, err)
	for _, tc := range []struct {
		method, path, fixture string
		agent                 bool
	}{
		{"GET", agentDeliveryPath, "", true},
		{"POST", agentDeliveryPath + "/register", "RegisterDeliveryRequest", true},
		{"POST", agentDeliveryPath + "/decision", "DeliveryDecisionRequest", true},
		{"GET", w.path, "", false},
		{"POST", w.path, "DeliveryOffer", false},
		{"POST", w.path + "/cancel", "CancelDeliveryRequest", false},
		{"POST", w.path + "/closed", "DeliveryClosedRequest", false},
	} {
		var body any
		if tc.fixture != "" {
			body = deliveryRequest(t, tc.fixture)
		}
		w.call(tc.method, tc.path, body, 401)
		for _, cred := range []apitest.With{apitest.Authorization("Bearer " + mcp),
			cookie(web), apitest.BearerSession(w.isu, "synthetic-new"), apitest.BearerSession(w.isu, "synthetic-current")} {
			w.call(tc.method, tc.path, body, 403, cred, apitest.Header(auth.WebRequestHeader, "1"))
		}
		// A web token is only a cookie and an agent's only a header: elsewhere each is unknown.
		for _, cred := range []apitest.With{apitest.Authorization("Bearer " + web), cookie(w.token)} {
			w.call(tc.method, tc.path, body, 401, cred, apitest.Header(auth.WebRequestHeader, "1"))
		}
		good, bad := w.phone, w.agent
		if tc.agent {
			good, bad = w.agent, w.phone
			if tc.method == "GET" {
				res := w.call(tc.method, tc.path, body, 200, otherAgent, apitest.Header("X-Connection-Id", w.conn.String()))
				if bytes.Contains(res.Body, []byte("sealedBlob")) {
					t.Fatal("another agent got this offer")
				}
			} else {
				w.call(tc.method, tc.path, body, 409, otherAgent)
			}
		} else {
			w.call(tc.method, tc.path, body, 404, apitest.Bearer(otherISU), apitest.Header("X-User-Id", w.owner.String()))
		}
		w.call(tc.method, tc.path, body, 403, bad)
		w.call(tc.method, tc.path+"?owner="+w.owner.String(), body, 400, good)
	}
	// Another spelling of the path is no way around the policy.
	escaped := strings.Replace(w.path, "itmo-delivery", "%69tmo-delivery", 1)
	w.call("GET", escaped, nil, 404, cookie(web))
	w.golden("client/agentDelivery", "GET", agentDeliveryPath, nil, w.agent)
}

func TestDeliveryHTTPDisabledAndEmergencyCleanup(t *testing.T) {
	w := newDeliveryHTTP(t, false)
	w.call("POST", agentDeliveryPath+"/register", deliveryRequest(t, "RegisterDeliveryRequest"), 403, w.agent)
	w.call("GET", agentDeliveryPath, nil, 403, w.agent)
	w.call("POST", w.path, deliveryRequest(t, "DeliveryOffer"), 403, w.phone)
	w.m.deps.Config.AgentDeliveryEnabled = true
	w.register()
	w.publish()
	w.m.deps.Config.AgentDeliveryEnabled = false
	w.call("GET", agentDeliveryPath, nil, 403, w.agent)
	w.call("POST", agentDeliveryPath+"/decision", deliveryRequest(t, "DeliveryDecisionRequest"), 403, w.agent)
	w.call("POST", w.path, deliveryRequest(t, "DeliveryOffer"), 403, w.phone)
	w.golden("connections/cancelDelivery", "POST", w.path+"/cancel", deliveryRequest(t, "CancelDeliveryRequest"), w.phone)
	w.call("GET", w.path, nil, 200, w.phone)
	w.call("POST", w.path+"/closed", `{"sid":"synthetic-new"}`, 200, w.phone)
	w.call("POST", w.path+"/closed", `{"sid":"synthetic-current"}`, 200, w.phone)
}

func TestDeliveryHTTPRevokeNeverWaitsForAck(t *testing.T) {
	w := newDeliveryHTTP(t, true)
	w.register()
	w.publish()
	path := strings.TrimSuffix(w.path, "/itmo-delivery")
	r := w.call("POST", path+"/itmo-closed", nil, 409, w.phone)
	if r.ErrorCode(t) != "update_required" {
		t.Fatal("legacy closure erased the current login")
	}
	w.call("POST", path+"/revoke", nil, 200, w.phone)
	w.call("GET", agentDeliveryPath, nil, 401, w.agent)
	w.call("POST", agentDeliveryPath+"/decision", deliveryRequest(t, "DeliveryDecisionRequest"), 401, w.agent)
	w.call("POST", path+"/itmo-ended", nil, 200, w.phone)
	w.call("GET", w.path, nil, 200, w.phone)
	w.call("POST", w.path+"/closed", `{"sid":"synthetic-new"}`, 200, w.phone)
}

func TestDeliveryHTTPRequiresTheExplicitLatestRegistration(t *testing.T) {
	w := newDeliveryHTTP(t, true)
	w.call("GET", agentDeliveryPath, nil, 409, w.agent)
	w.call("GET", w.path, nil, 409, w.phone)
	w.call("POST", w.path+"/closed", deliveryRequest(t, "DeliveryClosedRequest"), 409, w.phone)
	w.call("POST", w.path, deliveryRequest(t, "DeliveryOffer"), 409, w.phone)
	w.call("POST", agentDeliveryPath+"/register", `{"pairingId":"00000000-0000-4000-8000-000000000001"}`, 409, w.agent)
	w.clock.Advance(registrationTTL)
	w.call("POST", agentDeliveryPath+"/register", deliveryRequest(t, "RegisterDeliveryRequest"), 409, w.agent)
}

func TestDeliveryHTTPRejectsUnknownOrAmbiguousMetadata(t *testing.T) {
	w := newDeliveryHTTP(t, true)
	w.register()
	valid := string(deliveryRequest(t, "DeliveryOffer"))
	for _, bad := range []string{
		`{"userId":"synthetic-owner",` + valid[1:],
		`{"cookie":"synthetic-private",` + valid[1:],
		`{"expectedVersion":2,` + valid[1:],
		strings.Replace(valid, `"expectedVersion": 0`, `"expectedVersion": null`, 1),
		strings.Replace(valid, `"expectedVersion": 0`, `"expectedVersion": "0"`, 1),
		strings.Replace(valid, `"sid":`, `"refreshToken":"synthetic-private","sid":`, 1),
		strings.Replace(valid, `"sid":`, `"\\u0073id":"synthetic-private","sid":`, 1),
		strings.Replace(valid, `"sealedBlob": "`, `"sealedBlob": "+`, 1),
		strings.Replace(valid, `"2026-10-12T09:00:00Z"`, `1791795600`, 1),
		valid + "{}", valid + strings.Repeat(" ", maxDeliveryBody),
	} {
		res := w.call("POST", w.path, bad, 400, w.phone)
		if bytes.Contains(res.Body, []byte("synthetic-private")) {
			t.Fatal("echoed rejected fields")
		}
	}
	w.call("POST", w.path, valid, 415, w.phone, apitest.Header("Content-Type", "text/plain"))
	w.call("GET", w.path, "{}", 400, w.phone)
	w.call("GET", agentDeliveryPath, "{}", 400, w.agent)
	o := contract.Request[wire.DeliveryOffer](t, "requests/DeliveryOffer.json")
	o.ItmoGrants = append(o.ItmoGrants, grantItmoSSO)
	w.call("POST", w.path, o, 409, w.phone)
	w.publish()
	for _, request := range []string{
		`{}`, `{"decision":"ACK"}`, `{"deliveryId":null,"version":1,"decision":"ACK"}`,
		strings.Replace(string(deliveryRequest(t, "DeliveryDecisionRequest")), "ACK", "UNKNOWN", 1),
	} {
		w.call("POST", agentDeliveryPath+"/decision", request, 400, w.agent)
	}
	w.golden("client/agentDelivery", "GET", agentDeliveryPath, nil, w.agent)
}
