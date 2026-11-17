package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
	agentruntime "github.com/NextronSystems/thor-lens/internal/agents/runtime"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/NextronSystems/thor-lens/internal/agents/status"
)

// These tests pin how a worker sets up its engine: which provider it selects,
// how it talks to it, and the budget it runs with. They go through
// runWithEngine against fake MCP and model endpoints.

func TestAgentWorkerReportsProviderSelectionErrors(t *testing.T) {
	enabled := func(provider string, settings config.ProviderConfig) *config.Config {
		cfg := &config.Config{DefaultProvider: provider}
		settings.Enabled = true
		switch provider {
		case "openai":
			cfg.Providers.OpenAI = settings
		case "anthropic":
			cfg.Providers.Anthropic = settings
		case "openrouter":
			cfg.Providers.OpenRouter = settings
		case "ollama":
			cfg.Providers.Ollama = settings
		}
		return cfg
	}

	tests := []struct {
		name    string
		config  *config.Config
		wantErr string
	}{
		{name: "no configuration", config: nil, wantErr: "LLM configuration is missing"},
		{name: "no default provider", config: &config.Config{}, wantErr: "no default LLM provider is configured"},
		{name: "unsupported provider", config: &config.Config{DefaultProvider: "gemini"}, wantErr: `default LLM provider "gemini" is not supported`},
		{name: "OpenAI disabled", config: &config.Config{DefaultProvider: "openai"}, wantErr: "default LLM provider OpenAI is not enabled"},
		{name: "Anthropic disabled", config: &config.Config{DefaultProvider: "anthropic"}, wantErr: "default LLM provider Anthropic is not enabled"},
		{name: "OpenRouter disabled", config: &config.Config{DefaultProvider: "openrouter"}, wantErr: "default LLM provider OpenRouter is not enabled"},
		{name: "Ollama disabled", config: &config.Config{DefaultProvider: "ollama"}, wantErr: "default LLM provider Ollama is not enabled"},
		{name: "OpenAI without key", config: enabled("openai", config.ProviderConfig{}), wantErr: "default LLM provider OpenAI has no API key configured"},
		{name: "Anthropic without key", config: enabled("anthropic", config.ProviderConfig{}), wantErr: "default LLM provider Anthropic has no API key configured"},
		{name: "OpenRouter without key", config: enabled("openrouter", config.ProviderConfig{}), wantErr: "default LLM provider OpenRouter has no API key configured"},
		{name: "Ollama Cloud without key", config: enabled("ollama", config.ProviderConfig{Cloud: true}), wantErr: "default LLM provider Ollama Cloud has no API key configured"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			worker := NewAgentWorker("run-provider-error", &scenario.Scenario{Mission: "Look around."}, "scenario.yaml", tt.config, nil, true, 0)
			worker.SetMCPServerURL("http://127.0.0.1:1/mcp")

			_, _, err := worker.runWithEngine(context.Background())

			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("runWithEngine() error = %v, want %q", err, tt.wantErr)
			}
			if worker.getEngine() != nil {
				t.Fatal("an engine was created although provider selection failed")
			}
		})
	}
}

// workerLLMRequest is one request the fake model endpoint received.
type workerLLMRequest struct {
	path          string
	authorization string
	apiKey        string
	body          map[string]any
}

// newRefusingLLM records every model request and refuses it with a
// non-retryable status, so the run stops at its first model call.
func newRefusingLLM(t *testing.T) (*httptest.Server, func() []workerLLMRequest) {
	t.Helper()
	var mu sync.Mutex
	var requests []workerLLMRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		requests = append(requests, workerLLMRequest{
			path:          r.URL.Path,
			authorization: r.Header.Get("Authorization"),
			apiKey:        r.Header.Get("x-api-key"),
			body:          body,
		})
		mu.Unlock()
		http.Error(w, "refused by the test endpoint", http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)
	return server, func() []workerLLMRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]workerLLMRequest(nil), requests...)
	}
}

