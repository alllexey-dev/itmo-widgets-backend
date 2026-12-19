package connections

import (
	"context"
	"slices"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
)

const (
	maxWaitSeconds = 30
	// pollStep: the heartbeat is written at most this often unless the ITMO state changes.
	pollStep = time.Minute
	// defaultRecheck: a parked poll looks at the user's sequence this often, so an event appended by another
	// instance reaches it before its deadline.
	defaultRecheck = 5 * time.Second
)

// poller is the long-poll of GET /api/client/events: it records the agent's heartbeat and ITMO status, answers at
// once when events wait, otherwise parks the poll until an append, the agent's next poll, the deadline or an
// interruption. No transaction or connection is held while parked.
type poller struct {
	db      *db.DB
	store   *store
	events  *events
	signals *signals
	clock   clock.Clock
	// interrupts, when set, gives a channel closed when the process stops serving polls: it is shutting down or lost
	// the lease. A parked poll then answers an empty page at once and the agent polls again elsewhere.
	interrupts func() <-chan struct{}
	recheck    time.Duration
}

// poll validates and answers one poll; itmo is the agent's ITMO.ID session state.
func (p *poller) poll(ctx context.Context, agent *auth.Connection, after int64, waitSeconds int, itmo string) (eventsSlice, error) {
	if after < 0 {
		return eventsSlice{}, apierr.InvalidRequestDataf("after must not be negative")
	}
	status, ok := itmoStatusOf(itmo)
	if !ok {
		return eventsSlice{}, apierr.InvalidRequestDataf("itmo must be ok, closed or none")
	}
	now := p.clock.Now()
	if err := p.db.InTx(ctx, func(ctx context.Context) error {
		return p.store.recordPoll(ctx, agent.ConnectionID, now, now.Add(-pollStep), status)
	}); err != nil {
		return eventsSlice{}, err
	}
	var types []string
	for _, s := range agent.Scopes {
		if scope, ok := scopeOf(s); ok {
			for _, t := range scopeEventTypes(scope) {
				if !slices.Contains(types, t) {
					types = append(types, t)
				}
			}
		}
	}
	first, err := p.events.slice(ctx, agent.UserID, after, types)
	if err != nil {
		return eventsSlice{}, err
	}
	wait := min(max(waitSeconds, 0), maxWaitSeconds)
	if len(first.events) > 0 || first.gap || wait == 0 {
		return first, nil
	}

	w := p.signals.park(agent.ConnectionID, agent.UserID)
	defer p.signals.drop(w)
	empty := eventsSlice{nextCursor: after}
	// An append that committed between the first read and parking woke nobody.
	again, err := p.events.slice(ctx, agent.UserID, after, types)
	if err != nil {
		return eventsSlice{}, err
	}
	if len(again.events) > 0 || again.gap {
		return again, nil
	}

	deadline := time.NewTimer(time.Duration(wait) * time.Second)
	defer deadline.Stop()
	recheck := p.recheck
	if recheck <= 0 {
		recheck = defaultRecheck
	}
	ticker := time.NewTicker(recheck)
	defer ticker.Stop()
	var interrupted <-chan struct{}
	if p.interrupts != nil {
		interrupted = p.interrupts()
	}
	// Only the sequence covered by the page is known to have been read. Sampling
	// it again here can skip a remote commit that sent no wake to this process.
	seen := again.nextCursor
	for {
		select {
		case superseded := <-w.done:
			if superseded {
				return empty, nil
			}
			return p.events.slice(ctx, agent.UserID, after, types)
		case <-deadline.C:
			return p.events.slice(ctx, agent.UserID, after, types)
		case <-interrupted:
			return empty, nil
		case <-ctx.Done():
			return eventsSlice{}, ctx.Err()
		case <-ticker.C:
			last, err := p.lastSeq(ctx, agent)
			if err != nil {
				return eventsSlice{}, err
			}
			if last != seen {
				next, err := p.events.slice(ctx, agent.UserID, after, types)
				if err != nil || len(next.events) > 0 || next.gap {
					return next, err
				}
				seen = next.nextCursor
			}
		}
	}
}

func (p *poller) lastSeq(ctx context.Context, agent *auth.Connection) (int64, error) {
	var last int64
	err := p.db.InReadTx(ctx, func(ctx context.Context) error {
		var err error
		last, err = p.store.lastSeq(ctx, agent.UserID)
		return err
	})
	return last, err
}
