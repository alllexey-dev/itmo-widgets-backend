package connections

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// The iw_sso cookie (docs/contracts/connections.md#the-sso-cookie): a second credential of a web connection that comes
// with every page of the site and only names the visitor to GET /internal/authz. It is `iws_` and a secret, stored as
// a SHA-256 hash; it works while its connection is live and not idle.

const (
	ssoTokenPrefix = "iws_"
	// ssoPerConnection: tabs that ask at once each get a token and the browser keeps one of them; older ones go.
	ssoPerConnection = 5
)

// mintSSO drops the oldest tokens of the connection and stores a new one.
func (s *service) mintSSO(ctx context.Context, connectionID uuid.UUID) (string, error) {
	token := ssoTokenPrefix + randomSecret()
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.store.trimSSO(ctx, connectionID, ssoPerConnection-1); err != nil {
			return err
		}
		return s.store.insertSSO(ctx, sha256Hex(token), connectionID, s.clock.Now())
	})
	return token, err
}

// ensureSSO is presented when it is a token of this connection, else a new one.
func (s *service) ensureSSO(ctx context.Context, connectionID uuid.UUID, presented string) (string, error) {
	if hash, ok := ssoHash(presented); ok {
		owned, err := s.store.ownsSSO(ctx, hash, connectionID)
		if err != nil {
			return "", err
		}
		if owned {
			return presented, nil
		}
	}
	return s.mintSSO(ctx, connectionID)
}

func ssoHash(token string) (string, bool) {
	secret, ok := strings.CutPrefix(token, ssoTokenPrefix)
	if !ok || !wellFormedSecret(secret) {
		return "", false
	}
	return sha256Hex(token), true
}

// BrowserSession is ports.BrowserSessions: one indexed read, and at most every five minutes a write of the last use.
// An idle connection answers nobody; the retention job or the browser's next API call revokes it.
func (r *resolver) BrowserSession(ctx context.Context, token string) (*ports.BrowserSession, error) {
	hash, ok := ssoHash(token)
	if !ok {
		return nil, nil
	}
	row, err := r.store.ssoOwner(ctx, hash)
	if err != nil || row == nil {
		return nil, err
	}
	now := r.clock.Now()
	if !row.lastUsed.Add(r.cfg.WebIdle).After(now) {
		return nil, nil
	}
	if row.lastUsed.Before(now.Add(-lastUsedStep)) {
		if err := r.store.touch(ctx, row.connectionID, now, now.Add(-lastUsedStep)); err != nil {
			return nil, err
		}
	}
	return &ports.BrowserSession{UserID: row.userID, ISU: row.isu}, nil
}

type ssoRow struct {
	connectionID uuid.UUID
	lastUsed     time.Time
	userID       uuid.UUID
	isu          int
}

// ssoOwner is the live web connection of a token and its user, nil for none.
func (s *store) ssoOwner(ctx context.Context, hash string) (*ssoRow, error) {
	var row ssoRow
	err := s.q(ctx).QueryRow(ctx, `SELECT c.id, COALESCE(c.last_used_at, c.approved_at), u.id, u.isu
		FROM sso_sessions s JOIN connections c ON c.id = s.connection_id JOIN users u ON u.id = c.user_id
		WHERE s.token_hash = $1 AND c.client = 'WEB' AND c.revoked_at IS NULL`, hash).
		Scan(&row.connectionID, &row.lastUsed, &row.userID, &row.isu)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *store) insertSSO(ctx context.Context, hash string, connectionID uuid.UUID, now time.Time) error {
	_, err := s.q(ctx).Exec(ctx, `INSERT INTO sso_sessions (token_hash, connection_id, created_at) VALUES ($1, $2, $3)`,
		hash, connectionID, now)
	return err
}

func (s *store) trimSSO(ctx context.Context, connectionID uuid.UUID, keep int) error {
	_, err := s.q(ctx).Exec(ctx, `DELETE FROM sso_sessions WHERE connection_id = $1 AND token_hash NOT IN (
		SELECT token_hash FROM sso_sessions WHERE connection_id = $1 ORDER BY created_at DESC, token_hash LIMIT $2)`,
		connectionID, keep)
	return err
}

func (s *store) ownsSSO(ctx context.Context, hash string, connectionID uuid.UUID) (bool, error) {
	var ok bool
	err := s.q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sso_sessions WHERE token_hash = $1 AND connection_id = $2)`,
		hash, connectionID).Scan(&ok)
	return ok, err
}

// deleteRevokedSSO drops the tokens of revoked connections; they stopped working with the revocation.
func (s *store) deleteRevokedSSO(ctx context.Context) error {
	_, err := s.q(ctx).Exec(ctx, `DELETE FROM sso_sessions s USING connections c
		WHERE c.id = s.connection_id AND c.revoked_at IS NOT NULL`)
	return err
}
