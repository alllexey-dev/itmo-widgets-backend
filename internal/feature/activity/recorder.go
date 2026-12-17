package activity

import (
	"context"
	"log/slog"
	"net/http"
	"sync"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// maxTracked bounds the accounts remembered for the current week: about 4 MB of ids, far above the accounts active in
// one week.
const maxTracked = 50_000

// Recorder records stats_user_active_weeks: one row per account and Moscow calendar week in which it made an
// authenticated request. It remembers the accounts already recorded for the current week only, so a request reaches
// the database once per account and week: the first one inserts the row, the rest end at the in-memory check. A new
// week starts with the accounts the table already holds for it, so a restart writes nothing twice; the week before is
// forgotten.
type Recorder struct {
	weeks weekStore
	clock clock.Clock

	mu      sync.Mutex
	current *recorded
}

// weekStore is the part of the store the recorder writes; a test counts the calls instead.
type weekStore interface {
	recordWeek(ctx context.Context, userID uuid.UUID, w jsonx.LocalDate) (bool, error)
	usersIn(ctx context.Context, w jsonx.LocalDate) ([]uuid.UUID, error)
}

type recorded struct {
	week  jsonx.LocalDate
	users map[uuid.UUID]struct{}
}

// Record records the week of the clock for userID.
func (r *Recorder) Record(ctx context.Context, userID uuid.UUID) error {
	w := weekOf(r.clock.Now())
	known, err := r.recordedIn(ctx, w)
	if err != nil {
		return err
	}
	if known == nil {
		// A request that read the clock just before a new week began, after another one started it.
		_, err := r.weeks.recordWeek(ctx, userID, w)
		return err
	}
	r.mu.Lock()
	_, seen := known.users[userID]
	r.mu.Unlock()
	if seen {
		return nil
	}
	if _, err := r.weeks.recordWeek(ctx, userID, w); err != nil {
		return err
	}
	// Only after the write, so a failed one is retried; dropping the set costs one no-op write per active account.
	r.mu.Lock()
	if len(known.users) >= maxTracked {
		clear(known.users)
	}
	known.users[userID] = struct{}{}
	r.mu.Unlock()
	return nil
}

// recordedIn is the accounts recorded for w, loaded when w becomes the current week; nil for a week already past.
func (r *Recorder) recordedIn(ctx context.Context, w jsonx.LocalDate) (*recorded, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.current; c != nil && !c.week.Before(w) {
		if c.week == w {
			return c, nil
		}
		return nil, nil
	}
	ids, err := r.weeks.usersIn(ctx, w)
	if err != nil {
		return nil, err
	}
	users := make(map[uuid.UUID]struct{}, len(ids))
	for _, id := range ids {
		users[id] = struct{}{}
	}
	r.current = &recorded{week: w, users: users}
	return r.current, nil
}

// hook records the activity week of every authenticated request, whatever the credential (ITMO.ID bearer, connection
// token or iw_client cookie) and whether or not the client sends X-Client. Anonymous requests are not recorded and a
// failure never fails the request.
func (r *Recorder) hook(log *slog.Logger) httpx.Hook {
	return func(req *http.Request) {
		p := auth.From(req.Context())
		if p == nil {
			return
		}
		if err := r.Record(req.Context(), p.UserID); err != nil {
			log.Warn("Activity week not recorded", "cause", apierr.Describe(err))
		}
	}
}
