package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeNow is an injectable clock for the key set.
type fakeNow struct {
	mu sync.Mutex
	t  time.Time
}

func (f *fakeNow) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

func (f *fakeNow) add(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.t = f.t.Add(d)
}

func keySet(t *testing.T, srv *jwksServer) (*KeySet, *fakeNow) {
	t.Helper()
	ks := NewKeySet(srv.URL, srv.Client())
	clock := &fakeNow{t: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	ks.now = clock.now
	return ks, clock
}

func TestKeySetFetchesOnAMissAndCaches(t *testing.T) {
	key, other := keys(t)
	srv := newJWKS(t, jwkOf("a", &key.PublicKey), jwkOf("b", &other.PublicKey))
	ks, _ := keySet(t, srv)
	ctx := context.Background()

	got, err := ks.Key(ctx, "a")
	if err != nil || !got.Equal(&key.PublicKey) {
		t.Fatalf("a: %v", err)
	}
	if srv.fetches() != 1 {
		t.Fatalf("%d fetches", srv.fetches())
	}
	if got, err = ks.Key(ctx, "a"); err != nil || !got.Equal(&key.PublicKey) || srv.fetches() != 1 {
		t.Fatalf("cache hit: %v, %d fetches", err, srv.fetches())
	}
	// Only the asked key is cached, as jwks-rsa does: another id of the same set is a miss.
	if got, err = ks.Key(ctx, "b"); err != nil || !got.Equal(&other.PublicKey) || srv.fetches() != 2 {
		t.Fatalf("b: %v, %d fetches", err, srv.fetches())
	}
}

func TestKeySetUnknownAndNonRSAKeys(t *testing.T) {
	key, _ := keys(t)
	ec := map[string]any{"kty": "EC", "kid": "ec", "crv": "P-256", "x": "AQ", "y": "AQ"}
	broken := map[string]any{"kty": "RSA", "kid": "broken", "n": "!!", "e": "AQAB"}
	srv := newJWKS(t, jwkOf("a", &key.PublicKey), ec, broken)
	ks, _ := keySet(t, srv)
	ctx := context.Background()

	if _, err := ks.Key(ctx, "nope"); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("unknown kid: %v", err)
	}
	if _, err := ks.Key(ctx, "nope"); !errors.Is(err, ErrUnknownKey) || srv.fetches() != 2 {
		t.Errorf("an unknown kid is not cached: %v, %d fetches", err, srv.fetches())
	}
	if _, err := ks.Key(ctx, "ec"); !errors.Is(err, ErrNotRSA) {
		t.Errorf("EC key: %v", err)
	}
	if _, err := ks.Key(ctx, "ec"); !errors.Is(err, ErrNotRSA) || srv.fetches() != 3 {
		t.Errorf("a non-RSA key is cached as such: %v, %d fetches", err, srv.fetches())
	}
	if _, err := ks.Key(ctx, "broken"); !errors.Is(err, ErrNotRSA) {
		t.Errorf("undecodable modulus: %v", err)
	}
}

func TestKeySetEmptyKidMeansTheOnlyKey(t *testing.T) {
	key, other := keys(t)
	srv := newJWKS(t, jwkOf("only", &key.PublicKey))
	ks, clock := keySet(t, srv)
	ctx := context.Background()
	if got, err := ks.Key(ctx, ""); err != nil || !got.Equal(&key.PublicKey) {
		t.Fatalf("one-key set: %v", err)
	}
	srv.setKeys(jwkOf("one", &key.PublicKey), jwkOf("two", &other.PublicKey))
	clock.add(keyCacheTTL)
	if _, err := ks.Key(ctx, ""); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("two-key set: %v", err)
	}
}

func TestKeySetAcceptsPaddedBase64(t *testing.T) {
	key, _ := keys(t)
	padded := jwkOf("p", &key.PublicKey)
	n := padded["n"].(string)
	for len(n)%4 != 0 {
		n += "="
	}
	padded["n"], padded["e"] = n, "AQAB"
	srv := newJWKS(t, padded)
	ks, _ := keySet(t, srv)
	if got, err := ks.Key(context.Background(), "p"); err != nil || !got.Equal(&key.PublicKey) {
		t.Fatalf("padded: %v", err)
	}
}

