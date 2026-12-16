package reviews

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The review aggregates with synthetic rows in 2032; Moscow is UTC+3, its day starts at 21:00 UTC.

func period(t *testing.T, from, to string) stats.Period {
	t.Helper()
	p, err := stats.NewPeriod(date(from), date(to))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func usage(t *testing.T, e *env, source stats.UsageSource, p stats.Period) (int64, map[uuid.UUID]struct{}) {
	t.Helper()
	var u stats.FeatureUsage
	err := e.db.InReadTx(e.ctx(), func(ctx context.Context) error {
		var err error
		u, err = source.Usage(ctx, p)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return *u.Events, u.Users
}

func set(ids ...uuid.UUID) map[uuid.UUID]struct{} {
	out := map[uuid.UUID]struct{}{}
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out
}

func TestAnEmptyPeriodHasAZeroDayForEveryDayAndNoUse(t *testing.T) {
	e := newEnv(t)
	empty := period(t, "2032-07-01", "2032-07-02")
	got, err := e.m.Admin().Stats(e.ctx(), empty)
	if err != nil {
		t.Fatal(err)
	}
	want := []ports.ReviewStatsDay{{Day: date("2032-07-01")}, {Day: date("2032-07-02")}}
	if len(got.Days) != 2 || got.Days[0] != want[0] || got.Days[1] != want[1] {
		t.Fatalf("days %+v", got.Days)
	}
	for _, source := range e.m.UsageSources() {
		if events, users := usage(t, e, source, empty); events != 0 || len(users) != 0 {
			t.Fatalf("%s: %d %v", source.Feature(), events, users)
		}
	}
}

func TestReviewsAndBothKindsOfVotesCountByTheMoscowDayTheyWereCreated(t *testing.T) {
	e := newEnv(t)
	p := period(t, "2032-03-01", "2032-03-03")
	before, _ := e.m.Admin().Stats(e.ctx(), p)
	first, second, third := e.user(), e.user(), e.user()
	nextTeacher := 984_200
	review := func(author ports.User, created string, hidden bool) uuid.UUID {
		id := uuid.New()
		var hiddenAt *time.Time
		if hidden {
			hiddenAt = ptr(at(t, created))
		}
		nextTeacher++
		e.exec(`INSERT INTO teacher_reviews (id, author_id, teacher_isu, text, verification, hidden_at, created_at, updated_at)
			VALUES ($1, $2, $3, 'A synthetic review long enough for the check.', 'UNVERIFIED', $4, $5, $5)`,
			id, author.ID, nextTeacher, hiddenAt, at(t, created))
		return id
	}
	vote := func(table string, reviewID uuid.UUID, user ports.User, created string) {
		e.exec(`INSERT INTO `+table+` (review_id, user_id, value, created_at) VALUES ($1, $2, 1, $3)`, reviewID, user.ID, at(t, created))
	}
	early := review(first, "2032-02-29T20:59:59Z", false)
	midnight := review(second, "2032-02-29T21:00:00Z", false)
	review(first, "2032-03-03T20:59:59Z", true)
	review(third, "2032-03-03T21:00:00Z", false)
	vote("teacher_review_votes", early, third, "2032-03-01T10:00:00Z")
	vote("teacher_review_votes", midnight, first, "2032-03-02T10:00:00Z")
	vote("teacher_review_votes", midnight, third, "2032-03-04T10:00:00Z")
	copyID, otherCopy := e.copy(984_100, nil), e.copy(984_101, nil)
	vote("external_teacher_review_votes", copyID, first, "2032-03-02T21:00:00Z")
	vote("external_teacher_review_votes", otherCopy, first, "2032-03-02T22:00:00Z")
	vote("external_teacher_review_votes", copyID, second, "2032-02-28T10:00:00Z")

	got, err := e.m.Admin().Stats(e.ctx(), p)
	if err != nil {
		t.Fatal(err)
	}

	if got.OwnReviews-before.OwnReviews != 4 {
		t.Fatalf("own reviews %d -> %d", before.OwnReviews, got.OwnReviews)
	}
	want := []ports.ReviewStatsDay{
		{Day: date("2032-03-01"), NewReviews: 1, ReviewVotes: 1},
		{Day: date("2032-03-02"), ReviewVotes: 1},
		{Day: date("2032-03-03"), NewReviews: 1, ExternalReviewVotes: 2},
	}
	for i := range want {
		if i >= len(got.Days) || got.Days[i] != want[i] {
			t.Fatalf("days %+v", got.Days)
		}
	}
	sources := e.m.UsageSources()
	if sources[0].Feature() != "REVIEWS" || sources[1].Feature() != "REVIEW_VOTES" || !sources[0].OwnAction() || !sources[1].OwnAction() {
		t.Fatalf("sources %s %s", sources[0].Feature(), sources[1].Feature())
	}
	if events, users := usage(t, e, sources[0], p); events != 2 || !maps.Equal(users, set(first.ID, second.ID)) {
		t.Fatalf("reviews %d %v", events, users)
	}
	// Votes of both kinds by the same voter count once as a user.
	if events, users := usage(t, e, sources[1], p); events != 4 || !maps.Equal(users, set(first.ID, third.ID)) {
		t.Fatalf("votes %d %v", events, users)
	}
}

func TestCountByVerification(t *testing.T) {
	e := newEnv(t)
	e.save(e.user(), saveOpts{})
	e.insertReview(e.user(), teacher, rowOpts{verification: wire.ReviewVerificationUnverified})
	for v, want := range map[string]int64{"PENDING": 1, "UNVERIFIED": 1, "VERIFIED": 0} {
		if n, err := e.m.Admin().CountByVerification(e.ctx(), wire.ReviewVerification(v)); err != nil || n != want {
			t.Errorf("%s: %d, want %d (%v)", v, n, want, err)
		}
	}
}
