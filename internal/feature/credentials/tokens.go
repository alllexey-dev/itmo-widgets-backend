package credentials

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	// clockSkew: an access token expiring within it is refreshed first (TokenManager.clockSkew).
	clockSkew = 30 * time.Second
	// notIssued stands for a token ITMO.ID has not issued yet for a seeded or replaced refresh token.
	notIssued = "not-issued"
	// refreshLockKey names the advisory lock of the My ITMO token rotation.
	refreshLockKey = "service_credentials:MY_ITMO_REFRESH_TOKEN"
	// refreshLockWait bounds the wait for another process's rotation: one ITMO.ID hop at most, plus slack.
	refreshLockWait = connectTimeout + hopTimeout + 10*time.Second
)

// tokenManager is MyItmoApi's TokenManager over the service_credentials rows (MyItmoService as the TokenStorage): the
// only writer of the technical account's session.
//
// A rotation spends the refresh token, so two rotations of one token must never run: the second would be rejected,
// or worse, store an older bundle. In process a one-slot semaphore serializes them, as TokenManager's Mutex does;
// across processes a PostgreSQL advisory lock on its own connection, which is no transaction, so the ITMO.ID call
// under it obeys the "no transaction across upstream I/O" rule. The lock is held only around the re-read, the one
// refresh call and the write, as long as Kotlin's Mutex is. The write itself is a compare-and-set on the refresh row,
// so a bundle never overwrites a newer one (an admin may replace the token meanwhile, without the lock).
type tokenManager struct {
	store    *Store
	identity *itmoID
	clock    clock.Clock
	slot     chan struct{}

	// seed is MY_ITMO_REFRESH_TOKEN of the configuration: it fills an empty row once per process, before the first
	// read (Kotlin MyItmoService seeds it at startup).
	seed     string
	seedMu   sync.Mutex
	seedDone bool
}

func newTokenManager(store *Store, identity *itmoID, c clock.Clock, seed string) *tokenManager {
	return &tokenManager{store: store, identity: identity, clock: c, slot: make(chan struct{}, 1), seed: seed}
}

func (t *tokenManager) lock(ctx context.Context) error {
	select {
	case t.slot <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t *tokenManager) unlock() { <-t.slot }

func (t *tokenManager) seeded(ctx context.Context) error {
	t.seedMu.Lock()
	defer t.seedMu.Unlock()
	if t.seedDone {
		return nil
	}
	seed := t.seed
	if err := t.store.InitializeFromBootstrap(ctx, wire.ServiceCredentialMyItmoRefreshToken, &seed); err != nil {
		return err
	}
	t.seedDone = true
	return nil
}

// session is the stored token set (MyItmoService.read); nil without a refresh token. A seeded or replaced refresh
// token has no other tokens yet: an expired placeholder makes the first call refresh.
func (t *tokenManager) session(ctx context.Context) (*tokenSet, error) {
	if err := t.seeded(ctx); err != nil {
		return nil, err
	}
	snap, err := t.store.myItmoSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	if snap.refreshToken == nil {
		return nil, nil
	}
	issued := snap.accessToken != nil && snap.idToken != nil
	set := &tokenSet{
		accessToken:      notIssued,
		accessExpiresAt:  time.Unix(0, 0).UTC(),
		refreshToken:     *snap.refreshToken,
		refreshExpiresAt: snap.refreshExpiresAt,
		idToken:          notIssued,
	}
	if snap.accessToken != nil {
		set.accessToken = *snap.accessToken
	}
	if snap.idToken != nil {
		set.idToken = *snap.idToken
	}
	if issued {
		set.accessExpiresAt = snap.accessExpiresAt
	}
	return set, nil
}

// required is session, with a missing session as Auth(401).
func (t *tokenManager) required(ctx context.Context) (tokenSet, error) {
	s, err := t.session(ctx)
	if err != nil {
		return tokenSet{}, err
	}
	if s == nil {
		return tokenSet{}, authError(401)
	}
	return *s, nil
}

func (t *tokenManager) usable(s tokenSet) bool {
	return s.accessExpiresAt.After(t.clock.Now().Add(clockSkew))
}

// validAccessToken is a usable access token, refreshing an expired or nearly expired one once.
func (t *tokenManager) validAccessToken(ctx context.Context) (string, error) {
	if err := t.lock(ctx); err != nil {
		return "", err
	}
	defer t.unlock()
	s, err := t.required(ctx)
	if err != nil {
		return "", err
	}
	if t.usable(s) {
		return s.accessToken, nil
	}
	set, err := t.guardedRefresh(ctx, nil)
	return set.accessToken, err
}

// refreshObserved refreshes after My ITMO rejected rejected; a caller that finds a newer token stored reuses it.
func (t *tokenManager) refreshObserved(ctx context.Context, rejected string) (string, error) {
	if err := t.lock(ctx); err != nil {
		return "", err
	}
	defer t.unlock()
	set, err := t.guardedRefresh(ctx, &rejected)
	return set.accessToken, err
}

func (t *tokenManager) guardedRefresh(ctx context.Context, observed *string) (tokenSet, error) {
	var out tokenSet
	err := t.withRefreshLock(ctx, func() error {
		current, err := t.required(ctx)
		if err != nil {
			return err
		}
		if t.usable(current) && (observed == nil || current.accessToken != *observed) {
			out = current
			return nil
		}
		if !current.refreshExpiresAt.After(t.clock.Now()) {
			return authError(401)
		}
		refreshed, err := t.identity.refresh(ctx, current.refreshToken)
		if isKind(err, kindAuth) {
			// Someone else may have rotated first; then the stored set is the valid one.
			stored, rerr := t.session(ctx)
			if rerr != nil {
				return rerr
			}
			if stored == nil || stored.refreshToken == current.refreshToken {
				return err
			}
			out = *stored
			return nil
		}
		if err != nil {
			return err
		}
		// The issued tokens exist only here now: the write must finish even if the caller gives up.
		from := current.refreshToken
		err = t.store.rotateMyItmo(context.WithoutCancel(ctx), refreshed, &from)
		if errors.Is(err, errRotatedElsewhere) {
			stored, rerr := t.required(context.WithoutCancel(ctx))
			if rerr != nil {
				return rerr
			}
			out = stored
			return nil
		}
		if err != nil {
			return err
		}
		out = refreshed
		return nil
	})
	return out, err
}

// withRefreshLock runs fn holding the cross-process rotation lock: a session advisory lock on a connection of its
// own, released (or the connection closed) before returning.
func (t *tokenManager) withRefreshLock(ctx context.Context, fn func() error) error {
	plain := db.NoTx(ctx)
	waitCtx, cancel := context.WithTimeout(plain, refreshLockWait)
	defer cancel()
	conn, err := t.store.db.Pool().Acquire(waitCtx)
	if err != nil {
		return fmt.Errorf("credentials: refresh lock connection: %w", err)
	}
	if _, err := conn.Exec(waitCtx, `SELECT pg_advisory_lock(hashtextextended($1, 0))`, refreshLockKey); err != nil {
		// A cancelled wait may leave the lock taken or the connection unusable: closing it settles both.
		_ = conn.Conn().Close(context.WithoutCancel(ctx))
		conn.Release()
		return fmt.Errorf("credentials: refresh lock: %w", err)
	}
	defer func() {
		var released bool
		err := conn.QueryRow(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, refreshLockKey).Scan(&released)
		if err != nil || !released {
			_ = conn.Conn().Close(context.WithoutCancel(ctx))
		}
		conn.Release()
	}()
	return fn()
}
