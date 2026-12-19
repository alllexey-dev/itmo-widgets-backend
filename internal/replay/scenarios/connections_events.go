package scenarios

import (
	"fmt"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// The agent's long poll (docs/contracts/connections.md#events), the limits per user, client and address, and the
// pairing expiry job. Made-up ISU numbers of this file: 320260-320279.
const (
	isuClientsEvOwner   = 320260
	isuClientsEvFriend  = 320261
	isuClientsEvFriend2 = 320262
	isuClientsLimUser   = 320265
	isuClientsLimCap    = 320266
	isuClientsJobUser   = 320270
)

func init() {
	replay.Register(
		replay.Scenario{Name: "connections/events", Run: connectionsEvents},
		replay.Scenario{Name: "connections/limits", Run: connectionsLimits},
		replay.Scenario{Name: "connections/pairing-expiry-job", Run: connectionsExpiryJob},
	)
}

// connectionsTookBetween fails the scenario when a side answered a step faster than minMs (a poll that should have waited) or
// slower than maxMs (a poll that should have returned early).
func connectionsTookBetween(s *replay.S, r *replay.Result, minMs, maxMs float64) {
	for _, side := range replay.Sides {
		if ms := r.Ms(side); ms < minMs || ms > maxMs {
			s.Failf("%s: %s took %.0f ms, expected %.0f-%.0f", r.Step.Name, side, ms, minMs, maxMs)
		}
	}
}

// The archive copied friendship pushes to agents; Go no longer does. Seed
// matching history on both sides, without masking any response or database diff.
const historicalEventSQL = `WITH advanced AS (
	INSERT INTO connection_users (user_id,last_event_seq) SELECT id,1 FROM users WHERE isu=$1
	ON CONFLICT (user_id) DO UPDATE SET last_event_seq=connection_users.last_event_seq+1
	RETURNING user_id,last_event_seq
)
INSERT INTO connection_events(user_id,seq,dedup_key,type,payload,created_at,expires_at)
SELECT user_id,last_event_seq,$2,$3,$4::jsonb,$5::timestamptz,$5::timestamptz+interval '1 hour' FROM advanced`

func historicalFriendRequest(s *replay.S, owner, actor int) {
	at := time.Now().UTC().Truncate(time.Second)
	s.SeedSQL(historicalEventSQL, owner, fmt.Sprintf("friend:REQUEST_RECEIVED:%d:%d", actor, at.Unix()),
		"FRIENDSHIP_EVENT_PAYLOAD", fmt.Sprintf(`{"event":"REQUEST_RECEIVED","user":{"isu":%d,"name":"Synthetic",
		"groups":[],"capabilities":{"canViewSchedule":false,"canViewSport":false,"canViewFriends":false}},
		"occurredAt":"%s"}`, actor, at.Format(time.RFC3339)), at)
}

func connectionsEvents(s *replay.S) {
	owner, friend, friend2 := s.User(isuClientsEvOwner), s.User(isuClientsEvFriend), s.User(isuClientsEvFriend2)
	owner.Enroll()
	friend.Enroll()
	friend2.Enroll()
	agent := owner.ConnectAgent("ev", []string{"sport", "friends:read"})
	ev := "/api/client/events"

	s.Step("first poll: empty, a heartbeat", replay.Req{Method: "GET", Path: ev + "?itmo=ok", Auth: agent, Want: 200})
	s.Step("devices: the agent is live", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: owner.Bearer(), Want: 200})
	// The outstanding request and its pre-upgrade event predate the change.
	s.SeedSQL(`INSERT INTO friendships(id,requester_id,addressee_id,status,created_at)
		SELECT gen_random_uuid(),f.id,o.id,'PENDING',now() FROM users f, users o WHERE f.isu=$1 AND o.isu=$2`,
		isuClientsEvFriend, isuClientsEvOwner)
	historicalFriendRequest(s, isuClientsEvOwner, isuClientsEvFriend)
	history := s.Step("the historical friend request", replay.Req{Method: "GET", Path: ev + "?wait=5", Auth: agent, Want: 200}).Capture("ev.cursor", "data.nextCursor")
	for _, side := range replay.Sides {
		if history.Str(side, "data.events.0.payload.event") != "REQUEST_RECEIVED" || history.Str(side, "data.nextCursor") != "1" {
			s.Failf("%s: missing historical friendship event", side)
		}
	}
	s.Step("the same event again from 0", replay.Req{Method: "GET", Path: ev + "?after=0&wait=5", Auth: agent, Want: 200})
	r := s.Step("nothing after the cursor: waits 1 s", replay.Req{Method: "GET", Path: ev + "?after={{ev.cursor}}&wait=1", Auth: agent, Want: 200})
	connectionsTookBetween(s, r, 900, 4000)
	s.Step("a cursor ahead of the stream: gap", replay.Req{Method: "GET", Path: ev + "?after=999&wait=5", Auth: agent, Want: 200})

	// A second poll of the same agent ends the waiting one with an empty page.
	first, second := s.Overlapping("a long poll", replay.Req{Method: "GET", Path: ev + "?after={{ev.cursor}}&wait=8", Auth: agent, Want: 200},
		1500*time.Millisecond, "a second poll supersedes it", replay.Req{Method: "GET", Path: ev + "?after={{ev.cursor}}&wait=2", Auth: agent, Want: 200})
	connectionsTookBetween(s, first, 1000, 5000)
	connectionsTookBetween(s, second, 1800, 5000)

	// A queued sport event returns immediately. A real append waking an already
	// parked poll is covered by TestAgentOverHTTP, without waiting for a sport job.
	s.SeedSQL(historicalEventSQL, isuClientsEvOwner, "sport-free:11:1", "SPORT_FREE_SIGN_LESSONS_PAYLOAD",
		`{"sportLessons":[]}`, time.Now().UTC().Truncate(time.Second))
	sport := s.Step("next event is a sport attempt", replay.Req{Method: "GET", Path: ev + "?after={{ev.cursor}}&wait=8", Auth: agent, Want: 200})
	connectionsTookBetween(s, sport, 0, 5000)
	for _, side := range replay.Sides {
		if sport.Str(side, "data.events.0.id") != "sport-free:11:1" || sport.Str(side, "data.nextCursor") != "2" {
			s.Failf("%s: missing sport event after the historical cursor", side)
		}
	}

	// Another user's action does not wake the poll: it ends after its wait.
	notWoken, _ := s.Overlapping("a long poll of 3 s", replay.Req{Method: "GET", Path: ev + "?after=2&wait=3", Auth: agent, Want: 200},
		1000*time.Millisecond, "a friend request between two others",
		replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/request", isuClientsEvFriend2), Auth: friend.Bearer(), Want: 200})
	connectionsTookBetween(s, notWoken, 2800, 6000)

	// An event outside the agent's scopes moves the cursor but is not shown.
	s.Step("the owner accepts the first request", replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/accept", isuClientsEvFriend), Auth: owner.Bearer(), Want: 200})
	s.Step("the owner's friends", replay.Req{Method: "GET", Path: "/api/friends", Auth: agent, Want: 200})
	s.Step("narrow the agent to sport", replay.Req{Method: "PUT", Path: "/api/users/me/connections/{{ev.connectionId}}/scopes", Auth: owner.Bearer(),
		JSON: map[string]any{"scopes": []string{"sport"}}, Want: 200})
	s.Step("events of a scope the agent lost", replay.Req{Method: "GET", Path: ev + "?after=0", Auth: agent, Want: 200})
	s.Step("the friend removes the owner", replay.Req{Method: "DELETE", Path: fmt.Sprintf("/api/friends/%d", isuClientsEvOwner), Auth: friend.Bearer(), Want: 200})
	s.Step("events after a removal without the scope", replay.Req{Method: "GET", Path: ev + "?after=0", Auth: agent, Want: 200})
	s.Step("itmo none", replay.Req{Method: "GET", Path: ev + "?itmo=none", Auth: agent, Want: 200})
	s.Step("devices at the end", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: owner.Bearer(), Want: 200})
}

func connectionsLimits(s *replay.S) {
	u := s.User(isuClientsLimUser)
	u.Enroll()
	ub := u.Bearer()

	// 60 requests a minute per agent connection.
	agent := u.ConnectAgent("lim", nil)
	for i := 1; i <= 60; i++ {
		s.Step(fmt.Sprintf("agent request %d", i), replay.Req{Method: "GET", Path: "/api/client/me", Auth: agent, Want: 200})
	}
	s.Step("agent request 61", replay.Req{Method: "GET", Path: "/api/client/me", Auth: agent, Want: 429})
	for i := 1; i <= 120; i++ {
		s.Step(fmt.Sprintf("the poll has its own limit: poll %d", i), replay.Req{Method: "GET", Path: "/api/client/events", Auth: agent, Want: 200})
	}
	s.Step("poll 121", replay.Req{Method: "GET", Path: "/api/client/events", Auth: agent, Want: 429})
	s.Step("status is limited too", replay.Req{Method: "PUT", Path: "/api/client/status", Auth: agent, JSON: map[string]any{"itmo": "ok"}, Want: 429})

	// Renewals: 10 per connection an hour.
	mcp := u.ConnectMCP("limr", nil)
	for i := 1; i <= 10; i++ {
		s.Step(fmt.Sprintf("renewal %d", i), replay.Req{Method: "POST", Path: "/api/client/pair/renew", Auth: mcp, JSON: map[string]any{"keyCommitment": connectionsB64(32)}, Want: 200})
	}
	s.Step("renewal 11", replay.Req{Method: "POST", Path: "/api/client/pair/renew", Auth: mcp, JSON: map[string]any{"keyCommitment": connectionsB64(32)}, Want: 429})
	connectionsReleasePairingBudget(s)

	// Creation: 10 unclaimed challenges per client address in 10 minutes.
	for i := 1; i <= 10; i++ {
		s.Step(fmt.Sprintf("challenge %d", i), replay.Req{Method: "POST", Path: "/api/pair/challenges", Want: 200,
			JSON: map[string]any{"kind": "CONNECT", "client": "web", "name": "Web", "keyCommitment": connectionsB64(32)}})
	}
	s.Step("challenge 11", replay.Req{Method: "POST", Path: "/api/pair/challenges", Want: 429,
		JSON: map[string]any{"kind": "CONNECT", "client": "web", "name": "Web", "keyCommitment": connectionsB64(32)}})
	connectionsReleasePairingBudget(s)

	// Opens: 30 per user in 10 minutes, not_found answers included; the two pairings above opened two.
	for i := 1; i <= 28; i++ {
		s.Step(fmt.Sprintf("open %d", i), replay.Req{Method: "POST", Path: fmt.Sprintf("/api/users/me/pair/ZZZZZZ%02d/open", i), Auth: ub, Want: 404})
	}
	s.Step("open 31", replay.Req{Method: "POST", Path: "/api/users/me/pair/ZZZZZZ29/open", Auth: ub, Want: 429})

	// Approvals: 20 per user an hour.
	for i := 1; i <= 21; i++ {
		s.Step(fmt.Sprintf("approve %d", i), replay.Req{Method: "POST", Path: fmt.Sprintf("/api/users/me/pair/6c0c3f4e-0000-4000-8000-0000000001%02d/approve", i),
			Auth: ub, JSON: map[string]any{}})
	}

	// At most 5 live connections per user and registry entry: the sixth open is refused, a revoked one frees a slot.
	c := s.User(isuClientsLimCap)
	c.Enroll()
	for i := 1; i <= 5; i++ {
		c.ConnectWeb(fmt.Sprintf("cap%d", i))
	}
	connectionsCreateChallenge(s, "cap6", map[string]any{"kind": "CONNECT", "client": "web", "name": "Sixth"}, 200)
	s.Step("open the sixth", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{cap6.code}}/open", Auth: c.Bearer(), Want: 409})
	s.Step("revoke the first", replay.Req{Method: "POST", Path: "/api/users/me/connections/{{cap1.connectionId}}/revoke", Auth: c.Bearer(), Want: 200})
	s.Step("open the sixth again", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{cap6.code}}/open", Auth: c.Bearer(), Want: 200})
	s.Step("devices with five", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: c.Bearer(), Want: 200})
	connectionsReleasePairingBudget(s)
}

