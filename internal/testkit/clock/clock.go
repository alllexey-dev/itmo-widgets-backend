// Package clock is the fake clock of tests.
package clock

import (
	"sync"
	"time"

	platform "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
)

// Fake is a clock that moves only when a test moves it.
type Fake struct {
	mu  sync.Mutex
	now time.Time
}

// At starts a fake clock at t.
func At(t time.Time) *Fake { return &Fake{now: t} }

// Default starts a fake clock at noon Moscow time of 2026-10-05, the instant the contract samples use.
func Default() *Fake { return At(time.Date(2026, 10, 5, 12, 0, 0, 0, platform.Moscow)) }

func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now.In(platform.Moscow)
}

// Set moves the clock to t.
func (f *Fake) Set(t time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = t
}

// Advance moves the clock forward by d.
func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}