func newWorkerStatusStore(t *testing.T, runID string) *status.StatusStore {
	t.Helper()
	store, err := status.NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.CreateRunWithScenarioID(runID, "setup", "Setup", "scenario.yaml", true); err != nil {
		t.Fatalf("CreateRunWithScenarioID() error = %v", err)
	}
	return store
}

func TestAgentWorkerTalksToTheSelectedProvider(t *testing.T) {
	llmEndpoint, received := newRefusingLLM(t)
	reliability := config.LLMConfig{TimeoutSeconds: 5, RetryAttempts: 1, StructuredOutputRetries: 1, MaxOutputTokens: 64}

	// An evidence budget far above the default shows that local Ollama sizes
	// its context window from the configuration.
	const evidenceBudget = 100000

	tests := []struct {
		name       string
		provider   string
		settings   config.ProviderConfig
		basePath   string
		wantPath   string
		wantAuth   string
		wantAPIKey string
		wantNumCtx bool
	}{
		{name: "openai", provider: "openai", settings: config.ProviderConfig{APIKey: "sk-openai"}, wantPath: "/openai/chat/completions", wantAuth: "Bearer sk-openai"},
		{name: "anthropic", provider: "anthropic", settings: config.ProviderConfig{APIKey: "sk-anthropic"}, wantPath: "/anthropic/v1/messages", wantAPIKey: "sk-anthropic"},
		{name: "openrouter", provider: "openrouter", settings: config.ProviderConfig{APIKey: "sk-openrouter"}, wantPath: "/openrouter/chat/completions", wantAuth: "Bearer sk-openrouter"},
		{name: "local ollama", provider: "ollama", wantPath: "/ollama/api/chat", wantNumCtx: true},
		{name: "local ollama behind an OpenAI-compatible proxy", provider: "ollama", basePath: "/v1", wantPath: "/ollama/v1/chat/completions"},
		{name: "ollama cloud", provider: "ollama", settings: config.ProviderConfig{APIKey: "sk-ollama", Cloud: true}, wantPath: "/ollama/chat", wantAuth: "Bearer sk-ollama"},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings := tt.settings
			settings.Enabled = true
			settings.Model = tt.provider + "-test-model"
			settings.BaseURL = llmEndpoint.URL + "/" + tt.provider + tt.basePath
			cfg := &config.Config{DefaultProvider: tt.provider, LLM: reliability}
			cfg.DefaultLimits.MaxContextTokens = evidenceBudget
			switch tt.provider {
			case "openai":
				cfg.Providers.OpenAI = settings
			case "anthropic":
				cfg.Providers.Anthropic = settings
			case "openrouter":
				cfg.Providers.OpenRouter = settings
			case "ollama":
				cfg.Providers.Ollama = settings
			}
			runID := "run-provider-" + strings.ReplaceAll(tt.name, " ", "-")
			store := newWorkerStatusStore(t, runID)
			worker := NewAgentWorker(runID, &scenario.Scenario{ID: "setup", Name: "Setup", Mission: "Look around."}, "scenario.yaml", cfg, store, true, 0)
			worker.SetMCPServerURL("http://127.0.0.1:1/mcp")

			_, _, err := worker.runWithEngine(context.Background())

			if err == nil || !strings.Contains(err.Error(), "refused by the test endpoint") {
				t.Fatalf("runWithEngine() error = %v, want the model's refusal", err)
			}
			requests := received()
			if len(requests) != i+1 {
				t.Fatalf("model requests = %d, want exactly one for this run", len(requests)-i)
			}
			request := requests[i]
			if request.path != tt.wantPath {
				t.Errorf("request path = %q, want %q", request.path, tt.wantPath)
			}
			if request.body["model"] != settings.Model {
				t.Errorf("request model = %v, want %q", request.body["model"], settings.Model)
			}
			if request.authorization != tt.wantAuth || request.apiKey != tt.wantAPIKey {
				t.Errorf("credentials = (Authorization %q, x-api-key %q), want (%q, %q)", request.authorization, request.apiKey, tt.wantAuth, tt.wantAPIKey)
			}
			maxTokens := request.body["max_completion_tokens"]
			if maxTokens == nil {
				maxTokens = request.body["max_tokens"]
			}
			if options, ok := request.body["options"].(map[string]any); ok && maxTokens == nil {
				maxTokens = options["num_predict"]
			}
			if maxTokens != float64(64) {
				t.Errorf("output token limit = %v, want 64", maxTokens)
			}
			options, _ := request.body["options"].(map[string]any)
			numCtx, hasNumCtx := options["num_ctx"].(float64)
			if hasNumCtx != tt.wantNumCtx || (tt.wantNumCtx && numCtx <= evidenceBudget) {
				t.Errorf("options.num_ctx = %v (set %v), want set %v and above the evidence budget %d", options["num_ctx"], hasNumCtx, tt.wantNumCtx, evidenceBudget)
			}

			run, err := store.GetRun(runID)
			if err != nil {
				t.Fatalf("GetRun() error = %v", err)
			}
			if run.LLMProvider != tt.provider || run.LLMModel != settings.Model {
				t.Errorf("recorded LLM = %q/%q, want %q/%q", run.LLMProvider, run.LLMModel, tt.provider, settings.Model)
			}
		})
	}
}

