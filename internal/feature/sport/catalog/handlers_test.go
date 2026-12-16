package catalog

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	viewerISU = 100001
	friendISU = 100002
)

// fakeAPI answers SportController with the contract samples and records the calls, as the Kotlin contract test
// mocked UserSportLessonService.
type fakeAPI struct {
	calls   []string
	user    wire.UserSportBookingsResponse
	friends wire.FriendsSportBookingsResponse
	err     error
}

func (f *fakeAPI) syncLessons(_ context.Context, u uuid.UUID, ids []int64) error {
	f.calls = append(f.calls, fmt.Sprint("syncLessons ", u, " ", ids))
	return f.err
}

func (f *fakeAPI) userBookings(_ context.Context, u uuid.UUID, isu int) (wire.UserSportBookingsResponse, error) {
	f.calls = append(f.calls, fmt.Sprint("userBookings ", u, " ", isu))
	return f.user, f.err
}

func (f *fakeAPI) friendsBookings(_ context.Context, u uuid.UUID) (wire.FriendsSportBookingsResponse, error) {
	f.calls = append(f.calls, fmt.Sprint("friendsBookings ", u))
	return f.friends, f.err
}

func fakeServer(t *testing.T, f *fakeAPI) (*apitest.Server, uuid.UUID) {
	t.Helper()
	s := apitest.New(t, &Module{api: f})
	return s, s.Enroll(viewerISU)
}

// TestGolden serves the three routes with the contract samples, compares the answers with their fixtures and the
// arguments the service got with the Kotlin contract test's.
func TestGolden(t *testing.T) {
	for _, c := range []struct {
		name, method, path, request, fixture, call string
		setup                                      func(t *testing.T, f *fakeAPI, file string)
	}{
		{name: "syncSportLessons", method: "POST", path: "/api/sport/sign/sync", request: "requests/SportLessonIds.json",
			fixture: "http/sport/syncSportLessons.json", call: "syncLessons %s [9001 9002]"},
		{name: "userSportBookings", method: "GET", path: fmt.Sprintf("/api/sport/users/%d/bookings", friendISU),
			fixture: "http/sport/userSportBookings.json", call: fmt.Sprintf("userBookings %%s %d", friendISU),
			setup: func(t *testing.T, f *fakeAPI, file string) {
				f.user = contract.RoundTripHTTP[wire.UserSportBookingsResponse](t, file)
			}},
		{name: "friendsSportBookings", method: "GET", path: "/api/sport/friends/sport-bookings",
			fixture: "http/sport/friendsSportBookings.json", call: "friendsBookings %s",
			setup: func(t *testing.T, f *fakeAPI, file string) {
				f.friends = contract.RoundTripHTTP[wire.FriendsSportBookingsResponse](t, file)
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeAPI{}
			if c.setup != nil {
				c.setup(t, f, c.fixture)
			} else {
				contract.RoundTripHTTP[string](t, c.fixture)
			}
			s, viewer := fakeServer(t, f)
			var body any
			if c.request != "" {
				body = contract.Read(t, c.request)
			}
			res := s.Do(t, c.method, c.path, body, apitest.Bearer(viewerISU))
			if res.Status != http.StatusOK {
				t.Fatalf("%d %s", res.Status, res.Body)
			}
			if err := contract.Equal(contract.Read(t, c.fixture), res.Body); err != nil {
				t.Fatal(err)
			}
			if want := fmt.Sprintf(c.call, viewer); len(f.calls) != 1 || f.calls[0] != want {
				t.Fatalf("calls %q, want %q", f.calls, want)
			}
		})
	}
	contract.Request[[]int64](t, "requests/SportLessonIds.json")
}

var moduleRoutes = []struct{ method, path, body string }{
	{"POST", "/api/sport/sign/sync", `[1]`},
	{"GET", "/api/sport/users/100002/bookings", ""},
	{"GET", "/api/sport/friends/sport-bookings", ""},
}