func TestKeySetFetchesAtMostTenAMinute(t *testing.T) {
	key, _ := keys(t)
	srv := newJWKS(t, jwkOf("a", &key.PublicKey))
	ks, clock := keySet(t, srv)
	ctx := context.Background()
	for i := range 10 {
		if _, err := ks.Key(ctx, fmt.Sprintf("made-up-%d", i)); !errors.Is(err, ErrUnknownKey) {
			t.Fatalf("fetch %d: %v", i, err)
		}
		clock.add(time.Second)
	}
	if _, err := ks.Key(ctx, "a"); !errors.Is(err, ErrKeysLimited) || srv.fetches() != 10 {
		t.Fatalf("11th fetch in a minute: %v, %d fetches", err, srv.fetches())
	}
	clock.add(time.Minute - 10*time.Second) // the first fetch is now a minute old
	if got, err := ks.Key(ctx, "a"); err != nil || !got.Equal(&key.PublicKey) || srv.fetches() != 11 {
		t.Fatalf("after a minute: %v, %d fetches", err, srv.fetches())
	}
	// A cached key never needs the budget.
	for range 20 {
		if _, err := ks.Key(ctx, "a"); err != nil {
			t.Fatal(err)
		}
	}
	// A failed fetch spends the budget too.
	srv.setBody(http.StatusInternalServerError, "{}")
	clock.add(time.Hour)
	for i := range 10 {
		if _, err := ks.Key(ctx, fmt.Sprintf("x-%d", i)); !errors.Is(err, errKeysNotFetch) {
			t.Fatalf("failed fetch %d: %v", i, err)
		}
	}
	if _, err := ks.Key(ctx, "x"); !errors.Is(err, ErrKeysLimited) {
		t.Fatalf("after 10 failed fetches: %v", err)
	}
}

func TestKeySetKeepsKeysForSevenDays(t *testing.T) {
	key, _ := keys(t)
	srv := newJWKS(t, jwkOf("a", &key.PublicKey))
	ks, clock := keySet(t, srv)
	ctx := context.Background()
	if _, err := ks.Key(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	clock.add(keyCacheTTL - time.Second)
	if _, err := ks.Key(ctx, "a"); err != nil || srv.fetches() != 1 {
		t.Fatalf("within 7 days: %v, %d fetches", err, srv.fetches())
	}
	clock.add(time.Second)
	if _, err := ks.Key(ctx, "a"); err != nil || srv.fetches() != 2 {
		t.Fatalf("after 7 days: %v, %d fetches", err, srv.fetches())
	}
	// A key removed from the realm stops working once its cache entry expires.
	srv.setKeys()
	clock.add(keyCacheTTL)
	if _, err := ks.Key(ctx, "a"); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("rotated out: %v", err)
	}
}

func TestKeySetKeepsTenKeysEvictingTheLeastRecentlyUsed(t *testing.T) {
	key, _ := keys(t)
	var set []map[string]any
	for i := range 12 {
		set = append(set, jwkOf(fmt.Sprintf("k%d", i), &key.PublicKey))
	}
	srv := newJWKS(t, set...)
	ks, clock := keySet(t, srv)
	ctx := context.Background()
	get := func(kid string) {
		t.Helper()
		clock.add(time.Minute) // stay inside the fetch budget
		if _, err := ks.Key(ctx, kid); err != nil {
			t.Fatalf("%s: %v", kid, err)
		}
	}
	for i := range 10 {
		get(fmt.Sprintf("k%d", i))
	}
	get("k0") // k0 is used again, so k1 is now the least recently used
	if srv.fetches() != 10 {
		t.Fatalf("%d fetches", srv.fetches())
	}
	get("k10")
	if len(ks.keys) != keyCacheSize {
		t.Fatalf("%d keys cached", len(ks.keys))
	}
	if _, kept := ks.keys["k1"]; kept {
		t.Error("k1 was not evicted")
	}
	before := srv.fetches()
	get("k0")
	if srv.fetches() != before {
		t.Error("k0 was evicted")
	}
	get("k1")
	if srv.fetches() != before+1 {
		t.Error("k1 was not fetched again")
	}
}

