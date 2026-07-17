package server

import (
	"context"
	"fmt"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/engine"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/rs/zerolog/log"
)

// AgentWorker executes a scenario in the background
type AgentWorker struct {
	runID        string
	scenario     *scenario.Scenario
	scenarioPath string
	config       *config.Config
	statusStore  *status.StatusStore
	dryRun       bool
	maxActions   int
	debugMode    bool
	mcpServerURL string
	engine       *engine.Engine
	stopCh       chan struct{}
}

// NewAgentWorker creates a new agent worker
func NewAgentWorker(runID string, sc *scenario.Scenario, scenarioPath string, agentConfig *config.Config, statusStore *status.StatusStore, dryRun bool, maxActions int) *AgentWorker {
	return &AgentWorker{
		runID:        runID,
		scenario:     sc,
		scenarioPath: scenarioPath,
		config:       agentConfig,
		statusStore:  statusStore,
		dryRun:       dryRun,
		maxActions:   maxActions,
		stopCh:       make(chan struct{}),
	}
}

// SetMCPServerURL sets the MCP server URL for the worker
func (w *AgentWorker) SetMCPServerURL(url string) {
	w.mcpServerURL = url
}

// SetDebugMode enables or disables debug mode
func (w *AgentWorker) SetDebugMode(enabled bool) {
	w.debugMode = enabled
}

// Run executes the scenario
func (w *AgentWorker) Run(ctx context.Context) {
	log.Debug().
		Str("run_id", w.runID).
		Str("scenario", w.scenarioPath).
		Str("scenario_id", w.scenario.ID).
		Bool("dry_run", w.dryRun).
		Msg("Agent worker starting")

	// Update status to running
	if err := w.statusStore.UpdateRunStatus(w.runID, "running", ""); err != nil {
		log.Error().Err(err).Str("run_id", w.runID).Msg("Failed to update status to running")
		w.statusStore.AddLog(w.runID, nil, "error", fmt.Sprintf("Failed to update status: %v", err))
		return
	}

	// Determine scenario type
	hasMission := w.scenario.Mission != ""
	hasSteps := len(w.scenario.Steps) > 0

	log.Debug().
		Str("run_id", w.runID).
		Bool("has_mission", hasMission).
		Bool("has_steps", hasSteps).
		Int("step_count", len(w.scenario.Steps)).
		Msg("Scenario type detected")

	// Mission-based scenarios are the only executable scenario type today.
	if hasMission {
		if w.mcpServerURL == "" {
			err := fmt.Errorf("MCP server URL is not configured")
			w.statusStore.AddLog(w.runID, nil, "error", err.Error())
			w.statusStore.UpdateRunStatus(w.runID, "failed", err.Error())
			return
		}
		if err := w.runWithEngine(ctx); err != nil {
			log.Error().Err(err).Str("run_id", w.runID).Msg("Engine execution failed")
			w.statusStore.AddLog(w.runID, nil, "error", fmt.Sprintf("Engine failed: %v", err))
			w.statusStore.UpdateRunStatus(w.runID, "failed", err.Error())
			return
		}
	} else if hasSteps {
		err := fmt.Errorf("step-based scenarios are not implemented")
		w.statusStore.AddLog(w.runID, nil, "error", err.Error())
		w.statusStore.UpdateRunStatus(w.runID, "failed", err.Error())
		return
	} else {
		// Neither mission nor steps
		w.statusStore.AddLog(w.runID, nil, "error", "Scenario has neither mission nor steps")
		w.statusStore.UpdateRunStatus(w.runID, "failed", "Invalid scenario: no mission or steps")
		return
	}

	// Mark run as completed
	log.Info().
		Str("run_id", w.runID).
		Str("scenario", w.scenario.Name).
		Msg("Agent run completed")

	if err := w.statusStore.UpdateRunStatus(w.runID, "completed", ""); err != nil {
		log.Error().Err(err).Str("run_id", w.runID).Msg("Failed to mark run as completed")
		w.statusStore.AddLog(w.runID, nil, "error", fmt.Sprintf("Failed to complete run: %v", err))
	}
}

