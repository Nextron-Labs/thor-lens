package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// newAgentCaseHost returns a case host whose active runtime has an agent
// service and nothing else.
func newAgentCaseHost(t *testing.T) (*caseHost, *AgentService) {
	t.Helper()
	service, err := NewAgentService(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("NewAgentService() error = %v", err)
	}
	t.Cleanup(func() { _ = service.Close() })
	runtime := &caseRuntime{meta: &timeline.CaseMeta{CaseName: "agent-case"}, agentService: service}
	return &caseHost{serviceCase: serviceCase{runtime: runtime}}, service
}

// registerAgentRun registers a running run with service as StartRun does and
// runs body as its worker. A body that returns on its own settles the run the
// way Run settles a cancelled one.
func registerAgentRun(t *testing.T, service *AgentService, runID string, body func(context.Context)) (*AgentWorker, context.Context) {
	t.Helper()
	if err := service.statusStore.CreateRunWithScenarioID(runID, "scenario", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	if err := service.statusStore.UpdateRunStatus(runID, "running", ""); err != nil {
		t.Fatal(err)
	}
	worker := NewAgentWorker(runID, &scenario.Scenario{ID: "scenario"}, "scenario.yaml", nil, service.statusStore, false, 0)
	runCtx, cancelRun := context.WithCancel(context.Background())
	t.Cleanup(cancelRun)
	worker.SetRunCancel(cancelRun)
	service.mu.Lock()
	service.workers[runID] = worker
	service.workerWG.Add(1)
	service.mu.Unlock()
	go service.runWorker(runCtx, cancelRun, worker, func(ctx context.Context) {
		body(ctx)
		worker.settleRun("cancelled", worker.cancellationMessage())
	})
	return worker, runCtx
}

// workUntilStopped is the body of a worker that works until its run is
// stopped.
func workUntilStopped(ctx context.Context) { <-ctx.Done() }

// requireRunInterruptedByTheClose checks, in the case's status database, that
// the run ended as interrupted by the closed service case.
func requireRunInterruptedByTheClose(t *testing.T, caseDir, runID string) {
	t.Helper()
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if run.Status != "cancelled" || run.ErrorMessage != shutdownInterruptionMessage {
		t.Errorf("run = status %q, message %q; want cancelled by the closed service case", run.Status, run.ErrorMessage)
	}
}

// The service's shutdown first cancels the case's requests, MCP included,
// and closes the case only after the HTTP servers have stopped. Its AI runs
// stop in that first step: left running, they would spend model calls on tool
// calls that MCP now refuses.
func TestShutdownStopsAgentRunsWithTheCaseRequests(t *testing.T) {
	host, service := newAgentCaseHost(t)
	const runID = "run-shutdown"
	_, runCtx := registerAgentRun(t, service, runID, workUntilStopped)

	host.cancelActiveCaseRequests()
	if runCtx.Err() == nil {
		t.Error("the AI run still works after the shutdown cancelled the case's requests")
	}

	host.Close()
	requireRunInterruptedByTheClose(t, service.caseDir, runID)
}

// An operator's close stops the case's AI runs before it waits for the
// requests and operations in flight to return.
func TestCaseCloseStopsAgentRunsBeforeItWaitsForRequests(t *testing.T) {
	host, service := newAgentCaseHost(t)
	const runID = "run-close"
	_, runCtx := registerAgentRun(t, service, runID, workUntilStopped)
	// An operation in flight, such as a receiver publication, holds the close
	// until it returns.
	release, acquired := host.runtime.acquireOperation()
	if !acquired {
		t.Fatal("acquireOperation() = false, want the active runtime")
	}
	t.Cleanup(release)

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		host.deactivateCase(true)
	}()
	waitForLifecycleSignal(t, runCtx.Done(), "the close to stop the AI run while an operation is in flight")

	release()
	waitForLifecycleSignal(t, closed, "the close to return after the operation")
	requireRunInterruptedByTheClose(t, service.caseDir, runID)
}

// A stop records the run as cancelled at once, but its worker can still write
// annotations until it has returned. Undoing the run's annotations in between
// would leave what the worker writes last, so it is refused until then.
func TestUndoingAStoppedRunWaitsForItsWorker(t *testing.T) {
	caseDir := t.TempDir()
	service, err := NewAgentService(caseDir, t.TempDir())
	if err != nil {
		t.Fatalf("NewAgentService() error = %v", err)
	}
	t.Cleanup(func() { _ = service.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = annotations.Close() })
	service.SetAssessmentStore(annotations)
	handler := &APIHandler{annotations: annotations, agentService: service}

	const runID = "run-stopping"
	unwound := make(chan struct{})
	worker, _ := registerAgentRun(t, service, runID, func(ctx context.Context) {
		<-ctx.Done()
		<-unwound
	})
	if err := annotations.AddTagWithProvenance("event-1", "suspicious", storage.AnnotationProvenance{RunID: runID, ScenarioID: "scenario"}); err != nil {
		t.Fatal(err)
	}
	undo := func() *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleRevertAgentRunAnnotations, http.MethodPost,
			"/api/agents/runs/"+runID+"/revert-annotations", runID, "")
	}
	currentAnnotations := func() int {
		t.Helper()
		current, err := annotations.GetAnnotationProvenance(storage.AnnotationProvenanceFilter{RunID: runID, CurrentOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		return len(current)
	}

	requireAgentAnswer(t, "stop", serveAgentRequest(handler.HandleStopAgentRun, http.MethodPost,
		"/api/agents/runs/"+runID+"/stop", runID, ""), http.StatusOK, `{"status":"ok"}`)
	requireAgentAnswer(t, "undo while the worker returns", undo(), http.StatusConflict,
		`{"error":"the agent run is still stopping; undo its annotations once it has ended"}`)
	if got := currentAnnotations(); got != 1 {
		t.Errorf("annotations after the refused undo = %d, want the run's 1", got)
	}

	close(unwound)
	waitForLifecycleSignal(t, worker.done, "the worker to return")
	requireAgentStatus(t, "undo after the worker returned", undo(), http.StatusOK)
	if got := currentAnnotations(); got != 0 {
		t.Errorf("annotations after the undo = %d, want none", got)
	}
}
