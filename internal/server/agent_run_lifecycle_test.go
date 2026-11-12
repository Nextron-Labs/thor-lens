package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/engine"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/NextronSystems/thor-lens/internal/agents/status"
)

// These tests run agent runs from start to end: StartRun registers a worker,
// the worker runs a real engine against a fake THOR Lens MCP endpoint (and a
// fake model where the scenario needs one), and the run ends in the state the
// API then reports.

// lifecycleScenario starts with a literal MCP search, so a run of it needs no
// model: with an empty, complete result page it completes after one todo.
const lifecycleScenario = `version: "1"
id: lifecycle
name: Lifecycle
mission: |
  Find unusual Windows services.
deterministic_discovery:
  page_size: 10
  max_pages_per_query: 1
  families:
    - id: services
      quota: 1
      queries:
        - text: 'Windows service'
      match_terms:
        - 'Windows service'
`

const (
	// lifecycleCompletePage is a search_events result that ends discovery cleanly.
	lifecycleCompletePage = `{"events":[],"has_more":false,"data_version":1,"exclusion_version":"v1"}`
	// lifecycleIncompletePage lacks the versions discovery needs for stable
	// pagination, so the discovery todo fails.
	lifecycleIncompletePage = `{"events":[]}`
)

// lifecycleConfig returns the JSON of an agent configuration whose only
// provider is a local Ollama at llmURL.
func lifecycleConfig(llmURL string) string {
	return `{"default_provider":"ollama","providers":{"ollama":{"enabled":true,"model":"test-model","base_url":"` + llmURL + `"}},` +
		`"llm":{"timeout_seconds":5,"retry_attempts":1,"structured_output_retries":1,"max_output_tokens":64}}`
}

// storeLifecycleConfig isolates the test's configuration and stores
// lifecycleConfig (JSON is YAML) as the one a run start uses.
func storeLifecycleConfig(t *testing.T, llmURL string) {
	t.Helper()
	isolateAgentConfig(t)
	writeAgentConfigFile(t, lifecycleConfig(llmURL))
}

// lifecycleStartBody is a dry-run start request for scenarioPath.
func lifecycleStartBody(scenarioPath string) string {
	return `{"scenario_path":"` + scenarioPath + `","dry_run":true}`
}

// newAgentTestLens answers every MCP tool call with a tool result whose text
// is payload.
func newAgentTestLens(t *testing.T, payload string) *httptest.Server {
	t.Helper()
	response, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": payload}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(response)
	}))
	t.Cleanup(server.Close)
	return server
}

// newStalledAgentLens accepts MCP calls and never answers them; only the
// caller giving up ends a request. The channel is closed when the first call
// arrives: the engine is then published and running.
func newStalledAgentLens(t *testing.T) (*httptest.Server, <-chan struct{}) {
	t.Helper()
	called := make(chan struct{})
	var once sync.Once
	stop := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The server notices a client that hangs up only after the body is read.
		_, _ = io.Copy(io.Discard, r.Body)
		once.Do(func() { close(called) })
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(stop) }) // runs first, so Close does not wait for a stalled handler
	return server, called
}

// waitForAgentWorkers waits until every worker goroutine of service returned.
func waitForAgentWorkers(t *testing.T, service *AgentService) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		service.workerWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("agent workers did not return")
	}
}

