package credentials

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const isuCookie = wire.ServiceCredentialIsuKeycloakIdentity

type useFunc = func(ctx context.Context, value string, state ports.ServiceCredentialState) (*string, *time.Time, error)

func (h *storeHarness) seedCookie(value string) {
	h.t.Helper()
	if err := h.store.InitializeFromBootstrap(context.Background(), isuCookie, &value); err != nil {
		h.t.Fatal(err)
	}
}

func (h *storeHarness) cookie() string {
	h.t.Helper()
	v, err := h.store.Value(context.Background(), isuCookie)
	if err != nil {
		h.t.Fatal(err)
	}
	return deref(v)
}

func TestRotateWithoutAValueAnswersFalseAndDoesNotUseIt(t *testing.T) {
	h := newStoreHarness(t)
	used := false
	present, err := h.store.Rotate(context.Background(), isuCookie, func(context.Context, string, ports.ServiceCredentialState) (*string, *time.Time, error) {
		used = true
		return nil, nil, nil
	})
	if err != nil || present || used {
		t.Fatalf("present %v, err %v, used %v", present, err, used)
	}
}

func TestRotateUsesTheValueWithoutATransactionAndRecordsTheRenewal(t *testing.T) {
	h := newStoreHarness(t)
	h.seedCookie("synthetic-cookie")
	ctx := context.Background()

	// Called inside an outer transaction, it still opens none across the use and commits on its own.
	var outer error
	_ = h.db.InTx(ctx, func(ctx context.Context) error {
		_, outer = h.store.Rotate(ctx, isuCookie, func(ctx context.Context, value string, state ports.ServiceCredentialState) (*string, *time.Time, error) {
			if db.Active(ctx) || value != "synthetic-cookie" || state.Status != wire.ServiceCredentialStatusUnknown || !state.Present {
				return nil, nil, errors.New("unexpected use")
			}
			return nil, nil, nil
		})
		return errors.New("roll back the outer transaction")
	})
	if outer != nil {
		t.Fatal(outer)
	}
	st, _ := h.store.State(ctx, isuCookie)
	h.assertRow(isuCookie, "OK", sp("SEED"), nil)
	if st.LastRenewedAt == nil || !st.LastRenewedAt.Equal(storeNow) || st.LastUsedAt == nil || h.cookie() != "synthetic-cookie" {
		t.Fatalf("state %+v", st)
	}

	expiresAt := storeNow.Add(90 * 24 * time.Hour)
	present, err := h.store.Rotate(ctx, isuCookie, func(context.Context, string, ports.ServiceCredentialState) (*string, *time.Time, error) {
		return sp("synthetic-cookie-rotated"), &expiresAt, nil
	})
	if err != nil || !present {
		t.Fatalf("present %v, err %v", present, err)
	}
	st, _ = h.store.State(ctx, isuCookie)
	h.assertRow(isuCookie, "OK", sp("ROTATION"), nil)
	if h.cookie() != "synthetic-cookie-rotated" || st.ExpiresAt == nil || !st.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("state %+v", st)
	}
}

func TestAFailedUseWritesNothingAndReturnsTheErrorAsItIs(t *testing.T) {
	h := newStoreHarness(t)
	h.seedCookie("synthetic-cookie")
	before := h.updatedAt()
	failure := errors.New("synthetic login failure")

	present, err := h.store.Rotate(context.Background(), isuCookie, func(context.Context, string, ports.ServiceCredentialState) (*string, *time.Time, error) {
		return sp("never-stored"), nil, failure
	})

	if !present || err != failure {
		t.Fatalf("present %v, err %v", present, err)
	}
	if !sameTimes(before, h.updatedAt()) || h.cookie() != "synthetic-cookie" {
		t.Fatal("a failed use wrote the row")
	}
	h.assertRow(isuCookie, "UNKNOWN", sp("SEED"), nil)
}

