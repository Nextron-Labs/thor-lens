package engine

import (
	"context"
	"errors"
	"testing"
	"time"
)

// awaitParkedAtControlPoint blocks until checkControlPoint has recorded that
// the engine paused, which means the goroutine is about to wait for a wake-up.
func awaitParkedAtControlPoint(t *testing.T, e *Engine) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, entry := range e.thinkingLog.GetAll() {
			if entry.Phase == PhasePaused {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("engine never reached its paused control point")
}

func hasThinkingPhase(e *Engine, phase ThinkingPhase) bool {
	for _, entry := range e.thinkingLog.GetAll() {
		if entry.Phase == phase {
			return true
		}
	}
	return false
}

func TestEarlyResumeDoesNotParkEngineAtNextControlPoint(t *testing.T) {
	// Pause only takes effect when the engine reaches its next control point,
	// which can be minutes away. A Resume that arrives first must not be lost.
	e := newLoopTestEngine(nil)

	if err := e.Pause(); err != nil {
		t.Fatalf("Pause() error = %v", err)
	}
	if err := e.Resume(); err != nil {
		t.Fatalf("Resume() error = %v", err)
	}
	if got := e.GetControlState(); got != StateRunning {
		t.Errorf("control state after Resume() = %s, want %s", got, StateRunning)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := e.checkControlPoint(ctx); err != nil {
		t.Fatalf("checkControlPoint() after an early Resume = %v; the engine parked and would wait for a second Resume", err)
	}
}

func TestResumeReleasesEngineParkedAtControlPoint(t *testing.T) {
	e := newLoopTestEngine(nil)
	if err := e.Pause(); err != nil {
		t.Fatalf("Pause() error = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- e.checkControlPoint(ctx) }()
	awaitParkedAtControlPoint(t, e)

	if err := e.Resume(); err != nil {
		t.Fatalf("Resume() error = %v", err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("checkControlPoint() = %v, want nil after Resume()", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Resume() did not release the parked engine")
	}
	if got := e.GetControlState(); got != StateRunning {
		t.Fatalf("control state after the engine resumed = %s, want %s", got, StateRunning)
	}
	if !hasThinkingPhase(e, PhaseResumed) {
		t.Fatal("thinking log has no resumed entry")
	}
}

func TestStopReleasesEngineParkedAtControlPoint(t *testing.T) {
	e := newLoopTestEngine(nil)
	if err := e.Pause(); err != nil {
		t.Fatalf("Pause() error = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- e.checkControlPoint(ctx) }()
	awaitParkedAtControlPoint(t, e)

	if err := e.Stop(); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	select {
	case err := <-result:
		if !errors.Is(err, ErrStopped) {
			t.Fatalf("checkControlPoint() = %v, want ErrStopped", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop() did not release the parked engine")
	}
	if err := e.Resume(); err == nil {
		t.Fatal("Resume() succeeded on a stopped engine")
	}
}

func TestContextCancelReleasesEngineParkedAtControlPoint(t *testing.T) {
	e := newLoopTestEngine(nil)
	if err := e.Pause(); err != nil {
		t.Fatalf("Pause() error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- e.checkControlPoint(ctx) }()
	awaitParkedAtControlPoint(t, e)

	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("checkControlPoint() = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("context cancellation did not release the parked engine")
	}
}

func TestRepeatedPauseResumeNeverStrandsEngine(t *testing.T) {
	e := newLoopTestEngine(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	stopChecking := make(chan struct{})
	checkerDone := make(chan error, 1)
	go func() {
		for {
			select {
			case <-stopChecking:
				checkerDone <- nil
				return
			default:
			}
			if err := e.checkControlPoint(ctx); err != nil {
				checkerDone <- err
				return
			}
		}
	}()

	for i := 0; i < 2000; i++ {
		if err := e.Pause(); err != nil {
			t.Fatalf("Pause() #%d error = %v", i, err)
		}
		if err := e.Resume(); err != nil {
			t.Fatalf("Resume() #%d error = %v", i, err)
		}
	}
	close(stopChecking)

	select {
	case err := <-checkerDone:
		if err != nil {
			t.Fatalf("checkControlPoint() = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the engine stayed parked after the final Resume()")
	}
}
