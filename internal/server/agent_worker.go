package server

import (
	"context"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/engine"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/storage"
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
	limits           status.AgentRunLimits
	mcpServerURL     string
	assessmentStore  *storage.AnnotationsStore
	lifecycleMu      sync.RWMutex
	engine           *engine.Engine
	runCancel        context.CancelFunc
	stopRequested    bool
	stopMessage      string
	engineStopIssued bool
	done             chan struct{}
	doneOnce         sync.Once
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
		limits:       effectiveRunLimits(sc, maxActions),
		done:         make(chan struct{}),
	}
}

// SetMCPServerURL sets the MCP server URL for the worker
func (w *AgentWorker) SetMCPServerURL(url string) {
	w.mcpServerURL = url
}

// SetAssessmentStore configures the case-local, trusted persistence target for
// structured AI verdicts.
func (w *AgentWorker) SetAssessmentStore(store *storage.AnnotationsStore) {
	w.assessmentStore = store
}

// SetRunCancel binds the asynchronous worker to its owning case runtime.
func (w *AgentWorker) SetRunCancel(cancel context.CancelFunc) {
	w.lifecycleMu.Lock()
	w.runCancel = cancel
	w.lifecycleMu.Unlock()
}

// runGuarded runs the worker body and turns a panic into a failed run. The
// worker goroutine has no net/http recovery above it, so an unrecovered panic
// in the engine or in LLM response handling would end the whole process.
func (w *AgentWorker) runGuarded(ctx context.Context, run func(context.Context)) {
	defer func() {
		if r := recover(); r != nil {
			log.Error().
				Str("run_id", w.runID).
				Str("panic", fmt.Sprint(r)).
				Bytes("stack", debug.Stack()).
				Msg("Agent worker panicked")
			w.settleRun("failed", fmt.Sprintf("internal error: %v", r))
		}
	}()
	run(ctx)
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
		w.settleRun("cancelled", w.cancellationMessage())
		return
	}

	// Update status to running
	if err := w.statusStore.UpdateRunStatus(w.runID, "running", ""); err != nil {
		log.Error().Err(err).Str("run_id", w.runID).Msg("Failed to update status to running")
		w.statusStore.AddLog(w.runID, nil, "error", fmt.Sprintf("Failed to update status: %v", err))
		// Without a terminal state the run would stay pending until the next restart.
		w.settleRun("failed", err.Error())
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
			w.settleRun("failed", err.Error())
			return
		}
		var err error
		terminalStatus, terminalMessage, err = w.runWithEngine(ctx)
		if err != nil {
			terminalStatus, terminalMessage = w.engineRunErrorState(ctx, err)
			if terminalStatus == "failed" {
				log.Error().Err(err).Str("run_id", w.runID).Msg("Engine execution failed")
				w.statusStore.AddLog(w.runID, nil, "error", fmt.Sprintf("Engine failed: %v", err))
			}
			w.settleRun(terminalStatus, terminalMessage)
			return
		}
	} else if hasSteps {
		err := fmt.Errorf("step-based scenarios are not implemented")
		w.statusStore.AddLog(w.runID, nil, "error", err.Error())
		w.settleRun("failed", err.Error())
		return
	} else {
		// Neither mission nor steps
		w.statusStore.AddLog(w.runID, nil, "error", "Scenario has neither mission nor steps")
		w.settleRun("failed", "Invalid scenario: no mission or steps")
		return
	}
	terminalStatus, terminalMessage = w.applyRequestedStop(terminalStatus, terminalMessage)

	// Persist the terminal state reported by the engine.
	log.Info().
		Str("run_id", w.runID).
		Str("scenario", w.scenario.Name).
		Str("status", terminalStatus).
		Msg("Agent run finished")

	w.settleRun(terminalStatus, terminalMessage)
}

