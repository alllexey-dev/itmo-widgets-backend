package connections

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
	"github.com/alllexey-dev/itmo-widgets-backend/migrations"
)

// An access token of a client outlives every way its session leaves the connection. It must never pass for the
// phone's, which may approve new connections.
func TestClientSessionStaysAClientsAfterItIsForgotten(t *testing.T) {
	for name, forget := range map[string]func(h *harness, phone, id uuid.UUID){
		"disconnected": func(h *harness, phone, id uuid.UUID) {
			must(h.t, h.m.service.revoke(h.ctx, phone, id))
			must(h.t, h.m.service.itmoEnded(h.ctx, phone, id))
			h.clock.Advance(time.Minute)
			h.purge()
		},
		"access taken back": func(h *harness, phone, id uuid.UUID) { must(h.t, h.m.service.itmoClosed(h.ctx, phone, id)) },
		"renewed": func(h *harness, phone, id uuid.UUID) {
			created, err := h.m.pairing.renew(h.ctx, id, wire.RenewChallengeRequest{KeyCommitment: pgCommitmentTx}, pgIP)
			must(h.t, err)
			_, err = h.m.pairing.open(h.ctx, phone, created.Code, nil)
			must(h.t, err)
			next := &wire.ItmoSession{Sid: pgSID2, ExpiresAt: instant(h.clock.Now().Add(90 * 24 * time.Hour))}
			_, err = h.approve(phone, created.ChallengeID, approval(pgBundleTx, nil, next))
			must(h.t, err)
		},
		"account deleted": func(h *harness, phone, _ uuid.UUID) {
			must(h.t, h.db.InTx(h.ctx, func(ctx context.Context) error { return h.m.AccountDeletion().DeleteAccount(ctx, phone) }))
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			phone := h.user()
			isu := h.isuOf(phone)
			_, id := h.connect(phone, wire.ClientTypeMcp)
			forget(h, phone, id)
			if h.holdsSession(pgSID) {
				t.Fatal("the session is still stored")
			}
			if !h.isClientSessionOf(pgSID, isu) {
				t.Fatal("the client's token passes for the phone's")
			}
			h.clock.Advance(90*24*time.Hour + sessionMarkGrace)
			if h.isClientSessionOf(pgSID, isu) {
				t.Fatal("the mark outlives the tokens")
			}
			h.purge()
			if n := h.count("SELECT count(*) FROM connection_client_sessions WHERE session_hash = $1", sessionHash(pgSID, isu)); n != 0 {
				t.Fatal("an expired mark is kept")
			}
		})
	}
}

// The session id of an approval is the phone's word. Naming a stranger's session must not lock the stranger out.
func TestClientSessionConcernsOnlyItsOwner(t *testing.T) {
	h := newHarness(t)
	phone, stranger := h.user(), h.user()
	h.connect(phone, wire.ClientTypeMcp)
	if !h.isClientSessionOf(pgSID, h.isuOf(phone)) || h.isClientSessionOf(pgSID, h.isuOf(stranger)) {
		t.Fatal("a session belongs to the person who approved the client")
	}
}

// The rows V49 finds get the marks a new approval leaves.
func TestMigrationMarksTheSessionsItFinds(t *testing.T) {
	h := newHarness(t)
	phone := h.user()
	_, id := h.connect(phone, wire.ClientTypeMcp)
	script, err := migrations.FS.ReadFile("V49__client_sessions.sql")
	must(t, err)
	_, backfill, ok := strings.Cut(string(script), "\nINSERT INTO ")
	if !ok {
		t.Fatal("V49 has no backfill")
	}
	want := h.count("SELECT count(*) FROM connection_client_sessions")
	_, err = h.db.Pool().Exec(h.ctx, "DELETE FROM connection_client_sessions")
	must(t, err)
	_, err = h.db.Pool().Exec(h.ctx, "INSERT INTO "+backfill)
	must(t, err)
	must(t, h.m.service.itmoClosed(h.ctx, phone, id))
	if got := h.count("SELECT count(*) FROM connection_client_sessions"); got != want || !h.isClientSessionOf(pgSID, h.isuOf(phone)) {
		t.Fatalf("%d marks, want %d", got, want)
	}
}

func TestFullItmoAccessIsNeverRequired(t *testing.T) {
	h := newHarness(t)
	yes := true
	grants := []wire.GrantRequest{{ID: "widgets:links:read"}, {ID: grantItmoSSO, Required: &yes}}
	_, err := h.m.pairing.create(h.ctx, h.clientRequest("itmo-mcp", &grants), pgIP)
	wantCode(t, err, apierr.InvalidRequestData)

	phone := h.user()
	_, id := h.connect(phone, wire.ClientTypeMcp)
	renewal := []wire.GrantRequest{{ID: grantItmoSSO, Required: &yes}}
	_, err = h.m.pairing.renew(h.ctx, id, wire.RenewChallengeRequest{KeyCommitment: pgCommitmentTx, Grants: &renewal}, pgIP)
	wantCode(t, err, apierr.InvalidRequestData)

	grants[1].Required = nil
	created := h.create(h.clientRequest("itmo-mcp", &grants))
	preview, err := h.openV2(phone, created.Code)
	must(t, err)
	for _, g := range *preview.Grants {
		if g.ID == grantItmoSSO && g.Required {
			t.Fatal("an optional grant is shown as required")
		}
	}
}

// Before the registry was read ahead of the transaction, this many first requests held every connection of the pool
// and waited for one more.
func TestPairingOnAColdRegistryDoesNotStarveThePool(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithTimeout(h.ctx, 20*time.Second)
	defer cancel()
	errs := make(chan error, 60)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range cap(errs) {
		wg.Go(func() {
			<-start
			_, err := h.m.pairing.create(ctx, h.request(wire.ClientTypeWeb, "Chrome"), fmt.Sprintf("198.51.100.%d", i))
			errs <- err
		})
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		must(t, err)
	}
}
