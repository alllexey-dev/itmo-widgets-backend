package connections

import (
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The recorder the app hands to httpx.Count is the one that leaves these answers untimed.
var _ httpx.UntimedObserver = (*metrics.HTTPRecorder)(nil)

type untimedObserver struct {
	mu            sync.Mutex
	timed, untime []int
}

func (o *untimedObserver) Observe(_, _ string, status int, _ time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.timed = append(o.timed, status)
}

func (o *untimedObserver) ObserveUntimed(_, _ string, status int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.untime = append(o.untime, status)
}

// Kotlin answers the long poll with a DeferredResult once the handler took it, and its stats_daily counts those
// answers but never times them; a bad after or itmo fails before that and is timed like any answer.
func TestEventsAnswersAreCountedUntimed(t *testing.T) {
	h := newHarness(t)
	token, _ := h.connect(h.user(), wire.ClientTypeAgent, wire.ConnectionScopeSport)
	s := apitest.NewWith(t, apitest.Options{Resolver: h.m.Resolver(), Sessions: h.m.Sessions()}, h.m)
	obs := &untimedObserver{}
	handler := httpx.Count(obs, s.Router.Match, nil)(s.Handler())
	get := func(target string) int {
		req := httptest.NewRequest("GET", target, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}
	for target, want := range map[string]int{
		"/api/client/events?wait=0":        200,
		"/api/client/events?after=-1":      400,
		"/api/client/events?itmo=maybe":    400,
		"/api/client/events?after=nothing": 400,
		"/api/client/me":                   200,
	} {
		if got := get(target); got != want {
			t.Fatalf("%s: %d, want %d", target, got, want)
		}
	}
	slices.Sort(obs.timed)
	if !slices.Equal(obs.untime, []int{200}) || !slices.Equal(obs.timed, []int{200, 400, 400, 400}) {
		t.Fatalf("untimed %v, timed %v", obs.untime, obs.timed)
	}
}