func body(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Every route needs a credential: without one it is 401 before the service; an unenrolled bearer is 403.
func TestSecurityAnonymousAndUnenrolled(t *testing.T) {
	for _, r := range moduleRoutes {
		t.Run(r.method+" "+r.path, func(t *testing.T) {
			f := &fakeAPI{}
			s, _ := fakeServer(t, f)
			res := s.Do(t, r.method, r.path, body(r.body))
			if res.Status != http.StatusUnauthorized || res.ErrorCode(t) != "unauthorized" {
				t.Fatalf("anonymous: %d %s", res.Status, res.Body)
			}
			res = s.Do(t, r.method, r.path, body(r.body), apitest.Bearer(100999))
			if res.Status != http.StatusForbidden {
				t.Fatalf("unenrolled: %d %s", res.Status, res.Body)
			}
			if len(f.calls) != 0 {
				t.Fatalf("service reached: %q", f.calls)
			}
		})
	}
}

// An authenticated user reaches the friends' bookings (SportControllerSecurityTest); a connection the route policy
// denies does not, one it allows acts as its owner.
func TestSecurityConnections(t *testing.T) {
	f := &fakeAPI{friends: wire.FriendsSportBookingsResponse{Bookings: []wire.FriendSportBooking{}}}
	s, viewer := fakeServer(t, f)
	res := s.Do(t, "GET", "/api/sport/friends/sport-bookings", nil, apitest.Bearer(viewerISU))
	if res.Status != http.StatusOK || f.calls[0] != "friendsBookings "+viewer.String() {
		t.Fatalf("%d %s %q", res.Status, res.Body, f.calls)
	}
	f.calls = nil
	s.Connections.Add(auth.TokenPrefix+"agent", &auth.Connection{UserID: viewer, ConnectionID: uuid.New(), Client: "agent", Name: "nas"})
	s.Connections.Add(auth.TokenPrefix+"web", &auth.Connection{UserID: viewer, ConnectionID: uuid.New(), Client: "web", Name: "browser"})
	for _, r := range moduleRoutes {
		res := s.Do(t, r.method, r.path, body(r.body), apitest.Authorization("Bearer "+auth.TokenPrefix+"agent"))
		if res.Status != http.StatusForbidden {
			t.Fatalf("%s %s denied connection: %d %s", r.method, r.path, res.Status, res.Body)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("service reached: %q", f.calls)
	}
	res = s.Do(t, "POST", "/api/sport/sign/sync", "[]", apitest.Authorization("Bearer "+auth.TokenPrefix+"web"))
	if res.Status != http.StatusOK || len(f.calls) != 1 || f.calls[0] != "syncLessons "+viewer.String()+" []" {
		t.Fatalf("allowed connection: %d %s %q", res.Status, res.Body, f.calls)
	}
}

// Malformed path variables and bodies are refused before the service; service errors keep their status and code.
func TestMalformedRequestsAndErrors(t *testing.T) {
	for _, c := range []struct {
		method, path string
		body         any
		status       int
		code         string
	}{
		{"GET", "/api/sport/users/abc/bookings", nil, 400, "invalid_request"},
		{"GET", "/api/sport/users/99999999999/bookings", nil, 400, "invalid_request"},
		{"POST", "/api/sport/sign/sync", "{", 400, "invalid_request"},
		{"POST", "/api/sport/sign/sync", `{"a":1}`, 400, "invalid_request"},
		{"POST", "/api/sport/sign/sync", `["x"]`, 400, "invalid_request"},
	} {
		t.Run(c.method+" "+c.path, func(t *testing.T) {
			f := &fakeAPI{}
			s, _ := fakeServer(t, f)
			res := s.Do(t, c.method, c.path, c.body, apitest.Bearer(viewerISU))
			if res.Status != c.status || res.ErrorCode(t) != c.code || len(f.calls) != 0 {
				t.Fatalf("%d %s %q", res.Status, res.Body, f.calls)
			}
		})
	}
	f := &fakeAPI{err: apierr.PermissionDeniedf("Sport activity is not shared with this user")}
	s, _ := fakeServer(t, f)
	res := s.Do(t, "GET", "/api/sport/users/100002/bookings", nil, apitest.Bearer(viewerISU))
	if res.Status != http.StatusForbidden || res.ErrorCode(t) != "permission_denied" {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
}
