package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/engine"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

const testMissionScenario = `version: "1"
id: batch-mission
name: Batch mission
mission: |
  Review the case.
`

// newAgentStartTestHandler returns an API handler whose agent service reads
// the given files from its scenario directory. Its MCP URL refuses
// connections: after isolateAgentConfig a started run fails at once; Close
// waits for it.
func newAgentStartTestHandler(t *testing.T, scenarios map[string]string) (*APIHandler, *AgentService) {
	t.Helper()
	scenarioDir := t.TempDir()
	for name, content := range scenarios {
		if err := os.WriteFile(filepath.Join(scenarioDir, name), []byte(content), 0o644); err != nil {
			t.Fatalf("write scenario %s: %v", name, err)
		}
	}
	service, err := NewAgentService(t.TempDir(), scenarioDir)
	if err != nil {
		t.Fatalf("NewAgentService() error = %v", err)
	}
	t.Cleanup(func() { _ = service.Close() })
	service.SetMCPServerURL("http://127.0.0.1:1/mcp")
	return &APIHandler{agentService: service}, service
}

// isolateAgentConfig gives the test a working directory and home directory of
// its own, so that a run start reads only the configuration the test stores
// there, config/agent_config.yaml. It stores startableAgentConfigYAML, which
// a test may replace.
func isolateAgentConfig(t *testing.T) {
	t.Helper()
	t.Cleanup(chdirTemp(t))
	writeAgentConfigFile(t, startableAgentConfigYAML)
}

// startableAgentConfigYAML enables a local Ollama at an address that refuses
// connections: a run starts, and fails once it reaches MCP or the model.
const startableAgentConfigYAML = "default_provider: ollama\nproviders:\n  ollama:\n    enabled: true\n" +
	"    model: test-model\n    base_url: http://127.0.0.1:1\n"

// startableAgentConfig is startableAgentConfigYAML for a direct StartRun.
func startableAgentConfig() *config.Config {
	cfg := &config.Config{DefaultProvider: "ollama"}
	cfg.Providers.Ollama = config.ProviderConfig{Enabled: true, Model: "test-model", BaseURL: "http://127.0.0.1:1"}
	return cfg
}

// serveAgentRequest calls one agent handler directly. runID, when set, is the
// request's {run_id} path value.
func serveAgentRequest(handle http.HandlerFunc, method, target, runID, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	if runID != "" {
		request.SetPathValue("run_id", runID)
	}
	response := httptest.NewRecorder()
	handle(response, request)
	return response
}

