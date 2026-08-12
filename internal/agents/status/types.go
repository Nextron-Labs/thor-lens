package status

import (
	"time"
)

// AgentRun represents an agent execution run
type AgentRun struct {
	ID                     int64           `json:"id"`
	RunID                  string          `json:"run_id"`
	ScenarioID             string          `json:"scenario_id,omitempty"`
	ScenarioName           string          `json:"scenario_name"`
	ScenarioPath           string          `json:"scenario_path"`
	LLMProvider            string          `json:"llm_provider,omitempty"`
	LLMModel               string          `json:"llm_model,omitempty"`
	Status                 string          `json:"status"` // pending, running, completed, partial, failed, cancelled
	StartedAt              time.Time       `json:"started_at"`
	CompletedAt            *time.Time      `json:"completed_at,omitempty"`
	ErrorMessage           string          `json:"error_message,omitempty"`
	DryRun                 bool            `json:"dry_run"`
	AnnotationsRevertedAt  *time.Time      `json:"annotations_reverted_at,omitempty"`
	AnnotationRevertStatus string          `json:"annotation_revert_status,omitempty"`
	Limits                 *AgentRunLimits `json:"limits,omitempty"`
	Stats                  *AgentStats     `json:"stats,omitempty"` // Statistics for terminal or active runs
	Steps                  []AgentStep     `json:"steps,omitempty"` // Steps for step-based scenarios
}

// AgentRunLimits is the effective execution budget captured when a run starts.
// Persisting it with the run keeps historical usage meaningful even if the
// underlying scenario is edited later.
type AgentRunLimits struct {
	MaxRuntimeSeconds int64 `json:"max_runtime_seconds"`
	MaxLLMCalls       int   `json:"max_llm_calls"`
	MaxActions        int   `json:"max_actions"`
	MaxSteps          int   `json:"max_steps"`
	MaxDepth          int   `json:"max_depth"`
}

// AgentStep represents a step in an agent execution
type AgentStep struct {
	ID           int64      `json:"id"`
	RunID        string     `json:"run_id"`
	StepIndex    int        `json:"step_index"`
	StepName     string     `json:"step_name"`
	StepType     string     `json:"step_type"` // query, expand, decide, act, report
	Status       string     `json:"status"`    // pending, running, completed, partial, failed, cancelled
	StartedAt    *time.Time `json:"started_at,omitempty"`
	CompletedAt  *time.Time `json:"completed_at,omitempty"`
	ErrorMessage string     `json:"error_message,omitempty"`
}

// AgentStats represents execution statistics for a run
type AgentStats struct {
	ID              int64     `json:"id"`
	RunID           string    `json:"run_id"`
	EventsAnalyzed  int       `json:"events_analyzed"`
	TagsApplied     int       `json:"tags_applied"`
	CommentsAdded   int       `json:"comments_added"`
	BookmarksSet    int       `json:"bookmarks_set"`
	LLMCalls        int       `json:"llm_calls"`
	HTTPRequests    int64     `json:"http_requests"`
	InputTokens     int64     `json:"input_tokens"`
	OutputTokens    int64     `json:"output_tokens"`
	TotalTokens     int64     `json:"total_tokens"`
	MCPCalls        int       `json:"mcp_calls"`
	TodosProcessed  int       `json:"todos_processed"`
	TodosSkipped    int       `json:"todos_skipped"`
	TodosFailed     int       `json:"todos_failed"`
	StepsTaken      int       `json:"steps_taken"`
	MaxDepthReached int       `json:"max_depth_reached"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// AgentLog represents a log entry for debugging
type AgentLog struct {
	ID        int64     `json:"id"`
	RunID     string    `json:"run_id"`
	StepIndex *int      `json:"step_index,omitempty"`
	Level     string    `json:"level"` // info, warn, error
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"created_at"`
}

// InvestigationTraceEntry is a durable, structured record of an agent's
// investigation flow. It intentionally records operational summaries,
// queries, retrieval outcomes, and decisions rather than hidden reasoning.
type InvestigationTraceEntry struct {
	ID          int64          `json:"id"`
	RunID       string         `json:"run_id"`
	Sequence    int64          `json:"sequence"`
	Timestamp   time.Time      `json:"timestamp"`
	Phase       string         `json:"phase"`
	Kind        string         `json:"kind,omitempty"`
	Summary     string         `json:"summary"`
	Details     string         `json:"details,omitempty"`
	EventID     string         `json:"event_id,omitempty"`
	TodoID      string         `json:"todo_id,omitempty"`
	ToolName    string         `json:"tool_name,omitempty"`
	Query       string         `json:"query,omitempty"`
	ResultCount *int           `json:"result_count,omitempty"`
	Decision    string         `json:"decision,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}
