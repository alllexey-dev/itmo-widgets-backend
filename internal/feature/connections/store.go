package connections

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// store is the SQL of connections, connection_pair_challenges, connection_users, connection_events and the registry
// tables. Every method joins the transaction of ctx; status changes are conditional updates, so concurrent
// approvals and claims cannot race.
type store struct {
	db *db.DB
}

func (s *store) q(ctx context.Context) db.Querier { return s.db.Q(ctx) }

func one(tag interface{ RowsAffected() int64 }, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// Connections.

const connectionColumns = `id, user_id, client, name, version, platform, scopes, token_hash, created_at, approved_at,
	last_used_at, last_poll_at, revoked_at, itmo_sid, itmo_expires_at, itmo_status, itmo_ended_at, client_id, itmo_grants,
	identity, delivery_pairing_id`

func scanConnection(row pgx.Row) (*connection, error) {
	var c connection
	var client, status string
	if err := row.Scan(&c.ID, &c.UserID, &client, &c.Name, &c.Version, &c.Platform, &c.Scopes, &c.TokenHash, &c.CreatedAt,
		&c.ApprovedAt, &c.LastUsedAt, &c.LastPollAt, &c.RevokedAt, &c.ItmoSid, &c.ItmoExpiresAt, &status, &c.ItmoEndedAt,
		&c.ClientID, &c.ItmoGrants, &c.Identity, &c.DeliveryPairingID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	kind, ok := clientOfName(client)
	if !ok {
		return nil, errors.New("connections: unknown stored client " + client)
	}
	c.Client = kind
	c.ItmoStatus = itmoStatusOfName(status)
	if c.ItmoGrants == nil {
		c.ItmoGrants = []string{}
	}
	return &c, nil
}

func (s *store) connections(ctx context.Context, sql string, args ...any) ([]*connection, error) {
	rows, err := s.q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*connection
	for rows.Next() {
		c, err := scanConnection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *store) connection(ctx context.Context, id uuid.UUID) (*connection, error) {
	return scanConnection(s.q(ctx).QueryRow(ctx, `SELECT `+connectionColumns+` FROM connections WHERE id = $1`, id))
}

// connectionForUpdate is connection with its row locked: a read-modify-write of a connection holds the lock the
// JPA flush held at commit.
func (s *store) connectionForUpdate(ctx context.Context, id uuid.UUID) (*connection, error) {
	return scanConnection(s.q(ctx).QueryRow(ctx, `SELECT `+connectionColumns+` FROM connections WHERE id = $1 FOR UPDATE`, id))
}

func (s *store) activeByHash(ctx context.Context, hash string) (*connection, error) {
	return scanConnection(s.q(ctx).QueryRow(ctx,
		`SELECT `+connectionColumns+` FROM connections WHERE token_hash = $1 AND revoked_at IS NULL`, hash))
}

// listed are the claimed live connections and the revoked ones whose ITMO.ID session may still be open, newest first.
func (s *store) listed(ctx context.Context, userID uuid.UUID) ([]*connection, error) {
	return s.connections(ctx, `SELECT `+connectionColumns+` FROM connections
		WHERE user_id = $1 AND ((revoked_at IS NULL AND token_hash IS NOT NULL)
			OR (revoked_at IS NOT NULL AND (itmo_sid IS NOT NULL OR EXISTS (
				SELECT 1 FROM connection_session_deliveries WHERE connection_id = connections.id AND sid IS NOT NULL))))
		ORDER BY created_at DESC`, userID)
}

func (s *store) connectionsByIDs(ctx context.Context, ids []uuid.UUID) ([]*connection, error) {
	return s.connections(ctx, `SELECT `+connectionColumns+` FROM connections WHERE id = ANY($1)`, ids)
}

// agentsPolledSince are the live agents of the user that polled after since.
func (s *store) agentsPolledSince(ctx context.Context, userID uuid.UUID, since time.Time) ([]*connection, error) {
	return s.connections(ctx, `SELECT `+connectionColumns+` FROM connections
		WHERE user_id = $1 AND client = 'AGENT' AND revoked_at IS NULL AND last_poll_at > $2`, userID, since)
}

func (s *store) insertConnection(ctx context.Context, c *connection) error {
	_, err := s.q(ctx).Exec(ctx, `INSERT INTO connections (id, user_id, client, name, version, platform, scopes, token_hash,
		created_at, approved_at, last_used_at, last_poll_at, revoked_at, itmo_sid, itmo_expires_at, itmo_status, itmo_ended_at,
		client_id, itmo_grants, identity)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)`,
		c.ID, c.UserID, clientName(c.Client), c.Name, c.Version, c.Platform, c.Scopes, c.TokenHash, c.CreatedAt, c.ApprovedAt,
		c.LastUsedAt, c.LastPollAt, c.RevokedAt, c.ItmoSid, c.ItmoExpiresAt, itmoStatusName(c.ItmoStatus), c.ItmoEndedAt,
		c.ClientID, nonNil(c.ItmoGrants), c.Identity)
	return err
}

// saveConnection writes the fields a service changes on a loaded connection; the per-request ones (last_used_at,
// last_poll_at) change only through their own updates.
func (s *store) saveConnection(ctx context.Context, c *connection) error {
	c.reconcileBarsWatch()
	_, err := s.q(ctx).Exec(ctx, `UPDATE connections SET version = $2, scopes = $3, token_hash = $4, approved_at = $5,
		revoked_at = $6, itmo_sid = $7, itmo_expires_at = $8, itmo_status = $9, itmo_ended_at = $10, itmo_grants = $11,
		identity = $12, delivery_pairing_id = $13 WHERE id = $1`,
		c.ID, c.Version, c.Scopes, c.TokenHash, c.ApprovedAt, c.RevokedAt, c.ItmoSid, c.ItmoExpiresAt,
		itmoStatusName(c.ItmoStatus), c.ItmoEndedAt, nonNil(c.ItmoGrants), c.Identity, c.DeliveryPairingID)
	return err
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// countLiveOfClient counts the live connections of one registry entry; legacyKind also counts rows from before V39
// of its seeded kind.
func (s *store) countLiveOfClient(ctx context.Context, userID uuid.UUID, clientID string, legacyKind *string) (int64, error) {
	var n int64
	err := s.q(ctx).QueryRow(ctx, `SELECT COUNT(*) FROM connections
		WHERE user_id = $1 AND revoked_at IS NULL AND (client_id = $2 OR (client_id IS NULL AND client = $3))`,
		userID, clientID, legacyKind).Scan(&n)
	return n, err
}

// liveOfClientForUpdate are the user's live connections of a client, locked.
func (s *store) liveOfClientForUpdate(ctx context.Context, userID uuid.UUID, clientID string, legacyKind *string) ([]*connection, error) {
	return s.connections(ctx, `SELECT `+connectionColumns+` FROM connections
		WHERE user_id = $1 AND revoked_at IS NULL AND (client_id = $2 OR (client_id IS NULL AND client = $3))
		ORDER BY id FOR UPDATE`, userID, clientID, legacyKind)
}

// revokeLiveOfClient ends every live connection of a suspended client.
func (s *store) revokeLiveOfClient(ctx context.Context, clientID string, legacyKind *string, now time.Time) (int64, error) {
	return one(s.q(ctx).Exec(ctx, `UPDATE connections SET revoked_at = $3
		WHERE revoked_at IS NULL AND (client_id = $1 OR (client_id IS NULL AND client = $2))`, clientID, legacyKind, now))
}

// sessionMarkGrace outlives the last access token of a session: ITMO.ID issues them for half an hour.
const sessionMarkGrace = time.Hour

// sessionHash names a client's ITMO.ID session in connection_client_sessions; markSession and V49 build the same text.
func sessionHash(sid string, isu int) string { return sha256Hex(sid + ":" + strconv.Itoa(isu)) }

// markSession remembers that sid was minted for a client of owner, until its access tokens are over. Nothing takes
// the mark back: a disconnected client, an ended session and a deleted account all leave tokens behind.
func (s *store) markSession(ctx context.Context, owner uuid.UUID, sid string, expires time.Time) error {
	_, err := s.q(ctx).Exec(ctx, `INSERT INTO connection_client_sessions (session_hash, expires_at)
		SELECT encode(sha256(convert_to($2::text || ':' || isu, 'UTF8')), 'hex'), $3 FROM users WHERE id = $1
		ON CONFLICT (session_hash) DO UPDATE SET expires_at = GREATEST(connection_client_sessions.expires_at, EXCLUDED.expires_at)`,
		owner, sid, expires.Add(sessionMarkGrace))
	return err
}

func (s *store) deleteSessionMarksExpiredBefore(ctx context.Context, now time.Time) error {
	_, err := s.q(ctx).Exec(ctx, `DELETE FROM connection_client_sessions WHERE expires_at <= $1`, now)
	return err
}

// existsSession: a session minted for a client of the person with this ISU number. The rows of connections count too:
// a release before V49 left no mark.
func (s *store) existsSession(ctx context.Context, sid string, isu int, now time.Time) (bool, error) {
	var ok bool
	err := s.q(ctx).QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM connection_client_sessions WHERE session_hash = $4 AND expires_at > $3
		UNION ALL SELECT 1 FROM connections c JOIN users u ON u.id = c.user_id
			WHERE c.itmo_sid = $1 AND u.isu = $2 AND c.itmo_expires_at > $3
		UNION ALL SELECT 1 FROM connection_session_deliveries d JOIN connections c ON c.id = d.connection_id
			JOIN users u ON u.id = c.user_id WHERE d.sid = $1 AND u.isu = $2 AND d.sid_expires_at > $3)`,
		sid, isu, now, sessionHash(sid, isu)).Scan(&ok)
	return ok, err
}

func (s *store) lastUsed(ctx context.Context, userID uuid.UUID) (*time.Time, error) {
	var t *time.Time
	err := s.q(ctx).QueryRow(ctx, `SELECT MAX(last_used_at) FROM connections WHERE user_id = $1`, userID).Scan(&t)
	return t, err
}

func (s *store) lastUsedByUser(ctx context.Context) (map[uuid.UUID]time.Time, error) {
	rows, err := s.q(ctx).Query(ctx,
		`SELECT user_id, MAX(last_used_at) FROM connections WHERE last_used_at IS NOT NULL GROUP BY user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]time.Time{}
	for rows.Next() {
		var id uuid.UUID
		var t time.Time
		if err := rows.Scan(&id, &t); err != nil {
			return nil, err
		}
		out[id] = t
	}
	return out, rows.Err()
}

func (s *store) countCreatedSince(ctx context.Context, client wire.ClientType, since time.Time) (int64, error) {
	var n int64
	err := s.q(ctx).QueryRow(ctx, `SELECT COUNT(*) FROM connections WHERE client = $1 AND created_at >= $2`,
		clientName(client), since).Scan(&n)
	return n, err
}

// touch writes the last use at most once per step.
func (s *store) touch(ctx context.Context, id uuid.UUID, now, before time.Time) error {
	_, err := s.q(ctx).Exec(ctx,
		`UPDATE connections SET last_used_at = $2 WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < $3)`, id, now, before)
	return err
}

// revokeIdle ends a web connection found idle on use.
func (s *store) revoke(ctx context.Context, id uuid.UUID, now time.Time) error {
	_, err := s.q(ctx).Exec(ctx, `UPDATE connections SET revoked_at = $2 WHERE id = $1`, id, now)
	return err
}

// recordPoll is a heartbeat: written at most once per step, at once when the ITMO session state changes.
func (s *store) recordPoll(ctx context.Context, id uuid.UUID, now, before time.Time, status wire.ItmoStatus) error {
	_, err := s.q(ctx).Exec(ctx, `UPDATE connections SET last_poll_at = $2, itmo_status = $4,
		scopes=CASE WHEN $4='CLOSED' THEN array_to_string(array_remove(string_to_array(scopes, ','), 'watch:bars'), ',') ELSE scopes END
		WHERE id = $1 AND (last_poll_at IS NULL OR last_poll_at < $3 OR itmo_status <> $4)`, id, now, before, itmoStatusName(status))
	return err
}

// forgetEndedSessions: revoked rows drop their session id once it expired or the phone ended it.
func (s *store) forgetEndedSessions(ctx context.Context, now time.Time) (int64, error) {
	return one(s.q(ctx).Exec(ctx, `UPDATE connections SET itmo_sid = NULL
		WHERE itmo_sid IS NOT NULL AND revoked_at IS NOT NULL AND (itmo_expires_at <= $1 OR itmo_ended_at IS NOT NULL)`, now))
}

// revokeAbandoned ends approvals nobody claimed by cutoff and web connections unused since webCutoff.
func (s *store) revokeAbandoned(ctx context.Context, cutoff, webCutoff, now time.Time) (int64, error) {
	return one(s.q(ctx).Exec(ctx, `UPDATE connections SET revoked_at = $3
		WHERE revoked_at IS NULL AND ((token_hash IS NULL AND approved_at < $1)
			OR (client = 'WEB' AND COALESCE(last_used_at, approved_at) < $2))`, cutoff, webCutoff, now))
}

func (s *store) deleteRevokedBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return one(s.q(ctx).Exec(ctx, `DELETE FROM connections WHERE revoked_at < $1 AND itmo_sid IS NULL
		AND NOT EXISTS (SELECT 1 FROM connection_session_deliveries WHERE connection_id = connections.id AND sid IS NOT NULL)`, cutoff))
}

// Pairing challenges.

const challengeColumns = `id, kind, client, code, claim_secret_hash, key_commitment, name, version, platform, scopes, status,
	client_ip, created_at, expires_at, opened_by, opened_at, approved_at, connection_id, sealed_bundle, client_id,
	requested_grants, protocol`

func scanChallenge(row pgx.Row) (*challenge, error) {
	var c challenge
	var kind, client, status string
	var protocol int16
	if err := row.Scan(&c.ID, &kind, &client, &c.Code, &c.ClaimSecretHash, &c.KeyCommitment, &c.Name, &c.Version, &c.Platform,
		&c.Scopes, &status, &c.ClientIP, &c.CreatedAt, &c.ExpiresAt, &c.OpenedBy, &c.OpenedAt, &c.ApprovedAt, &c.ConnectionID,
		&c.SealedBundle, &c.ClientID, &c.RequestedGrants, &protocol); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	kindOf, ok := clientOfName(client)
	if !ok {
		return nil, errors.New("connections: unknown stored client " + client)
	}
	c.Kind, c.Client, c.Status, c.Protocol = wire.PairKind(kind), kindOf, pairStatus(status), int(protocol)
	return &c, nil
}

func (s *store) challenge(ctx context.Context, id uuid.UUID) (*challenge, error) {
	return scanChallenge(s.q(ctx).QueryRow(ctx, `SELECT `+challengeColumns+` FROM connection_pair_challenges WHERE id = $1`, id))
}

func (s *store) pendingByCode(ctx context.Context, code string, now time.Time) (*challenge, error) {
	return scanChallenge(s.q(ctx).QueryRow(ctx, `SELECT `+challengeColumns+` FROM connection_pair_challenges
		WHERE code = $1 AND status = 'PENDING' AND expires_at > $2`, code, now))
}

// pendingCodeExists: any pending row holds its code in the partial unique index, even after its expiry and before
// the expiry job runs.
func (s *store) pendingCodeExists(ctx context.Context, code string) (bool, error) {
	var ok bool
	err := s.q(ctx).QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM connection_pair_challenges WHERE code = $1 AND status = 'PENDING')`, code).Scan(&ok)
	return ok, err
}

// countByClientIPSince counts the unclaimed challenges an address created since.
func (s *store) countByClientIPSince(ctx context.Context, ip string, since time.Time) (int64, error) {
	var n int64
	err := s.q(ctx).QueryRow(ctx, `SELECT COUNT(*) FROM connection_pair_challenges
		WHERE client_ip = $1 AND created_at >= $2 AND status IN ('PENDING', 'EXPIRED')`, ip, since).Scan(&n)
	return n, err
}

func (s *store) insertChallenge(ctx context.Context, c *challenge) error {
	_, err := s.q(ctx).Exec(ctx, `INSERT INTO connection_pair_challenges (id, kind, client, code, claim_secret_hash,
		key_commitment, name, version, platform, scopes, status, client_ip, created_at, expires_at, opened_by, opened_at,
		approved_at, connection_id, sealed_bundle, client_id, requested_grants, protocol)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, CAST($21 AS jsonb), $22)`,
		c.ID, string(c.Kind), clientName(c.Client), c.Code, c.ClaimSecretHash, c.KeyCommitment, c.Name, c.Version, c.Platform,
		c.Scopes, string(c.Status), c.ClientIP, c.CreatedAt, c.ExpiresAt, c.OpenedBy, c.OpenedAt, c.ApprovedAt, c.ConnectionID,
		c.SealedBundle, c.ClientID, string(c.RequestedGrants), int16(c.Protocol))
	return err
}

// openChallenge: the first account that opens a code owns it; opening extends its life.
func (s *store) openChallenge(ctx context.Context, id, userID uuid.UUID, now, expiresAt time.Time) (int64, error) {
	return one(s.q(ctx).Exec(ctx, `UPDATE connection_pair_challenges SET opened_by = $2, opened_at = $3, expires_at = $4
		WHERE id = $1 AND status = 'PENDING' AND opened_by IS NULL AND expires_at > $3`, id, userID, now, expiresAt))
}

func (s *store) approveChallenge(ctx context.Context, id, userID uuid.UUID, now time.Time, bundle []byte, connectionID uuid.UUID) (int64, error) {
	return one(s.q(ctx).Exec(ctx, `UPDATE connection_pair_challenges
		SET status = 'APPROVED', approved_at = $3, sealed_bundle = $4, connection_id = $5
		WHERE id = $1 AND status = 'PENDING' AND opened_by = $2 AND expires_at > $3`, id, userID, now, bundle, connectionID))
}

// markClaimed: exactly one caller wins the APPROVED to CLAIMED transition; the bundle goes in the same statement.
func (s *store) markClaimed(ctx context.Context, id uuid.UUID, now time.Time) (int64, error) {
	return one(s.q(ctx).Exec(ctx, `UPDATE connection_pair_challenges SET status = 'CLAIMED', sealed_bundle = NULL,
		delivery_claimed_at = CASE WHEN protocol = 2 AND sealed_bundle IS NOT NULL AND client_id = $3 THEN $2::timestamptz END
		WHERE id = $1 AND status = 'APPROVED'`, id, now, deliveryClient))
}

// expireForConnection ends a revoked connection's renewals, their bundles with them.
func (s *store) expireForConnection(ctx context.Context, connectionID uuid.UUID) error {
	_, err := s.q(ctx).Exec(ctx, `UPDATE connection_pair_challenges SET status = 'EXPIRED', sealed_bundle = NULL
		WHERE connection_id = $1 AND status IN ('PENDING', 'APPROVED')`, connectionID)
	return err
}

// expireForClient ends a suspended client's pending and approved challenges, their bundles with them.
func (s *store) expireForClient(ctx context.Context, clientID string, legacyKind *string) error {
	_, err := s.q(ctx).Exec(ctx, `UPDATE connection_pair_challenges SET status = 'EXPIRED', sealed_bundle = NULL
		WHERE status IN ('PENDING', 'APPROVED') AND (client_id = $1 OR (client_id IS NULL AND client = $2))`, clientID, legacyKind)
	return err
}

// expireBefore expires the pending challenges past their lifetime and returns how many CONNECT ones expired per
// stored client name, read from the update itself so a challenge opened meanwhile is neither expired nor counted.
func (s *store) expireBefore(ctx context.Context, now time.Time) (map[string]int64, error) {
	rows, err := s.q(ctx).Query(ctx, `WITH expired AS (
			UPDATE connection_pair_challenges SET status = 'EXPIRED' WHERE status = 'PENDING' AND expires_at <= $1
			RETURNING kind, client
		)
		SELECT client, COUNT(*) FROM expired WHERE kind = 'CONNECT' GROUP BY client`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var client string
		var n int64
		if err := rows.Scan(&client, &n); err != nil {
			return nil, err
		}
		out[client] = n
	}
	return out, rows.Err()
}

func (s *store) dropBundlesExpiredBefore(ctx context.Context, cutoff time.Time) error {
	_, err := s.q(ctx).Exec(ctx,
		`UPDATE connection_pair_challenges SET sealed_bundle = NULL WHERE sealed_bundle IS NOT NULL AND expires_at < $1`, cutoff)
	return err
}

func (s *store) deleteChallengesCreatedBefore(ctx context.Context, cutoff time.Time) error {
	_, err := s.q(ctx).Exec(ctx, `DELETE FROM connection_pair_challenges WHERE created_at < $1`, cutoff)
	return err
}

// Events and the per-user row.

// lockSequence locks the user's sequence row, creating it, and returns the newest seq handed out.
func (s *store) lockSequence(ctx context.Context, userID uuid.UUID) (int64, error) {
	if _, err := s.q(ctx).Exec(ctx,
		`INSERT INTO connection_users (user_id) VALUES ($1) ON CONFLICT (user_id) DO NOTHING`, userID); err != nil {
		return 0, err
	}
	var last int64
	err := s.q(ctx).QueryRow(ctx, `SELECT last_event_seq FROM connection_users WHERE user_id = $1 FOR UPDATE`, userID).Scan(&last)
	return last, err
}

func (s *store) lastSeq(ctx context.Context, userID uuid.UUID) (int64, error) {
	var last int64
	err := s.q(ctx).QueryRow(ctx, `SELECT last_event_seq FROM connection_users WHERE user_id = $1`, userID).Scan(&last)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return last, err
}

func (s *store) oldestSeq(ctx context.Context, userID uuid.UUID) (*int64, error) {
	var seq *int64
	err := s.q(ctx).QueryRow(ctx, `SELECT min(seq) FROM connection_events WHERE user_id = $1`, userID).Scan(&seq)
	return seq, err
}

func (s *store) eventExists(ctx context.Context, userID uuid.UUID, dedupKey string) (bool, error) {
	var ok bool
	err := s.q(ctx).QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM connection_events WHERE user_id = $1 AND dedup_key = $2)`, userID, dedupKey).Scan(&ok)
	return ok, err
}

