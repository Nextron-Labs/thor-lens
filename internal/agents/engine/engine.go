package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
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
	ErrPaused       = errors.New("engine paused")
	ErrLimitReached = errors.New("limit reached")
	errTodoSkipped  = errors.New("todo skipped")
)

const (
	highScoreSeedCap         = 500
	defaultHighScorePageSize = 100
	duplicateSeedPenalty     = 101
	maxContextCandidates     = 500
	maxContextPromotions     = 5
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

type boundedTemporalClient interface {
	GetEventsAroundTimeWithLimit(context.Context, string, int, int) ([]mcpclient.Event, error)
}

// Engine orchestrates the investigation process
type Engine struct {
	// Core components
	mcpClient      forensicClient
	llmClient      llm.Client
	state          *InvestigationState
	patternTracker *PatternTracker
	thinkingLog    *ThinkingLog
	config         *config.Config
	scenario       *scenario.Scenario
	dryRun         bool

	// Debug logging
	debugMode   bool
	debugLogger zerolog.Logger
	debugFile   *os.File
	runID       string

	// Control
	control struct {
		state    ControlState
		pauseCh  chan struct{}
		resumeCh chan struct{}
		stopCh   chan struct{}
		mu       sync.RWMutex
	}

	// Limits
	limits struct {
		maxRuntime       time.Duration
		maxLLMCalls      int
		maxActions       int
		maxTodos         int
		maxSteps         int
		maxDepth         int
		patternThreshold int
	}
	completionReason string
	limitReached     bool
	stepsTaken       int

	// Callbacks for status updates
	onStateChange func(state ControlState)
	onProgress    func(progress TodoProgress)
}

// EngineConfig holds configuration for the engine
type EngineConfig struct {
	MCPServerURL     string
	LLMProvider      llm.Provider
	LLMConfig        llm.ProviderConfig
	AgentConfig      *config.Config
	DebugMode        bool
	MaxRuntime       time.Duration
	MaxLLMCalls      int
	MaxActions       int
	MaxTodos         int
	MaxSteps         int
	MaxDepth         int
	PatternThreshold int
	DryRun           bool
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
		cfg.MaxRuntime = 30 * time.Minute
	}
	if cfg.MaxLLMCalls <= 0 {
		cfg.MaxLLMCalls = 100
	}
	if cfg.MaxActions <= 0 {
		cfg.MaxActions = 500
	}
	if cfg.MaxTodos <= 0 {
		cfg.MaxTodos = 1000
	}
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = cfg.MaxTodos
	}
	if cfg.MaxDepth <= 0 {
		cfg.MaxDepth = 4
	}
	if cfg.PatternThreshold <= 0 {
		cfg.PatternThreshold = 5
	}

	e := &Engine{
		mcpClient:      mcpClient,
		llmClient:      llmClient,
		patternTracker: NewPatternTracker(cfg.PatternThreshold),
		thinkingLog:    NewThinkingLog(cfg.DebugMode),
		config:         cfg.AgentConfig,
		dryRun:         cfg.DryRun,
		debugMode:      cfg.DebugMode,
		debugLogger:    log.Logger, // Will be replaced if debug mode enabled
	}

	e.control.state = StateIdle
	e.control.pauseCh = make(chan struct{})
	e.control.resumeCh = make(chan struct{})
	e.control.stopCh = make(chan struct{})

	e.limits.maxRuntime = cfg.MaxRuntime
	e.limits.maxLLMCalls = cfg.MaxLLMCalls
	e.limits.maxActions = cfg.MaxActions
	e.limits.maxTodos = cfg.MaxTodos
	e.limits.maxSteps = cfg.MaxSteps
	e.limits.maxDepth = cfg.MaxDepth
	e.limits.patternThreshold = cfg.PatternThreshold

	return e, nil
}