// waitForSignal waits for a test endpoint's signal.
func waitForSignal(t *testing.T, signal <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(30 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// startedRunID checks that a start answered 200 with exactly {"run_id": ...}
// and returns the ID.
func startedRunID(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	if response.Code != http.StatusOK {
		t.Fatalf("start: status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var answer map[string]string
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil || len(answer) != 1 || !strings.HasPrefix(answer["run_id"], "run-") {
		t.Fatalf("start: body = %s (decode error %v), want only a run_id", response.Body.String(), err)
	}
	return answer["run_id"]
}

// lifecycleRun is the part of a GET /api/agents/runs/{run_id} answer these
// tests check.
type lifecycleRun struct {
	Status       string  `json:"status"`
	ErrorMessage *string `json:"error_message"`
	CompletedAt  *string `json:"completed_at"`
	ScenarioID   string  `json:"scenario_id"`
	ScenarioPath string  `json:"scenario_path"`
	LLMProvider  string  `json:"llm_provider"`
	LLMModel     string  `json:"llm_model"`
	DryRun       bool    `json:"dry_run"`
	Steps        []struct {
		StepName string `json:"step_name"`
		StepType string `json:"step_type"`
		Status   string `json:"status"`
	} `json:"steps"`
	Stats *struct {
		MCPCalls       int `json:"mcp_calls"`
		TodosProcessed int `json:"todos_processed"`
		TodosFailed    int `json:"todos_failed"`
	} `json:"stats"`
	Limits *status.AgentRunLimits `json:"limits"`
}

func getLifecycleRun(t *testing.T, handler *APIHandler, runID string) lifecycleRun {
	t.Helper()
	response := serveAgentRequest(handler.HandleGetAgentRun, http.MethodGet, "/api/agents/runs/"+runID, runID, "")
	if response.Code != http.StatusOK {
		t.Fatalf("get run: status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var run lifecycleRun
	if err := json.Unmarshal(response.Body.Bytes(), &run); err != nil {
		t.Fatalf("get run: decode %s: %v", response.Body.String(), err)
	}
	return run
}

// requireRunEnded checks a run's terminal status and message: the run, and
// its one mission step, carry them with a completion time.
func requireRunEnded(t *testing.T, run lifecycleRun, wantStatus, wantMessage string) {
	t.Helper()
	message := ""
	if run.ErrorMessage != nil {
		message = *run.ErrorMessage
	}
	if run.Status != wantStatus || !strings.Contains(message, wantMessage) || (wantMessage == "" && message != "") {
		t.Errorf("run = status %q, message %q; want %q with %q", run.Status, message, wantStatus, wantMessage)
	}
	if run.CompletedAt == nil {
		t.Error("run has no completed_at")
	}
	if len(run.Steps) != 1 || run.Steps[0].StepName != "Dynamic Investigation" || run.Steps[0].StepType != "mission" || run.Steps[0].Status != wantStatus {
		t.Errorf("steps = %+v, want the one mission step with status %q", run.Steps, wantStatus)
	}
}

// A run that ends on its own: the API answers its ID at once, and once the
// worker returned the run carries the engine's outcome, the provider it used,
// its statistics and its stored trace, and is no longer active.
func TestAgentRunEndsWithTheEngineOutcome(t *testing.T) {
	for _, test := range []struct {
		name, page, wantStatus, wantMessage string
		wantProcessed, wantFailed           int
	}{
		{"discovery completes", lifecycleCompletePage, "completed", "", 1, 0},
		{"discovery todo fails", lifecycleIncompletePage, "partial",
			"Investigation completed with incomplete work: 1 todo(s) failed", 0, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			// The model address refuses connections; lifecycleScenario never calls it.
			storeLifecycleConfig(t, "http://127.0.0.1:1")
			lens := newAgentTestLens(t, test.page)
			handler, service := newAgentStartTestHandler(t, map[string]string{"lifecycle.yaml": lifecycleScenario})
			service.SetMCPServerURL(lens.URL + "/mcp")

			runID := startedRunID(t, serveAgentRequest(handler.HandleStartAgentRun, http.MethodPost, "/api/agents/runs", "",
				lifecycleStartBody("lifecycle.yaml")))
			waitForAgentWorkers(t, service)

			if got := service.ActiveRunCount(); got != 0 {
				t.Errorf("active runs after the worker returned = %d, want 0", got)
			}
			run := getLifecycleRun(t, handler, runID)
			requireRunEnded(t, run, test.wantStatus, test.wantMessage)
			if run.ScenarioID != "lifecycle" || filepath.Base(run.ScenarioPath) != "lifecycle.yaml" || !run.DryRun {
				t.Errorf("run = scenario %q at %q, dry run %v; want lifecycle.yaml as a dry run", run.ScenarioID, run.ScenarioPath, run.DryRun)
			}
			if run.LLMProvider != "ollama" || run.LLMModel != "test-model" {
				t.Errorf("run LLM = %q/%q, want ollama/test-model", run.LLMProvider, run.LLMModel)
			}
			if run.Limits == nil || *run.Limits != effectiveRunLimits(&scenario.Scenario{}, 0) {
				t.Errorf("run limits = %+v, want the defaults", run.Limits)
			}
			if run.Stats == nil || run.Stats.MCPCalls == 0 || run.Stats.TodosProcessed != test.wantProcessed || run.Stats.TodosFailed != test.wantFailed {
				t.Errorf("run stats = %+v, want MCP calls, %d todo(s) processed and %d failed", run.Stats, test.wantProcessed, test.wantFailed)
			}

			// The worker is gone, so the trace comes from the status store.
			thinking := serveAgentRequest(handler.HandleGetAgentThinking, http.MethodGet, "/api/agents/runs/"+runID+"/thinking?limit=1000", runID, "")
			var trace struct {
				Count   int `json:"count"`
				Entries []struct {
					Sequence *int64 `json:"sequence"`
					Phase    string `json:"phase"`
					Summary  string `json:"summary"`
				} `json:"entries"`
			}
			if err := json.Unmarshal(thinking.Body.Bytes(), &trace); err != nil || thinking.Code != http.StatusOK {
				t.Fatalf("thinking: status %d, body %s, decode error %v", thinking.Code, thinking.Body.String(), err)
			}
			if trace.Count == 0 || trace.Count != len(trace.Entries) {
				t.Fatalf("thinking count = %d with %d entries, want a stored trace", trace.Count, len(trace.Entries))
			}
			first := trace.Entries[0]
			if first.Sequence == nil || *first.Sequence != 1 || first.Phase != "planning" || first.Summary != "Starting investigation" {
				t.Errorf("first trace entry = %+v, want sequence 1, planning: Starting investigation", first)
			}
			for i := 1; i < len(trace.Entries); i++ {
				if previous, entry := trace.Entries[i-1].Sequence, trace.Entries[i].Sequence; entry == nil || *entry <= *previous {
					t.Fatalf("trace entry %d has sequence %v after %d", i, entry, *previous)
				}
			}

			requireAgentAnswer(t, "progress after the end", serveAgentRequest(handler.HandleGetAgentProgress, http.MethodGet,
				"/api/agents/runs/"+runID+"/progress", runID, ""), http.StatusNotFound,
				`{"error":"run not found or completed: `+runID+`"}`)
			requireAgentAnswer(t, "stop after the end", serveAgentRequest(handler.HandleStopAgentRun, http.MethodPost,
				"/api/agents/runs/"+runID+"/stop", runID, ""), http.StatusNotFound,
				`{"error":"run not found or no longer active: `+runID+`"}`)
		})
	}
}

// A model that refuses the mission's first request fails the run with the
// model's answer.
func TestAgentRunFailsWhenTheModelRefuses(t *testing.T) {
	llmEndpoint, received := newRefusingLLM(t)
	storeLifecycleConfig(t, llmEndpoint.URL)
	lens := newAgentTestLens(t, lifecycleCompletePage)
	handler, service := newAgentStartTestHandler(t, map[string]string{"mission.yaml": testMissionScenario})
	service.SetMCPServerURL(lens.URL + "/mcp")

	runID := startedRunID(t, serveAgentRequest(handler.HandleStartAgentRun, http.MethodPost, "/api/agents/runs", "",
		lifecycleStartBody("mission.yaml")))
	waitForAgentWorkers(t, service)

	requireRunEnded(t, getLifecycleRun(t, handler, runID), "failed", "refused by the test endpoint")
	if len(received()) == 0 {
		t.Error("the model endpoint received no request")
	}
	if got := agentLogMessages(t, service.caseDir, runID); !containsSubstring(got, "Engine failed: ") {
		t.Errorf("run log = %q, want the engine failure", got)
	}
}

// agentLogMessages returns the messages of a run's agent_logs rows in order.
func agentLogMessages(t *testing.T, caseDir, runID string) []string {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(caseDir, "agent_status.sqlite"))
	if err != nil {
		t.Fatalf("open status database: %v", err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT message FROM agent_logs WHERE run_id = ? ORDER BY id`, runID)
	if err != nil {
		t.Fatalf("read agent logs: %v", err)
	}
	defer rows.Close()
	var messages []string
	for rows.Next() {
		var message string
		if err := rows.Scan(&message); err != nil {
			t.Fatal(err)
		}
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return messages
}

func containsSubstring(values []string, substring string) bool {
	for _, value := range values {
		if strings.Contains(value, substring) {
			return true
		}
	}
	return false
}

// requireControlState checks the control state the progress endpoint reports.
func requireControlState(t *testing.T, handler *APIHandler, runID string, want engine.ControlState) {
	t.Helper()
	response := serveAgentRequest(handler.HandleGetAgentProgress, http.MethodGet, "/api/agents/runs/"+runID+"/progress", runID, "")
	var progress struct {
		ControlState engine.ControlState `json:"control_state"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &progress); err != nil || response.Code != http.StatusOK || progress.ControlState != want {
		t.Errorf("progress: status %d, body %s; want control_state %q", response.Code, response.Body.String(), want)
	}
}

// Pause, Resume and Stop of a run whose engine is running: each answers
// {"status":"ok"}, a repeated pause or resume conflicts, and a stop cancels
// the run at once and for good, while the worker stays registered until it
// has returned.
func TestAgentRunPauseResumeAndStop(t *testing.T) {
	storeLifecycleConfig(t, "http://127.0.0.1:1")
	lens, called := newStalledAgentLens(t)
	handler, service := newAgentStartTestHandler(t, map[string]string{"lifecycle.yaml": lifecycleScenario})
	service.SetMCPServerURL(lens.URL + "/mcp")

	runID := startedRunID(t, serveAgentRequest(handler.HandleStartAgentRun, http.MethodPost, "/api/agents/runs", "",
		lifecycleStartBody("lifecycle.yaml")))
	waitForSignal(t, called, "the run's first MCP call")
	control := func(action string) *httptest.ResponseRecorder {
		handle := map[string]http.HandlerFunc{
			"pause": handler.HandlePauseAgentRun, "resume": handler.HandleResumeAgentRun, "stop": handler.HandleStopAgentRun,
		}[action]
		return serveAgentRequest(handle, http.MethodPost, "/api/agents/runs/"+runID+"/"+action, runID, "")
	}

	if got := service.ActiveRunCount(); got != 1 {
		t.Errorf("active runs = %d, want 1", got)
	}
	if run := getLifecycleRun(t, handler, runID); run.Status != "running" || run.CompletedAt != nil {
		t.Errorf("run = %+v, want running", run)
	}
	requireControlState(t, handler, runID, engine.StateRunning)
	requireAgentAnswer(t, "pause", control("pause"), http.StatusOK, `{"status":"ok"}`)
	requireControlState(t, handler, runID, engine.StatePaused)
	requireAgentAnswer(t, "pause again", control("pause"), http.StatusConflict, `{"error":"cannot pause: engine is paused"}`)
	requireAgentAnswer(t, "resume", control("resume"), http.StatusOK, `{"status":"ok"}`)
	requireControlState(t, handler, runID, engine.StateRunning)
	requireAgentAnswer(t, "resume again", control("resume"), http.StatusConflict, `{"error":"cannot resume: engine is running"}`)

	requireAgentAnswer(t, "stop", control("stop"), http.StatusOK, `{"status":"ok"}`)
	if run := getLifecycleRun(t, handler, runID); run.Status != "cancelled" || run.ErrorMessage == nil || *run.ErrorMessage != "Stopped by user" {
		t.Errorf("run right after the stop = %+v, want cancelled by the user", run)
	}
	waitForAgentWorkers(t, service)
	if got := service.ActiveRunCount(); got != 0 {
		t.Errorf("active runs after the worker returned = %d, want 0", got)
	}
	requireRunEnded(t, getLifecycleRun(t, handler, runID), "cancelled", "Stopped by user")
	requireAgentError(t, "stop again", control("stop"), http.StatusNotFound)
}

// Closing the agent service, as closing its service case does, interrupts an
// active run and returns only after the worker has.
func TestAgentServiceCloseInterruptsActiveRun(t *testing.T) {
	lens, called := newStalledAgentLens(t)
	scenarioDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(scenarioDir, "lifecycle.yaml"), []byte(lifecycleScenario), 0o644); err != nil {
		t.Fatal(err)
	}
	caseDir := t.TempDir()
	service, err := NewAgentService(caseDir, scenarioDir)
	if err != nil {
		t.Fatalf("NewAgentService() error = %v", err)
	}
	t.Cleanup(func() { _ = service.Close() })
	service.SetMCPServerURL(lens.URL + "/mcp")
	var cfg config.Config
	if err := json.Unmarshal([]byte(lifecycleConfig("http://127.0.0.1:1")), &cfg); err != nil {
		t.Fatal(err)
	}

	runID, err := service.StartRun(context.Background(), "lifecycle.yaml", &cfg, false, 7)
	if err != nil {
		t.Fatalf("StartRun() error = %v", err)
	}
	waitForSignal(t, called, "the run's first MCP call")
	if err := service.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if got := service.ActiveRunCount(); got != 0 {
		t.Errorf("active runs after Close = %d, want 0", got)
	}

	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if run.Status != "cancelled" || run.ErrorMessage != shutdownInterruptionMessage || run.CompletedAt == nil {
		t.Errorf("run = status %q, message %q, completed %v; want cancelled by the closed service case", run.Status, run.ErrorMessage, run.CompletedAt)
	}
	if run.DryRun || run.Limits == nil || run.Limits.MaxActions != 7 {
		t.Errorf("run = dry run %v, limits %+v; want a live run with max_actions 7", run.DryRun, run.Limits)
	}
}

// Agent runs belong to the active service case: without one the agent API
// answers 409, and deactivating the case interrupts its active run, which the
// next activation reports as interrupted by the closed case rather than by a
// restart.
func TestAgentRunsFollowTheActiveServiceCase(t *testing.T) {
	storeLifecycleConfig(t, "http://127.0.0.1:1")
	lens, called := newStalledAgentLens(t)
	caseDir := newCaseWithRunningRun(t)
	scenarioDir := filepath.Join(filepath.Dir(caseDir), "scenarios")
	if err := os.Mkdir(scenarioDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scenarioDir, "lifecycle.yaml"), []byte(lifecycleScenario), 0o644); err != nil {
		t.Fatal(err)
	}
	host, err := newCaseHost(Config{CasesDir: filepath.Dir(caseDir), Port: 8080, MCPPort: -1, ScenarioDir: scenarioDir})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	t.Cleanup(host.Close)
	routes := http.NewServeMux()
	host.registerRoutes(routes)
	start := lifecycleStartBody("lifecycle.yaml")

	requireRouteError(t, routes, http.MethodGet, "/api/agents/runs", "", http.StatusConflict, "no case is active")
	requireRouteError(t, routes, http.MethodPost, "/api/agents/runs", start, http.StatusConflict, "no case is active")

	if err := host.activateCase(caseDir); err != nil {
		t.Fatalf("activateCase() error = %v", err)
	}
	service := host.runtime.agentService
	service.SetMCPServerURL(lens.URL + "/mcp")
	var runs []status.AgentRun
	requireRouteOK(t, routes, http.MethodGet, "/api/agents/runs", "", &runs)
	if len(runs) != 1 || runs[0].RunID != "run-live" || runs[0].Status != "cancelled" || runs[0].ErrorMessage != restartInterruptionMessage {
		t.Fatalf("runs after activation = %+v, want run-live interrupted by the restart", runs)
	}
	var started struct {
		RunID string `json:"run_id"`
	}
	requireRouteOK(t, routes, http.MethodPost, "/api/agents/runs", start, &started)
	waitForSignal(t, called, "the run's first MCP call")

	// An operator's close, the explicit deactivation.
	if !host.deactivateCase(true) {
		t.Fatal("deactivateCase() = false, want the case deactivated")
	}
	if got := service.ActiveRunCount(); got != 0 {
		t.Errorf("active runs after deactivation = %d, want 0", got)
	}
	requireRouteError(t, routes, http.MethodGet, "/api/agents/runs/"+started.RunID, "", http.StatusConflict, "no case is active")

	if err := host.activateCase(caseDir); err != nil {
		t.Fatalf("activateCase() again error = %v", err)
	}
	var run status.AgentRun
	requireRouteOK(t, routes, http.MethodGet, "/api/agents/runs/"+started.RunID, "", &run)
	if run.Status != "cancelled" || run.ErrorMessage != shutdownInterruptionMessage {
		t.Errorf("run after reactivation = status %q, message %q; want cancelled by the closed service case", run.Status, run.ErrorMessage)
	}
}

// A start request runs with the stored configuration, its ${NAME} references
// resolved. A batch that brings its own configuration starts nothing.
func TestAgentRunStartWithoutConfigUsesTheStoredOne(t *testing.T) {
	isolateAgentConfig(t)
	t.Setenv("THORLENS_TEST_AGENT_MODEL", "stored-model")
	lens := newAgentTestLens(t, lifecycleCompletePage)
	handler, service := newAgentStartTestHandler(t, map[string]string{"lifecycle.yaml": lifecycleScenario})
	service.SetMCPServerURL(lens.URL + "/mcp")
	const reliability = "llm:\n  timeout_seconds: 5\n  retry_attempts: 1\n  structured_output_retries: 1\n  max_output_tokens: 64\n"
	writeAgentConfigFile(t, "default_provider: ollama\nproviders:\n  ollama:\n    enabled: true\n"+
		"    model: ${THORLENS_TEST_AGENT_MODEL}\n    base_url: http://127.0.0.1:1\n"+reliability)
	single := func() *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleStartAgentRun, http.MethodPost, "/api/agents/runs", "",
			`{"scenario_path":"lifecycle.yaml","dry_run":true}`)
	}
	batch := func(config string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleStartBatchAgentRuns, http.MethodPost, "/api/agents/runs/batch", "",
			`{"scenario_paths":["lifecycle.yaml"],"dry_run":true`+config+`}`)
	}

	runIDs := []string{startedRunID(t, single())}
	response := batch("")
	var started struct {
		RunIDs []string          `json:"run_ids"`
		Failed []BatchRunFailure `json:"failed"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &started); err != nil || response.Code != http.StatusOK ||
		len(started.RunIDs) != 1 || started.Failed == nil || len(started.Failed) != 0 {
		t.Fatalf("batch start: status %d, body %s (decode error %v); want one run and an empty failed list",
			response.Code, response.Body.String(), err)
	}
	runIDs = append(runIDs, started.RunIDs...)
	waitForAgentWorkers(t, service)
	for _, runID := range runIDs {
		run := getLifecycleRun(t, handler, runID)
		requireRunEnded(t, run, "completed", "")
		if run.LLMProvider != "ollama" || run.LLMModel != "stored-model" {
			t.Errorf("run %s LLM = %q/%q, want ollama/stored-model", runID, run.LLMProvider, run.LLMModel)
		}
	}

	requireAgentAnswer(t, "batch start with its own config", batch(`,"config":{"llm":{"timeout_seconds":60}}`),
		http.StatusBadRequest, `{"error":"`+inlineAgentConfigRefused+`"}`)
	if runs, err := service.ListRuns("", 10); err != nil || len(runs) != len(runIDs) {
		t.Errorf("runs = %d (error %v), want only the %d started ones", len(runs), err, len(runIDs))
	}
}

// Every start the service refuses leaves no run behind.
func TestRefusedAgentStartsCreateNoRun(t *testing.T) {
	_, service := newAgentStartTestHandler(t, agentStartTestScenarios)
	valid := &config.Config{}
	invalid := &config.Config{LLM: config.LLMConfig{TimeoutSeconds: 99999}}
	for _, test := range []struct {
		name     string
		path     string
		cfg      *config.Config
		wantKind error
	}{
		{"no configuration", "mission.yaml", nil, errAgentInvalidRequest},
		{"invalid configuration", "mission.yaml", invalid, errAgentInvalidRequest},
		{"blank scenario path", "  ", valid, errAgentInvalidRequest},
		{"missing scenario", "missing.yaml", valid, errAgentNotFound},
		{"scenario that does not parse", "broken.yaml", valid, errAgentInvalidRequest},
		{"scenario that fails validation", "invalid.yaml", valid, errAgentInvalidRequest},
		{"step-based scenario", "steps.yaml", valid, errAgentInvalidRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			runID, err := service.StartRun(context.Background(), test.path, test.cfg, true, 0)
			if err == nil || runID != "" {
				t.Fatalf("StartRun() = %q, %v; want an error", runID, err)
			}
			if kind := agentErrorKind(err); kind != test.wantKind {
				t.Fatalf("StartRun() error %q has kind %v, want %v", err, kind, test.wantKind)
			}
		})
	}
	if runs, err := service.ListRuns("", 10); err != nil || len(runs) != 0 {
		t.Fatalf("runs after refused starts = %+v (error %v), want none", runs, err)
	}
	if got := service.ActiveRunCount(); got != 0 {
		t.Fatalf("active runs after refused starts = %d, want 0", got)
	}

	// A file that cannot be read is the server's problem: the error has no kind.
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file permissions cannot make a scenario unreadable here")
	}
	unreadable := filepath.Join(service.scenarioDir, "unreadable.yaml")
	if err := os.WriteFile(unreadable, []byte(testMissionScenario), 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := service.StartRun(context.Background(), "unreadable.yaml", valid, true, 0); err == nil || agentErrorKind(err) != nil {
		t.Fatalf("StartRun(unreadable) error = %v (kind %v), want a server error", err, agentErrorKind(err))
	}
}

// newLifecycleWorkerStore returns a status store with one pending run.
func newLifecycleWorkerStore(t *testing.T, runID string) (string, *status.StatusStore) {
	t.Helper()
	caseDir := t.TempDir()
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.CreateRunWithScenarioID(runID, "worker", "Worker", "scenario.yaml", true); err != nil {
		t.Fatalf("CreateRunWithScenarioID() error = %v", err)
	}
	return caseDir, store
}

// StartRun refuses what a worker cannot run, but the worker settles such a
// run itself: as failed, with the reason, and with the reason in its log.
func TestAgentWorkerRunFailsWhatItCannotRun(t *testing.T) {
	for _, test := range []struct {
		name        string
		scenario    *scenario.Scenario
		mcpURL      string
		wantMessage string
		wantLog     string
	}{
		{"no MCP URL", &scenario.Scenario{ID: "worker", Mission: "Look around."}, "",
			"MCP server URL is not configured", "MCP server URL is not configured"},
		{"step-based scenario", &scenario.Scenario{ID: "worker", Steps: []scenario.Step{{Name: "Look", Type: "query"}}}, "http://127.0.0.1:1/mcp",
			"step-based scenarios are not implemented", "step-based scenarios are not implemented"},
		{"neither mission nor steps", &scenario.Scenario{ID: "worker"}, "http://127.0.0.1:1/mcp",
			"Invalid scenario: no mission or steps", "Scenario has neither mission nor steps"},
	} {
		t.Run(test.name, func(t *testing.T) {
			const runID = "run-worker"
			caseDir, store := newLifecycleWorkerStore(t, runID)
			worker := NewAgentWorker(runID, test.scenario, "scenario.yaml", nil, store, true, 0)
			worker.SetMCPServerURL(test.mcpURL)

			worker.Run(context.Background())

			run, err := store.GetRun(runID)
			if err != nil {
				t.Fatal(err)
			}
			if run.Status != "failed" || run.ErrorMessage != test.wantMessage || run.CompletedAt == nil {
				t.Errorf("run = status %q, message %q, completed %v; want failed with %q", run.Status, run.ErrorMessage, run.CompletedAt, test.wantMessage)
			}
			if logs := agentLogMessages(t, caseDir, runID); !containsSubstring(logs, test.wantLog) {
				t.Errorf("run log = %q, want %q", logs, test.wantLog)
			}
		})
	}
}

// A run whose mission step cannot be recorded fails before the engine runs.
func TestAgentWorkerRunFailsWhenItCannotRecordTheMissionStep(t *testing.T) {
	const runID = "run-step-insert-fails"
	caseDir, store := newLifecycleWorkerStore(t, runID)
	execStatusSQL(t, caseDir, `CREATE TRIGGER fail_step_insert BEFORE INSERT ON agent_steps
		BEGIN SELECT RAISE(ABORT, 'simulated step insert failure'); END`)
	lens := newAgentTestLens(t, lifecycleCompletePage)
	var cfg config.Config
	if err := json.Unmarshal([]byte(lifecycleConfig("http://127.0.0.1:1")), &cfg); err != nil {
		t.Fatal(err)
	}
	sc, err := scenario.ParseScenario([]byte(lifecycleScenario))
	if err != nil {
		t.Fatal(err)
	}
	worker := NewAgentWorker(runID, sc, "lifecycle.yaml", &cfg, store, true, 0)
	worker.SetMCPServerURL(lens.URL + "/mcp")

	worker.Run(context.Background())

	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "failed" || !strings.Contains(run.ErrorMessage, "simulated step insert failure") {
		t.Errorf("run = status %q, message %q; want failed with the step insert failure", run.Status, run.ErrorMessage)
	}
	if run.LLMProvider != "ollama" || run.LLMModel != "test-model" {
		t.Errorf("run LLM = %q/%q, want the provider recorded before the failure", run.LLMProvider, run.LLMModel)
	}
}

// A run the worker cannot settle stays active in the status store, with the
// failure in its log; a later stop settles it as orphaned.
func TestAgentWorkerRunThatCannotSettleCanBeStoppedLater(t *testing.T) {
	const runID = "run-settle-fails"
	caseDir, store := newLifecycleWorkerStore(t, runID)
	execStatusSQL(t, caseDir, `CREATE TRIGGER fail_failed_status BEFORE UPDATE OF status ON agent_runs
		WHEN NEW.status = 'failed'
		BEGIN SELECT RAISE(ABORT, 'simulated settle failure'); END`)
	worker := NewAgentWorker(runID, &scenario.Scenario{ID: "worker", Mission: "Look around."}, "scenario.yaml", nil, store, true, 0)

	worker.Run(context.Background())

	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "running" || run.CompletedAt != nil {
		t.Fatalf("run = status %q, completed %v; want it still running", run.Status, run.CompletedAt)
	}
	if logs := agentLogMessages(t, caseDir, runID); !containsSubstring(logs, "Failed to settle run: ") || !containsSubstring(logs, "simulated settle failure") {
		t.Errorf("run log = %q, want the settle failure", logs)
	}

	service := &AgentService{statusStore: store, workers: make(map[string]*AgentWorker)}
	if err := service.StopRun(runID); err != nil {
		t.Fatalf("StopRun() error = %v", err)
	}
	if run, err := store.GetRun(runID); err != nil || run.Status != "cancelled" || run.ErrorMessage != orphanedWorkerMessage {
		t.Fatalf("run after the stop = %+v (error %v), want cancelled as orphaned", run, err)
	}
}

// Trace entries without a kind get one from their phase; a querying entry's
// details are its query and a deciding entry's details its decision.
func TestTraceEntryKindFollowsThePhase(t *testing.T) {
	for _, test := range []struct {
		phase                   engine.ThinkingPhase
		summary                 string
		wantKind                string
		wantQuery, wantDecision string
	}{
		{engine.PhaseQuerying, "Executing search_events", "query", "details", ""},
		{engine.PhaseQuerying, "Found 3 events", "retrieval", "details", ""},
		{engine.PhaseDeciding, "Decision", "decision", "", "details"},
		{engine.PhaseChecking, "Checking goals", "decision", "", ""},
		{engine.PhaseActing, "Tagging", "action", "", ""},
		{engine.PhaseAnalyzing, "Analyzing", "analysis", "", ""},
		{engine.PhasePlanning, "Planning", "plan", "", ""},
		{engine.PhaseError, "Failed", "error", "", ""},
		{engine.PhaseComplete, "Done", "lifecycle", "", ""},
		{engine.PhaseSkipping, "Skipped", "lifecycle", "", ""},
	} {
		entry := traceEntryFromThinking(engine.ThinkingEntry{Phase: test.phase, Summary: test.summary, Details: "details"}, 1)
		if entry.Kind != test.wantKind || entry.Query != test.wantQuery || entry.Decision != test.wantDecision {
			t.Errorf("%s %q: kind %q, query %q, decision %q; want %q, %q, %q", test.phase, test.summary,
				entry.Kind, entry.Query, entry.Decision, test.wantKind, test.wantQuery, test.wantDecision)
		}
	}
	entry := traceEntryFromThinking(engine.ThinkingEntry{Phase: engine.PhaseQuerying, Kind: "tool_request", Query: "q", Details: "d"}, 1)
	if entry.Kind != "tool_request" || entry.Query != "q" {
		t.Errorf("entry with its own kind and query = kind %q, query %q; want both kept", entry.Kind, entry.Query)
	}
}
