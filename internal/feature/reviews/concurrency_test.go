package reviews

import (
	"fmt"
	"sync"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// The type lock and the row locks serialize what races: the first save of one review, edits that each withdraw the
// pending revision, and votes that each recount the score.

func TestConcurrentSavesOfOneReviewMakeOneReviewWithOnePendingRevision(t *testing.T) {
	e := newEnv(t)
	author := e.user()
	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Go(func() {
			_, err := e.trySave(author, saveOpts{text: fmt.Sprintf("%s Правка номер %d.", text, i)})
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	if got := e.count(`SELECT COUNT(*) FROM teacher_reviews WHERE author_id = $1`, author.ID); got != 1 {
		t.Fatalf("reviews %d", got)
	}
	if got := e.count(`SELECT COUNT(*) FROM teacher_review_revisions x JOIN teacher_reviews r ON r.id = x.review_id
		WHERE r.author_id = $1`, author.ID); got != n {
		t.Fatalf("revisions %d", got)
	}
	if got := e.count(`SELECT COUNT(*) FROM teacher_review_revisions x JOIN teacher_reviews r ON r.id = x.review_id
		WHERE r.author_id = $1 AND x.status = 'PENDING'`, author.ID); got != 1 {
		t.Fatalf("pending %d", got)
	}
	open := 0
	for _, c := range e.mod.cases {
		if c.status == "OPEN" {
			open++
		}
	}
	if open != 1 {
		t.Fatalf("open cases %d", open)
	}
}

func TestConcurrentVotesAddUp(t *testing.T) {
	e := newEnv(t)
	id := e.published(e.user(), text, teacher)
	copyID := e.copy(teacher, nil)
	voters := make([]ports.User, 12)
	for i := range voters {
		voters[i] = e.user()
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2*len(voters))
	for i, v := range voters {
		value := 1
		if i%3 == 0 {
			value = -1
		}
		wg.Go(func() {
			_, err := e.s.vote(e.ctx(), v.ID, id, value)
			errs <- err
		})
		wg.Go(func() {
			_, err := e.s.vote(e.ctx(), v.ID, copyID, value)
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	// 8 up and 4 down.
	if r := e.row(id); r.Score != 4 {
		t.Fatalf("score %d", r.Score)
	}
	if s := e.copies.score(t, copyID); s != 4 {
		t.Fatalf("copy score %d", s)
	}
	if got := e.reviews(e.user(), teacher).Reviews; len(got) != 2 || got[0].Score != 4 || got[1].Score != 4 {
		t.Fatalf("reviews %+v", got)
	}
}
