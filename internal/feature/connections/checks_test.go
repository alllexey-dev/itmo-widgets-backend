package connections

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const signalsPath = "/api/client/signals"

type signalCall struct {
	user  uuid.UUID
	kinds []wire.CheckKind
}

type signalPush struct {
	mu    sync.Mutex
	calls []signalCall
	fail  bool
}

func (p *signalPush) SendCheckRequest(ctx context.Context, user uuid.UUID, kinds []wire.CheckKind) error {
	if db.Active(ctx) {
		return errors.New("push in a transaction")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail {
		return errors.New("synthetic-private-upstream")
	}
	p.calls = append(p.calls, signalCall{user, kinds})
	return nil
}

type signalHarness struct {
	*harness
	server *apitest.Server
	push   *signalPush
}

func signalSetup(t *testing.T) *signalHarness {
	h := newHarness(t)
	p := &signalPush{}
	h.m.checks.sender = p
	server := apitest.NewWith(t, apitest.Options{Resolver: h.m.Resolver(), Sessions: h.m.Sessions()}, h.m)
	return &signalHarness{h, server, p}
}

func (h *signalHarness) exec(sql string, args ...any) {
	h.t.Helper()
	_, err := h.db.Pool().Exec(h.ctx, sql, args...)
	must(h.t, err)
}

// Only these tests provision the proposed grants. Neither a registry migration nor a default
// widens the permissions of an installed agent.
func (h *signalHarness) grants() {
	h.t.Helper()
	h.exec(`INSERT INTO connection_client_grants(client_id,grant_id,required,requested_by_default,position)
		SELECT 'itmo-widgets-agent', grant_id, false, false, ord+20
		FROM unnest($1::text[]) WITH ORDINALITY AS grants(grant_id,ord)`,
		[]string{"widgets:watch:schedule", "widgets:watch:marks", "widgets:watch:bars", "widgets:watch:sheets", "widgets:watch:qr", grantItmoSSO})
}

func (h *signalHarness) agent(owner uuid.UUID, scopes string) (string, uuid.UUID) {
	h.t.Helper()
	token, id := h.connect(owner, wire.ClientTypeAgent, wire.ConnectionScopeSport)
	h.exec(`UPDATE connections SET scopes=$2, itmo_status='OK' WHERE id=$1`, id, scopes)
	return token, id
}

func (h *signalHarness) post(token string, body string, status int, code string) {
	h.t.Helper()
	res := h.server.Do(h.t, "POST", signalsPath, body, apitest.Authorization("Bearer "+token))
	wantStatus(h.t, res, status, code)
	if status == 200 && !strings.Contains(string(res.Body), `"data":{}`) {
		h.t.Fatalf("unexpected reply %s", res.Body)
	}
}

func TestClientSignalsBindTheOwnerAndRejectWrongCallers(t *testing.T) {
	w := newWebHarness(t, agentConnectionID, "watch:schedule")
	const body = `{"kinds":["schedule"]}`
	wantStatus(t, w.s.Do(t, "POST", signalsPath, body), 401, "unauthorized")
	for _, caller := range []apitest.With{phone(), asWeb(), asMcp()} {
		wantStatus(t, w.s.Do(t, "POST", signalsPath, body, caller), 403, "access_denied")
	}
	for _, bad := range []string{`{}`, `{"kinds":["schedule","unknown"]}`, `{"kinds":[null]}`, `{"kinds":"schedule"}`, `{"kinds":["MARKS"]}`} {
		wantStatus(t, w.s.Do(t, "POST", signalsPath, bad, asAgent()), 400, "invalid_request")
	}
	wantCalls(t, w.b.taken())
	h := signalSetup(t)
	owner := h.user()
	token, id := h.connect(owner, wire.ClientTypeAgent, wire.ConnectionScopeSport)
	h.post(token, body, 403, "access_denied")
	h.grants()
	h.post(token, body, 403, "access_denied")
	h.exec(`UPDATE connections SET scopes='watch:schedule',itmo_status='OK',client_id=NULL WHERE id=$1`, id)
	h.post(token, body, 403, "access_denied")
	h.exec(`INSERT INTO connection_clients (id,kind,name,deployment,auth,status,created_at,updated_at)
		VALUES ('different-agent','agent','Other','self_hosted','public','active',now(),now())`)
	h.exec(`INSERT INTO connection_client_grants (client_id,grant_id,required,requested_by_default,position)
		SELECT 'different-agent',grant_id,required,requested_by_default,position FROM connection_client_grants WHERE client_id='itmo-widgets-agent'`)
	h.exec(`UPDATE connections SET client_id='different-agent' WHERE id=$1`, id)
	h.post(token, body, 403, "access_denied")
	h.exec(`UPDATE connections SET client='APP' WHERE id=$1`, id)
	h.post(token, body, 403, "access_denied")
	h.exec(`UPDATE connections SET revoked_at=now() WHERE id=$1`, id)
	h.post(token, body, 401, "unauthorized")
	if len(h.push.calls) != 0 {
		t.Fatal("non-agent or legacy client sent a check")
	}
}

func TestClientSignalsCurrentRegistryAndOwnerGrantsBeforeAllSideEffects(t *testing.T) {
	h := signalSetup(t)
	owner := h.user()
	token, id := h.agent(owner, "watch:marks,watch:qr")
	const body = `{"kinds":["marks","qr"]}`
	h.post(token, body, 403, "access_denied") // connection alone never suffices
	h.grants()
	h.post(token, `{"kinds":[]}`, 400, "invalid_request_data")
	h.post(token, `{"kinds":["qr","qr","qr","qr","qr","qr"]}`, 400, "invalid_request_data")
	h.post(token, `{"kinds":["marks","bars"]}`, 403, "access_denied")
	h.exec(`UPDATE connection_clients SET status='suspended' WHERE id='itmo-widgets-agent'`)
	h.post(token, body, 403, "access_denied")
	h.exec(`UPDATE connection_clients SET status='active' WHERE id='itmo-widgets-agent'`)
	h.exec(`UPDATE connections SET itmo_grants='{}' WHERE id=$1`, id)
	h.post(token, body, 403, "access_denied")
	h.exec(`UPDATE connections SET itmo_grants=$2 WHERE id=$1`, id, []string{grantItmoRefresh})
	h.post(token, body, 200, "")
	h.clock.Advance(time.Minute)
	h.exec(`DELETE FROM connection_client_grants WHERE client_id='itmo-widgets-agent' AND grant_id='widgets:watch:qr'`)
	h.post(token, body, 403, "access_denied")
	h.post(token, `{"kinds":["marks","marks"]}`, 200, "")
	want := []signalCall{{owner, []wire.CheckKind{"marks", "qr"}}, {owner, []wire.CheckKind{"marks"}}}
	if !reflect.DeepEqual(h.push.calls, want) || h.count("SELECT count(*) FROM connection_events") != 0 {
		t.Fatal("incorrect delivery or persistent events")
	}
}

func TestClientSignalsBarsRequiresSSOAndLiveSessionButSheetsDoNot(t *testing.T) {
	h := signalSetup(t)
	owner := h.user()
	token, id := h.agent(owner, "watch:bars,watch:qr,watch:sheets")
	h.grants()
	const bars = `{"kinds":["bars"]}`
	h.post(token, bars, 403, "access_denied")
	h.exec(`UPDATE connections SET itmo_grants=$2, itmo_status='CLOSED' WHERE id=$1`, id, []string{grantItmoSSO})
	h.post(token, bars, 403, "access_denied")
	h.exec(`UPDATE connections SET itmo_status='OK', itmo_expires_at=$2 WHERE id=$1`, id, h.clock.Now())
	h.post(token, bars, 403, "access_denied")
	h.exec(`UPDATE connections SET itmo_expires_at=$2 WHERE id=$1`, id, h.clock.Now().Add(time.Hour))
	h.post(token, bars, 200, "")
	h.post(token, `{"kinds":["qr"]}`, 403, "access_denied")
	must(t, h.m.service.itmoClosed(h.ctx, owner, id))
	h.post(token, bars, 403, "access_denied")
	h.post(token, `{"kinds":["sheets"]}`, 403, "access_denied")
	h.m.checks.sheetSync = &testSheetConsent{owner: owner, on: true}
	h.post(token, `{"kinds":["sheets"]}`, 200, "")
	if len(h.push.calls) != 2 {
		t.Fatal("wrong number of checks")
	}
}

func TestClientSignalsLimitBatchIsAtomicAndMultipleAgentsCoalesceByOwner(t *testing.T) {
	h := signalSetup(t)
	owner := h.user()
	other := h.user()
	const scopes = "watch:marks,watch:qr,watch:schedule"
	first, _ := h.agent(owner, scopes)
	second, _ := h.agent(owner, scopes)
	unrelated, _ := h.agent(other, scopes)
	h.grants()
	const marks = `{"kinds":["marks"]}`
	h.post(first, marks, 200, "")
	h.post(first, `{"kinds":["qr","marks"]}`, 429, "rate_limited")
	h.post(first, `{"kinds":["qr"]}`, 200, "")
	h.post(second, `{"kinds":["marks","schedule"]}`, 200, "")
	h.post(second, `{"kinds":["qr"]}`, 200, "")
	h.post(unrelated, marks, 200, "")
	h.clock.Advance(time.Minute - time.Millisecond)
	h.post(first, marks, 429, "rate_limited")
	h.clock.Advance(time.Millisecond)
	h.post(first, marks, 200, "")
	want := []signalCall{
		{owner, []wire.CheckKind{"marks"}},
		{owner, []wire.CheckKind{"qr"}},
		{owner, []wire.CheckKind{"schedule"}},
		{other, []wire.CheckKind{"marks"}},
		{owner, []wire.CheckKind{"marks"}},
	}
	if !reflect.DeepEqual(h.push.calls, want) {
		t.Fatalf("calls %+v", h.push.calls)
	}
}

func TestClientSignalsScopeRemovedAfterAuthentication(t *testing.T) {
	h := signalSetup(t)
	token, id := h.agent(h.user(), "watch:marks,watch:sheets")
	h.grants()
	agent, err := h.m.resolver.Resolve(h.ctx, token)
	must(t, err)
	h.m.checks.sheetSync = &testSheetConsent{owner: agent.UserID, on: true}
	h.exec(`UPDATE connections SET scopes='watch:marks' WHERE id=$1`, id)
	err = h.m.checks.submit(h.ctx, agent, []wire.CheckKind{"marks", "sheets"})
	wantCode(t, err, apierr.AccessDenied)
	h.post(token, `{"kinds":["marks"],"userId":"00000000-0000-0000-0000-000000000001"}`, 200, "")
	if !reflect.DeepEqual(h.push.calls, []signalCall{{agent.UserID, []wire.CheckKind{"marks"}}}) {
		t.Fatal("stale grants or client-supplied recipient used")
	}
}

func TestClientSignalsFailedSendAllowsImmediateRetry(t *testing.T) {
	h := signalSetup(t)
	owner := h.user()
	token, _ := h.agent(owner, "watch:marks,watch:qr")
	h.grants()
	h.push.fail = true
	const body = `{"kinds":["qr","marks"]}`
	h.post(token, body, 500, "internal_server_error")
	h.push.fail = false
	h.post(token, body, 200, "")
	if !reflect.DeepEqual(h.push.calls, []signalCall{{owner, []wire.CheckKind{"qr", "marks"}}}) || strings.Contains(h.logs.String(), "synthetic-private-upstream") {
		t.Fatal("retry failed or provider message logged")
	}
}

func TestClientSignalsConcurrentAgentsSendOnce(t *testing.T) {
	h := signalSetup(t)
	owner := h.user()
	a, _ := h.agent(owner, "watch:marks")
	b, _ := h.agent(owner, "watch:marks")
	h.grants()
	results := make(chan *apitest.Result, 2)
	for _, token := range []string{a, b} {
		go func() {
			results <- h.server.Do(t, "POST", signalsPath, `{"kinds":["marks"]}`, apitest.Authorization("Bearer "+token))
		}()
	}
	first, second := <-results, <-results
	wantStatus(t, first, 200, "")
	wantStatus(t, second, 200, "")
	if len(h.push.calls) != 1 {
		t.Fatalf("got %d calls", len(h.push.calls))
	}
}

func TestClientSignalsWatchNeedsProtocolTwoAndEnabledAgent(t *testing.T) {
	h := signalSetup(t)
	reg, err := h.m.registry.get(h.ctx, "itmo-widgets-agent")
	must(t, err)
	reg.Grants = append(reg.Grants, ports.ClientGrant{ID: "widgets:watch:marks"})
	_, err = h.m.registry.save(h.ctx, *reg)
	must(t, err)
	req := h.request(wire.ClientTypeAgent, "nas", wire.ConnectionScope("watch:marks"))
	_, err = h.m.pairing.create(h.ctx, req, pgIP)
	wantCode(t, err, apierr.InvalidRequestData)
	owner := h.user()
	token, _ := h.connect(owner, wire.ClientTypeAgent, wire.ConnectionScopeSport)
	h.m.resolver.access.cfg.AgentEnabled = false
	h.post(token, `{"kinds":["qr"]}`, 403, "permission_denied")
	if len(h.push.calls) != 0 {
		t.Fatal("disabled agent sent a check")
	}
}
