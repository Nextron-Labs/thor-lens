package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// These tests pin what `run` does before the engine takes over: which provider
// it selects, the budget it gives the engine, what it prints, and the debug log
// it leaves behind. They run the real command in a child process (see runCLI),
// against fake MCP and model endpoints.

const (
	// completeEmptyPage is a search_events result that ends discovery cleanly.
	completeEmptyPage = `{"events":[],"has_more":false,"data_version":1,"exclusion_version":"v1"}`
	// incompletePage lacks the versions discovery needs for stable pagination,
	// so the discovery todo fails.
	incompletePage = `{"events":[]}`
)

// fakeLensRunID is the run ID the fake lens registers a run under.
const fakeLensRunID = "mcp-run-test"

// newFakeLens answers every MCP tool call with a tool result whose text is
// payload, except that it registers a run (begin_agent_run) and ends it.
func newFakeLens(t *testing.T, payload string) *httptest.Server {
	t.Helper()
	answer := func(text string) []byte {
		response, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": text}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	response := answer(payload)
	begun := answer(`{"run_id":"` + fakeLensRunID + `","run_token":"test-token"}`)
	ended := answer(`{"run_id":"` + fakeLensRunID + `","ended":true}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var call struct {
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &call)
		w.Header().Set("Content-Type", "application/json")
		switch call.Params.Name {
		case "begin_agent_run":
			_, _ = w.Write(begun)
		case "end_agent_run":
			_, _ = w.Write(ended)
		default:
			_, _ = w.Write(response)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// newStalledLens accepts MCP calls and never answers them; only the caller
// giving up ends a request.
func newStalledLens(t *testing.T) *httptest.Server {
	t.Helper()
	stop := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The server notices a client that hangs up only after the body is read.
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(stop) }) // runs first, so Close does not wait for a stalled handler
	return server
}

// recordedLLMRequest is one request a model endpoint received.
type recordedLLMRequest struct {
	path          string
	authorization string
	apiKey        string
	body          map[string]any
}

// maxTokens is the output-token limit of the request in whichever field the
// provider uses for it.
func (r recordedLLMRequest) maxTokens() any {
	for _, field := range []string{"max_completion_tokens", "max_tokens"} {
		if value, ok := r.body[field]; ok {
			return value
		}
	}
	if options, ok := r.body["options"].(map[string]any); ok {
		return options["num_predict"]
	}
	return nil
}

// llmRecorder is a model endpoint that records each request and refuses it
// with a non-retryable status, so the run stops at its first model call.
type llmRecorder struct {
	*httptest.Server
	mu       sync.Mutex
	requests []recordedLLMRequest
}

const llmRecorderRefusal = "llm-recorder-refusal"

func newLLMRecorder(t *testing.T) *llmRecorder {
	t.Helper()
	recorder := &llmRecorder{}
	recorder.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		recorder.mu.Lock()
		recorder.requests = append(recorder.requests, recordedLLMRequest{
			path:          r.URL.Path,
			authorization: r.Header.Get("Authorization"),
			apiKey:        r.Header.Get("x-api-key"),
			body:          body,
		})
		recorder.mu.Unlock()
		http.Error(w, llmRecorderRefusal, http.StatusBadRequest)
	}))
	t.Cleanup(recorder.Close)
	return recorder
}

func (r *llmRecorder) first(t *testing.T) recordedLLMRequest {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.requests) == 0 {
		t.Fatal("the model endpoint received no request")
	}
	return r.requests[0]
}

func writeTestFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// discoveryScenario is a mission scenario whose first step is a literal MCP
// search, so it runs without a model. limits is YAML for the limits section,
// or empty.
func discoveryScenario(t *testing.T, limits string) string {
	t.Helper()
	return writeTestFile(t, "scenario.yaml", `version: "3"
id: cli-flow
name: CLI flow scenario
description: Hermetic scenario for run setup tests
goals:
  - id: services
    description: Find unusual Windows services
mission: |
  Find unusual Windows services.
  Report only what the data supports.
`+limits+`deterministic_discovery:
  page_size: 10
  max_pages_per_query: 1
  families:
    - id: services
      quota: 1
      queries:
        - text: 'Windows service'
      match_terms:
        - 'Windows service'
`)
}

const allScenarioLimits = `limits:
  max_runtime: 7m
  max_llm_calls: 7
  max_total_actions: 77
  max_steps: 70
  max_depth: 3
  skip_pattern_threshold: 6
`

// assertInOrder fails unless every fragment occurs in output, each after the
// previous one.
func assertInOrder(t *testing.T, output string, fragments ...string) {
	t.Helper()
	rest := output
	for _, fragment := range fragments {
		index := strings.Index(rest, fragment)
		if index < 0 {
			t.Fatalf("%q missing or out of order in output:\n%s", fragment, output)
		}
		rest = rest[index+len(fragment):]
	}
}

func TestRunPrintsScenarioProgressSummaryAndDebugLog(t *testing.T) {
	lens := newFakeLens(t, completeEmptyPage)
	scenarioPath := discoveryScenario(t, allScenarioLimits)
	workDir := t.TempDir()

	stdout, stderr, exitCode := runCLIIn(t, workDir, "run", "--server", lens.URL+"/mcp",
		"--config", writeAgentConfig(t, "http://127.0.0.1:1"), "--scenario", scenarioPath, "--debug")

	if exitCode != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
	}
	assertInOrder(t, stdout,
		"THOR Lens Agent - Scenario Execution",
		"Server: "+lens.URL+"/mcp",
		"Loading scenario: "+scenarioPath,
		"├─ ID: cli-flow",
		"├─ Name: CLI flow scenario",
		"├─ Version: 3",
		"├─ Type: Mission-based (dynamic planning)",
		"├─ Goals: 1",
		"│   [1] Find unusual Windows services",
		"├─ Limits:",
		"│   ├─ Max runtime: 7m",
		"│   └─ Max LLM calls: 7",
		"├─ Mission:",
		"│   Find unusual Windows services.",
		"│   Report only what the data supports.",
		"└─ Description: Hermetic scenario for run setup tests",
		"MCP Server: "+lens.URL+"/mcp",
		"Using Ollama provider, model: test-model",
		"Starting investigation engine...",
		"Run ID: "+fakeLensRunID,
		"[planning] Starting investigation",
		"[complete] Investigation Summary",
		"Investigation Complete",
		"📊 Statistics:",
		"├─ Events analyzed:  0",
		"├─ Todos processed:  1",
		"└─ Todos pending:    0",
		"Duration: ",
		"Debug log written to: agent-debug-",
	)
	if strings.Contains(stdout, "DRY RUN MODE") {
		t.Errorf("a run without --dry-run announced a dry run:\n%s", stdout)
	}
	if strings.Contains(stdout, "Investigation Partial") {
		t.Errorf("a complete run was reported as partial:\n%s", stdout)
	}

	logs, err := filepath.Glob(filepath.Join(workDir, "agent-debug-*.log"))
	if err != nil || len(logs) != 1 {
		t.Fatalf("debug logs in the working directory = %v (err %v), want exactly one", logs, err)
	}
	debugLog, err := os.ReadFile(logs[0])
	if err != nil {
		t.Fatal(err)
	}
	assertInOrder(t, string(debugLog),
		"THOR Lens Agent Debug Log",
		"Run ID: "+fakeLensRunID,
		"Server: "+lens.URL+"/mcp",
		"Scenario: "+scenarioPath,
		"Scenario ID: cli-flow",
		"Duration: ",
		"Statistics:",
		"Events analyzed: 0",
		"Todos processed: 1",
		"Todos pending: 0",
		"Thinking Log:",
		"planning: Starting investigation",
		"complete: Investigation Summary",
	)

	// The log holds the case's evidence as the model saw it: only the user
	// may read it, whatever the umask.
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(logs[0])
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("debug log mode = %v, want -rw-------", mode)
	}
}

func TestRunReportsPartialOutcomeWithoutDebugLog(t *testing.T) {
	lens := newFakeLens(t, incompletePage)
	workDir := t.TempDir()

	stdout, stderr, exitCode := runCLIIn(t, workDir, "run", "--server", lens.URL+"/mcp",
		"--config", writeAgentConfig(t, "http://127.0.0.1:1"), "--scenario", discoveryScenario(t, ""), "--dry-run")

	if exitCode != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
	}
	assertInOrder(t, stdout,
		"DRY RUN MODE - annotations will not be changed",
		"Starting investigation engine...",
		"[error] Todo failed after retries",
		"Investigation Partial",
		"⚠️  1 todo(s) failed",
		"├─ Todos failed:     1",
	)
	if !strings.Contains(stderr, "investigation completed partially: 1 todo(s) failed") {
		t.Errorf("stderr does not report the partial outcome:\n%s", stderr)
	}
	if strings.Contains(stdout, "[DEBUG") || strings.Contains(stdout, "Debug log written") {
		t.Errorf("debug output without --debug:\n%s", stdout)
	}
	if logs, _ := filepath.Glob(filepath.Join(workDir, "agent-debug-*.log")); len(logs) != 0 {
		t.Errorf("debug log written without --debug: %v", logs)
	}
}

// The scenario's max_runtime reaches the engine: a run whose MCP calls never
// return stops at it and is reported as partial.
func TestRunStopsAtTheScenarioRuntimeLimit(t *testing.T) {
	lens := newStalledLens(t)

	stdout, stderr, exitCode := runCLI(t, "run", "--server", lens.URL+"/mcp",
		"--config", writeAgentConfig(t, "http://127.0.0.1:1"), "--scenario", discoveryScenario(t, "limits:\n  max_runtime: 1s\n"), "--dry-run")

	if exitCode != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
	}
	if !strings.Contains(stdout, "Investigation Partial") || !strings.Contains(stderr, "max runtime (1s) reached") {
		t.Fatalf("the run did not stop at max_runtime 1s\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
}

// The budget the engine gets, as --debug prints it.
func TestRunResolvesLimitsFromScenarioAndFlags(t *testing.T) {
	lens := newFakeLens(t, completeEmptyPage)
	config := writeAgentConfig(t, "http://127.0.0.1:1")

	tests := []struct {
		name   string
		limits string
		flags  []string
		want   []string
	}{
		{
			name:   "scenario limits",
			limits: allScenarioLimits,
			want:   []string{"Engine limits: maxRuntime=7m0s, maxLLMCalls=7, maxLLMTokens=750000, maxActions=77, maxTodos=1000, maxSteps=70, maxDepth=3, patternThreshold=6"},
		},
		{
			name:   "--max-actions wins over the scenario",
			limits: allScenarioLimits,
			flags:  []string{"--max-actions", "3"},
			want:   []string{"Max actions: 3", "Engine limits: maxRuntime=7m0s, maxLLMCalls=7, maxLLMTokens=750000, maxActions=3, maxTodos=1000, maxSteps=70, maxDepth=3, patternThreshold=6"},
		},
		{
			name: "defaults",
			want: []string{"Engine limits: maxRuntime=30m0s, maxLLMCalls=100, maxLLMTokens=750000, maxActions=500, maxTodos=1000, maxSteps=1000, maxDepth=4, patternThreshold=5"},
		},
		{
			name:   "steps follow the discovery cap",
			limits: "limits:\n  max_total_actions: 77\n  max_todos: 2500\n",
			want:   []string{"Engine limits: maxRuntime=30m0s, maxLLMCalls=100, maxLLMTokens=750000, maxActions=77, maxTodos=2500, maxSteps=2500, maxDepth=4, patternThreshold=5"},
		},
		{
			// Negative values are refused (TestRunRefusesLimitsItCannotKeep).
			name:   "zero values take the defaults",
			limits: "limits:\n  max_runtime: 0s\n  max_llm_calls: 0\n  max_total_actions: 0\n  skip_pattern_threshold: 0\n",
			flags:  []string{"--max-actions", "0"},
			want:   []string{"Engine limits: maxRuntime=30m0s, maxLLMCalls=100, maxLLMTokens=750000, maxActions=500, maxTodos=1000, maxSteps=1000, maxDepth=4, patternThreshold=5"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"run", "--server", lens.URL + "/mcp", "--config", config,
				"--scenario", discoveryScenario(t, tt.limits), "--dry-run", "--debug"}, tt.flags...)

			stdout, stderr, exitCode := runCLI(t, args...)

			if exitCode != 0 {
				t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
			}
			assertInOrder(t, stdout, tt.want...)
		})
	}
}

func TestRunRejectsScenariosAndConfigsItCannotRun(t *testing.T) {
	config := writeAgentConfig(t, "http://127.0.0.1:1")

	tests := []struct {
		name       string
		config     string
		scenario   string
		wantStderr string
	}{
		{
			name:       "step-based scenario",
			config:     config,
			scenario:   "version: 1\nid: steps\nname: Steps\nsteps:\n  - name: find\n    type: query\n    mcp_tool: search_events\n    output_var: events\n",
			wantStderr: "step-based scenarios are not implemented; use a mission-based scenario",
		},
		{
			name:       "invalid scenario",
			config:     config,
			scenario:   "version: 1\nid: invalid\nname: Invalid\n",
			wantStderr: "scenario validation failed: scenario must have a 'mission' field",
		},
		{
			name:       "unreadable config",
			config:     filepath.Join(t.TempDir(), "missing.yaml"),
			scenario:   "version: 1\nid: ok\nname: OK\nmission: Look around.\n",
			wantStderr: "failed to load config: failed to read config file",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, exitCode := runCLI(t, "run", "--server", "http://127.0.0.1:1/mcp",
				"--config", tt.config, "--scenario", writeTestFile(t, "scenario.yaml", tt.scenario))

			if exitCode != 1 {
				t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
			}
			if !strings.Contains(stderr, tt.wantStderr) {
				t.Fatalf("stderr does not contain %q:\n%s", tt.wantStderr, stderr)
			}
			if strings.Contains(stdout, "Starting investigation engine") {
				t.Fatalf("the engine started:\n%s", stdout)
			}
		})
	}
}

// Provider selection as the CLI sees it. A configuration that LoadConfig
// rejects never reaches the selection, so its errors come from loading.
func TestRunProviderSelectionErrors(t *testing.T) {
	scenarioPath := writeMissionScenario(t)
	providerConfig := func(body string) string {
		return writeTestFile(t, "agent_config.yaml", body)
	}

	tests := []struct {
		name       string
		config     string // empty: no --config and no ./config/agent_config.yaml
		wantStdout string
		wantStderr string
	}{
		{
			name:       "no configuration at all",
			wantStdout: "WARNING: No LLM provider enabled!",
			wantStderr: "no default LLM provider",
		},
		{
			name:       "OpenAI without API key",
			config:     providerConfig("default_provider: openai\nproviders:\n  openai:\n    enabled: true\n"),
			wantStdout: "WARNING: OpenAI enabled but no API key configured!",
			wantStderr: "default LLM provider OpenAI has no API key configured",
		},
		{
			name:       "Anthropic without API key",
			config:     providerConfig("default_provider: anthropic\nproviders:\n  anthropic:\n    enabled: true\n"),
			wantStderr: "default LLM provider Anthropic has no API key configured",
		},
		{
			name:       "OpenRouter without API key",
			config:     providerConfig("default_provider: openrouter\nproviders:\n  openrouter:\n    enabled: true\n"),
			wantStderr: "default LLM provider OpenRouter has no API key configured",
		},
		{
			name:       "Ollama Cloud without API key",
			config:     providerConfig("default_provider: ollama\nproviders:\n  ollama:\n    enabled: true\n    cloud: true\n"),
			wantStderr: "default LLM provider Ollama Cloud has no API key configured",
		},
		{
			name:       "default provider disabled",
			config:     providerConfig("default_provider: anthropic\nproviders:\n  anthropic:\n    enabled: false\n    api_key: sk-test\n"),
			wantStderr: `failed to load config: invalid agent config: default_provider "anthropic" is not enabled`,
		},
		{
			name:       "unsupported provider",
			config:     providerConfig("default_provider: gemini\nproviders:\n  gemini:\n    enabled: true\n    api_key: sk-test\n"),
			wantStderr: `failed to load config: invalid agent config: default_provider "gemini" is not supported`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := []string{"run", "--server", "http://127.0.0.1:1/mcp", "--scenario", scenarioPath}
			if tt.config != "" {
				args = append(args, "--config", tt.config)
			}

			stdout, stderr, exitCode := runCLI(t, args...)

			if exitCode != 1 {
				t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
			}
			if !strings.Contains(stdout, tt.wantStdout) {
				t.Errorf("stdout does not contain %q:\n%s", tt.wantStdout, stdout)
			}
			if !strings.Contains(stderr, tt.wantStderr) {
				t.Errorf("stderr does not contain %q:\n%s", tt.wantStderr, stderr)
			}
			if strings.Contains(stdout, "Starting investigation engine") {
				t.Errorf("the engine started:\n%s", stdout)
			}
		})
	}
}

// A run whose configuration or scenario does not load reports only the error:
// no banner, provider warning or scenario header comes before it.
func TestRunPrintsNothingBeforeItsInputsLoad(t *testing.T) {
	config := writeAgentConfig(t, "http://127.0.0.1:1")
	scenarioPath := writeMissionScenario(t)
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{name: "missing scenario", args: []string{"--config", config, "--scenario", filepath.Join(t.TempDir(), "missing.yaml")},
			wantStderr: "Error: failed to load scenario: "},
		{name: "invalid scenario", args: []string{"--config", config, "--scenario", writeTestFile(t, "invalid.yaml", "version: 1\nid: invalid\nname: Invalid\n")},
			wantStderr: "Error: scenario validation failed: "},
		{name: "missing config", args: []string{"--config", filepath.Join(t.TempDir(), "missing.yaml"), "--scenario", scenarioPath},
			wantStderr: "Error: failed to load config: "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, exitCode := runCLI(t, append([]string{"run", "--server", "http://127.0.0.1:1/mcp"}, tt.args...)...)

			if exitCode != 1 || !strings.HasPrefix(stderr, tt.wantStderr) {
				t.Fatalf("exit code %d, stderr %q; want 1 and an error starting with %q", exitCode, stderr, tt.wantStderr)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want nothing before the error", stdout)
			}
		})
	}
}

// --debug writes its log into the working directory. A log that cannot be
// written is reported; the run itself still succeeds.
func TestRunReportsADebugLogItCannotWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a read-only directory needs POSIX permissions")
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes into read-only directories")
	}
	lens := newFakeLens(t, completeEmptyPage)
	workDir := t.TempDir()
	if err := os.Chmod(workDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(workDir, 0o755) })

	stdout, stderr, exitCode := runCLIIn(t, workDir, "run", "--server", lens.URL+"/mcp",
		"--config", writeAgentConfig(t, "http://127.0.0.1:1"), "--scenario", discoveryScenario(t, ""), "--dry-run", "--debug")

	if exitCode != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
	}
	if !strings.Contains(stderr, "Warning: debug log not written: open agent-debug-") {
		t.Errorf("stderr does not report the missing debug log:\n%s", stderr)
	}
	if strings.Contains(stdout, "Debug log written to") {
		t.Errorf("stdout claims a debug log:\n%s", stdout)
	}
}

// A file at the default path that exists but does not load stops the run with
// its path and the reason, as --config does. Only a missing file means the
// built-in defaults.
func TestRunStopsOnADefaultConfigThatDoesNotLoad(t *testing.T) {
	workDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(workDir, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "config", "agent_config.yaml"), []byte("llm:\n  timeout_seconds: 99999\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, exitCode := runCLIIn(t, workDir, "run", "--server", "http://127.0.0.1:1/mcp", "--scenario", writeMissionScenario(t))

	want := "Error: failed to load config: " + filepath.Join("config", "agent_config.yaml") +
		": invalid agent config: llm.timeout_seconds must be between 1 and 3600\n"
	if exitCode != 1 || stderr != want {
		t.Fatalf("exit code %d, stderr %q; want 1 and %q\nstdout:\n%s", exitCode, stderr, want, stdout)
	}
	if strings.Contains(stdout, "No LLM provider enabled") || strings.Contains(stdout, "Starting investigation engine") {
		t.Errorf("the run went on with the defaults:\n%s", stdout)
	}
}

// Without a provider the warning names the files the CLI reads; the
// home-directory file is the server's fallback, not the CLI's.
func TestRunWarningNamesTheConfigFilesTheCLIReads(t *testing.T) {
	stdout, _, _ := runCLI(t, "run", "--server", "http://127.0.0.1:1/mcp", "--scenario", writeMissionScenario(t))

	assertInOrder(t, stdout, "WARNING: No LLM provider enabled!", "Configure an LLM in ./config/agent_config.yaml or pass --config")
	if strings.Contains(stdout, ".thorlens-agents") {
		t.Errorf("the warning names a file the CLI does not read:\n%s", stdout)
	}
}

// A CLI run reaches the case only over MCP, which deliberately offers no way to
// store structured assessments. A run that may change annotations says so
// before it starts; a dry run stores none from anywhere and does not.
func TestRunSaysThatItStoresNoStructuredAssessments(t *testing.T) {
	lens := newFakeLens(t, completeEmptyPage)
	config := writeAgentConfig(t, "http://127.0.0.1:1")
	const notice = "CLI runs do not store structured AI assessments"

	for _, dryRun := range []bool{false, true} {
		args := []string{"run", "--server", lens.URL + "/mcp", "--config", config, "--scenario", discoveryScenario(t, "")}
		if dryRun {
			args = append(args, "--dry-run")
		}

		stdout, stderr, exitCode := runCLI(t, args...)

		if exitCode != 0 {
			t.Fatalf("dry run %t: exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", dryRun, exitCode, stdout, stderr)
		}
		if dryRun {
			if strings.Contains(stdout, notice) {
				t.Errorf("a dry run printed the assessment notice:\n%s", stdout)
			}
			continue
		}
		assertInOrder(t, stdout, "MCP Server: ", notice, "Agent Management", "Starting investigation engine...")
	}
}

// Without a default provider a CLI run fails with the words a run started from
// Agent Management stores as its failure message.
func TestRunNamesAMissingDefaultProviderLikeTheWorker(t *testing.T) {
	_, stderr, exitCode := runCLI(t, "run", "--server", "http://127.0.0.1:1/mcp", "--scenario", writeMissionScenario(t))

	if exitCode != 1 || !strings.Contains(stderr, "Error: no default LLM provider is configured\n") {
		t.Fatalf("exit code = %d, want 1 with %q; stderr:\n%s", exitCode, "no default LLM provider is configured", stderr)
	}
}

// The selected provider is the one the run talks to, with its endpoint, model,
// key, and the provider-independent output limit.
func TestRunTalksToTheSelectedProvider(t *testing.T) {
	scenarioPath := writeMissionScenario(t)

	// An evidence budget far above the default shows that local Ollama sizes
	// its context window from the configuration.
	const evidenceBudget = 100000

	tests := []struct {
		name          string
		provider      string
		extra         string
		basePath      string
		wantPath      string
		wantAuth      string
		wantAPIKeyHdr string
		wantNumCtx    bool
	}{
		{name: "openai", provider: "openai", wantPath: "/openai/chat/completions", wantAuth: "Bearer sk-openai"},
		{name: "anthropic", provider: "anthropic", wantPath: "/anthropic/v1/messages", wantAPIKeyHdr: "sk-anthropic"},
		{name: "openrouter", provider: "openrouter", wantPath: "/openrouter/chat/completions", wantAuth: "Bearer sk-openrouter"},
		{name: "local ollama", provider: "ollama", wantPath: "/ollama/api/chat", wantNumCtx: true},
		{name: "local ollama behind an OpenAI-compatible proxy", provider: "ollama", basePath: "/v1", wantPath: "/ollama/v1/chat/completions"},
		{name: "ollama cloud", provider: "ollama", extra: "    cloud: true\n", wantPath: "/ollama/chat", wantAuth: "Bearer sk-ollama"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			llm := newLLMRecorder(t)
			apiKey := ""
			if tt.wantAuth != "" || tt.wantAPIKeyHdr != "" {
				apiKey = "    api_key: sk-" + tt.provider + "\n"
			}
			config := writeTestFile(t, "agent_config.yaml", "default_provider: "+tt.provider+"\nproviders:\n  "+tt.provider+
				":\n    enabled: true\n    model: "+tt.provider+"-test-model\n    base_url: "+llm.URL+"/"+tt.provider+tt.basePath+"\n"+apiKey+tt.extra+
				"llm:\n  timeout_seconds: 5\n  retry_attempts: 1\n  structured_output_retries: 1\n  max_output_tokens: 64\n"+
				"default_limits:\n  max_context_tokens: "+strconv.Itoa(evidenceBudget)+"\n")

			_, stderr, exitCode := runCLI(t, "run", "--server", "http://127.0.0.1:1/mcp", "--config", config, "--scenario", scenarioPath, "--dry-run")

			if exitCode != 1 || !strings.Contains(stderr, llmRecorderRefusal) {
				t.Fatalf("exit code = %d, want 1 with the model's refusal; stderr:\n%s", exitCode, stderr)
			}
			request := llm.first(t)
			if request.path != tt.wantPath {
				t.Errorf("request path = %q, want %q", request.path, tt.wantPath)
			}
			if request.body["model"] != tt.provider+"-test-model" {
				t.Errorf("request model = %v, want %q", request.body["model"], tt.provider+"-test-model")
			}
			if request.authorization != tt.wantAuth || request.apiKey != tt.wantAPIKeyHdr {
				t.Errorf("credentials = (Authorization %q, x-api-key %q), want (%q, %q)", request.authorization, request.apiKey, tt.wantAuth, tt.wantAPIKeyHdr)
			}
			if request.maxTokens() != float64(64) {
				t.Errorf("output token limit = %v, want 64", request.maxTokens())
			}
			options, _ := request.body["options"].(map[string]any)
			numCtx, hasNumCtx := options["num_ctx"].(float64)
			if hasNumCtx != tt.wantNumCtx || (tt.wantNumCtx && numCtx <= evidenceBudget) {
				t.Errorf("options.num_ctx = %v (set %v), want set %v and above the evidence budget %d", options["num_ctx"], hasNumCtx, tt.wantNumCtx, evidenceBudget)
			}
		})
	}
}
