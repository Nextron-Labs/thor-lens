package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// The tests in this file pin the service-case transitions that CLAUDE.md and
// docs/MCP.md describe, through the routes the web interface uses and as
// app-state reports them.

// In the manual policy (no receiver, or --case) only an operator, a browser
// import or --case fills the service case. An operator's close is reported as
// deactivated until the next activation; closing an empty slot is not one.
func TestManualServiceCaseTransitions(t *testing.T) {
	root := t.TempDir()
	casesDir := filepath.Join(root, "cases")
	importServiceCaseFixture(t, casesDir, "manual-case")
	if err := os.MkdirAll(filepath.Join(casesDir, "unreadable-case"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(casesDir, "unreadable-case", "meta.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	host, err := newCaseHost(Config{CasesDir: casesDir, Port: 8080, MCPPort: -1, ScenarioDir: filepath.Join(root, "scenarios")})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	t.Cleanup(host.Close)
	routes := serviceCaseRoutes(host)

	requireServiceCase(t, "start", currentServiceCase(t, routes), "", mcpBindingModeManual, mcpStatusWaitingForServiceCase)
	state := serviceCaseRequest(t, routes, "/api/case/close", "", http.StatusOK)
	requireServiceCase(t, "close without a case", state, "", mcpBindingModeManual, mcpStatusWaitingForServiceCase)

	state = activateServiceCase(t, routes, "manual-case")
	requireServiceCase(t, "activate", state, "manual-case", mcpBindingModeManual, mcpStatusReady)
	state = closeServiceCase(t, routes, state)
	requireServiceCase(t, "close", state, "", mcpBindingModeManual, mcpStatusDeactivated)

	serviceCaseRequest(t, routes, "/api/cases/unreadable-case/activate", "", http.StatusInternalServerError)
	requireServiceCase(t, "failed activation", currentServiceCase(t, routes), "", mcpBindingModeManual, mcpStatusDeactivated)

	state = activateServiceCase(t, routes, "manual-case")
	requireServiceCase(t, "activate again", state, "manual-case", mcpBindingModeManual, mcpStatusReady)
	state = closeServiceCase(t, routes, state)
	requireServiceCase(t, "close again", state, "", mcpBindingModeManual, mcpStatusDeactivated)

	// Shutdown first cancels the case's requests while the runtime is still in
	// the slot (see superviseServers).
	activateServiceCase(t, routes, "manual-case")
	host.cancelActiveCaseRequests()
	requireServiceCase(t, "closing for shutdown", currentServiceCase(t, routes), "", mcpBindingModeManual, mcpStatusDeactivated)
}

// In the receiver policy the projection loop fills the empty slot with the
// receiver's case after its first queryable batch. An operator's close pauses
// that for the rest of the process: an operator's activation restores MCP and
// is reported as manual, and every later close leaves the slot empty.
func TestReceiverServiceCaseTransitions(t *testing.T) {
	host, service, _ := newReceiverActivationTestService(t, t.TempDir(), "receiver-case", true)
	importServiceCaseFixture(t, host.casesDir, "other-case")
	routes := serviceCaseRoutes(host)

	requireServiceCase(t, "before the first batch", currentServiceCase(t, routes), "", mcpBindingModeReceiver, mcpStatusWaitingForFirstBatch)
	if err := service.projectCommittedAndMaybeActivate(context.Background()); err != nil {
		t.Fatalf("project the first batch: %v", err)
	}
	state := currentServiceCase(t, routes)
	requireServiceCase(t, "after the first batch", state, "receiver-case", mcpBindingModeReceiver, mcpStatusReady)

	state = closeServiceCase(t, routes, state)
	requireServiceCase(t, "close", state, "", mcpBindingModeReceiver, mcpStatusDeactivated)
	if err := service.projectCommittedAndMaybeActivate(context.Background()); err != nil {
		t.Fatalf("project after the close: %v", err)
	}
	requireServiceCase(t, "projection after the close", currentServiceCase(t, routes), "", mcpBindingModeReceiver, mcpStatusDeactivated)

	state = activateServiceCase(t, routes, "receiver-case")
	requireServiceCase(t, "operator activates the receiver's case", state, "receiver-case", mcpBindingModeManual, mcpStatusReady)
	host.maybeActivateReceiverCase()
	again := currentServiceCase(t, routes)
	requireServiceCase(t, "projection while the operator's case is active", again, "receiver-case", mcpBindingModeManual, mcpStatusReady)
	if again.MCP.CaseActivationID != state.MCP.CaseActivationID {
		t.Fatalf("activation ID changed from %q to %q without an operator action", state.MCP.CaseActivationID, again.MCP.CaseActivationID)
	}
	state = closeServiceCase(t, routes, state)
	requireServiceCase(t, "close the operator's activation", state, "", mcpBindingModeReceiver, mcpStatusDeactivated)
	host.maybeActivateReceiverCase()
	requireServiceCase(t, "projection after the second close", currentServiceCase(t, routes), "", mcpBindingModeReceiver, mcpStatusDeactivated)

	state = activateServiceCase(t, routes, "other-case")
	requireServiceCase(t, "operator activates another case", state, "other-case", mcpBindingModeManual, mcpStatusReady)
	state = closeServiceCase(t, routes, state)
	requireServiceCase(t, "close the other case", state, "", mcpBindingModeReceiver, mcpStatusDeactivated)
}

// Closing a case an operator activated before the receiver's first batch is
// an operator's close as well: it pauses automatic binding.
func TestReceiverBindingPausesAfterClosingAnotherCase(t *testing.T) {
	host, service, _ := newReceiverActivationTestService(t, t.TempDir(), "receiver-case", true)
	importServiceCaseFixture(t, host.casesDir, "other-case")
	routes := serviceCaseRoutes(host)

	state := activateServiceCase(t, routes, "other-case")
	requireServiceCase(t, "operator activates another case", state, "other-case", mcpBindingModeManual, mcpStatusBlockedByActiveCase)
	if err := service.projectCommittedAndMaybeActivate(context.Background()); err != nil {
		t.Fatalf("project the first batch: %v", err)
	}
	requireServiceCase(t, "first batch while another case is active", currentServiceCase(t, routes), "other-case", mcpBindingModeManual, mcpStatusBlockedByActiveCase)

	state = closeServiceCase(t, routes, state)
	requireServiceCase(t, "close the other case", state, "", mcpBindingModeReceiver, mcpStatusDeactivated)
	host.maybeActivateReceiverCase()
	requireServiceCase(t, "projection after the close", currentServiceCase(t, routes), "", mcpBindingModeReceiver, mcpStatusDeactivated)
}

// The pause is not persisted: a restarted service binds the receiver's
// queryable case again.
func TestReceiverBindingResumesAfterRestart(t *testing.T) {
	root := t.TempDir()
	host, service, _ := newReceiverActivationTestService(t, root, "restart-case", false)
	routes := serviceCaseRoutes(host)
	if err := service.projectCommittedAndMaybeActivate(context.Background()); err != nil {
		t.Fatalf("project the first batch: %v", err)
	}
	state := closeServiceCase(t, routes, currentServiceCase(t, routes))
	requireServiceCase(t, "close", state, "", mcpBindingModeReceiver, mcpStatusDeactivated)
	host.Close()

	casesDir := filepath.Join(root, "cases")
	sourcePath := filepath.Join(root, "receiver.jsonl")
	info, err := os.Stat(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := liveServerTestCheckpoint("restart-case", sourcePath, info.Size(), 1, ingest.LifecycleOpen)
	receiver := &checkpointIngestionReceiver{
		snapshot:   ingest.Snapshot{Summary: checkpoint.Summary, Transport: ingest.TransportIdle},
		checkpoint: checkpoint,
	}
	restarted, err := newCaseHost(receiverActivationTestConfig(casesDir, "restart-case", false))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restarted.Close)
	restartedService, err := newIngestionService(restarted, receiver, "restart-case", "127.0.0.1:9443", "", "tcp")
	if err != nil {
		t.Fatalf("restart the receiver service: %v", err)
	}
	restarted.installIngestionService(restartedService)
	requireServiceCase(t, "after the restart", restarted.appState(), "restart-case", mcpBindingModeReceiver, mcpStatusReady)
}

// While the slot stays empty, app-state reports why the receiver's last
// automatic attempt did not fill it, and a failed activation is logged once
// until the reason changes.
func TestReceiverBindingReportsWhyTheSlotStaysEmpty(t *testing.T) {
	host, service, caseDir := newReceiverActivationTestService(t, t.TempDir(), "reason-case", false)
	if err := service.projectCommitted(context.Background()); err != nil {
		t.Fatalf("project the first batch: %v", err)
	}

	job := &importJobState{job: importJobDTO{ID: "running-import", Status: "importing", Phase: "reading", CaseName: "pending-case"}}
	host.jobsMu.Lock()
	host.jobs[job.job.ID] = job
	host.jobsMu.Unlock()
	host.maybeActivateReceiverCase()
	requireServiceCase(t, "browser import running", host.appState(), "", mcpBindingModeReceiver, mcpStatusBlockedByActiveImport)
	job.update(func(current *importJobDTO) {
		current.Status = "failed"
		current.Phase = "failed"
	})

	// Another service holds the case open, as another process would.
	elsewhere, err := newCaseHost(Config{CasesDir: host.casesDir, Port: 8080, ScenarioDir: host.cfg.ScenarioDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(elsewhere.Close)
	if err := elsewhere.activateCase(caseDir); err != nil {
		t.Fatalf("open the case in another service: %v", err)
	}
	logs := captureLog(t)
	host.maybeActivateReceiverCase()
	host.maybeActivateReceiverCase()
	requireServiceCase(t, "case open elsewhere", host.appState(), "", mcpBindingModeReceiver, mcpStatusActivationFailed)
	requireActivationWarnings(t, logs, 1)

	host.importAdmission.Lock()
	host.maybeActivateReceiverCase()
	host.importAdmission.Unlock()
	requireServiceCase(t, "service operation running", host.appState(), "", mcpBindingModeReceiver, mcpStatusBlockedByOperation)
	waitForReceiverActivationRetry(t, host)
	host.maybeActivateReceiverCase()
	requireServiceCase(t, "case still open elsewhere", host.appState(), "", mcpBindingModeReceiver, mcpStatusActivationFailed)
	requireActivationWarnings(t, logs, 2)

	elsewhere.Close()
	waitForReceiverActivationRetry(t, host)
	host.maybeActivateReceiverCase()
	requireServiceCase(t, "case released", host.appState(), "reason-case", mcpBindingModeReceiver, mcpStatusReady)
}

// The Operations view polls app-state, the case list, the receiver and the
// operations summary. None of that deactivates the service case or changes
// its MCP binding.
func TestOperationsPollingKeepsTheServiceCaseActive(t *testing.T) {
	host, service, _ := newReceiverActivationTestService(t, t.TempDir(), "operations-case", true)
	if err := service.projectCommittedAndMaybeActivate(context.Background()); err != nil {
		t.Fatalf("project the first batch: %v", err)
	}
	server := httptest.NewServer(serviceCaseRoutes(host))
	t.Cleanup(server.Close)
	before := host.appState()
	requireServiceCase(t, "before the polls", before, "operations-case", mcpBindingModeReceiver, mcpStatusReady)
	client := mcpclient.NewClient(server.URL + "/mcp")
	if _, err := client.CallTool(t.Context(), "get_case_info", nil); err != nil {
		t.Fatalf("MCP get_case_info before the polls: %v", err)
	}

	for _, path := range []string{"/api/app-state", "/api/cases", "/api/ingest", "/api/operations", "/api/meta"} {
		response, err := http.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, response.StatusCode)
		}
	}
	host.maybeActivateReceiverCase()

	after := host.appState()
	requireServiceCase(t, "after the polls", after, "operations-case", mcpBindingModeReceiver, mcpStatusReady)
	if after.MCP.CaseActivationID != before.MCP.CaseActivationID {
		t.Fatalf("activation ID changed from %q to %q", before.MCP.CaseActivationID, after.MCP.CaseActivationID)
	}
	if _, err := client.CallTool(t.Context(), "get_case_info", nil); err != nil {
		t.Fatalf("MCP get_case_info after the polls: %v", err)
	}
}

// An operator's close cancels the case's MCP requests and built-in AI runs and
// waits for them before it answers.
func TestExplicitCloseInterruptsMCPRequestsAndAgentRuns(t *testing.T) {
	root := t.TempDir()
	casesDir := filepath.Join(root, "cases")
	caseDir := importServiceCaseFixture(t, casesDir, "interrupted-case")
	scenarioDir := filepath.Join(root, "scenarios")
	if err := os.Mkdir(scenarioDir, 0o755); err != nil {
		t.Fatal(err)
	}
	host, err := newCaseHost(Config{CasesDir: casesDir, Port: 8080, MCPPort: -1, MCPLegacySSE: true, ScenarioDir: scenarioDir})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	t.Cleanup(host.Close)
	routes := serviceCaseRoutes(host)
	state := activateServiceCase(t, routes, "interrupted-case")
	server := httptest.NewServer(routes)
	t.Cleanup(server.Close)

	// A built-in AI run, registered as StartRun registers one, that works
	// until it is stopped.
	host.runtimeMu.RLock()
	agents := host.runtime.agentService
	host.runtimeMu.RUnlock()
	if agents == nil {
		t.Fatal("the case has no agent service")
	}
	const runID = "run-interrupted"
	if err := agents.statusStore.CreateRunWithScenarioID(runID, "scenario", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	if err := agents.statusStore.UpdateRunStatus(runID, "running", ""); err != nil {
		t.Fatal(err)
	}
	worker := NewAgentWorker(runID, &scenario.Scenario{ID: "scenario"}, "scenario.yaml", nil, agents.statusStore, false, 0)
	runCtx, cancelRun := context.WithCancel(context.Background())
	t.Cleanup(cancelRun)
	worker.SetRunCancel(cancelRun)
	agents.mu.Lock()
	agents.workers[runID] = worker
	agents.workerWG.Add(1)
	agents.mu.Unlock()
	go agents.runWorker(runCtx, cancelRun, worker, func(ctx context.Context) { <-ctx.Done() })

	// A legacy SSE stream is a persistent MCP request.
	stream, err := http.Get(server.URL + "/mcp/sse")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Body.Close() })
	if stream.StatusCode != http.StatusOK {
		t.Fatalf("GET /mcp/sse = %d, want 200", stream.StatusCode)
	}
	reader := bufio.NewReader(stream.Body)
	if _, err := reader.ReadString('\n'); err != nil {
		t.Fatalf("read the first SSE line: %v", err)
	}
	if runs := host.appState().MCP.ActiveAgentRuns; runs != 1 {
		t.Fatalf("active agent runs = %d, want 1", runs)
	}
	streamEnded := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, reader)
		close(streamEnded)
	}()

	state = closeServiceCase(t, routes, state)
	requireServiceCase(t, "close", state, "", mcpBindingModeManual, mcpStatusDeactivated)
	select {
	case <-streamEnded:
	case <-time.After(testWaitTimeout):
		t.Fatal("the SSE stream stayed open after the close")
	}
	if runCtx.Err() == nil {
		t.Fatal("the close did not cancel the AI run")
	}
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	// The Agents page shows the run's message: it says "case", not "service case".
	if want := "Interrupted because the case was closed"; run.Status != "cancelled" || run.ErrorMessage != want {
		t.Fatalf("run after the close = %q %q, want cancelled %q", run.Status, run.ErrorMessage, want)
	}

	response, err := http.Post(server.URL+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("POST /mcp after the close = %d, want 503", response.StatusCode)
	}
}

