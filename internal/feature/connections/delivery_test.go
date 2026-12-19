package connections

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// These are the real pairing, registry, token resolver, cleanup jobs and account locks on PostgreSQL.
// No client key, ITMO login or upstream service is needed to exercise the delivery state machine.
type relayFixture struct {
	*harness
	phone, conn, pairing uuid.UUID
	token                string
	agent                *auth.Connection
}

func (h *harness) pairedAgent(sid string) relayFixture {
	h.t.Helper()
	phone := h.user()
	granted := []string{"widgets:sport", grantItmoRefresh}
	qr := h.create(h.clientRequest(deliveryClient, grantReqs(granted...)))
	_, err := h.openV2(phone, qr.Code)
	must(h.t, err)
	req := approval(pgBundleTx, nil, h.itmoSession())
	req.Itmo.Sid, req.Granted = sid, &granted
	id, err := h.approve(phone, qr.ChallengeID, req)
	must(h.t, err)
	token := *h.claimed(qr).token
	return relayFixture{h, phone, id, qr.ChallengeID, token, h.resolve(token)}
}

func (h *harness) registeredAgent(sid string) relayFixture {
	h.t.Helper()
	f := h.pairedAgent(sid)
	must(h.t, h.m.registerDelivery(h.ctx, f.agent, f.pairing))
	return f
}

func (f relayFixture) offer(sid string, version int64) deliveryOffer {
	return deliveryOffer{
		ID: uuid.New(), PairingID: f.pairing, ExpectedVersion: version,
		ExpectedApprovedAt: f.agent.ApprovedAt,
		Session:            wire.ItmoSession{Sid: sid, ExpiresAt: instant(f.clock.Now().Add(60 * 24 * time.Hour))},
		Grants:             []string{grantItmoRefresh}, SealedBlob: bytes.Repeat([]byte("opaque"), 12),
	}
}

func (f relayFixture) publish(o deliveryOffer) error {
	_, err := f.m.publishDelivery(f.ctx, f.phone, f.conn, o)
	return err
}

func (f relayFixture) check(o deliveryOffer, phase, active, cleanup string) {
	f.t.Helper()
	want := deliveryReceipt{o.ID, o.ExpectedVersion + 1, phase}
	r, _, extra, err := f.m.ownerDelivery(f.ctx, f.phone, f.conn)
	must(f.t, err)
	if r != want || (cleanup == "") != (extra == nil) || extra != nil && extra.Sid != cleanup {
		f.t.Fatal("wrong owner receipt or unused session")
	}
	c, err := f.m.store.connection(f.ctx, f.conn)
	must(f.t, err)
	if (active == "") != (c.ItmoSid == nil) || c.ItmoSid != nil && *c.ItmoSid != active {
		f.t.Fatal("wrong active session")
	}
	if phase != pending && f.count(`SELECT count(*) FROM connection_session_deliveries WHERE connection_id = $1
		AND sealed_blob IS NULL AND expires_at IS NULL AND expected_approved_at IS NULL AND pairing_id IS NULL
		AND itmo_grants IS NULL AND published_at IS NULL`, f.conn) != 1 {
		f.t.Fatal("terminal receipt retained an offer")
	}
}

func wantDeliveryError(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("want %v, got %v", want, got)
	}
}