func TestKeySetUnreachableOrBroken(t *testing.T) {
	key, _ := keys(t)
	ctx := context.Background()

	closed := newJWKS(t, jwkOf("a", &key.PublicKey))
	closed.Close()
	ks, _ := keySet(t, closed)
	if _, err := ks.Key(ctx, "a"); !errors.Is(err, errKeysNotFetch) || Describe(err) != "key set unreachable" {
		t.Errorf("closed: %v", err)
	}

	for _, c := range []struct {
		status int
		body   string
	}{
		{http.StatusInternalServerError, `{"keys":[]}`},
		{http.StatusNotFound, ""},
		{http.StatusOK, "<html>not json</html>"},
		{http.StatusOK, `{"keys":`},
	} {
		srv := newJWKS(t)
		srv.setBody(c.status, c.body)
		ks, _ := keySet(t, srv)
		if _, err := ks.Key(ctx, "a"); !errors.Is(err, errKeysNotFetch) {
			t.Errorf("%d %q: %v", c.status, c.body, err)
		}
	}

	bad := NewKeySet("://not a url", nil)
	if _, err := bad.Key(ctx, "a"); !errors.Is(err, errKeysNotFetch) {
		t.Errorf("bad URL: %v", err)
	}
	// An empty document is a set without the key.
	empty := newJWKS(t)
	empty.setBody(http.StatusOK, `{}`)
	ks, _ = keySet(t, empty)
	if _, err := ks.Key(ctx, "a"); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("empty document: %v", err)
	}
}

func TestKeySetFetchDoesNotBlockCachedKeys(t *testing.T) {
	key, other := keys(t)
	srv := newJWKS(t, jwkOf("a", &key.PublicKey), jwkOf("b", &other.PublicKey))
	ks, _ := keySet(t, srv)
	ctx := context.Background()
	if _, err := ks.Key(ctx, "a"); err != nil {
		t.Fatal(err)
	}

	gate := make(chan struct{})
	srv.mu.Lock()
	srv.gate = gate
	srv.mu.Unlock()

	results := make(chan error, 3)
	for range 3 {
		go func() {
			_, err := ks.Key(ctx, "b")
			results <- err
		}()
	}
	// Wait until the fetch for b is running.
	for deadline := time.Now().Add(5 * time.Second); srv.fetches() < 2; {
		if time.Now().After(deadline) {
			t.Fatal("no fetch started")
		}
		time.Sleep(time.Millisecond)
	}
	done := make(chan error, 1)
	go func() {
		_, err := ks.Key(ctx, "a")
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a cached key waited for a fetch")
	}

	// A waiter gives up with its request.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := ks.Key(cancelled, "b"); !errors.Is(err, errKeysNotFetch) || !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled waiter: %v", err)
	}

	close(gate)
	for range 3 {
		if err := <-results; err != nil {
			t.Errorf("b: %v", err)
		}
	}
	if srv.fetches() != 2 {
		t.Errorf("the misses during one fetch fetched again: %d fetches", srv.fetches())
	}
}

func TestDescribeNamesTheFailureOnly(t *testing.T) {
	for err, want := range map[error]string{
		ErrUnknownKey:       "unknown key id",
		ErrNotRSA:           "key is not RSA",
		ErrKeysLimited:      "key set fetch limit",
		ErrNotAccessToken:   "not an access token",
		ErrClientNotAllowed: "client not allowed",
		errors.New("other"): "invalid",
	} {
		if got := Describe(fmt.Errorf("wrapped: %w", err)); got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
	if strings.Contains(Describe(errors.New("secret")), "secret") {
		t.Error("Describe leaks the message")
	}
}
