package server

import (
	"context"
	"fmt"
	"strings"
	"sync"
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
	runID            string
	scenario         *scenario.Scenario
	scenarioPath     string
	config           *config.Config
	statusStore      *status.StatusStore
	dryRun           bool
	maxActions       int
	debugMode        bool
	mcpServerURL     string
	lifecycleMu      sync.RWMutex
	engine           *engine.Engine
	stopRequested    bool
	engineStopIssued bool
}

// NewAgentWorker creates a new agent worker
func NewAgentWorker(runID string, sc *scenario.Scenario, scenarioPath string, agentConfig *config.Config, statusStore *status.StatusStore, dryRun bool, maxActions int) *AgentWorker {
	if agentConfig != nil {
		normalizedConfig := *agentConfig
		config.ApplyDefaults(&normalizedConfig)
		agentConfig = &normalizedConfig
	}
	return &AgentWorker{
		runID:        runID,
		scenario:     sc,
		scenarioPath: scenarioPath,
		config:       agentConfig,
		statusStore:  statusStore,
		dryRun:       dryRun,
		maxActions:   maxActions,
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
	if w.isStopRequested() {
		if err := w.statusStore.UpdateRunStatus(w.runID, "cancelled", "Stopped by user"); err != nil {
			log.Error().Err(err).Str("run_id", w.runID).Msg("Failed to mark pre-stopped run as cancelled")
		}
		return
	}

	// Update status to running
	if err := w.statusStore.UpdateRunStatus(w.runID, "running", ""); err != nil {
		log.Error().Err(err).Str("run_id", w.runID).Msg("Failed to update status to running")
		w.statusStore.AddLog(w.runID, nil, "error", fmt.Sprintf("Failed to update status: %v", err))
		return
	}

	// Determine scenario type
	hasMission := w.scenario.Mission != ""
	hasSteps := len(w.scenario.Steps) > 0
	terminalStatus := "completed"
	terminalMessage := ""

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
		var err error
		terminalStatus, terminalMessage, err = w.runWithEngine(ctx)
		if err != nil {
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

	// Persist the terminal state reported by the engine.
	log.Info().
		Str("run_id", w.runID).
		Str("scenario", w.scenario.Name).
		Str("status", terminalStatus).
		Msg("Agent run finished")

	if err := w.statusStore.UpdateRunStatus(w.runID, terminalStatus, terminalMessage); err != nil {
		log.Error().Err(err).Str("run_id", w.runID).Str("status", terminalStatus).Msg("Failed to mark run as finished")
		w.statusStore.AddLog(w.runID, nil, "error", fmt.Sprintf("Failed to complete run: %v", err))
	}
}

// runWithEngine runs the scenario using the investigation engine
func (w *AgentWorker) runWithEngine(ctx context.Context) (string, string, error) {
	if w.isStopRequested() {
		return "cancelled", "Stopped by user", nil
	}

	provider, providerConfig, err := w.getLLMProviderConfig()
	if err != nil {
		if w.isStopRequested() {
			return "cancelled", "Stopped by user", nil
		}
		return "", "", err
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
	maxSteps, maxDepth := scenarioTraversalLimits(w.scenario)

	cfg := engine.EngineConfig{
		MCPServerURL:     w.mcpServerURL,
		LLMProvider:      provider,
		LLMConfig:        providerConfig,
		AgentConfig:      w.config,
		DebugMode:        w.debugMode,
		MaxRuntime:       maxRuntime,
		MaxLLMCalls:      maxLLMCalls,
		MaxActions:       maxActions,
		MaxSteps:         maxSteps,
		MaxDepth:         maxDepth,
		PatternThreshold: patternThreshold,
		DryRun:           w.dryRun,
	}

	// Create engine
	eng, err := engine.NewEngine(cfg)
	if err != nil {
		if w.isStopRequested() {
			return "cancelled", "Stopped by user", nil
		}
		return "", "", fmt.Errorf("failed to create engine: %w", err)
	}
	if !w.publishEngine(eng) {
		return "cancelled", "Stopped by user", nil
	}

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
			TodosFailed:    stats.TodosFailed,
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
		return "", "", err
	}

	// Update final stats
	var finalStats engine.ExecutionStats
	if eng.GetState() != nil {
		finalStats = eng.GetState().GetStats()
		w.statusStore.UpdateStats(w.runID, status.AgentStats{
			EventsAnalyzed: finalStats.EventsAnalyzed,
			TagsApplied:    finalStats.TagsApplied,
			CommentsAdded:  finalStats.CommentsAdded,
			BookmarksSet:   finalStats.BookmarksSet,
			LLMCalls:       finalStats.LLMCalls,
			MCPCalls:       finalStats.MCPCalls,
			TodosProcessed: finalStats.TodosProcessed,
			TodosSkipped:   finalStats.TodosSkipped,
			TodosFailed:    finalStats.TodosFailed,
		})
	}

	progress := eng.GetProgress()
	terminalStatus, terminalMessage := classifyEngineTerminalState(
		eng.GetControlState(),
		finalStats.TodosFailed,
		progress.Pending,
		eng.HasIncompleteWork(),
		eng.LimitReached(),
		eng.CompletionReason(),
	)
	if err := w.statusStore.UpdateStepStatus(w.runID, 0, terminalStatus, terminalMessage); err != nil {
		log.Warn().Err(err).Str("run_id", w.runID).Str("status", terminalStatus).Msg("Failed to update mission step")
	}
	return terminalStatus, terminalMessage, nil
}

func (w *AgentWorker) publishEngine(eng *engine.Engine) bool {
	w.lifecycleMu.Lock()
	w.engine = eng
	stopped := w.stopRequested
	shouldStop := stopped && !w.engineStopIssued
	if shouldStop {
		w.engineStopIssued = true
	}
	w.lifecycleMu.Unlock()

	if shouldStop {
		w.stopEngine(eng)
	}
	return !stopped
}

func (w *AgentWorker) getEngine() *engine.Engine {
	w.lifecycleMu.RLock()
	defer w.lifecycleMu.RUnlock()
	return w.engine
}

func (w *AgentWorker) isStopRequested() bool {
	w.lifecycleMu.RLock()
	defer w.lifecycleMu.RUnlock()
	return w.stopRequested
}

func (w *AgentWorker) stopEngine(eng *engine.Engine) {
	if err := eng.Stop(); err != nil {
		log.Warn().Err(err).Str("run_id", w.runID).Msg("Failed to stop engine")
	}
}

func classifyEngineTerminalState(controlState engine.ControlState, todosFailed, todosPending int, incomplete, limitReached bool, completionReason string) (string, string) {
	if controlState == engine.StateStopped || controlState == engine.StateStopping {
		return "cancelled", "Stopped by user"
	}
	if limitReached {
		if strings.TrimSpace(completionReason) == "" {
			completionReason = "a configured investigation limit was reached"
		}
		return "partial", "Investigation stopped at configured limit: " + completionReason
	}
	if todosFailed == 0 && todosPending == 0 && !incomplete {
		return "completed", ""
	}

	details := make([]string, 0, 2)
	if todosFailed > 0 {
		details = append(details, fmt.Sprintf("%d todo(s) failed", todosFailed))
	}
	if todosPending > 0 {
		details = append(details, fmt.Sprintf("%d todo(s) remain pending", todosPending))
	}
	if len(details) == 0 {
		details = append(details, "investigation work remains incomplete")
	}
	return "partial", "Investigation completed with incomplete work: " + strings.Join(details, "; ")
}

func scenarioTraversalLimits(sc *scenario.Scenario) (maxSteps, maxDepth int) {
	if sc == nil || sc.Limits == nil {
		return 0, 0
	}
	return sc.Limits.MaxSteps, sc.Limits.MaxDepth
}

func (w *AgentWorker) getLLMProviderConfig() (llm.Provider, llm.ProviderConfig, error) {
	if w.config == nil {
		return "", llm.ProviderConfig{}, fmt.Errorf("LLM configuration is missing")
	}

	switch w.config.DefaultProvider {
	case "openai":
		if !w.config.Providers.OpenAI.Enabled {
			return "", llm.ProviderConfig{}, fmt.Errorf("default LLM provider OpenAI is not enabled")
		}
		if w.config.Providers.OpenAI.APIKey == "" {
			return "", llm.ProviderConfig{}, fmt.Errorf("default LLM provider OpenAI has no API key configured")
		}
		return llm.ProviderOpenAI, w.providerConfig(w.config.Providers.OpenAI), nil
	case "anthropic":
		if !w.config.Providers.Anthropic.Enabled {
			return "", llm.ProviderConfig{}, fmt.Errorf("default LLM provider Anthropic is not enabled")
		}
		if w.config.Providers.Anthropic.APIKey == "" {
			return "", llm.ProviderConfig{}, fmt.Errorf("default LLM provider Anthropic has no API key configured")
		}
		return llm.ProviderAnthropic, w.providerConfig(w.config.Providers.Anthropic), nil
	case "openrouter":
		if !w.config.Providers.OpenRouter.Enabled {
			return "", llm.ProviderConfig{}, fmt.Errorf("default LLM provider OpenRouter is not enabled")
		}
		if w.config.Providers.OpenRouter.APIKey == "" {
			return "", llm.ProviderConfig{}, fmt.Errorf("default LLM provider OpenRouter has no API key configured")
		}
		return llm.ProviderOpenRouter, w.providerConfig(w.config.Providers.OpenRouter), nil
	case "ollama":
		if !w.config.Providers.Ollama.Enabled {
			return "", llm.ProviderConfig{}, fmt.Errorf("default LLM provider Ollama is not enabled")
		}
		if w.config.Providers.Ollama.Cloud && w.config.Providers.Ollama.APIKey == "" {
			return "", llm.ProviderConfig{}, fmt.Errorf("default LLM provider Ollama Cloud has no API key configured")
		}
		return llm.ProviderOllama, w.providerConfig(w.config.Providers.Ollama), nil
	case "":
		return "", llm.ProviderConfig{}, fmt.Errorf("no default LLM provider is configured")
	default:
		return "", llm.ProviderConfig{}, fmt.Errorf("default LLM provider %q is not supported", w.config.DefaultProvider)
	}
}

func (w *AgentWorker) providerConfig(provider config.ProviderConfig) llm.ProviderConfig {
	return llm.ProviderConfig{
		APIKey:                  provider.APIKey,
		Model:                   provider.Model,
		BaseURL:                 provider.BaseURL,
		MaxTokens:               w.config.LLM.MaxOutputTokens,
		Cloud:                   provider.Cloud,
		TimeoutSeconds:          w.config.LLM.TimeoutSeconds,
		RetryAttempts:           w.config.LLM.RetryAttempts,
		StructuredOutputRetries: w.config.LLM.StructuredOutputRetries,
	}
}

// Stop stops the worker
func (w *AgentWorker) Stop() {
	w.lifecycleMu.Lock()
	w.stopRequested = true
	eng := w.engine
	shouldStop := eng != nil && !w.engineStopIssued
	if shouldStop {
		w.engineStopIssued = true
	}
	w.lifecycleMu.Unlock()

	if shouldStop {
		w.stopEngine(eng)
	}
}
