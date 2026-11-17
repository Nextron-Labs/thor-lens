package engine

import (
	"context"
	"errors"
	"sync"
	"time"
)

// errMaxRuntime is the cause of a run context that ended because the run was
// active for its max_runtime.
var errMaxRuntime = errors.New("max runtime reached")

// activeClock ends a run's context once the run has been active for its max
// runtime. Time the run spends paused does not count: the engine stops the
// clock while it waits at a control point and starts it again on resume.
type activeClock struct {
	mu        sync.Mutex
	remaining time.Duration
	started   time.Time   // start of the current active stretch
	timer     *time.Timer // nil while paused
	cancel    context.CancelCauseFunc
}

// newActiveClock returns a context that ends with cause errMaxRuntime after
// limit of active time, and the clock that measures it. stop releases both.
func newActiveClock(ctx context.Context, limit time.Duration) (context.Context, *activeClock) {
	ctx, cancel := context.WithCancelCause(ctx)
	clock := &activeClock{remaining: limit, cancel: cancel}
	clock.mu.Lock()
	clock.run()
	clock.mu.Unlock()
	return ctx, clock
}

// run starts an active stretch. The caller holds mu.
func (c *activeClock) run() {
	c.started = time.Now()
	c.timer = time.AfterFunc(c.remaining, func() { c.cancel(errMaxRuntime) })
}

// pause stops the clock. A clock that has already run out stays run out.
func (c *activeClock) pause() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.timer == nil || !c.timer.Stop() {
		return
	}
	c.timer = nil
	c.remaining -= time.Since(c.started)
}

// resume starts the clock again with the active time that is left.
func (c *activeClock) resume() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.timer != nil {
		return
	}
	if c.remaining <= 0 {
		c.cancel(errMaxRuntime)
		return
	}
	c.run()
}

// stop ends the clock and its context.
func (c *activeClock) stop() {
	c.mu.Lock()
	if c.timer != nil {
		c.timer.Stop()
	}
	c.mu.Unlock()
	c.cancel(context.Canceled)
}