// runWithEngine runs the scenario using the investigation engine
func (w *AgentWorker) runWithEngine(ctx context.Context) (string, string, error) {
	if w.isStopRequested() {
		return "cancelled", w.cancellationMessage(), nil
	}

	provider, providerConfig, err := w.getLLMProviderConfig()
	if err != nil {
		if w.isStopRequested() {
			return "cancelled", w.cancellationMessage(), nil
		}
		return "", "", err
	}

	patternThreshold := 5
	if w.scenario.Limits != nil && w.scenario.Limits.SkipPatternThreshold > 0 {
		patternThreshold = w.scenario.Limits.SkipPatternThreshold
	}

	var assessmentRecorder engine.AssessmentRecorder
	if w.assessmentStore != nil {
		assessmentRecorder = func(_ context.Context, assessment engine.EventAssessment) (engine.AssessmentWriteOutcome, error) {
			_, outcome, err := w.assessmentStore.UpsertAIAssessmentWithOutcome(storage.AIAssessment{
				EventID:          assessment.EventID,
				RunID:            assessment.RunID,
				ScenarioID:       assessment.ScenarioID,
				ScenarioVersion:  assessment.ScenarioVersion,
				Verdict:          assessment.Verdict,
				Confidence:       assessment.Confidence,
				Summary:          assessment.Summary,
				EvidenceEventIDs: assessment.EvidenceEventIDs,
				Provider:         assessment.Provider,
				Model:            assessment.Model,
				WorkerVersion:    assessment.WorkerVersion,
				SchemaVersion:    assessment.SchemaVersion,
				DryRun:           w.dryRun,
				UpdatedAt:        assessment.AssessedAt,
			})
			return engine.AssessmentWriteOutcome{
				Recorded:        outcome.Recorded,
				SameRunRevision: outcome.SameRunRevision,
				MaterialChange:  outcome.MaterialChange,
			}, err
		}
	}

	cfg := engine.EngineConfig{
		MCPServerURL:       w.mcpServerURL,
		LLMProvider:        provider,
		LLMConfig:          providerConfig,
		AgentConfig:        w.config,
		MaxRuntime:         time.Duration(w.limits.MaxRuntimeSeconds) * time.Second,
		MaxLLMCalls:        w.limits.MaxLLMCalls,
		MaxActions:         w.limits.MaxActions,
		MaxSteps:           w.limits.MaxSteps,
		MaxDepth:           w.limits.MaxDepth,
		PatternThreshold:   patternThreshold,
		DryRun:             w.dryRun,
		AssessmentRecorder: assessmentRecorder,
	}

	// Create engine
	eng, err := engine.NewEngine(cfg)
	if err != nil {
		if w.isStopRequested() {
			return "cancelled", w.cancellationMessage(), nil
		}
		return "", "", fmt.Errorf("failed to create engine: %w", err)
	}
	if err := w.persistEngineStats(eng); err != nil {
		log.Warn().Err(err).Str("run_id", w.runID).Msg("Failed to persist initial LLM telemetry")
	}
	if !w.publishEngine(eng) {
		return "cancelled", w.cancellationMessage(), nil
	}
	defer func() {
		if err := w.persistEngineStats(eng); err != nil {
			log.Warn().Err(err).Str("run_id", w.runID).Msg("Failed to persist final agent statistics")
		}
	}()
	stopIncrementalTrace := w.persistInvestigationTraceIncrementally(eng)
	defer func() {
		written := stopIncrementalTrace()
		if err := w.persistInvestigationTrace(eng, written); err != nil {
			log.Warn().Err(err).Str("run_id", w.runID).Msg("Failed to persist investigation trace")
			_ = w.statusStore.AddLog(w.runID, nil, "error", fmt.Sprintf("Failed to persist investigation trace: %v", err))
		}
	}()

	// Set up callbacks
	eng.SetOnStateChange(func(state engine.ControlState) {
		w.statusStore.AddLog(w.runID, nil, "info", fmt.Sprintf("Engine state: %s", state))
	})

	eng.SetOnProgress(func(progress engine.TodoProgress) {
		if err := w.persistEngineStats(eng); err != nil {
			log.Warn().Err(err).Str("run_id", w.runID).Msg("Failed to persist agent statistics")
		}
	})

	// Add initial step for tracking
	if err := w.statusStore.AddStep(w.runID, 0, "Dynamic Investigation", "mission"); err != nil {
		log.Warn().Err(err).Msg("Failed to add mission step")
		return "", "", err
	}
	w.statusStore.UpdateStepStatus(w.runID, 0, "running", "")

	// Run the engine
	if err := eng.Run(ctx, w.scenario, w.runID); err != nil {
		return "", "", err
	}

	// Update final stats
	var finalStats engine.ExecutionStats
	if eng.GetState() != nil {
		finalStats = eng.GetState().GetStats()
		if err := w.persistEngineStats(eng); err != nil {
			log.Warn().Err(err).Str("run_id", w.runID).Msg("Failed to persist agent statistics")
		}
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
	terminalStatus, terminalMessage = w.applyRequestedStop(terminalStatus, terminalMessage)
	return terminalStatus, terminalMessage, nil
}

func (w *AgentWorker) settleRun(terminalStatus, terminalMessage string) {
	settled, err := w.statusStore.FinishActiveRun(w.runID, terminalStatus, terminalMessage)
	if err != nil {
		log.Error().Err(err).Str("run_id", w.runID).Str("status", terminalStatus).Msg("Failed to settle agent run")
		_ = w.statusStore.AddLog(w.runID, nil, "error", fmt.Sprintf("Failed to settle run: %v", err))
		return
	}
	if !settled {
		log.Debug().Str("run_id", w.runID).Str("status", terminalStatus).Msg("Agent run already has a terminal status")
	}
}

// applyRequestedStop gives a stop that arrived during the engine's final
// bookkeeping precedence over a successful terminal classification. Durable
// status updates are also conditional, so whichever terminal transition wins
// in the database cannot subsequently be overwritten.
func (w *AgentWorker) applyRequestedStop(terminalStatus, terminalMessage string) (string, string) {
	if w.isStopRequested() {
		return "cancelled", w.cancellationMessage()
	}
	return terminalStatus, terminalMessage
}

func (w *AgentWorker) persistEngineStats(eng *engine.Engine) error {
	telemetry := eng.GetLLMTelemetry()
	if err := w.statusStore.UpdateRunLLM(w.runID, string(telemetry.Provider), telemetry.Model); err != nil {
		return err
	}

	var executionStats engine.ExecutionStats
	if eng.GetState() != nil {
		executionStats = eng.GetState().GetStats()
	}
	return w.statusStore.UpdateStats(w.runID, status.AgentStats{
		EventsAnalyzed:  executionStats.EventsAnalyzed,
		TagsApplied:     executionStats.TagsApplied,
		CommentsAdded:   executionStats.CommentsAdded,
		BookmarksSet:    executionStats.BookmarksSet,
		LLMCalls:        executionStats.LLMCalls,
		HTTPRequests:    telemetry.HTTPRequests,
		InputTokens:     telemetry.InputTokens,
		OutputTokens:    telemetry.OutputTokens,
		TotalTokens:     telemetry.TotalTokens,
		MCPCalls:        executionStats.MCPCalls,
		TodosProcessed:  executionStats.TodosProcessed,
		TodosSkipped:    executionStats.TodosSkipped,
		TodosFailed:     executionStats.TodosFailed,
		StepsTaken:      executionStats.StepsTaken,
		MaxDepthReached: executionStats.MaxDepthReached,
	})
}

func traceEntryFromThinking(thinking engine.ThinkingEntry, sequence int64) status.InvestigationTraceEntry {
	entry := status.InvestigationTraceEntry{
		Sequence:    sequence,
		Timestamp:   thinking.Timestamp,
		Phase:       string(thinking.Phase),
		Kind:        thinking.Kind,
		Summary:     thinking.Summary,
		Details:     thinking.Details,
		EventID:     thinking.EventID,
		TodoID:      thinking.TodoID,
		ToolName:    thinking.ToolName,
		Query:       thinking.Query,
		ResultCount: thinking.ResultCount,
		Decision:    thinking.Decision,
		Metadata:    safeTraceMetadata(thinking.Metadata),
	}
	if entry.Kind == "" {
		entry.Kind = traceKind(thinking.Phase, thinking.Summary)
	}
	if entry.Query == "" && thinking.Phase == engine.PhaseQuerying {
		entry.Query = thinking.Details
	}
	if entry.Decision == "" && thinking.Phase == engine.PhaseDeciding {
		entry.Decision = thinking.Details
	}
	return entry
}

func safeTraceMetadata(metadata map[string]any) map[string]any {
	if len(metadata) == 0 {
		return nil
	}
	safe := make(map[string]any, len(metadata))
	for key, value := range metadata {
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "llm_prompt", "llm_response":
			continue
		default:
			safe[key] = value
		}
	}
	if len(safe) == 0 {
		return nil
	}
	return safe
}

