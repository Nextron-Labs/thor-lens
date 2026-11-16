package engine

import (
	"context"
	"fmt"
	"sync"
)

// ControlState represents the agent execution state
type ControlState string

const (
	StateIdle     ControlState = "idle"
	StateRunning  ControlState = "running"
	StatePaused   ControlState = "paused"
	StateStopping ControlState = "stopping"
	StateStopped  ControlState = "stopped"
	StateComplete ControlState = "complete"
	StateFailed   ControlState = "failed"
)

// controller is the engine's control state. Pause, Resume and Stop change it
// from any goroutine, the run reads it at its control points, and mu guards
// it together with the state change callback.
type controller struct {
	state    ControlState
	resumed  chan struct{} // closed by Resume to release a paused engine; replaced by every Pause
	stopCh   chan struct{}
	stopOnce sync.Once // Run resets the state, so the state alone cannot guard closing stopCh
	mu       sync.RWMutex

	onStateChange func(state ControlState)
}

// checkControlPoint checks for pause/stop signals
func (e *Engine) checkControlPoint(ctx context.Context) error {
	for {
		// The state and the channel that ends the current pause are read
		// together: a Resume that lands before the select below has already
		// closed that channel, so it cannot be missed.
		e.control.mu.RLock()
		state, resumed := e.control.state, e.control.resumed
		e.control.mu.RUnlock()

		switch state {
		case StatePaused:
			e.thinkingLog.Add(PhasePaused, "Agent paused", "Waiting for resume...")
			// Time spent paused does not count against max_runtime.
			e.runClock.pause()
			select {
			case <-resumed:
				e.runClock.resume()
				e.thinkingLog.Add(PhaseResumed, "Agent resumed", "Continuing investigation...")
				continue // Resume has moved the state on; evaluate it again
			case <-e.control.stopCh:
				return ErrStopped
			case <-ctx.Done():
				return ctx.Err()
			}
		case StateStopping, StateStopped:
			return ErrStopped
		}

		// Also check for stop signal without blocking
		select {
		case <-e.control.stopCh:
			return ErrStopped
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
}

// Control methods

// Pause pauses the engine after the current step
func (e *Engine) Pause() error {
	e.control.mu.Lock()
	if state := e.control.state; state != StateRunning {
		e.control.mu.Unlock()
		return fmt.Errorf("cannot pause: engine is %s", state)
	}
	e.control.state = StatePaused
	e.control.resumed = make(chan struct{})
	e.control.mu.Unlock()

	e.notifyStateChange(StatePaused)
	return nil
}

// Resume resumes a paused engine. The state changes immediately: an engine
// that has not reached its control point yet never pauses, and one that is
// parked there is released.
func (e *Engine) Resume() error {
	e.control.mu.Lock()
	if state := e.control.state; state != StatePaused {
		e.control.mu.Unlock()
		return fmt.Errorf("cannot resume: engine is %s", state)
	}
	e.control.state = StateRunning
	close(e.control.resumed)
	e.control.mu.Unlock()

	e.notifyStateChange(StateRunning)
	return nil
}

// Stop stops the engine gracefully
func (e *Engine) Stop() error {
	e.control.mu.Lock()
	if state := e.control.state; state == StateStopping || state == StateStopped || state == StateComplete {
		e.control.mu.Unlock()
		return nil
	}
	e.control.state = StateStopping
	e.control.stopOnce.Do(func() { close(e.control.stopCh) })
	e.control.mu.Unlock()

	e.notifyStateChange(StateStopping)
	return nil
}

// GetControlState returns the current control state
func (e *Engine) GetControlState() ControlState {
	return e.getControlState()
}

func (e *Engine) getControlState() ControlState {
	e.control.mu.RLock()
	defer e.control.mu.RUnlock()
	return e.control.state
}

func (e *Engine) setControlState(state ControlState) {
	e.control.mu.Lock()
	e.control.state = state
	e.control.mu.Unlock()

	e.notifyStateChange(state)
}

// notifyStateChange reports a state change to the registered callback. It runs
// on the goroutine that made the change (the engine's for Run, the caller's for
// Pause, Resume and Stop) and must not be called with the control lock held.
func (e *Engine) notifyStateChange(state ControlState) {
	e.control.mu.RLock()
	onStateChange := e.control.onStateChange
	e.control.mu.RUnlock()

	if onStateChange != nil {
		onStateChange(state)
	}
}

// SetOnStateChange sets the state change callback
func (e *Engine) SetOnStateChange(fn func(ControlState)) {
	e.control.mu.Lock()
	e.control.onStateChange = fn
	e.control.mu.Unlock()
}
