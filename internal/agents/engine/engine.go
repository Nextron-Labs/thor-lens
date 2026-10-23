package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/NextronSystems/thor-lens/internal/version"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// ControlState represents the agent execution state
type ControlState string

const (
	StateIdle     ControlState = "idle"
	StateRunning  ControlState = "running"
	StatePaused   ControlState = "paused"
	StateStopping ControlState = "stopping"
	StateStopped  ControlState = "stopped"
	StateComplete ControlState = "complete"
	StateFailed   ControlState = "failed"

	maxTodoAttempts = 2
)

// Common errors
var (
	ErrStopped      = errors.New("engine stopped")
	ErrLimitReached = errors.New("limit reached")
	errTodoSkipped  = errors.New("todo skipped")
)

const (
	highScoreSeedCap               = 500
	defaultHighScorePageSize       = 100
	duplicateSeedPenalty           = 101
	maxContextCandidates           = 500
	maxContextPromotions           = 5
	defaultScoreShadowChildren     = 5
	maxFollowUpResults             = 100
	scoreShadowDynamicFamily       = "dynamic-pivot"
	scoreShadowHarvestPriorityBase = -10000
	scoreShadowRootPriorityFloor   = 0
)

var progressiveContextWindows = []int{1, 2, 5, 10}

// forensicClient is the subset of the THOR Lens MCP client used by the
// investigation engine. Keeping the dependency behind an interface makes the
// engine's retry and routing behavior independently testable.
type forensicClient interface {
	SearchEvents(context.Context, mcpclient.SearchParams) ([]mcpclient.Event, error)
	GetHighScoreEvents(context.Context, int, int) ([]mcpclient.Event, error)
	GetEvent(context.Context, string) (*mcpclient.Event, error)
	GetEventsAroundTime(context.Context, string, int) ([]mcpclient.Event, error)
	FindRelatedEvents(context.Context, string, string, int) ([]mcpclient.Event, error)
	AddTag(context.Context, string, string, string) error
	AddComment(context.Context, string, string) error
	SetBookmark(context.Context, string, bool) error
}

type paginatedHighScoreClient interface {
	GetHighScoreEventsUpTo(context.Context, int, int, int) (*mcpclient.HighScoreEventsResult, error)
}

type versionedSearchClient interface {
	SearchEventsPage(context.Context, mcpclient.SearchParams) (*mcpclient.SearchEventsPage, error)
}

type boundedTemporalClient interface {
	GetEventsAroundTimeWithLimit(context.Context, string, int, int) ([]mcpclient.Event, error)
}

type windowedRelatedClient interface {
	FindRelatedEventsWithWindow(context.Context, string, int, int) ([]mcpclient.Event, error)
}

type logLineNeighborhoodClient interface {
	GetLogLineNeighborhood(context.Context, string, int, int) (*mcpclient.LogLineNeighborhoodResult, error)
}

type caseInfoClient interface {
	GetCaseInfo(context.Context) (*mcpclient.CaseInfo, error)
}

type annotationProvenanceClient interface {
	SetAnnotationProvenance(mcpclient.AnnotationProvenance)
}

// EventAssessment is the trusted, durable conclusion emitted for every event
// that passes the engine's post-analysis freshness checks. Case presentation
// consumes this record instead of guessing semantics from free-form tags.
type EventAssessment struct {
	EventID          string
	RunID            string
	ScenarioID       string
	ScenarioVersion  string
	Verdict          string
	Confidence       float64
	Summary          string
	EvidenceEventIDs []string
	Provider         string
	Model            string
	WorkerVersion    string
	SchemaVersion    int
	AssessedAt       time.Time
}

// AssessmentWriteOutcome tells the engine whether a durable assessment changed
// the analyst-facing decision state. The storage implementation calculates
// this transactionally so concurrent workers cannot all publish equivalent
// narratives.
type AssessmentWriteOutcome struct {
	Recorded        bool
	SameRunRevision bool
	MaterialChange  bool
}

type AssessmentRecorder func(context.Context, EventAssessment) (AssessmentWriteOutcome, error)

// Engine orchestrates the investigation process
type Engine struct {
	// Core components
	mcpClient           forensicClient
	llmClient           llm.Client
	state               *InvestigationState
	patternTracker      *PatternTracker
	thinkingLog         *ThinkingLog
	config              *config.Config
	scenario            *scenario.Scenario
	dryRun              bool
	eventCache          map[string]mcpclient.Event
	queuedFollowUps     map[string]struct{}
	shadowChildren      map[string]map[string]struct{}
	shadowFollowUps     map[string]int
	discoveryAdmissions map[string]discoveryAdmission

	// Debug logging
	debugMode          bool
	debugLogger        zerolog.Logger
	debugFile          *os.File
	runID              string
	assessmentRecorder AssessmentRecorder

	// Control
	control struct {
		state    ControlState
		resumed  chan struct{} // closed by Resume to release a paused engine; replaced by every Pause
		stopCh   chan struct{}
		stopOnce sync.Once // Run resets the state, so the state alone cannot guard closing stopCh
		mu       sync.RWMutex
	}

	// Limits
	limits struct {
		maxRuntime  time.Duration
		maxLLMCalls int
		maxActions  int
		maxTodos    int
		maxSteps    int
		maxDepth    int
	}
	completionReason string
	limitReached     bool
	stepsTaken       int

	// Callbacks for status updates (onStateChange is guarded by control.mu)
	onStateChange func(state ControlState)
	onProgress    func(progress TodoProgress)
}

// EngineConfig holds configuration for the engine
type EngineConfig struct {
	MCPServerURL       string
	LLMProvider        llm.Provider
	LLMConfig          llm.ProviderConfig
	AgentConfig        *config.Config
	DebugMode          bool
	MaxRuntime         time.Duration
	MaxLLMCalls        int
	MaxActions         int
	MaxTodos           int
	MaxSteps           int
	MaxDepth           int
	PatternThreshold   int
	DryRun             bool
	AssessmentRecorder AssessmentRecorder
}

// NewEngine creates a new investigation engine
func NewEngine(cfg EngineConfig) (*Engine, error) {
	// Create MCP client
	mcpClient := mcpclient.NewClient(cfg.MCPServerURL)

	// Create LLM client
	llmClient, err := llm.NewClient(cfg.LLMProvider, cfg.LLMConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create LLM client: %w", err)
	}

	// Apply defaults
	if cfg.MaxRuntime <= 0 {
		cfg.MaxRuntime = DefaultMaxRuntime
	}
	if cfg.MaxLLMCalls <= 0 {
		cfg.MaxLLMCalls = DefaultMaxLLMCalls
	}
	if cfg.MaxActions <= 0 {
		cfg.MaxActions = DefaultMaxActions
	}
	if cfg.MaxTodos <= 0 {
		cfg.MaxTodos = DefaultMaxTodos
	}
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = cfg.MaxTodos
	}
	if cfg.MaxDepth <= 0 {
		cfg.MaxDepth = DefaultMaxDepth
	}
	if cfg.PatternThreshold <= 0 {
		cfg.PatternThreshold = DefaultPatternThreshold
	}

	e := &Engine{
		mcpClient:           mcpClient,
		llmClient:           llmClient,
		patternTracker:      NewPatternTracker(cfg.PatternThreshold),
		thinkingLog:         NewThinkingLog(cfg.DebugMode),
		config:              cfg.AgentConfig,
		dryRun:              cfg.DryRun,
		eventCache:          make(map[string]mcpclient.Event),
		queuedFollowUps:     make(map[string]struct{}),
		shadowChildren:      make(map[string]map[string]struct{}),
		shadowFollowUps:     make(map[string]int),
		discoveryAdmissions: make(map[string]discoveryAdmission),
		debugMode:           cfg.DebugMode,
		debugLogger:         log.Logger, // Will be replaced if debug mode enabled
		assessmentRecorder:  cfg.AssessmentRecorder,
	}

	e.control.state = StateIdle
	e.control.stopCh = make(chan struct{})

	e.limits.maxRuntime = cfg.MaxRuntime
	e.limits.maxLLMCalls = cfg.MaxLLMCalls
	e.limits.maxActions = cfg.MaxActions
	e.limits.maxTodos = cfg.MaxTodos
	e.limits.maxSteps = cfg.MaxSteps
	e.limits.maxDepth = cfg.MaxDepth

	return e, nil
}

// Run executes the investigation scenario
func (e *Engine) Run(ctx context.Context, sc *scenario.Scenario, runID string) error {
	e.scenario = sc
	e.runID = runID
	e.completionReason = ""
	e.limitReached = false
	e.stepsTaken = 0
	e.eventCache = make(map[string]mcpclient.Event)
	e.queuedFollowUps = make(map[string]struct{})
	e.shadowChildren = make(map[string]map[string]struct{})
	e.shadowFollowUps = make(map[string]int)
	e.discoveryAdmissions = make(map[string]discoveryAdmission)

	// Set up debug logging to file
	if e.debugMode {
		if err := e.setupDebugLog(runID); err != nil {
			log.Warn().Err(err).Msg("Failed to set up debug log file")
		} else {
			defer e.closeDebugLog()
		}
	}

	// Initialize state
	goals := make([]Goal, 0)
	for _, g := range sc.Goals {
		goals = append(goals, Goal{
			ID:              g.ID,
			Description:     g.Description,
			SuccessCriteria: g.SuccessCriteria,
		})
	}
	// HTTP handlers poll the accessors below while Run starts, so publish the
	// state under the control lock. The engine goroutine is the only writer and
	// reads e.state directly; every other goroutine goes through GetState.
	e.control.mu.Lock()
	e.state = NewInvestigationState(runID, sc.ID, sc.Mission, goals)
	e.control.mu.Unlock()

	// Set control state
	e.setControlState(StateRunning)
	defer func() {
		// A context that ends while the engine is paused leaves it paused.
		switch e.getControlState() {
		case StateRunning, StatePaused:
			e.setControlState(StateComplete)
		}
	}()

	log.Info().
		Str("run_id", runID).
		Str("scenario", sc.Name).
		Bool("has_mission", sc.Mission != "").
		Int("goals", len(goals)).
		Msg("Engine starting investigation")

	e.debugLog("=== INVESTIGATION START ===")
	e.debugLog("Run ID: %s", runID)
	e.debugLog("Scenario: %s (%s)", sc.Name, sc.ID)
	e.debugLog("Mission: %s", sc.Mission)
	e.debugLog("Goals: %d", len(goals))
	for i, g := range goals {
		e.debugLog("  Goal %d: %s - %s", i+1, g.ID, g.Description)
	}

	e.thinkingLog.Add(PhasePlanning, "Starting investigation", fmt.Sprintf("Scenario: %s", sc.Name))

	// Create deadline context
	ctx, cancel := context.WithTimeout(ctx, e.limits.maxRuntime)
	defer cancel()

	// Phase 1: Parse mission into goals and initial todos
	e.debugLog("--- PHASE 1: PARSE MISSION ---")
	if err := e.parseMission(ctx); err != nil {
		e.debugLog("ERROR: Failed to parse mission: %v", err)
		e.setControlState(StateFailed)
		return fmt.Errorf("failed to parse mission: %w", err)
	}

	// Phase 2: Investigation loop
	e.debugLog("--- PHASE 2: INVESTIGATION LOOP ---")
	e.debugLog("Initial todos in queue: %d", e.state.GetProgress().Pending)
	if err := e.investigationLoop(ctx); err != nil {
		if errors.Is(err, ErrStopped) {
			e.debugLog("Investigation stopped by user")
			e.setControlState(StateStopped)
			return nil
		}
		if ctx.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
			e.debugLog("Investigation reached time limit")
			e.limitReached = true
			e.completionReason = fmt.Sprintf("max runtime (%s) reached", e.limits.maxRuntime)
			e.thinkingLog.Add(PhaseComplete, "Investigation stopped at configured limit", e.completionReason)
			return nil
		}
		if errors.Is(err, context.Canceled) {
			e.debugLog("Investigation context canceled")
			e.thinkingLog.Add(PhaseComplete, "Investigation canceled", "Pending work was preserved")
			return nil
		}
		if errors.Is(err, ErrLimitReached) {
			e.debugLog("Investigation reached execution limit: %v", err)
			e.limitReached = true
			e.completionReason = err.Error()
			e.thinkingLog.Add(PhaseComplete, "Investigation stopped at configured limit", err.Error())
			return nil
		}
		e.debugLog("ERROR: Investigation loop failed: %v", err)
		e.setControlState(StateFailed)
		return err
	}

	// Phase 3: Final summary
	e.debugLog("--- PHASE 3: SUMMARY ---")
	e.generateSummary()

	stats := e.state.GetStats()
	e.debugLog("=== INVESTIGATION COMPLETE ===")
	e.debugLog("Events analyzed: %d", stats.EventsAnalyzed)
	e.debugLog("Tags applied: %d", stats.TagsApplied)
	e.debugLog("Comments added: %d", stats.CommentsAdded)
	e.debugLog("LLM calls: %d", stats.LLMCalls)
	e.debugLog("MCP calls: %d", stats.MCPCalls)
	e.debugLog("Todos processed: %d", stats.TodosProcessed)
	e.debugLog("Todos skipped: %d", stats.TodosSkipped)
	e.debugLog("Todos failed: %d", stats.TodosFailed)

	return nil
}

// setupDebugLog creates a debug log file
func (e *Engine) setupDebugLog(runID string) error {
	// Create logs directory
	logsDir := "logs"
	if err := os.MkdirAll(logsDir, 0755); err != nil {
		return err
	}

	// Create log file
	filename := filepath.Join(logsDir, fmt.Sprintf("agent-%s.log", runID))
	f, err := os.Create(filename)
	if err != nil {
		return err
	}
	e.debugFile = f

	// Create a logger that writes to both console and file
	consoleWriter := zerolog.ConsoleWriter{Out: os.Stderr, TimeFormat: "15:04:05"}
	fileWriter := zerolog.ConsoleWriter{Out: f, TimeFormat: "15:04:05", NoColor: true}
	multi := zerolog.MultiLevelWriter(consoleWriter, fileWriter)
	e.debugLogger = zerolog.New(multi).With().Timestamp().Str("run_id", runID).Logger()

	log.Info().Str("path", filename).Msg("Debug log file created")
	return nil
}

// closeDebugLog closes the debug log file
func (e *Engine) closeDebugLog() {
	if e.debugFile != nil {
		e.debugFile.Close()
		e.debugFile = nil
	}
}

// debugLog writes a debug log message
func (e *Engine) debugLog(format string, args ...interface{}) {
	msg := fmt.Sprintf(format, args...)
	if e.debugMode && e.debugFile != nil {
		e.debugLogger.Debug().Msg(msg)
	} else if e.debugMode {
		log.Debug().Str("run_id", e.runID).Msg(msg)
	}
}