func TestRelayNeedsExplicitClaimRegistration(t *testing.T) {
	h := newHarness(t)
	f := h.pairedAgent(pgSID)
	receipt, pairing, cleanup, err := h.m.ownerDelivery(h.ctx, f.phone, f.conn)
	must(t, err)
	if receipt != (deliveryReceipt{}) || pairing != nil || cleanup != nil {
		t.Fatal("v2 claim alone opted in")
	}
	wantDeliveryError(t, f.publish(f.offer(pgSID2, 0)), ErrDeliveryRegistration)
	wantDeliveryError(t, h.m.registerDelivery(h.ctx, f.agent, uuid.New()), ErrDeliveryRegistration)
	h.clock.Advance(registrationTTL)
	wantDeliveryError(t, h.m.registerDelivery(h.ctx, f.agent, f.pairing), ErrDeliveryRegistration)
	must(t, h.m.service.itmoClosed(h.ctx, f.phone, f.conn)) // unchanged legacy behavior

	phone := h.user()
	qr := h.open(phone, h.request(wire.ClientTypeAgent, "legacy"))
	_, err = h.approve(phone, qr.ChallengeID, approval(pgBundleTx, nil, h.itmoSession()))
	must(t, err)
	actor := h.resolve(*h.claimed(qr).token)
	wantDeliveryError(t, h.m.registerDelivery(h.ctx, actor, qr.ChallengeID), ErrDeliveryRegistration)
}

func TestRelayOnlyMatchingAgentAndOwner(t *testing.T) {
	h := newHarness(t)
	f := h.registeredAgent(pgSID)
	g := h.registeredAgent("other-sid")
	o := f.offer(pgSID2, 0)
	must(t, f.publish(o))
	for _, kind := range []wire.ClientType{wire.ClientTypeWeb, wire.ClientTypeMcp, wire.ClientTypeApp} {
		wrong := *f.agent
		wrong.Client = string(kind)
		_, offer, err := h.m.getDelivery(h.ctx, &wrong)
		wantCode(t, err, apierr.NotFound)
		if offer != nil {
			t.Fatal("foreign client got the offer")
		}
		wantCode(t, h.m.ackDelivery(h.ctx, &wrong, o.ID, 1), apierr.NotFound)
	}
	_, offer, err := h.m.getDelivery(h.ctx, g.agent)
	must(t, err)
	if offer != nil {
		t.Fatal("another agent got the offer")
	}
	wantDeliveryError(t, h.m.ackDelivery(h.ctx, g.agent, o.ID, 1), ErrDeliveryStale)
	_, _, _, err = h.m.ownerDelivery(h.ctx, g.phone, f.conn)
	wantCode(t, err, apierr.NotFound)
	_, err = h.m.publishDelivery(h.ctx, g.phone, f.conn, o)
	wantCode(t, err, apierr.NotFound)
	wantCode(t, h.m.closeDeliverySession(h.ctx, g.phone, f.conn, pgSID), apierr.NotFound)
	wantCode(t, h.m.cancelDelivery(h.ctx, g.phone, f.conn, o.ID, 1), apierr.NotFound)
	f.check(o, pending, pgSID, "")
}

