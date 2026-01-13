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
	runID         string
	scenario      *scenario.Scenario
	scenarioPath  string
	scenarioPaths []string // for all-scenarios mode
	config        *config.Config
	statusStore   *status.StatusStore
	dryRun        bool
	maxActions    int
	debugMode     bool
	mcpServerURL  string
	engine        *engine.Engine
	stopCh        chan struct{}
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

// NewAgentWorkerForAllScenarios creates a worker that processes multiple scenarios
func NewAgentWorkerForAllScenarios(runID string, scenarioPaths []string, agentConfig *config.Config, statusStore *status.StatusStore, dryRun bool, maxActions int) *AgentWorker {
	// Load first scenario for metadata, but store all paths for sequential execution
	sc, _ := scenario.LoadScenario(scenarioPaths[0])
	return &AgentWorker{
		runID:         runID,
		scenario:      sc,
		scenarioPath:  scenarioPaths[0],
		scenarioPaths: scenarioPaths,
		config:        agentConfig,
		statusStore:   statusStore,
		dryRun:        dryRun,
		maxActions:    maxActions,
		stopCh:        make(chan struct{}),
	}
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

	// For mission-based scenarios, try to use the engine
	if hasMission && w.mcpServerURL != "" && w.hasLLMConfig() {
		if err := w.runWithEngine(ctx); err != nil {
			log.Error().Err(err).Str("run_id", w.runID).Msg("Engine execution failed")
			w.statusStore.AddLog(w.runID, nil, "error", fmt.Sprintf("Engine failed: %v", err))
			w.statusStore.UpdateRunStatus(w.runID, "failed", err.Error())
			return
		}
	} else if hasMission {
		// Mission-based but no engine configured
		w.statusStore.AddLog(w.runID, nil, "info", fmt.Sprintf("Mission-based scenario: %s", w.scenario.Name))
		w.statusStore.AddLog(w.runID, nil, "warn", "LLM not configured - cannot execute mission-based scenario")
		
		// Add a placeholder step
		if err := w.statusStore.AddStep(w.runID, 0, "Dynamic Investigation", "mission"); err != nil {
			log.Warn().Err(err).Msg("Failed to add mission step")
		}
		w.statusStore.UpdateStepStatus(w.runID, 0, "completed", "LLM not configured")
		
	} else if hasSteps {
		// Step-based scenario (legacy mode)
		w.runStepBased(ctx)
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
		LLMProvider:      llm.ProviderOpenAI,
		LLMConfig:        w.getLLMConfig(),
		AgentConfig:      w.config,
		DebugMode:        w.debugMode,
		MaxRuntime:       maxRuntime,
		MaxLLMCalls:      maxLLMCalls,
		MaxActions:       maxActions,
		PatternThreshold: patternThreshold,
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

// runStepBased runs step-based scenarios (legacy mode)
func (w *AgentWorker) runStepBased(ctx context.Context) {
	w.statusStore.AddLog(w.runID, nil, "info", fmt.Sprintf("Step-based scenario with %d steps", len(w.scenario.Steps)))
	
	for i, step := range w.scenario.Steps {
		select {
		case <-w.stopCh:
			log.Info().Str("run_id", w.runID).Msg("Worker stopped by user")
			w.statusStore.UpdateRunStatus(w.runID, "cancelled", "Stopped by user")
			return
		case <-ctx.Done():
			log.Info().Str("run_id", w.runID).Msg("Worker context cancelled")
			w.statusStore.UpdateRunStatus(w.runID, "cancelled", "Context cancelled")
			return
		default:
		}

		log.Debug().
			Str("run_id", w.runID).
			Int("step", i).
			Str("name", step.Name).
			Str("type", step.Type).
			Msg("Executing step")

		if err := w.statusStore.AddStep(w.runID, i, step.Name, step.Type); err != nil {
			w.statusStore.AddLog(w.runID, &i, "error", fmt.Sprintf("Failed to add step: %v", err))
			continue
		}

		w.statusStore.UpdateStepStatus(w.runID, i, "running", "")
		w.statusStore.AddLog(w.runID, &i, "info", fmt.Sprintf("Step '%s' (%s) - requires engine implementation", step.Name, step.Type))
		w.statusStore.UpdateStepStatus(w.runID, i, "completed", "")
	}
}

// hasLLMConfig checks if LLM is configured
func (w *AgentWorker) hasLLMConfig() bool {
	if w.config == nil {
		return false
	}
	if w.config.Providers.OpenAI.Enabled && w.config.Providers.OpenAI.APIKey != "" {
		return true
	}
	if w.config.Providers.Anthropic.Enabled && w.config.Providers.Anthropic.APIKey != "" {
		return true
	}
	if w.config.Providers.Ollama.Enabled {
		return true
	}
	return false
}

// getLLMConfig gets the LLM configuration
func (w *AgentWorker) getLLMConfig() llm.ProviderConfig {
	if w.config == nil {
		return llm.ProviderConfig{}
	}
	
	// Prefer OpenAI if configured
	if w.config.Providers.OpenAI.Enabled && w.config.Providers.OpenAI.APIKey != "" {
		return llm.ProviderConfig{
			APIKey:  w.config.Providers.OpenAI.APIKey,
			Model:   w.config.Providers.OpenAI.Model,
			BaseURL: w.config.Providers.OpenAI.BaseURL,
		}
	}
	
	// Fall back to other providers...
	return llm.ProviderConfig{}
}

// Stop stops the worker
func (w *AgentWorker) Stop() {
	close(w.stopCh)
}
