package isu

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

const (
	// ReaderRetry is how often one flow may be queued for a member fetch.
	ReaderRetry = 30 * time.Minute
	// FirstReadWait is how long a read without a usable list waits for the queued fetch: a login and one member
	// list take about two seconds.
	FirstReadWait = 5 * time.Second
	// ReadAge is the oldest member list a read still answers from; the nightly purge keeps a list up to two days, so
	// a refresh never leaves a busy flow without one.
	ReadAge         = 48 * time.Hour
	maxRequested    = 1000
	readerFetchSize = 20
)

// Readers decides who may read FLOW links: ISU lists the viewer among the members of the flow. The uploaded schedule
// never proves membership. A member list older than MembersTTL, or a flow ISU has not been asked about, is queued for
// the ISU job at most once per ReaderRetry; a list up to ReadAge old still answers meanwhile. Without one a read
// waits up to FirstReadWait for the queued fetch; after a failed or slow fetch it answers no until the next one. Reads
// of one flow that arrive together make one request and wait for the same fetch. Only flow and ISU numbers are kept
// in memory; the queue is lost on a restart or a failover and the next read asks again.
type Readers struct {
	cache *Cache
	users ports.UserReader
	clock clock.Clock
	kick  func()
	wait  time.Duration

	mu       sync.Mutex
	wanted   []int64
	requests map[int64]*memberRequest
}

// memberRequest is the request of a flow made at `at`; done closes when its fetch answered.
type memberRequest struct {
	at      time.Time
	once    sync.Once
	done    chan struct{}
	members []int
	ok      bool
}

func (r *memberRequest) complete(members []int, ok bool) {
	r.once.Do(func() {
		r.members, r.ok = members, ok
		close(r.done)
	})
}

func newReaders(cache *Cache, users ports.UserReader, c clock.Clock, kick func()) *Readers {
	return &Readers{cache: cache, users: users, clock: c, kick: kick, wait: FirstReadWait, requests: map[int64]*memberRequest{}}
}

// IsMember implements ports.IsuFlowMembers. Joins the caller's tx and may wait in it up to FirstReadWait.
func (r *Readers) IsMember(ctx context.Context, userID uuid.UUID, flowID int64) (bool, error) {
	now := r.clock.Now()
	checkedAt, err := r.cache.MembersCheckedAt(ctx, flowID)
	if err != nil {
		return false, err
	}
	var fetch *memberRequest
	if checkedAt == nil || checkedAt.Before(now.Add(-MembersTTL)) {
		fetch = r.request(flowID, now)
	}
	isu, found, err := r.users.FindISUByID(ctx, userID)
	if err != nil || !found {
		return false, err
	}
	if checkedAt == nil || checkedAt.Before(now.Add(-ReadAge)) {
		if fetch == nil {
			return false, nil
		}
		timer := time.NewTimer(r.wait)
		defer timer.Stop()
		select {
		case <-fetch.done:
		case <-timer.C:
			return false, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
		return fetch.ok && slices.Contains(fetch.members, isu), nil
	}
	return r.cache.memberExists(ctx, flowID, isu)
}

// request is the latest fetch of the flow to wait for. One read per ReaderRetry makes the request, atomically for
// the flow: the reads that meet it share its fetch, and the fetch it replaces answers no.
func (r *Readers) request(flowID int64, now time.Time) *memberRequest {
	stale := now.Add(-ReaderRetry)
	r.mu.Lock()
	if len(r.requests) >= maxRequested {
		for id, req := range r.requests {
			if !req.at.After(stale) {
				delete(r.requests, id)
			}
		}
	}
	if last := r.requests[flowID]; last != nil && last.at.After(stale) {
		r.mu.Unlock()
		return last
	} else if last != nil {
		last.complete(nil, false)
	}
	req := &memberRequest{at: now, done: make(chan struct{})}
	r.requests[flowID] = req
	if !slices.Contains(r.wanted, flowID) {
		r.wanted = append(r.wanted, flowID)
	}
	r.mu.Unlock()
	r.kick()
	return req
}

// fetched hands the run's answer for the flow to the reads waiting for it; ok is false when the request failed. The
// answer stays until the next request of the flow, so a read that missed the new list in the database still gets it.
func (r *Readers) fetched(flowID int64, members []int, ok bool) {
	r.mu.Lock()
	req := r.requests[flowID]
	r.mu.Unlock()
	if req != nil {
		req.complete(members, ok)
	}
}

// take is up to limit queued flows; each leaves the queue.
func (r *Readers) take(limit int) []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := min(limit, len(r.wanted))
	out := slices.Clone(r.wanted[:n])
	r.wanted = slices.Delete(r.wanted, 0, n)
	return out
}

func (r *Readers) hasWanted() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.wanted) > 0
}

// dropWanted drops the queue without an ISU session; the next read after ReaderRetry asks again.
func (r *Readers) dropWanted() {
	r.mu.Lock()
	r.wanted = nil
	pending := make([]*memberRequest, 0, len(r.requests))
	for _, req := range r.requests {
		pending = append(pending, req)
	}
	r.mu.Unlock()
	for _, req := range pending {
		req.complete(nil, false)
	}
}

// MatchMembers shares the existing reader queue and one wait budget for all flows. Timed-out
// requests can still fill the cache for the next preview; partial answers omit unverified flows.
func (r *Readers) MatchMembers(ctx context.Context, viewerID uuid.UUID, flowIDs []int64) (map[int64][]ports.FlowMember, error) {
	if db.Active(ctx) {
		return nil, ErrInTransaction
	}
	isu, found, err := r.users.FindISUByID(ctx, viewerID)
	if err != nil || !found {
		return nil, err
	}
	now := r.clock.Now()
	stale, err := r.cache.staleFlows(ctx, flowIDs, now)
	if err != nil {
		return nil, err
	}
	if len(stale) > 0 {
		pending := make([]*memberRequest, 0, len(stale))
		for _, id := range stale {
			pending = append(pending, r.request(id, now))
		}
		timer := time.NewTimer(r.wait)
		defer timer.Stop()
	wait:
		for _, req := range pending {
			select {
			case <-req.done:
			case <-timer.C:
				break wait
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	return r.cache.matchMembers(ctx, isu, flowIDs, r.clock.Now())
}