func TestRelayAckSwitchesOnceAndPreservesPreviousSession(t *testing.T) {
	h := newHarness(t)
	f := h.registeredAgent(pgSID)
	must(t, h.m.registerDelivery(h.ctx, f.agent, f.pairing))
	o := f.offer(pgSID2, 0)
	must(t, f.publish(o))
	h.clock.Advance(time.Hour)
	must(t, f.publish(o))
	changed := o
	changed.SealedBlob = bytes.Repeat([]byte("changed"), 10)
	wantDeliveryError(t, f.publish(changed), ErrDeliveryStale)
	wantDeliveryError(t, f.publish(f.offer("third", 1)), ErrDeliveryBusy)
	wantDeliveryError(t, h.m.closeDeliverySession(h.ctx, f.phone, f.conn, pgSID2), ErrDeliveryStale)
	for range 2 {
		r, got, err := h.m.getDelivery(h.ctx, f.agent)
		must(t, err)
		if r != (deliveryReceipt{o.ID, 1, pending}) || got == nil || got.Session.Sid != pgSID2 ||
			!bytes.Equal(got.SealedBlob, o.SealedBlob) || !slices.Equal(got.Grants, o.Grants) {
			t.Fatal("missing or changed pending offer")
		}
	}
	f.check(o, pending, pgSID, "")
	if !h.isClientSession(pgSID2) || !h.isClientSession(pgSID) || !h.resolve(f.token).ApprovedAt.Equal(f.agent.ApprovedAt) {
		t.Fatal("publishing weakened the client session filter or moved the approval")
	}
	wantDeliveryError(t, h.m.ackDelivery(h.ctx, f.agent, o.ID, 2), ErrDeliveryStale)
	must(t, h.m.ackDelivery(h.ctx, f.agent, o.ID, 1))
	h.clock.Advance(time.Hour)
	must(t, h.m.ackDelivery(h.ctx, f.agent, o.ID, 1))
	f.agent = h.resolve(f.token)
	if !f.agent.ApprovedAt.Equal(pgNow.Add(time.Hour)) || !h.isClientSession(pgSID) || !h.isClientSession(pgSID2) {
		t.Fatal("acknowledging twice moved the approval or lost a session")
	}
	wantDeliveryError(t, h.m.cancelDelivery(h.ctx, f.phone, f.conn, o.ID, 1), ErrDeliveryStale)
	wantDeliveryError(t, f.publish(f.offer("third", 1)), ErrDeliveryCleanup)
	wantDeliveryError(t, h.m.service.itmoClosed(h.ctx, f.phone, f.conn), ErrDeliveryExactSession)
	wantDeliveryError(t, h.m.closeDeliverySession(h.ctx, f.phone, f.conn, "wrong-sid"), ErrDeliveryStale)
	f.check(o, acked, pgSID2, pgSID)
	must(t, h.m.closeDeliverySession(h.ctx, f.phone, f.conn, pgSID))
	f.check(o, acked, pgSID2, "")
	must(t, h.m.ackDelivery(h.ctx, f.agent, o.ID, 1))
	if h.isClientSession(pgSID) || !h.isClientSession(pgSID2) {
		t.Fatal("cleanup ended the wrong session")
	}
	must(t, f.publish(f.offer("third", 1)))
	wantDeliveryError(t, h.m.ackDelivery(h.ctx, f.agent, o.ID, 1), ErrDeliveryStale)
	for _, value := range []string{pgSID, pgSID2, "opaque", f.token} {
		if strings.Contains(h.logs.String(), value) {
			t.Fatal("logged delivery data")
		}
	}
}

func TestRelayStalePublishCannotRecreateCancelledSlot(t *testing.T) {
	h := newHarness(t)
	f := h.registeredAgent(pgSID)
	first := f.offer(pgSID2, 0)
	second := f.offer("third", 1)
	for _, o := range []deliveryOffer{first, second} {
		must(t, f.publish(o))
		for range 2 {
			must(t, h.m.cancelDelivery(h.ctx, f.phone, f.conn, o.ID, o.ExpectedVersion+1))
		}
		wantDeliveryError(t, h.m.ackDelivery(h.ctx, f.agent, o.ID, o.ExpectedVersion+1), ErrDeliveryStale)
		f.check(o, cancelled, pgSID, o.Session.Sid)
		if !h.isClientSession(o.Session.Sid) {
			t.Fatal("cancelled session is usable as a phone bearer")
		}
		must(t, h.m.closeDeliverySession(h.ctx, f.phone, f.conn, o.Session.Sid))
		f.check(o, cancelled, pgSID, "")
	}
	wantDeliveryError(t, f.publish(first), ErrDeliveryStale)
	wantDeliveryError(t, f.publish(second), ErrDeliveryStale)
	if !h.resolve(f.token).ApprovedAt.Equal(f.agent.ApprovedAt) {
		t.Fatal("rejection moved the approval")
	}
	must(t, f.publish(f.offer("fourth", 2)))
}

