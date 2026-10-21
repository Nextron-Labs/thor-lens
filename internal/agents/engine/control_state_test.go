package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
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

// newOfflineRunEngine returns an engine whose Run needs neither an LLM nor an
// MCP server: a score-shadow scenario seeds itself from an empty result list.
func newOfflineRunEngine() (*Engine, *scenario.Scenario) {
	e := newLoopTestEngine(nil)
	e.mcpClient = &recordingForensicClient{}
	e.limits.maxRuntime = time.Minute
	sc := &scenario.Scenario{
		ID: "scenario", Name: "scenario", Mission: "mission",
		ScoreShadow: &scenario.ScoreShadowConfig{SeedMinScore: 60, ChildMaxScore: 20},
	}
	return e, sc
}

func TestProgressPollDuringRunStartIsRaceFree(t *testing.T) {
	// The progress endpoint polls the engine from HTTP handler goroutines while
	// Run, on the worker goroutine, replaces the investigation state. This test
	// only detects the problem under -race.
	e, sc := newOfflineRunEngine()

	stopPolling := make(chan struct{})
	polled := make(chan struct{})
	go func() {
		defer close(polled)
		for {
			select {
			case <-stopPolling:
				return
			default:
			}
			_ = e.GetProgress()
			_ = e.HasIncompleteWork()
			_ = e.GetState()
		}
	}()

	if err := e.Run(context.Background(), sc, "run-poll"); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	time.Sleep(20 * time.Millisecond) // keep polling after the state was published
	close(stopPolling)
	<-polled

	if state := e.GetState(); state == nil || state.RunID != "run-poll" {
		t.Fatalf("GetState() = %#v, want the state of run-poll", state)
	}
}

func TestSecondStopAfterRunStartDoesNotPanic(t *testing.T) {
	// Run resets the control state to running even when a Stop arrived before it
	// started, so a later Stop no longer sees a state that says "stopping".
	e := newLoopTestEngine(NewInvestigationState("run", "scenario", "mission", nil))
	e.control.state = StateIdle
	if err := e.Stop(); err != nil {
		t.Fatalf("first Stop() error = %v", err)
	}
	e.setControlState(StateRunning) // what Run does first

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("second Stop() panicked: %v", r)
		}
	}()
	if err := e.Stop(); err != nil {
		t.Fatalf("second Stop() error = %v", err)
	}
	if got := e.GetControlState(); got != StateStopping {
		t.Fatalf("control state after the second Stop() = %s, want %s", got, StateStopping)
	}
}

func TestRunLeavesTerminalControlStateWhenCancelledWhilePaused(t *testing.T) {
	e, sc := newOfflineRunEngine()
	// Pausing from the progress callback parks the engine at the control point
	// right after it popped its first todo.
	e.onProgress = func(TodoProgress) { _ = e.Pause() }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runDone := make(chan error, 1)
	go func() { runDone <- e.Run(ctx, sc, "run-cancelled-while-paused") }()
	awaitParkedAtControlPoint(t, e)
	cancel()

	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelling the context did not end the paused run")
	}
	if got := e.GetControlState(); got != StateComplete {
		t.Fatalf("control state after cancelling a paused run = %s, want %s", got, StateComplete)
	}
	if !e.HasIncompleteWork() {
		t.Fatal("the todo that was pending when the run was cancelled was not preserved")
	}
}

func TestPauseResumeAndStopReportStateChanges(t *testing.T) {
	e := newLoopTestEngine(nil)
	var states []ControlState
	e.SetOnStateChange(func(state ControlState) {
		// The callback runs outside the control lock, so it may read the state.
		if got := e.GetControlState(); got != state {
			t.Errorf("callback for %s saw control state %s", state, got)
		}
		states = append(states, state)
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := e.Pause(); err != nil {
			t.Errorf("Pause() error = %v", err)
		}
		if err := e.Resume(); err != nil {
			t.Errorf("Resume() error = %v", err)
		}
		if err := e.Stop(); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
		if err := e.Pause(); err == nil {
			t.Error("Pause() succeeded on a stopping engine")
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a state-change callback blocked: it must not run while the control lock is held")
	}

	want := []ControlState{StatePaused, StateRunning, StateStopping}
	if len(states) != len(want) {
		t.Fatalf("reported state changes = %v, want %v (rejected transitions are not reported)", states, want)
	}
	for i := range want {
		if states[i] != want[i] {
			t.Fatalf("reported state changes = %v, want %v", states, want)
		}
	}
}

func TestSetOnStateChangeDuringPauseResumeIsRaceFree(t *testing.T) {
	// The worker publishes the engine to the HTTP handlers before it registers
	// its callback, so Pause/Resume can run while SetOnStateChange does.
	e := newLoopTestEngine(nil)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 500; i++ {
			e.SetOnStateChange(func(ControlState) {})
		}
	}()
	for i := 0; i < 500; i++ {
		if err := e.Pause(); err != nil {
			t.Fatalf("Pause() #%d error = %v", i, err)
		}
		if err := e.Resume(); err != nil {
			t.Fatalf("Resume() #%d error = %v", i, err)
		}
	}
	<-done
}

func TestStopBeforeRunEndsTheRunAsStopped(t *testing.T) {
	e, sc := newOfflineRunEngine()
	e.control.state = StateIdle
	if err := e.Stop(); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}

	if err := e.Run(context.Background(), sc, "run-stopped"); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if got := e.GetControlState(); got != StateStopped {
		t.Fatalf("control state after a Stop before Run = %s, want %s", got, StateStopped)
	}
	if err := e.Stop(); err != nil {
		t.Fatalf("Stop() after the run error = %v", err)
	}
}