func TestHandleStartBatchAgentRunsReportsScenariosThatDidNotStart(t *testing.T) {
	isolateAgentConfig(t)
	handler, _ := newAgentStartTestHandler(t, map[string]string{"mission.yaml": testMissionScenario})

	body := `{"scenario_paths":["mission.yaml","missing.yaml"],"dry_run":true}`
	response := serveAgentRequest(handler.HandleStartBatchAgentRuns, http.MethodPost, "/api/agents/runs/batch", "", body)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}

	var result struct {
		RunIDs []string `json:"run_ids"`
		Failed []struct {
			ScenarioPath string `json:"scenario_path"`
			Error        string `json:"error"`
		} `json:"failed"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(result.RunIDs) != 1 {
		t.Fatalf("run_ids = %v, want one started run; body=%s", result.RunIDs, response.Body.String())
	}
	if len(result.Failed) != 1 || result.Failed[0].ScenarioPath != "missing.yaml" || result.Failed[0].Error == "" {
		t.Fatalf("failed = %+v, want missing.yaml with its error; body=%s", result.Failed, response.Body.String())
	}
}

// A misspelled field such as "dryrun" used to be ignored, so the request
// started a live, annotating run instead of the dry run it asked for.
func TestAgentRunStartRejectsUnknownFieldsAndTrailingData(t *testing.T) {
	handler, service := newAgentStartTestHandler(t, map[string]string{"mission.yaml": testMissionScenario})
	oversizedPath := strings.Repeat("a", maxRequestBodyBytes) + ".yaml"
	for _, test := range []struct {
		name   string
		handle http.HandlerFunc
		target string
		body   string
		status int
	}{
		{"single, misspelled dry_run", handler.HandleStartAgentRun, "/api/agents/runs",
			`{"scenario_path":"mission.yaml","dryrun":true}`, http.StatusBadRequest},
		{"single, second JSON value", handler.HandleStartAgentRun, "/api/agents/runs",
			`{"scenario_path":"mission.yaml","dry_run":true} {}`, http.StatusBadRequest},
		{"single, body over the size limit", handler.HandleStartAgentRun, "/api/agents/runs",
			`{"scenario_path":"` + oversizedPath + `","dry_run":true}`, http.StatusRequestEntityTooLarge},
		{"batch, misspelled dry_run", handler.HandleStartBatchAgentRuns, "/api/agents/runs/batch",
			`{"scenario_paths":["mission.yaml"],"dryrun":true}`, http.StatusBadRequest},
		{"batch, second JSON value", handler.HandleStartBatchAgentRuns, "/api/agents/runs/batch",
			`{"scenario_paths":["mission.yaml"],"dry_run":true} {}`, http.StatusBadRequest},
		{"batch, body over the size limit", handler.HandleStartBatchAgentRuns, "/api/agents/runs/batch",
			`{"scenario_paths":["` + oversizedPath + `"],"dry_run":true}`, http.StatusRequestEntityTooLarge},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := serveAgentRequest(test.handle, http.MethodPost, test.target, "", test.body)
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d; body=%.200s", response.Code, test.status, response.Body.String())
			}
		})
	}
	runs, err := service.ListRuns("", 10)
	if err != nil {
		t.Fatalf("ListRuns() error = %v", err)
	}
	if len(runs) != 0 {
		t.Fatalf("rejected requests started %d run(s); first dry_run=%v", len(runs), runs[0].DryRun)
	}
}

// The run ID used to be the start time in nanoseconds. A wall clock that
// ticks in microseconds (macOS) or milliseconds (Windows) gave two runs
// started within one tick the same ID, and the second start failed.
func TestGenerateRunIDIsUniqueWithinOneClockTick(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 1000; i++ {
		runID := generateRunID()
		if seen[runID] {
			t.Fatalf("generateRunID() returned %q twice within %d calls", runID, i+1)
		}
		if !strings.HasPrefix(runID, "run-") {
			t.Fatalf("generateRunID() = %q, want the run- prefix", runID)
		}
		seen[runID] = true
	}
}

// agentStartTestScenarios holds one runnable scenario and one file for each
// way a scenario can fail to start.
var agentStartTestScenarios = map[string]string{
	"mission.yaml": testMissionScenario,
	"steps.yaml": `version: "1"
id: steps
name: Steps
steps:
  - name: Look
    type: query
    mcp_tool: search_events
    output_var: hits
`,
	"invalid.yaml": "version: \"1\"\nname: No id\nmission: Review the case.\n",
	"broken.yaml":  "id: [unclosed\n",
	"notes.txt":    testMissionScenario,
}

func TestHandleStartAgentRunStatusCodes(t *testing.T) {
	isolateAgentConfig(t)
	handler, service := newAgentStartTestHandler(t, agentStartTestScenarios)
	outside := filepath.Join(filepath.Dir(service.scenarioDir), "outside.yaml")
	if err := os.WriteFile(outside, []byte(testMissionScenario), 0o644); err != nil {
		t.Fatalf("write scenario outside the scenario directory: %v", err)
	}
	for _, test := range []struct {
		name string
		body string
		want int
	}{
		{"mission scenario", `{"scenario_path":"mission.yaml","dry_run":true}`, http.StatusOK},
		{"step-based scenario", `{"scenario_path":"steps.yaml","dry_run":true}`, http.StatusBadRequest},
		{"scenario that fails validation", `{"scenario_path":"invalid.yaml","dry_run":true}`, http.StatusBadRequest},
		{"scenario that does not parse", `{"scenario_path":"broken.yaml","dry_run":true}`, http.StatusBadRequest},
		{"file without a YAML extension", `{"scenario_path":"notes.txt","dry_run":true}`, http.StatusBadRequest},
		{"path outside the scenario directory", `{"scenario_path":"../outside.yaml","dry_run":true}`, http.StatusBadRequest},
		{"no scenario path", `{"dry_run":true}`, http.StatusBadRequest},
		{"provider settings in the request", `{"scenario_path":"mission.yaml","dry_run":true,"config":{"llm":{"timeout_seconds":60}}}`, http.StatusBadRequest},
		{"missing scenario", `{"scenario_path":"missing.yaml","dry_run":true}`, http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := serveAgentRequest(handler.HandleStartAgentRun, http.MethodPost, "/api/agents/runs", "", test.body)
			if response.Code != test.want {
				t.Fatalf("status = %d, want %d; body=%s", response.Code, test.want, response.Body.String())
			}
		})
	}
}

func TestHandleStartBatchAgentRunsStatusWhenNothingStarts(t *testing.T) {
	isolateAgentConfig(t)
	handler, _ := newAgentStartTestHandler(t, agentStartTestScenarios)
	for _, test := range []struct {
		name  string
		paths string
		want  int
	}{
		{"every scenario is invalid", `["steps.yaml","broken.yaml"]`, http.StatusBadRequest},
		{"every scenario is missing", `["missing.yaml","gone.yaml"]`, http.StatusNotFound},
		{"invalid and missing scenarios", `["steps.yaml","missing.yaml"]`, http.StatusBadRequest},
		{"no scenarios", `[]`, http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := `{"scenario_paths":` + test.paths + `,"dry_run":true}`
			response := serveAgentRequest(handler.HandleStartBatchAgentRuns, http.MethodPost, "/api/agents/runs/batch", "", body)
			if response.Code != test.want {
				t.Fatalf("status = %d, want %d; body=%s", response.Code, test.want, response.Body.String())
			}
		})
	}
}

// startBothWays sends one single and one batch start of mission.yaml.
func startBothWays(handler *APIHandler) (single, batch *httptest.ResponseRecorder) {
	single = serveAgentRequest(handler.HandleStartAgentRun, http.MethodPost, "/api/agents/runs", "",
		`{"scenario_path":"mission.yaml","dry_run":true}`)
	batch = serveAgentRequest(handler.HandleStartBatchAgentRuns, http.MethodPost, "/api/agents/runs/batch", "",
		`{"scenario_paths":["mission.yaml"],"dry_run":true}`)
	return single, batch
}

func requireAgentStatus(t *testing.T, what string, response *httptest.ResponseRecorder, want int) {
	t.Helper()
	if response.Code != want {
		t.Errorf("%s: status = %d, want %d; body=%s", what, response.Code, want, response.Body.String())
	}
}

// Agent runs reach the case through MCP. Without an MCP URL a run used to
// start and then fail.
func TestAgentRunStartIsUnavailableWithoutMCP(t *testing.T) {
	isolateAgentConfig(t)
	handler, service := newAgentStartTestHandler(t, agentStartTestScenarios)
	service.SetMCPServerURL("")
	single, batch := startBothWays(handler)
	requireAgentStatus(t, "single start", single, http.StatusServiceUnavailable)
	requireAgentStatus(t, "batch start", batch, http.StatusServiceUnavailable)
}

func TestAgentRunStartIsUnavailableWhileTheServiceCloses(t *testing.T) {
	isolateAgentConfig(t)
	handler, service := newAgentStartTestHandler(t, agentStartTestScenarios)
	if err := service.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	single, batch := startBothWays(handler)
	requireAgentStatus(t, "single start", single, http.StatusServiceUnavailable)
	requireAgentStatus(t, "batch start", batch, http.StatusServiceUnavailable)
}

func TestAgentRunStartReportsStoreFailuresAsServerErrors(t *testing.T) {
	isolateAgentConfig(t)
	handler, service := newAgentStartTestHandler(t, agentStartTestScenarios)
	if err := service.statusStore.Close(); err != nil {
		t.Fatalf("close status store: %v", err)
	}
	single, batch := startBothWays(handler)
	requireAgentStatus(t, "single start", single, http.StatusInternalServerError)
	requireAgentStatus(t, "batch start", batch, http.StatusInternalServerError)
}

// TestAgentRunsNeedMCP opens a case on a service with MCP disabled and on one
// that serves MCP on the web port.
func TestAgentRunsNeedMCP(t *testing.T) {
	for _, test := range []struct {
		name    string
		mcpPort int
		want    int
	}{
		{"MCP disabled", 0, http.StatusServiceUnavailable},
		{"MCP on the web port", -1, http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			isolateAgentConfig(t)
			caseDir := newCaseWithRunningRun(t)
			scenarioDir := filepath.Join(filepath.Dir(caseDir), "scenarios")
			if err := os.Mkdir(scenarioDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(scenarioDir, "mission.yaml"), []byte(testMissionScenario), 0o644); err != nil {
				t.Fatal(err)
			}
			host, err := newCaseHost(Config{
				CasesDir: filepath.Dir(caseDir), Port: 8080, MCPPort: test.mcpPort, ScenarioDir: scenarioDir,
			})
			if err != nil {
				t.Fatalf("newCaseHost() error = %v", err)
			}
			t.Cleanup(host.Close)
			if err := host.activateCase(caseDir); err != nil {
				t.Fatalf("activateCase() error = %v", err)
			}
			response := serveAgentRequest(host.runtime.api.HandleStartAgentRun, http.MethodPost, "/api/agents/runs", "",
				`{"scenario_path":"mission.yaml","dry_run":true}`)
			requireAgentStatus(t, "start", response, test.want)
		})
	}
}

// TestAgentRunControlStatusCodes covers Stop, Pause, Resume and the run lookup:
// 404 for a run that is unknown or no longer active, 409 for a run that cannot
// change state now, and 500 when the status store fails.
func TestAgentRunControlStatusCodes(t *testing.T) {
	store, err := status.NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	// A worker whose engine does not exist yet, and one whose engine is idle.
	starting := NewAgentWorker("run-starting", &scenario.Scenario{}, "scenario.yaml", nil, store, false, 0)
	idle := NewAgentWorker("run-idle", &scenario.Scenario{}, "scenario.yaml", nil, store, false, 0)
	eng, err := engine.NewEngine(engine.EngineConfig{
		MCPServerURL: "http://127.0.0.1:1/mcp",
		LLMProvider:  llm.ProviderOllama,
		LLMConfig:    llm.ProviderConfig{BaseURL: "http://127.0.0.1:1", Model: "test"},
	})
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	if !idle.publishEngine(eng) {
		t.Fatal("engine was not published")
	}
	handler := &APIHandler{agentService: &AgentService{
		statusStore: store,
		workers:     map[string]*AgentWorker{"run-starting": starting, "run-idle": idle},
	}}

	for _, test := range []struct {
		name   string
		handle http.HandlerFunc
		action string
		runID  string
		want   int
	}{
		{"get unknown run", handler.HandleGetAgentRun, "", "run-unknown", http.StatusNotFound},
		{"stop unknown run", handler.HandleStopAgentRun, "stop", "run-unknown", http.StatusNotFound},
		{"pause unknown run", handler.HandlePauseAgentRun, "pause", "run-unknown", http.StatusNotFound},
		{"resume unknown run", handler.HandleResumeAgentRun, "resume", "run-unknown", http.StatusNotFound},
		{"pause run without an engine yet", handler.HandlePauseAgentRun, "pause", "run-starting", http.StatusConflict},
		{"resume run without an engine yet", handler.HandleResumeAgentRun, "resume", "run-starting", http.StatusConflict},
		{"pause idle engine", handler.HandlePauseAgentRun, "pause", "run-idle", http.StatusConflict},
		{"resume engine that is not paused", handler.HandleResumeAgentRun, "resume", "run-idle", http.StatusConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			target := "/api/agents/runs/" + test.runID
			method := http.MethodGet
			if test.action != "" {
				target += "/" + test.action
				method = http.MethodPost
			}
			response := serveAgentRequest(test.handle, method, target, test.runID, "")
			if response.Code != test.want {
				t.Fatalf("status = %d, want %d; body=%s", response.Code, test.want, response.Body.String())
			}
		})
	}

	if err := store.Close(); err != nil {
		t.Fatalf("close status store: %v", err)
	}
	requireAgentStatus(t, "get run, store closed",
		serveAgentRequest(handler.HandleGetAgentRun, http.MethodGet, "/api/agents/runs/run-unknown", "run-unknown", ""),
		http.StatusInternalServerError)
	requireAgentStatus(t, "stop run without a worker, store closed",
		serveAgentRequest(handler.HandleStopAgentRun, http.MethodPost, "/api/agents/runs/run-unknown/stop", "run-unknown", ""),
		http.StatusInternalServerError)
}

// requireAgentError checks the status and that the body is the API's JSON
// error: {"error": "<message>"}.
func requireAgentError(t *testing.T, what string, response *httptest.ResponseRecorder, want int) {
	t.Helper()
	var body struct {
		Error string `json:"error"`
	}
	if response.Code != want {
		t.Errorf("%s: status = %d, want %d; body=%s", what, response.Code, want, response.Body.String())
	} else if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Error == "" {
		t.Errorf("%s: body = %q, want a JSON error (decode error %v)", what, response.Body.String(), err)
	}
}

// TestAgentRunReadAndDeleteStatusCodes covers the run's thinking, steps,
// stats, annotations, revert and delete endpoints: 404 for a run that does not
// exist, and 500 when the status store fails.
func TestAgentRunReadAndDeleteStatusCodes(t *testing.T) {
	caseDir := t.TempDir()
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = annotations.Close() })
	for _, runID := range []string{"run-done", "run-delete"} {
		if err := store.CreateRunWithScenarioID(runID, "scenario-1", "Scenario", "scenario.yaml", false); err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateRunStatus(runID, "completed", ""); err != nil {
			t.Fatal(err)
		}
	}
	handler := &APIHandler{
		annotations: annotations,
		agentService: &AgentService{
			statusStore: store,
			workers:     make(map[string]*AgentWorker),
			annotations: annotations,
		},
	}
	thinking := func(runID string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleGetAgentThinking, http.MethodGet, "/api/agents/runs/"+runID+"/thinking", runID, "")
	}
	steps := func(runID string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleGetAgentRunSteps, http.MethodGet, "/api/agents/runs/"+runID+"/steps", runID, "")
	}
	stats := func(runID string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleGetAgentRunStats, http.MethodGet, "/api/agents/runs/"+runID+"/stats", runID, "")
	}
	runAnnotations := func(runID string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleGetAgentRunAnnotations, http.MethodGet, "/api/agents/runs/"+runID+"/annotations", runID, "")
	}
	revert := func(runID string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleRevertAgentRunAnnotations, http.MethodPost, "/api/agents/runs/"+runID+"/revert-annotations", runID, "")
	}
	deleteRun := func(runID string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleDeleteAgentRun, http.MethodDelete, "/api/agents/runs/"+runID, runID, "")
	}

	requireAgentError(t, "thinking, unknown run", thinking("run-unknown"), http.StatusNotFound)
	requireAgentError(t, "steps, unknown run", steps("run-unknown"), http.StatusNotFound)
	requireAgentError(t, "stats, unknown run", stats("run-unknown"), http.StatusNotFound)
	requireAgentError(t, "annotations, unknown run", runAnnotations("run-unknown"), http.StatusNotFound)
	requireAgentError(t, "revert, unknown run", revert("run-unknown"), http.StatusNotFound)
	requireAgentError(t, "delete, unknown run", deleteRun("run-unknown"), http.StatusNotFound)

	requireAgentStatus(t, "delete", deleteRun("run-delete"), http.StatusOK)
	if _, err := store.GetRun("run-delete"); !errors.Is(err, status.ErrRunNotFound) {
		t.Errorf("GetRun() after delete error = %v, want ErrRunNotFound", err)
	}
	requireAgentError(t, "delete, deleted run", deleteRun("run-delete"), http.StatusNotFound)

	if err := store.Close(); err != nil {
		t.Fatalf("close status store: %v", err)
	}
	requireAgentError(t, "thinking, store closed", thinking("run-done"), http.StatusInternalServerError)
	requireAgentError(t, "steps, store closed", steps("run-done"), http.StatusInternalServerError)
	requireAgentError(t, "stats, store closed", stats("run-done"), http.StatusInternalServerError)
	requireAgentError(t, "annotations, store closed", runAnnotations("run-done"), http.StatusInternalServerError)
	requireAgentError(t, "revert, store closed", revert("run-done"), http.StatusInternalServerError)
	requireAgentError(t, "delete, store closed", deleteRun("run-done"), http.StatusInternalServerError)
}

// The steps of a run are a JSON list, empty for a run without steps; they used
// to be null then, and null for a run that does not exist.
func TestAgentRunStepsAnswerAList(t *testing.T) {
	store, err := status.NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, runID := range []string{"run-without-steps", "run-with-steps"} {
		if err := store.CreateRun(runID, "Scenario", "scenario.yaml", false); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.AddStep("run-with-steps", 0, "Find seeds", "query"); err != nil {
		t.Fatal(err)
	}
	handler := &APIHandler{agentService: &AgentService{statusStore: store, workers: make(map[string]*AgentWorker)}}
	steps := func(runID string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleGetAgentRunSteps, http.MethodGet, "/api/agents/runs/"+runID+"/steps", runID, "")
	}

	requireAgentError(t, "unknown run", steps("run-unknown"), http.StatusNotFound)
	response := steps("run-without-steps")
	if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != "[]" {
		t.Errorf("run without steps: status = %d, body = %s; want 200 and []", response.Code, response.Body.String())
	}
	response = steps("run-with-steps")
	var listed []status.AgentStep
	if response.Code != http.StatusOK {
		t.Fatalf("run with steps: status = %d, body = %s", response.Code, response.Body.String())
	}
	if err := json.Unmarshal(response.Body.Bytes(), &listed); err != nil || len(listed) != 1 || listed[0].StepName != "Find seeds" {
		t.Errorf("run with steps: body = %s (decode error %v), want its one step", response.Body.String(), err)
	}
}

func TestScenarioEditorStatusCodes(t *testing.T) {
	root := t.TempDir()
	scenarioDir := filepath.Join(root, "scenarios")
	if err := os.Mkdir(scenarioDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		filepath.Join(scenarioDir, "editable.yaml"): editableScenarioYAML,
		filepath.Join(scenarioDir, "notes.txt"):     editableScenarioYAML,
		filepath.Join(root, "outside.yaml"):         editableScenarioYAML,
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	handler := &APIHandler{agentService: &AgentService{scenarioDir: scenarioDir}}
	valid, err := json.Marshal(map[string]string{"content": editableScenarioYAML})
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleGetScenario, http.MethodGet,
			"/api/agents/scenarios/content?path="+url.QueryEscape(path), "", "")
	}
	save := func(path, body string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleSaveScenario, http.MethodPut,
			"/api/agents/scenarios/content?path="+url.QueryEscape(path), "", body)
	}

	requireAgentStatus(t, "get missing scenario", get("missing.yaml"), http.StatusNotFound)
	requireAgentStatus(t, "get file outside the scenario directory", get("../outside.yaml"), http.StatusBadRequest)
	requireAgentStatus(t, "get file without a YAML extension", get("notes.txt"), http.StatusBadRequest)
	requireAgentStatus(t, "save missing scenario", save("missing.yaml", string(valid)), http.StatusNotFound)
	requireAgentStatus(t, "save scenario that fails validation",
		save("editable.yaml", `{"content":"name: missing id and mission\n"}`), http.StatusBadRequest)
	requireAgentStatus(t, "save with an unknown field",
		save("editable.yaml", `{"content":"","contents":"x"}`), http.StatusBadRequest)

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file permissions cannot make a scenario unreadable or unwritable here")
	}
	if err := os.WriteFile(filepath.Join(scenarioDir, "unreadable.yaml"), []byte(editableScenarioYAML), 0o000); err != nil {
		t.Fatal(err)
	}
	lockedDir := filepath.Join(scenarioDir, "locked")
	if err := os.Mkdir(lockedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lockedDir, "locked.yaml"), []byte(editableScenarioYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockedDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lockedDir, 0o755) })
	requireAgentStatus(t, "get unreadable scenario", get("unreadable.yaml"), http.StatusInternalServerError)
	requireAgentStatus(t, "save into a read-only directory", save("locked/locked.yaml", string(valid)), http.StatusInternalServerError)
}