func TestRelayExpiryAtDeadlineAndJob(t *testing.T) {
	h := newHarness(t)
	f := h.registeredAgent(pgSID)
	o := f.offer(pgSID2, 0)
	must(t, f.publish(o))
	h.clock.Advance(deliveryTTL - time.Microsecond)
	must(t, f.publish(o))
	h.clock.Advance(time.Microsecond)
	wantDeliveryError(t, h.m.ackDelivery(h.ctx, f.agent, o.ID, 1), ErrDeliveryStale)
	if h.count("SELECT count(*) FROM connection_session_deliveries WHERE sealed_blob IS NOT NULL") != 0 {
		t.Fatal("late ACK failed to erase the blob")
	}
	f.check(o, cancelled, pgSID, pgSID2)
	must(t, h.m.closeDeliverySession(h.ctx, f.phone, f.conn, pgSID2))
	next := f.offer("short-lived", 1)
	next.Session.ExpiresAt = instant(h.clock.Now().Add(time.Hour))
	must(t, f.publish(next))
	h.clock.Advance(time.Hour)
	h.expireChallenges()
	f.check(next, cancelled, pgSID, "")
	if h.isClientSession(next.Session.Sid) {
		t.Fatal("a timed out session remains reserved")
	}
}

func TestRelayRequiresRegistryAndExactClosureBeforeNarrowing(t *testing.T) {
	h := newHarness(t)
	f := h.registeredAgent(pgSID)
	sso := f.offer(pgSID2, 0)
	sso.Grants = append(sso.Grants, grantItmoSSO)
	wantDeliveryError(t, f.publish(sso), ErrDeliveryGrants)
	entry := h.entry(deliveryClient)
	entry.Grants = append(entry.Grants, ports.ClientGrant{ID: grantItmoSSO})
	h.save(entry)
	must(t, f.publish(sso))
	must(t, h.m.ackDelivery(h.ctx, f.agent, sso.ID, 1))
	f.agent = h.resolve(f.token)
	must(t, h.m.closeDeliverySession(h.ctx, f.phone, f.conn, pgSID))
	narrow := f.offer("refresh-only", 1)
	wantDeliveryError(t, f.publish(narrow), ErrDeliveryCloseRequired)
	c, err := h.m.store.connection(h.ctx, f.conn)
	must(t, err)
	if !slices.Equal(c.ItmoGrants, sso.Grants) {
		t.Fatal("acknowledgement did not switch grants")
	}
	must(t, h.m.closeDeliverySession(h.ctx, f.phone, f.conn, pgSID2))
	must(t, f.publish(narrow))
	f.check(narrow, pending, "", "")
	entry.Grants = slices.DeleteFunc(entry.Grants, func(g ports.ClientGrant) bool { return g.ID == grantItmoRefresh })
	h.save(entry)
	f.check(narrow, cancelled, "", narrow.Session.Sid)
}

func TestRelayBoundsAndGenerations(t *testing.T) {
	h := newHarness(t)
	f := h.registeredAgent(pgSID)
	invalid := []func(*deliveryOffer){
		func(o *deliveryOffer) { o.ID = uuid.Nil },
		func(o *deliveryOffer) { o.PairingID = uuid.Nil },
		func(o *deliveryOffer) { o.ExpectedVersion = -1 },
		func(o *deliveryOffer) { o.Session.Sid = "" },
		func(o *deliveryOffer) { o.SealedBlob = make([]byte, minBundle-1) },
		func(o *deliveryOffer) { o.SealedBlob = make([]byte, maxBundle+1) },
		func(o *deliveryOffer) { o.Session.ExpiresAt = instant(pgNow) },
		func(o *deliveryOffer) { o.Session.ExpiresAt = instant(pgNow.Add(maxSession + time.Microsecond)) },
	}
	for _, change := range invalid {
		o := f.offer(pgSID2, 0)
		change(&o)
		wantCode(t, f.publish(o), apierr.InvalidRequestData)
	}
	for _, grants := range [][]string{nil, {grantItmoSSO}, {grantItmoRefresh, grantItmoRefresh},
		{grantItmoRefresh, "widgets:sport"}, {grantItmoRefresh, "itmo:refresh:another"}} {
		o := f.offer(pgSID2, 0)
		o.Grants = grants
		wantDeliveryError(t, f.publish(o), ErrDeliveryGrants)
	}
	h.installs.installs = append(h.installs.installs, ports.ClientInstall{ItmoSid: ptr("phone")})
	wantDeliveryError(t, f.publish(f.offer("phone", 0)), ErrDeliverySessionInUse)
	wantDeliveryError(t, f.publish(f.offer(pgSID, 0)), ErrDeliverySessionInUse)
	o := f.offer(pgSID2, 0)
	o.ExpectedApprovedAt = pgNow.Add(-time.Microsecond)
	wantDeliveryError(t, f.publish(o), ErrDeliveryStale)
	o = f.offer(pgSID2, 0)
	o.PairingID = uuid.New()
	wantDeliveryError(t, f.publish(o), ErrDeliveryStale)

	o = f.offer(pgSID2, 0)
	o.Session.ExpiresAt = instant(pgNow.Add(maxSession))
	o.SealedBlob = make([]byte, maxBundle)
	must(t, f.publish(o))
	must(t, h.m.ackDelivery(h.ctx, f.agent, o.ID, 1))
	if !h.resolve(f.token).ApprovedAt.After(pgNow) {
		t.Fatal("an ACK within one database clock tick reused the prior generation")
	}
}

