package connections

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestWatchOfferFromAnEarlierNodeStillNeedsAnAwarePhone(t *testing.T) {
	h := signalSetup(t)
	h.save(watchRegistry(h.harness))
	user := h.user()
	ch := h.create(h.clientRequest("itmo-widgets-agent", grantReqs("widgets:sport", "widgets:watch:marks")))
	// Older nodes kept every requested grant, but wrote only known scopes.
	h.exec("UPDATE connection_pair_challenges SET scopes='sport' WHERE id=$1", ch.ChallengeID)
	_, err := h.openV2(user, ch.Code)
	wantCode(t, err, apierr.UpdateRequired)
	_, err = h.m.pairing.open(watchContext(), user, ch.Code, ptr(2))
	must(t, err)
	req := watchApproval("widgets:sport", grantItmoRefresh, "widgets:watch:marks")
	_, err = h.approve(user, ch.ChallengeID, req)
	wantCode(t, err, apierr.UpdateRequired)
}

func TestWatchRequiredGrantsFromAnEarlierNodeMustBeRecreated(t *testing.T) {
	h := signalSetup(t)
	h.save(watchRegistry(h.harness))
	user := h.user()
	for _, grant := range []string{"widgets:watch:marks", grantItmoSSO} {
		ch := h.create(h.clientRequest("itmo-widgets-agent", grantReqs("widgets:sport", grant)))
		h.exec(`UPDATE connection_pair_challenges SET requested_grants=(
			SELECT jsonb_agg(CASE WHEN g->>'id'=$2 THEN g||'{"required":true}'::jsonb ELSE g END ORDER BY n)
			FROM jsonb_array_elements(requested_grants) WITH ORDINALITY AS grants(g,n)
		) WHERE id=$1`, ch.ChallengeID, grant)
		_, err := h.m.pairing.open(watchContext(), user, ch.Code, ptr(2))
		wantCode(t, err, apierr.UpdateRequired)
	}
}

func TestWatchAgentSSOWithdrawnBeforeApproval(t *testing.T) {
	h := signalSetup(t)
	user := h.user()
	_, id := h.connect(user, wire.ClientTypeAgent)
	base := h.entry("itmo-widgets-agent")
	h.save(watchRegistry(h.harness))
	req := h.clientRequest(base.ID, grantReqs("widgets:sport", grantItmoSSO))
	byID := h.create(req)
	req.ClientID, req.Client = nil, ptr(wire.ClientTypeAgent)
	byKind := h.create(req)
	renew, err := h.m.pairing.renew(h.ctx, id, wire.RenewChallengeRequest{KeyCommitment: pgCommitmentTx, Grants: grantReqs(grantItmoSSO)}, pgIP)
	must(t, err)
	for _, ch := range []wire.CreatedChallenge{byID, byKind, renew} {
		_, err = h.openV2(user, ch.Code)
		must(t, err)
	}
	h.save(base)
	for _, ch := range []wire.CreatedChallenge{byID, byKind, renew} {
		grants := []string{grantItmoRefresh, grantItmoSSO}
		if ch.ChallengeID != renew.ChallengeID {
			grants = append(grants, "widgets:sport")
		}
		approval := watchApproval(grants...)
		approval.Itmo.Sid = pgSID2
		_, err = h.approve(user, ch.ChallengeID, approval)
		wantCode(t, err, apierr.PermissionDenied)
	}
	if h.isClientSession(pgSID2) || !h.isClientSession(pgSID) {
		t.Fatal("a refused approval changed the session")
	}
}

func TestWatchRegistryLockedUntilApprovalOrScopeEditCommits(t *testing.T) {
	h := signalSetup(t)
	user := h.user()
	h.save(watchRegistry(h.harness))
	ch := h.create(h.clientRequest("itmo-widgets-agent", grantReqs("widgets:sport", "widgets:watch:marks")))
	ctx := watchContext()
	_, err := h.m.pairing.open(ctx, user, ch.Code, ptr(2))
	must(t, err)
	// NO KEY UPDATE distinguishes a SHARE lock from the weaker KEY SHARE
	// acquired by an inserted connection's foreign key alone.
	locked := func() error {
		_, err := h.db.Pool().Exec(h.ctx, `SELECT 1 FROM connection_clients WHERE id='itmo-widgets-agent' FOR NO KEY UPDATE NOWAIT`)
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "55P03" {
			return nil
		}
		return errors.New("registry was writable inside an authorisation decision")
	}
	must(t, h.db.InTx(ctx, func(ctx context.Context) error {
		_, err := h.m.pairing.approve(ctx, user, ch.ChallengeID, watchApproval("widgets:sport", grantItmoRefresh, "widgets:watch:marks"))
		if err != nil {
			return err
		}
		return locked()
	}))
	id := h.claimed(ch).connection.ID
	must(t, h.m.service.reportStatus(ctx, id, wire.ItmoStatusOk, nil))
	must(t, h.db.InTx(ctx, func(ctx context.Context) error {
		_, err := h.m.service.updateScopes(ctx, user, id, []wire.ConnectionScope{wire.ConnectionScopeSport, wire.ConnectionScopeWatchQR}, true)
		if err != nil {
			return err
		}
		return locked()
	}))
}