// TestMCPBindingState covers every row of the table on serviceCase.
func TestMCPBindingState(t *testing.T) {
	receiverCase := &caseRuntime{caseDir: "/cases/receiver-case"}
	otherCase := &caseRuntime{caseDir: "/cases/other-case"}
	const receiverDir = "/cases/receiver-case"
	tests := []struct {
		name       string
		view       serviceCaseView
		wantMode   string
		wantReason string
	}{
		{"manual, empty", serviceCaseView{}, mcpBindingModeManual, mcpStatusWaitingForServiceCase},
		{"manual, empty after a close", serviceCaseView{deactivated: true}, mcpBindingModeManual, mcpStatusDeactivated},
		{"manual, active", serviceCaseView{runtime: otherCase}, mcpBindingModeManual, mcpStatusReady},
		{"manual, active after a close", serviceCaseView{runtime: otherCase, deactivated: true}, mcpBindingModeManual, mcpStatusReady},
		{"manual, closing", serviceCaseView{closing: true}, mcpBindingModeManual, mcpStatusDeactivated},
		{"receiver, before an attempt", serviceCaseView{receiverPolicy: true, ingestionCaseDir: receiverDir}, mcpBindingModeReceiver, mcpStatusWaitingForFirstBatch},
		{"receiver, empty after an attempt", serviceCaseView{receiverPolicy: true, lastAttempt: mcpStatusBlockedByActiveImport, ingestionCaseDir: receiverDir}, mcpBindingModeReceiver, mcpStatusBlockedByActiveImport},
		{"receiver, empty after a close", serviceCaseView{receiverPolicy: true, deactivated: true, ingestionCaseDir: receiverDir}, mcpBindingModeReceiver, mcpStatusDeactivated},
		// An attempt that lost TryLock just as a close paused binding.
		{"receiver, pause outranks a later attempt", serviceCaseView{receiverPolicy: true, deactivated: true, lastAttempt: mcpStatusBlockedByOperation, ingestionCaseDir: receiverDir}, mcpBindingModeReceiver, mcpStatusDeactivated},
		{"receiver, receiver's case active", serviceCaseView{receiverPolicy: true, runtime: receiverCase, ingestionCaseDir: receiverDir}, mcpBindingModeReceiver, mcpStatusReady},
		{"receiver, another case active", serviceCaseView{receiverPolicy: true, runtime: otherCase, ingestionCaseDir: receiverDir}, mcpBindingModeManual, mcpStatusBlockedByActiveCase},
		{"receiver, a case active without a receiver", serviceCaseView{receiverPolicy: true, runtime: receiverCase}, mcpBindingModeManual, mcpStatusBlockedByActiveCase},
		{"receiver, receiver's case active after a close", serviceCaseView{receiverPolicy: true, runtime: receiverCase, deactivated: true, ingestionCaseDir: receiverDir}, mcpBindingModeManual, mcpStatusReady},
		{"receiver, another case active after a close", serviceCaseView{receiverPolicy: true, runtime: otherCase, deactivated: true, ingestionCaseDir: receiverDir}, mcpBindingModeManual, mcpStatusReady},
		{"receiver, closing", serviceCaseView{receiverPolicy: true, closing: true, lastAttempt: mcpStatusActivationFailed, ingestionCaseDir: receiverDir}, mcpBindingModeReceiver, mcpStatusDeactivated},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mode, reason := mcpBindingState(test.view)
			if mode != test.wantMode || reason != test.wantReason {
				t.Fatalf("mcpBindingState() = %q, %q; want %q, %q", mode, reason, test.wantMode, test.wantReason)
			}
		})
	}
}

