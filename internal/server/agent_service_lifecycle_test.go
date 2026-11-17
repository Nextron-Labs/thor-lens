package server

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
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

// A start reads the service's MCP URL and assessment store under the lock
// their setters take. The race detector reports a read without it.
func TestAgentRunStartReadsTheServiceSettingsUnderItsLock(t *testing.T) {
	_, service := newAgentStartTestHandler(t, agentStartTestScenarios)
	// The 20 starts below test the settings' lock, not the cap of active
	// runs: on a slow machine a run can still be active at the next start.
	service.SetMaxActiveRuns(MaxAgentRunsLimit)
	annotations, err := storage.NewAnnotationsStore(service.caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = annotations.Close() })

	stop := make(chan struct{})
	setting := make(chan struct{})
	go func() {
		defer close(setting)
		for {
			select {
			case <-stop:
				return
			default:
				service.SetAssessmentStore(annotations)
				service.SetMCPServerURL("http://127.0.0.1:1/mcp")
			}
		}
	}()
	for range 20 {
		if _, err := service.StartRun(context.Background(), "mission.yaml", &config.Config{}, true, 0); err != nil {
			t.Errorf("StartRun() error = %v", err)
		}
	}
	close(stop)
	<-setting
	if err := service.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

// holdStatusWriteLock takes the write lock of the case's status database
// through a second connection, so that the next write there waits for it
// (up to the store's busy timeout). The returned function releases it.
func holdStatusWriteLock(t *testing.T, caseDir string) func() {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(caseDir, "agent_status.sqlite"))
	if err != nil {
		t.Fatalf("open status database: %v", err)
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatalf("connect to the status database: %v", err)
	}
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("lock the status database: %v", err)
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
			_ = conn.Close()
			_ = db.Close()
		})
	}
	t.Cleanup(release)
	return release
}

// createRunFunction is in the stack of a goroutine that writes a run record.
const createRunFunction = "status.(*StatusStore).CreateRunWithLimits("

// goroutineIsIn reports whether the stack of some goroutine contains function.
func goroutineIsIn(function string) bool {
	stacks := make([]byte, 1<<16)
	for {
		n := runtime.Stack(stacks, true)
		if n < len(stacks) {
			return bytes.Contains(stacks[:n], []byte(function))
		}
		stacks = make([]byte, 2*len(stacks))
	}
}

// waitForGoroutineIn waits until some goroutine is in function.
func waitForGoroutineIn(t *testing.T, function, what string) {
	t.Helper()
	for deadline := time.Now().Add(testWaitTimeout); !goroutineIsIn(function); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// A start writes its run record without holding the service's lock. Every
// reader of the service takes that lock (the active run count of app-state,
// the run controls, the thinking log), so with the lock held they all waited
// for the database, up to its 5 s busy timeout.
func TestAgentRunStartWritesTheRunWithoutHoldingTheServiceLock(t *testing.T) {
	_, service := newAgentStartTestHandler(t, agentStartTestScenarios)
	release := holdStatusWriteLock(t, service.caseDir)
	started := make(chan error, 1)
	go func() {
		_, err := service.StartRun(context.Background(), "mission.yaml", &config.Config{}, true, 0)
		started <- err
	}()
	waitForGoroutineIn(t, createRunFunction, "the start to wait for the status database")

	counted := make(chan int, 1)
	go func() { counted <- service.ActiveRunCount() }()
	<-counted
	if !goroutineIsIn(createRunFunction) {
		t.Error("the active run count answered only after the start stopped waiting for the database")
	}

	release()
	if err := <-started; err != nil {
		t.Errorf("StartRun() error = %v", err)
	}
}

// A close that begins while a start writes its run record refuses new runs at
// once, waits for the start and ends its run as interrupted by the closed
// service case.
func TestAgentServiceCloseDuringAStartInterruptsTheRun(t *testing.T) {
	_, service := newAgentStartTestHandler(t, agentStartTestScenarios)
	release := holdStatusWriteLock(t, service.caseDir)
	type start struct {
		runID string
		err   error
	}
	started := make(chan start, 1)
	go func() {
		runID, err := service.StartRun(context.Background(), "mission.yaml", &config.Config{}, true, 0)
		started <- start{runID, err}
	}()
	waitForGoroutineIn(t, createRunFunction, "the start to wait for the status database")

	closed := make(chan error, 1)
	go func() { closed <- service.Close() }()
	closing := func() bool {
		service.mu.RLock()
		defer service.mu.RUnlock()
		return service.closing
	}
	for deadline := time.Now().Add(testWaitTimeout); !closing(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the close did not begin")
		}
	}

	release()
	result := <-started
	if result.err != nil {
		t.Fatalf("StartRun() error = %v", result.err)
	}
	if err := <-closed; err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	requireRunInterruptedByTheClose(t, service.caseDir, result.runID)
}
