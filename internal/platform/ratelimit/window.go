// Package ratelimit is the in-memory request limiter of Backend, a port of the Kotlin WindowLimiter
// (docs/go-rewrite/platform.md, "Rate limiting and client address").
//
// Rules:
//
//   - A Window allows at most limit acquisitions per key in each fixed window of the clock.
//   - Windows are aligned to the Unix epoch: a window starts at millis - floorMod(millis, window), so a one-minute
//     window turns over on the UTC minute and a one-hour window on the UTC hour. They do not slide and do not start
//     at the first request of a key.
//   - A denied attempt is not counted.
//   - The state lives in the memory of this process: two instances each allow the limit, and a restart starts over.
//     With one active instance that is a short burst allowance after a failover.
//   - Once more than MaxKeys keys are held, every key whose window is older than the current one is dropped.
//
// The limiter only answers yes or no. Kotlin has no retry-after: every 429 is answered without a Retry-After
// header, and the text of the answer belongs to the caller.
package ratelimit

import (
	"sync"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
)

// MaxKeys is the number of keys a Window holds before it drops the keys of past windows.
const MaxKeys = 10_000

// Window is a fixed-window limiter. It is safe for concurrent use.
type Window struct {
	limit  int
	window int64 // milliseconds
	clock  clock.Clock

	mu      sync.Mutex
	windows map[string]slot
}

type slot struct {
	start int64 // the window's first millisecond since the Unix epoch
	count int
}

// NewWindow allows limit acquisitions per key in each window. The window is counted in whole milliseconds and must
// be at least one: a shorter one is a programming error and panics (Kotlin fails on the first acquisition). A limit
// of zero or less never allows anything.
func NewWindow(limit int, window time.Duration, c clock.Clock) *Window {
	if window < time.Millisecond {
		panic("ratelimit: the window must be at least one millisecond")
	}
	return &Window{limit: limit, window: window.Milliseconds(), clock: c, windows: map[string]slot{}}
}

// Allow takes one acquisition for key in the current window and reports whether the limit allowed it. The Kotlin
// name is tryAcquire; a key that is not a string there (a UUID) is its text form here.
func (w *Window) Allow(key string) bool { return w.AllowN(key, 1) }

// AllowN is Allow for n acquisitions at once, n not negative: all of them or none.
func (w *Window) AllowN(key string, n int) bool {
	now := w.clock.Now().UnixMilli()
	start := now - floorMod(now, w.window)

	w.mu.Lock()
	defer w.mu.Unlock()
	current, ok := w.windows[key]
	if !ok || current.start != start {
		current = slot{start: start}
	}
	allowed := current.count+n <= w.limit
	if allowed {
		current.count += n
	}
	w.windows[key] = current
	if len(w.windows) > MaxKeys {
		for k, s := range w.windows {
			if s.start < start {
				delete(w.windows, k)
			}
		}
	}
	return allowed
}

// floorMod is Math.floorMod: the remainder has the sign of the divisor, so instants before the epoch align too.
func floorMod(a, b int64) int64 {
	m := a % b
	if m < 0 {
		m += b
	}
	return m
}
