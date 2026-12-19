package connections

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Delivery uses the registry row itself, not the minute-old cache. The writer takes FOR UPDATE before
// replacing grants. A SHARE lock keeps this read and the ensuing change in the same policy generation.
type deliveryPolicy struct {
	active            bool
	allowed, required []string
}

func (s *store) deliveryPolicy(ctx context.Context) (deliveryPolicy, error) {
	var p deliveryPolicy
	q := s.q(ctx)
	err := q.QueryRow(ctx, `SELECT kind = 'agent' AND deployment = 'self_hosted' AND auth = 'public'
		AND status = 'active' FROM connection_clients WHERE id = $1 FOR SHARE`, deliveryClient).Scan(&p.active)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil || !p.active {
		return p, err
	}
	err = q.QueryRow(ctx, `SELECT array_agg(grant_id), array_agg(grant_id) FILTER (WHERE required)
		FROM connection_client_grants WHERE client_id = $1 AND grant_id LIKE 'itmo:%'`, deliveryClient).
		Scan(&p.allowed, &p.required)
	return p, err
}

// reserveSession serializes a QR approval, opt-in and publication even for different owners. Existing
// legacy QR approvals keep their old semantics among themselves, but cannot take a reserved session.
// A pending or unretired sid must not become a phone session either (existsSession).
func (s *store) reserveSession(ctx context.Context, sid string, now time.Time, registering *uuid.UUID, legacy bool) error {
	q := s.q(ctx)
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('connections:session:' || $1, 0))`, sid); err != nil {
		return err
	}
	var used bool
	err := q.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM connections c WHERE itmo_sid = $1 AND itmo_expires_at > $2 AND id IS DISTINCT FROM $3
			AND (NOT $4 OR delivery_pairing_id IS NOT NULL)
		UNION ALL SELECT 1 FROM connection_session_deliveries WHERE sid = $1 AND sid_expires_at > $2
	)`, sid, now, registering, legacy).Scan(&used)
	if err != nil {
		return err
	}
	if used {
		return ErrDeliverySessionInUse
	}
	return nil
}

func (s *store) registrationOpen(ctx context.Context, c *connection, id uuid.UUID, now time.Time) (bool, error) {
	var open bool
	err := s.q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM connection_pair_challenges
		WHERE id = $1 AND connection_id = $2 AND opened_by = $3 AND approved_at = $4
		AND client = 'AGENT' AND client_id = $5 AND status = 'CLAIMED' AND protocol = 2
		AND delivery_claimed_at > $6 AND delivery_claimed_at <= $7)`,
		id, c.ID, c.UserID, c.ApprovedAt, deliveryClient, now.Add(-registrationTTL), now).Scan(&open)
	return open, err
}

func (s *store) hasRenewal(ctx context.Context, id uuid.UUID, now time.Time) (bool, error) {
	var busy bool
	err := s.q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM connection_pair_challenges
		WHERE connection_id = $1 AND kind = 'RENEW' AND ((status = 'PENDING' AND expires_at > $2)
		OR (status = 'APPROVED' AND expires_at > $3)))`, id, now, now.Add(-claimGrace)).Scan(&busy)
	return busy, err
}

func (s *store) deliveryForUpdate(ctx context.Context, id uuid.UUID) (deliverySlot, error) {
	var d deliverySlot
	err := s.q(ctx).QueryRow(ctx, `SELECT delivery_id, version, phase, sid, sid_expires_at, pairing_id,
		expected_approved_at, itmo_grants, expires_at, sealed_blob FROM connection_session_deliveries
		WHERE connection_id = $1 FOR UPDATE`, id).Scan(&d.ID, &d.Version, &d.Phase, &d.sid, &d.sidExpiresAt,
		&d.pairingID, &d.expectedApprovedAt, &d.grants, &d.expiresAt, &d.blob)
	if errors.Is(err, pgx.ErrNoRows) {
		return deliverySlot{}, nil
	}
	return d, err
}

// The enclosing transaction already locked the connection, including when there was no slot to lock.
func (s *store) putDelivery(ctx context.Context, id uuid.UUID, o deliveryOffer, now, until time.Time) error {
	_, err := s.q(ctx).Exec(ctx, `INSERT INTO connection_session_deliveries (connection_id, delivery_id,
		version, phase, sid, sid_expires_at, pairing_id, expected_approved_at, itmo_grants, published_at, expires_at, sealed_blob)
		VALUES ($1, $2, $3, 'PENDING', $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (connection_id) DO UPDATE SET delivery_id = EXCLUDED.delivery_id, version = EXCLUDED.version,
			phase = 'PENDING', sid = EXCLUDED.sid, sid_expires_at = EXCLUDED.sid_expires_at,
			pairing_id = EXCLUDED.pairing_id, expected_approved_at = EXCLUDED.expected_approved_at,
			itmo_grants = EXCLUDED.itmo_grants, published_at = EXCLUDED.published_at, expires_at = EXCLUDED.expires_at,
			sealed_blob = EXCLUDED.sealed_blob`, id, o.ID, o.ExpectedVersion+1, o.Session.Sid, o.Session.ExpiresAt.Time,
		o.PairingID, o.ExpectedApprovedAt, o.Grants, now, until, o.SealedBlob)
	return err
}

const endDelivery = `UPDATE connection_session_deliveries SET pairing_id = NULL, expected_approved_at = NULL,
	itmo_grants = NULL, published_at = NULL, expires_at = NULL, sealed_blob = NULL, phase = `

func (s *store) ackDelivery(ctx context.Context, id uuid.UUID, oldSid *string, oldExpiry *time.Time) error {
	_, err := s.q(ctx).Exec(ctx, endDelivery+`'ACKED', sid = $2, sid_expires_at = $3
		WHERE connection_id = $1 AND phase = 'PENDING'`, id, oldSid, oldExpiry)
	return err
}

func (s *store) cancelDelivery(ctx context.Context, id uuid.UUID) error {
	_, err := s.q(ctx).Exec(ctx, endDelivery+`'CANCELLED' WHERE connection_id = $1 AND phase = 'PENDING'`, id)
	return err
}

// Only the canonical agent can hold a slot. The registry writer holds its exclusive lock.
func (s *store) cancelDisallowedDeliveries(ctx context.Context) error {
	p, err := s.deliveryPolicy(ctx)
	if err != nil {
		return err
	}
	_, err = s.q(ctx).Exec(ctx, endDelivery+`'CANCELLED' WHERE phase = 'PENDING'
		AND (NOT $1 OR NOT (itmo_grants <@ $2::text[]) OR NOT (itmo_grants @> $3::text[]))`,
		p.active, nonNil(p.allowed), nonNil(p.required))
	return err
}

const clearDeliverySession = `UPDATE connection_session_deliveries SET sid = NULL, sid_expires_at = NULL WHERE phase <> 'PENDING'`

func (s *store) forgetDeliverySession(ctx context.Context, id uuid.UUID) error {
	_, err := s.q(ctx).Exec(ctx, clearDeliverySession+` AND connection_id = $1`, id)
	return err
}

func (s *store) expireDeliveries(ctx context.Context, now time.Time) error {
	if _, err := s.q(ctx).Exec(ctx, endDelivery+`'CANCELLED' WHERE phase = 'PENDING' AND expires_at <= $1`, now); err != nil {
		return err
	}
	_, err := s.q(ctx).Exec(ctx, clearDeliverySession+` AND sid_expires_at <= $1`, now)
	return err
}