// traceSequenceRange is an inclusive range of ThinkingLog sequences the
// incremental trace writer did not store. at is the time of the entry that
// revealed it: the first entry received after the range, or the entry whose
// write failed.
type traceSequenceRange struct {
	first, last int64
	at          time.Time
}

// incrementalTrace is what the incremental trace writer reports when it
// stops: the next sequence it expected and, in ascending order, every earlier
// sequence it did not store.
type incrementalTrace struct {
	nextSequence int64
	unstored     []traceSequenceRange
}

// skip records sequences first..last as not stored, extending the previous
// range when the two touch.
func (t *incrementalTrace) skip(first, last int64, at time.Time) {
	if first > last {
		return
	}
	if n := len(t.unstored); n > 0 && t.unstored[n-1].last+1 >= first {
		t.unstored[n-1].last = max(t.unstored[n-1].last, last)
		return
	}
	t.unstored = append(t.unstored, traceSequenceRange{first: first, last: last, at: at})
}

// persistInvestigationTraceIncrementally writes each operational entry at its
// ThinkingLog sequence while the worker is alive, and records the sequences it
// did not store: entries the log skipped because the listener buffer was full,
// and failed writes. The final repair pass below reconciles both.
func (w *AgentWorker) persistInvestigationTraceIncrementally(eng *engine.Engine) func() incrementalTrace {
	listenerID, entries := eng.GetThinkingLog().Subscribe()
	done := make(chan incrementalTrace, 1)
	go func() {
		written := incrementalTrace{nextSequence: 1}
		for thinking := range entries {
			written.skip(written.nextSequence, thinking.Sequence-1, thinking.Timestamp)
			if _, err := w.statusStore.AppendInvestigationTrace(w.runID, traceEntryFromThinking(thinking, thinking.Sequence)); err != nil {
				log.Warn().Err(err).Str("run_id", w.runID).Msg("Failed to append investigation trace entry")
				written.skip(thinking.Sequence, thinking.Sequence, thinking.Timestamp)
			}
			written.nextSequence = thinking.Sequence + 1
		}
		done <- written
	}()
	return func() incrementalTrace {
		// Engine.Run has returned before this closure is invoked, so no producer
		// remains. Closing the subscription lets the writer drain every buffered
		// entry before the final repair snapshot is reconciled.
		eng.GetThinkingLog().Unsubscribe(listenerID)
		return <-done
	}
}