// parseMission parses the mission into goals and initial todos
func (e *Engine) parseMission(ctx context.Context) error {
	if policy := e.deterministicDiscoveryPolicy(); policy != nil {
		e.addTodo(TodoItem{
			Type:        "deterministic_discovery",
			Description: "Discover scenario-scoped evidence with configured literal searches",
			Priority:    0,
			Source:      "scenario:deterministic_discovery",
		})
		e.thinkingLog.Add(PhasePlanning, "Prepared deterministic scenario discovery",
			fmt.Sprintf("%d independently budgeted evidence families; mission planning is not delegated to the LLM", len(policy.Families)))
		return nil
	}
	if e.scenario.Mission == "" {
		e.debugLog("No mission defined, using scenario defaults")
		e.thinkingLog.Add(PhasePlanning, "No mission defined", "Using scenario defaults")
		return nil
	}
	if policy := e.scoreShadowPolicy(); policy != nil {
		query := fmt.Sprintf("get_high_score_events(min_score=%d, limit=%d)", policy.SeedMinScore, defaultHighScorePageSize)
		e.addTodo(TodoItem{
			Type:        "query",
			Description: fmt.Sprintf("Get distinct score-shadow seeds with score >= %d", policy.SeedMinScore),
			Priority:    1,
			Source:      "mission",
			Metadata:    map[string]interface{}{"query": query},
		})
		e.thinkingLog.Add(PhasePlanning, "Prepared deterministic score-shadow seed query",
			fmt.Sprintf("Seed score >= %d; low-score child ceiling %d", policy.SeedMinScore, policy.ChildMaxScore))
		return nil
	}

	e.debugLog("Calling LLM to parse mission...")
	e.debugLog("Mission text: %s", e.scenario.Mission)
	e.thinkingLog.Add(PhasePlanning, "Parsing mission", "Analyzing mission to extract goals and initial investigation tasks...")

	// Call LLM to parse mission
	if err := e.beginLLMCall(); err != nil {
		return err
	}
	plan, err := e.llmClient.ParseMission(ctx, e.redactLLMText(e.scenario.Mission))
	if err != nil {
		e.debugLog("LLM ParseMission failed: %v", err)
		return fmt.Errorf("LLM failed to parse mission: %w", err)
	}
	if plan == nil {
		return fmt.Errorf("LLM returned an empty mission plan")
	}
	dropped, err := validateMissionPlan(plan)
	if err != nil {
		return fmt.Errorf("LLM returned an invalid mission plan: %w", err)
	}
	if len(dropped) > 0 {
		e.debugLog("Dropped %d initial todos from LLM plan", len(dropped))
		e.thinkingLog.Add(PhaseSkipping, "Initial tasks dropped from the mission plan", strings.Join(dropped, "; "))
	}
	e.debugLog("LLM returned plan:")
	e.debugLog("  Strategy: %s", plan.Strategy)
	e.debugLog("  Reasoning: %s", plan.Reasoning)
	e.debugLog("  Goals: %d", len(plan.Goals))
	e.debugLog("  Initial Todos: %d", len(plan.InitialTodos))

	// Add parsed goals if none defined in scenario
	if len(e.state.Goals) == 0 && len(plan.Goals) > 0 {
		e.debugLog("Adding %d goals from LLM plan", len(plan.Goals))
		for _, g := range plan.Goals {
			e.debugLog("  Goal: %s - %s", g.ID, g.Description)
			e.state.Goals = append(e.state.Goals, Goal{
				ID:              g.ID,
				Description:     g.Description,
				SuccessCriteria: g.SuccessCriteria,
			})
		}
	} else {
		e.debugLog("Using %d goals from scenario (not LLM)", len(e.state.Goals))
	}

	// Add initial todos
	e.debugLog("Adding %d initial todos from LLM plan", len(plan.InitialTodos))
	for _, todo := range plan.InitialTodos {
		e.debugLog("  Todo: [%s] %s (priority: %d)", todo.Type, todo.Description, todo.Priority)
		e.addTodo(TodoItem{
			Type:        todo.Type,
			Description: todo.Description,
			Priority:    todo.Priority,
			Source:      "mission",
			Metadata: map[string]interface{}{
				"query": todo.Query,
			},
		})
	}

	e.thinkingLog.Add(PhasePlanning,
		fmt.Sprintf("Mission parsed: %d goals, %d initial tasks", len(e.state.Goals), len(plan.InitialTodos)),
		plan.Strategy)

	log.Debug().
		Int("goals", len(e.state.Goals)).
		Int("todos", len(plan.InitialTodos)).
		Str("strategy", plan.Strategy).
		Msg("Mission parsed")

	return nil
}

func (e *Engine) scoreShadowPolicy() *scenario.ScoreShadowConfig {
	if e == nil || e.scenario == nil {
		return nil
	}
	return e.scenario.ScoreShadow
}

func (e *Engine) isInitialScoreShadowSeedHarvest(todo *TodoItem) bool {
	if e.scoreShadowPolicy() == nil || todo == nil {
		return false
	}
	return (todo.Type == "query" || todo.Type == "initial_query") &&
		todo.Source == "mission" && todo.Depth == 0 &&
		strings.TrimSpace(todo.EventID) == "" &&
		strings.TrimSpace(todo.SeedEventID) == "" &&
		strings.TrimSpace(todo.ParentEventID) == ""
}

// investigationLoop is the main investigation loop
func (e *Engine) investigationLoop(ctx context.Context) error {
	iteration := 0
	for {
		iteration++
		e.debugLog("Loop iteration %d - pending todos: %d", iteration, e.state.GetProgress().Pending)

		// Check control state
		if err := e.checkControlPoint(ctx); err != nil {
			e.debugLog("Control check returned error: %v", err)
			return err
		}

		// A limit only makes the run partial when work remains. If the final todo
		// consumed the budget exactly, allow the empty-queue path below to report
		// normal completion.
		if e.state.HasPendingTodos() {
			if err := e.checkLimits(); err != nil {
				e.debugLog("Limit reached: %v", err)
				e.limitReached = true
				e.completionReason = err.Error()
				e.thinkingLog.Add(PhaseComplete, "Investigation stopped at configured limit", err.Error())
				return nil
			}
		}

		// Get next todo
		todo := e.state.PopTodo()
		if todo == nil {
			e.debugLog("No more todos in queue")
			if failed := e.state.GetStats().TodosFailed; failed > 0 {
				e.debugLog("Investigation ended with %d terminally failed todos", failed)
				e.thinkingLog.Add(PhaseComplete, "Investigation partially complete",
					fmt.Sprintf("No pending work remains, but %d todos failed after retries", failed))
				return nil
			}
			e.debugLog("All tasks processed, investigation complete")
			e.thinkingLog.Add(PhaseComplete, "Investigation complete", "All tasks processed")
			return nil
		}

		e.debugLog("Processing todo: [%s] %s (priority: %d, event: %s)",
			todo.Type, todo.Description, todo.Priority, todo.EventID)

		// Notify progress. Callbacks may pause, stop, or cancel the run, so check
		// control again before starting work on the popped todo.
		if e.onProgress != nil {
			e.onProgress(e.state.GetProgress())
		}
		if err := e.checkControlPoint(ctx); err != nil {
			e.state.requeueTodo(todo)
			return err
		}
		e.stepsTaken++
		e.state.RecordStep(todo.Depth)

		// Process the todo
		if err := e.processTodo(ctx, todo); err != nil {
			if errors.Is(err, errTodoSkipped) {
				e.state.IncrementStat("todos_skipped")
				continue
			}

			if interruption := e.todoInterruption(ctx, err); interruption != nil {
				if !e.state.requeueTodo(todo) {
					e.debugLog("Unable to preserve interrupted todo: %s", todo.Description)
				}
				e.thinkingLog.AddWithContext(PhaseComplete, "Todo interrupted", interruption.Error(), "", todo.ID)
				return interruption
			}

			todo.Attempts++
			e.debugLog("ERROR processing todo: %v", err)
			if todo.Attempts < maxTodoAttempts && e.state.requeueTodo(todo) {
				log.Warn().Err(err).
					Str("todo", todo.Description).
					Int("attempt", todo.Attempts).
					Int("max_attempts", maxTodoAttempts).
					Msg("Todo attempt failed; retry scheduled")
				e.thinkingLog.AddWithContext(PhaseError, "Todo retry scheduled", err.Error(), "", todo.ID)
				continue
			}

			e.state.markTodoFailed(todo)
			log.Warn().Err(err).
				Str("todo", todo.Description).
				Int("attempts", todo.Attempts).
				Msg("Todo failed after retries")
			e.thinkingLog.AddWithContext(PhaseError, "Todo failed after retries", err.Error(), "", todo.ID)
			continue
		}

		e.state.IncrementStat("todos_processed")
	}
}

// todoInterruption classifies errors that should conclude the current run
// without consuming a retry or terminally failing the popped todo. Only the run
// context ends the run: a request-scoped timeout such as http.Client.Timeout
// also satisfies errors.Is(err, context.DeadlineExceeded), but while the run
// context is alive it fails just this todo.
func (e *Engine) todoInterruption(ctx context.Context, err error) error {
	if errors.Is(err, ErrLimitReached) || errors.Is(err, ErrStopped) {
		return err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}

	switch e.getControlState() {
	case StateStopping, StateStopped:
		return ErrStopped
	default:
		return nil
	}
}

// processTodo processes a single todo item
func (e *Engine) processTodo(ctx context.Context, todo *TodoItem) error {
	log.Debug().
		Str("todo_id", todo.ID).
		Str("type", todo.Type).
		Str("description", todo.Description).
		Msg("Processing todo")

	e.thinkingLog.AddWithContext(PhaseAnalyzing,
		fmt.Sprintf("Investigating: %s", todo.Description),
		"", "", todo.ID)

	switch todo.Type {
	case "deterministic_discovery":
		return e.executeDeterministicDiscovery(ctx, todo)
	case "query", "initial_query":
		return e.executeQuery(ctx, todo)
	case "investigate", "event":
		return e.investigateEvent(ctx, todo)
	case "expand":
		return e.expandContext(ctx, todo)
	default:
		return fmt.Errorf("unsupported todo type %q", todo.Type)
	}
}

// executeQuery executes an initial query using MCP tools
func (e *Engine) executeQuery(ctx context.Context, todo *TodoItem) error {
	e.debugLog("executeQuery: %s", todo.Description)
	e.thinkingLog.AddWithContext(PhaseQuerying, "Executing query", todo.Description, "", todo.ID)

	// Determine query type from metadata
	query := ""
	if todo.Metadata != nil {
		if q, ok := todo.Metadata["query"].(string); ok {
			query = q
		}
	}
	e.debugLog("Query string: '%s'", query)

	request, err := e.toolRequestFromTodo(todo, query)
	if err == nil {
		request, err = normalizeToolRequest(request, todo)
	}
	if err == nil {
		err = e.checkToolRequest(request, todo)
	}
	if err != nil {
		// The request itself is invalid, so running it again cannot succeed.
		e.thinkingLog.AddWithContext(PhaseSkipping, "Invalid tool request skipped", err.Error(), "", todo.ID)
		return errTodoSkipped
	}

	events, mcpCalls, groupSeedCandidates, err := e.executeToolRequest(ctx, request, todo)
	encodedArguments, _ := json.Marshal(request.Arguments)
	resultCount := len(events)

	if err != nil {
		e.thinkingLog.AddStructured(ThinkingEntry{
			Phase:       PhaseError,
			Kind:        "tool_error",
			Summary:     fmt.Sprintf("%s failed", request.Tool),
			Details:     err.Error(),
			TodoID:      todo.ID,
			ToolName:    request.Tool,
			Query:       string(encodedArguments),
			ResultCount: &resultCount,
		})
		e.debugLog("MCP query failed: %v", err)
		return fmt.Errorf("query failed: %w", err)
	}
	for range max(mcpCalls, 1) {
		e.state.IncrementStat("mcp_calls")
	}

	e.debugLog("MCP returned %d events", len(events))
	e.thinkingLog.AddStructured(ThinkingEntry{
		Phase:       PhaseQuerying,
		Kind:        "tool_result",
		Summary:     fmt.Sprintf("%s returned %d events", request.Tool, len(events)),
		Details:     "Adding bounded results to the investigation queue",
		TodoID:      todo.ID,
		ToolName:    request.Tool,
		Query:       string(encodedArguments),
		ResultCount: &resultCount,
		Metadata: map[string]any{
			"mcp_calls": mcpCalls,
		},
	})

	for _, event := range events {
		e.cacheEvent(event)
	}
	deduplicatedSeeds := 0
	cappedSeeds := 0
	var harvestedCandidates []scoreShadowHarvestCandidate
	var harvestErr error
	if groupSeedCandidates {
		events, deduplicatedSeeds = distinctSeedRepresentatives(events)
		if policy := e.scoreShadowPolicy(); policy != nil {
			events = stratifyScoreShadowSeeds(events, policy.SeedMinScore)
			if policy.MaxSeedFindings > 0 && len(events) > policy.MaxSeedFindings {
				cappedSeeds = len(events) - policy.MaxSeedFindings
				events = events[:policy.MaxSeedFindings]
			}
			if policy.CandidateHarvest != nil {
				var hydrateCalls int
				events, hydrateCalls = e.hydrateScoreShadowEvents(ctx, events)
				for range hydrateCalls {
					e.state.IncrementStat("mcp_calls")
				}
				var harvestCalls int
				harvestedCandidates, harvestCalls, harvestErr = e.harvestScoreShadowCandidates(ctx, events)
				for range harvestCalls {
					e.state.IncrementStat("mcp_calls")
				}
				if harvestErr != nil && ctx.Err() != nil {
					return fmt.Errorf("score-shadow candidate harvest failed: %w", harvestErr)
				}
			}
		}
	}
	registerRootSeeds := groupSeedCandidates && e.isInitialScoreShadowSeedHarvest(todo)

	// Candidate harvesting is phase one of the scenario. Its family-interleaved
	// children are queued ahead of every root seed, so phase two (LLM assessment)
	// cannot spend the run budget on the global seed backlog first.
	harvestedAdded := 0
	for index, candidate := range harvestedCandidates {
		e.cacheEvent(candidate.Event)
		e.cacheEvent(candidate.Seed)
		if e.addTodo(TodoItem{
			Type:             "investigate",
			Description:      fmt.Sprintf("Assess harvested %s candidate: %s (score: %g)", candidate.Family, candidate.Event.Title, candidate.Event.Score),
			Priority:         scoreShadowHarvestPriorityBase + index,
			Source:           "candidate_harvest:" + candidate.Family,
			EventID:          candidate.Event.EventID,
			Depth:            1,
			SeedEventID:      candidate.Seed.EventID,
			ParentEventID:    candidate.Seed.EventID,
			Relationship:     candidate.Relationship,
			CandidateFamily:  candidate.Family,
			RelationType:     candidate.RelationType,
			EvidenceEventIDs: append([]string(nil), candidate.EvidenceEventIDs...),
		}) {
			harvestedAdded++
		}
	}
	if len(harvestedCandidates) > 0 {
		e.thinkingLog.AddStructured(ThinkingEntry{
			Phase:   PhasePlanning,
			Kind:    "candidate_harvest_queued",
			Summary: fmt.Sprintf("Queued %d/%d harvested candidates before root analysis", harvestedAdded, len(harvestedCandidates)),
			Details: "Each candidate carries an engine-owned structured lineage proof and an independent family quota.",
			Metadata: map[string]any{
				"selected_candidates": len(harvestedCandidates),
				"queued_candidates":   harvestedAdded,
			},
		})
	}

	// Add events to todo queue for investigation. High-score seed rows are
	// clustered by underlying object/finding and only one representative is
	// admitted, so duplicate timestamp rows do not consume the LLM budget.
	addedCount := 0
	groupOccurrences := make(map[string]int)
	for seedIndex, event := range events {
		var deterministicProof discoveryAdmission
		if e.deterministicDiscoveryPolicy() != nil {
			parent, ok := e.eventCache[todo.ParentEventID]
			if !ok {
				continue
			}
			detailed, hydrateCalls, hydrateErr := e.hydrateIfCompact(ctx, event)
			e.incrementMCPCalls(hydrateCalls)
			if hydrateErr != nil {
				e.debugLog("Rejected deterministic discovery follow-up event %s: hydration failed: %v", event.EventID, hydrateErr)
				continue
			}
			event = detailed
			parentCopy := parent
			var admitted bool
			deterministicProof, admitted = e.buildDeterministicDiscoveryDescendantAdmission(&parentCopy, &event)
			if !admitted {
				continue
			}
		}
		if e.state.IsEventProcessed(event.EventID) {
			continue
		}
		priority := priorityFromScore(event.Score)
		if groupSeedCandidates {
			if e.scoreShadowPolicy() != nil {
				// The score-shadow scheduler already interleaves score bands and
				// object types. Preserve that fair order in the priority queue;
				// related low-score children still preempt it with negative values.
				priority = seedIndex
			} else {
				priority = groupedSeedPriority(event, groupOccurrences)
			}
		} else if policy := e.scoreShadowPolicy(); policy != nil && event.Score <= float64(policy.ChildMaxScore) && todo.SeedEventID != "" {
			priority = scoreShadowChildPriority(event, todo.Relationship, todo.Depth)
		}

		seedEventID := todo.SeedEventID
		parentEventID := todo.ParentEventID
		relationship := todo.Relationship
		candidateFamily := todo.CandidateFamily
		discoveryFamily := todo.DiscoveryFamily
		relationType := todo.RelationType
		evidenceEventIDs := append([]string(nil), todo.EvidenceEventIDs...)
		if groupSeedCandidates || seedEventID == "" {
			seedEventID = event.EventID
			parentEventID = ""
			relationship = fmt.Sprintf("distinct seed with THOR score %g", event.Score)
			candidateFamily = ""
			relationType = ""
			evidenceEventIDs = nil
		} else if e.scoreShadowPolicy() != nil {
			// A dynamic query result must earn its candidate family from an
			// engine-owned structured proof. Never inherit a configured family
			// into an unverified child merely because its parent had one.
			candidateFamily = ""
			var parent *mcpclient.Event
			if cached, ok := e.eventCache[parentEventID]; ok {
				parentCopy := cached
				parent = &parentCopy
			}
			proof := e.scoreShadowProofForCandidate(todo, parent, &event)
			if proof.Relationship != "" {
				seedEventID = proof.SeedEventID
				parentEventID = proof.ParentEventID
				relationship = proof.Relationship
				relationType = proof.RelationType
				evidenceEventIDs = proof.EvidenceEventIDs
				candidateFamily = scoreShadowDynamicCandidateFamily(proof.RelationType)
			}
		} else if e.deterministicDiscoveryPolicy() != nil {
			seedEventID = deterministicProof.SeedEventID
			parentEventID = deterministicProof.ParentEventID
			relationship = deterministicProof.Relationship
			candidateFamily = ""
			discoveryFamily = deterministicProof.Family
			relationType = deterministicProof.RelationType
			evidenceEventIDs = append([]string(nil), deterministicProof.EvidenceEventIDs...)
		}

		if e.addTodo(TodoItem{
			Type:             "investigate",
			Description:      fmt.Sprintf("Investigate: %s (score: %g)", event.Title, event.Score),
			Priority:         priority,
			Source:           "query",
			EventID:          event.EventID,
			Depth:            todo.Depth,
			SeedEventID:      seedEventID,
			ParentEventID:    parentEventID,
			Relationship:     relationship,
			CandidateFamily:  candidateFamily,
			DiscoveryFamily:  discoveryFamily,
			RelationType:     relationType,
			EvidenceEventIDs: evidenceEventIDs,
		}) {
			addedCount++
			if e.deterministicDiscoveryPolicy() != nil {
				e.storeDiscoveryAdmission(event.EventID, deterministicProof)
			}
			if registerRootSeeds && event.Score >= float64(e.scoreShadowPolicy().SeedMinScore) {
				e.state.RegisterScoreShadowRootSeed(event.EventID)
			}
		}
	}
	if deduplicatedSeeds > 0 {
		e.thinkingLog.AddWithContext(PhasePlanning,
			fmt.Sprintf("Clustered %d duplicate seed rows", deduplicatedSeeds),
			"Only one representative per equivalent object/finding was queued.", "", todo.ID)
	}
	if cappedSeeds > 0 {
		e.thinkingLog.AddStructured(ThinkingEntry{
			Phase:   PhasePlanning,
			Kind:    "seed_cap",
			Summary: fmt.Sprintf("Capped score-shadow seeds at %d findings", len(events)),
			Details: fmt.Sprintf("Omitted %d distinct seed findings after deduplication and fair score/type stratification.", cappedSeeds),
			TodoID:  todo.ID,
			Metadata: map[string]any{
				"queued_seed_findings": len(events),
				"capped_seed_findings": cappedSeeds,
			},
		})
	}
	e.debugLog("Added %d events to investigation queue", addedCount)

	// A failed harvest search or detail call fails this todo like a failed
	// deterministic discovery, but only after the surviving candidates and
	// every seed are queued.
	return harvestErr
}

