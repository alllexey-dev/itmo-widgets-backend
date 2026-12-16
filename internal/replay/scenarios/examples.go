package scenarios

import (
	"fmt"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Examples of the two shapes most feature scenarios take: several users acting on each other, and a connected
// client with its own credential. The scenario files of the feature areas go further.
//
// Made-up ISU numbers of this file: 3003xx.
const (
	isuExAlice = 300301
	isuExBob   = 300302
	isuExWeb   = 300303
)

func init() {
	replay.Register(
		replay.Scenario{Name: "examples/friend-request", Run: exampleFriendRequest},
		replay.Scenario{Name: "examples/web-cookie", Run: exampleWebCookie},
	)
}

func exampleFriendRequest(s *replay.S) {
	alice, bob := s.User(isuExAlice), s.User(isuExBob)
	alice.Enroll()
	bob.Enroll()
	s.Step("alice asks bob", replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/request", isuExBob), Auth: alice.Bearer(), Want: 200})
	s.Step("bob sees it", replay.Req{Method: "GET", Path: "/api/friends/requests/incoming", Auth: bob.Bearer(), Want: 200})
	s.Step("alice sees hers", replay.Req{Method: "GET", Path: "/api/friends/requests/outgoing", Auth: alice.Bearer(), Want: 200})
	s.Step("alice asks again", replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/request", isuExBob), Auth: alice.Bearer()})
	s.Step("bob accepts", replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/accept", isuExAlice), Auth: bob.Bearer(), Want: 200})
	s.Step("alice's friends", replay.Req{Method: "GET", Path: "/api/friends", Auth: alice.Bearer(), Want: 200})
	s.Step("bob's profile for alice", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d", isuExBob), Auth: alice.Bearer(), Want: 200})
	s.Step("alice removes bob", replay.Req{Method: "DELETE", Path: fmt.Sprintf("/api/friends/%d", isuExBob), Auth: alice.Bearer(), Want: 200})
	s.Step("bob's friends", replay.Req{Method: "GET", Path: "/api/friends", Auth: bob.Bearer(), Want: 200})
}

func exampleWebCookie(s *replay.S) {
	u := s.User(isuExWeb)
	u.Enroll()
	web := u.ConnectWeb("web")
	write := web.WithHeader("X-Web-Request", "1")
	s.Step("me with the cookie", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: web, Want: 200})
	s.Step("client me", replay.Req{Method: "GET", Path: "/api/client/me", Auth: web, Want: 200})
	s.Step("the phone lists the connection", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: u.Bearer(), Want: 200})
	s.Step("write without X-Web-Request", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: web, Want: 403,
		JSON: map[string]any{"scheduleVisibility": "FRIENDS", "sportVisibility": "FRIENDS", "friendsVisibility": "FRIENDS"}})
	s.Step("write with X-Web-Request", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: write, Want: 200,
		JSON: map[string]any{"scheduleVisibility": "FRIENDS", "sportVisibility": "FRIENDS", "friendsVisibility": "FRIENDS"}})
	s.Step("a phone-only route", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: write, Want: 403,
		JSON: map[string]any{"version": 1}})
	s.Step("an admin route", replay.Req{Method: "GET", Path: "/api/admin/dashboard", Auth: web, Want: 403})
	s.Step("the cookie and a bearer: the bearer wins", replay.Req{Method: "GET", Path: "/api/client/me",
		Auth: replay.Auth{Cookie: "iw_client={{web.cookie}}", Authorization: "Bearer " + u.AccessToken(), Label: "cookie and bearer"}})
	s.Step("sign out", replay.Req{Method: "DELETE", Path: "/api/client/self", Auth: write, Want: 200})
	s.Step("the cookie after sign-out", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: web, Want: 401})
}