// runWithEngine runs the scenario using the investigation engine
func (w *AgentWorker) runWithEngine(ctx context.Context) error {
	provider, providerConfig, err := w.getLLMProviderConfig()
	if err != nil {
		return err
	}

	// Build engine config
	maxRuntime := 30 * time.Minute
	if w.scenario.Limits != nil && w.scenario.Limits.MaxRuntime != "" {
		if d, err := w.scenario.Limits.ParseMaxRuntime(); err == nil && d > 0 {
			maxRuntime = d
		}
	}

	maxLLMCalls := 100
	if w.scenario.Limits != nil && w.scenario.Limits.MaxLLMCalls > 0 {
		maxLLMCalls = w.scenario.Limits.MaxLLMCalls
	}

	maxActions := w.maxActions
	if maxActions <= 0 && w.scenario.Limits != nil && w.scenario.Limits.MaxTotalActions > 0 {
		maxActions = w.scenario.Limits.MaxTotalActions
	}
	if maxActions <= 0 {
		maxActions = 500
	}

	patternThreshold := 5
	if w.scenario.Limits != nil && w.scenario.Limits.SkipPatternThreshold > 0 {
		patternThreshold = w.scenario.Limits.SkipPatternThreshold
	}

	cfg := engine.EngineConfig{
		MCPServerURL:     w.mcpServerURL,
		LLMProvider:      provider,
		LLMConfig:        providerConfig,
		AgentConfig:      w.config,
		DebugMode:        w.debugMode,
		MaxRuntime:       maxRuntime,
		MaxLLMCalls:      maxLLMCalls,
		MaxActions:       maxActions,
		PatternThreshold: patternThreshold,
		DryRun:           w.dryRun,
	}

	// Create engine
	eng, err := engine.NewEngine(cfg)
	if err != nil {
		return fmt.Errorf("failed to create engine: %w", err)
	}
	w.engine = eng

	// Set up callbacks
	eng.SetOnStateChange(func(state engine.ControlState) {
		w.statusStore.AddLog(w.runID, nil, "info", fmt.Sprintf("Engine state: %s", state))
	})

	eng.SetOnProgress(func(progress engine.TodoProgress) {
		// Update stats
		stats := eng.GetState().GetStats()
		w.statusStore.UpdateStats(w.runID, status.AgentStats{
			EventsAnalyzed: stats.EventsAnalyzed,
			TagsApplied:    stats.TagsApplied,
			CommentsAdded:  stats.CommentsAdded,
			BookmarksSet:   stats.BookmarksSet,
			LLMCalls:       stats.LLMCalls,
			MCPCalls:       stats.MCPCalls,
			TodosProcessed: stats.TodosProcessed,
			TodosSkipped:   stats.TodosSkipped,
		})
	})

	// Add initial step for tracking
	if err := w.statusStore.AddStep(w.runID, 0, "Dynamic Investigation", "mission"); err != nil {
		log.Warn().Err(err).Msg("Failed to add mission step")
	}
	w.statusStore.UpdateStepStatus(w.runID, 0, "running", "")

	// Run the engine
	if err := eng.Run(ctx, w.scenario, w.runID); err != nil {
		w.statusStore.UpdateStepStatus(w.runID, 0, "failed", err.Error())
		return err
	}

	// Update final stats
	if eng.GetState() != nil {
		stats := eng.GetState().GetStats()
		w.statusStore.UpdateStats(w.runID, status.AgentStats{
			EventsAnalyzed: stats.EventsAnalyzed,
			TagsApplied:    stats.TagsApplied,
			CommentsAdded:  stats.CommentsAdded,
			BookmarksSet:   stats.BookmarksSet,
			LLMCalls:       stats.LLMCalls,
			MCPCalls:       stats.MCPCalls,
			TodosProcessed: stats.TodosProcessed,
			TodosSkipped:   stats.TodosSkipped,
		})
	}

	w.statusStore.UpdateStepStatus(w.runID, 0, "completed", "")
	return nil
}

func (w *AgentWorker) getLLMProviderConfig() (llm.Provider, llm.ProviderConfig, error) {
	if w.config == nil {
		return "", llm.ProviderConfig{}, fmt.Errorf("LLM configuration is missing")
	}

	// Prefer OpenAI if configured
	if w.config.Providers.OpenAI.Enabled {
		if w.config.Providers.OpenAI.APIKey == "" {
			return "", llm.ProviderConfig{}, fmt.Errorf("OpenAI is enabled but no API key is configured")
		}
		return llm.ProviderOpenAI, llm.ProviderConfig{
			APIKey:  w.config.Providers.OpenAI.APIKey,
			Model:   w.config.Providers.OpenAI.Model,
			BaseURL: w.config.Providers.OpenAI.BaseURL,
		}, nil
	}

	if w.config.Providers.Anthropic.Enabled {
		if w.config.Providers.Anthropic.APIKey == "" {
			return "", llm.ProviderConfig{}, fmt.Errorf("Anthropic is enabled but no API key is configured")
		}
		return llm.ProviderAnthropic, llm.ProviderConfig{
			APIKey:  w.config.Providers.Anthropic.APIKey,
			Model:   w.config.Providers.Anthropic.Model,
			BaseURL: w.config.Providers.Anthropic.BaseURL,
		}, nil
	}

	if w.config.Providers.OpenRouter.Enabled {
		if w.config.Providers.OpenRouter.APIKey == "" {
			return "", llm.ProviderConfig{}, fmt.Errorf("OpenRouter is enabled but no API key is configured")
		}
		return llm.ProviderOpenRouter, llm.ProviderConfig{
			APIKey:  w.config.Providers.OpenRouter.APIKey,
			Model:   w.config.Providers.OpenRouter.Model,
			BaseURL: w.config.Providers.OpenRouter.BaseURL,
		}, nil
	}

	if w.config.Providers.Ollama.Enabled {
		if w.config.Providers.Ollama.Cloud && w.config.Providers.Ollama.APIKey == "" {
			return "", llm.ProviderConfig{}, fmt.Errorf("Ollama Cloud is enabled but no API key is configured")
		}
		return llm.ProviderOllama, llm.ProviderConfig{
			APIKey:  w.config.Providers.Ollama.APIKey,
			Model:   w.config.Providers.Ollama.Model,
			BaseURL: w.config.Providers.Ollama.BaseURL,
			Cloud:   w.config.Providers.Ollama.Cloud,
		}, nil
	}
	if w.config.Providers.Gemini.Enabled {
		return "", llm.ProviderConfig{}, fmt.Errorf("Gemini provider is not implemented; configure OpenAI, Anthropic, OpenRouter, or Ollama")
	}
	return "", llm.ProviderConfig{}, fmt.Errorf("no supported LLM provider is enabled")
}

// Stop stops the worker
func (w *AgentWorker) Stop() {
	close(w.stopCh)
}
