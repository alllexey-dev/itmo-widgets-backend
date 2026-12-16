package social

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// fixtureData is the data of a response fixture decoded as T: the fixtures are synthetic samples, so the routes
// answer them from fake profiles and the test checks what the routes make of them on the wire.
func fixtureData[T any](t *testing.T, file string) T {
	t.Helper()
	var body struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal(contract.Read(t, file), &body); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	return body.Data
}

// profiles is ports.Profiles answering the fixtures and recording the calls.
type profiles struct {
	t     *testing.T
	calls []string
	err   error
}

var actionFixtures = map[ports.ProfileAction]string{
	ports.ProfileActionRequest: "http/friends/sendFriendRequest.json",
	ports.ProfileActionAccept:  "http/friends/acceptFriendRequest.json",
	ports.ProfileActionReject:  "http/friends/rejectFriendRequest.json",
	ports.ProfileActionCancel:  "http/friends/cancelFriendRequest.json",
	ports.ProfileActionRemove:  "http/friends/removeFriend.json",
}

func (p *profiles) Act(_ context.Context, viewer uuid.UUID, isu int, action ports.ProfileAction) (wire.UserProfile, error) {
	p.calls = append(p.calls, fmt.Sprintf("Act %s %d %s", viewer, isu, action))
	if p.err != nil {
		return wire.UserProfile{}, p.err
	}
	return fixtureData[wire.UserProfile](p.t, actionFixtures[action]), nil
}

func (p *profiles) list(name string, viewer uuid.UUID, file string) ([]wire.UserProfile, error) {
	p.calls = append(p.calls, fmt.Sprintf("%s %s", name, viewer))
	return fixtureData[[]wire.UserProfile](p.t, file), p.err
}

func (p *profiles) Friends(_ context.Context, viewer uuid.UUID) ([]wire.UserProfile, error) {
	return p.list("Friends", viewer, "http/friends/friends.json")
}

func (p *profiles) Incoming(_ context.Context, viewer uuid.UUID) ([]wire.UserProfile, error) {
	return p.list("Incoming", viewer, "http/friends/incomingFriendRequests.json")
}

func (p *profiles) Outgoing(_ context.Context, viewer uuid.UUID) ([]wire.UserProfile, error) {
	return p.list("Outgoing", viewer, "http/friends/outgoingFriendRequests.json")
}

func serve(t *testing.T) (*apitest.Server, *profiles, uuid.UUID) {
	t.Helper()
	p := &profiles{t: t}
	m := New(Deps{Clock: clock.Default(), Counters: metrics.NewDailyCounters(clock.Default()), Profiles: p})
	s := apitest.New(t, m)
	return s, p, s.Enroll(100001)
}

func TestGolden(t *testing.T) {
	s, p, viewer := serve(t)
	cases := []struct {
		file, method, path, call string
	}{
		{"http/friends/sendFriendRequest.json", http.MethodPost, "/api/friends/100002/request", "Act %s 100002 REQUEST"},
		{"http/friends/acceptFriendRequest.json", http.MethodPost, "/api/friends/100002/accept", "Act %s 100002 ACCEPT"},
		{"http/friends/rejectFriendRequest.json", http.MethodPost, "/api/friends/100002/reject", "Act %s 100002 REJECT"},
		{"http/friends/cancelFriendRequest.json", http.MethodPost, "/api/friends/100002/cancel", "Act %s 100002 CANCEL"},
		{"http/friends/removeFriend.json", http.MethodDelete, "/api/friends/100002", "Act %s 100002 REMOVE"},
		{"http/friends/friends.json", http.MethodGet, "/api/friends", "Friends %s"},
		{"http/friends/incomingFriendRequests.json", http.MethodGet, "/api/friends/requests/incoming", "Incoming %s"},
		{"http/friends/outgoingFriendRequests.json", http.MethodGet, "/api/friends/requests/outgoing", "Outgoing %s"},
	}
	for _, c := range cases {
		p.calls = nil
		res := s.Do(t, c.method, c.path, nil, apitest.Bearer(100001))
		if res.Status != http.StatusOK {
			t.Fatalf("%s: %d %s", c.file, res.Status, res.Body)
		}
		if err := contract.Equal(contract.Read(t, c.file), res.Body); err != nil {
			t.Errorf("%s: %v", c.file, err)
		}
		if len(p.calls) != 1 || p.calls[0] != fmt.Sprintf(c.call, viewer) {
			t.Errorf("%s: %v", c.file, p.calls)
		}
	}
}