func TestRelayQrRenewalResetsRegistrationButNotVersion(t *testing.T) {
	h := newHarness(t)
	f := h.registeredAgent(pgSID)
	o := f.offer(pgSID2, 0)
	must(t, f.publish(o))
	qr, err := h.m.pairing.renew(h.ctx, f.conn, wire.RenewChallengeRequest{KeyCommitment: pgCommitmentTx,
		Grants: grantReqs(grantItmoRefresh)}, pgIP)
	must(t, err)
	f.check(o, cancelled, pgSID, pgSID2)
	wantDeliveryError(t, h.m.ackDelivery(h.ctx, f.agent, o.ID, 1), ErrDeliveryStale)
	_, err = h.openV2(f.phone, qr.Code)
	must(t, err)
	req := approval(pgBundleTx, nil, h.itmoSession())
	req.Itmo.Sid = "qr-new"
	req.Granted = &[]string{grantItmoRefresh}
	_, err = h.approve(f.phone, qr.ChallengeID, req)
	wantDeliveryError(t, err, ErrDeliveryCloseRequired)
	must(t, h.m.closeDeliverySession(h.ctx, f.phone, f.conn, pgSID))
	_, err = h.approve(f.phone, qr.ChallengeID, req)
	wantDeliveryError(t, err, ErrDeliveryCleanup)
	must(t, h.m.closeDeliverySession(h.ctx, f.phone, f.conn, pgSID2))
	wantDeliveryError(t, f.publish(f.offer("third", 1)), ErrDeliveryBusy)
	_, err = h.approve(f.phone, qr.ChallengeID, req)
	must(t, err)
	wantDeliveryError(t, f.publish(f.offer("third", 1)), ErrDeliveryRegistration)
	f.agent = h.resolve(f.token)
	wantDeliveryError(t, h.m.registerDelivery(h.ctx, f.agent, qr.ChallengeID), ErrDeliveryRegistration)
	h.claimed(qr)
	wantDeliveryError(t, h.m.registerDelivery(h.ctx, f.agent, f.pairing), ErrDeliveryRegistration)
	must(t, h.m.registerDelivery(h.ctx, f.agent, qr.ChallengeID))
	wantDeliveryError(t, f.publish(o), ErrDeliveryStale)
	f.pairing = qr.ChallengeID
	wantDeliveryError(t, f.publish(f.offer("third", 0)), ErrDeliveryStale)
	must(t, f.publish(f.offer("third", 1)))
}

