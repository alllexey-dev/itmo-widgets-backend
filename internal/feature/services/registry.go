package services

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// refreshEvery is how late another instance may see a change.
const refreshEvery = time.Minute

// registry is the services and every role in process memory, so that a request to a service costs no query but the
// cookie's: loaded on first use, again right after every write commits and every minute.
type registry struct {
	db    *db.DB
	store *store
	log   *slog.Logger

	// loading is held over a read and its publication, so an older read never replaces a newer one.
	loading sync.Mutex
	mu      sync.RWMutex
	current *snapshot
}

// snapshot is one consistent, never changed state of both tables.
type snapshot struct {
	byID map[string]*entry
	// list is every service, by name.
	list []*entry
}

type entry struct {
	ports.WebService
	secretHash string
	roleOf     map[int]string
}

// allows tells whether a visitor with role ("" for none) may open the service.
func (e *entry) allows(role string) bool {
	return e.Visibility == wire.ServiceVisibilityPublic || role != ""
}

// reload reads both tables outside the caller's transaction, so a rolled-back write never lands in memory.
func (r *registry) reload(ctx context.Context) error {
	r.loading.Lock()
	defer r.loading.Unlock()
	return r.read(ctx)
}

func (r *registry) read(ctx context.Context) error {
	var next *snapshot
	err := r.db.InNewReadTx(db.NoTx(ctx), func(ctx context.Context) error {
		var err error
		next, err = r.store.snapshot(ctx)
		return err
	})
	if err != nil {
		return err
	}
	r.publish(next)
	return nil
}

func (r *registry) publish(s *snapshot) {
	r.mu.Lock()
	r.current = s
	r.mu.Unlock()
}

func (r *registry) peek() *snapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.current
}

// get is the current state, read now when there is none.
func (r *registry) get(ctx context.Context) (*snapshot, error) {
	if s := r.peek(); s != nil {
		return s, nil
	}
	r.loading.Lock()
	defer r.loading.Unlock()
	if s := r.peek(); s != nil {
		return s, nil
	}
	if err := r.read(ctx); err != nil {
		return nil, err
	}
	return r.peek(), nil
}

// changed reloads once the transaction of ctx commits, before its caller answers. When that fails the old state is
// dropped rather than kept: a revoked role must not work, so requests wait for a read that succeeds.
func (r *registry) changed(ctx context.Context) {
	db.AfterCommit(ctx, func() {
		r.loading.Lock()
		defer r.loading.Unlock()
		if err := r.read(context.WithoutCancel(ctx)); err != nil {
			r.publish(nil)
			r.log.Error("services registry reload failed", "error", apierr.Describe(err))
		}
	})
}
