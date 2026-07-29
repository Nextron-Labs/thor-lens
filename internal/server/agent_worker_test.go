package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/engine"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

func TestAgentWorkerStopBeforeEngineSkipsEngineCreation(t *testing.T) {
	worker := NewAgentWorker("run-stopped", &scenario.Scenario{}, "scenario.yaml", nil, nil, false, 0)
	worker.Stop()

	gotStatus, gotMessage, err := worker.runWithEngine(context.Background())
	if err != nil {
		t.Fatalf("runWithEngine() error = %v", err)
	}
	if gotStatus != "cancelled" || gotMessage != "Stopped by user" {
		t.Fatalf("runWithEngine() = %q, %q; want cancelled", gotStatus, gotMessage)
	}
	if worker.getEngine() != nil {
		t.Fatal("runWithEngine() created an engine after stop was requested")
	}
}

func TestAgentWorkerStopIsSafeWhenRepeatedConcurrently(t *testing.T) {
	worker := NewAgentWorker("run-stop-repeat", &scenario.Scenario{}, "scenario.yaml", nil, nil, false, 0)

	const goroutines = 64
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			worker.Stop()
			_ = worker.getEngine()
		}()
	}
	close(start)
	wg.Wait()

	if !worker.isStopRequested() {
		t.Fatal("Stop() did not record the stop request")
	}
}

func TestAgentWorkerSynchronizesStopWithEnginePublication(t *testing.T) {
	worker := NewAgentWorker("run-publish-stop", &scenario.Scenario{}, "scenario.yaml", nil, nil, false, 0)
	eng, err := engine.NewEngine(engine.EngineConfig{
		MCPServerURL: "http://127.0.0.1:8080/mcp",
		LLMProvider:  llm.ProviderOllama,
		LLMConfig: llm.ProviderConfig{
			BaseURL: "http://127.0.0.1:11434",
			Model:   "test",
		},
	})
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		worker.publishEngine(eng)
	}()
	go func() {
		defer wg.Done()
		<-start
		worker.Stop()
	}()
	close(start)
	wg.Wait()

	if worker.getEngine() != eng {
		t.Fatal("published engine was not retained")
	}
	if eng.GetControlState() != engine.StateStopping {
		t.Fatalf("engine state = %q, want %q", eng.GetControlState(), engine.StateStopping)
	}
}

func TestNewAgentWorkerAppliesLLMDefaultsWithoutMutatingCaller(t *testing.T) {
	cfg := &config.Config{}
	worker := NewAgentWorker("run-defaults", &scenario.Scenario{}, "scenario.yaml", cfg, nil, false, 0)

	if worker.config.LLM.TimeoutSeconds != config.DefaultLLMTimeoutSeconds ||
		worker.config.LLM.RetryAttempts != config.DefaultLLMRetryAttempts ||
		worker.config.LLM.StructuredOutputRetries != config.DefaultStructuredOutputRetries ||
		worker.config.LLM.MaxOutputTokens != config.DefaultLLMMaxOutputTokens {
		t.Fatalf("worker LLM defaults = %#v", worker.config.LLM)
	}
	if cfg.LLM != (config.LLMConfig{}) {
		t.Fatalf("NewAgentWorker mutated caller config: %#v", cfg.LLM)
	}
}

func TestAgentWorkerSelectsSupportedProviderExplicitly(t *testing.T) {
	worker := &AgentWorker{config: &config.Config{}}
	worker.config.LLM = config.LLMConfig{
		TimeoutSeconds:          180,
		RetryAttempts:           3,
		StructuredOutputRetries: 2,
		MaxOutputTokens:         8192,
	}
	worker.config.Providers.Ollama.Enabled = true
	worker.config.DefaultProvider = "ollama"
	worker.config.Providers.Ollama.BaseURL = "http://localhost:11434"
	worker.config.Providers.Ollama.Model = "test"
	worker.config.Providers.OpenAI.Enabled = true
	worker.config.Providers.OpenAI.APIKey = "unused-openai-key"

	provider, providerConfig, err := worker.getLLMProviderConfig()
	if err != nil {
		t.Fatalf("getLLMProviderConfig() error = %v", err)
	}
	if provider != llm.ProviderOllama || providerConfig.Model != "test" {
		t.Fatalf("provider = %q config = %#v", provider, providerConfig)
	}
	assertLLMReliabilityConfig(t, providerConfig, worker.config.LLM)

	worker.config.Providers.Ollama.Cloud = true
	if _, _, err := worker.getLLMProviderConfig(); err == nil {
		t.Fatal("getLLMProviderConfig() accepted Ollama Cloud without an API key")
	}
	worker.config.Providers.Ollama.APIKey = "test-key"
	provider, providerConfig, err = worker.getLLMProviderConfig()
	if err != nil {
		t.Fatalf("getLLMProviderConfig() Ollama Cloud error = %v", err)
	}
	if provider != llm.ProviderOllama || !providerConfig.Cloud || providerConfig.APIKey != "test-key" {
		t.Fatalf("provider = %q config = %#v", provider, providerConfig)
	}
	assertLLMReliabilityConfig(t, providerConfig, worker.config.LLM)

	worker.config.Providers.Ollama.Enabled = false
	worker.config.Providers.Ollama.Cloud = false
	worker.config.Providers.Anthropic.Enabled = true
	worker.config.DefaultProvider = "anthropic"
	if _, _, err := worker.getLLMProviderConfig(); err == nil {
		t.Fatal("getLLMProviderConfig() accepted Anthropic without an API key")
	}

	worker.config.Providers.Anthropic.APIKey = "test-key"
	worker.config.Providers.Anthropic.Model = "claude-test"
	provider, providerConfig, err = worker.getLLMProviderConfig()
	if err != nil {
		t.Fatalf("getLLMProviderConfig() Anthropic error = %v", err)
	}
	if provider != llm.ProviderAnthropic || providerConfig.Model != "claude-test" {
		t.Fatalf("provider = %q config = %#v", provider, providerConfig)
	}
	assertLLMReliabilityConfig(t, providerConfig, worker.config.LLM)

	worker.config.Providers.Anthropic.Enabled = false
	worker.config.Providers.OpenRouter.Enabled = true
	worker.config.DefaultProvider = "openrouter"
	worker.config.Providers.OpenRouter.APIKey = "test-key"
	worker.config.Providers.OpenRouter.Model = "openrouter-test"
	provider, providerConfig, err = worker.getLLMProviderConfig()
	if err != nil {
		t.Fatalf("getLLMProviderConfig() OpenRouter error = %v", err)
	}
	if provider != llm.ProviderOpenRouter || providerConfig.Model != "openrouter-test" {
		t.Fatalf("provider = %q config = %#v", provider, providerConfig)
	}
	assertLLMReliabilityConfig(t, providerConfig, worker.config.LLM)
}

