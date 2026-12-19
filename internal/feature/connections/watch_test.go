package connections

import (
	"context"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

type testSheetConsent struct {
	owner uuid.UUID
	on    bool
}

func (s *testSheetConsent) Enabled(_ context.Context, owner uuid.UUID) (bool, error) {
	return s.owner == owner && s.on, nil
}

func watchContext() context.Context {
	return phoneContext(httptest.NewRequest("GET", "/?watch=1", nil))
}

func watchRegistry(h *harness) ports.ConnectionClient {
	c := h.entry("itmo-widgets-agent")
	c.Grants = append(c.Grants, ports.ClientGrant{ID: grantItmoSSO})
	for _, kind := range wire.CheckKind("").EnumValues() {
		c.Grants = append(c.Grants, ports.ClientGrant{ID: "widgets:watch:" + kind, RequestedByDefault: kind != "bars" && kind != "sheets"})
	}
	return c
}

func watchApproval(ids ...string) wire.ApprovePairingRequest {
	req := approval(pgBundleTx, nil, &wire.ItmoSession{Sid: pgSID, ExpiresAt: instant(pgNow.Add(90 * 24 * time.Hour))})
	req.Granted = &ids
	return req
}

func TestWatchScopePolicyAndLegacyDefaults(t *testing.T) {
	h := newHarness(t)
	reg := watchRegistry(h)
	for _, mutate := range []func(*ports.ConnectionClient){
		func(c *ports.ConnectionClient) { c.ID = "other-agent" },
		func(c *ports.ConnectionClient) { c.Kind = wire.ClientTypeMcp },
		func(c *ports.ConnectionClient) { c.Deployment = wire.ClientDeploymentHosted },
		func(c *ports.ConnectionClient) { clientGrant(c, "widgets:watch:bars").RequestedByDefault = true },
		func(c *ports.ConnectionClient) { clientGrant(c, "widgets:watch:sheets").Required = true },
		func(c *ports.ConnectionClient) { clientGrant(c, grantItmoSSO).RequestedByDefault = true },
		func(c *ports.ConnectionClient) {
			c.Grants = slices.DeleteFunc(c.Grants, func(g ports.ClientGrant) bool { return g.ID == grantItmoSSO })
		},
	} {
		bad := cloneClient(reg)
		mutate(&bad)
		wantCode(t, validateClient(&bad), apierr.InvalidRequestData)
	}
	h.save(reg)
	for _, scopes := range []*[]wire.ConnectionScope{nil, {}} {
		req := h.request(wire.ClientTypeAgent, "nas")
		req.Scopes = scopes
		ch := h.create(req)
		if h.protocolOf(ch) != 1 || h.requestedOf(ch) != `[{"id":"widgets:sport","required":false},{"id":"itmo:refresh:student-personal-cabinet","required":true}]` {
			t.Fatal("protocol 1 acquired new defaults")
		}
	}
	for _, id := range []string{"widgets:watch:bars", "widgets:watch:sheets", "widgets:watch:marks", grantItmoSSO} {
		grants := grantReqs("widgets:sport", id)
		(*grants)[1].Required = ptr(true)
		_, err := h.m.pairing.create(h.ctx, h.clientRequest(reg.ID, grants), pgIP)
		wantCode(t, err, apierr.InvalidRequestData)
	}
}

func TestWatchPairingNeedsAwarePhoneExplicitSSOAndLiveRegistry(t *testing.T) {
	h := signalSetup(t)
	reg := watchRegistry(h.harness)
	h.save(reg)
	owner := h.user()
	created := h.create(h.clientRequest(reg.ID, grantReqs("widgets:sport", "widgets:watch:marks", "widgets:watch:bars", grantItmoSSO)))
	_, err := h.openV2(owner, created.Code)
	wantCode(t, err, apierr.UpdateRequired)
	for _, query := range []string{"watch=0", "watch=1&watch=0", "watch=true"} {
		old := phoneContext(httptest.NewRequest("GET", "/?"+query, nil))
		_, err = h.m.pairing.open(old, owner, created.Code, ptr(2))
		wantCode(t, err, apierr.UpdateRequired)
	}
	if h.count("SELECT count(*) FROM connection_pair_challenges WHERE id=$1 AND opened_by IS NULL", created.ChallengeID) != 1 {
		t.Fatal("old phone claimed a watch code")
	}
	ctx := watchContext()
	_, err = h.m.pairing.open(ctx, owner, created.Code, ptr(2))
	must(t, err)
	req := watchApproval("widgets:sport", grantItmoRefresh, "widgets:watch:marks", "widgets:watch:bars", grantItmoSSO)
	_, err = h.approve(owner, created.ChallengeID, req)
	wantCode(t, err, apierr.UpdateRequired)
	_, err = h.m.pairing.approve(ctx, owner, created.ChallengeID, watchApproval("widgets:watch:bars", grantItmoRefresh))
	wantCode(t, err, apierr.PermissionDenied)
	h.exec("UPDATE connection_clients SET status='suspended' WHERE id=$1", reg.ID)
	_, err = h.m.pairing.approve(ctx, owner, created.ChallengeID, req)
	wantCode(t, err, apierr.PermissionDenied)
	h.exec("UPDATE connection_clients SET status='active' WHERE id=$1", reg.ID)
	id, err := h.m.pairing.approve(ctx, owner, created.ChallengeID, req)
	must(t, err)
	claimed := h.claimed(created)
	if !slices.ContainsFunc(claimed.connection.Scopes, func(g wire.ScopeGrant) bool { return g.Scope.ID == wire.ConnectionScopeWatchBars && g.Granted }) {
		t.Fatal("approved SSO and BARS missing from the agent claim")
	}
	if got := h.scopes(id); got != "sport,watch:marks,watch:bars" {
		t.Fatal(got)
	}
	must(t, h.m.service.reportStatus(ctx, id, wire.ItmoStatusOk, nil))
	h.post(*claimed.token, `{"kinds":["marks","bars"]}`, 200, "")
	must(t, h.m.service.itmoClosed(ctx, owner, id))
	if got := h.scopes(id); got != "sport,watch:marks" {
		t.Fatal(got)
	}
	_, err = h.m.service.updateScopes(ctx, owner, id, []wire.ConnectionScope{wire.ConnectionScopeSport, wire.ConnectionScopeWatchBars}, true)
	wantCode(t, err, apierr.PermissionDenied)
}

func (h *signalHarness) scopes(id uuid.UUID) string {
	h.t.Helper()
	var scopes string
	must(h.t, h.db.Pool().QueryRow(h.ctx, "SELECT scopes FROM connections WHERE id=$1", id).Scan(&scopes))
	return scopes
}

func TestWatchOldPhoneAndRenewalCannotRewriteHiddenScopes(t *testing.T) {
	h := signalSetup(t)
	owner := h.user()
	token, id := h.agent(owner, "sport,friends:read,watch:marks,watch:bars,future:scope")
	h.exec("UPDATE connections SET itmo_grants=$2 WHERE id=$1", id, []string{grantItmoRefresh, grantItmoSSO})
	h.save(watchRegistry(h.harness))
	for _, g := range h.devicesOf(owner, nil).Connections[0].Scopes {
		if isWatch(g.Scope.ID) {
			t.Fatal("old devices exposed watch grants")
		}
	}
	legacy := []wire.ConnectionScope{wire.ConnectionScopeSport}
	got, err := h.m.service.updateScopes(h.ctx, owner, id, legacy, true)
	must(t, err)
	if len(got.Scopes) != 3 || h.scopes(id) != "sport,watch:marks,watch:bars,future:scope" {
		t.Fatal("old phone lost or saw hidden scopes")
	}
	widen := []wire.ConnectionScope{wire.ConnectionScopeSport, wire.ConnectionScopeWatchQR}
	_, err = h.m.service.updateScopes(h.ctx, owner, id, widen, true)
	wantCode(t, err, apierr.UpdateRequired)
	_, err = h.m.service.updateScopes(watchContext(), owner, id, widen, false)
	wantCode(t, err, apierr.PermissionDenied)

	renewal, err := h.m.pairing.renew(h.ctx, id, wire.RenewChallengeRequest{KeyCommitment: pgCommitmentTx}, pgIP)
	must(t, err)
	preview, err := h.openV2(owner, renewal.Code)
	must(t, err)
	if len(preview.RequestedScopes) != 1 || preview.RequestedScopes[0].ID != wire.ConnectionScopeSport {
		t.Fatal("legacy renewal exposed hidden scopes")
	}
	_, err = h.approve(owner, renewal.ChallengeID, approval(pgBundleTx, nil, h.itmoSession()))
	must(t, err)
	h.claimed(renewal)
	if got := h.scopes(id); got != "sport,watch:marks,future:scope" {
		t.Fatal("renewing without SSO must only revoke BARS", got)
	}
	h.post(token, `{"kinds":["bars"]}`, 403, "access_denied")
	_, err = h.m.service.updateScopes(watchContext(), owner, id, widen, true)
	must(t, err)
	if got := h.scopes(id); got != "sport,watch:qr,future:scope" {
		t.Fatal("explicit watch edit lost unknown scope", got)
	}
	h.exec("DELETE FROM connection_client_grants WHERE grant_id='widgets:watch:marks'")
	_, err = h.m.service.updateScopes(watchContext(), owner, id, []wire.ConnectionScope{wire.ConnectionScopeWatchMarks}, true)
	wantCode(t, err, apierr.PermissionDenied)
}

func TestWatchSheetsChecksConsentAndRevokesOnlyThisOwnersApprovals(t *testing.T) {
	h := signalSetup(t)
	owner, other := h.user(), h.user()
	ctx := watchContext()
	reg := watchRegistry(h.harness)
	h.save(reg)
	req := h.clientRequest(reg.ID, grantReqs("widgets:sport", "widgets:watch:sheets"))
	open := func() wire.CreatedChallenge {
		ch := h.create(req)
		_, err := h.m.pairing.open(ctx, owner, ch.Code, ptr(2))
		must(t, err)
		return ch
	}
	grant := watchApproval("widgets:sport", "widgets:watch:sheets", grantItmoRefresh)
	connected := open()
	_, err := h.m.pairing.approve(ctx, owner, connected.ChallengeID, grant)
	wantCode(t, err, apierr.PermissionDenied)
	consent := &testSheetConsent{owner: owner, on: true}
	h.m.service.sheetSync = consent
	h.m.checks.sheetSync = consent
	id, err := h.m.pairing.approve(ctx, owner, connected.ChallengeID, grant)
	must(t, err)
	token := *h.claimed(connected).token
	consent.on = false
	h.post(token, `{"kinds":["sheets"]}`, 403, "access_denied")
	_, err = h.m.service.updateScopes(ctx, owner, id, []wire.ConnectionScope{wire.ConnectionScopeSport, wire.ConnectionScopeWatchSheets}, true)
	wantCode(t, err, apierr.PermissionDenied)
	consent.on = true
	h.post(token, `{"kinds":["sheets"]}`, 200, "")
	opened := open()
	unclaimed := open()
	unclaimedID, err := h.m.pairing.approve(ctx, owner, unclaimed.ChallengeID, grant)
	must(t, err)
	unowned := h.create(req)
	foreign := h.create(req)
	_, err = h.m.pairing.open(ctx, other, foreign.Code, ptr(2))
	must(t, err)
	if err := h.m.RevokeSheetWatch(ctx, owner); err == nil {
		t.Fatal("revocation outside owner transaction")
	}
	var revoker ports.SheetSyncRevoker = h.m
	must(t, h.db.InTx(ctx, func(ctx context.Context) error {
		if _, err := h.m.deps.Locker.LockByID(ctx, owner); err != nil {
			return err
		}
		consent.on = false
		return revoker.RevokeSheetWatch(ctx, owner)
	}))
	consent.on = true
	h.clock.Advance(time.Minute)
	h.post(token, `{"kinds":["sheets"]}`, 403, "access_denied")
	if h.scopes(id) != "sport" || h.count("SELECT count(*) FROM connections WHERE id=$1 AND revoked_at IS NOT NULL", unclaimedID) != 1 {
		t.Fatal("sync re-enrolment could resurrect sheet access")
	}
	if h.count("SELECT count(*) FROM connection_pair_challenges WHERE id IN ($1,$2) AND status='EXPIRED' AND sealed_bundle IS NULL", opened.ChallengeID, unclaimed.ChallengeID) != 2 ||
		h.count("SELECT count(*) FROM connection_pair_challenges WHERE id IN ($1,$2) AND status='PENDING'", unowned.ChallengeID, foreign.ChallengeID) != 2 {
		t.Fatal("wrong sheet challenges expired")
	}
}

func TestWatchBarsClosedAgentReportOrHeartbeatIsPermanent(t *testing.T) {
	h := signalSetup(t)
	h.save(watchRegistry(h.harness))
	for _, poll := range []bool{false, true} {
		owner := h.user()
		token, id := h.agent(owner, "sport,watch:bars")
		h.exec("UPDATE connections SET itmo_grants=$2 WHERE id=$1", id, []string{grantItmoSSO})
		if poll {
			_, err := h.m.poller.poll(h.ctx, h.resolve(token), 0, 0, "closed")
			must(t, err)
		} else {
			must(t, h.m.service.reportStatus(h.ctx, id, wire.ItmoStatusClosed, nil))
		}
		must(t, h.m.service.reportStatus(h.ctx, id, wire.ItmoStatusOk, nil))
		if h.scopes(id) != "sport" {
			t.Fatal("status update re-enabled BARS")
		}
		h.post(token, `{"kinds":["bars"]}`, 403, "access_denied")
	}
}
