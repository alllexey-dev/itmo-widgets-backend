package ratelimit

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fake "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
)

var start = time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)

// step is one call of a scenario: the clock moves by advance first, then key asks.
type step struct {
	advance time.Duration
	key     string
	want    bool
}

func TestWindow(t *testing.T) {
	tests := []struct {
		name   string
		limit  int
		window time.Duration
		at     time.Time
		steps  []step
	}{
		{
			// WindowLimiterTest: each key gets the limit per window and a new window starts over.
			name: "each key gets the limit per window and a new window starts over", limit: 2, window: time.Minute, at: start,
			steps: []step{
				{0, "a", true}, {0, "a", true}, {0, "a", false}, {0, "b", true},
				{time.Minute, "a", true},
			},
		},
		{
			name: "a denied attempt is not counted", limit: 1, window: time.Minute, at: start,
			steps: []step{
				{0, "a", true}, {0, "a", false}, {0, "a", false}, {0, "a", false},
				{time.Minute, "a", true}, {0, "a", false},
			},
		},
		{
			// 09:00:50 is in the window 09:00:00..09:01:00, which ends 10 s later, not 60 s after the first call.
			name: "windows are aligned to the epoch, not to the first call", limit: 1, window: time.Minute, at: start.Add(50 * time.Second),
			steps: []step{
				{0, "a", true}, {9 * time.Second, "a", false},
				{time.Second, "a", true}, {59 * time.Second, "a", false},
				{time.Second, "a", true},
			},
		},
		{
			name: "an hour window turns over on the UTC hour", limit: 2, window: time.Hour, at: start.Add(59*time.Minute + 59*time.Second),
			steps: []step{
				{0, "a", true}, {0, "a", true}, {0, "a", false},
				{time.Second, "a", true}, {0, "a", true}, {0, "a", false},
			},
		},
		{
			name: "a one second window", limit: 1, window: time.Second, at: start.Add(400 * time.Millisecond),
			steps: []step{
				{0, "c", true}, {599 * time.Millisecond, "c", false}, {time.Millisecond, "c", true},
			},
		},
		{
			name: "a window that is not a whole number of seconds", limit: 1, window: 1500 * time.Millisecond, at: time.UnixMilli(3000),
			steps: []step{
				{0, "a", true}, {1499 * time.Millisecond, "a", false}, {time.Millisecond, "a", true},
			},
		},
		{
			// floorMod: -500 ms is in the window -1000..0.
			name: "instants before the epoch", limit: 1, window: time.Second, at: time.UnixMilli(-500),
			steps: []step{
				{0, "a", true}, {499 * time.Millisecond, "a", false}, {time.Millisecond, "a", true},
			},
		},
		{
			name: "a limit of zero never allows", limit: 0, window: time.Minute, at: start,
			steps: []step{{0, "a", false}, {time.Minute, "a", false}},
		},
		{
			name: "a skipped window does not carry its count", limit: 1, window: time.Minute, at: start,
			steps: []step{{0, "a", true}, {5 * time.Minute, "a", true}, {0, "a", false}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := fake.At(tt.at)
			w := NewWindow(tt.limit, tt.window, c)
			for i, s := range tt.steps {
				c.Advance(s.advance)
				if got := w.Allow(s.key); got != s.want {
					t.Fatalf("step %d: Allow(%q) at %s = %v, want %v", i, s.key, c.Now().UTC().Format(time.RFC3339Nano), got, s.want)
				}
			}
		})
	}
}

func TestWindowDropsPastWindowsOverTheBound(t *testing.T) {
	c := fake.At(start)
	w := NewWindow(1, time.Minute, c)
	for i := range MaxKeys {
		w.Allow("old" + strconv.Itoa(i))
	}
	// At the bound nothing goes, even though every other key is of a past window.
	c.Advance(time.Minute)
	if !w.Allow("old0") {
		t.Fatal("a key was denied in its new window")
	}
	if got := len(w.windows); got != MaxKeys {
		t.Fatalf("keys at the bound = %d, want %d", got, MaxKeys)
	}
	// Over the bound every key of a past window goes; the keys of the current window stay with their counts.
	if !w.Allow("new") {
		t.Fatal("a new key was denied")
	}
	if got := len(w.windows); got != 2 {
		t.Fatalf("keys after the prune = %d, want 2", got)
	}
	if w.Allow("new") || w.Allow("old0") {
		t.Fatal("a key of the current window lost its count in the prune")
	}
	if !w.Allow("old1") {
		t.Fatal("a pruned key did not start over")
	}
}

func TestWindowKeepsEveryKeyOfTheCurrentWindow(t *testing.T) {
	w := NewWindow(1, time.Minute, fake.At(start))
	for i := range MaxKeys + 5 {
		w.Allow("key" + strconv.Itoa(i))
	}
	if got := len(w.windows); got != MaxKeys+5 {
		t.Fatalf("keys = %d, want %d", got, MaxKeys+5)
	}
	if w.Allow("key0") {
		t.Fatal("a key of the current window was dropped")
	}
}

func TestWindowIsSafeForConcurrentUse(t *testing.T) {
	const limit, callers, calls = 100, 16, 50
	w := NewWindow(limit, time.Hour, fake.At(start))
	var allowed atomic.Int64
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range calls {
				if w.Allow("shared") {
					allowed.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	if got := allowed.Load(); got != limit {
		t.Fatalf("allowed = %d, want %d", got, limit)
	}
}

func TestNewWindowRefusesAWindowUnderAMillisecond(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	NewWindow(1, 999*time.Microsecond, fake.At(start))
}

func TestWindowAllowNIsAllOrNothing(t *testing.T) {
	c := fake.At(start)
	w := NewWindow(100, time.Hour, c)
	for i, s := range []struct {
		n    int
		want bool
	}{{50, true}, {51, false}, {0, true}, {50, true}, {0, true}, {1, false}} {
		if got := w.AllowN("a", s.n); got != s.want {
			t.Fatalf("step %d: %t", i, got)
		}
	}
	if !w.AllowN("b", 100) {
		t.Fatal("another key shares the allowance")
	}
	c.Advance(time.Hour)
	if !w.AllowN("a", 100) {
		t.Fatal("a new window starts over")
	}
}
