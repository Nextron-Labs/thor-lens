// Package runtime sets up an agent run: the model provider it talks to, the
// budget it runs with, and the engine configuration built from both. The
// standalone CLI and the server's agent worker share it, so a scenario gets the
// same provider and budget from either.
package runtime

import (
	"fmt"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/engine"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// Provider is the model provider a run talks to and its client configuration.
type Provider struct {
	ID     llm.Provider
	Config llm.ProviderConfig
}

// Name is the provider's display name, e.g. "OpenAI".
func (p Provider) Name() string {
	switch p.ID {
	case llm.ProviderOpenAI:
		return "OpenAI"
	case llm.ProviderAnthropic:
		return "Anthropic"
	case llm.ProviderOpenRouter:
		return "OpenRouter"
	case llm.ProviderOllama:
		return "Ollama"
	case llm.ProviderOpenAICompatible:
		return "OpenAI-compatible server"
	default:
		return string(p.ID)
	}
}

// ResolveProvider selects the default provider of cfg. It must be enabled and,
// unless it is a local Ollama or an OpenAI-compatible server, have an API key;
// an OpenAI-compatible server must have a base URL and a model, which have no
// default. Its client configuration carries the provider-independent
// reliability settings of cfg.LLM and the evidence budget of cfg.DefaultLimits.
func ResolveProvider(cfg *config.Config) (Provider, error) {
	if cfg == nil {
		return Provider{}, fmt.Errorf("LLM configuration is missing")
	}

	var provider Provider
	var settings config.ProviderConfig
	switch cfg.DefaultProvider {
	case "openai":
		provider.ID, settings = llm.ProviderOpenAI, cfg.Providers.OpenAI
	case "anthropic":
		provider.ID, settings = llm.ProviderAnthropic, cfg.Providers.Anthropic
	case "openrouter":
		provider.ID, settings = llm.ProviderOpenRouter, cfg.Providers.OpenRouter
	case "ollama":
		provider.ID, settings = llm.ProviderOllama, cfg.Providers.Ollama
	case config.ProviderOpenAICompatible:
		provider.ID, settings = llm.ProviderOpenAICompatible, cfg.Providers.OpenAICompatible
	case "":
		return Provider{}, fmt.Errorf("no default LLM provider is configured")
	default:
		return Provider{}, fmt.Errorf("default LLM provider %q is not supported", cfg.DefaultProvider)
	}

	name := provider.Name()
	if !settings.Enabled {
		return Provider{}, fmt.Errorf("default LLM provider %s is not enabled", name)
	}
	needsKey := true
	switch provider.ID {
	case llm.ProviderOllama:
		needsKey = settings.Cloud
	case llm.ProviderOpenAICompatible:
		needsKey = false
		if strings.TrimSpace(settings.BaseURL) == "" {
			return Provider{}, fmt.Errorf("default LLM provider %s has no base URL configured", name)
		}
		if strings.TrimSpace(settings.Model) == "" {
			return Provider{}, fmt.Errorf("default LLM provider %s has no model configured", name)
		}
	}
	if settings.APIKey == "" && needsKey {
		if provider.ID == llm.ProviderOllama {
			name = "Ollama Cloud"
		}
		return Provider{}, fmt.Errorf("default LLM provider %s has no API key configured", name)
	}

	provider.Config = llm.ProviderConfig{
		APIKey:                  settings.APIKey,
		Model:                   settings.Model,
		BaseURL:                 settings.BaseURL,
		MaxTokens:               cfg.LLM.MaxOutputTokens,
		Cloud:                   settings.Cloud,
		TimeoutSeconds:          cfg.LLM.TimeoutSeconds,
		RetryAttempts:           cfg.LLM.RetryAttempts,
		StructuredOutputRetries: cfg.LLM.StructuredOutputRetries,
		MaxContextTokens:        cfg.DefaultLimits.MaxContextTokens,
	}
	return provider, nil
}

// Limits is the budget of one run.
type Limits struct {
	MaxRuntime       time.Duration
	MaxLLMCalls      int
	MaxLLMTokens     int64
	MaxActions       int
	MaxTodos         int
	MaxSteps         int
	MaxDepth         int
	PatternThreshold int
}

// ResolveLimits is the budget of a run of sc. requestedMaxActions (the CLI's
// --max-actions or the API's max_actions) wins over the scenario's
// max_total_actions; every other limit comes from the scenario. A limit that
// is unset, not positive, or (max_runtime) unparsable takes the engine's
// default, except max_steps, which then takes the run's todo budget, as
// NewEngine does.
func ResolveLimits(sc *scenario.Scenario, requestedMaxActions int) Limits {
	limits := Limits{
		MaxRuntime:       engine.DefaultMaxRuntime,
		MaxLLMCalls:      engine.DefaultMaxLLMCalls,
		MaxLLMTokens:     engine.DefaultMaxLLMTokens,
		MaxActions:       engine.DefaultMaxActions,
		MaxTodos:         engine.DefaultMaxTodos,
		MaxDepth:         engine.DefaultMaxDepth,
		PatternThreshold: engine.DefaultPatternThreshold,
	}
	if sc != nil && sc.Limits != nil {
		if maxRuntime, err := sc.Limits.ParseMaxRuntime(); err == nil && maxRuntime > 0 {
			limits.MaxRuntime = maxRuntime
		}
		if sc.Limits.MaxLLMCalls > 0 {
			limits.MaxLLMCalls = sc.Limits.MaxLLMCalls
		}
		if sc.Limits.MaxLLMTokens > 0 {
			limits.MaxLLMTokens = sc.Limits.MaxLLMTokens
		}
		if sc.Limits.MaxTotalActions > 0 {
			limits.MaxActions = sc.Limits.MaxTotalActions
		}
		if sc.Limits.MaxTodos > 0 {
			limits.MaxTodos = sc.Limits.MaxTodos
		}
		if sc.Limits.MaxSteps > 0 {
			limits.MaxSteps = sc.Limits.MaxSteps
		}
		if sc.Limits.MaxDepth > 0 {
			limits.MaxDepth = sc.Limits.MaxDepth
		}
		if sc.Limits.SkipPatternThreshold > 0 {
			limits.PatternThreshold = sc.Limits.SkipPatternThreshold
		}
	}
	if limits.MaxSteps <= 0 {
		limits.MaxSteps = limits.MaxTodos
	}
	if requestedMaxActions > 0 {
		limits.MaxActions = requestedMaxActions
	}
	return limits
}

// EngineOptions are the settings of a run that come from neither the agent
// configuration nor the scenario.
type EngineOptions struct {
	MCPServerURL string
	// MCPAuthToken is the access token of a THOR Lens service that asks for
	// one; the MCP client sends it as a bearer token.
	MCPAuthToken string
	// RunToken is the token of the run's registration, which the MCP client
	// sends with every call so that the run's annotations are attributed.
	RunToken string
	DryRun   bool
	// Debug turns on the engine's debug output and log file (the CLI's
	// --debug).
	Debug bool
	// AssessmentRecorder stores the run's structured assessments. Only the
	// server's worker has one: the assessment store is deliberately not
	// reachable over MCP, so a CLI run has none and stores no assessments.
	AssessmentRecorder engine.AssessmentRecorder
}

// BuildEngineConfig is the engine configuration of a run with the agent
// configuration cfg, the selected provider and the budget limits.
func BuildEngineConfig(cfg *config.Config, provider Provider, limits Limits, opts EngineOptions) engine.EngineConfig {
	return engine.EngineConfig{
		MCPServerURL:       opts.MCPServerURL,
		MCPAuthToken:       opts.MCPAuthToken,
		RunToken:           opts.RunToken,
		LLMProvider:        provider.ID,
		LLMConfig:          provider.Config,
		AgentConfig:        cfg,
		DebugMode:          opts.Debug,
		MaxRuntime:         limits.MaxRuntime,
		MaxLLMCalls:        limits.MaxLLMCalls,
		MaxLLMTokens:       limits.MaxLLMTokens,
		MaxActions:         limits.MaxActions,
		MaxTodos:           limits.MaxTodos,
		MaxSteps:           limits.MaxSteps,
		MaxDepth:           limits.MaxDepth,
		PatternThreshold:   limits.PatternThreshold,
		DryRun:             opts.DryRun,
		AssessmentRecorder: opts.AssessmentRecorder,
	}
}
