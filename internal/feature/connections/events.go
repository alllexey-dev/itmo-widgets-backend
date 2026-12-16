package connections

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The per-user event log agents long-poll (docs/contracts/connections.md#events). Appends serialize on the user's
// connection_users row, so seq is gap-free and safe with several instances; waiting polls of this process are woken
// after commit. Events and cursors live only in the database: a parked poll survives nothing, the agent polls again.

const (
	eventPageSize     = 100
	eventsKeptPerUser = 1000
	maxDedupLength    = 100
	eventRetention    = 7 * 24 * time.Hour
)

// eventsSlice is one page of a user's events after a cursor.
type eventsSlice struct {
	events     []eventRow
	nextCursor int64
	hasMore    bool
	gap        bool
}

type events struct {
	db      *db.DB
	store   *store
	clock   clock.Clock
	signals *signals
}

// Append adds an event of typ unless the user already has one with dedupKey; true when it was added. expiresAt is
// clamped to the retention from now. It joins the caller's transaction: a job that decides to hand out an event
// appends inside its own fenced transaction, and the dedup key under the row lock keeps a retried decision from
// adding it twice.
func (e *events) Append(ctx context.Context, userID uuid.UUID, typ, dedupKey string, payload any, expiresAt time.Time) (bool, error) {
	body, err := jsonx.MarshalOmitNull(payload)
	if err != nil {
		return false, err
	}
	added := false
	err = e.db.InTx(ctx, func(ctx context.Context) error {
		last, err := e.store.lockSequence(ctx, userID)
		if err != nil {
			return err
		}
		exists, err := e.store.eventExists(ctx, userID, dedupKey)
		if err != nil || exists {
			return err
		}
		now := e.clock.Now()
		expires := expiresAt
		if limit := now.Add(eventRetention); limit.Before(expires) {
			expires = limit
		}
		if err := e.store.insertEvent(ctx, userID, last+1, takeRunes(dedupKey, maxDedupLength), typ, body, now, expires); err != nil {
			return err
		}
		db.AfterCommit(ctx, func() { e.signals.wake(userID) })
		added = true
		return nil
	})
	return added, err
}

// slice reads the sequence before the events, so every event up to it is committed and visible.
func (e *events) slice(ctx context.Context, userID uuid.UUID, after int64, types []string) (eventsSlice, error) {
	var out eventsSlice
	err := e.db.InReadTx(ctx, func(ctx context.Context) error {
		last, err := e.store.lastSeq(ctx, userID)
		if err != nil {
			return err
		}
		if after > last {
			out = eventsSlice{nextCursor: last, gap: true}
			return nil
		}
		oldest, err := e.store.oldestSeq(ctx, userID)
		if err != nil {
			return err
		}
		gap := after < last && (oldest == nil || *oldest > after+1)
		rows, err := e.store.events(ctx, userID, after, last, types, eventPageSize+1)
		if err != nil {
			return err
		}
		page := rows
		hasMore := len(rows) > eventPageSize
		if hasMore {
			page = rows[:eventPageSize]
		}
		next := last
		if hasMore {
			next = page[len(page)-1].Seq
		}
		out = eventsSlice{events: page, nextCursor: next, hasMore: hasMore, gap: gap}
		return nil
	})
	return out, err
}

// page is the wire form of a slice; a payload passes through as stored, compacted.
func (s eventsSlice) page() wire.ClientEventsPage {
	out := wire.ClientEventsPage{Events: []wire.ClientEvent{}, NextCursor: s.nextCursor, HasMore: s.hasMore, Gap: s.gap}
	for _, r := range s.events {
		out.Events = append(out.Events, wire.ClientEvent{
			Seq: r.Seq, ID: r.DedupKey, Type: r.Type, OccurredAt: jsonx.NewInstant(r.CreatedAt),
			ExpiresAt: jsonx.NewInstant(r.ExpiresAt), Payload: json.RawMessage(r.Payload),
		})
	}
	return out
}

// signals are the parked long-polls of this process, one per connection. A waiter completes once: woken by an
// append for its user, superseded by the same connection's next poll, or dropped by its poll.
type signals struct {
	mu      sync.Mutex
	waiting map[uuid.UUID]*waiter
}

type waiter struct {
	connectionID uuid.UUID
	userID       uuid.UUID
	// done gets true when superseded; it is buffered, so firing never blocks.
	done chan bool
	once sync.Once
}

func newSignals() *signals { return &signals{waiting: map[uuid.UUID]*waiter{}} }

// park parks a poll; a waiting poll of the same connection is superseded.
func (s *signals) park(connectionID, userID uuid.UUID) *waiter {
	w := &waiter{connectionID: connectionID, userID: userID, done: make(chan bool, 1)}
	s.mu.Lock()
	previous := s.waiting[connectionID]
	s.waiting[connectionID] = w
	s.mu.Unlock()
	if previous != nil {
		s.fire(previous, true)
	}
	return w
}

func (s *signals) fire(w *waiter, superseded bool) {
	w.once.Do(func() {
		s.mu.Lock()
		if s.waiting[w.connectionID] == w {
			delete(s.waiting, w.connectionID)
		}
		s.mu.Unlock()
		w.done <- superseded
	})
}

// wake fires every waiter of the user.
func (s *signals) wake(userID uuid.UUID) {
	s.mu.Lock()
	var fired []*waiter
	for _, w := range s.waiting {
		if w.userID == userID {
			fired = append(fired, w)
		}
	}
	s.mu.Unlock()
	for _, w := range fired {
		s.fire(w, false)
	}
}

// drop removes a waiter whose poll ended without it.
func (s *signals) drop(w *waiter) {
	w.once.Do(func() {
		s.mu.Lock()
		if s.waiting[w.connectionID] == w {
			delete(s.waiting, w.connectionID)
		}
		s.mu.Unlock()
	})
}

func (s *signals) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.waiting)
}