// The recorded max_runtime is the budget the engine runs with: a run whose MCP
// calls never return stops at it and settles as partial.
func TestAgentWorkerStopsAtTheRecordedRuntimeLimit(t *testing.T) {
	stop := make(chan struct{})
	lens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // the server notices a client that hangs up only after this
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}))
	t.Cleanup(lens.Close)
	t.Cleanup(func() { close(stop) })

	scenarioPath := filepath.Join(t.TempDir(), "scenario.yaml")
	if err := os.WriteFile(scenarioPath, []byte(`version: 1
id: setup-runtime
name: Setup runtime
mission: Find unusual Windows services.
limits:
  max_runtime: 1s
deterministic_discovery:
  families:
    - id: services
      quota: 1
      queries:
        - text: 'Windows service'
      match_terms:
        - 'Windows service'
`), 0o600); err != nil {
		t.Fatal(err)
	}
	sc, err := scenario.LoadScenario(scenarioPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := sc.Validate(); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DefaultProvider: "ollama"}
	cfg.Providers.Ollama.Enabled = true
	cfg.Providers.Ollama.BaseURL = "http://127.0.0.1:1"

	const runID = "run-runtime-limit"
	worker := NewAgentWorker(runID, sc, scenarioPath, cfg, newWorkerStatusStore(t, runID), true, 0)
	worker.SetMCPServerURL(lens.URL + "/mcp")

	gotStatus, gotMessage, err := worker.runWithEngine(context.Background())

	if err != nil {
		t.Fatalf("runWithEngine() error = %v", err)
	}
	if gotStatus != "partial" || gotMessage != "Investigation stopped at configured limit: max runtime (1s) reached" {
		t.Fatalf("runWithEngine() = %q, %q; want partial at max runtime (1s)", gotStatus, gotMessage)
	}
}