// connectionsWaitBoth polls an UPDATE that changes nothing but counts the rows matching a condition, until both databases
// have want of them or the deadline passes; a side that never gets there is a scenario failure.
func connectionsWaitBoth(s *replay.S, what, query string, want int64, deadline time.Duration, args ...any) {
	end := time.Now().Add(deadline)
	for {
		n := s.ExecBoth(query, args...)
		if n[0] == want && n[1] == want {
			return
		}
		if time.Now().After(end) {
			s.Failf("%s: rows kotlin %d, go %d, want %d", what, n[0], n[1], want)
			return
		}
		time.Sleep(2 * time.Second)
	}
}

func connectionsExpiryJob(s *replay.S) {
	u := s.User(isuClientsJobUser)
	u.Enroll()
	ub := u.Bearer()
	// One code nobody opened past its two minutes, one approval past its claim grace.
	connectionsCreateChallenge(s, "jx", map[string]any{"kind": "CONNECT", "client": "web", "name": "Unopened"}, 200)
	connectionsCreateChallenge(s, "jb", map[string]any{"kind": "CONNECT", "client": "agent", "name": "Unclaimed"}, 200)
	s.Step("open the agent's", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{jb.code}}/open", Auth: ub, Want: 200})
	s.Step("approve the agent's", replay.Req{Method: "POST", Path: "/api/users/me/pair/{{jb.challengeId}}/approve", Auth: ub,
		JSON: connectionsAgentApproval(nil), Want: 200})
	s.ExecBoth(`UPDATE connection_pair_challenges SET created_at = $1, expires_at = $2 WHERE id = '{{jx.challengeId}}'`, connectionsAgo(5*time.Minute), connectionsAgo(3*time.Minute))
	s.ExecBoth(`UPDATE connection_pair_challenges SET created_at = $1, expires_at = $2 WHERE id = '{{jb.challengeId}}'`, connectionsAgo(14*time.Minute), connectionsAgo(2*time.Minute))
	connectionsWaitBoth(s, "the unopened code expired", `UPDATE connection_pair_challenges SET status = status WHERE id = '{{jx.challengeId}}' AND status = 'EXPIRED'`, 1, 75*time.Second)
	connectionsWaitBoth(s, "the unclaimed bundle dropped", `UPDATE connection_pair_challenges SET status = status WHERE id = '{{jb.challengeId}}' AND sealed_bundle IS NULL`, 1, 75*time.Second)
	connectionsClaim(s, "jx", "claim the expired code", 404)
	connectionsClaim(s, "jb", "claim past the grace", 404)
	s.Step("devices: the unclaimed approval", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: ub, Want: 200})
	connectionsReleasePairingBudget(s)
}