// persistInvestigationTrace is the final, idempotent repair pass. ThinkingLog
// retains only its latest bounded window: those entries are rewritten at their
// own sequence, which never touches the durable head of a long run. Every
// earlier sequence the incremental writer did not store is gone from memory and
// is replaced by one dropped-entries marker per contiguous range, so a loss is
// visible in the trace instead of silent.
func (w *AgentWorker) persistInvestigationTrace(eng *engine.Engine, written incrementalTrace) error {
	retained := eng.GetThinkingLog().GetAll()
	firstRetained := written.nextSequence
	lost := incrementalTrace{unstored: slices.Clone(written.unstored)}
	if len(retained) > 0 {
		firstRetained = retained[0].Sequence
		// The writer never received the entries between its last one and the
		// window either.
		lost.skip(written.nextSequence, firstRetained-1, retained[0].Timestamp)
	}

	entries := make([]status.InvestigationTraceEntry, 0, len(lost.unstored)+len(retained))
	var dropped int64
	for _, gap := range lost.unstored {
		if gap.first >= firstRetained {
			break
		}
		gap.last = min(gap.last, firstRetained-1)
		dropped += gap.last - gap.first + 1
		entries = append(entries, droppedTraceMarker(gap))
	}
	for _, thinking := range retained {
		entries = append(entries, traceEntryFromThinking(thinking, thinking.Sequence))
	}
	if dropped > 0 {
		log.Warn().Str("run_id", w.runID).Int64("dropped_entries", dropped).
			Msg("Investigation trace entries were dropped before they could be stored")
	}
	return w.statusStore.SaveInvestigationTrace(w.runID, entries)
}