func distinctSeedRepresentatives(events []mcpclient.Event) ([]mcpclient.Event, int) {
	representatives := make([]mcpclient.Event, 0, len(events))
	groupIndex := make(map[string]int, len(events))
	duplicates := 0
	for _, event := range events {
		group := scopedEventGroupKey(event)
		index, exists := groupIndex[group]
		if !exists {
			groupIndex[group] = len(representatives)
			representatives = append(representatives, event)
			continue
		}
		duplicates++
		current := representatives[index]
		if event.Score > current.Score || (event.Score == current.Score && event.EventID < current.EventID) {
			representatives[index] = event
		}
	}
	return representatives, duplicates
}

// stratifyScoreShadowSeeds prevents threshold findings and rare evidence types
// from being starved behind hundreds of higher-score file/EventLog rows. It
// round-robins object types inside ten-point score bands, then interleaves the
// lowest threshold band, highest band, and remaining bands. No seed is dropped.
func stratifyScoreShadowSeeds(events []mcpclient.Event, seedMinScore int) []mcpclient.Event {
	if len(events) < 2 {
		return append([]mcpclient.Event(nil), events...)
	}
	typeBuckets := make(map[int]map[string][]mcpclient.Event)
	minBand, maxBand := 10, -1
	for _, event := range events {
		score := int(event.Score)
		if score < seedMinScore {
			score = seedMinScore
		}
		if score > 100 {
			score = 100
		}
		band := score / 10
		if typeBuckets[band] == nil {
			typeBuckets[band] = make(map[string][]mcpclient.Event)
		}
		objectType := strings.ToLower(strings.TrimSpace(event.ObjectType))
		if objectType == "" {
			objectType = "(unknown)"
		}
		typeBuckets[band][objectType] = append(typeBuckets[band][objectType], event)
		minBand = min(minBand, band)
		maxBand = max(maxBand, band)
	}

	bandOrder := []int{minBand}
	if maxBand != minBand {
		bandOrder = append(bandOrder, maxBand)
	}
	for band := maxBand - 1; band > minBand; band-- {
		if _, ok := typeBuckets[band]; ok {
			bandOrder = append(bandOrder, band)
		}
	}

	typeOrder := make(map[int][]string, len(typeBuckets))
	maxRounds := 0
	for band, buckets := range typeBuckets {
		for objectType, bucket := range buckets {
			typeOrder[band] = append(typeOrder[band], objectType)
			maxRounds = max(maxRounds, len(bucket))
		}
		sort.Slice(typeOrder[band], func(i, j int) bool {
			left, right := typeOrder[band][i], typeOrder[band][j]
			if len(buckets[left]) != len(buckets[right]) {
				return len(buckets[left]) < len(buckets[right])
			}
			return left < right
		})
	}

	stratified := make([]mcpclient.Event, 0, len(events))
	for round := 0; round < maxRounds; round++ {
		for _, band := range bandOrder {
			for _, objectType := range typeOrder[band] {
				bucket := typeBuckets[band][objectType]
				if round < len(bucket) {
					stratified = append(stratified, bucket[round])
				}
			}
		}
	}
	return stratified
}

func (e *Engine) toolRequestFromTodo(todo *TodoItem, query string) (llm.ToolRequest, error) {
	if todo != nil && todo.Metadata != nil {
		if raw, ok := todo.Metadata["tool_request"]; ok {
			switch typed := raw.(type) {
			case llm.ToolRequest:
				return typed, nil
			case *llm.ToolRequest:
				if typed != nil {
					return *typed, nil
				}
			default:
				encoded, err := json.Marshal(raw)
				if err == nil {
					var request llm.ToolRequest
					if json.Unmarshal(encoded, &request) == nil && request.Tool != "" {
						return request, nil
					}
				}
			}
			return llm.ToolRequest{}, fmt.Errorf("invalid structured tool request")
		}
	}
	if strings.TrimSpace(query) == "" {
		return llm.ToolRequest{Tool: "get_high_score_events", Arguments: map[string]interface{}{
			"min_score": 70,
			"limit":     defaultHighScorePageSize,
		}}, nil
	}
	return parseToolRequestString(query)
}

func parseToolRequestString(query string) (llm.ToolRequest, error) {
	query = strings.TrimSpace(query)
	open := strings.IndexByte(query, '(')
	close := strings.LastIndex(query, ")")
	if open <= 0 || close < open || close != len(query)-1 {
		return llm.ToolRequest{}, fmt.Errorf("unsupported query %q", query)
	}
	request := llm.ToolRequest{
		Tool:      strings.ToLower(strings.TrimSpace(query[:open])),
		Arguments: make(map[string]interface{}),
	}
	parts, err := splitQueryArguments(query[open+1 : close])
	if err != nil {
		return llm.ToolRequest{}, fmt.Errorf("invalid query %q: %w", query, err)
	}
	for _, part := range parts {
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			return llm.ToolRequest{}, fmt.Errorf("invalid query argument %q", part)
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		if key == "" || value == "" {
			return llm.ToolRequest{}, fmt.Errorf("invalid query argument %q", part)
		}
		if _, duplicate := request.Arguments[key]; duplicate {
			return llm.ToolRequest{}, fmt.Errorf("duplicate query argument %q", key)
		}
		if value[0] == '\'' || value[0] == '"' {
			if len(value) < 2 || value[len(value)-1] != value[0] {
				return llm.ToolRequest{}, fmt.Errorf("unbalanced quoted value for %q", key)
			}
			value = value[1 : len(value)-1]
		} else if value[len(value)-1] == '\'' || value[len(value)-1] == '"' {
			return llm.ToolRequest{}, fmt.Errorf("unbalanced quoted value for %q", key)
		}
		// Values stay text: normalizeToolRequest converts each one to the type
		// of its argument, so an unquoted all-digit event ID stays an ID.
		request.Arguments[key] = value
	}
	return request, nil
}

func splitQueryArguments(value string) ([]string, error) {
	parts := make([]string, 0)
	start := 0
	var quote byte
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '\'', '"':
			if quote == 0 {
				quote = value[i]
			} else if quote == value[i] {
				quote = 0
			}
		case ',':
			if quote == 0 {
				if part := strings.TrimSpace(value[start:i]); part != "" {
					parts = append(parts, part)
				}
				start = i + 1
			}
		case '(', ')':
			if quote == 0 {
				return nil, fmt.Errorf("unexpected parenthesis")
			}
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unbalanced quote")
	}
	if part := strings.TrimSpace(value[start:]); part != "" {
		parts = append(parts, part)
	}
	return parts, nil
}

var allowedToolArguments = map[string]map[string]struct{}{
	"get_high_score_events":     {"min_score": {}, "limit": {}},
	"search_events":             {"query": {}, "min_score": {}, "max_score": {}, "include_untimed": {}, "object_type": {}, "from": {}, "to": {}, "sort_by": {}, "sort_descending": {}, "limit": {}},
	"get_event":                 {"event_id": {}},
	"get_events_around_time":    {"event_id": {}, "window_minutes": {}, "max_score": {}, "limit": {}},
	"find_related_events":       {"event_id": {}, "time_window_minutes": {}, "max_score": {}, "limit": {}},
	"get_log_line_neighborhood": {"event_id": {}, "radius": {}, "limit": {}},
	"get_case_info":             {},
}

// toolArgumentKind is the value type of an allow-listed tool argument.
type toolArgumentKind int

const (
	stringToolArgument toolArgumentKind = iota
	intToolArgument
	boolToolArgument
)

// toolArgumentKinds gives the type of every argument in allowedToolArguments.
// An argument name has the same type in every tool that accepts it.
var toolArgumentKinds = map[string]toolArgumentKind{
	"event_id": stringToolArgument, "query": stringToolArgument, "object_type": stringToolArgument,
	"from": stringToolArgument, "to": stringToolArgument, "sort_by": stringToolArgument,
	"min_score": intToolArgument, "max_score": intToolArgument, "limit": intToolArgument,
	"window_minutes": intToolArgument, "time_window_minutes": intToolArgument, "radius": intToolArgument,
	"include_untimed": boolToolArgument, "sort_descending": boolToolArgument,
}

// maxExactJSONInteger bounds the integers that a JSON number decoded into a
// float64 is known to hold exactly.
const maxExactJSONInteger = 1 << 53

// coerceToolArgument converts a parsed or JSON-decoded value to the type of
// its argument. It does not guess: a value it cannot convert exactly is an
// error, never a different value.
func coerceToolArgument(kind toolArgumentKind, value interface{}) (interface{}, error) {
	switch kind {
	case stringToolArgument:
		switch typed := value.(type) {
		case string:
			return typed, nil
		case int:
			return strconv.Itoa(typed), nil
		case float64:
			// A structured response may carry an ID as a JSON number. Keep it
			// only while the float64 still holds that exact integer.
			if typed == math.Trunc(typed) && math.Abs(typed) < maxExactJSONInteger {
				return strconv.FormatInt(int64(typed), 10), nil
			}
		}
		return nil, fmt.Errorf("must be a string")
	case intToolArgument:
		switch typed := value.(type) {
		case int:
			return typed, nil
		case float64:
			if typed == math.Trunc(typed) && math.Abs(typed) < maxExactJSONInteger {
				return int(typed), nil
			}
		case string:
			if parsed, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil {
				return parsed, nil
			}
		}
		return nil, fmt.Errorf("must be an integer")
	default:
		switch typed := value.(type) {
		case bool:
			return typed, nil
		case string:
			if parsed, err := strconv.ParseBool(strings.TrimSpace(typed)); err == nil {
				return parsed, nil
			}
		}
		return nil, fmt.Errorf("must be true or false")
	}
}

func normalizeToolRequest(request llm.ToolRequest, todo *TodoItem) (llm.ToolRequest, error) {
	request.Tool = strings.ToLower(strings.TrimSpace(request.Tool))
	allowed, ok := allowedToolArguments[request.Tool]
	if !ok {
		return llm.ToolRequest{}, fmt.Errorf("tool %q is not allow-listed for agent follow-ups", request.Tool)
	}
	if request.Arguments == nil {
		request.Arguments = make(map[string]interface{})
	}
	normalized := make(map[string]interface{}, len(request.Arguments))
	for key, value := range request.Arguments {
		key = strings.ToLower(strings.TrimSpace(key))
		if _, ok := allowed[key]; !ok {
			return llm.ToolRequest{}, fmt.Errorf("argument %q is not allowed for %s", key, request.Tool)
		}
		if value == nil {
			continue // a JSON null reads as an omitted argument
		}
		coerced, err := coerceToolArgument(toolArgumentKinds[key], value)
		if err != nil {
			return llm.ToolRequest{}, fmt.Errorf("%s.%s %v", request.Tool, key, err)
		}
		normalized[key] = coerced
	}
	request.Arguments = normalized

	if toolRequiresEventID(request.Tool) && strings.TrimSpace(toolStringArgument(request, "event_id", "")) == "" {
		fallback := ""
		if todo != nil {
			fallback = todo.ParentEventID
			if fallback == "" && todo.EventID != "" {
				fallback = todo.EventID
			}
		}
		if fallback == "" {
			return llm.ToolRequest{}, fmt.Errorf("%s requires event_id", request.Tool)
		}
		request.Arguments["event_id"] = fallback
	}
	return request, nil
}