// Two processes (two stores on one database) rotate the same cookie: the second waits for the first, then uses the
// value the first stored; the upstream sees one login at a time and never the spent value twice.
func TestConcurrentRotationsUseTheCookieInTurnAndNeverStoreAStaleValue(t *testing.T) {
	h := newStoreHarness(t)
	h.seedCookie("cookie-1")
	other := NewStore(h.db, h.clock, audit.New(h.db, h.clock), nil)

	var mu sync.Mutex
	var seen []string
	var inFlight, maxInFlight atomic.Int32
	firstIn, releaseFirst := make(chan struct{}), make(chan struct{})
	use := func(ctx context.Context, value string, _ ports.ServiceCredentialState) (*string, *time.Time, error) {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			m := maxInFlight.Load()
			if n <= m || maxInFlight.CompareAndSwap(m, n) {
				break
			}
		}
		mu.Lock()
		seen = append(seen, value)
		first := len(seen) == 1
		mu.Unlock()
		if first {
			close(firstIn)
			<-releaseFirst
		}
		next := map[string]string{"cookie-1": "cookie-2", "cookie-2": "cookie-3"}[value]
		if next == "" {
			return nil, nil, errors.New("the spent cookie was used again")
		}
		return &next, nil, nil
	}

	errs := make(chan error, 2)
	go func() { _, err := h.store.Rotate(context.Background(), isuCookie, use); errs <- err }()
	<-firstIn
	go func() { _, err := other.Rotate(context.Background(), isuCookie, use); errs <- err }()
	// The second waits on the advisory lock in PostgreSQL, not in use.
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiters int
		if err := h.db.Pool().QueryRow(context.Background(),
			`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted`).Scan(&waiters); err != nil {
			t.Fatal(err)
		}
		if waiters == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the second rotation did not wait on the lock")
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	waiting := len(seen) == 1
	mu.Unlock()
	close(releaseFirst)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}

	if !waiting || maxInFlight.Load() != 1 {
		t.Fatalf("the rotations overlapped (waiting %v, max in flight %d)", waiting, maxInFlight.Load())
	}
	if len(seen) != 2 || seen[0] != "cookie-1" || seen[1] != "cookie-2" || h.cookie() != "cookie-3" {
		t.Fatalf("seen %v, stored %s", seen, h.cookie())
	}
}

func TestAValueReplacedDuringItsUseWinsOverTheRotatedOne(t *testing.T) {
	h := newStoreHarness(t)
	h.seedCookie("synthetic-cookie")
	admin := h.admin()

	present, err := h.store.Rotate(context.Background(), isuCookie, func(ctx context.Context, _ string, _ ports.ServiceCredentialState) (*string, *time.Time, error) {
		if err := h.store.Replace(ctx, isuCookie, "synthetic-admin-cookie", admin); err != nil {
			return nil, nil, err
		}
		return sp("synthetic-cookie-rotated"), nil, nil
	})

	if err != nil || !present {
		t.Fatalf("present %v, err %v", present, err)
	}
	if h.cookie() != "synthetic-admin-cookie" {
		t.Fatalf("stored %s", h.cookie())
	}
	h.assertRow(isuCookie, "UNKNOWN", sp("ADMIN"), nil)
}

// committedReads is a listener that reads the value it hears about.
type committedReads struct {
	store *Store
	seen  []string
}

func (c *committedReads) CredentialReplaced(ctx context.Context, credential wire.ServiceCredential) error {
	v, err := c.store.Value(ctx, credential)
	c.seen = append(c.seen, deref(v))
	return err
}

func TestTheListenerHearsAReplacementAfterItCommitsAndNoListenerIsNothingToNotify(t *testing.T) {
	h := newStoreHarness(t)
	h.seedCookie("synthetic-cookie")
	admin := h.admin()
	ctx := context.Background()
	reads := &committedReads{}
	var bound ports.CredentialReplacedListener
	s := NewStore(h.db, h.clock, audit.New(h.db, h.clock), func() []ports.CredentialReplacedListener {
		if bound == nil {
			return nil
		}
		return []ports.CredentialReplacedListener{bound}
	})
	reads.store = s

	if err := s.Replace(ctx, isuCookie, "synthetic-admin-cookie", admin); err != nil {
		t.Fatal(err)
	}
	bound = reads
	// Inside an outer transaction that then rolls back, the replacement has committed on its own when heard.
	_ = h.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.Replace(ctx, isuCookie, "synthetic-admin-cookie-2", admin); err != nil {
			t.Fatal(err)
		}
		return errors.New("roll back the outer transaction")
	})

	if len(reads.seen) != 1 || reads.seen[0] != "synthetic-admin-cookie-2" || h.cookie() != "synthetic-admin-cookie-2" {
		t.Fatalf("heard %v, stored %s", reads.seen, h.cookie())
	}
}
