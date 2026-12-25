package runtime

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/engine"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// resolve is ResolveProvider in the shape of the worker's former
// getLLMProviderConfig, which the next test was written against.
func resolve(cfg *config.Config) (llm.Provider, llm.ProviderConfig, error) {
	provider, err := ResolveProvider(cfg)
	return provider.ID, provider.Config, err
}

func TestResolveProviderSelectsSupportedProviderExplicitly(t *testing.T) {
	cfg := &config.Config{}
	cfg.LLM = config.LLMConfig{
		TimeoutSeconds:          180,
		RetryAttempts:           3,
		StructuredOutputRetries: 2,
		MaxOutputTokens:         8192,
	}
	cfg.Providers.Ollama.Enabled = true
	cfg.DefaultProvider = "ollama"
	cfg.Providers.Ollama.BaseURL = "http://localhost:11434"
	cfg.Providers.Ollama.Model = "test"
	cfg.Providers.OpenAI.Enabled = true
	cfg.Providers.OpenAI.APIKey = "unused-openai-key"

	provider, providerConfig, err := resolve(cfg)
	if err != nil {
		t.Fatalf("ResolveProvider() error = %v", err)
	}
	if provider != llm.ProviderOllama || providerConfig.Model != "test" {
		t.Fatalf("provider = %q config = %#v", provider, providerConfig)
	}
	assertLLMReliabilityConfig(t, providerConfig, cfg.LLM)

	cfg.Providers.Ollama.Cloud = true
	if _, _, err := resolve(cfg); err == nil {
		t.Fatal("ResolveProvider() accepted Ollama Cloud without an API key")
	}
	cfg.Providers.Ollama.APIKey = "test-key"
	provider, providerConfig, err = resolve(cfg)
	if err != nil {
		t.Fatalf("ResolveProvider() Ollama Cloud error = %v", err)
	}
	if provider != llm.ProviderOllama || !providerConfig.Cloud || providerConfig.APIKey != "test-key" {
		t.Fatalf("provider = %q config = %#v", provider, providerConfig)
	}
	assertLLMReliabilityConfig(t, providerConfig, cfg.LLM)

	cfg.Providers.Ollama.Enabled = false
	cfg.Providers.Ollama.Cloud = false
	cfg.Providers.Anthropic.Enabled = true
	cfg.DefaultProvider = "anthropic"
	if _, _, err := resolve(cfg); err == nil {
		t.Fatal("ResolveProvider() accepted Anthropic without an API key")
	}

	cfg.Providers.Anthropic.APIKey = "test-key"
	cfg.Providers.Anthropic.Model = "claude-test"
	provider, providerConfig, err = resolve(cfg)
	if err != nil {
		t.Fatalf("ResolveProvider() Anthropic error = %v", err)
	}
	if provider != llm.ProviderAnthropic || providerConfig.Model != "claude-test" {
		t.Fatalf("provider = %q config = %#v", provider, providerConfig)
	}
	assertLLMReliabilityConfig(t, providerConfig, cfg.LLM)

	cfg.Providers.Anthropic.Enabled = false
	cfg.Providers.OpenRouter.Enabled = true
	cfg.DefaultProvider = "openrouter"
	cfg.Providers.OpenRouter.APIKey = "test-key"
	cfg.Providers.OpenRouter.Model = "openrouter-test"
	provider, providerConfig, err = resolve(cfg)
	if err != nil {
		t.Fatalf("ResolveProvider() OpenRouter error = %v", err)
	}
	if provider != llm.ProviderOpenRouter || providerConfig.Model != "openrouter-test" {
		t.Fatalf("provider = %q config = %#v", provider, providerConfig)
	}
	assertLLMReliabilityConfig(t, providerConfig, cfg.LLM)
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

func TestResolveProviderMatrix(t *testing.T) {
	reliability := config.LLMConfig{TimeoutSeconds: 5, RetryAttempts: 2, StructuredOutputRetries: 3, MaxOutputTokens: 64}
	withProvider := func(name string, settings config.ProviderConfig) *config.Config {
		cfg := &config.Config{DefaultProvider: name, LLM: reliability}
		cfg.DefaultLimits.MaxContextTokens = 12000
		switch name {
		case "openai":
			cfg.Providers.OpenAI = settings
		case "anthropic":
			cfg.Providers.Anthropic = settings
		case "openrouter":
			cfg.Providers.OpenRouter = settings
		case "ollama":
			cfg.Providers.Ollama = settings
		case config.ProviderOpenAICompatible:
			cfg.Providers.OpenAICompatible = settings
		}
		// Another enabled provider must not be picked instead.
		cfg.Providers.Gemini = config.ProviderConfig{Enabled: true, APIKey: "unused"}
		return cfg
	}
	settings := func(apiKey string, cloud bool) config.ProviderConfig {
		return config.ProviderConfig{Enabled: true, APIKey: apiKey, Model: "test-model", BaseURL: "http://127.0.0.1:1/v1", Cloud: cloud}
	}
	want := func(id llm.Provider, apiKey string, cloud bool) Provider {
		return Provider{ID: id, Config: llm.ProviderConfig{
			APIKey: apiKey, Model: "test-model", BaseURL: "http://127.0.0.1:1/v1", Cloud: cloud,
			MaxTokens: 64, TimeoutSeconds: 5, RetryAttempts: 2, StructuredOutputRetries: 3,
			MaxContextTokens: 12000,
		}}
	}

	tests := []struct {
		name     string
		config   *config.Config
		want     Provider
		wantName string
		wantErr  string
	}{
		{name: "openai", config: withProvider("openai", settings("sk-test", false)), want: want(llm.ProviderOpenAI, "sk-test", false), wantName: "OpenAI"},
		{name: "anthropic", config: withProvider("anthropic", settings("sk-test", false)), want: want(llm.ProviderAnthropic, "sk-test", false), wantName: "Anthropic"},
		{name: "openrouter", config: withProvider("openrouter", settings("sk-test", false)), want: want(llm.ProviderOpenRouter, "sk-test", false), wantName: "OpenRouter"},
		{name: "local ollama without key", config: withProvider("ollama", settings("", false)), want: want(llm.ProviderOllama, "", false), wantName: "Ollama"},
		{name: "openai-compatible without key", config: withProvider("openai_compatible", settings("", false)), want: want(llm.ProviderOpenAICompatible, "", false), wantName: "OpenAI-compatible server"},
		{name: "ollama cloud", config: withProvider("ollama", settings("sk-test", true)), want: want(llm.ProviderOllama, "sk-test", true), wantName: "Ollama"},
		// The flag means something to Ollama only; it is passed through as is.
		{name: "cloud flag on another provider", config: withProvider("openai", settings("sk-test", true)), want: want(llm.ProviderOpenAI, "sk-test", true), wantName: "OpenAI"},
		{name: "no configuration", config: nil, wantErr: "LLM configuration is missing"},
		{name: "no default provider", config: &config.Config{}, wantErr: "no default LLM provider is configured"},
		{name: "unsupported provider", config: withProvider("gemini", settings("sk-test", false)), wantErr: `default LLM provider "gemini" is not supported`},
		{name: "openai disabled", config: withProvider("openai", config.ProviderConfig{APIKey: "sk-test"}), wantErr: "default LLM provider OpenAI is not enabled"},
		{name: "anthropic disabled", config: withProvider("anthropic", config.ProviderConfig{APIKey: "sk-test"}), wantErr: "default LLM provider Anthropic is not enabled"},
		{name: "openrouter disabled", config: withProvider("openrouter", config.ProviderConfig{APIKey: "sk-test"}), wantErr: "default LLM provider OpenRouter is not enabled"},
		{name: "ollama disabled", config: withProvider("ollama", config.ProviderConfig{}), wantErr: "default LLM provider Ollama is not enabled"},
		{name: "openai without key", config: withProvider("openai", settings("", false)), wantErr: "default LLM provider OpenAI has no API key configured"},
		{name: "anthropic without key", config: withProvider("anthropic", settings("", false)), wantErr: "default LLM provider Anthropic has no API key configured"},
		{name: "openrouter without key", config: withProvider("openrouter", settings("", false)), wantErr: "default LLM provider OpenRouter has no API key configured"},
		{name: "openai-compatible without base URL", config: withProvider("openai_compatible", config.ProviderConfig{Enabled: true, Model: "m"}), wantErr: "default LLM provider OpenAI-compatible server has no base URL configured"},
		{name: "openai-compatible without model", config: withProvider("openai_compatible", config.ProviderConfig{Enabled: true, BaseURL: "http://localhost:8000"}), wantErr: "default LLM provider OpenAI-compatible server has no model configured"},
		{name: "ollama cloud without key", config: withProvider("ollama", settings("", true)), wantErr: "default LLM provider Ollama Cloud has no API key configured"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolveProvider(tt.config)

			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("ResolveProvider() error = %v, want %q", err, tt.wantErr)
				}
				if got != (Provider{}) {
					t.Fatalf("ResolveProvider() = %#v with an error, want the zero Provider", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveProvider() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("ResolveProvider() = %#v, want %#v", got, tt.want)
			}
			if got.Name() != tt.wantName {
				t.Fatalf("Name() = %q, want %q", got.Name(), tt.wantName)
			}
		})
	}
}

