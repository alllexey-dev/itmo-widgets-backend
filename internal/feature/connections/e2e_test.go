package connections

import (
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The real module under the chain with its own resolver: a claimed agent token reaches its routes, a parked
// /events poll answers once an event is appended (the Kotlin ClientEventsLongPollTest), and a revoked token is 401.
func TestAgentOverHTTP(t *testing.T) {
	h := newHarness(t)
	phoneID := h.user()
	token, id := h.connect(phoneID, wire.ClientTypeAgent, wire.ConnectionScopeSport)
	s := apitest.NewWith(t, apitest.Options{Resolver: h.m.Resolver(), Sessions: h.m.Sessions()}, h.m)
	agent := apitest.Authorization("Bearer " + token)

	res := s.Do(t, "GET", "/api/client/me", nil, agent)
	wantStatus(t, res, 200, "")
	var me wire.ClientMe
	res.Data(t, &me)
	if me.ISU != h.isuOf(phoneID) || me.Connection.ID != id {
		t.Fatalf("me %s", res.Body)
	}

	started := time.Now()
	res = s.Do(t, "GET", "/api/client/events?after=0&wait=1&itmo=ok", nil, agent)
	wantStatus(t, res, 200, "")
	var page wire.ClientEventsPage
	res.Data(t, &page)
	if len(page.Events) != 0 || page.NextCursor != 0 || time.Since(started) < 900*time.Millisecond {
		t.Fatalf("empty poll %s", res.Body)
	}

	done := make(chan *apitest.Result, 1)
	go func() { done <- s.Do(t, "GET", "/api/client/events?after=0&wait=30&itmo=ok", nil, agent) }()
	h.waitParked(1)
	h.appendSport(phoneID, "sport-free:7:1")
	select {
	case res = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the parked poll did not answer")
	}
	wantStatus(t, res, 200, "")
	res.Data(t, &page)
	if len(page.Events) != 1 || page.Events[0].ID != "sport-free:7:1" || page.NextCursor != 1 {
		t.Fatalf("woken poll %s", res.Body)
	}

	// Another scope's route is denied, then the token goes with its connection.
	wantStatus(t, s.Do(t, "GET", "/api/users/me/devices", nil, agent), 403, "access_denied")
	wantStatus(t, s.Do(t, "DELETE", "/api/client/self", nil, agent), 200, "")
	wantStatus(t, s.Do(t, "GET", "/api/client/me", nil, agent), 401, "")
}