func TestRelayRevokeAndSuspendRetainCleanup(t *testing.T) {
	for _, event := range []string{"revoke", "suspend", "close"} {
		t.Run(event, func(t *testing.T) {
			h := newHarness(t)
			f := h.registeredAgent(pgSID)
			o := f.offer(pgSID2, 0)
			must(t, f.publish(o))
			switch event {
			case "revoke":
				must(t, h.m.service.revoke(h.ctx, f.phone, f.conn))
			case "suspend":
				entry := h.entry(deliveryClient)
				entry.Status = wire.ClientStatusSuspended
				h.save(entry)
			case "close":
				must(t, h.m.closeDeliverySession(h.ctx, f.phone, f.conn, pgSID))
			}
			if h.count("SELECT count(*) FROM connection_session_deliveries WHERE sealed_blob IS NOT NULL") != 0 {
				t.Fatal("revocation retained ciphertext")
			}
			if event != "close" {
				wantCode(t, h.m.ackDelivery(h.ctx, f.agent, o.ID, 1), apierr.NotFound)
				f.check(o, cancelled, pgSID, pgSID2)
				must(t, h.m.service.itmoEnded(h.ctx, f.phone, f.conn))
			} else {
				wantDeliveryError(t, h.m.ackDelivery(h.ctx, f.agent, o.ID, 1), ErrDeliveryStale)
			}
			f.check(o, cancelled, "", pgSID2)
			if event != "close" && len(h.devicesOf(f.phone, nil).Connections) != 1 {
				t.Fatal("the phone can no longer discover a session awaiting cleanup")
			}
			must(t, h.m.closeDeliverySession(h.ctx, f.phone, f.conn, pgSID2))
			f.check(o, cancelled, "", "")
		})
	}
}

func TestRelayRejectsFreshlyChangedRegistryBeforeCachedReload(t *testing.T) {
	h := newHarness(t)
	f := h.registeredAgent(pgSID)
	o := f.offer(pgSID2, 0)
	must(t, f.publish(o))
	// Simulate a registry change on another node. Leave the local cache untouched.
	_, err := h.db.Pool().Exec(h.ctx, "DELETE FROM connection_client_grants WHERE client_id = $1 AND grant_id = $2",
		deliveryClient, grantItmoRefresh)
	must(t, err)
	wantDeliveryError(t, h.m.ackDelivery(h.ctx, f.agent, o.ID, 1), ErrDeliveryStale)
	f.check(o, cancelled, pgSID, pgSID2)
}

func TestRelaySessionReservationCoversOtherPairings(t *testing.T) {
	h := newHarness(t)
	f := h.registeredAgent(pgSID)
	g := h.registeredAgent("other-sid")
	wantDeliveryError(t, f.publish(f.offer("other-sid", 0)), ErrDeliverySessionInUse)
	o := f.offer(pgSID2, 0)
	must(t, f.publish(o))
	phone := h.user()
	qr := h.open(phone, h.request(wire.ClientTypeMcp, "legacy"))
	req := approval(pgBundleTx, nil, h.itmoSession())
	for _, sid := range []string{pgSID, pgSID2} {
		req.Itmo.Sid = sid
		_, err := h.approve(phone, qr.ChallengeID, req)
		wantDeliveryError(t, err, ErrDeliverySessionInUse)
	}
	must(t, h.m.cancelDelivery(h.ctx, f.phone, f.conn, o.ID, 1))
	wantDeliveryError(t, g.publish(g.offer(pgSID2, 0)), ErrDeliverySessionInUse)
	_, err := h.approve(phone, qr.ChallengeID, req)
	wantDeliveryError(t, err, ErrDeliverySessionInUse)
}