func TestProviderNameOfAnUnknownProviderIsItsID(t *testing.T) {
	if got := (Provider{ID: llm.ProviderGemini}).Name(); got != "gemini" {
		t.Fatalf("Name() = %q, want %q", got, "gemini")
	}
}

func TestResolveLimits(t *testing.T) {
	defaults := Limits{MaxRuntime: 30 * time.Minute, MaxLLMCalls: 100, MaxLLMTokens: 750000, MaxActions: 500, MaxTodos: 1000, MaxSteps: 1000, MaxDepth: 4, PatternThreshold: 5}
	withLimits := func(limits scenario.ScenarioLimits) *scenario.Scenario {
		return &scenario.Scenario{Limits: &limits}
	}

	tests := []struct {
		name      string
		scenario  *scenario.Scenario
		requested int
		want      Limits
	}{
		{name: "no scenario", want: defaults},
		{name: "no limits", scenario: &scenario.Scenario{}, want: defaults},
		{name: "empty limits", scenario: withLimits(scenario.ScenarioLimits{}), want: defaults},
		{
			name: "scenario limits",
			scenario: withLimits(scenario.ScenarioLimits{
				MaxRuntime: "7m", MaxLLMCalls: 7, MaxLLMTokens: 7000, MaxTotalActions: 77, MaxTodos: 50, MaxSteps: 70, MaxDepth: 3, SkipPatternThreshold: 6,
			}),
			want: Limits{MaxRuntime: 7 * time.Minute, MaxLLMCalls: 7, MaxLLMTokens: 7000, MaxActions: 77, MaxTodos: 50, MaxSteps: 70, MaxDepth: 3, PatternThreshold: 6},
		},
		{
			name:     "steps follow the todo budget",
			scenario: withLimits(scenario.ScenarioLimits{MaxTodos: 50}),
			want:     Limits{MaxRuntime: 30 * time.Minute, MaxLLMCalls: 100, MaxLLMTokens: 750000, MaxActions: 500, MaxTodos: 50, MaxSteps: 50, MaxDepth: 4, PatternThreshold: 5},
		},
		{
			name:      "requested actions win over the scenario",
			scenario:  withLimits(scenario.ScenarioLimits{MaxTotalActions: 77}),
			requested: 3,
			want:      Limits{MaxRuntime: 30 * time.Minute, MaxLLMCalls: 100, MaxLLMTokens: 750000, MaxActions: 3, MaxTodos: 1000, MaxSteps: 1000, MaxDepth: 4, PatternThreshold: 5},
		},
		{
			name:      "requested actions without scenario",
			requested: 3,
			want:      Limits{MaxRuntime: 30 * time.Minute, MaxLLMCalls: 100, MaxLLMTokens: 750000, MaxActions: 3, MaxTodos: 1000, MaxSteps: 1000, MaxDepth: 4, PatternThreshold: 5},
		},
		{
			name: "unusable values fall back to the defaults",
			scenario: withLimits(scenario.ScenarioLimits{
				MaxRuntime: "-5m", MaxLLMCalls: -1, MaxLLMTokens: -1, MaxTotalActions: -1, MaxTodos: -1, MaxSteps: -1, MaxDepth: -1, SkipPatternThreshold: -1,
			}),
			requested: -4,
			want:      defaults,
		},
		{name: "unparsable runtime", scenario: withLimits(scenario.ScenarioLimits{MaxRuntime: "soon"}), want: defaults},
		{
			name:     "fractional runtime is kept exactly",
			scenario: withLimits(scenario.ScenarioLimits{MaxRuntime: "1500ms"}),
			want:     Limits{MaxRuntime: 1500 * time.Millisecond, MaxLLMCalls: 100, MaxLLMTokens: 750000, MaxActions: 500, MaxTodos: 1000, MaxSteps: 1000, MaxDepth: 4, PatternThreshold: 5},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ResolveLimits(tt.scenario, tt.requested); got != tt.want {
				t.Fatalf("ResolveLimits() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

// ResolveLimits starts from the engine's own defaults, so a budget resolved
// here and one NewEngine fills in agree.
func TestResolveLimitsUsesTheEngineDefaults(t *testing.T) {
	got := ResolveLimits(nil, 0)
	want := Limits{
		MaxRuntime:       engine.DefaultMaxRuntime,
		MaxLLMCalls:      engine.DefaultMaxLLMCalls,
		MaxLLMTokens:     engine.DefaultMaxLLMTokens,
		MaxActions:       engine.DefaultMaxActions,
		MaxTodos:         engine.DefaultMaxTodos,
		MaxSteps:         engine.DefaultMaxSteps,
		MaxDepth:         engine.DefaultMaxDepth,
		PatternThreshold: engine.DefaultPatternThreshold,
	}
	if got != want {
		t.Fatalf("ResolveLimits(nil, 0) = %#v, want the engine defaults %#v", got, want)
	}
}

// A scenario's limits.max_todos is the engine's discovery cap, and a scenario
// without max_steps gets as many steps as it may queue todos, as NewEngine
// does for a configuration without a step budget.
func TestScenarioMaxTodosReachesTheEngine(t *testing.T) {
	tests := []struct {
		name      string
		limits    string
		wantTodos int
		wantSteps int
	}{
		{name: "no limits", wantTodos: 1000, wantSteps: 1000},
		{name: "steps only", limits: "  max_steps: 1440\n", wantTodos: 1000, wantSteps: 1440},
		{name: "todos only", limits: "  max_todos: 2500\n", wantTodos: 2500, wantSteps: 2500},
		{name: "todos and steps", limits: "  max_todos: 2500\n  max_steps: 3240\n", wantTodos: 2500, wantSteps: 3240},
		{name: "unusable todos", limits: "  max_todos: -1\n", wantTodos: 1000, wantSteps: 1000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			yaml := "id: s\nname: S\nmission: m\n"
			if tt.limits != "" {
				yaml += "limits:\n  max_total_actions: 10\n" + tt.limits
			}
			sc, err := scenario.ParseScenario([]byte(yaml))
			if err != nil {
				t.Fatalf("ParseScenario() error = %v", err)
			}

			got := BuildEngineConfig(&config.Config{}, Provider{}, ResolveLimits(sc, 0), EngineOptions{})

			if got.MaxTodos != tt.wantTodos || got.MaxSteps != tt.wantSteps {
				t.Fatalf("engine MaxTodos = %d, MaxSteps = %d; want %d, %d", got.MaxTodos, got.MaxSteps, tt.wantTodos, tt.wantSteps)
			}
		})
	}
}

func TestBuildEngineConfig(t *testing.T) {
	cfg := &config.Config{DefaultProvider: "ollama"}
	provider := Provider{ID: llm.ProviderOllama, Config: llm.ProviderConfig{Model: "test-model", MaxTokens: 64}}
	limits := Limits{MaxRuntime: 7 * time.Minute, MaxLLMCalls: 7, MaxActions: 77, MaxTodos: 50, MaxSteps: 70, MaxDepth: 3, PatternThreshold: 6}
	recorded := false
	recorder := func(context.Context, engine.EventAssessment) (engine.AssessmentWriteOutcome, error) {
		recorded = true
		return engine.AssessmentWriteOutcome{}, nil
	}

	got := BuildEngineConfig(cfg, provider, limits, EngineOptions{
		MCPServerURL:       "http://127.0.0.1:8080/mcp",
		DryRun:             true,
		Debug:              true,
		AssessmentRecorder: recorder,
	})

	if got.AssessmentRecorder == nil {
		t.Fatal("AssessmentRecorder was dropped")
	}
	if _, err := got.AssessmentRecorder(context.Background(), engine.EventAssessment{}); err != nil || !recorded {
		t.Fatal("AssessmentRecorder is not the recorder that was passed in")
	}
	got.AssessmentRecorder = nil
	want := engine.EngineConfig{
		MCPServerURL:     "http://127.0.0.1:8080/mcp",
		LLMProvider:      llm.ProviderOllama,
		LLMConfig:        provider.Config,
		AgentConfig:      cfg,
		DebugMode:        true,
		MaxRuntime:       7 * time.Minute,
		MaxLLMCalls:      7,
		MaxActions:       77,
		MaxTodos:         50,
		MaxSteps:         70,
		MaxDepth:         3,
		PatternThreshold: 6,
		DryRun:           true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("BuildEngineConfig() = %#v, want %#v", got, want)
	}
}
