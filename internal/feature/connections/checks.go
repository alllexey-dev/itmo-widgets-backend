package connections

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/ratelimit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	signalInterval    = time.Minute
	signalSendTimeout = 15 * time.Second
)

// checkSignals forwards only source names to the owner's phone. It has no event log or job.
type checkSignals struct {
	store     *store
	clock     clock.Clock
	sender    ports.CheckRequestSender
	sheetSync ports.SheetSyncConsent
	window    signalWindow
}

func (s *checkSignals) submit(ctx context.Context, agent *auth.Connection, kinds []wire.CheckKind) error {
	if agent.Client != string(wire.ClientTypeAgent) {
		return apierr.Denied()
	}
	if len(kinds) == 0 || len(kinds) > len(wire.CheckKind("").EnumValues()) {
		return apierr.InvalidRequestDataf("Expected one to five check kinds")
	}
	kinds = distinct(kinds)
	scopes := make([]string, 0, len(kinds))
	var itmo []string
	for _, kind := range kinds {
		scope := wire.ConnectionScope("watch:" + string(kind))
		dep, ok := watchDependency(scope)
		if !ok {
			return apierr.InvalidBody()
		}
		if dep != "" {
			itmo = append(itmo, dep)
		}
		scopes = append(scopes, string(scope))
	}
	if slices.Contains(kinds, wire.CheckKindSheets) {
		enabled, err := syncEnabled(ctx, s.sheetSync, agent.UserID)
		if err != nil {
			return err
		}
		if !enabled {
			return apierr.Denied()
		}
	}

	allowed, err := s.store.canSignal(ctx, agent.ConnectionID, agent.UserID, agent.ApprovedAt, scopes, distinct(itmo), s.clock.Now())
	if err != nil {
		return err
	}
	if !allowed {
		return apierr.Denied()
	}

	if s.sender == nil {
		return apierr.Internal()
	}

	// Do not consume any source budget before the whole batch has passed authorisation.
	fresh, release, ok := s.window.reserve(s.clock.Now(), agent.ConnectionID, agent.UserID, kinds)
	if !ok {
		return apierr.TooManyRequestsf("Too many check requests")
	}
	if len(fresh) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, signalSendTimeout)
	defer cancel()
	if err := s.sender.SendCheckRequest(ctx, agent.UserID, fresh); err != nil {
		// A port failure precedes delivery. Individual FCM failures, on the other hand,
		// are already counted per device and never turn a partial delivery into a retry.
		release()
		return apierr.Internal()
	}
	return nil
}

// One sliding window per connection and kind and one deduplication window per owner and kind.
// Unlike independent Window.Allow calls, a rejected batch spends no other kind's allowance.
type signalKey struct {
	id    uuid.UUID
	kind  wire.CheckKind
	owner bool
}

type signalWindow struct {
	mu        sync.Mutex
	until     map[signalKey]time.Time
	nextSweep time.Time
}

// reserve linearises concurrent agents without holding a lock across the push. The rollback
// only touches this batch's reservations, even if a slow call returns after its minute.
func (w *signalWindow) reserve(now time.Time, connection, owner uuid.UUID, kinds []wire.CheckKind) ([]wire.CheckKind, func(), bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.until == nil {
		w.until = make(map[signalKey]time.Time)
	}
	if !now.Before(w.nextSweep) {
		maps.DeleteFunc(w.until, func(_ signalKey, expiry time.Time) bool { return !expiry.After(now) })
		w.nextSweep = now.Add(signalInterval)
	}
	keys := make([]signalKey, 0, 2*len(kinds))
	var fresh []wire.CheckKind
	for _, kind := range kinds {
		c := signalKey{id: connection, kind: kind}
		if w.until[c].After(now) {
			return nil, nil, false
		}
		keys = append(keys, c)
		u := signalKey{id: owner, kind: kind, owner: true}
		if !w.until[u].After(now) {
			keys = append(keys, u)
			fresh = append(fresh, kind)
		}
	}
	if len(w.until)+len(keys) > ratelimit.MaxKeys {
		return nil, nil, false
	}
	deadline := now.Add(signalInterval)
	for _, key := range keys {
		w.until[key] = deadline
	}
	return fresh, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, key := range keys {
			if w.until[key].Equal(deadline) {
				delete(w.until, key)
			}
		}
	}, true
}