func toolRequiresEventID(tool string) bool {
	switch tool {
	case "get_event", "get_events_around_time", "find_related_events", "get_log_line_neighborhood":
		return true
	default:
		return false
	}
}

func toolStringArgument(request llm.ToolRequest, name, fallback string) string {
	value, ok := request.Arguments[name]
	if !ok {
		return fallback
	}
	if text, ok := value.(string); ok {
		text = strings.TrimSpace(text)
		if text != "" {
			return text
		}
	}
	return fallback
}

func toolIntArgument(request llm.ToolRequest, name string, fallback int) int {
	value, ok := request.Arguments[name]
	if !ok {
		return fallback
	}
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return int(parsed)
		}
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil {
			return parsed
		}
	}
	return fallback
}

func toolBoolArgument(request llm.ToolRequest, name string, fallback bool) bool {
	value, ok := request.Arguments[name]
	if !ok {
		return fallback
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		if parsed, err := strconv.ParseBool(strings.TrimSpace(typed)); err == nil {
			return parsed
		}
	}
	return fallback
}

func boundedToolLimit(request llm.ToolRequest, fallback int) int {
	limit := toolIntArgument(request, "limit", fallback)
	if limit < 1 {
		limit = fallback
	}
	return min(limit, maxFollowUpResults)
}

// requestMaxScore applies an explicit result ceiling to any supporting tool.
// Score-shadow branch follow-ups get the configured child ceiling by default,
// so a broad MCP response cannot silently reintroduce high-score seed events.
func (e *Engine) requestMaxScore(request llm.ToolRequest, todo *TodoItem) (int, bool) {
	if request.Arguments == nil {
		request.Arguments = make(map[string]interface{})
	}
	_, requested := request.Arguments["max_score"]
	if !requested {
		policy := e.scoreShadowPolicy()
		if policy == nil || todo == nil || strings.TrimSpace(todo.SeedEventID) == "" {
			return 0, false
		}
		request.Arguments["max_score"] = policy.ChildMaxScore
	}
	maxScore := max(0, min(100, toolIntArgument(request, "max_score", 100)))
	request.Arguments["max_score"] = maxScore
	return maxScore, true
}

func filterEventsByMaxScore(events []mcpclient.Event, maxScore int) []mcpclient.Event {
	filtered := events[:0]
	for _, event := range events {
		if event.Score <= float64(maxScore) {
			filtered = append(filtered, event)
		}
	}
	return filtered
}

// searchEventsParams builds the parameters of a normalized search_events
// request for todo. Score-shadow branch todos default to the child score
// ceiling and include untimed evidence. Queue-time validation and execution
// share it, so a queued search cannot fail on its own arguments.
func (e *Engine) searchEventsParams(request llm.ToolRequest, todo *TodoItem) (mcpclient.SearchParams, error) {
	searchQuery := toolStringArgument(request, "query", "")
	if searchQuery == "" {
		return mcpclient.SearchParams{}, fmt.Errorf("search_events requires a non-empty query")
	}
	minScore := max(0, min(100, toolIntArgument(request, "min_score", 0)))
	maxScore := toolIntArgument(request, "max_score", 100)
	includeUntimed := toolBoolArgument(request, "include_untimed", false)
	sortBy := strings.ToLower(toolStringArgument(request, "sort_by", "timestamp"))
	if sortBy != "timestamp" && sortBy != "score" && sortBy != "observation" {
		return mcpclient.SearchParams{}, fmt.Errorf("search_events sort_by must be timestamp, score, or observation")
	}
	_, maxScoreRequested := request.Arguments["max_score"]
	if policy := e.scoreShadowPolicy(); policy != nil && todo != nil && todo.SeedEventID != "" {
		if !maxScoreRequested {
			maxScore = policy.ChildMaxScore
			maxScoreRequested = true
		}
		if _, requested := request.Arguments["include_untimed"]; !requested {
			includeUntimed = true
		}
	}
	maxScore = max(0, min(100, maxScore))
	if maxScoreRequested && maxScore < minScore {
		return mcpclient.SearchParams{}, fmt.Errorf("search_events max_score %d is below min_score %d", maxScore, minScore)
	}
	params := mcpclient.SearchParams{
		Query:          searchQuery,
		MinScore:       minScore,
		IncludeUntimed: includeUntimed,
		ObjectType:     toolStringArgument(request, "object_type", ""),
		TimeFrom:       toolStringArgument(request, "from", ""),
		TimeTo:         toolStringArgument(request, "to", ""),
		SortBy:         sortBy,
		SortDescending: toolBoolArgument(request, "sort_descending", false),
		Limit:          boundedToolLimit(request, 50),
	}
	if maxScoreRequested {
		params.MaxScore = &maxScore
	}
	return params, nil
}

// checkToolRequest reports why a normalized request cannot run for todo. The
// check is deterministic, so a request that fails it is rejected when it is
// proposed and skipped when it is run, never retried.
func (e *Engine) checkToolRequest(request llm.ToolRequest, todo *TodoItem) error {
	if request.Tool == "search_events" {
		_, err := e.searchEventsParams(request, todo)
		return err
	}
	return nil
}

func (e *Engine) executeToolRequest(ctx context.Context, request llm.ToolRequest, todo *TodoItem) ([]mcpclient.Event, int, bool, error) {
	switch request.Tool {
	case "get_high_score_events":
		minScore := toolIntArgument(request, "min_score", 70)
		if policy := e.scoreShadowPolicy(); policy != nil && (todo == nil || todo.Source == "mission") {
			minScore = policy.SeedMinScore
		}
		minScore = max(0, min(100, minScore))
		pageSize := max(boundedToolLimit(request, defaultHighScorePageSize), defaultHighScorePageSize)
		pageSize = min(pageSize, highScoreSeedCap)
		e.debugLog("Calling paginated MCP high-score query (min_score=%d, page_size=%d, cap=%d)", minScore, pageSize, highScoreSeedCap)
		result, err := e.getHighScoreSeeds(ctx, minScore, pageSize)
		if result == nil {
			return nil, 1, true, err
		}
		if result.HasMore {
			e.thinkingLog.AddWithContext(PhaseQuerying,
				fmt.Sprintf("Seed retrieval capped at %d events", len(result.Events)),
				fmt.Sprintf("Additional score >= %d candidates exist beyond the safe %d-event cap", minScore, highScoreSeedCap), "", todo.ID)
		}
		return result.Events, max(1, result.Pages), true, err

	case "search_events":
		params, err := e.searchEventsParams(request, todo)
		if err != nil {
			return nil, 0, false, err
		}
		e.debugLog("Calling MCP SearchEvents (query='%s', object_type='%s', limit=%d)", params.Query, params.ObjectType, params.Limit)
		events, err := e.mcpClient.SearchEvents(ctx, params)
		if params.MaxScore != nil {
			events = filterEventsByMaxScore(events, *params.MaxScore)
		}
		return events, 1, false, err

	case "get_event":
		event, err := e.mcpClient.GetEvent(ctx, toolStringArgument(request, "event_id", ""))
		if event == nil {
			return nil, 1, false, err
		}
		return []mcpclient.Event{*event}, 1, false, err

	case "get_events_around_time":
		eventID := toolStringArgument(request, "event_id", "")
		window := max(1, min(60, toolIntArgument(request, "window_minutes", 5)))
		limit := boundedToolLimit(request, 50)
		events, err := e.getTemporalContext(ctx, eventID, window, limit)
		if maxScore, requested := e.requestMaxScore(request, todo); requested {
			events = filterEventsByMaxScore(events, maxScore)
		}
		return events, 1, false, err

	case "find_related_events":
		eventID := toolStringArgument(request, "event_id", "")
		timeWindowMinutes := max(1, min(60, toolIntArgument(request, "time_window_minutes", 60)))
		limit := boundedToolLimit(request, 50)
		var events []mcpclient.Event
		var err error
		if client, ok := e.mcpClient.(windowedRelatedClient); ok {
			events, err = client.FindRelatedEventsWithWindow(ctx, eventID, timeWindowMinutes, limit)
		} else {
			// Compatibility for older clients and test doubles. They cannot express
			// arbitrary windows, so only the historical 60-minute behavior is exact.
			events, err = e.mcpClient.FindRelatedEvents(ctx, eventID, "time", limit)
		}
		if maxScore, requested := e.requestMaxScore(request, todo); requested {
			events = filterEventsByMaxScore(events, maxScore)
		}
		return events, 1, false, err

	case "get_log_line_neighborhood":
		client, ok := e.mcpClient.(logLineNeighborhoodClient)
		if !ok {
			return nil, 0, false, fmt.Errorf("get_log_line_neighborhood is unavailable from this MCP client")
		}
		radius := max(1, min(100, toolIntArgument(request, "radius", 10)))
		result, err := client.GetLogLineNeighborhood(ctx, toolStringArgument(request, "event_id", ""), radius, boundedToolLimit(request, 50))
		if result == nil {
			return nil, 1, false, err
		}
		events := result.Events
		if maxScore, requested := e.requestMaxScore(request, todo); requested {
			events = filterEventsByMaxScore(events, maxScore)
		}
		return events, 1, false, err

	case "get_case_info":
		client, ok := e.mcpClient.(caseInfoClient)
		if !ok {
			return nil, 0, false, fmt.Errorf("get_case_info is unavailable from this MCP client")
		}
		_, err := client.GetCaseInfo(ctx)
		return nil, 1, false, err
	default:
		return nil, 0, false, fmt.Errorf("tool %q is not allow-listed", request.Tool)
	}
}

func (e *Engine) cacheEvent(event mcpclient.Event) {
	if event.EventID == "" {
		return
	}
	if e.eventCache == nil {
		e.eventCache = make(map[string]mcpclient.Event)
	}
	e.eventCache[event.EventID] = event
}

func scoreShadowChildPriority(event mcpclient.Event, relationship string, depth int) int {
	priority := -80 + depth*3
	normalized := strings.ToLower(relationship)
	weakContainer := hasOnlySharedContainerMatch(event.MatchTypes) || strings.Contains(normalized, "not sufficient")
	switch {
	case !weakContainer && (event.Direct || len(event.MatchTypes) > 0 || strings.Contains(normalized, "reference") || strings.Contains(normalized, "parent") || strings.Contains(normalized, "child")):
		priority -= 20
	case strings.Contains(normalized, "same underlying object") || strings.Contains(normalized, "same entity") || strings.Contains(normalized, "path"):
		priority -= 10
	}
	return priority
}

func groupedSeedPriority(event mcpclient.Event, groupOccurrences map[string]int) int {
	groupKey := eventGroupKey(event)
	occurrence := groupOccurrences[groupKey]
	groupOccurrences[groupKey] = occurrence + 1
	// Every distinct finding representative stays ahead of repeat rows, while
	// score still orders representatives and duplicate tiers.
	return priorityFromScore(event.Score) + occurrence*duplicateSeedPenalty
}

func priorityFromScore(score float64) int {
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	return int(100 - score)
}

func (e *Engine) getHighScoreSeeds(ctx context.Context, minScore, pageSize int) (*mcpclient.HighScoreEventsResult, error) {
	if client, ok := e.mcpClient.(paginatedHighScoreClient); ok {
		return client.GetHighScoreEventsUpTo(ctx, minScore, pageSize, highScoreSeedCap)
	}

	// Test doubles and older clients still get the safe single-call behavior.
	events, err := e.mcpClient.GetHighScoreEvents(ctx, minScore, highScoreSeedCap)
	if err != nil {
		return nil, err
	}
	return &mcpclient.HighScoreEventsResult{
		Events:  events,
		HasMore: len(events) >= highScoreSeedCap,
		Pages:   1,
	}, nil
}

