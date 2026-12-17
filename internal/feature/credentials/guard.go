package credentials

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// rotationLockWait bounds the wait for another process's ISU login: up to 11 hops (a login and its redirects), each
// bounded by the ISU client's own timeouts, with slack.
const rotationLockWait = 5 * time.Minute

// withCredentialLock runs fn holding the cross-process rotation lock of credential: a PostgreSQL session advisory
// lock on a connection of its own, released (or the connection closed) before returning. It is no transaction, so fn
// may call an upstream service under it ("no transaction across upstream I/O"); the writes after the call are a
// compare-and-set in a short transaction of their own. wait bounds the wait for another holder.
func withCredentialLock(ctx context.Context, d *db.DB, credential wire.ServiceCredential, wait time.Duration, fn func() error) error {
	key := "service_credentials:" + string(credential)
	plain := db.NoTx(ctx)
	waitCtx, cancel := context.WithTimeout(plain, wait)
	defer cancel()
	conn, err := d.Pool().Acquire(waitCtx)
	if err != nil {
		return fmt.Errorf("credentials: rotation lock connection: %w", err)
	}
	if _, err := conn.Exec(waitCtx, `SELECT pg_advisory_lock(hashtextextended($1, 0))`, key); err != nil {
		// A cancelled wait may leave the lock taken or the connection unusable: closing it settles both.
		_ = conn.Conn().Close(context.WithoutCancel(ctx))
		conn.Release()
		return fmt.Errorf("credentials: rotation lock: %w", err)
	}
	defer func() {
		var released bool
		err := conn.QueryRow(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, key).Scan(&released)
		if err != nil || !released {
			_ = conn.Conn().Close(context.WithoutCancel(ctx))
		}
		conn.Release()
	}()
	return fn()
}

// Rotate implements ports.CredentialRotation. Under the rotation lock of credential it reads the row and, with a
// value, calls use with no transaction open. A nil error from use records the renewal as RecordRenewal does, but only
// while the row still holds the value that was used: if an admin replaced it meanwhile (Replace does not take the
// lock), the stored value wins and nothing is written. An error from use writes nothing and is returned as it is.
func (s *Store) Rotate(ctx context.Context, credential wire.ServiceCredential,
	use func(ctx context.Context, value string, state ports.ServiceCredentialState) (*string, *time.Time, error),
) (bool, error) {
	var present bool
	err := withCredentialLock(ctx, s.db, credential, rotationLockWait, func() error {
		plain := db.NoTx(ctx)
		var used *string
		var state ports.ServiceCredentialState
		err := s.db.InNewReadTx(plain, func(ctx context.Context) error {
			rows, err := s.rows(ctx, []wire.ServiceCredential{credential}, false)
			if err != nil {
				return err
			}
			if r, ok := rows[credential]; ok {
				used, state = r.value, r.state()
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("credentials: read %s: %w", credential, err)
		}
		if used == nil {
			return nil
		}
		present = true
		rotated, rotatedExpiresAt, err := use(plain, *used, state)
		if err != nil {
			return err
		}
		// The service may have spent the old value: the write must finish even if the caller gives up.
		err = s.update(context.WithoutCancel(plain), []wire.ServiceCredential{credential},
			func(rows map[wire.ServiceCredential]*row, now time.Time) error {
				r := rows[credential]
				if !eqPtr(r.value, used) {
					return errReplacedMeanwhile
				}
				if rotated != nil {
					r.store(rotated, utc(rotatedExpiresAt), wire.CredentialSourceRotation, nil, now)
				}
				r.status = wire.ServiceCredentialStatusOk
				r.lastUsedAt = &now
				r.lastRenewedAt = &now
				r.lastError = nil
				return nil
			})
		if errors.Is(err, errReplacedMeanwhile) {
			return nil
		}
		return err
	})
	return present, err
}

var errReplacedMeanwhile = errors.New("credentials: the value was replaced during its use")