func TestRelayConcurrentPublishAndAck(t *testing.T) {
	h := newHarness(t)
	f := h.registeredAgent(pgSID)
	var offers [8]deliveryOffer
	var result [8]error
	var wg sync.WaitGroup
	for i := range offers {
		offers[i] = f.offer(uuid.NewString(), 0)
		wg.Go(func() { result[i] = f.publish(offers[i]) })
	}
	wg.Wait()
	var winner deliveryOffer
	for i, err := range result {
		if err == nil {
			if winner.ID != uuid.Nil {
				t.Fatal("two concurrent publishes succeeded")
			}
			winner = offers[i]
		} else {
			wantDeliveryError(t, err, ErrDeliveryStale)
		}
	}
	f.check(winner, pending, pgSID, "")
	for i := range result {
		wg.Go(func() { result[i] = h.m.ackDelivery(h.ctx, f.agent, winner.ID, 1) })
	}
	wg.Wait()
	for _, err := range result {
		must(t, err)
	}
	f.check(winner, acked, winner.Session.Sid, pgSID)
}

func TestRelayConcurrentOwnersCannotReserveSameSession(t *testing.T) {
	h := newHarness(t)
	f, g := h.registeredAgent(pgSID), h.registeredAgent("other-sid")
	var a, b error
	var wg sync.WaitGroup
	wg.Go(func() { a = f.publish(f.offer(pgSID2, 0)) })
	wg.Go(func() { b = g.publish(g.offer(pgSID2, 0)) })
	wg.Wait()
	if (a == nil) == (b == nil) {
		t.Fatalf("want exactly one reservation, got %v, %v", a, b)
	}
	wantDeliveryError(t, errors.Join(a, b), ErrDeliverySessionInUse)
}

func TestRelayConcurrentAckAndRevocation(t *testing.T) {
	h := newHarness(t)
	f := h.registeredAgent(pgSID)
	o := f.offer(pgSID2, 0)
	must(t, f.publish(o))
	var ack, revoked error
	var wg sync.WaitGroup
	wg.Go(func() { ack = h.m.ackDelivery(h.ctx, f.agent, o.ID, 1) })
	wg.Go(func() { revoked = h.m.service.revoke(h.ctx, f.phone, f.conn) })
	wg.Wait()
	must(t, revoked)
	if h.resolve(f.token) != nil {
		t.Fatal("revocation lost the race")
	}
	if ack == nil {
		f.check(o, acked, pgSID2, pgSID)
	} else {
		wantCode(t, ack, apierr.NotFound)
		f.check(o, cancelled, pgSID, pgSID2)
	}
}

func TestRelayAgentCanRejectOnlyItsOwnOffer(t *testing.T) {
	h := newHarness(t)
	f, g := h.registeredAgent(pgSID), h.registeredAgent("other-sid")
	o := f.offer(pgSID2, 0)
	must(t, f.publish(o))
	wantDeliveryError(t, h.m.rejectDelivery(h.ctx, g.agent, o.ID, 1), ErrDeliveryStale)
	wantDeliveryError(t, h.m.rejectDelivery(h.ctx, f.agent, o.ID, 2), ErrDeliveryStale)
	f.check(o, pending, pgSID, "")
	must(t, h.m.rejectDelivery(h.ctx, f.agent, o.ID, 1))
	f.check(o, cancelled, pgSID, pgSID2)
}

func TestRelayConcurrentAckAndExactClosure(t *testing.T) {
	h := newHarness(t)
	f := h.registeredAgent(pgSID)
	o := f.offer(pgSID2, 0)
	must(t, f.publish(o))
	var ack, closed error
	var wg sync.WaitGroup
	wg.Go(func() { ack = h.m.ackDelivery(h.ctx, f.agent, o.ID, 1) })
	wg.Go(func() { closed = h.m.closeDeliverySession(h.ctx, f.phone, f.conn, pgSID) })
	wg.Wait()
	must(t, closed)
	if h.isClientSession(pgSID) || !h.isClientSession(pgSID2) {
		t.Fatal("the wrong session was closed")
	}
	if ack == nil {
		f.check(o, acked, pgSID2, "")
	} else {
		wantDeliveryError(t, ack, ErrDeliveryStale)
		f.check(o, cancelled, "", pgSID2)
	}
}