// investigateEvent investigates a single event
func (e *Engine) investigateEvent(ctx context.Context, todo *TodoItem) error {
	eventID := todo.EventID
	if eventID == "" {
		return fmt.Errorf("no event ID in todo")
	}

	// Check if already processed
	if e.state.IsEventProcessed(eventID) {
		e.thinkingLog.AddWithContext(PhaseSkipping, "Already processed", "", eventID, todo.ID)
		return errTodoSkipped
	}

	// Get event details
	event, err := e.mcpClient.GetEvent(ctx, eventID)
	if err != nil {
		return fmt.Errorf("failed to get event: %w", err)
	}
	e.state.IncrementStat("mcp_calls")
	e.cacheEvent(*event)
	if humanDispositionBlocksAgent(event) {
		e.thinkingLog.AddWithContext(
			PhaseSkipping,
			"Human case disposition respected",
			fmt.Sprintf("Event is dismissed as %s; analysis and agent annotations are suppressed.", event.CaseDisposition.Reason),
			eventID,
			todo.ID,
		)
		e.state.MarkEventProcessed(eventID)
		return errTodoSkipped
	}
	annotationRevision := e.annotationRevision(event)

	// Check for pattern (repetitive work)
	patternEvent := Event{
		EventID:    event.EventID,
		ObjectType: event.ObjectType,
		TimeKind:   event.TimeKind,
		Title:      event.Title,
		Entity:     event.Entity,
		Score:      event.Score,
		RawObject:  parseRawObject(event.RawObject),
	}

	// A retry is another attempt at the same event, not another pattern
	// occurrence. Only track the event on its first processing attempt.
	if todo.Attempts == 0 {
		shouldSkip, skipReason := e.patternTracker.CheckAndTrack(patternEvent)
		if shouldSkip {
			e.thinkingLog.AddWithContext(PhaseSkipping,
				"Skipping repetitive pattern", skipReason, eventID, todo.ID)
			e.state.MarkEventProcessed(eventID)
			return errTodoSkipped
		}
	}

	// Gather progressively wider temporal neighborhoods plus linked/reference
	// evidence. Only ranked, bounded evidence is sent to the LLM below.
	contextEvents, contextGaps, err := e.collectInvestigationContext(ctx, event, todo)
	if err != nil {
		return err
	}

	goalData := make([]llm.GoalData, 0, len(e.state.Goals))
	for _, g := range e.state.Goals {
		goalData = append(goalData, llm.GoalData{
			ID:              g.ID,
			Description:     g.Description,
			SuccessCriteria: g.SuccessCriteria,
		})
	}
	seedEventID := todo.SeedEventID
	if seedEventID == "" {
		seedEventID = event.EventID
	}
	investigation := &llm.InvestigationContext{
		Mission:           e.state.Mission,
		Goals:             goalData,
		AnnotationContext: e.annotationContextMode(),
		SeedEventID:       seedEventID,
		ParentEventID:     todo.ParentEventID,
		Relationship:      todo.Relationship,
		CandidateFamily:   todo.CandidateFamily,
		RelationType:      todo.RelationType,
		EvidenceEventIDs:  append([]string(nil), todo.EvidenceEventIDs...),
		Depth:             todo.Depth,
		EvidenceGaps:      contextGaps,
	}
	if e.deterministicDiscoveryPolicy() != nil {
		investigation.DeterministicDiscovery = true
		if admission, eligible, _ := e.discoveryAnnotationAllowed(event); eligible {
			investigation.AnnotationEligible = true
			investigation.SeedEventID = admission.SeedEventID
			investigation.ParentEventID = admission.ParentEventID
			investigation.Relationship = admission.Relationship
			investigation.DiscoveryFamily = admission.Family
			investigation.RelationType = admission.RelationType
			investigation.EvidenceEventIDs = append([]string(nil), admission.EvidenceEventIDs...)
		}
	}
	if policy := e.scoreShadowPolicy(); policy != nil {
		investigation.ScoreShadow = true
		investigation.SeedMinScore = float64(policy.SeedMinScore)
		investigation.ChildMaxScore = float64(policy.ChildMaxScore)
	}
	// Convert, redact, deduplicate, and bound evidence before sending it to the
	// LLM. The investigation context is part of the bounded model input.
	eventData, contextData := e.buildLLMEvidence(event, contextEvents, investigation)
	contextData = e.ensureLineageEvidence(eventData, contextData, todo)
	contextData = e.noteOmittedContext(&eventData, contextEvents, contextData)
	e.redactLLMRequest(&eventData, contextData)

	// Analyze with LLM
	e.thinkingLog.AddWithContext(PhaseAnalyzing,
		fmt.Sprintf("Analyzing event with %d context events", len(contextData)),
		event.Title, eventID, todo.ID)

	if err := e.beginLLMCall(); err != nil {
		return err
	}
	analysis, err := e.llmClient.AnalyzeEvent(ctx, eventData, contextData)
	if err != nil {
		return fmt.Errorf("LLM analysis failed: %w", err)
	}
	if err := normalizeAnalysisVerdict(analysis); err != nil {
		return fmt.Errorf("LLM returned an invalid analysis: %w", err)
	}
	if err := validateAnalysis(analysis); err != nil {
		return fmt.Errorf("LLM returned an invalid analysis: %w", err)
	}
	e.state.IncrementStat("events_analyzed")

	e.thinkingLog.AddWithContext(PhaseAnalyzing,
		fmt.Sprintf("Analysis: %s (%s)", analysis.Summary, analysis.Severity),
		analysis.Reasoning, eventID, todo.ID)

	// Decide on actions
	if err := e.beginLLMCall(); err != nil {
		return err
	}
	actionPlan, err := e.llmClient.DecideActions(ctx, eventData, analysis, goalData)
	if err != nil {
		return fmt.Errorf("LLM action decision failed: %w", err)
	}
	if actionPlan == nil {
		return fmt.Errorf("LLM returned an empty action plan")
	}
	e.thinkingLog.AddWithContext(PhaseDeciding,
		fmt.Sprintf("Decided on %d actions", len(actionPlan.Actions)),
		actionPlan.Explanation, eventID, todo.ID)

	// Re-read immediately before applying mutations or expanding the branch.
	// If an analyst or another visible worker annotated the event while the
	// model was reasoning, retry so the next assessment sees that new context.
	freshEvent, err := e.mcpClient.GetEvent(ctx, eventID)
	if err != nil {
		return fmt.Errorf("failed to refresh event annotations before action: %w", err)
	}
	if freshEvent == nil {
		return fmt.Errorf("event disappeared while refreshing annotations")
	}
	e.state.IncrementStat("mcp_calls")
	e.cacheEvent(*freshEvent)
	if humanDispositionBlocksAgent(freshEvent) {
		e.thinkingLog.AddWithContext(
			PhaseSkipping,
			"Human case disposition respected",
			fmt.Sprintf("Event was dismissed as %s during analysis; proposed actions and follow-ups were discarded.", freshEvent.CaseDisposition.Reason),
			eventID,
			todo.ID,
		)
		e.state.MarkEventProcessed(eventID)
		return nil
	}
	if freshRevision := e.annotationRevision(freshEvent); freshRevision != annotationRevision {
		return fmt.Errorf("event annotations changed during analysis; retrying with fresh analyst context")
	}
	event = freshEvent
	assessmentOutcome, err := e.recordEventAssessment(ctx, eventID, todo, eventData.Investigation, analysis)
	if err != nil {
		return fmt.Errorf("persist AI assessment: %w", err)
	}
	isScoreShadowChild := e.scoreShadowPolicy() != nil && !e.isScoreShadowRootSeed(todo, event)
	if !isScoreShadowChild {
		// Validate the whole plan before anything is written: an invalid action
		// is dropped, so it can neither fail the todo after earlier actions were
		// applied nor make a retry ask the model again. Score-shadow children
		// keep their atomic gate, which rejects the whole bundle instead.
		var invalid []string
		actionPlan.Actions, invalid = splitInvalidActions(actionPlan.Actions, eventID)
		if len(invalid) > 0 {
			e.thinkingLog.AddWithContext(PhaseSkipping, "Invalid annotation actions dropped",
				strings.Join(invalid, "; "), eventID, todo.ID)
		}
	}
	var duplicateActions int
	actionPlan.Actions, duplicateActions = filterDuplicateAnnotationActions(actionPlan.Actions, freshEvent)
	if duplicateActions > 0 {
		e.thinkingLog.AddWithContext(
			PhaseSkipping,
			"Duplicate annotations skipped",
			fmt.Sprintf("%d proposed action(s) already exist on the event.", duplicateActions),
			eventID,
			todo.ID,
		)
	}
	// A same-run retry may need to finish mutations after an earlier transient
	// failure. The comment and atomic-bundle stores are idempotent for that run,
	// so retrying is safe even when an identical assessment writes no new row.
	// Cross-run corroboration remains silent.
	mayPublishNarrative := assessmentOutcome.MaterialChange || assessmentOutcome.SameRunRevision
	if !mayPublishNarrative {
		if isScoreShadowChild {
			// A score-shadow tag/comment pair is intentionally atomic. If the
			// structured conclusion is only corroboration, neither half should
			// be written again.
			duplicateActions += len(actionPlan.Actions)
			actionPlan.Actions = nil
		} else {
			var suppressed int
			actionPlan.Actions, suppressed = limitCommentActions(actionPlan.Actions, 0)
			duplicateActions += suppressed
		}
		if duplicateActions > 0 {
			e.thinkingLog.AddWithContext(
				PhaseSkipping,
				"Equivalent AI narrative skipped",
				"The structured verdict and confidence class did not materially change; existing AI narrative remains authoritative.",
				eventID,
				todo.ID,
			)
		}
	} else if !isScoreShadowChild {
		// The structured assessment is canonical. At most one supporting
		// comment may accompany a genuine first conclusion or decision change.
		var suppressed int
		actionPlan.Actions, suppressed = limitCommentActions(actionPlan.Actions, 1)
		if suppressed > 0 {
			e.thinkingLog.AddWithContext(
				PhaseSkipping,
				"Additional AI comments skipped",
				fmt.Sprintf("%d extra comment action(s) were suppressed for this assessment.", suppressed),
				eventID,
				todo.ID,
			)
		}
	}
	if len(actionPlan.Actions) > 0 {
		if allowed, skipReason := analysisMutationAllowed(analysis); !allowed {
			e.thinkingLog.AddWithContext(
				PhaseSkipping,
				"Annotations skipped",
				skipReason,
				eventID,
				todo.ID,
			)
			actionPlan.Actions = nil
		}
	}

	// Deterministic discovery is fail closed. A model cannot turn an arbitrary
	// high-score, context, or follow-up event into an annotation target by
	// copying lineage-looking fields into a todo. Only the engine registry can
	// authorize mutations, and the fully hydrated event must still match its
	// configured persistence family at this point.
	var admittedDiscovery discoveryAdmission
	if len(actionPlan.Actions) > 0 && e.deterministicDiscoveryPolicy() != nil {
		var allowed bool
		var skipReason string
		admittedDiscovery, allowed, skipReason = e.discoveryAnnotationAllowed(event)
		if !allowed {
			e.thinkingLog.AddWithContext(
				PhaseSkipping,
				"Persistence annotations skipped",
				skipReason,
				eventID,
				todo.ID,
			)
			actionPlan.Actions = nil
		}
	}

	// Bind every actual mutation to the exact run and engine-owned branch that
	// produced it. Setting client provenance is intentionally delayed until the
	// mutation gate above has succeeded.
	if len(actionPlan.Actions) > 0 {
		if client, ok := e.mcpClient.(annotationProvenanceClient); ok && e.state != nil && e.state.RunID != "" && e.state.ScenarioID != "" {
			provenance := mcpclient.AnnotationProvenance{
				RunID:      e.state.RunID,
				ScenarioID: e.state.ScenarioID,
				Reason:     strings.TrimSpace(analysis.Summary),
			}
			if e.deterministicDiscoveryPolicy() != nil {
				provenance.SeedEventID = admittedDiscovery.SeedEventID
				provenance.ParentEventID = admittedDiscovery.ParentEventID
				provenance.Relationship = admittedDiscovery.Relationship
				provenance.RelationType = admittedDiscovery.RelationType
				provenance.EvidenceEventIDs = append([]string(nil), admittedDiscovery.EvidenceEventIDs...)
				provenance.CandidateFamily = admittedDiscovery.Family
				provenance.Severity = strings.ToLower(strings.TrimSpace(analysis.Severity))
				provenance.Disposition = strings.ToLower(strings.TrimSpace(analysis.Disposition))
			} else {
				relationship := strings.TrimSpace(todo.Relationship)
				if relationship == "" {
					relationship = "seed event selected by scenario policy"
				}
				provenance.SeedEventID = seedEventID
				provenance.Relationship = relationship
			}
			client.SetAnnotationProvenance(provenance)
		}
	}

	// Score-shadow children use one fail-closed, atomic mutation path. The LLM's
	// structured claim must exactly match the engine-owned lineage proof, and a
	// tag plus factual comment are committed together or not at all.
	if len(actionPlan.Actions) == 0 {
		// Nothing to mutate.
	} else if isScoreShadowChild {
		bundle, allowed, skipReason := e.scoreShadowAnnotationBundleAllowed(todo, event, analysis, actionPlan)
		if !allowed {
			e.thinkingLog.AddWithContext(PhaseSkipping, "Score-shadow annotations skipped", skipReason, eventID, todo.ID)
		} else if err := e.applyScoreShadowAnnotationBundle(ctx, eventID, bundle); err != nil {
			if errors.Is(err, ErrLimitReached) {
				return err
			}
			return fmt.Errorf("apply atomic score-shadow annotations: %w", err)
		}
	} else {
		// Check the budget for the whole plan, so the action limit cannot stop
		// it between a tag and its comment.
		if !e.dryRun {
			if err := e.ensureActionBundleBudget(len(actionPlan.Actions)); err != nil {
				return err
			}
		}
		for _, action := range actionPlan.Actions {
			if err := e.executeAction(ctx, action, eventID); err != nil {
				if errors.Is(err, ErrLimitReached) {
					return err
				}
				return fmt.Errorf("apply %s annotation: %w", action.Type, err)
			}
		}
	}

	if e.scoreShadowAnalysisConcludesRoutine(todo, event, analysis, actionPlan) {
		e.thinkingLog.AddWithContext(PhaseSkipping, "Score-shadow branch expansion stopped",
			"The analysis explicitly concluded that the activity is benign, a false positive, routine, or expected normal activity.",
			eventID, todo.ID)
	} else {
		// Context remains read-only evidence until its exact event ID becomes a
		// primary todo. This preserves strict exact-event annotation validation.
		e.promoteContextEvents(todo, event, contextEvents, contextData, analysis, actionPlan)

		// Structured follow-up requests are executable work. Legacy string fields
		// remain useful as narrative, but only strings that parse as an allow-listed
		// request are admitted to the queue; they are never reduced to a generic
		// entity expansion.
		e.queueModelFollowUps(todo, event, analysis, actionPlan)
	}

	e.state.MarkEventProcessed(eventID)
	return nil
}

func (e *Engine) recordEventAssessment(
	ctx context.Context,
	eventID string,
	todo *TodoItem,
	investigation *llm.InvestigationContext,
	analysis *llm.Analysis,
) (AssessmentWriteOutcome, error) {
	if e.assessmentRecorder == nil || e.dryRun {
		// Preserve the previous action behavior in dry runs and in tests or
		// embeddings that deliberately have no durable assessment store.
		return AssessmentWriteOutcome{MaterialChange: true}, nil
	}
	if e.state == nil || e.scenario == nil {
		return AssessmentWriteOutcome{}, fmt.Errorf("investigation identity is unavailable")
	}

	evidenceCandidates := []string{eventID}
	if todo != nil {
		evidenceCandidates = append(
			evidenceCandidates,
			todo.SeedEventID,
			todo.ParentEventID,
		)
		evidenceCandidates = append(evidenceCandidates, todo.EvidenceEventIDs...)
	}
	if investigation != nil {
		evidenceCandidates = append(
			evidenceCandidates,
			investigation.SeedEventID,
			investigation.ParentEventID,
		)
		evidenceCandidates = append(evidenceCandidates, investigation.EvidenceEventIDs...)
	}
	// Evidence references are derived only from engine-owned investigation
	// state. The model may describe a correlation, but it must not be able to
	// persist invented event IDs in the durable assessment record.
	evidenceEventIDs := make([]string, 0, len(evidenceCandidates))
	seenEvidence := make(map[string]struct{}, len(evidenceCandidates))
	for _, candidate := range evidenceCandidates {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if _, duplicate := seenEvidence[candidate]; duplicate {
			continue
		}
		seenEvidence[candidate] = struct{}{}
		evidenceEventIDs = append(evidenceEventIDs, candidate)
	}

	telemetry := llm.TelemetryFor(e.llmClient)
	return e.assessmentRecorder(ctx, EventAssessment{
		EventID:          eventID,
		RunID:            e.state.RunID,
		ScenarioID:       e.state.ScenarioID,
		ScenarioVersion:  e.scenario.Version,
		Verdict:          analysis.Disposition,
		Confidence:       analysis.Confidence,
		Summary:          strings.TrimSpace(analysis.Summary),
		EvidenceEventIDs: evidenceEventIDs,
		Provider:         string(telemetry.Provider),
		Model:            telemetry.Model,
		WorkerVersion:    version.Version,
		SchemaVersion:    1,
		AssessedAt:       time.Now().UTC(),
	})
}

