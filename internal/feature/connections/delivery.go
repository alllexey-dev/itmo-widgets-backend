package connections

import (
	"bytes"
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Private storage operations, not routes. The phone supplies an explicitly approved set of ITMO grants;
// an agent can register its own pairing, read and acknowledge, never propose a session or change grants.
const (
	deliveryClient  = "itmo-widgets-agent"
	registrationTTL = 2 * time.Minute
	deliveryTTL     = 7 * 24 * time.Hour
	pending         = "PENDING"
	acked           = "ACKED"
	cancelled       = "CANCELLED"
)

type deliveryOffer struct {
	ID, PairingID      uuid.UUID
	ExpectedApprovedAt time.Time
	ExpectedVersion    int64
	Session            wire.ItmoSession
	Grants             []string
	SealedBlob         []byte
}

// The initial receipt has version zero. Both id and version must match for any transition.
type deliveryReceipt struct {
	ID      uuid.UUID
	Version int64
	Phase   string
}

type deliverySlot struct {
	deliveryReceipt
	sid                *string
	sidExpiresAt       *time.Time
	pairingID          *uuid.UUID
	expectedApprovedAt *time.Time
	grants             []string
	expiresAt          *time.Time
	blob               []byte
}

type deliveryState struct {
	c      *connection
	now    time.Time
	policy deliveryPolicy
	slot   deliverySlot
}

// Conflict reasons for the eventual transport. No reason discloses a pairing, session or grant.
var (
	ErrDeliveryStale         error = apierr.BusinessRulef("The delivery no longer matches the current approval or version")
	ErrDeliveryRegistration  error = apierr.BusinessRulef("Register a new agent pairing first")
	ErrDeliveryBusy          error = apierr.BusinessRulef("Another session delivery or QR renewal is pending")
	ErrDeliveryCleanup       error = apierr.BusinessRulef("End the unused ITMO.ID session first")
	ErrDeliveryCloseRequired error = apierr.BusinessRulef("End the current ITMO.ID session first")
	ErrDeliverySessionInUse  error = apierr.BusinessRulef("The session is already in use")
	ErrDeliveryGrants        error = apierr.BusinessRulef("The agent cannot receive these ITMO grants")
	ErrDeliveryExactSession  error = apierr.UpdateRequiredf("Confirm the exact ITMO.ID session that was closed")
)

// A phone session is never a suitable replacement. Ask the installs owner only for existence,
// after serializing new reservations for the same sid. Keep unregistered legacy QR behavior.
// Every session of a client passes here before it is stored, so here it is marked as one (markSession).
func (s *service) reserveSession(ctx context.Context, owner uuid.UUID, sid string, expires, now time.Time, registering *uuid.UUID, legacy bool) error {
	if err := s.store.reserveSession(ctx, sid, now, registering, legacy); err != nil {
		return err
	}
	if err := s.store.markSession(ctx, owner, sid, expires); err != nil || legacy {
		return err
	}
	used, err := s.installs.HasInstallSession(ctx, sid)
	if err != nil {
		return err
	}
	if used {
		return ErrDeliverySessionInUse
	}
	return nil
}

// A pairing lists grants in the registry's order. Delivery stores the same set in canonical order.
func orderedGrants(grants []string) []string {
	if len(grants) == 2 && grants[0] == grantItmoSSO && grants[1] == grantItmoRefresh {
		return []string{grantItmoRefresh, grantItmoSSO}
	}
	return grants
}

// Only these two grants can be handed over, and only while in the live registry. Once granted,
// an ITMO permission cannot disappear via a replacement: the phone must first end that session.
func (p deliveryPolicy) allows(grants, held []string) bool {
	return p.active && (slices.Equal(grants, []string{grantItmoRefresh}) ||
		slices.Equal(grants, []string{grantItmoRefresh, grantItmoSSO})) &&
		containsAll(p.allowed, grants) && containsAll(grants, p.required) && containsAll(grants, held)
}

// Lock order: owner, registry (only for live operations), connection, slot. Owner cleanup and
// cancellation remain possible even for a suspended, disabled, disconnected or re-paired client.
func (m *Module) deliveryTx(ctx context.Context, owner, id uuid.UUID, live bool, fn func(context.Context, deliveryState) error) error {
	return m.deps.DB.InTx(ctx, func(ctx context.Context) error {
		found, err := m.deps.Locker.LockByID(ctx, owner)
		if err != nil {
			return err
		}
		if !found {
			return connectionNotFound()
		}
		var p deliveryPolicy
		if live {
			if p, err = m.store.deliveryPolicy(ctx); err != nil {
				return err
			}
		}
		c, err := m.service.owned(ctx, owner, id)
		if err != nil {
			return err
		}
		if c.Client != wire.ClientTypeAgent || c.ClientID == nil || *c.ClientID != deliveryClient ||
			(live && (!p.active || !m.deps.Config.AgentEnabled || c.TokenHash == nil || c.RevokedAt != nil)) {
			return connectionNotFound()
		}
		slot, err := m.store.deliveryForUpdate(ctx, id)
		if err != nil {
			return err
		}
		now := m.deps.Clock.Now().UTC().Truncate(time.Microsecond)
		if slot.Phase == pending && (!slot.expiresAt.After(now) ||
			c.DeliveryPairingID == nil || *c.DeliveryPairingID != *slot.pairingID ||
			!c.ApprovedAt.Equal(*slot.expectedApprovedAt) || c.RevokedAt != nil ||
			(live && !p.allows(slot.grants, c.ItmoGrants))) {
			if err := m.store.cancelDelivery(ctx, id); err != nil {
				return err
			}
			slot.Phase, slot.blob = cancelled, nil
		}
		if slot.sid != nil && !slot.sidExpiresAt.After(now) {
			if err := m.store.forgetDeliverySession(ctx, id); err != nil {
				return err
			}
			slot.sid, slot.sidExpiresAt = nil, nil
		}
		return fn(ctx, deliveryState{c, now, p, slot})
	})
}

func (m *Module) agentDeliveryTx(ctx context.Context, actor *auth.Connection, fn func(context.Context, deliveryState) error) error {
	if actor == nil || actor.Client != string(wire.ClientTypeAgent) {
		return connectionNotFound()
	}
	return m.deliveryTx(ctx, actor.UserID, actor.ConnectionID, true, fn)
}

// registerDelivery is the agent's explicit confirmation that it kept this pairing. Old v2 clients
// never send it. The challenge itself (including its commitment) still expires on the normal schedule.
func (m *Module) registerDelivery(ctx context.Context, actor *auth.Connection, pairingID uuid.UUID) error {
	return m.agentDeliveryTx(ctx, actor, func(ctx context.Context, s deliveryState) error {
		c := s.c
		if c.DeliveryPairingID != nil && *c.DeliveryPairingID == pairingID {
			return nil
		}
		if c.DeliveryPairingID != nil || c.ItmoSid == nil || c.ItmoExpiresAt == nil || !c.ItmoExpiresAt.After(s.now) ||
			!actor.ApprovedAt.Equal(c.ApprovedAt) || !s.policy.allows(orderedGrants(c.ItmoGrants), nil) {
			return ErrDeliveryRegistration
		}
		open, err := m.store.registrationOpen(ctx, c, pairingID, s.now)
		if err != nil {
			return err
		}
		if !open {
			return ErrDeliveryRegistration
		}
		if err := m.service.reserveSession(ctx, c.UserID, *c.ItmoSid, *c.ItmoExpiresAt, s.now, &c.ID, false); err != nil {
			return err
		}
		c.DeliveryPairingID = &pairingID
		return m.store.saveConnection(ctx, c)
	})
}

// Retried publishes must describe exactly the same pending offer. Once the ciphertext has been erased,
// a phone can inspect the receipt but cannot submit the same offer again.
func (d deliverySlot) matches(o deliveryOffer) bool {
	return d.Phase == pending && d.ID == o.ID && d.Version-1 == o.ExpectedVersion &&
		*d.pairingID == o.PairingID && d.expectedApprovedAt.Equal(o.ExpectedApprovedAt) &&
		*d.sid == o.Session.Sid && d.sidExpiresAt.Equal(o.Session.ExpiresAt.Time) &&
		slices.Equal(d.grants, o.Grants) && bytes.Equal(d.blob, o.SealedBlob)
}

func (m *Module) publishDelivery(ctx context.Context, owner, id uuid.UUID, o deliveryOffer) (deliveryReceipt, error) {
	var receipt deliveryReceipt
	err := m.deliveryTx(ctx, owner, id, true, func(ctx context.Context, s deliveryState) error {
		c, d := s.c, s.slot
		if o.ID == uuid.Nil || o.PairingID == uuid.Nil || len(o.SealedBlob) < minBundle || len(o.SealedBlob) > maxBundle ||
			o.ExpectedVersion < 0 || o.Session.ExpiresAt.Nanosecond()%1000 != 0 {
			return apierr.InvalidRequestDataf("Invalid delivery")
		}
		if err := requireSession(o.Session, s.now); err != nil {
			return err
		}
		o.Grants = orderedGrants(o.Grants)
		if d.matches(o) {
			receipt = d.deliveryReceipt
			return nil
		}
		switch {
		case c.DeliveryPairingID == nil:
			return ErrDeliveryRegistration
		case d.ID == o.ID || d.Version != o.ExpectedVersion || !c.ApprovedAt.Equal(o.ExpectedApprovedAt) ||
			*c.DeliveryPairingID != o.PairingID:
			return ErrDeliveryStale
		case d.Phase == pending:
			return ErrDeliveryBusy
		case d.sid != nil:
			return ErrDeliveryCleanup
		case !s.policy.allows(o.Grants, nil):
			return ErrDeliveryGrants
		case !containsAll(o.Grants, c.ItmoGrants):
			return ErrDeliveryCloseRequired
		case c.ItmoSid != nil && *c.ItmoSid == o.Session.Sid:
			return ErrDeliverySessionInUse
		}
		busy, err := m.store.hasRenewal(ctx, id, s.now)
		if err != nil {
			return err
		}
		if busy {
			return ErrDeliveryBusy
		}
		if err := m.service.reserveSession(ctx, s.c.UserID, o.Session.Sid, o.Session.ExpiresAt.Time, s.now, nil, false); err != nil {
			return err
		}
		until := s.now.Add(deliveryTTL)
		if o.Session.ExpiresAt.Before(until) {
			until = o.Session.ExpiresAt.Time
		}
		if err := m.store.putDelivery(ctx, id, o, s.now, until); err != nil {
			return err
		}
		receipt = deliveryReceipt{o.ID, d.Version + 1, pending}
		return nil
	})
	if err != nil {
		return deliveryReceipt{}, err
	}
	return receipt, nil
}

// getDelivery never consumes the blob or exposes a session awaiting cleanup. A disconnected phone
// cannot make the delivery live; the matching agent has to accept what it verified first.
func (m *Module) getDelivery(ctx context.Context, actor *auth.Connection) (deliveryReceipt, *deliveryOffer, error) {
	var receipt deliveryReceipt
	var offer *deliveryOffer
	err := m.agentDeliveryTx(ctx, actor, func(_ context.Context, s deliveryState) error {
		if s.c.DeliveryPairingID == nil {
			return ErrDeliveryRegistration
		}
		if !actor.ApprovedAt.Equal(s.c.ApprovedAt) {
			return ErrDeliveryStale
		}
		d := s.slot
		receipt = d.deliveryReceipt
		if d.Phase == pending {
			offer = &deliveryOffer{
				ID: d.ID, PairingID: *d.pairingID, ExpectedVersion: d.Version - 1, ExpectedApprovedAt: *d.expectedApprovedAt,
				Session: wire.ItmoSession{Sid: *d.sid, ExpiresAt: jsonx.NewInstant(*d.sidExpiresAt)},
				Grants:  d.grants, SealedBlob: d.blob,
			}
		}
		return nil
	})
	if err != nil {
		return deliveryReceipt{}, nil, err
	}
	return receipt, offer, nil
}

func nextApproval(previous, now time.Time) time.Time {
	if !now.Truncate(time.Microsecond).After(previous) {
		return previous.Add(time.Microsecond)
	}
	return now
}

func (m *Module) ackDelivery(ctx context.Context, actor *auth.Connection, id uuid.UUID, version int64) error {
	var accepted bool
	err := m.agentDeliveryTx(ctx, actor, func(ctx context.Context, s deliveryState) error {
		d, c := s.slot, s.c
		if c.DeliveryPairingID == nil || d.ID != id || d.Version != version {
			return ErrDeliveryStale
		}
		switch d.Phase {
		case acked:
			accepted = true
			return nil
		case pending:
			if !actor.ApprovedAt.Equal(c.ApprovedAt) {
				return ErrDeliveryStale
			}
			var oldSid *string
			var oldExpiry *time.Time
			if c.ItmoSid != nil && c.ItmoExpiresAt != nil && c.ItmoExpiresAt.After(s.now) {
				oldSid, oldExpiry = c.ItmoSid, c.ItmoExpiresAt
			}
			if err := m.store.ackDelivery(ctx, c.ID, oldSid, oldExpiry); err != nil {
				return err
			}
			c.ItmoSid, c.ItmoExpiresAt, c.ItmoEndedAt = d.sid, d.sidExpiresAt, nil
			c.ItmoGrants, c.ItmoStatus = d.grants, wire.ItmoStatusOk
			c.ApprovedAt = nextApproval(c.ApprovedAt, s.now)
			accepted = true
			return m.store.saveConnection(ctx, c)
		}
		return nil // commit expiration before refusing a late acknowledgement
	})
	if err == nil && !accepted {
		return ErrDeliveryStale
	}
	return err
}

// ownerDelivery is also the phone's recovery path after revocation or a lost response. It returns
// only the unused session, never the staged one or the sealed data.
func (m *Module) ownerDelivery(ctx context.Context, owner, id uuid.UUID) (deliveryReceipt, *uuid.UUID, *wire.ItmoSession, error) {
	var receipt deliveryReceipt
	var pairing *uuid.UUID
	var cleanup *wire.ItmoSession
	err := m.deliveryTx(ctx, owner, id, false, func(_ context.Context, s deliveryState) error {
		receipt, pairing = s.slot.deliveryReceipt, s.c.DeliveryPairingID
		if s.slot.Phase != pending && s.slot.sid != nil {
			cleanup = &wire.ItmoSession{Sid: *s.slot.sid, ExpiresAt: jsonx.NewInstant(*s.slot.sidExpiresAt)}
		}
		return nil
	})
	if err != nil {
		return deliveryReceipt{}, nil, nil, err
	}
	return receipt, pairing, cleanup, nil
}

func (m *Module) cancelDelivery(ctx context.Context, owner, conn, id uuid.UUID, version int64) error {
	return m.deliveryTx(ctx, owner, conn, false, func(ctx context.Context, s deliveryState) error {
		return m.cancelOffer(ctx, s, id, version)
	})
}

// An agent rejecting an unusable offer can retire only its own pending generation.
func (m *Module) rejectDelivery(ctx context.Context, actor *auth.Connection, id uuid.UUID, version int64) error {
	return m.agentDeliveryTx(ctx, actor, func(ctx context.Context, s deliveryState) error {
		if s.c.DeliveryPairingID == nil || !actor.ApprovedAt.Equal(s.c.ApprovedAt) {
			return ErrDeliveryStale
		}
		return m.cancelOffer(ctx, s, id, version)
	})
}

func (m *Module) cancelOffer(ctx context.Context, s deliveryState, id uuid.UUID, version int64) error {
	if s.c.DeliveryPairingID == nil {
		return ErrDeliveryRegistration
	}
	if id == uuid.Nil || s.slot.ID != id || s.slot.Version != version || s.slot.Phase == acked {
		return ErrDeliveryStale
	}
	return m.store.cancelDelivery(ctx, s.c.ID)
}

// closeDeliverySession records an actual phone-side logout. An ACK may have moved that exact session
// to cleanup in the meantime. It can never make the report clear a different active or pending sid.
func (m *Module) closeDeliverySession(ctx context.Context, owner, conn uuid.UUID, sid string) error {
	return m.deliveryTx(ctx, owner, conn, false, func(ctx context.Context, s deliveryState) error {
		if s.c.DeliveryPairingID == nil {
			return ErrDeliveryRegistration
		}
		if s.slot.Phase != pending && s.slot.sid != nil && *s.slot.sid == sid {
			return m.store.forgetDeliverySession(ctx, conn)
		}
		if s.c.RevokedAt != nil || s.c.ItmoSid == nil || *s.c.ItmoSid != sid {
			return ErrDeliveryStale
		}
		return m.service.closeSession(ctx, s.c)
	})
}
