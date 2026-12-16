package social

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

func period(t *testing.T, from, to string) stats.Period {
	t.Helper()
	f, err := jsonx.ParseLocalDate(from)
	if err != nil {
		t.Fatal(err)
	}
	e, err := jsonx.ParseLocalDate(to)
	if err != nil {
		t.Fatal(err)
	}
	p, err := stats.NewPeriod(f, e)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (f *fixture) friendship(t *testing.T, requester, addressee uuid.UUID, created string, accepted string) {
	t.Helper()
	at := func(s string) *time.Time {
		if s == "" {
			return nil
		}
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return &v
	}
	status := "ACCEPTED"
	if accepted == "" {
		status = "PENDING"
	}
	f.exec(t, `INSERT INTO friendships (id, requester_id, addressee_id, status, created_at, responded_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		uuid.New(), requester, addressee, status, at(created), at(accepted))
}

func TestAnEmptyPeriodHasAZeroDayForEveryDayAndNoUse(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	empty := period(t, "2032-07-01", "2032-07-02")
	got, err := f.m.Statistics().Stats(ctx, empty)
	if err != nil || fmt.Sprint(got) != "{0 [{2032-07-01 0 0} {2032-07-02 0 0}]}" {
		t.Fatalf("%v %v", got, err)
	}
	usage, err := f.m.UsageSources()[0].Usage(ctx, empty)
	if err != nil || usage.Events == nil || *usage.Events != 0 || len(usage.Users) != 0 {
		t.Fatalf("%+v %v", usage, err)
	}
}

func TestRequestsCountByTheirMoscowDayFriendshipsByTheirAcceptanceAndBothSidesUseTheFeature(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	one, two := f.ids[first], f.ids[second]
	three := f.user(t, 100003, "Synthetic third")
	four := f.user(t, 100004, "Synthetic fourth")
	five := f.user(t, 100005, "Synthetic fifth")
	f.friendship(t, one, two, "2032-03-01T10:00:00Z", "")
	f.friendship(t, three, one, "2032-02-25T10:00:00Z", "2032-03-02T10:00:00Z")
	f.friendship(t, two, three, "2032-03-02T21:00:00Z", "2032-03-02T21:30:00Z")
	f.friendship(t, four, five, "2032-02-20T10:00:00Z", "2032-02-21T10:00:00Z")
	f.friendship(t, five, one, "2032-03-03T21:00:00Z", "")
	p := period(t, "2032-03-01", "2032-03-03")
	got, err := f.m.Statistics().Stats(ctx, p)
	if err != nil || fmt.Sprint(got.Days) != "[{2032-03-01 1 0} {2032-03-02 0 1} {2032-03-03 1 1}]" || got.UsersWithFriends != 5 {
		t.Fatalf("%v %v", got, err)
	}
	source := f.m.UsageSources()[0]
	usage, err := source.Usage(ctx, p)
	if err != nil || *usage.Events != 2 || len(usage.Users) != 3 || source.Feature() != "FRIENDS" || !source.OwnAction() {
		t.Fatalf("%+v %v", usage, err)
	}
	for _, id := range []uuid.UUID{one, two, three} {
		if _, ok := usage.Users[id]; !ok {
			t.Fatalf("%v", usage.Users)
		}
	}
}

func TestAdminCountsAndTheGraph(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	three := f.user(t, 100003, "Synthetic third")
	f.friendship(t, f.ids[second], f.ids[first], "2032-03-01T10:00:00Z", "2032-03-01T11:00:00Z")
	f.friendship(t, f.ids[first], three, "2032-03-01T10:00:00Z", "2032-03-01T11:00:00Z")
	f.friendship(t, three, f.ids[second], "2032-03-01T10:00:00Z", "")
	s := f.m.Statistics()
	if n, err := s.CountByStatus(ctx, ports.FriendshipStatusAccepted); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := s.CountByStatus(ctx, ports.FriendshipStatusPending); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := s.CountFriendsOf(ctx, f.ids[first]); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := s.CountFriendsOf(ctx, three); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	rows, err := s.GraphRows(ctx)
	if err != nil || fmt.Sprint(rows) != "[{100001 100003 ACCEPTED} {100002 100001 ACCEPTED} {100003 100002 PENDING}]" {
		t.Fatalf("%v %v", rows, err)
	}
}