func assertLLMReliabilityConfig(t *testing.T, got llm.ProviderConfig, want config.LLMConfig) {
	t.Helper()
	if got.TimeoutSeconds != want.TimeoutSeconds ||
		got.RetryAttempts != want.RetryAttempts ||
		got.StructuredOutputRetries != want.StructuredOutputRetries ||
		got.MaxTokens != want.MaxOutputTokens {
		t.Fatalf("LLM reliability config = %#v, want %#v", got, want)
	}
}

func TestClassifyEngineTerminalState(t *testing.T) {
	tests := []struct {
		name             string
		controlState     engine.ControlState
		failed           int
		pending          int
		incomplete       bool
		limitReached     bool
		completionReason string
		wantStatus       string
		messageContains  string
	}{
		{name: "complete", controlState: engine.StateComplete, wantStatus: "completed"},
		{name: "failed todos", controlState: engine.StateComplete, failed: 2, incomplete: true, wantStatus: "partial", messageContains: "2 todo(s) failed"},
		{name: "pending todos", controlState: engine.StateComplete, pending: 3, wantStatus: "partial", messageContains: "3 todo(s) remain pending"},
		{name: "other incomplete work", controlState: engine.StateComplete, incomplete: true, wantStatus: "partial", messageContains: "work remains incomplete"},
		{name: "stopped", controlState: engine.StateStopped, failed: 1, pending: 2, incomplete: true, wantStatus: "cancelled", messageContains: "Stopped by user"},
		{name: "configured limit", controlState: engine.StateComplete, pending: 3, incomplete: true, limitReached: true, completionReason: "scenario max steps (40)", wantStatus: "partial", messageContains: "scenario max steps (40)"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotStatus, gotMessage := classifyEngineTerminalState(tt.controlState, tt.failed, tt.pending, tt.incomplete, tt.limitReached, tt.completionReason)
			if gotStatus != tt.wantStatus {
				t.Fatalf("status = %q, want %q", gotStatus, tt.wantStatus)
			}
			if tt.messageContains == "" && gotMessage != "" {
				t.Fatalf("message = %q, want empty", gotMessage)
			}
			if tt.messageContains != "" && !strings.Contains(gotMessage, tt.messageContains) {
				t.Fatalf("message = %q, want it to contain %q", gotMessage, tt.messageContains)
			}
		})
	}
}

func TestScenarioTraversalLimitsAreForwarded(t *testing.T) {
	steps, depth := scenarioTraversalLimits(&scenario.Scenario{Limits: &scenario.ScenarioLimits{MaxSteps: 40, MaxDepth: 3}})
	if steps != 40 || depth != 3 {
		t.Fatalf("scenario traversal limits = (%d, %d), want (40, 3)", steps, depth)
	}
}

func TestResolveScenarioPathRejectsTraversalAndSymlinks(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "inside.yaml")
	if err := os.WriteFile(inside, []byte("id: test"), 0600); err != nil {
		t.Fatalf("write inside scenario: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "outside.yaml")
	if err := os.WriteFile(outside, []byte("id: test"), 0600); err != nil {
		t.Fatalf("write outside scenario: %v", err)
	}
	service := &AgentService{scenarioDir: root}

	resolved, err := service.resolveScenarioPath(inside)
	wantResolved, evalErr := filepath.EvalSymlinks(inside)
	if evalErr != nil {
		t.Fatalf("resolve expected path: %v", evalErr)
	}
	if err != nil || resolved != wantResolved {
		t.Fatalf("resolve inside = %q, %v", resolved, err)
	}
	if _, err := service.resolveScenarioPath(outside); err == nil {
		t.Fatal("resolveScenarioPath() accepted a path outside the scenario directory")
	}
	symlink := filepath.Join(root, "link.yaml")
	if err := os.Symlink(outside, symlink); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	if _, err := service.resolveScenarioPath(symlink); err == nil {
		t.Fatal("resolveScenarioPath() accepted a symlink escaping the scenario directory")
	}
}
