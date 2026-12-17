package social

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

type operation func(ctx context.Context, viewer, other int) ([]ports.FriendshipNotice, error)

func (f *fixture) operations() map[string]operation {
	return map[string]operation{
		"REQUEST": f.s.SendRequest,
		"ACCEPT":  f.s.AcceptRequest,
		"REJECT":  f.s.RejectRequest,
		"CANCEL":  f.s.CancelRequest,
		"REMOVE":  f.s.RemoveFriend,
	}
}

// put stores the pair in state as seen by first, sent a minute ago.
func (f *fixture) put(t *testing.T, state wire.RelationshipState) {
	t.Helper()
	f.exec(t, `DELETE FROM friendships`)
	created := now.Add(-time.Minute)
	switch state {
	case wire.RelationshipStateIncoming:
		f.exec(t, `INSERT INTO friendships (id, requester_id, addressee_id, status, created_at) VALUES (gen_random_uuid(), $1, $2, 'PENDING', $3)`,
			f.ids[second], f.ids[first], created)
	case wire.RelationshipStateOutgoing:
		f.exec(t, `INSERT INTO friendships (id, requester_id, addressee_id, status, created_at) VALUES (gen_random_uuid(), $1, $2, 'PENDING', $3)`,
			f.ids[first], f.ids[second], created)
	case wire.RelationshipStateFriends:
		f.exec(t, `INSERT INTO friendships (id, requester_id, addressee_id, status, created_at, responded_at) VALUES (gen_random_uuid(), $1, $2, 'ACCEPTED', $3, $4)`,
			f.ids[first], f.ids[second], created, now.Add(-30*time.Second))
	}
}

type row struct {
	id                   string
	createdAt, responded string
}

func (f *fixture) row(t *testing.T) *row {
	t.Helper()
	ctx := context.Background()
	var r row
	var responded *time.Time
	var created time.Time
	err := f.d.Q(ctx).QueryRow(ctx, `SELECT id::text, created_at, responded_at FROM friendships`).Scan(&r.id, &created, &responded)
	if err != nil {
		return nil
	}
	r.createdAt = created.UTC().String()
	if responded != nil {
		r.responded = responded.UTC().String()
	}
	return &r
}

