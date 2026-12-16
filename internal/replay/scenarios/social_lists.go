package scenarios

import (
	"fmt"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// The order of the friend lists after retries, and what the ID token upload and consent record about the client.
// ISU numbers from the social range.
const (
	isuOrdHub = 320161
	isuOrdP1  = 320162
	isuOrdP2  = 320163
	isuOrdP3  = 320164
	isuOrdP4  = 320165
	isuOrdP5  = 320166

	isuCliUser = 320171

	isuAdmViewer = 320181
)

func init() {
	replay.Register(
		replay.Scenario{Name: "social/list-order", Run: socialListOrder},
		replay.Scenario{Name: "social/sign-in-clients", Run: socialSignInClients},
		replay.Scenario{Name: "social/z-admin-views", Run: socialAdminViews},
	)
}

// socialListOrder: friends are listed by when the friendship was accepted, requests by when they were sent, newest
// first. Whether a retry moves a row is visible only in that order.
func socialListOrder(s *replay.S) {
	hub := s.User(isuOrdHub)
	hub.Enroll()
	ps := make([]*replay.Actor, 0, 5)
	for _, isu := range []int{isuOrdP1, isuOrdP2, isuOrdP3, isuOrdP4, isuOrdP5} {
		p := s.User(isu)
		p.Enroll()
		ps = append(ps, p)
	}
	p1, p2, p3, p4, p5 := ps[0], ps[1], ps[2], ps[3], ps[4]

	act(s, "hub asks p1", hub, isuOrdP1, "request", 200)
	act(s, "hub asks p2", hub, isuOrdP2, "request", 200)
	act(s, "hub asks p3", hub, isuOrdP3, "request", 200)
	act(s, "p4 asks hub", p4, isuOrdHub, "request", 200)
	act(s, "p5 asks hub", p5, isuOrdHub, "request", 200)
	lists(s, "hub with five requests", hub)
	act(s, "hub asks p1 again", hub, isuOrdP1, "request", 200)
	act(s, "p4 asks hub again", p4, isuOrdHub, "request", 200)
	lists(s, "hub after the retries", hub)

	act(s, "p2 accepts", p2, isuOrdHub, "accept", 200)
	act(s, "p1 accepts", p1, isuOrdHub, "accept", 200)
	act(s, "hub accepts p5", hub, isuOrdP5, "accept", 200)
	act(s, "hub crosses p4", hub, isuOrdP4, "request", 200)
	lists(s, "hub with four friends", hub)
	act(s, "p2 accepts again", p2, isuOrdHub, "accept", 200)
	act(s, "hub asks p1 once more", hub, isuOrdP1, "request", 200)
	act(s, "p5 asks hub (friends)", p5, isuOrdHub, "request", 200)
	lists(s, "hub after the friends' retries", hub)
	s.Step("hub's friends seen by p3", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d/friends", isuOrdHub), Auth: p3.Bearer(), Want: 200})
	s.Step("hub's friends seen by p1", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d/friends", isuOrdHub), Auth: p1.Bearer(), Want: 200})
	act(s, "p3 rejects", p3, isuOrdHub, "reject", 200)
	act(s, "hub asks p3 anew", hub, isuOrdP3, "request", 200)
	act(s, "p1 removes hub", p1, isuOrdHub, "remove", 200)
	act(s, "p1 asks hub", p1, isuOrdHub, "request", 200)
	lists(s, "hub at the end", hub)
	lists(s, "p1 at the end", p1)
	s.Step("lookup of everybody by p5", replay.Req{Method: "POST", Path: "/api/users/lookup", Auth: p5.Bearer(), Want: 200,
		JSON: map[string]any{"isus": []int{isuOrdP5, isuOrdP4, isuOrdP3, isuOrdP2, isuOrdP1, isuOrdHub}}})
}

// socialSignInClients: X-Client of the ID token upload (the install and its ITMO.ID session), consent versions, and
// the profile reads of a user whose ID token changes sid.
func socialSignInClients(s *replay.S) {
	u := s.User(isuCliUser)
	b := u.Bearer()
	s.Step("consent with an extra field", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: b, Want: 200,
		JSON: map[string]any{"version": 3, "accepted": true}})
	s.Step("consent version lower than stored", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: b,
		JSON: map[string]any{"version": 1}})
	s.Step("consent negative", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: b, JSON: map[string]any{"version": -1}})
	s.Step("consent huge", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: b, Body: `{"version":99999999999}`})
	s.Step("consent fraction", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: b, Body: `{"version":2.5}`})
	s.Step("consent empty object", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: b, Body: `{}`})
	s.Step("consent null", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: b, Body: `{"version":null}`})

	const install1 = "kind=android; version=2.3.9; install=0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	const install2 = "kind=ios; version=2.3.8; channel=testflight; install=1a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	upload := func(label, client string, sid string) {
		h := map[string]string{}
		if client != "" {
			h["X-Client"] = client
		}
		s.Step("id-token: "+label, replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: b, Header: h, Want: 200,
			JSON: map[string]any{"idToken": u.IDToken(func(c map[string]any) {
				if sid != "" {
					c["sid"] = sid
				}
			})}})
	}
	upload("first install", install1, "")
	upload("first install, a new session", install1, "replay-sid-320171-b")
	upload("second install", install2, "replay-sid-320171-c")
	upload("no X-Client", "", "replay-sid-320171-d")
	upload("an X-Client without install", "kind=android; version=2.3.9", "replay-sid-320171-e")
	upload("an X-Client of an unknown kind", "kind=fridge; version=1; install=2a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d", "replay-sid-320171-f")
	upload("an upper-case install id", "kind=android; version=2.3.9; install=0A1B2C3D-4E5F-4A6B-8C7D-9E0F1A2B3C4D", "replay-sid-320171-g")
	upload("an ID token without sid", install2, "")
	s.Step("id-token: sid removed", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: b, Want: 200,
		Header: map[string]string{"X-Client": install2},
		JSON:   map[string]any{"idToken": u.IDToken(func(c map[string]any) { delete(c, "sid") })}})
	s.Step("devices with the installs", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: b, Want: 200})
	s.Step("data after the uploads", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: b, Want: 200,
		Header: map[string]string{"X-Client": install1, "X-App-Version": "2.3.9 (239); android; github"}})
}

// socialAdminViews reads what the admin pages make of the friendships, active weeks and sign-ins the other social
// scenarios left (it runs last of them by name; run alone, it sees only its own). The friend usage and audience
// counters are compared as the admin sees them.
func socialAdminViews(s *replay.S) {
	admin := s.User(isuAdmViewer)
	admin.Enroll()
	admin.GrantRole("ADMIN")
	b := admin.Bearer()
	s.Step("friends graph", replay.Req{Method: "GET", Path: "/api/admin/friends/graph", Auth: b, Want: 200})
	s.Step("feature use today", replay.Req{Method: "GET", Path: "/api/admin/stats/features", Auth: b, Want: 200})
	s.Step("audience today", replay.Req{Method: "GET", Path: "/api/admin/stats/audience", Auth: b, Want: 200})
	s.Step("dashboard", replay.Req{Method: "GET", Path: "/api/admin/dashboard", Auth: b, Want: 200})
	s.Step("a user with friends and requests", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/admin/users/%d", isuOrdHub), Auth: b})
	s.Step("users of the social range", replay.Req{Method: "GET", Path: "/api/admin/users?query=3201&size=50", Auth: b, Want: 200})
}