func (e *Engine) queueModelFollowUps(todo *TodoItem, event *mcpclient.Event, analysis *llm.Analysis, actionPlan *llm.ActionPlan) {
	if todo == nil || event == nil || analysis == nil || actionPlan == nil || todo.Depth >= e.limits.maxDepth {
		return
	}
	if e.deterministicDiscoveryPolicy() != nil {
		if _, admitted := e.discoveryAdmissionFor(event.EventID); !admitted {
			return
		}
	}
	if e.scoreShadowAnalysisConcludesRoutine(todo, event, analysis, actionPlan) {
		return
	}
	rootSeed := e.isScoreShadowRootSeed(todo, event)
	lowOrInfo := scoreShadowAnalysisIsLowOrInfo(analysis)
	if e.scoreShadowPolicy() != nil && lowOrInfo && !rootSeed && event.Score <= float64(e.scoreShadowPolicy().ChildMaxScore) {
		e.thinkingLog.AddWithContext(PhaseSkipping, "Score-shadow follow-ups suppressed",
			"Low/informational score-shadow children are terminal investigation pivots.", event.EventID, todo.ID)
		return
	}
	rootVerificationOnly := e.scoreShadowPolicy() != nil && lowOrInfo && rootSeed
	if e.shadowFollowUps == nil {
		e.shadowFollowUps = make(map[string]int)
	}
	requests := make([]llm.ToolRequest, 0, len(analysis.FollowUpRequests)+len(actionPlan.FollowUpRequests))
	requests = append(requests, analysis.FollowUpRequests...)
	requests = append(requests, actionPlan.FollowUpRequests...)
	// Every check below is deterministic, so a request that fails one is
	// rejected here instead of being queued and retried.
	var rejected []string
	for _, legacy := range append(append([]string(nil), analysis.RelatedFindings...), actionPlan.NextSteps...) {
		legacy = strings.TrimSpace(legacy)
		if !looksLikeToolRequest(legacy) {
			continue
		}
		parsed, err := parseToolRequestString(legacy)
		if err != nil {
			rejected = append(rejected, err.Error())
			continue
		}
		requests = append(requests, parsed)
	}

	queued := 0
	rejectedBroad := 0
	for requestIndex, request := range requests {
		if queued >= maxNextStepsPerEvent || (rootVerificationOnly && queued >= 1) {
			break
		}
		normalized, err := normalizeToolRequest(request, &TodoItem{ParentEventID: event.EventID})
		if err != nil {
			e.debugLog("Rejected model follow-up: %v", err)
			rejected = append(rejected, err.Error())
			continue
		}
		normalized = e.canonicalizeScoreShadowRequest(normalized, todo)
		if rootVerificationOnly {
			var narrow bool
			normalized, narrow = narrowScoreShadowVerification(normalized)
			if !narrow {
				rejectedBroad++
				continue
			}
		}
		seedEventID := todo.SeedEventID
		if seedEventID == "" {
			seedEventID = event.EventID
		}
		if rootVerificationOnly && e.shadowFollowUps[seedEventID] >= 1 {
			break
		}
		keyData, _ := json.Marshal(struct {
			Seed      string                 `json:"seed"`
			Tool      string                 `json:"tool"`
			Arguments map[string]interface{} `json:"arguments"`
		}{Seed: seedEventID, Tool: normalized.Tool, Arguments: normalized.Arguments})
		key := string(keyData)
		if e.queuedFollowUps == nil {
			e.queuedFollowUps = make(map[string]struct{})
		}
		if _, exists := e.queuedFollowUps[key]; exists {
			continue
		}
		if policy := e.scoreShadowPolicy(); policy != nil {
			cap := policy.MaxFollowUpsPerSeed
			if cap <= 0 {
				cap = max(maxNextStepsPerEvent, policy.MaxChildrenPerSeed)
			}
			if e.shadowFollowUps[seedEventID] >= cap {
				break
			}
		}

		relationship := strings.TrimSpace(normalized.Relationship)
		if relationship == "" {
			relationship = strings.TrimSpace(normalized.Rationale)
		}
		if relationship == "" {
			relationship = "follow-up via " + normalized.Tool
		}
		candidateFamily := todo.CandidateFamily
		if e.scoreShadowPolicy() != nil && !isVerifiedScoreShadowRelation(todo.RelationType) {
			// Query todos are not annotatable evidence. Still, do not let an
			// unverified parent carry a candidate-family admission token into its
			// results. Verified parents retain their configured family solely so
			// the engine can evaluate family-specific proof terms.
			candidateFamily = ""
		}
		followUp := TodoItem{
			Type:            "query",
			Description:     fmt.Sprintf("Execute %s follow-up: %s", normalized.Tool, normalized.Rationale),
			Priority:        e.scoreShadowFollowUpPriority(normalized, todo, requestIndex),
			Source:          "follow-up:" + event.EventID,
			Depth:           todo.Depth + 1,
			SeedEventID:     seedEventID,
			ParentEventID:   event.EventID,
			Relationship:    relationship,
			CandidateFamily: candidateFamily,
			Metadata: map[string]interface{}{
				"tool_request": normalized,
			},
		}
		if err := e.checkToolRequest(normalized, &followUp); err != nil {
			e.debugLog("Rejected model follow-up: %v", err)
			rejected = append(rejected, err.Error())
			continue
		}
		if e.addTodo(followUp) {
			e.queuedFollowUps[key] = struct{}{}
			if e.scoreShadowPolicy() != nil {
				e.shadowFollowUps[seedEventID]++
			}
			queued++
		}
	}
	if queued > 0 {
		e.thinkingLog.AddWithContext(PhasePlanning,
			fmt.Sprintf("Queued %d executable follow-up requests", queued),
			"Requests were validated against the read-only MCP allow-list.", event.EventID, todo.ID)
	}
	if len(rejected) > 0 {
		e.thinkingLog.AddWithContext(PhaseSkipping, "Invalid follow-up requests rejected",
			strings.Join(rejected, "; "), event.EventID, todo.ID)
	}
	if rejectedBroad > 0 {
		e.thinkingLog.AddWithContext(PhaseSkipping, "Broad score-shadow verification requests rejected",
			fmt.Sprintf("Rejected %d requests; a low/informational root may issue only one narrow search or source-log-neighborhood verification.", rejectedBroad),
			event.EventID, todo.ID)
	}
}

func (e *Engine) scoreShadowFollowUpPriority(request llm.ToolRequest, todo *TodoItem, requestIndex int) int {
	depth := 0
	if todo != nil {
		depth = todo.Depth
	}
	if e.scoreShadowPolicy() == nil {
		return -110 + depth*3
	}

	// Source-line and focused text pivots must run before broad relationship or
	// timeline expansions. Child slots are branch-global, so allowing a broad
	// query to fill them first can make a later exact path/command search vanish.
	rank := 6
	switch request.Tool {
	case "get_log_line_neighborhood":
		rank = 0
	case "search_events":
		rank = 1
	case "get_event":
		rank = 3
	case "find_related_events":
		rank = 4
	case "get_events_around_time":
		rank = 5
	}
	return -150 + rank*10 + min(requestIndex, 9) + depth*3
}

// canonicalizeScoreShadowRequest materializes branch defaults before request
// de-duplication. Without this, semantically identical searches such as an
// omitted include_untimed flag and an explicit true flag consume two query
// slots even though execution applies the same defaults to both.
func (e *Engine) canonicalizeScoreShadowRequest(request llm.ToolRequest, todo *TodoItem) llm.ToolRequest {
	policy := e.scoreShadowPolicy()
	if policy == nil || todo == nil || strings.TrimSpace(todo.SeedEventID) == "" {
		return request
	}
	if request.Arguments == nil {
		request.Arguments = make(map[string]interface{})
	}
	switch request.Tool {
	case "search_events":
		if _, present := request.Arguments["max_score"]; !present {
			request.Arguments["max_score"] = policy.ChildMaxScore
		}
		if _, present := request.Arguments["include_untimed"]; !present {
			request.Arguments["include_untimed"] = true
		}
	case "get_events_around_time", "find_related_events":
		if _, present := request.Arguments["max_score"]; !present {
			request.Arguments["max_score"] = policy.ChildMaxScore
		}
	}
	return request
}

func narrowScoreShadowVerification(request llm.ToolRequest) (llm.ToolRequest, bool) {
	switch request.Tool {
	case "search_events":
		query := strings.TrimSpace(toolStringArgument(request, "query", ""))
		if len(query) < 3 || query == "*" || query == "%" {
			return llm.ToolRequest{}, false
		}
		request.Arguments["limit"] = max(1, min(20, toolIntArgument(request, "limit", 20)))
		return request, true
	case "get_log_line_neighborhood":
		request.Arguments["radius"] = max(1, min(20, toolIntArgument(request, "radius", 10)))
		request.Arguments["limit"] = max(1, min(20, toolIntArgument(request, "limit", 20)))
		return request, true
	default:
		// This intentionally rejects broad temporal/related queries, direct event
		// lookups, case metadata, and new high-score seed searches.
		return llm.ToolRequest{}, false
	}
}

func looksLikeToolRequest(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	for tool := range allowedToolArguments {
		if strings.HasPrefix(value, tool+"(") {
			return true
		}
	}
	return false
}

// collectInvestigationContext expands a timed pivot through ±1, ±2, ±5 and
// ±10 minute windows, then merges reference/entity relationships. Raw
// candidates never exceed the MCP's 500-event safety bound; evidence.go applies
// the much smaller LLM/token cap only after relevance ranking.
//
// Every failed query is traced as an error and returned as an evidence gap, so
// the model is told which evidence is missing instead of reading its absence
// as a finding. When every query fails there is no neighborhood to assess and
// the error makes the todo retry.
func (e *Engine) collectInvestigationContext(ctx context.Context, event *mcpclient.Event, todo *TodoItem) ([]mcpclient.Event, []string, error) {
	if event == nil {
		return nil, nil, nil
	}

	queries := 0
	var gaps []string
	var firstErr error
	queryFailed := func(tool, evidence string, err error) {
		if firstErr == nil {
			firstErr = err
		}
		gaps = append(gaps, evidence+" could not be retrieved: "+truncateEvidenceText(err.Error()))
		if ctx.Err() != nil {
			// An interrupted run requeues the todo; nothing is missing yet.
			return
		}
		e.thinkingLog.AddStructured(ThinkingEntry{
			Phase: PhaseError, Kind: "context_query_error",
			Summary: "Context retrieval failed: " + evidence,
			Details: err.Error(), EventID: event.EventID, TodoID: todo.ID, ToolName: tool,
		})
	}

	byID := make(map[string]mcpclient.Event, maxContextCandidates)
	merge := func(events []mcpclient.Event) {
		for _, candidate := range events {
			if candidate.EventID == "" || candidate.EventID == event.EventID {
				continue
			}
			byID[candidate.EventID] = candidate
			e.cacheEvent(candidate)
		}
	}

	if eventHasUsableTimestamp(event) {
		for index, windowMinutes := range progressiveContextWindows {
			e.debugLog("Calling MCP GetEventsAroundTime (event_id=%s, window=%d, limit=%d)", event.EventID, windowMinutes, maxContextCandidates)
			temporal, err := e.getTemporalContext(ctx, event.EventID, windowMinutes, maxContextCandidates)
			e.state.IncrementStat("mcp_calls")
			queries++
			if err != nil {
				log.Warn().Err(err).Int("window_minutes", windowMinutes).Msg("Failed to expand temporal context")
				missing := fmt.Sprintf("temporal context within ±%d minutes", windowMinutes)
				if index > 0 {
					missing = fmt.Sprintf("temporal context beyond ±%d minutes", progressiveContextWindows[index-1])
				}
				queryFailed("get_events_around_time", missing, err)
				break
			}
			merge(temporal)
			e.thinkingLog.AddWithContext(PhaseQuerying,
				fmt.Sprintf("Expanded temporal context to ±%d minutes", windowMinutes),
				fmt.Sprintf("%d unique candidate events", len(byID)), event.EventID, todo.ID)
			if len(temporal) >= maxContextCandidates || len(byID) >= maxContextCandidates {
				e.thinkingLog.AddWithContext(PhaseQuerying, "Temporal expansion cap reached",
					fmt.Sprintf("Stopped expansion at ±%d minutes to keep the neighborhood at or below %d events", windowMinutes, maxContextCandidates),
					event.EventID, todo.ID)
				break
			}
		}
	} else if strings.EqualFold(strings.TrimSpace(event.ObjectType), "log line") {
		// Untimed source logs cannot participate in timeline queries. When the
		// MCP server supports it, retrieve a bounded neighborhood by shared
		// origin and line index instead.
		if client, ok := e.mcpClient.(logLineNeighborhoodClient); ok {
			result, err := client.GetLogLineNeighborhood(ctx, event.EventID, 20, 50)
			e.state.IncrementStat("mcp_calls")
			queries++
			if err != nil {
				log.Warn().Err(err).Msg("Failed to retrieve log-line neighborhood")
				queryFailed("get_log_line_neighborhood", "neighboring source log lines", err)
			} else if result != nil {
				merge(result.Events)
				e.thinkingLog.AddWithContext(PhaseQuerying,
					fmt.Sprintf("Retrieved %d neighboring source log lines", len(result.Events)),
					"Untimed evidence was correlated by shared origin and line distance.", event.EventID, todo.ID)
			}
		}
	}

	// Reference matches are returned first by the MCP client and also work for
	// untimed evidence, so always ask for linked context.
	relatedLimit := max(defaultContextEvents*5, 50)
	if relatedLimit > maxContextCandidates {
		relatedLimit = maxContextCandidates
	}
	related, err := e.mcpClient.FindRelatedEvents(ctx, event.EventID, "entity", relatedLimit)
	e.state.IncrementStat("mcp_calls")
	queries++
	if err != nil {
		log.Warn().Err(err).Msg("Failed to find linked context events")
		queryFailed("find_related_events", "linked and reference-related events", err)
	} else {
		merge(related)
	}

	// Keep the exact parent and root seed in the bounded candidate set. This is
	// lineage evidence, not a request for a larger raw context window.
	for _, lineageID := range []string{todo.ParentEventID, todo.SeedEventID} {
		if lineageID == "" || lineageID == event.EventID {
			continue
		}
		if cached, ok := e.eventCache[lineageID]; ok {
			merge([]mcpclient.Event{cached})
			continue
		}
		lineageEvent, getErr := e.mcpClient.GetEvent(ctx, lineageID)
		e.state.IncrementStat("mcp_calls")
		queries++
		if getErr != nil {
			log.Warn().Err(getErr).Str("lineage_event_id", lineageID).Msg("Failed to retrieve lineage event")
			queryFailed("get_event", "lineage event "+lineageID, getErr)
			continue
		}
		if lineageEvent != nil {
			merge([]mcpclient.Event{*lineageEvent})
		}
	}

	if queries > 0 && len(gaps) == queries {
		return nil, gaps, fmt.Errorf("all %d context queries failed: %w", queries, firstErr)
	}

	combined := make([]mcpclient.Event, 0, len(byID))
	for _, candidate := range byID {
		combined = append(combined, candidate)
	}
	combined = prioritizeContextEvents(event, combined)
	if len(combined) > maxContextCandidates {
		combined = combined[:maxContextCandidates]
	}
	return combined, gaps, nil
}

func (e *Engine) getTemporalContext(ctx context.Context, eventID string, windowMinutes, limit int) ([]mcpclient.Event, error) {
	if client, ok := e.mcpClient.(boundedTemporalClient); ok {
		return client.GetEventsAroundTimeWithLimit(ctx, eventID, windowMinutes, limit)
	}
	return e.mcpClient.GetEventsAroundTime(ctx, eventID, windowMinutes)
}

func eventHasUsableTimestamp(event *mcpclient.Event) bool {
	if event == nil || event.Timestamp.IsZero() {
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(event.TimeKind), "UNTIMED") &&
		!strings.EqualFold(strings.TrimSpace(event.TsPrecision), "none")
}

func (e *Engine) promoteContextEvents(todo *TodoItem, primary *mcpclient.Event, rawContext []mcpclient.Event, contextData []llm.EventData, analysis *llm.Analysis, actionPlan *llm.ActionPlan) {
	if todo == nil || primary == nil || todo.Depth >= e.limits.maxDepth || len(contextData) == 0 {
		return
	}
	if e.scoreShadowAnalysisConcludesRoutine(todo, primary, analysis, actionPlan) {
		return
	}

	rawByID := make(map[string]mcpclient.Event, len(rawContext))
	for _, event := range rawContext {
		rawByID[event.EventID] = event
	}
	candidates := make([]mcpclient.Event, 0, len(contextData))
	for _, data := range contextData {
		if event, ok := rawByID[data.EventID]; ok {
			candidates = append(candidates, event)
		}
	}

	modelDirections := make([]string, 0, len(actionPlan.NextSteps)+len(analysis.RelatedFindings))
	modelDirections = append(modelDirections, actionPlan.NextSteps...)
	modelDirections = append(modelDirections, analysis.RelatedFindings...)
	modelText := normalizeEvidenceKey(strings.Join(modelDirections, "\n"))

	promotionLimit := maxContextPromotions
	if policy := e.scoreShadowPolicy(); policy != nil {
		// Reserve roughly two thirds of each branch for focused tool results.
		// Generic context is collected before model-requested searches execute and
		// must not crowd exact path, command, or source-log matches out of the root
		// child budget.
		promotionLimit = (2*policy.MaxChildrenPerSeed + 2) / 3
		if promotionLimit <= 0 {
			promotionLimit = max(1, (2*defaultScoreShadowChildren+2)/3)
		}
	}
	promoted := 0
	seenGroups := make(map[string]bool)
	for pass := 0; pass < 3 && promoted < promotionLimit; pass++ {
		for _, candidate := range candidates {
			if promoted >= promotionLimit || e.state.IsEventProcessed(candidate.EventID) {
				continue
			}
			explicit := modelRequestsEvent(modelText, candidate)
			shadow := e.isScoreShadowCandidate(primary, &candidate)
			if (pass == 0 && !explicit) || (pass == 1 && (!shadow || explicit)) || (pass == 2 && (explicit || shadow)) {
				continue
			}
			if !explicit && !shadow && !deterministicallyRelevantContext(primary, &candidate) {
				continue
			}
			group := eventGroupKey(candidate)
			if !explicit && seenGroups[group] {
				continue
			}
			seenGroups[group] = true

			relationship := describeContextRelationship(primary, &candidate)
			priority := priorityFromScore(candidate.Score) + (todo.Depth+1)*5
			if explicit {
				// An exact model-requested event is the immediate next pivot,
				// regardless of its original detection score.
				priority = min(priority, max(0, todo.Priority-1))
			} else if shadow {
				priority = scoreShadowChildPriority(candidate, relationship, todo.Depth+1)
			} else if contextLinkStrength(primary, &candidate) >= 2 {
				// Strongly linked low-score evidence must not sit behind the
				// remaining global seed backlog until the LLM budget is gone.
				priority = min(priority, todo.Priority+1)
			}
			if e.queueContextInvestigation(candidate, priority, todo.Depth+1, primary.EventID, todo, relationship) {
				promoted++
			}
		}
	}
	if promoted > 0 {
		e.thinkingLog.AddWithContext(PhasePlanning,
			fmt.Sprintf("Promoted %d context events to investigation pivots", promoted),
			"Each promoted event must be analyzed as the primary event before it can be annotated.", primary.EventID, todo.ID)
	}
}