func TestEveryActionRespectsTheStateAndTheRequestDirection(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	for _, c := range []string{
		"NONE,REQUEST,OUTGOING", "OUTGOING,REQUEST,OUTGOING", "INCOMING,REQUEST,FRIENDS", "FRIENDS,REQUEST,FRIENDS",
		"NONE,ACCEPT,CONFLICT", "OUTGOING,ACCEPT,CONFLICT", "INCOMING,ACCEPT,FRIENDS", "FRIENDS,ACCEPT,FRIENDS",
		"NONE,REJECT,NONE", "OUTGOING,REJECT,CONFLICT", "INCOMING,REJECT,NONE", "FRIENDS,REJECT,CONFLICT",
		"NONE,CANCEL,NONE", "OUTGOING,CANCEL,NONE", "INCOMING,CANCEL,CONFLICT", "FRIENDS,CANCEL,CONFLICT",
		"NONE,REMOVE,NONE", "OUTGOING,REMOVE,CONFLICT", "INCOMING,REMOVE,CONFLICT", "FRIENDS,REMOVE,NONE",
	} {
		parts := strings.Split(c, ",")
		state, action, expected := parts[0], parts[1], parts[2]
		f.put(t, wire.RelationshipState(state))
		before := f.row(t)
		op := f.operations()[action]
		notices, err := op(ctx, first, second)
		if expected == "CONFLICT" {
			if apierr.From(err).Code != apierr.BusinessRule {
				t.Fatalf("%s: %v", c, err)
			}
			if f.state(t, first, second) != wire.RelationshipState(state) || fmt.Sprint(f.row(t)) != fmt.Sprint(before) || len(f.counted()) != 0 {
				t.Fatalf("%s: changed", c)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", c, err)
		}
		want := map[string]string{
			"NONE,REQUEST": "REQUESTED", "INCOMING,REQUEST": "ACCEPTED", "INCOMING,ACCEPT": "ACCEPTED",
			"INCOMING,REJECT": "REJECTED", "OUTGOING,CANCEL": "CANCELLED", "FRIENDS,REMOVE": "REMOVED",
		}[state+","+action]
		got := f.counted()
		if (want == "" && len(got) != 0) || (want != "" && (len(got) != 1 || got[want] != 1)) {
			t.Fatalf("%s: counted %v", c, got)
		}
		event := wire.FriendshipEvent("")
		switch {
		case state == "NONE" && action == "REQUEST":
			event = wire.FriendshipEventRequestReceived
		case state == "INCOMING" && (action == "REQUEST" || action == "ACCEPT"):
			event = wire.FriendshipEventRequestAccepted
		}
		if event == "" && len(notices) != 0 {
			t.Fatalf("%s: %+v", c, notices)
		}
		if event != "" && (len(notices) != 1 || notices[0].Event != event || notices[0].RecipientID != f.ids[second] ||
			notices[0].ActorISU != first || !notices[0].OccurredAt.Equal(now)) {
			t.Fatalf("%s: %+v", c, notices)
		}
		if got := f.state(t, first, second); got != wire.RelationshipState(expected) {
			t.Fatalf("%s: %s", c, got)
		}
		if expected == "FRIENDS" {
			r := f.row(t)
			wantResponded := now.UTC().String()
			if state == "FRIENDS" {
				wantResponded = before.responded
			}
			if r.id != before.id || r.responded != wantResponded {
				t.Fatalf("%s: %+v %+v", c, before, r)
			}
			for _, pair := range [][2]int{{first, second}, {second, first}} {
				if ok, _ := f.s.AreFriends(ctx, pair[0], pair[1]); !ok {
					t.Fatalf("%s: not friends", c)
				}
			}
		}
		// A repeated action changes nothing and counts nothing.
		after := fmt.Sprint(f.row(t))
		if again, err := op(ctx, first, second); err != nil || len(again) != 0 || fmt.Sprint(f.row(t)) != after || len(f.counted()) != 0 {
			t.Fatalf("%s: repeated %+v %v", c, again, err)
		}
	}
}

func TestANewRequestHasTheClockTimeAndSymmetricStates(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.s.SendRequest(ctx, first, second); err != nil {
		t.Fatal(err)
	}
	r := f.row(t)
	if r.createdAt != now.UTC().String() || r.responded != "" {
		t.Fatalf("%+v", r)
	}
	out, _ := f.s.Relation(ctx, first, second)
	in, _ := f.s.Relation(ctx, second, first)
	if out.State != wire.RelationshipStateOutgoing || !out.RequestedAt.Equal(now) || in.State != wire.RelationshipStateIncoming || !in.RequestedAt.Equal(now) {
		t.Fatalf("%+v %+v", out, in)
	}
	if ok, _ := f.s.AreFriends(ctx, first, second); ok {
		t.Fatal("friends")
	}
	if self, _ := f.s.Relation(ctx, first, first); self.State != wire.RelationshipStateNone || self.RequestedAt != nil {
		t.Fatalf("%+v", self)
	}
	if ok, _ := f.s.AreFriends(ctx, first, first); ok {
		t.Fatal("self friend")
	}
}

func TestFormerFriendsCanRequestAgainAfterEitherSideRemoves(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	must := func(_ []ports.FriendshipNotice, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.s.SendRequest(ctx, first, second))
	must(f.s.SendRequest(ctx, second, first))
	original := f.row(t).id
	must(f.s.RemoveFriend(ctx, second, first))
	if ok, _ := f.s.AreFriends(ctx, first, second); ok {
		t.Fatal("still friends")
	}
	must(f.s.SendRequest(ctx, second, first))
	if f.state(t, first, second) != wire.RelationshipStateIncoming || f.row(t).id == original {
		t.Fatal(f.state(t, first, second))
	}
	must(f.s.RejectRequest(ctx, first, second))
	must(f.s.SendRequest(ctx, first, second))
	if f.state(t, first, second) != wire.RelationshipStateOutgoing {
		t.Fatal(f.state(t, first, second))
	}
}

func TestEveryMutationRefusesSelfAndInvalidISUsBeforeLocking(t *testing.T) {
	f := setup(t)
	for name, op := range f.operations() {
		for _, pair := range [][2]int{{first, first}, {0, second}, {first, -1}} {
			_, err := op(context.Background(), pair[0], pair[1])
			if e := apierr.From(err); e.Code != apierr.InvalidRequestData || e.Message != "Friendship requires two different positive ISUs" {
				t.Fatalf("%s %v: %v", name, pair, err)
			}
		}
	}
	if len(f.locker.order) != 0 || f.rows(t) != 0 {
		t.Fatal(f.locker.order)
	}
}

func TestAMissingUserFailsWithoutChangingFriendships(t *testing.T) {
	f := setup(t)
	for name, op := range f.operations() {
		_, err := op(context.Background(), first, 999999)
		if e := apierr.From(err); e.Code != apierr.NotFound || e.Message != "User not found" {
			t.Fatalf("%s: %v", name, err)
		}
	}
	var users int
	f.scalar(t, &users, `SELECT count(*) FROM users`)
	if f.rows(t) != 0 || users != 2 || len(f.counted()) != 0 {
		t.Fatal(f.rows(t), users)
	}
}

func TestBothUsersAreLockedInAscendingOrderWhateverTheDirection(t *testing.T) {
	f := setup(t)
	if _, err := f.s.SendRequest(context.Background(), second, first); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(f.locker.order) != fmt.Sprint([]int{first, second}) {
		t.Fatal(f.locker.order)
	}
}

func TestAChangeInTheCallersTransactionCountsOnlyOnceItCommits(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	err := f.d.InTx(ctx, func(ctx context.Context) error {
		if _, err := f.s.SendRequest(ctx, first, second); err != nil {
			return err
		}
		return fmt.Errorf("rolled back")
	})
	if err == nil || f.rows(t) != 0 || len(f.counted()) != 0 {
		t.Fatal(err, f.rows(t))
	}
}

func TestListsAreOrderedNewestFirst(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	third := 100003
	fourth := 100004
	f.user(t, third, "Synthetic third")
	f.user(t, fourth, "Synthetic fourth")
	step := func(op operation, a, b int) {
		t.Helper()
		if _, err := op(ctx, a, b); err != nil {
			t.Fatal(err)
		}
		f.clock.Advance(time.Minute)
	}
	// first asks third, then fourth: the newest request comes first.
	step(f.s.SendRequest, first, third)
	step(f.s.SendRequest, first, fourth)
	step(f.s.SendRequest, second, first)
	step(f.s.SendRequest, third, second)
	if got, _ := f.s.OutgoingRequests(ctx, first); fmt.Sprint(got) != "[100004 100003]" {
		t.Fatal(got)
	}
	if got, _ := f.s.IncomingRequests(ctx, first); fmt.Sprint(got) != "[100002]" {
		t.Fatal(got)
	}
	if got, _ := f.s.IncomingRequests(ctx, third); fmt.Sprint(got) != "[100001]" {
		t.Fatal(got)
	}
	// fourth accepts, then third: the latest accepted friend comes first.
	step(f.s.AcceptRequest, fourth, first)
	step(f.s.AcceptRequest, third, first)
	step(f.s.AcceptRequest, first, second)
	if got, _ := f.s.Friends(ctx, first); fmt.Sprint(got) != "[100002 100003 100004]" {
		t.Fatal(got)
	}
	if got, _ := f.s.Friends(ctx, third); fmt.Sprint(got) != "[100001]" {
		t.Fatal(got)
	}
	if got, _ := f.s.OutgoingRequests(ctx, first); len(got) != 0 {
		t.Fatal(got)
	}
	if got, _ := f.s.IncomingRequests(ctx, second); fmt.Sprint(got) != "[100003]" {
		t.Fatal(got)
	}
}

func TestSimultaneousRequestsConverge(t *testing.T) {
	for _, crossed := range []bool{false, true} {
		f := setup(t)
		const n = 6
		var wg sync.WaitGroup
		start := make(chan struct{})
		errs := make([]error, n)
		notices := make([][]ports.FriendshipNotice, n)
		for i := range n {
			wg.Go(func() {
				<-start
				from, to := first, second
				if crossed && i%2 == 1 {
					from, to = second, first
				}
				notices[i], errs[i] = f.s.SendRequest(context.Background(), from, to)
			})
		}
		close(start)
		wg.Wait()
		total := 0
		for i := range n {
			if errs[i] != nil {
				t.Fatal(errs[i])
			}
			total += len(notices[i])
		}
		want := wire.RelationshipStateOutgoing
		wantNotices := 1
		counted := map[string]int64{"REQUESTED": 1}
		if crossed {
			want, wantNotices = wire.RelationshipStateFriends, 2
			counted["ACCEPTED"] = 1
		}
		if f.rows(t) != 1 || total != wantNotices || fmt.Sprint(f.counted()) != fmt.Sprint(counted) {
			t.Fatalf("crossed %v: %d rows, %d notices", crossed, f.rows(t), total)
		}
		if got := f.state(t, first, second); got != want {
			t.Fatal(got)
		}
	}
}