// effectiveRunLimits is both the budget recorded with the run and the budget
// the engine runs with.
func TestEffectiveRunLimitsMatrix(t *testing.T) {
	defaults := status.AgentRunLimits{MaxRuntimeSeconds: 1800, MaxLLMCalls: 100, MaxLLMTokens: 750000, MaxActions: 500, MaxSteps: 1000, MaxDepth: 4}

	tests := []struct {
		name      string
		scenario  *scenario.Scenario
		requested int
		want      status.AgentRunLimits
	}{
		{name: "no scenario", scenario: nil, want: defaults},
		{name: "no limits", scenario: &scenario.Scenario{}, want: defaults},
		{name: "empty limits", scenario: &scenario.Scenario{Limits: &scenario.ScenarioLimits{}}, want: defaults},
		{
			name: "scenario limits",
			scenario: &scenario.Scenario{Limits: &scenario.ScenarioLimits{
				MaxRuntime: "7m", MaxLLMCalls: 7, MaxLLMTokens: 7000, MaxTotalActions: 77, MaxSteps: 70, MaxDepth: 3, SkipPatternThreshold: 6,
			}},
			want: status.AgentRunLimits{MaxRuntimeSeconds: 420, MaxLLMCalls: 7, MaxLLMTokens: 7000, MaxActions: 77, MaxSteps: 70, MaxDepth: 3},
		},
		{
			name:     "steps follow the discovery cap",
			scenario: &scenario.Scenario{Limits: &scenario.ScenarioLimits{MaxTodos: 2500}},
			want:     status.AgentRunLimits{MaxRuntimeSeconds: 1800, MaxLLMCalls: 100, MaxLLMTokens: 750000, MaxActions: 500, MaxSteps: 2500, MaxDepth: 4},
		},
		{
			name:      "requested actions win over the scenario",
			scenario:  &scenario.Scenario{Limits: &scenario.ScenarioLimits{MaxTotalActions: 77}},
			requested: 3,
			want:      status.AgentRunLimits{MaxRuntimeSeconds: 1800, MaxLLMCalls: 100, MaxLLMTokens: 750000, MaxActions: 3, MaxSteps: 1000, MaxDepth: 4},
		},
		{
			name: "unusable values fall back to the defaults",
			scenario: &scenario.Scenario{Limits: &scenario.ScenarioLimits{
				MaxRuntime: "-5m", MaxLLMCalls: -1, MaxTotalActions: -1, MaxSteps: -1, MaxDepth: -1,
			}},
			requested: -4,
			want:      defaults,
		},
		{
			name:     "unparsable runtime falls back to the default",
			scenario: &scenario.Scenario{Limits: &scenario.ScenarioLimits{MaxRuntime: "soon"}},
			want:     defaults,
		},
		{
			name:     "fractional runtime is recorded in whole seconds",
			scenario: &scenario.Scenario{Limits: &scenario.ScenarioLimits{MaxRuntime: "1500ms"}},
			want:     status.AgentRunLimits{MaxRuntimeSeconds: 1, MaxLLMCalls: 100, MaxLLMTokens: 750000, MaxActions: 500, MaxSteps: 1000, MaxDepth: 4},
		},
		{
			// The run record shows 0 and the engine then applies its own
			// 30-minute default.
			name:     "sub-second runtime is recorded as zero",
			scenario: &scenario.Scenario{Limits: &scenario.ScenarioLimits{MaxRuntime: "500ms"}},
			want:     status.AgentRunLimits{MaxRuntimeSeconds: 0, MaxLLMCalls: 100, MaxLLMTokens: 750000, MaxActions: 500, MaxSteps: 1000, MaxDepth: 4},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := effectiveRunLimits(tt.scenario, tt.requested); got != tt.want {
				t.Fatalf("effectiveRunLimits() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

// The run record has no discovery cap, so the worker takes the scenario's
// limits.max_todos for its engine, as it does the skip-pattern threshold. The
// recorded step budget follows the cap when the scenario sets no max_steps.
func TestAgentWorkerRunsWithTheScenarioDiscoveryCap(t *testing.T) {
	sc, err := scenario.ParseScenario([]byte("id: cap\nname: Cap\nmission: m\nlimits:\n  max_total_actions: 10\n  max_todos: 2500\n"))
	if err != nil {
		t.Fatalf("ParseScenario() error = %v", err)
	}
	worker := NewAgentWorker("run-discovery-cap", sc, "scenario.yaml", &config.Config{}, nil, true, 0)

	if worker.limits.MaxSteps != 2500 {
		t.Fatalf("recorded max_steps = %d, want 2500", worker.limits.MaxSteps)
	}
	got := agentruntime.BuildEngineConfig(worker.config, agentruntime.Provider{}, worker.engineLimits(), agentruntime.EngineOptions{})
	if got.MaxTodos != 2500 || got.MaxSteps != 2500 {
		t.Fatalf("engine MaxTodos = %d, MaxSteps = %d; want 2500, 2500", got.MaxTodos, got.MaxSteps)
	}
}