func TestActionsPassTheServiceErrorsAndReadTheISUFromThePath(t *testing.T) {
	s, p, _ := serve(t)
	p.err = apierr.BusinessRulef("No incoming friend request")
	res := s.Do(t, http.MethodPost, "/api/friends/100002/accept", nil, apitest.Bearer(100001))
	if res.Status != http.StatusConflict || res.ErrorCode(t) != string(apierr.BusinessRule) {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	p.calls = nil
	for _, path := range []string{"/api/friends/abc/request", "/api/friends/2147483648/request"} {
		if res := s.Do(t, http.MethodPost, path, nil, apitest.Bearer(100001)); res.Status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", path, res.Status, res.Body)
		}
	}
	// The pair's own rules (0, negative, self) are social's: the route hands every integer on.
	s.Do(t, http.MethodPost, "/api/friends/0/request", nil, apitest.Bearer(100001))
	if len(p.calls) != 1 {
		t.Fatalf("%v", p.calls)
	}
}

func TestSecurity(t *testing.T) {
	s, p, viewer := serve(t)
	s.Users.Add(100003)
	s.Connections.Add("iwc_web", &auth.Connection{UserID: viewer, ConnectionID: uuid.New(), Client: "web"})
	cases := []struct {
		name         string
		method, path string
		with         []apitest.With
		status       int
		code         apierr.Code
	}{
		{"anonymous friends", http.MethodGet, "/api/friends", nil, 401, apierr.Unauthorized},
		{"anonymous incoming", http.MethodGet, "/api/friends/requests/incoming", nil, 401, apierr.Unauthorized},
		{"anonymous outgoing", http.MethodGet, "/api/friends/requests/outgoing", nil, 401, apierr.Unauthorized},
		{"anonymous request", http.MethodPost, "/api/friends/100002/request", nil, 401, apierr.Unauthorized},
		{"anonymous accept", http.MethodPost, "/api/friends/100002/accept", nil, 401, apierr.Unauthorized},
		{"anonymous reject", http.MethodPost, "/api/friends/100002/reject", nil, 401, apierr.Unauthorized},
		{"anonymous cancel", http.MethodPost, "/api/friends/100002/cancel", nil, 401, apierr.Unauthorized},
		{"anonymous remove", http.MethodDelete, "/api/friends/100002", nil, 401, apierr.Unauthorized},
		{"broken bearer", http.MethodGet, "/api/friends", []apitest.With{apitest.Authorization("Bearer broken")}, 401, apierr.Unauthorized},
		{"not enrolled", http.MethodPost, "/api/friends/100002/request", []apitest.With{apitest.Bearer(100003)}, 403, apierr.NotEnrolled},
		{"enrolled", http.MethodGet, "/api/friends", []apitest.With{apitest.Bearer(100001)}, 200, ""},
		{"web connection", http.MethodGet, "/api/friends", []apitest.With{apitest.Authorization("Bearer iwc_web")}, 200, ""},
		// The removed legacy routes are gone: their paths only meet the methods of DELETE /api/friends/{isu}.
		{"legacy add", http.MethodPost, "/api/friends/add", []apitest.With{apitest.Bearer(100001)}, 405, apierr.InvalidRequest},
		{"legacy get", http.MethodGet, "/api/friends/get", []apitest.With{apitest.Bearer(100001)}, 405, apierr.InvalidRequest},
	}
	for _, c := range cases {
		p.calls = nil
		res := s.Do(t, c.method, c.path, nil, c.with...)
		if res.Status != c.status || res.ErrorCode(t) != string(c.code) {
			t.Errorf("%s: %d %s", c.name, res.Status, res.Body)
		}
		if c.status/100 == 4 && len(p.calls) != 0 {
			t.Errorf("%s: reached the service: %v", c.name, p.calls)
		}
	}
}
