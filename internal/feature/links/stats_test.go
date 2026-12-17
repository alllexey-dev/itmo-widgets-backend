package links

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
)

func period(t *testing.T, from, to string) stats.Period {
	t.Helper()
	f, _ := jsonx.ParseLocalDate(from)
	e, _ := jsonx.ParseLocalDate(to)
	p, err := stats.NewPeriod(f, e)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLinksStatisticsOfAnEmptyPeriodHaveAZeroDayForEveryDayAndNoUse(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	empty := period(t, "2032-07-01", "2032-07-02")
	days, err := w.m.Admin().VotesPerDay(ctx, empty)
	if err != nil || len(days) != 2 || days[0].Count != 0 || days[1].Count != 0 {
		t.Fatalf("days = %+v %v", days, err)
	}
	for _, s := range w.m.UsageSources() {
		u, err := s.Usage(ctx, empty)
		if err != nil || u.Events == nil || *u.Events != 0 || len(u.Users) != 0 || !s.OwnAction() {
			t.Fatalf("%s = %+v %v", s.Feature(), u, err)
		}
	}
}

func TestLinksStatisticsCountLinksAndVotesByTheMoscowDayTheyWereCreated(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	first, second, third := w.user(), w.user(), w.user()
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	link := func(owner uuid.UUID, created string) uuid.UUID {
		id := uuid.New()
		url := "https://example.com/" + id.String()
		if _, err := w.db.Pool().Exec(ctx, `INSERT INTO subject_links (id, owner_id, subject_id, subject_name, period_key,
			category, url, normalized_url, visibility, created_at, updated_at)
			VALUES ($1, $2, 984300, 'Synthetic subject', '2031-2', 'MATERIALS', $3, $3, 'PRIVATE', $4, $4)`,
			id, owner, url, at(created)); err != nil {
			t.Fatal(err)
		}
		return id
	}
	vote := func(l, user uuid.UUID, created string) {
		if err := w.m.s.st.insertVote(ctx, l, user, 1, at(created)); err != nil {
			t.Fatal(err)
		}
	}
	early := link(first.ID, "2032-02-29T20:59:59Z")
	midnight := link(second.ID, "2032-02-29T21:00:00Z")
	link(second.ID, "2032-03-03T20:59:59Z")
	link(third.ID, "2032-03-03T21:00:00Z")
	vote(early, second.ID, "2032-02-29T21:00:00Z")
	vote(early, third.ID, "2032-03-02T12:00:00Z")
	vote(midnight, third.ID, "2032-03-02T13:00:00Z")
	vote(midnight, first.ID, "2032-03-03T21:00:00Z")
	p := period(t, "2032-03-01", "2032-03-03")

	days, err := w.m.Admin().VotesPerDay(ctx, p)
	if err != nil || len(days) != 3 || days[0].Count != 1 || days[1].Count != 2 || days[2].Count != 0 {
		t.Fatalf("days = %+v %v", days, err)
	}
	sources := w.m.UsageSources()
	if sources[0].Feature() != "LINKS" || sources[1].Feature() != "LINK_VOTES" {
		t.Fatal("features")
	}
	for i, want := range []struct {
		events int64
		users  []uuid.UUID
	}{{2, []uuid.UUID{second.ID}}, {3, []uuid.UUID{second.ID, third.ID}}} {
		u, err := sources[i].Usage(ctx, p)
		if err != nil || *u.Events != want.events || len(u.Users) != len(want.users) {
			t.Fatalf("%s = %+v %v", sources[i].Feature(), u, err)
		}
		for _, id := range want.users {
			if _, ok := u.Users[id]; !ok {
				t.Fatalf("%s misses %s", sources[i].Feature(), id)
			}
		}
	}
}
