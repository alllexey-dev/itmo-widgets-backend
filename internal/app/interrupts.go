package app

import "sync"

// interrupts tells the long-polls (GET /api/client/events) when this process stops serving them: when the shutdown
// begins and when the lease is lost. current is the channel of the present term; it is closed by fire and replaced by
// an open one when the instance becomes active again. A poll that parks while the channel is closed answers at once,
// which is right on a standby: the entry routes agents to the active instance.
type interrupts struct {
	mu     sync.Mutex
	ch     chan struct{}
	closed bool
}

func newInterrupts() *interrupts { return &interrupts{ch: make(chan struct{})} }

func (i *interrupts) current() <-chan struct{} {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.ch
}

// fire closes the present channel, once.
func (i *interrupts) fire() {
	i.mu.Lock()
	defer i.mu.Unlock()
	if !i.closed {
		close(i.ch)
		i.closed = true
	}
}

// renew opens a new channel after fire; a no-op while the present one is open.
func (i *interrupts) renew() {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed {
		i.ch, i.closed = make(chan struct{}), false
	}
}
