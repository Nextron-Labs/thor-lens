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
)

// Common errors
var (
	ErrStopped      = errors.New("engine stopped")
	ErrPaused       = errors.New("engine paused")
	ErrLimitReached = errors.New("limit reached")
)

// Engine orchestrates the investigation process
type Engine struct {
	// Core components
	mcpClient      *mcpclient.Client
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
		patternThreshold int
	}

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
	e.limits.patternThreshold = cfg.PatternThreshold

	return e, nil
}

// Run executes the investigation scenario
func (e *Engine) Run(ctx context.Context, sc *scenario.Scenario, runID string) error {
	e.scenario = sc
	e.runID = runID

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
			e.thinkingLog.Add(PhaseComplete, "Time limit reached", "Investigation concluded due to max runtime")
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

		// Check limits
		if err := e.checkLimits(); err != nil {
			e.debugLog("Limit reached: %v", err)
			e.thinkingLog.Add(PhaseComplete, "Limit reached", err.Error())
			return nil
		}

		// Get next todo
		todo := e.state.PopTodo()
		if todo == nil {
			e.debugLog("No more todos in queue")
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

		// Notify progress
		if e.onProgress != nil {
			e.onProgress(e.state.GetProgress())
		}

		// Process the todo
		if err := e.processTodo(ctx, todo); err != nil {
			e.debugLog("ERROR processing todo: %v", err)
			log.Warn().Err(err).Str("todo", todo.Description).Msg("Failed to process todo")
			e.thinkingLog.AddWithContext(PhaseError, "Todo failed", err.Error(), "", todo.ID)
			// Continue with next todo
		}

		e.state.IncrementStat("todos_processed")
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

	// Parse the query to determine which MCP tool to call
	query = strings.ToLower(query)

	switch {
	case query == "" || strings.Contains(query, "high_score"):
		// Default: get high score events
		minScore := extractIntParam(query, "min_score", 70)
		limit := extractIntParam(query, "limit", 20)
		e.debugLog("Calling MCP GetHighScoreEvents (min_score=%d, limit=%d)", minScore, limit)
		events, err = e.mcpClient.GetHighScoreEvents(ctx, minScore, limit)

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
	e.state.IncrementStat("mcp_calls")

	e.debugLog("MCP returned %d events", len(events))
	e.thinkingLog.AddWithContext(PhaseQuerying,
		fmt.Sprintf("Found %d events", len(events)),
		"Adding to investigation queue", "", todo.ID)

	// Add events to todo queue for investigation
	addedCount := 0
	for _, event := range events {
		if e.state.IsEventProcessed(event.EventID) {
			continue
		}

		if e.addTodo(TodoItem{
			Type:        "investigate",
			Description: fmt.Sprintf("Investigate: %s (score: %g)", event.Title, event.Score),
			Priority:    priorityFromScore(event.Score),
			Source:      "query",
			EventID:     event.EventID,
		}) {
			addedCount++
		}
	}
	e.debugLog("Added %d events to investigation queue", addedCount)

	return nil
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
		return nil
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

	shouldSkip, skipReason := e.patternTracker.CheckAndTrack(patternEvent)
	if shouldSkip {
		e.thinkingLog.AddWithContext(PhaseSkipping,
			"Skipping repetitive pattern", skipReason, eventID, todo.ID)
		e.state.IncrementStat("todos_skipped")
		e.state.MarkEventProcessed(eventID)
		return nil
	}

	// Get surrounding context
	contextEvents, err := e.mcpClient.GetEventsAroundTime(ctx, eventID, 5)
	if err != nil {
		log.Warn().Err(err).Msg("Failed to get context events")
		contextEvents = nil
	}
	e.state.IncrementStat("mcp_calls")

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
		})
	}

	e.state.MarkEventProcessed(eventID)
	return nil
}

// expandContext expands context around an investigation
func (e *Engine) expandContext(ctx context.Context, todo *TodoItem) error {
	e.thinkingLog.AddWithContext(PhaseQuerying, "Expanding context", todo.Description, "", todo.ID)

	// If we have an event ID, get related events
	if todo.Source != "" && todo.Source != "mission" && todo.Source != "query" {
		related, err := e.mcpClient.FindRelatedEvents(ctx, todo.Source, "entity", 10)
		if err != nil {
			log.Warn().Err(err).Msg("Failed to find related events")
		} else {
			e.state.IncrementStat("mcp_calls")
			for _, event := range related {
				if !e.state.IsEventProcessed(event.EventID) {
					e.addTodo(TodoItem{
						Type:        "investigate",
						Description: fmt.Sprintf("Related: %s", event.Title),
						Priority:    priorityFromScore(event.Score) + 20,
						Source:      "expansion",
						EventID:     event.EventID,
					})
				}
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
		fmt.Sprintf("Events analyzed: %d, Tags applied: %d, Comments: %d, Patterns skipped: %d",
			stats.EventsAnalyzed, stats.TagsApplied, stats.CommentsAdded, stats.TodosSkipped))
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

	if e.control.state == StateStopped || e.control.state == StateComplete {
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