// Run executes the investigation scenario
func (e *Engine) Run(ctx context.Context, sc *scenario.Scenario, runID string) error {
	e.scenario = sc
	e.runID = runID
	e.completionReason = ""
	e.limitReached = false
	e.stepsTaken = 0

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
	e.state = NewInvestigationState(runID, sc.ID, sc.Mission, goals)

	// Set control state
	e.setControlState(StateRunning)
	defer func() {
		if e.getControlState() == StateRunning {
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
		if errors.Is(err, context.DeadlineExceeded) {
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
	if e.scenario.Mission == "" {
		e.debugLog("No mission defined, using scenario defaults")
		e.thinkingLog.Add(PhasePlanning, "No mission defined", "Using scenario defaults")
		return nil
	}

	e.debugLog("Calling LLM to parse mission...")
	e.debugLog("Mission text: %s", e.scenario.Mission)
	e.thinkingLog.Add(PhasePlanning, "Parsing mission", "Analyzing mission to extract goals and initial investigation tasks...")

	// Call LLM to parse mission
	if err := e.beginLLMCall(); err != nil {
		return err
	}
	plan, err := e.llmClient.ParseMission(ctx, e.scenario.Mission)
	if err != nil {
		e.debugLog("LLM ParseMission failed: %v", err)
		return fmt.Errorf("LLM failed to parse mission: %w", err)
	}
	initialTodoCount := len(plan.InitialTodos)
	if err := validateMissionPlan(plan); err != nil {
		return fmt.Errorf("LLM returned an invalid mission plan: %w", err)
	}
	if dropped := initialTodoCount - len(plan.InitialTodos); dropped > 0 {
		e.debugLog("Dropped %d non-executable initial todos from LLM plan", dropped)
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
			// No more todos - check if goals are achieved
			if e.state.AllGoalsAchieved() || !e.state.HasPendingTodos() {
				e.debugLog("All tasks processed, investigation complete")
				e.thinkingLog.Add(PhaseComplete, "Investigation complete", "All tasks processed")
				return nil
			}
			// Check goal progress with LLM
			e.debugLog("Checking goal progress with LLM...")
			if err := e.checkGoalProgress(ctx); err != nil {
				e.debugLog("Failed to check goal progress: %v", err)
				log.Warn().Err(err).Msg("Failed to check goal progress")
			}
			if e.state.AllGoalsAchieved() {
				e.debugLog("All goals achieved")
				return nil
			}
			// No more work to do
			e.debugLog("No more work, ending investigation")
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
// without consuming a retry or terminally failing the popped todo.
func (e *Engine) todoInterruption(ctx context.Context, err error) error {
	if errors.Is(err, ErrLimitReached) || errors.Is(err, ErrStopped) {
		return err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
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

	var events []mcpclient.Event
	var err error
	mcpCalls := 1
	groupSeedCandidates := false

	// Parse the query to determine which MCP tool to call
	query = strings.ToLower(query)

	switch {
	case query == "" || strings.Contains(query, "high_score"):
		// Retrieve the bounded complete seed set instead of trusting the
		// mission parser's illustrative limit (commonly just 20).
		minScore := extractIntParam(query, "min_score", 70)
		requestedLimit := extractIntParam(query, "limit", defaultHighScorePageSize)
		pageSize := max(requestedLimit, defaultHighScorePageSize)
		if pageSize > highScoreSeedCap {
			pageSize = highScoreSeedCap
		}
		e.debugLog("Calling paginated MCP high-score query (min_score=%d, page_size=%d, cap=%d)", minScore, pageSize, highScoreSeedCap)
		var result *mcpclient.HighScoreEventsResult
		result, err = e.getHighScoreSeeds(ctx, minScore, pageSize)
		if result != nil {
			events = result.Events
			mcpCalls = result.Pages
			if result.HasMore {
				e.thinkingLog.AddWithContext(PhaseQuerying,
					fmt.Sprintf("Seed retrieval capped at %d events", len(events)),
					fmt.Sprintf("Additional score >= %d candidates exist beyond the safe %d-event cap", minScore, highScoreSeedCap), "", todo.ID)
			}
		}
		groupSeedCandidates = true

	case strings.Contains(query, "search_events") || strings.Contains(query, "search"):
		// Extract search terms - look for query='...' or just use description keywords
		searchQuery := extractSearchQuery(query, todo.Description)
		objectType := extractParam(query, "object_type")
		e.debugLog("Calling MCP SearchEvents (query='%s', object_type='%s')", searchQuery, objectType)
		events, err = e.mcpClient.SearchEvents(ctx, mcpclient.SearchParams{
			Query:      searchQuery,
			ObjectType: objectType,
			Limit:      50,
		})

	case strings.Contains(query, "get_events_around_time"):
		// Need an event ID - skip if we don't have one yet
		if todo.EventID == "" {
			e.debugLog("get_events_around_time requires event_id, skipping")
			return nil
		}
		windowMins := 5
		e.debugLog("Calling MCP GetEventsAroundTime (event_id=%s, window=%d)", todo.EventID, windowMins)
		events, err = e.mcpClient.GetEventsAroundTime(ctx, todo.EventID, windowMins)

	case strings.Contains(query, "find_related"):
		// Need an event ID
		if todo.EventID == "" {
			e.debugLog("find_related_events requires event_id, skipping")
			return nil
		}
		method := "entity"
		if strings.Contains(query, "time") {
			method = "time"
		}
		e.debugLog("Calling MCP FindRelatedEvents (event_id=%s, method=%s)", todo.EventID, method)
		events, err = e.mcpClient.FindRelatedEvents(ctx, todo.EventID, method, 20)

	default:
		return fmt.Errorf("unsupported query %q", query)
	}

	if err != nil {
		e.debugLog("MCP query failed: %v", err)
		return fmt.Errorf("query failed: %w", err)
	}
	for range max(mcpCalls, 1) {
		e.state.IncrementStat("mcp_calls")
	}

	e.debugLog("MCP returned %d events", len(events))
	e.thinkingLog.AddWithContext(PhaseQuerying,
		fmt.Sprintf("Found %d events", len(events)),
		"Adding to investigation queue", "", todo.ID)

	// Add events to todo queue for investigation
	addedCount := 0
	groupOccurrences := make(map[string]int)
	for _, event := range events {
		if e.state.IsEventProcessed(event.EventID) {
			continue
		}
		priority := priorityFromScore(event.Score)
		if groupSeedCandidates {
			priority = groupedSeedPriority(event, groupOccurrences)
		}

		if e.addTodo(TodoItem{
			Type:        "investigate",
			Description: fmt.Sprintf("Investigate: %s (score: %g)", event.Title, event.Score),
			Priority:    priority,
			Source:      "query",
			EventID:     event.EventID,
			Depth:       todo.Depth,
		}) {
			addedCount++
		}
	}
	e.debugLog("Added %d events to investigation queue", addedCount)

	return nil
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

// extractSearchQuery extracts a search query from the LLM's query string
func extractSearchQuery(query, description string) string {
	// Try to find query='...' or query="..."
	patterns := []string{"query='", "query=\"", "query="}
	for _, p := range patterns {
		if idx := strings.Index(query, p); idx >= 0 {
			start := idx + len(p)
			end := start
			delimiter := byte('\'')
			if p == "query=\"" {
				delimiter = '"'
			} else if p == "query=" {
				delimiter = ','
			}
			for end < len(query) && query[end] != delimiter && query[end] != ')' {
				end++
			}
			if end > start {
				return query[start:end]
			}
		}
	}
	// Fall back to extracting keywords from description
	return extractKeywords(description)
}

// extractKeywords extracts meaningful search keywords from a description
func extractKeywords(desc string) string {
	// Remove common filler words and extract potential search terms
	lower := strings.ToLower(desc)
	// Look for quoted terms first
	if idx := strings.Index(lower, "'"); idx >= 0 {
		end := strings.Index(lower[idx+1:], "'")
		if end >= 0 {
			return lower[idx+1 : idx+1+end]
		}
	}
	if idx := strings.Index(lower, "\""); idx >= 0 {
		end := strings.Index(lower[idx+1:], "\"")
		if end >= 0 {
			return lower[idx+1 : idx+1+end]
		}
	}
	return ""
}

// extractParam extracts a parameter value from a function call string
func extractParam(query, param string) string {
	patterns := []string{param + "='", param + "=\"", param + "="}
	for _, p := range patterns {
		if idx := strings.Index(query, p); idx >= 0 {
			start := idx + len(p)
			end := start
			delimiter := byte('\'')
			if strings.HasSuffix(p, "=\"") {
				delimiter = '"'
			} else if strings.HasSuffix(p, "=") {
				delimiter = ','
			}
			for end < len(query) && query[end] != delimiter && query[end] != ')' {
				end++
			}
			if end > start {
				return query[start:end]
			}
		}
	}
	return ""
}

func extractIntParam(query, param string, fallback int) int {
	value := extractParam(query, param)
	if value == "" {
		return fallback
	}
	var parsed int
	if _, err := fmt.Sscanf(value, "%d", &parsed); err != nil {
		return fallback
	}
	return parsed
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
	contextEvents := e.collectInvestigationContext(ctx, event, todo)

	// Convert, redact, deduplicate, and bound evidence before sending it to the LLM.
	eventData, contextData := e.buildLLMEvidence(event, contextEvents)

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
	if err := validateAnalysis(analysis); err != nil {
		return fmt.Errorf("LLM returned an invalid analysis: %w", err)
	}
	e.state.IncrementStat("events_analyzed")

	e.thinkingLog.AddWithContext(PhaseAnalyzing,
		fmt.Sprintf("Analysis: %s (%s)", analysis.Summary, analysis.Severity),
		analysis.Reasoning, eventID, todo.ID)

	// Decide on actions
	goalData := make([]llm.GoalData, 0, len(e.state.Goals))
	for _, g := range e.state.Goals {
		goalData = append(goalData, llm.GoalData{
			ID:              g.ID,
			Description:     g.Description,
			SuccessCriteria: g.SuccessCriteria,
		})
	}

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

	// Execute actions
	if analysis.Confidence >= minimumActionConfidence {
		for _, action := range actionPlan.Actions {
			if err := e.executeAction(ctx, action, eventID); err != nil {
				if errors.Is(err, ErrLimitReached) {
					return err
				}
				log.Warn().Err(err).Str("action", action.Type).Msg("Action failed")
			}
		}
	} else if len(actionPlan.Actions) > 0 {
		e.thinkingLog.AddWithContext(PhaseSkipping, "Annotations skipped",
			fmt.Sprintf("Analysis confidence %.2f is below the %.2f mutation threshold", analysis.Confidence, minimumActionConfidence),
			eventID, todo.ID)
	}

	// Context remains read-only evidence until its exact event ID becomes a
	// primary todo. This preserves strict exact-event annotation validation.
	e.promoteContextEvents(todo, event, contextEvents, contextData, analysis, actionPlan)

	// Add next steps to todo queue
	for i, nextStep := range actionPlan.NextSteps {
		if i >= maxNextStepsPerEvent {
			break
		}
		nextStep = strings.TrimSpace(nextStep)
		if nextStep == "" {
			continue
		}
		e.addTodo(TodoItem{
			Type:        "expand",
			Description: nextStep,
			Priority:    priorityFromScore(event.Score) + 20,
			Source:      eventID,
			Depth:       todo.Depth + 1,
		})
	}

	e.state.MarkEventProcessed(eventID)
	return nil
}

// collectInvestigationContext expands a timed pivot through ±1, ±2, ±5 and
// ±10 minute windows, then merges reference/entity relationships. Raw
// candidates never exceed the MCP's 500-event safety bound; evidence.go applies
// the much smaller LLM/token cap only after relevance ranking.
func (e *Engine) collectInvestigationContext(ctx context.Context, event *mcpclient.Event, todo *TodoItem) []mcpclient.Event {
	if event == nil {
		return nil
	}

	byID := make(map[string]mcpclient.Event, maxContextCandidates)
	merge := func(events []mcpclient.Event) {
		for _, candidate := range events {
			if candidate.EventID == "" || candidate.EventID == event.EventID {
				continue
			}
			byID[candidate.EventID] = candidate
		}
	}

	if eventHasUsableTimestamp(event) {
		for _, windowMinutes := range progressiveContextWindows {
			e.debugLog("Calling MCP GetEventsAroundTime (event_id=%s, window=%d, limit=%d)", event.EventID, windowMinutes, maxContextCandidates)
			temporal, err := e.getTemporalContext(ctx, event.EventID, windowMinutes, maxContextCandidates)
			e.state.IncrementStat("mcp_calls")
			if err != nil {
				log.Warn().Err(err).Int("window_minutes", windowMinutes).Msg("Failed to expand temporal context")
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
	}

	// Reference matches are returned first by the MCP client and also work for
	// untimed evidence, so always ask for linked context.
	relatedLimit := max(defaultContextEvents*5, 50)
	if relatedLimit > maxContextCandidates {
		relatedLimit = maxContextCandidates
	}
	related, err := e.mcpClient.FindRelatedEvents(ctx, event.EventID, "entity", relatedLimit)
	e.state.IncrementStat("mcp_calls")
	if err != nil {
		log.Warn().Err(err).Msg("Failed to find linked context events")
	} else {
		merge(related)
	}

	combined := make([]mcpclient.Event, 0, len(byID))
	for _, candidate := range byID {
		combined = append(combined, candidate)
	}
	combined = prioritizeContextEvents(event, combined)
	if len(combined) > maxContextCandidates {
		combined = combined[:maxContextCandidates]
	}
	return combined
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

	promoted := 0
	seenGroups := make(map[string]bool)
	for pass := 0; pass < 2 && promoted < maxContextPromotions; pass++ {
		for _, candidate := range candidates {
			if promoted >= maxContextPromotions || e.state.IsEventProcessed(candidate.EventID) {
				continue
			}
			explicit := modelRequestsEvent(modelText, candidate)
			if (pass == 0 && !explicit) || (pass == 1 && explicit) {
				continue
			}
			if !explicit && !deterministicallyRelevantContext(primary, &candidate) {
				continue
			}
			group := eventGroupKey(candidate)
			if !explicit && seenGroups[group] {
				continue
			}
			seenGroups[group] = true

			priority := priorityFromScore(candidate.Score) + (todo.Depth+1)*5
			if explicit {
				// An exact model-requested event is the immediate next pivot,
				// regardless of its original detection score.
				priority = min(priority, max(0, todo.Priority-1))
			} else if contextLinkStrength(primary, &candidate) >= 2 {
				// Strongly linked low-score evidence must not sit behind the
				// remaining global seed backlog until the LLM budget is gone.
				priority = min(priority, todo.Priority+1)
			}
			if e.queueContextInvestigation(candidate, priority, todo.Depth+1, primary.EventID) {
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

func (e *Engine) queueContextInvestigation(event mcpclient.Event, priority, depth int, sourceEventID string) bool {
	if depth > e.limits.maxDepth || e.state.IsEventProcessed(event.EventID) {
		return false
	}
	source := "context:" + sourceEventID
	if e.state.PromoteQueuedEvent(event.EventID, priority, depth, source) {
		return true
	}
	return e.addTodo(TodoItem{
		Type:        "investigate",
		Description: fmt.Sprintf("Investigate related context: %s (score: %g)", event.Title, event.Score),
		Priority:    priority,
		Depth:       depth,
		Source:      source,
		EventID:     event.EventID,
	})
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
				e.queueContextInvestigation(event, priority, todo.Depth, todo.Source)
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
		if err == nil {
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

// checkGoalProgress checks if goals are achieved
func (e *Engine) checkGoalProgress(ctx context.Context) error {
	e.thinkingLog.Add(PhaseChecking, "Checking goal progress", "Evaluating if investigation goals are met...")

	// Build progress state
	stats := e.state.GetStats()
	keyFindings := make([]string, 0)
	for _, entry := range e.thinkingLog.GetRecent(10) {
		if entry.Phase == PhaseAnalyzing && entry.Summary != "" {
			keyFindings = append(keyFindings, entry.Summary)
		}
	}

	goalData := make([]llm.GoalData, 0, len(e.state.Goals))
	for _, g := range e.state.Goals {
		goalData = append(goalData, llm.GoalData{
			ID:              g.ID,
			Description:     g.Description,
			SuccessCriteria: g.SuccessCriteria,
		})
	}

	progressState := &llm.ProgressState{
		Mission:         e.state.Mission,
		Goals:           goalData,
		TodosProcessed:  stats.TodosProcessed,
		TodosPending:    e.state.GetProgress().Pending,
		EventsAnalyzed:  stats.EventsAnalyzed,
		ActionsApplied:  stats.TagsApplied + stats.CommentsAdded + stats.BookmarksSet,
		PatternsSkipped: stats.TodosSkipped,
		KeyFindings:     keyFindings,
	}

	if err := e.beginLLMCall(); err != nil {
		return err
	}
	status, err := e.llmClient.CheckGoalProgress(ctx, progressState)
	if err != nil {
		return err
	}
	e.thinkingLog.Add(PhaseChecking,
		fmt.Sprintf("Progress: %.0f%% - %s", status.Progress*100, status.Recommendation),
		status.Reasoning)

	// Mark achieved goals
	for _, goalID := range status.AchievedGoals {
		e.state.MarkGoalAchieved(goalID)
	}

	return nil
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
	e.control.mu.RLock()
	state := e.control.state
	e.control.mu.RUnlock()

	switch state {
	case StatePaused:
		e.thinkingLog.Add(PhasePaused, "Agent paused", "Waiting for resume...")
		select {
		case <-e.control.resumeCh:
			e.thinkingLog.Add(PhaseResumed, "Agent resumed", "Continuing investigation...")
			e.setControlState(StateRunning)
			return nil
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
	return e.state.AddTodoWithLimit(todo, e.limits.maxTodos)
}

// Control methods

// Pause pauses the engine after the current step
func (e *Engine) Pause() error {
	e.control.mu.Lock()
	defer e.control.mu.Unlock()

	if e.control.state != StateRunning {
		return fmt.Errorf("cannot pause: engine is %s", e.control.state)
	}

	e.control.state = StatePaused
	return nil
}

// Resume resumes a paused engine
func (e *Engine) Resume() error {
	e.control.mu.Lock()
	defer e.control.mu.Unlock()

	if e.control.state != StatePaused {
		return fmt.Errorf("cannot resume: engine is %s", e.control.state)
	}

	select {
	case e.control.resumeCh <- struct{}{}:
	default:
	}

	return nil
}

// Stop stops the engine gracefully
func (e *Engine) Stop() error {
	e.control.mu.Lock()
	defer e.control.mu.Unlock()

	if e.control.state == StateStopping || e.control.state == StateStopped || e.control.state == StateComplete {
		return nil
	}

	e.control.state = StateStopping
	close(e.control.stopCh)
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

	if e.onStateChange != nil {
		e.onStateChange(state)
	}
}

// GetState returns the current investigation state
func (e *Engine) GetState() *InvestigationState {
	return e.state
}

// GetThinkingLog returns the thinking log
func (e *Engine) GetThinkingLog() *ThinkingLog {
	return e.thinkingLog
}

// GetProgress returns the current todo progress
func (e *Engine) GetProgress() TodoProgress {
	if e.state == nil {
		return TodoProgress{}
	}
	return e.state.GetProgress()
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
	return e.state != nil && e.state.HasIncompleteWork()
}

// SetOnStateChange sets the state change callback
func (e *Engine) SetOnStateChange(fn func(ControlState)) {
	e.onStateChange = fn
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
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return nil
	}
	return result
}
