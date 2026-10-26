package server

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// newPanicTestWorker creates a pending run and the worker StartRun would have
// registered for it, backed by a real status store.
func newPanicTestWorker(t *testing.T, runID string) (*status.StatusStore, *AgentWorker) {
	t.Helper()
	store, err := status.NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.CreateRunWithScenarioID(runID, "scenario", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatalf("CreateRunWithScenarioID() error = %v", err)
	}
	return store, NewAgentWorker(runID, &scenario.Scenario{ID: "scenario"}, "scenario.yaml", nil, store, false, 0)
}

func firstWord(words []string) string {
	return words[0]
}

func TestAgentServiceRunWorkerSurvivesPanickingRun(t *testing.T) {
	tests := []struct {
		name        string
		body        func(w *AgentWorker)
		wantStatus  string
		wantMessage string
	}{
		{
			name:        "panic settles the run as failed",
			body:        func(*AgentWorker) { panic("simulated engine panic") },
			wantStatus:  "failed",
			wantMessage: "internal error: simulated engine panic",
		},
		{
			name:        "runtime error settles the run as failed",
			body:        func(*AgentWorker) { _ = firstWord(nil) },
			wantStatus:  "failed",
			wantMessage: "internal error: runtime error: index out of range [0] with length 0",
		},
		{
			name: "panic after the run was settled keeps the first terminal state",
			body: func(w *AgentWorker) {
				w.settleRun("cancelled", "Stopped by user")
				panic("late panic")
			},
			wantStatus:  "cancelled",
			wantMessage: "Stopped by user",
		},
		{
			name:       "run that returns normally is unaffected",
			body:       func(w *AgentWorker) { w.settleRun("completed", "") },
			wantStatus: "completed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const runID = "run-panics"
			store, worker := newPanicTestWorker(t, runID)
			service := &AgentService{statusStore: store, workers: map[string]*AgentWorker{runID: worker}}
			service.workerWG.Add(1)
			if got := service.ActiveRunCount(); got != 1 {
				t.Fatalf("active run count before the run = %d, want 1", got)
			}
			runCtx, cancelRun := context.WithCancel(context.Background())
			defer cancelRun()

			// A panic that escapes runWorker would end this test binary.
			go service.runWorker(runCtx, cancelRun, worker, func(context.Context) { tt.body(worker) })

			finished := make(chan struct{})
			go func() {
				service.workerWG.Wait()
				close(finished)
			}()
			select {
			case <-finished:
			case <-time.After(testWaitTimeout):
				t.Fatal("worker goroutine did not finish")
			}

			run, err := store.GetRun(runID)
			if err != nil {
				t.Fatalf("GetRun() error = %v", err)
			}
			if run.Status != tt.wantStatus || run.ErrorMessage != tt.wantMessage || run.CompletedAt == nil {
				t.Fatalf("run = status %q message %q completed %v, want %q %q with a completion time",
					run.Status, run.ErrorMessage, run.CompletedAt, tt.wantStatus, tt.wantMessage)
			}
			if got := service.ActiveRunCount(); got != 0 {
				t.Fatalf("active run count after the run = %d, want 0", got)
			}
			if runCtx.Err() == nil {
				t.Fatal("run context was not cancelled when the worker finished")
			}
			select {
			case <-worker.done:
			default:
				t.Fatal("worker was not marked done")
			}
		})
	}
}

func TestAgentWorkerRunGuardedLogsPanicValueAndStack(t *testing.T) {
	var output bytes.Buffer
	previous := log.Logger
	log.Logger = zerolog.New(&output)
	t.Cleanup(func() { log.Logger = previous })

	_, worker := newPanicTestWorker(t, "run-panic-log")
	worker.runGuarded(context.Background(), func(context.Context) {
		panic(errors.New("boom from the engine"))
	})

	logged := output.String()
	for _, want := range []string{
		`"level":"error"`,
		`"run_id":"run-panic-log"`,
		"boom from the engine",
		// The stack is captured where the panic happened, not in the guard.
		"TestAgentWorkerRunGuardedLogsPanicValueAndStack",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("panic log is missing %q:\n%s", want, logged)
		}
	}
}
