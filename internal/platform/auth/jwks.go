package auth

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Doer sends one HTTP request: *http.Client, or the outbound client of platform/outbound.
type Doer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Errors of the key set. All of them mean "this token authenticates nobody", never a 401 or 500 of their own.
var (
	ErrUnknownKey   = errors.New("auth: no signing key with this id")
	ErrNotRSA       = errors.New("auth: the signing key is not an RSA key")
	ErrKeysLimited  = errors.New("auth: too many key set fetches, try again later")
	errKeysNotFetch = errors.New("auth: the key set could not be fetched")
)

const (
	keyCacheSize    = 10                 // keys kept, as jwks-rsa cached(10, 7, DAYS)
	keyCacheTTL     = 7 * 24 * time.Hour // how long a key is believed without a new fetch
	keyFetchPerMin  = 10                 // the fetch budget of jwks-rsa's default rate limit
	keySetBodyLimit = 1 << 20
	keyFetchTimeout = 10 * time.Second
)

type cachedKey struct {
	key     *rsa.PublicKey // nil when the key of this id is not RSA
	fetched time.Time
	used    time.Time
}

// KeySet is the realm's signing keys by key id, fetched from its JWKS URL on a miss and cached: up to 10 keys for
// 7 days. A miss fetches the whole set; the fetches are limited to 10 a minute, so a flood of tokens with made-up
// key ids cannot turn into a flood of requests to ITMO.ID. One fetch runs at a time and the lock is not held while
// it runs: cached keys keep answering, and the misses that arrive during a fetch wait for it and look again (after
// a key rotation, one fetch serves every request with the new key id).
type KeySet struct {
	url  string
	http Doer
	now  func() time.Time

	mu       sync.Mutex
	keys     map[string]*cachedKey
	fetches  []time.Time   // the fetches of the last minute
	fetching chan struct{} // closed when the running fetch ends; nil when none runs
}

// NewKeySet is a key set read from url. A nil client means a plain one with a 10 s timeout.
func NewKeySet(url string, client Doer) *KeySet {
	if client == nil {
		client = &http.Client{Timeout: keyFetchTimeout}
	}
	return &KeySet{url: url, http: client, now: time.Now, keys: map[string]*cachedKey{}}
}

// Key is the RSA key with this id. An empty id, as jwks-rsa does, means the only key of a one-key set.
func (k *KeySet) Key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	k.mu.Lock()
	for {
		now := k.now()
		if c, ok := k.keys[kid]; ok && now.Sub(c.fetched) < keyCacheTTL {
			c.used = now
			k.mu.Unlock()
			if c.key == nil {
				return nil, ErrNotRSA
			}
			return c.key, nil
		}
		if k.fetching == nil {
			break
		}
		wait := k.fetching
		k.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %w", errKeysNotFetch, ctx.Err())
		}
		k.mu.Lock()
	}
	now := k.now()
	recent := k.fetches[:0]
	for _, at := range k.fetches {
		if now.Sub(at) < time.Minute {
			recent = append(recent, at)
		}
	}
	k.fetches = recent
	if len(k.fetches) >= keyFetchPerMin {
		k.mu.Unlock()
		return nil, ErrKeysLimited
	}
	k.fetches = append(k.fetches, now)
	done := make(chan struct{})
	k.fetching = done
	k.mu.Unlock()

	set, err := k.fetch(ctx)

	k.mu.Lock()
	defer k.mu.Unlock()
	k.fetching = nil
	close(done)
	if err != nil {
		return nil, err
	}
	var found *jwk
	if kid == "" && len(set) == 1 {
		found = &set[0]
	}
	for i := range set {
		if kid != "" && set[i].Kid == kid {
			found = &set[i]
			break
		}
	}
	if found == nil {
		return nil, ErrUnknownKey
	}
	entry := &cachedKey{fetched: now, used: now}
	if key, err := found.rsa(); err == nil {
		entry.key = key
	}
	k.keys[kid] = entry
	k.evict()
	if entry.key == nil {
		return nil, ErrNotRSA
	}
	return entry.key, nil
}

func (k *KeySet) evict() {
	for len(k.keys) > keyCacheSize {
		oldest, at := "", time.Time{}
		for id, c := range k.keys {
			if at.IsZero() || c.used.Before(at) {
				oldest, at = id, c.used
			}
		}
		delete(k.keys, oldest)
	}
}

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

func (j *jwk) rsa() (*rsa.PublicKey, error) {
	if j.Kty != "RSA" {
		return nil, ErrNotRSA
	}
	// Base64url as java.util.Base64.getUrlDecoder reads it: the padding is optional.
	n, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(j.N, "="))
	if err != nil || len(n) == 0 {
		return nil, ErrNotRSA
	}
	e, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(j.E, "="))
	if err != nil || len(e) == 0 || len(e) > 4 {
		return nil, ErrNotRSA
	}
	exponent := 0
	for _, b := range e {
		exponent = exponent<<8 | int(b)
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: exponent}, nil
}

func (k *KeySet) fetch(ctx context.Context) ([]jwk, error) {
	ctx, cancel := context.WithTimeout(ctx, keyFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.url, nil)
	if err != nil {
		return nil, errKeysNotFetch
	}
	req.Header.Set("Accept", "application/json")
	resp, err := k.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %T", errKeysNotFetch, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: status %d", errKeysNotFetch, resp.StatusCode)
	}
	var doc struct {
		Keys []jwk `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, keySetBodyLimit)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("%w: unreadable document", errKeysNotFetch)
	}
	return doc.Keys, nil
}
