package ingest

import (
	"sync"
	"time"
)

// frameBudget bounds the memory of frames that are being received or
// processed. A frame takes budget before its buffer is allocated or enlarged
// and returns all of it once the frame is processed or dropped, so a sender
// that stalls mid-frame holds only the buffer it has already filled.
//
// Frames that take budget piece by piece could block each other: if partly
// received frames hold the whole pool and each waits for more, none finishes.
// One frame at a time may therefore grow past an exhausted pool (the
// overdraft), which is bounded by the record size limit and kept outside the
// pool.
type frameBudget struct {
	mu        sync.Mutex
	available int
	released  chan struct{} // made by a waiting frame, closed when bytes return to the pool
	overdraft chan struct{} // holds a token while one frame grows past the pool
}

func newFrameBudget(pool int) *frameBudget {
	return &frameBudget{available: pool, overdraft: make(chan struct{}, 1)}
}

// frameCharge is the part of the budget that one frame holds.
type frameCharge struct {
	budget    *frameBudget
	cancel    <-chan struct{}
	bytes     int
	overdraft bool
}

// grow takes n more bytes for the frame. It waits until the pool has n bytes
// or the overdraft is free, and fails with ErrClosed if cancel closes first.
// It returns how long it waited.
func (c *frameCharge) grow(n int) (time.Duration, error) {
	if c.overdraft {
		return 0, nil
	}
	var started time.Time
	for {
		c.budget.mu.Lock()
		if c.budget.available >= n {
			c.budget.available -= n
			c.budget.mu.Unlock()
			c.bytes += n
			if started.IsZero() {
				return 0, nil
			}
			return time.Since(started), nil
		}
		if c.budget.released == nil {
			c.budget.released = make(chan struct{})
		}
		released := c.budget.released
		c.budget.mu.Unlock()
		if started.IsZero() {
			started = time.Now()
		}
		select {
		case c.budget.overdraft <- struct{}{}:
			c.overdraft = true
			return time.Since(started), nil
		case <-released:
		case <-c.cancel:
			return time.Since(started), ErrClosed
		}
	}
}

// release returns everything the frame holds.
func (c *frameCharge) release() {
	if c.bytes > 0 {
		c.budget.mu.Lock()
		c.budget.available += c.bytes
		if c.budget.released != nil {
			close(c.budget.released)
			c.budget.released = nil
		}
		c.budget.mu.Unlock()
		c.bytes = 0
	}
	if c.overdraft {
		<-c.budget.overdraft
		c.overdraft = false
	}
}
