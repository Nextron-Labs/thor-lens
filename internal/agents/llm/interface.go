package llm

import (
	"context"
)

// Client defines the interface for LLM providers
type Client interface {
	// ParseMission extracts goals and initial todos from a mission description
	ParseMission(ctx context.Context, mission string) (*MissionPlan, error)

	// AnalyzeEvent analyzes an event with its surrounding context
	AnalyzeEvent(ctx context.Context, event EventData, context []EventData) (*Analysis, error)

	// DecideActions determines what actions to take based on analysis
	DecideActions(ctx context.Context, event EventData, analysis *Analysis, goals []GoalData) (*ActionPlan, error)

	// CheckGoalProgress evaluates if investigation goals are met
	CheckGoalProgress(ctx context.Context, state *ProgressState) (*GoalStatus, error)

	// DetectPattern identifies if an event matches a repetitive pattern
	DetectPattern(ctx context.Context, event EventData, seenPatterns []string) (*PatternResult, error)

	// Chat sends a generic chat message and returns the response
	Chat(ctx context.Context, systemPrompt, userMessage string) (string, error)

	// ChatStructured sends a chat message and returns structured JSON output
	ChatStructured(ctx context.Context, systemPrompt, userMessage string, schema interface{}) (interface{}, error)
}

// MissionPlan is the parsed output from a mission description
type MissionPlan struct {
	Goals        []GoalData `json:"goals"`
	InitialTodos []TodoData `json:"initial_todos"`
	Strategy     string     `json:"strategy"`
	Reasoning    string     `json:"reasoning"`
}

// GoalData represents a goal from LLM parsing
type GoalData struct {
	ID              string `json:"id"`
	Description     string `json:"description"`
	SuccessCriteria string `json:"success_criteria"`
	Priority        int    `json:"priority"`
}

// TodoData represents a todo item from LLM parsing
type TodoData struct {
	Type        string `json:"type"` // "query", "investigate", "expand"
	Description string `json:"description"`
	Priority    int    `json:"priority"`
	Query       string `json:"query,omitempty"` // MCP query if applicable
}

// EventData represents event data for LLM analysis
type EventData struct {
	EventID     string                 `json:"event_id"`
	Timestamp   string                 `json:"timestamp,omitempty"`
	TsPrecision string                 `json:"ts_precision,omitempty"`
	ObjectType  string                 `json:"object_type"`
	TimeKind    string                 `json:"time_kind"`
	Title       string                 `json:"title"`
	Entity      string                 `json:"entity"`
	Score       float64                `json:"score"`
	Hostname    string                 `json:"hostname,omitempty"`
	Level       string                 `json:"level,omitempty"`
	Tags        []string               `json:"tags,omitempty"`
	Details     map[string]interface{} `json:"details,omitempty"`
	Reasons     interface{}            `json:"reasons,omitempty"`
	References  interface{}            `json:"references,omitempty"`
}

// Analysis is the LLM's analysis of an event
type Analysis struct {
	Summary          string   `json:"summary"`
	Severity         string   `json:"severity"`         // "critical", "high", "medium", "low", "info"
	Confidence       float64  `json:"confidence"`       // 0.0 - 1.0
	RelatedFindings  []string `json:"related_findings"` // What to investigate next
	Indicators       []string `json:"indicators"`       // IOCs or notable items
	Reasoning        string   `json:"reasoning"`
	SuggestedTags    []string `json:"suggested_tags"`
	SuggestedComment string   `json:"suggested_comment,omitempty"`
}

// ActionPlan defines what actions to take
type ActionPlan struct {
	Actions     []Action `json:"actions"`
	Explanation string   `json:"explanation"`
	NextSteps   []string `json:"next_steps"` // Things to add to todo queue
}

// Action represents a single action to perform
type Action struct {
	Type    string      `json:"type"` // "tag", "comment", "bookmark"
	EventID string      `json:"event_id"`
	Value   interface{} `json:"value"` // Tag name (string), comment text (string), or bookmark state (bool/string)
}

// ProgressState represents the current investigation state for goal checking
type ProgressState struct {
	Mission         string     `json:"mission"`
	Goals           []GoalData `json:"goals"`
	TodosProcessed  int        `json:"todos_processed"`
	TodosPending    int        `json:"todos_pending"`
	EventsAnalyzed  int        `json:"events_analyzed"`
	ActionsApplied  int        `json:"actions_applied"`
	PatternsSkipped int        `json:"patterns_skipped"`
	KeyFindings     []string   `json:"key_findings"`
}

// GoalStatus represents the LLM's evaluation of goal progress
type GoalStatus struct {
	AllGoalsAchieved bool     `json:"all_goals_achieved"`
	Progress         float64  `json:"progress"` // 0.0 - 1.0
	AchievedGoals    []string `json:"achieved_goals"`
	RemainingGoals   []string `json:"remaining_goals"`
	Recommendation   string   `json:"recommendation"` // "continue", "conclude", "expand_scope"
	Reasoning        string   `json:"reasoning"`
}

// PatternResult is the LLM's pattern detection result
type PatternResult struct {
	IsPattern   bool   `json:"is_pattern"`
	PatternKey  string `json:"pattern_key,omitempty"`
	PatternName string `json:"pattern_name,omitempty"`
	ShouldSkip  bool   `json:"should_skip"`
	Reasoning   string `json:"reasoning"`
}

// ProviderConfig holds configuration for an LLM provider
type ProviderConfig struct {
	APIKey                  string `json:"api_key" yaml:"api_key"`
	Model                   string `json:"model" yaml:"model"`
	BaseURL                 string `json:"base_url,omitempty" yaml:"base_url,omitempty"`
	MaxTokens               int    `json:"max_tokens,omitempty" yaml:"max_tokens,omitempty"`
	TimeoutSeconds          int    `json:"timeout_seconds,omitempty" yaml:"timeout_seconds,omitempty"`
	RetryAttempts           int    `json:"retry_attempts,omitempty" yaml:"retry_attempts,omitempty"`
	StructuredOutputRetries int    `json:"structured_output_retries,omitempty" yaml:"structured_output_retries,omitempty"`
	Cloud                   bool   `json:"cloud,omitempty" yaml:"cloud,omitempty"`
	useLegacyMaxTokens      bool
}