// importServiceCaseFixture imports a one-event case called name into casesDir.
func importServiceCaseFixture(t *testing.T, casesDir, name string) string {
	t.Helper()
	source := filepath.Join(t.TempDir(), name+".jsonl")
	if err := os.WriteFile(source, []byte(setupTestAuditTrailLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	caseDir := filepath.Join(casesDir, name)
	if _, err := importer.Run(importer.Config{
		LogPaths: []string{source}, CaseName: name, CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	}); err != nil {
		t.Fatalf("import case %s: %v", name, err)
	}
	return caseDir
}

// serviceCaseRoutes serves host's routes as the web port does.
func serviceCaseRoutes(host *caseHost) http.Handler {
	mux := http.NewServeMux()
	host.registerRoutes(mux)
	return mux
}

func currentServiceCase(t *testing.T, routes http.Handler) serverAppState {
	t.Helper()
	response := serveSetupRequest(routes, httptest.NewRequest(http.MethodGet, "/api/app-state", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/app-state = %d; body=%s", response.Code, response.Body.String())
	}
	var state serverAppState
	decodeSetupResponse(t, response, &state)
	return state
}

func activateServiceCase(t *testing.T, routes http.Handler, name string) serverAppState {
	t.Helper()
	return serviceCaseRequest(t, routes, "/api/cases/"+name+"/activate", "", http.StatusOK)
}

// closeServiceCase is an operator's close of the case active in state.
func closeServiceCase(t *testing.T, routes http.Handler, state serverAppState) serverAppState {
	t.Helper()
	return serviceCaseRequest(t, routes, "/api/case/close", state.MCP.CaseActivationID, http.StatusOK)
}

// serviceCaseRequest posts a launcher request and returns the app-state it
// answers with.
func serviceCaseRequest(t *testing.T, routes http.Handler, target, activationID string, want int) serverAppState {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, target, nil)
	request.Header.Set(setupRequestHeader, "1")
	if activationID != "" {
		request.Header.Set("If-Match", fmt.Sprintf("%q", activationID))
	}
	response := serveSetupRequest(routes, request)
	if response.Code != want {
		t.Fatalf("POST %s = %d, want %d; body=%s", target, response.Code, want, response.Body.String())
	}
	var state serverAppState
	if want == http.StatusOK {
		decodeSetupResponse(t, response, &state)
	}
	return state
}

// requireServiceCase checks the active case ("" for none) and the MCP binding
// that state reports.
func requireServiceCase(t *testing.T, step string, state serverAppState, activeCase, mode, reason string) {
	t.Helper()
	gotCase, wantMode := "", "setup"
	if state.ActiveCase != nil {
		gotCase = state.ActiveCase.Name
	}
	if activeCase != "" {
		wantMode = "ready"
	}
	wantAvailable := activeCase != "" && state.MCP.Enabled
	if state.Mode != wantMode || gotCase != activeCase || state.MCP.Available != wantAvailable ||
		state.MCP.BindingMode != mode || state.MCP.StatusReason != reason {
		t.Fatalf("%s: mode %q, case %q, MCP available %v, binding %q/%q; want case %q, binding %q/%q",
			step, state.Mode, gotCase, state.MCP.Available, state.MCP.BindingMode, state.MCP.StatusReason,
			activeCase, mode, reason)
	}
}

// waitForReceiverActivationRetry waits until the retry of a failed automatic
// activation is due: a failed activation is not retried at once.
func waitForReceiverActivationRetry(t *testing.T, host *caseHost) {
	t.Helper()
	deadline := time.Now().Add(testWaitTimeout)
	for !host.activationDue(time.Now()) {
		if time.Now().After(deadline) {
			t.Fatal("the retry of the failed automatic activation is not due")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func requireActivationWarnings(t *testing.T, logs fmt.Stringer, want int) {
	t.Helper()
	if got := strings.Count(logs.String(), "Queryable receiver case could not be activated automatically"); got != want {
		t.Fatalf("activation warnings = %d, want %d; logs:\n%s", got, want, logs)
	}
}
