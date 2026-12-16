package app

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

// parkPoll parks a long-poll of a connected agent (25 s) and returns the channel of its answer.
func parkPoll(t *testing.T, p *process) <-chan reply {
	t.Helper()
	user := enroll(t, p.d, ownerISU)
	token, hash := connectionToken("p")
	exec(t, p.d, `INSERT INTO connections (id, user_id, client, name, scopes, token_hash, created_at, approved_at)
		VALUES ($1, $2, 'AGENT', 'Synthetic agent', 'friends:read', $3, now(), now())`, uuid.New(), user, hash)
	auth := "Authorization: Bearer " + token
	p.http.do("GET", "/api/client/events?after=0&wait=0", "", auth).expect(t, "first poll", 200, "")
	answer := make(chan reply, 1)
	go func() { answer <- p.http.do("GET", "/api/client/events?after=0&wait=25", "", auth) }()
	time.Sleep(300 * time.Millisecond) // parked
	select {
	case r := <-answer:
		t.Fatalf("the poll answered before it was interrupted: %d %s", r.status, r.body)
	default:
	}
	return answer
}

func answered(t *testing.T, answer <-chan reply, within time.Duration) reply {
	t.Helper()
	select {
	case r := <-answer:
		return r
	case <-time.After(within):
		t.Fatalf("the parked poll did not answer within %s", within)
		return reply{}
	}
}

// The shutdown ends a parked long-poll at once instead of holding the drain until its 25 s are up.
func TestShutdownEndsParkedPolls(t *testing.T) {
	p := startProcess(t, newOutside(t), pgtest.URL(t), nil)
	answer := parkPoll(t, p)
	begun := time.Now()
	if err := p.stop(t); err != nil {
		t.Fatal(err)
	}
	if r := answered(t, answer, time.Second); r.status != 200 {
		t.Fatalf("poll %d %s", r.status, r.body)
	}
	if took := time.Since(begun); took > 1500*time.Millisecond {
		t.Fatalf("the shutdown took %s", took)
	}
}

// Losing the lease ends a parked long-poll: the agent polls again and the entry routes it to the active instance.
// Becoming active again opens a new term, in which polls park again.
func TestLosingTheLeaseEndsParkedPolls(t *testing.T) {
	url := pgtest.URL(t)
	p := startProcess(t, newOutside(t), url, nil)
	answer := parkPoll(t, p)
	// Another holder takes the lease for a moment.
	exec(t, p.d, `UPDATE job_leader SET holder = 'synthetic-other', expires_at = now() + interval '1 second'`)
	if r := answered(t, answer, 3*time.Second); r.status != 200 {
		t.Fatalf("poll %d %s", r.status, r.body)
	}
	eventually(t, 10*time.Second, "active again", isStatus(t, p.url+"/api/health", 200))
	if holder := queryText(t, p.d, "SELECT holder FROM job_leader"); holder != p.Lease().Holder() {
		t.Fatalf("holder %s", holder)
	}
	auth := "Authorization: Bearer " + func() string { tok, _ := connectionToken("p"); return tok }()
	again := make(chan reply, 1)
	go func() { again <- p.http.do("GET", "/api/client/events?after=0&wait=2", "", auth) }()
	select {
	case r := <-again:
		t.Fatalf("a poll of the new term answered at once: %d %s", r.status, r.body)
	case <-time.After(1 * time.Second):
	}
	answered(t, again, 5*time.Second)
}