func scoreShadowDynamicCandidateFamily(relationType string) string {
	if !isVerifiedScoreShadowRelation(relationType) {
		return ""
	}
	return scoreShadowDynamicFamily
}

func (e *Engine) isScoreShadowRootSeed(todo *TodoItem, event *mcpclient.Event) bool {
	policy := e.scoreShadowPolicy()
	if policy == nil || e.state == nil || todo == nil || event == nil ||
		todo.Depth != 0 || strings.TrimSpace(todo.ParentEventID) != "" ||
		!(event.Score >= float64(policy.SeedMinScore)) {
		return false
	}
	eventID := strings.TrimSpace(event.EventID)
	return eventID != "" &&
		strings.EqualFold(strings.TrimSpace(todo.EventID), eventID) &&
		strings.EqualFold(strings.TrimSpace(todo.SeedEventID), eventID) &&
		e.state.IsScoreShadowRootSeedRegistered(eventID)
}

func scoreShadowAnalysisIsLowOrInfo(analysis *llm.Analysis) bool {
	if analysis == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(analysis.Severity)) {
	case "low", "info", "informational":
		return true
	default:
		return false
	}
}

func (e *Engine) scoreShadowAnalysisConcludesRoutine(todo *TodoItem, event *mcpclient.Event, analysis *llm.Analysis, actionPlans ...*llm.ActionPlan) bool {
	if e.scoreShadowPolicy() == nil || todo == nil || event == nil || analysis == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(analysis.Disposition)) {
	case "benign", "routine", "false_positive", "false-positive", "false positive":
		return true
	}
	parts := []string{
		analysis.Summary,
		analysis.Reasoning,
		analysis.SuggestedComment,
	}
	for _, actionPlan := range actionPlans {
		if actionPlan == nil {
			continue
		}
		parts = append(parts, actionPlan.Explanation)
		parts = append(parts, actionPlan.NextSteps...)
		for _, action := range actionPlan.Actions {
			if value, ok := action.Value.(string); ok {
				parts = append(parts, value)
			}
		}
	}
	text := strings.ToLower(strings.Join(parts, "\n"))
	text = strings.Join(strings.Fields(text), " ")
	for _, phrase := range []string{"benign", "false positive", "false-positive", "routine", "expected normal activity"} {
		if scoreShadowHasAffirmativeConclusion(text, phrase) {
			return true
		}
	}
	return false
}

func scoreShadowHasAffirmativeConclusion(text, phrase string) bool {
	for offset := 0; offset < len(text); {
		index := strings.Index(text[offset:], phrase)
		if index < 0 {
			return false
		}
		index += offset
		end := index + len(phrase)
		if (index > 0 && scoreShadowWordCharacter(text[index-1])) || (end < len(text) && scoreShadowWordCharacter(text[end])) {
			offset = end
			continue
		}
		prefixStart := max(0, index-160)
		prefix := strings.TrimSpace(text[prefixStart:index])
		if boundary := strings.LastIndexAny(prefix, ".;!?"); boundary >= 0 {
			prefix = strings.TrimSpace(prefix[boundary+1:])
		}
		negated := scoreShadowConclusionIsUncertain(prefix)
		for _, ending := range []string{
			"not", "not a", "not likely", "is not", "isn't", "isnt", "cannot be", "can't be", "cant be",
			"could be", "may be", "might be", "possibly", "whether", "rule out", "ruled out as", "cannot rule out",
			"could not rule out", "can't rule out", "cant rule out", "not proven", "not established",
			"deviates from", "deviation from", "not consistent with", "inconsistent with", "unlike",
		} {
			if strings.HasSuffix(prefix, ending) {
				negated = true
				break
			}
		}
		if !negated {
			return true
		}
		offset = end
	}
	return false
}

func scoreShadowConclusionIsUncertain(prefix string) bool {
	prefix = strings.ToLower(strings.Join(strings.Fields(prefix), " "))
	for _, marker := range []string{
		"insufficient evidence", "not enough evidence", "lack of evidence", "without evidence",
		"cannot conclude", "can't conclude", "cant conclude", "unable to conclude",
		"cannot determine", "can't determine", "cant determine", "unable to determine",
		"unclear whether", "uncertain whether", "no evidence that", "no indication that",
		"does not establish", "doesn't establish", "doesnt establish", "not necessarily",
	} {
		if strings.Contains(prefix, marker) {
			return true
		}
	}
	return false
}

func scoreShadowWordCharacter(value byte) bool {
	return (value >= 'a' && value <= 'z') || (value >= '0' && value <= '9') || value == '_' || value == '-'
}

func (e *Engine) isScoreShadowCandidate(primary, candidate *mcpclient.Event) bool {
	policy := e.scoreShadowPolicy()
	if policy == nil || primary == nil || candidate == nil || candidate.Score < 0 || candidate.Score > float64(policy.ChildMaxScore) {
		return false
	}
	if strength := contextLinkStrength(primary, candidate); strength >= 2 {
		return true
	}
	if candidate.LineDistance != 0 || len(candidate.SharedOriginIDs) > 0 {
		return true
	}
	// Temporal proximity keeps a candidate in the LLM's read-only context, but
	// is not by itself enough to promote that event into an annotatable pivot.
	// Exact model requests and stronger deterministic relationships are handled
	// separately by promoteContextEvents.
	return false
}

func weakScoreShadowLineageReason(relationship string) string {
	normalized := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(relationship)), " "))
	if normalized == "" {
		return "the relationship is empty"
	}

	for _, phrase := range []string{
		"requires verification",
		"requires validation",
		"needs verification",
		"not verified",
		"not sufficient",
	} {
		if strings.Contains(normalized, phrase) {
			return fmt.Sprintf("the relationship says %q", phrase)
		}
	}
	for _, word := range []string{"temporal", "potential", "potentially", "possible", "possibly", "unverified"} {
		if scoreShadowLineageContainsWord(normalized, word) {
			return fmt.Sprintf("the relationship uses speculative term %q", word)
		}
	}
	if normalized == "related context" || strings.Contains(normalized, "generic related context") ||
		strings.HasPrefix(normalized, "related context discovered") ||
		normalized == "entity/reference expansion" ||
		strings.HasPrefix(normalized, "follow-up via ") {
		return "the relationship is generic related context"
	}
	return ""
}

func scoreShadowLineageContainsWord(value, want string) bool {
	for _, word := range strings.FieldsFunc(value, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	}) {
		if word == want {
			return true
		}
	}
	return false
}

func describeContextRelationship(primary, candidate *mcpclient.Event) string {
	if candidate == nil || primary == nil {
		return "related context"
	}
	sameScope := sameCompositeEvidenceScope(primary, candidate)
	if sameScope && (candidate.LineDistance != 0 || len(candidate.SharedOriginIDs) > 0) {
		return fmt.Sprintf("same source log, line distance %d from parent event %s", candidate.LineDistance, primary.EventID)
	}
	if candidate.Direct && (sameScope || len(candidate.MatchTypes) == 0 || hasExplicitReferenceMatch(candidate.MatchTypes)) {
		return "direct/reference relationship to parent event " + primary.EventID
	}
	if len(candidate.MatchTypes) > 0 && !hasOnlySharedContainerMatch(candidate.MatchTypes) &&
		(sameScope || hasExplicitReferenceMatch(candidate.MatchTypes)) {
		return "direct/reference relationship to parent event " + primary.EventID
	}
	if !sameScope {
		return "shared characteristic across different source scans; not sufficient to establish a forensic relationship"
	}
	if hasOnlySharedContainerMatch(candidate.MatchTypes) {
		return "shared evidence-container reference with parent event " + primary.EventID + "; not sufficient to establish a factual relationship"
	}
	if primary.ObjectID != "" && strings.EqualFold(primary.ObjectID, candidate.ObjectID) {
		return "same underlying object as parent event " + primary.EventID
	}
	if entitiesMatchSpecifically(primary, candidate) {
		return "same entity as parent event " + primary.EventID
	}
	if distance := contextTimeDistance(primary, candidate); distance <= temporalProximityWindow {
		return fmt.Sprintf("temporal candidate within %s of parent event %s; relationship requires verification", distance.Round(time.Second), primary.EventID)
	}
	return "related context discovered from parent event " + primary.EventID
}

func (e *Engine) queueContextInvestigation(event mcpclient.Event, priority, depth int, sourceEventID string, parentTodo *TodoItem, relationship string) bool {
	if depth > e.limits.maxDepth || e.state.IsEventProcessed(event.EventID) {
		return false
	}
	source := "context:" + sourceEventID
	seedEventID := sourceEventID
	if parentTodo != nil && parentTodo.SeedEventID != "" {
		seedEventID = parentTodo.SeedEventID
	}
	candidateFamily := ""
	discoveryFamily := ""
	relationType := ""
	var evidenceEventIDs []string
	var discoveryProof discoveryAdmission
	if parentTodo != nil {
		if e.scoreShadowPolicy() == nil && e.deterministicDiscoveryPolicy() == nil {
			candidateFamily = parentTodo.CandidateFamily
		}
		if parent, ok := e.eventCache[sourceEventID]; ok && e.scoreShadowPolicy() != nil {
			parentCopy := parent
			proof := e.scoreShadowProofForCandidate(parentTodo, &parentCopy, &event)
			if proof.Relationship != "" {
				seedEventID = proof.SeedEventID
				relationship = proof.Relationship
				relationType = proof.RelationType
				evidenceEventIDs = proof.EvidenceEventIDs
				candidateFamily = scoreShadowDynamicCandidateFamily(proof.RelationType)
			}
		}
	}
	if e.deterministicDiscoveryPolicy() != nil {
		parent, ok := e.eventCache[sourceEventID]
		if !ok {
			return false
		}
		parentCopy := parent
		var admitted bool
		discoveryProof, admitted = e.buildDeterministicDiscoveryDescendantAdmission(&parentCopy, &event)
		if !admitted {
			return false
		}
		seedEventID = discoveryProof.SeedEventID
		relationship = discoveryProof.Relationship
		discoveryFamily = discoveryProof.Family
		relationType = discoveryProof.RelationType
		evidenceEventIDs = append([]string(nil), discoveryProof.EvidenceEventIDs...)
	}
	item := TodoItem{
		Type:             "investigate",
		Description:      fmt.Sprintf("Investigate related context: %s (score: %g)", event.Title, event.Score),
		Priority:         priority,
		Depth:            depth,
		Source:           source,
		EventID:          event.EventID,
		SeedEventID:      seedEventID,
		ParentEventID:    sourceEventID,
		Relationship:     relationship,
		CandidateFamily:  candidateFamily,
		DiscoveryFamily:  discoveryFamily,
		RelationType:     relationType,
		EvidenceEventIDs: evidenceEventIDs,
	}
	if e.deterministicDiscoveryPolicy() != nil {
		if queued := e.state.GetQueuedEvent(event.EventID); queued != nil {
			if _, admitted := e.discoveryAdmissionFor(event.EventID); !admitted {
				return false
			}
			return e.promoteQueuedEventPriority(queued, priority, source)
		}
		if !e.addTodo(item) {
			return false
		}
		e.storeDiscoveryAdmission(event.EventID, discoveryProof)
		return true
	}
	if queued := e.state.GetQueuedEvent(event.EventID); queued != nil {
		// A globally queued root finding must remain rooted in itself even when it
		// appears in another seed's context. It may still move forward in the queue.
		if queued.SeedEventID != "" && queued.SeedEventID == queued.EventID {
			return e.promoteQueuedEventPriority(queued, priority, source)
		}
		if !scoreShadowLineagePromotionIsStronger(queued, item) {
			return e.promoteQueuedEventPriority(queued, priority, source)
		}

		reserved := false
		if queued.SeedEventID != seedEventID {
			var allowed bool
			reserved, allowed = e.reserveScoreShadowChild(item)
			if !allowed {
				return e.promoteQueuedEventPriority(queued, priority, source)
			}
		}
		if e.state.PromoteQueuedEventWithProof(
			event.EventID, priority, depth, source, seedEventID, sourceEventID,
			relationship, candidateFamily, relationType, evidenceEventIDs,
		) {
			if queued.SeedEventID != "" && queued.SeedEventID != seedEventID {
				e.releaseScoreShadowChild(queued.SeedEventID, event.EventID)
			}
			return true
		}
		if reserved {
			e.releaseScoreShadowChild(seedEventID, event.EventID)
		}
		return e.promoteQueuedEventPriority(queued, priority, source)
	}
	return e.addTodo(item)
}

func (e *Engine) promoteQueuedEventPriority(queued *TodoItem, priority int, source string) bool {
	// Deterministically harvested candidates own the negative priority band and
	// must all be assessed before global root seeds. A root can also appear in a
	// harvested candidate's context; do not let that incidental context match
	// move the already queued root into the harvest band.
	if e.scoreShadowPolicy() != nil && queued != nil &&
		strings.EqualFold(strings.TrimSpace(queued.SeedEventID), strings.TrimSpace(queued.EventID)) &&
		e.state.IsScoreShadowRootSeedRegistered(queued.EventID) {
		priority = max(priority, scoreShadowRootPriorityFloor)
	}
	if queued == nil || priority >= queued.Priority {
		return false
	}
	// Depth describes the retained proof path and must not be shortened by a
	// weaker lineage. Only the queue ordering changes here.
	return e.state.PromoteQueuedEvent(queued.EventID, priority, queued.Depth, source)
}

func scoreShadowLineagePromotionIsStronger(queued *TodoItem, candidate TodoItem) bool {
	if queued == nil {
		return true
	}
	queuedVerified := isVerifiedScoreShadowRelation(queued.RelationType)
	candidateVerified := isVerifiedScoreShadowRelation(candidate.RelationType)
	if candidateVerified != queuedVerified {
		return candidateVerified
	}
	if scoreShadowRelationStrength(candidate.RelationType) != scoreShadowRelationStrength(queued.RelationType) {
		return scoreShadowRelationStrength(candidate.RelationType) > scoreShadowRelationStrength(queued.RelationType)
	}
	queuedRelation := strings.ToLower(strings.TrimSpace(queued.RelationType))
	candidateRelation := strings.ToLower(strings.TrimSpace(candidate.RelationType))
	if queuedRelation == "" || candidateRelation != queuedRelation {
		return false
	}
	return scoreShadowEvidenceStrictlyMoreComplete(candidate.EvidenceEventIDs, queued.EvidenceEventIDs) ||
		weakScoreShadowLineageReason(queued.Relationship) != "" &&
			weakScoreShadowLineageReason(candidate.Relationship) == ""
}

