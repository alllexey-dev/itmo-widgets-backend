package connections

import (
	"context"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestSheetAgentPresenceRequiresClaimButNoHeartbeatOrExtraGrant(t *testing.T) {
	h := newHarness(t)
	owner := h.user()
	check := func(want bool) {
		t.Helper()
		err := h.db.InTx(h.ctx, func(ctx context.Context) error {
			found, err := h.m.deps.Locker.LockByID(ctx, owner)
			if err != nil || !found {
				t.Fatal("missing test owner")
			}
			got, err := h.m.LockSheetAgent(ctx, owner)
			if err == nil && got != want {
				t.Fatalf("connected=%t, want %t", got, want)
			}
			return err
		})
		must(t, err)
	}
	if _, err := h.m.LockSheetAgent(h.ctx, owner); err == nil {
		t.Fatal("read outside a transaction")
	}
	h.connect(owner, wire.ClientTypeMcp)
	h.connect(owner, wire.ClientTypeWeb)
	h.connect(h.user(), wire.ClientTypeAgent)
	other := h.entry("itmo-widgets-agent")
	other.ID = "another-agent"
	h.save(other)
	h.connectClient(owner, other.ID, grantReqs("widgets:sport", grantItmoRefresh), "widgets:sport", grantItmoRefresh)
	check(false)
	qr := h.open(owner, h.request(wire.ClientTypeAgent, "synthetic"))
	id, err := h.approve(owner, qr.ChallengeID, approval(pgBundleTx, nil, h.itmoSession()))
	must(t, err)
	check(false)
	h.claimed(qr)
	check(true)
	must(t, h.m.service.itmoClosed(h.ctx, owner, id))
	check(true)
	_, err = h.db.Pool().Exec(h.ctx, "UPDATE connections SET client_id=NULL WHERE id=$1", id)
	must(t, err)
	check(true)
	must(t, h.m.service.revoke(h.ctx, owner, id))
	check(false)
}

func TestSheetAgentRegistryTransitionsEraseTheSnapshot(t *testing.T) {
	h := newHarness(t)
	owner := h.user()
	_, id := h.connect(owner, wire.ClientTypeAgent)
	seed := func() {
		_, err := h.db.Pool().Exec(h.ctx, "INSERT INTO sheet_sync(user_id) VALUES ($1)", owner)
		must(t, err)
	}
	seed()
	entry := h.entry("itmo-widgets-agent")
	entry.Name = "Renamed agent"
	h.save(entry)
	if h.count("SELECT count(*) FROM sheet_sync WHERE user_id=$1", owner) != 1 {
		t.Fatal("presentation change erased settings")
	}
	entry.Deployment = wire.ClientDeploymentHosted
	h.save(entry)
	if h.count("SELECT count(*) FROM sheet_sync WHERE user_id=$1", owner) != 0 {
		t.Fatal("hosted client retained a snapshot")
	}
	err := h.db.InTx(h.ctx, func(ctx context.Context) error {
		yes, err := h.m.LockSheetAgent(ctx, owner)
		if yes {
			t.Error("hosted deployment qualified")
		}
		return err
	})
	must(t, err)
	entry.Deployment = wire.ClientDeploymentSelfHosted
	h.save(entry)
	seed()
	entry.Status = wire.ClientStatusSuspended
	h.save(entry)
	if h.count("SELECT count(*) FROM connections WHERE id=$1 AND revoked_at IS NOT NULL", id) != 1 ||
		h.count("SELECT count(*) FROM sheet_sync WHERE user_id=$1", owner) != 0 {
		t.Fatal("suspension did not disconnect and erase settings together")
	}
}

func TestSheetAgentTemporaryRuntimeSwitchDoesNotEraseMembership(t *testing.T) {
	h := newHarness(t)
	owner := h.user()
	h.connect(owner, wire.ClientTypeAgent)
	deps := h.m.deps
	deps.Config.AgentEnabled = false
	deps.Counters = nil
	off := New(deps)
	must(t, h.db.InTx(h.ctx, func(ctx context.Context) error {
		connected, err := off.LockSheetAgent(ctx, owner)
		if !connected {
			t.Error("temporary availability switch changed account membership")
		}
		return err
	}))
}