// droppedTraceMarker is the trace row stored at the first sequence of a range
// of entries that were lost.
func droppedTraceMarker(gap traceSequenceRange) status.InvestigationTraceEntry {
	count := gap.last - gap.first + 1
	summary := fmt.Sprintf("%d trace entries dropped", count)
	if count == 1 {
		summary = "1 trace entry dropped"
	}
	return status.InvestigationTraceEntry{
		Sequence:  gap.first,
		Timestamp: gap.at,
		Phase:     string(engine.PhaseError),
		Kind:      "trace_entries_dropped",
		Summary:   summary,
		Details: "The trace writer could not store these entries while the run was active " +
			"(it fell behind or a write failed), and they had left the in-memory window when the run ended.",
		Metadata: map[string]any{
			"dropped_entries": count,
			"first_sequence":  gap.first,
			"last_sequence":   gap.last,
		},
	}
}

func traceKind(phase engine.ThinkingPhase, summary string) string {
	switch phase {
	case engine.PhaseQuerying:
		if strings.Contains(strings.ToLower(summary), "executing") {
			return "query"
		}
		return "retrieval"
	case engine.PhaseDeciding, engine.PhaseChecking:
		return "decision"
	case engine.PhaseActing:
		return "action"
	case engine.PhaseAnalyzing:
		return "analysis"
	case engine.PhasePlanning:
		return "plan"
	case engine.PhaseError:
		return "error"
	default:
		return "lifecycle"
	}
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

func effectiveRunLimits(sc *scenario.Scenario, requestedMaxActions int) status.AgentRunLimits {
	limits := status.AgentRunLimits{
		MaxRuntimeSeconds: int64((30 * time.Minute) / time.Second),
		MaxLLMCalls:       100,
		MaxActions:        requestedMaxActions,
		MaxSteps:          1000,
		MaxDepth:          4,
	}
	if sc != nil && sc.Limits != nil {
		if runtime, err := sc.Limits.ParseMaxRuntime(); err == nil && runtime > 0 {
			limits.MaxRuntimeSeconds = int64(runtime / time.Second)
		}
		if sc.Limits.MaxLLMCalls > 0 {
			limits.MaxLLMCalls = sc.Limits.MaxLLMCalls
		}
		if limits.MaxActions <= 0 && sc.Limits.MaxTotalActions > 0 {
			limits.MaxActions = sc.Limits.MaxTotalActions
		}
		if sc.Limits.MaxSteps > 0 {
			limits.MaxSteps = sc.Limits.MaxSteps
		}
		if sc.Limits.MaxDepth > 0 {
			limits.MaxDepth = sc.Limits.MaxDepth
		}
	}
	if limits.MaxActions <= 0 {
		limits.MaxActions = 500
	}
	return limits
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
	w.StopWithReason("Stopped by user")
}

// StopWithReason stops the worker and preserves the operator-visible reason.
func (w *AgentWorker) StopWithReason(message string) {
	w.lifecycleMu.Lock()
	w.stopRequested = true
	if w.stopMessage == "" {
		w.stopMessage = strings.TrimSpace(message)
	}
	eng := w.engine
	cancelRun := w.runCancel
	shouldStop := eng != nil && !w.engineStopIssued
	if shouldStop {
		w.engineStopIssued = true
	}
	w.lifecycleMu.Unlock()

	if cancelRun != nil {
		cancelRun()
	}
	if shouldStop {
		w.stopEngine(eng)
	}
}

func (w *AgentWorker) cancellationMessage() string {
	w.lifecycleMu.RLock()
	defer w.lifecycleMu.RUnlock()
	if w.stopMessage != "" {
		return w.stopMessage
	}
	return "Agent run context was cancelled"
}

func (w *AgentWorker) engineRunErrorState(ctx context.Context, runErr error) (string, string) {
	if w.isStopRequested() || ctx.Err() != nil {
		return "cancelled", w.cancellationMessage()
	}
	return "failed", runErr.Error()
}

func (w *AgentWorker) markDone() {
	if w == nil || w.done == nil {
		return
	}
	w.doneOnce.Do(func() { close(w.done) })
}

func (w *AgentWorker) waitDone() {
	if w == nil || w.done == nil {
		return
	}
	<-w.done
}
