package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
)

// audienceTTL is how long one count answers every visitor of the public site.
const audienceTTL = 10 * time.Minute

var errNoAccounts = errors.New("app: nobody counts the accounts")

// Audience is the number of ITMO.Widgets accounts for the public site. The route is anonymous, so visitors never
// cause more than one count per audienceTTL.
type Audience struct {
	count func(ctx context.Context) (int64, error)
	clock clock.Clock

	mu    sync.Mutex
	users int64
	until time.Time
}

// Users is the count, at most audienceTTL old. A failed count is not kept.
func (a *Audience) Users(ctx context.Context) (int64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.clock.Now()
	if now.Before(a.until) {
		return a.users, nil
	}
	if a.count == nil {
		return 0, errNoAccounts
	}
	users, err := a.count(ctx)
	if err != nil {
		return 0, err
	}
	a.users, a.until = users, now.Add(audienceTTL)
	return users, nil
}
