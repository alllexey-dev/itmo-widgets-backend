package leader_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/leader"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

func step(t *testing.T, l *leader.Lease) {
	t.Helper()
	if err := l.Step(context.Background()); err != nil {
		t.Fatalf("step: %v", err)
	}
}

func row(t *testing.T, d *db.DB) (holder string, token int64, live bool) {
	t.Helper()
	err := d.Pool().QueryRow(context.Background(), "SELECT holder, fencing_token, expires_at > now() FROM job_leader WHERE id = 1").Scan(&holder, &token, &live)
	if err != nil {
		t.Fatal(err)
	}
	return
}

func TestOnlyOneInstanceHoldsTheLeaseAndTheTokenGrows(t *testing.T) {
	ctx := context.Background()
	d := pgtest.New(t)
	a := leader.New(d, "home", leader.Options{}, nil)
	b := leader.New(d, "home", leader.Options{}, nil)
	if a.Holder() == b.Holder() {
		t.Fatal("two processes of one node share a holder id")
	}
	var acquired, lost atomic.Int32
	a.OnAcquire(func() { acquired.Add(1) })
	a.OnLose(func() { lost.Add(1) })

	if a.Held() {
		t.Fatal("held before the first step")
	}
	step(t, a)
	step(t, b)
	if !a.Held() || b.Held() {
		t.Fatalf("a held %v, b held %v", a.Held(), b.Held())
	}
	if holder, token, live := row(t, d); holder != a.Holder() || token != 1 || !live {
		t.Fatalf("row is %s %d %v", holder, token, live)
	}
	if token, held := a.Token(); token != 1 || !held {
		t.Fatalf("token %d %v", token, held)
	}

	// A renewal keeps the holder and the token.
	step(t, a)
	step(t, b)
	if holder, token, _ := row(t, d); holder != a.Holder() || token != 1 {
		t.Fatalf("after a renewal the row is %s %d", holder, token)
	}

	// Release hands over at once, with the next token.
	if err := a.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if a.Held() || acquired.Load() != 1 || lost.Load() != 1 {
		t.Fatalf("after release: held %v, acquired %d, lost %d", a.Held(), acquired.Load(), lost.Load())
	}
	step(t, b)
	if holder, token, live := row(t, d); !b.Held() || holder != b.Holder() || token != 2 || !live {
		t.Fatalf("after the hand-over: held %v, row %s %d %v", b.Held(), holder, token, live)
	}
	if st := b.State(); st.Node != "home" || !st.Held || st.Token != 2 || st.InRecovery {
		t.Fatalf("state %+v", st)
	}
}

func TestAnExpiredLeaseIsTakenOverAndTheOldHolderNotices(t *testing.T) {
	ctx := context.Background()
	d := pgtest.New(t)
	short := leader.Options{Term: 200 * time.Millisecond, DemoteAfter: 10 * time.Second}
	a := leader.New(d, "n1", short, nil)
	b := leader.New(d, "n2", leader.Options{}, nil)
	var lost atomic.Int32
	a.OnLose(func() { lost.Add(1) })
	step(t, a)
	step(t, b)
	if b.Held() {
		t.Fatal("b took a live lease")
	}
	time.Sleep(300 * time.Millisecond)
	step(t, b)
	if !b.Held() {
		t.Fatal("b did not take the expired lease")
	}
	// a still believes it is the leader until its next renewal, which matches zero rows.
	if !a.Held() {
		t.Fatal("a demoted itself too early for this test")
	}
	// The fence refuses a at once, whatever it believes.
	err := d.InTx(ctx, func(ctx context.Context) error { return a.Fence(ctx) })
	if !errors.Is(err, leader.ErrNotLeader) {
		t.Fatalf("fence of the old holder: %v", err)
	}
	if err := d.InTx(ctx, func(ctx context.Context) error { return b.Fence(ctx) }); err != nil {
		t.Fatalf("fence of the new holder: %v", err)
	}
	step(t, a)
	if a.Held() || lost.Load() != 1 {
		t.Fatalf("a held %v, lost %d", a.Held(), lost.Load())
	}
	if _, token, _ := row(t, d); token != 2 {
		t.Fatalf("token %d", token)
	}
}

func TestFenceNeedsATransactionAndTheLease(t *testing.T) {
	ctx := context.Background()
	d := pgtest.New(t)
	a := leader.New(d, "n1", leader.Options{}, nil)
	if err := a.Fence(ctx); !errors.Is(err, db.ErrNoTransaction) {
		t.Fatalf("outside a transaction: %v", err)
	}
	if err := d.InTx(ctx, func(ctx context.Context) error { return a.Fence(ctx) }); !errors.Is(err, leader.ErrNotLeader) {
		t.Fatalf("without the lease: %v", err)
	}
	step(t, a)
	if err := d.InTx(ctx, func(ctx context.Context) error { return a.Fence(ctx) }); err != nil {
		t.Fatalf("with the lease: %v", err)
	}
}

func TestSelfDemotionWithoutARenewal(t *testing.T) {
	d := pgtest.New(t)
	a := leader.New(d, "n1", leader.Options{DemoteAfter: 150 * time.Millisecond}, nil)
	step(t, a)
	if !a.Held() {
		t.Fatal("not held")
	}
	time.Sleep(200 * time.Millisecond)
	if a.Held() {
		t.Fatal("still held after the demotion time without a renewal")
	}
	// The row is still live for the rest of its term: nobody else takes it before it expires.
	b := leader.New(d, "n2", leader.Options{}, nil)
	step(t, b)
	if b.Held() {
		t.Fatal("b took a lease that has not expired")
	}
}

func TestRunTakesRenewsAndReleaseHandsOver(t *testing.T) {
	d := pgtest.New(t)
	fast := leader.Options{Term: 2 * time.Second, RenewEvery: 50 * time.Millisecond, CheckEvery: 50 * time.Millisecond, RetryEvery: 50 * time.Millisecond, DemoteAfter: time.Second}
	var out bytes.Buffer
	a := leader.New(d, "n1", fast, slog.New(slog.NewTextHandler(&out, nil)))
	b := leader.New(d, "n2", fast, nil)
	acquiredB := make(chan struct{}, 1)
	b.OnAcquire(func() { acquiredB <- struct{}{} })

	ctxA, stopA := context.WithCancel(context.Background())
	doneA := make(chan struct{})
	go func() { a.Run(ctxA); close(doneA) }()
	waitFor(t, a.Held)

	ctxB, stopB := context.WithCancel(context.Background())
	defer stopB()
	go b.Run(ctxB)
	time.Sleep(300 * time.Millisecond) // several renewals of a, several looks of b
	if !a.Held() || b.Held() {
		t.Fatalf("a held %v, b held %v", a.Held(), b.Held())
	}

	stopA()
	<-doneA
	if err := a.Release(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-acquiredB:
	case <-time.After(2 * time.Second):
		t.Fatal("b did not take the released lease")
	}
	if _, token, _ := row(t, d); token != 2 {
		t.Fatalf("token %d", token)
	}
	// A release on shutdown is no loss.
	if logs := out.String(); strings.Contains(logs, "lost") || !strings.Contains(logs, "level=INFO msg=\"leader lease released\"") {
		t.Fatalf("logs:\n%s", logs)
	}
}

func TestStepReportsAMissingTable(t *testing.T) {
	d := pgtest.Empty(t)
	a := leader.New(d, "n1", leader.Options{}, nil)
	if err := a.Step(context.Background()); !errors.Is(err, leader.ErrNoTable) {
		t.Fatalf("got %v", err)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