// insertEvent appends seq and moves the user's sequence to it; the caller holds lockSequence.
func (s *store) insertEvent(ctx context.Context, userID uuid.UUID, seq int64, dedupKey, typ string, payload []byte, createdAt, expiresAt time.Time) error {
	if _, err := s.q(ctx).Exec(ctx, `INSERT INTO connection_events (user_id, seq, dedup_key, type, payload, created_at, expires_at)
		VALUES ($1, $2, $3, $4, CAST($5 AS jsonb), $6, $7)`, userID, seq, dedupKey, typ, string(payload), createdAt, expiresAt); err != nil {
		return err
	}
	_, err := s.q(ctx).Exec(ctx, `UPDATE connection_users SET last_event_seq = $2 WHERE user_id = $1`, userID, seq)
	return err
}

// eventRow is one stored event; Payload is its JSON text.
type eventRow struct {
	Seq       int64
	DedupKey  string
	Type      string
	Payload   string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// events are those in (after, through] of types, oldest first.
func (s *store) events(ctx context.Context, userID uuid.UUID, after, through int64, types []string, limit int) ([]eventRow, error) {
	if len(types) == 0 {
		return nil, nil
	}
	rows, err := s.q(ctx).Query(ctx, `SELECT seq, dedup_key, type, CAST(payload AS text), created_at, expires_at
		FROM connection_events WHERE user_id = $1 AND seq > $2 AND seq <= $3 AND type = ANY($4)
		ORDER BY seq LIMIT $5`, userID, after, through, types, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []eventRow
	for rows.Next() {
		var e eventRow
		if err := rows.Scan(&e.Seq, &e.DedupKey, &e.Type, &e.Payload, &e.CreatedAt, &e.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// deleteExpiredEvents drops expired events and all but each user's newest keep; seq stays monotonic in
// connection_users.
func (s *store) deleteExpiredEvents(ctx context.Context, now time.Time, keep int) (int64, error) {
	expired, err := one(s.q(ctx).Exec(ctx, `DELETE FROM connection_events WHERE expires_at <= $1`, now))
	if err != nil {
		return 0, err
	}
	surplus, err := one(s.q(ctx).Exec(ctx, `DELETE FROM connection_events e USING connection_users u
		WHERE u.user_id = e.user_id AND e.seq <= u.last_event_seq - $1`, keep))
	return expired + surplus, err
}

func (s *store) hasAgentAccess(ctx context.Context, userID uuid.UUID) (bool, error) {
	var ok bool
	err := s.q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM connection_users
		WHERE user_id = $1 AND agent_access_granted_at IS NOT NULL)`, userID).Scan(&ok)
	return ok, err
}

func (s *store) grantAgentAccess(ctx context.Context, userID uuid.UUID, now time.Time) (bool, error) {
	n, err := one(s.q(ctx).Exec(ctx, `INSERT INTO connection_users (user_id, agent_access_granted_at) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET agent_access_granted_at = $2 WHERE connection_users.agent_access_granted_at IS NULL`,
		userID, now))
	return n > 0, err
}

func (s *store) revokeAgentAccess(ctx context.Context, userID uuid.UUID) (bool, error) {
	n, err := one(s.q(ctx).Exec(ctx, `UPDATE connection_users SET agent_access_granted_at = NULL
		WHERE user_id = $1 AND agent_access_granted_at IS NOT NULL`, userID))
	return n > 0, err
}

// The registry.

// allClients reads the whole registry in three queries, oldest entry first.
func (s *store) allClients(ctx context.Context) ([]ports.ConnectionClient, error) {
	keys := map[string][]ports.ClientKey{}
	rows, err := s.q(ctx).Query(ctx,
		`SELECT client_id, kid, public_key FROM connection_client_keys ORDER BY client_id, created_at, kid`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var k ports.ClientKey
		if err := rows.Scan(&id, &k.Kid, &k.PublicKey); err != nil {
			rows.Close()
			return nil, err
		}
		keys[id] = append(keys[id], k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	grants := map[string][]ports.ClientGrant{}
	rows, err = s.q(ctx).Query(ctx, `SELECT client_id, grant_id, required, requested_by_default, purpose
		FROM connection_client_grants ORDER BY client_id, position`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var g ports.ClientGrant
		if err := rows.Scan(&id, &g.ID, &g.Required, &g.RequestedByDefault, &g.Purpose); err != nil {
			rows.Close()
			return nil, err
		}
		grants[id] = append(grants[id], g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = s.q(ctx).Query(ctx, `SELECT id, kind, name, homepage, icon_url, deployment, auth, status, max_per_user,
		created_at, updated_at, return_url FROM connection_clients ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ports.ConnectionClient
	for rows.Next() {
		var c ports.ConnectionClient
		var kind, deployment, auth, status string
		if err := rows.Scan(&c.ID, &kind, &c.Name, &c.Homepage, &c.IconURL, &deployment, &auth, &status, &c.MaxPerUser,
			&c.CreatedAt, &c.UpdatedAt, &c.ReturnURL); err != nil {
			return nil, err
		}
		c.Kind, c.Deployment, c.Auth, c.Status = wire.ClientType(kind), wire.ClientDeployment(deployment),
			wire.ClientAuth(auth), wire.ClientStatus(status)
		if !knownClient(c.Kind) {
			return nil, errors.New("connections: unknown registry kind " + kind)
		}
		c.Grants = nonNilGrants(grants[c.ID])
		c.Keys = nonNilKeys(keys[c.ID])
		out = append(out, c)
	}
	return out, rows.Err()
}

func nonNilGrants(v []ports.ClientGrant) []ports.ClientGrant {
	if v == nil {
		return []ports.ClientGrant{}
	}
	return v
}

func nonNilKeys(v []ports.ClientKey) []ports.ClientKey {
	if v == nil {
		return []ports.ClientKey{}
	}
	return v
}

// lockClient locks the registry row of id for the rest of the transaction; false when there is none.
func (s *store) lockClient(ctx context.Context, id string) (bool, error) {
	var got string
	err := s.q(ctx).QueryRow(ctx, `SELECT id FROM connection_clients WHERE id = $1 FOR UPDATE`, id).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// upsertClient inserts or replaces the entry, its grants and its keys as a whole; created_at stays on an update, of
// a key too while its kid and value stay.
func (s *store) upsertClient(ctx context.Context, c *ports.ConnectionClient, now time.Time) error {
	q := s.q(ctx)
	if _, err := q.Exec(ctx, `INSERT INTO connection_clients (id, kind, name, homepage, icon_url, deployment, auth, status,
			max_per_user, return_url, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11)
		ON CONFLICT (id) DO UPDATE SET kind = EXCLUDED.kind, name = EXCLUDED.name, homepage = EXCLUDED.homepage,
			icon_url = EXCLUDED.icon_url, deployment = EXCLUDED.deployment, auth = EXCLUDED.auth, status = EXCLUDED.status,
			max_per_user = EXCLUDED.max_per_user, return_url = EXCLUDED.return_url, updated_at = EXCLUDED.updated_at`,
		c.ID, string(c.Kind), c.Name, c.Homepage, c.IconURL, string(c.Deployment), string(c.Auth), string(c.Status),
		c.MaxPerUser, c.ReturnURL, now); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `DELETE FROM connection_client_grants WHERE client_id = $1`, c.ID); err != nil {
		return err
	}
	for position, g := range c.Grants {
		if _, err := q.Exec(ctx, `INSERT INTO connection_client_grants (client_id, grant_id, required, requested_by_default,
			purpose, position) VALUES ($1, $2, $3, $4, $5, $6)`,
			c.ID, g.ID, g.Required, g.RequestedByDefault, g.Purpose, position); err != nil {
			return err
		}
	}
	kids := make([]string, 0, len(c.Keys))
	for _, k := range c.Keys {
		kids = append(kids, k.Kid)
	}
	if _, err := q.Exec(ctx, `DELETE FROM connection_client_keys WHERE client_id = $1 AND NOT (kid = ANY($2))`, c.ID, kids); err != nil {
		return err
	}
	for _, k := range c.Keys {
		if _, err := q.Exec(ctx, `INSERT INTO connection_client_keys (client_id, kid, public_key, created_at)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (client_id, kid) DO UPDATE SET public_key = EXCLUDED.public_key,
				created_at = CASE WHEN connection_client_keys.public_key = EXCLUDED.public_key
					THEN connection_client_keys.created_at ELSE EXCLUDED.created_at END`,
			c.ID, k.Kid, k.PublicKey, now); err != nil {
			return err
		}
	}
	return nil
}

// useAssertion records the assertion id jti of clientID until expiresAt; false when it was used before (a replay).
func (s *store) useAssertion(ctx context.Context, clientID, jti string, expiresAt time.Time) (bool, error) {
	n, err := one(s.q(ctx).Exec(ctx, `INSERT INTO connection_client_assertions (client_id, jti, expires_at) VALUES ($1, $2, $3)
		ON CONFLICT (client_id, jti) DO NOTHING`, clientID, jti, expiresAt))
	return n == 1, err
}

func (s *store) deleteAssertionsExpiredBefore(ctx context.Context, cutoff time.Time) error {
	_, err := s.q(ctx).Exec(ctx, `DELETE FROM connection_client_assertions WHERE expires_at < $1`, cutoff)
	return err
}

// canSignal checks all grants in one statement against the live connection AND its current
// registry entry. Never trust a cached registry or a client-supplied owner or scope list.
// Watch scopes are never seeded by default.
func (s *store) canSignal(ctx context.Context, id, owner uuid.UUID, approvedAt time.Time, scopes, itmo []string, now time.Time) (bool, error) {
	agentID, _ := legacyClientID(wire.ClientTypeAgent)
	grants := make([]string, 0, len(scopes)+len(itmo))
	for _, scope := range scopes {
		grants = append(grants, widgetsPrefix+scope)
	}
	grants = append(grants, itmo...)
	var allowed bool
	err := s.q(ctx).QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM connections c JOIN connection_clients a ON a.id = c.client_id
		WHERE c.id=$1 AND c.user_id=$2 AND c.approved_at=$3 AND c.client='AGENT'
		  AND c.revoked_at IS NULL AND c.token_hash IS NOT NULL
		  AND a.id=$4 AND a.kind='agent' AND a.status='active' AND a.deployment='self_hosted'
		  AND string_to_array(c.scopes, ',') @> $5::text[]
		  AND (cardinality($6::text[]) = 0 OR (
			c.itmo_grants @> $6::text[] AND c.itmo_status='OK'
			AND c.itmo_sid IS NOT NULL AND c.itmo_ended_at IS NULL AND c.itmo_expires_at > $7))
		  AND ARRAY(SELECT grant_id FROM connection_client_grants WHERE client_id=a.id) @> $8::text[]
	)`, id, owner, approvedAt, agentID, scopes, nonNil(itmo), now, grants).Scan(&allowed)
	return allowed, err
}

// The registry writer takes FOR UPDATE before replacing the client's grants.
func (s *store) lockWatchClient(ctx context.Context, id string) (bool, error) {
	var active bool
	err := s.q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM connection_clients
		WHERE id=$1 AND kind='agent' AND status='active' AND deployment='self_hosted' FOR SHARE)`, id).Scan(&active)
	return active, err
}

// watchGrants bypasses the display cache on approval, scope edits and agent reads.
func (s *store) watchGrants(ctx context.Context, id string) ([]string, error) {
	var grants []string
	err := s.q(ctx).QueryRow(ctx, `SELECT ARRAY(
		SELECT g.grant_id FROM connection_client_grants g JOIN connection_clients a ON a.id=g.client_id
		WHERE a.id=$1 AND a.kind='agent' AND a.status='active' AND a.deployment='self_hosted'
	)`, id).Scan(&grants)
	return grants, err
}