func scoreShadowEvidenceStrictlyMoreComplete(candidate, queued []string) bool {
	candidateSet := make(map[string]struct{}, len(candidate))
	for _, eventID := range candidate {
		if eventID = strings.ToLower(strings.TrimSpace(eventID)); eventID != "" {
			candidateSet[eventID] = struct{}{}
		}
	}
	queuedSet := make(map[string]struct{}, len(queued))
	for _, eventID := range queued {
		if eventID = strings.ToLower(strings.TrimSpace(eventID)); eventID != "" {
			queuedSet[eventID] = struct{}{}
		}
	}
	if len(candidateSet) <= len(queuedSet) {
		return false
	}
	for eventID := range queuedSet {
		if _, present := candidateSet[eventID]; !present {
			return false
		}
	}
	return true
}

func scoreShadowRelationStrength(relationType string) int {
	switch strings.ToLower(strings.TrimSpace(relationType)) {
	case scoreShadowRelationDirectReference:
		return 7
	case scoreShadowRelationSameObject:
		return 6
	case scoreShadowRelationSameSourceLog:
		return 5
	case scoreShadowRelationSharedArtifact:
		return 4
	case scoreShadowRelationSameEntity:
		return 3
	case scoreShadowRelationToolArtifact:
		return 2
	case scoreShadowRelationTemporal:
		return -1
	default:
		return 0
	}
}

func deterministicallyRelevantContext(primary, candidate *mcpclient.Event) bool {
	linkStrength := contextLinkStrength(primary, candidate)
	return candidate.Score >= 70 || linkStrength >= 3 || (linkStrength >= 2 && candidate.Score >= 40)
}

func modelRequestsEvent(modelText string, event mcpclient.Event) bool {
	if modelText == "" {
		return false
	}
	for _, value := range []string{event.EventID, event.Title, contextEntityLeaf(event.Entity)} {
		normalized := normalizeEvidenceKey(value)
		if len(normalized) >= 4 && strings.Contains(modelText, normalized) {
			return true
		}
	}
	return false
}

func contextEntityLeaf(entity string) string {
	normalized := normalizeEvidenceKey(entity)
	if index := strings.LastIndex(normalized, "/"); index >= 0 {
		return normalized[index+1:]
	}
	return normalized
}

// expandContext expands context around an investigation
func (e *Engine) expandContext(ctx context.Context, todo *TodoItem) error {
	e.thinkingLog.AddWithContext(PhaseQuerying, "Expanding context", todo.Description, "", todo.ID)

	// If we have an event ID, get related events
	if todo.Source != "" && todo.Source != "mission" && todo.Source != "query" {
		relatedLimit := max(defaultContextEvents*5, 50)
		related, err := e.mcpClient.FindRelatedEvents(ctx, todo.Source, "entity", relatedLimit)
		if err != nil {
			log.Warn().Err(err).Msg("Failed to find related events")
		} else {
			e.state.IncrementStat("mcp_calls")
			groupOccurrences := make(map[string]int)
			for _, event := range related {
				group := eventGroupKey(event)
				occurrence := groupOccurrences[group]
				groupOccurrences[group] = occurrence + 1
				priority := priorityFromScore(event.Score) + 20 + occurrence*duplicateSeedPenalty
				e.queueContextInvestigation(event, priority, todo.Depth, todo.Source, todo, "entity/reference expansion")
			}
		}
	}

	return nil
}

// executeAction executes a single action
func (e *Engine) executeAction(ctx context.Context, action llm.Action, defaultEventID string) error {
	normalized, err := normalizeAction(action, defaultEventID)
	if err != nil {
		return err
	}
	action = normalized
	eventID := defaultEventID

	// Convert value to string for logging
	valueStr := fmt.Sprintf("%v", action.Value)
	e.thinkingLog.AddWithContext(PhaseActing,
		fmt.Sprintf("Applying %s: %s", action.Type, valueStr),
		"", eventID, "")

	if e.dryRun {
		e.debugLog("Dry run: skipping %s action for event %s", action.Type, eventID)
		return nil
	}
	if err := e.ensureActionBudget(); err != nil {
		return err
	}

	err = nil
	switch action.Type {
	case "tag":
		// Value must be a string for tags
		tagValue, ok := action.Value.(string)
		if !ok {
			return fmt.Errorf("tag action requires string value, got %T", action.Value)
		}
		err = e.mcpClient.AddTag(ctx, eventID, tagValue, "agent")
		if err == nil {
			e.state.IncrementStat("tags_applied")
		}
	case "comment":
		// Value must be a string for comments
		commentValue, ok := action.Value.(string)
		if !ok {
			return fmt.Errorf("comment action requires string value, got %T", action.Value)
		}
		err = e.mcpClient.AddComment(ctx, eventID, commentValue)
		if errors.Is(err, mcpclient.ErrAnnotationNotApplied) {
			// An earlier attempt of this run already commented on the event.
			// That comment stands; this one is neither added nor a failure.
			e.thinkingLog.AddWithContext(PhaseSkipping, "Comment not added", err.Error(), eventID, "")
			err = nil
		} else if err == nil {
			e.state.IncrementStat("comments_added")
		}
	case "bookmark":
		// Value can be bool or string "true"/"false", but we always set to true for bookmark actions
		// (the LLM might send true/false, but we interpret bookmark action as "set bookmark")
		err = e.mcpClient.SetBookmark(ctx, eventID, true)
		if err == nil {
			e.state.IncrementStat("bookmarks_set")
		}
	default:
		return fmt.Errorf("unknown action type: %s", action.Type)
	}

	if err == nil {
		e.state.IncrementStat("mcp_calls")
	}

	return err
}

// generateSummary generates a final summary
func (e *Engine) generateSummary() {
	stats := e.state.GetStats()
	e.thinkingLog.Add(PhaseComplete, "Investigation Summary",
		fmt.Sprintf("Events analyzed: %d, Tags applied: %d, Comments: %d, Patterns skipped: %d, Todos failed: %d",
			stats.EventsAnalyzed, stats.TagsApplied, stats.CommentsAdded, stats.TodosSkipped, stats.TodosFailed))
}

// checkControlPoint checks for pause/stop signals
func (e *Engine) checkControlPoint(ctx context.Context) error {
	for {
		// The state and the channel that ends the current pause are read
		// together: a Resume that lands before the select below has already
		// closed that channel, so it cannot be missed.
		e.control.mu.RLock()
		state, resumed := e.control.state, e.control.resumed
		e.control.mu.RUnlock()

		switch state {
		case StatePaused:
			e.thinkingLog.Add(PhasePaused, "Agent paused", "Waiting for resume...")
			select {
			case <-resumed:
				e.thinkingLog.Add(PhaseResumed, "Agent resumed", "Continuing investigation...")
				continue // Resume has moved the state on; evaluate it again
			case <-e.control.stopCh:
				return ErrStopped
			case <-ctx.Done():
				return ctx.Err()
			}
		case StateStopping, StateStopped:
			return ErrStopped
		}

		// Also check for stop signal without blocking
		select {
		case <-e.control.stopCh:
			return ErrStopped
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
}

// checkLimits checks if any limits have been reached
func (e *Engine) checkLimits() error {
	stats := e.state.GetStats()

	if stats.LLMCalls >= e.limits.maxLLMCalls {
		return fmt.Errorf("%w: max LLM calls (%d)", ErrLimitReached, e.limits.maxLLMCalls)
	}

	actions := stats.TagsApplied + stats.CommentsAdded + stats.BookmarksSet
	if actions >= e.limits.maxActions {
		return fmt.Errorf("%w: max actions (%d)", ErrLimitReached, e.limits.maxActions)
	}

	if stats.TodosProcessed >= e.limits.maxTodos {
		return fmt.Errorf("%w: max todos (%d)", ErrLimitReached, e.limits.maxTodos)
	}

	if e.stepsTaken >= e.limits.maxSteps {
		return fmt.Errorf("%w: scenario max steps (%d)", ErrLimitReached, e.limits.maxSteps)
	}

	return nil
}

func (e *Engine) beginLLMCall() error {
	if e.state.GetStats().LLMCalls >= e.limits.maxLLMCalls {
		return fmt.Errorf("%w: max LLM calls (%d)", ErrLimitReached, e.limits.maxLLMCalls)
	}
	e.state.IncrementStat("llm_calls")
	return nil
}

func (e *Engine) ensureActionBudget() error {
	stats := e.state.GetStats()
	actions := stats.TagsApplied + stats.CommentsAdded + stats.BookmarksSet
	if actions >= e.limits.maxActions {
		return fmt.Errorf("%w: max actions (%d)", ErrLimitReached, e.limits.maxActions)
	}
	return nil
}

func (e *Engine) addTodo(todo TodoItem) bool {
	if todo.Depth < 0 {
		todo.Depth = 0
	}
	if todo.Depth > e.limits.maxDepth {
		e.debugLog("Skipping todo beyond max depth: depth=%d max=%d description=%s", todo.Depth, e.limits.maxDepth, todo.Description)
		return false
	}
	reserved, allowed := e.reserveScoreShadowChild(todo)
	if !allowed {
		e.debugLog("Skipping score-shadow child beyond per-seed budget: seed=%s event=%s", todo.SeedEventID, todo.EventID)
		return false
	}
	added := e.state.AddTodoWithLimit(todo, e.limits.maxTodos)
	if !added && reserved {
		e.releaseScoreShadowChild(todo.SeedEventID, todo.EventID)
	}
	return added
}

// scoreShadowChildCap is the number of children one seed may receive.
func scoreShadowChildCap(policy *scenario.ScoreShadowConfig) int {
	if policy.MaxChildrenPerSeed > 0 {
		return policy.MaxChildrenPerSeed
	}
	return defaultScoreShadowChildren
}

func (e *Engine) reserveScoreShadowChild(todo TodoItem) (reserved, allowed bool) {
	policy := e.scoreShadowPolicy()
	if policy == nil || todo.EventID == "" || todo.SeedEventID == "" || todo.EventID == todo.SeedEventID ||
		(todo.Type != "investigate" && todo.Type != "event") {
		return false, true
	}
	cap := scoreShadowChildCap(policy)
	if e.shadowChildren == nil {
		e.shadowChildren = make(map[string]map[string]struct{})
	}
	children := e.shadowChildren[todo.SeedEventID]
	if children == nil {
		children = make(map[string]struct{})
		e.shadowChildren[todo.SeedEventID] = children
	}
	if _, exists := children[todo.EventID]; exists {
		return false, true
	}
	if len(children) >= cap {
		return false, false
	}
	children[todo.EventID] = struct{}{}
	return true, true
}

func (e *Engine) releaseScoreShadowChild(seedEventID, eventID string) {
	if children := e.shadowChildren[seedEventID]; children != nil {
		delete(children, eventID)
		if len(children) == 0 {
			delete(e.shadowChildren, seedEventID)
		}
	}
}

// Control methods

// Pause pauses the engine after the current step
func (e *Engine) Pause() error {
	e.control.mu.Lock()
	if state := e.control.state; state != StateRunning {
		e.control.mu.Unlock()
		return fmt.Errorf("cannot pause: engine is %s", state)
	}
	e.control.state = StatePaused
	e.control.resumed = make(chan struct{})
	e.control.mu.Unlock()

	e.notifyStateChange(StatePaused)
	return nil
}

// Resume resumes a paused engine. The state changes immediately: an engine
// that has not reached its control point yet never pauses, and one that is
// parked there is released.
func (e *Engine) Resume() error {
	e.control.mu.Lock()
	if state := e.control.state; state != StatePaused {
		e.control.mu.Unlock()
		return fmt.Errorf("cannot resume: engine is %s", state)
	}
	e.control.state = StateRunning
	close(e.control.resumed)
	e.control.mu.Unlock()

	e.notifyStateChange(StateRunning)
	return nil
}

// Stop stops the engine gracefully
func (e *Engine) Stop() error {
	e.control.mu.Lock()
	if state := e.control.state; state == StateStopping || state == StateStopped || state == StateComplete {
		e.control.mu.Unlock()
		return nil
	}
	e.control.state = StateStopping
	e.control.stopOnce.Do(func() { close(e.control.stopCh) })
	e.control.mu.Unlock()

	e.notifyStateChange(StateStopping)
	return nil
}

// GetControlState returns the current control state
func (e *Engine) GetControlState() ControlState {
	return e.getControlState()
}

func (e *Engine) getControlState() ControlState {
	e.control.mu.RLock()
	defer e.control.mu.RUnlock()
	return e.control.state
}

func (e *Engine) setControlState(state ControlState) {
	e.control.mu.Lock()
	e.control.state = state
	e.control.mu.Unlock()

	e.notifyStateChange(state)
}

// notifyStateChange reports a state change to the registered callback. It runs
// on the goroutine that made the change (the engine's for Run, the caller's for
// Pause, Resume and Stop) and must not be called with the control lock held.
func (e *Engine) notifyStateChange(state ControlState) {
	e.control.mu.RLock()
	onStateChange := e.onStateChange
	e.control.mu.RUnlock()

	if onStateChange != nil {
		onStateChange(state)
	}
}

// GetState returns the current investigation state, or nil before Run has
// created it. It is safe to call from any goroutine.
func (e *Engine) GetState() *InvestigationState {
	e.control.mu.RLock()
	defer e.control.mu.RUnlock()
	return e.state
}

// GetLLMTelemetry returns the provider client's cumulative transport and token
// accounting. It is available before Run initializes investigation state so a
// worker can persist the effective provider and model immediately.
func (e *Engine) GetLLMTelemetry() llm.ClientTelemetry {
	return llm.TelemetryFor(e.llmClient)
}

// GetThinkingLog returns the thinking log
func (e *Engine) GetThinkingLog() *ThinkingLog {
	return e.thinkingLog
}

// GetProgress returns the current todo progress
func (e *Engine) GetProgress() TodoProgress {
	state := e.GetState()
	if state == nil {
		return TodoProgress{}
	}
	return state.GetProgress()
}

// CompletionReason explains why a successful Run stopped early. An empty
// string means the queue completed normally.
func (e *Engine) CompletionReason() string {
	return e.completionReason
}

// LimitReached reports whether Run completed partially at a configured bound.
func (e *Engine) LimitReached() bool {
	return e.limitReached
}

// HasIncompleteWork reports whether a run retained pending work or exhausted
// retries for one or more todos. Callers can use this after Run returns nil to
// distinguish a fully completed investigation from a partial result.
func (e *Engine) HasIncompleteWork() bool {
	state := e.GetState()
	return state != nil && state.HasIncompleteWork()
}

// SetOnStateChange sets the state change callback
func (e *Engine) SetOnStateChange(fn func(ControlState)) {
	e.control.mu.Lock()
	e.onStateChange = fn
	e.control.mu.Unlock()
}

// SetOnProgress sets the progress callback
func (e *Engine) SetOnProgress(fn func(TodoProgress)) {
	e.onProgress = fn
}

// parseRawObject parses a JSON string into a map
func parseRawObject(raw string) map[string]interface{} {
	if raw == "" || raw == "null" {
		return nil
	}
	var result map[string]interface{}
	if err := decodeRawEvidence(raw, &result); err != nil {
		return nil
	}
	return result
}
