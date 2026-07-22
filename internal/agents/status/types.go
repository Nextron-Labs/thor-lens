package status

import (
	"time"
)

// AgentRun represents an agent execution run
type AgentRun struct {
	ID           int64       `json:"id"`
	RunID        string      `json:"run_id"`
	ScenarioName string      `json:"scenario_name"`
	ScenarioPath string      `json:"scenario_path"`
	Status       string      `json:"status"` // pending, running, completed, partial, failed, cancelled
	StartedAt    time.Time   `json:"started_at"`
	CompletedAt  *time.Time  `json:"completed_at,omitempty"`
	ErrorMessage string      `json:"error_message,omitempty"`
	DryRun       bool        `json:"dry_run"`
	Stats        *AgentStats `json:"stats,omitempty"` // Statistics for terminal or active runs
	Steps        []AgentStep `json:"steps,omitempty"` // Steps for step-based scenarios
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
	ID             int64     `json:"id"`
	RunID          string    `json:"run_id"`
	EventsAnalyzed int       `json:"events_analyzed"`
	TagsApplied    int       `json:"tags_applied"`
	CommentsAdded  int       `json:"comments_added"`
	BookmarksSet   int       `json:"bookmarks_set"`
	LLMCalls       int       `json:"llm_calls"`
	MCPCalls       int       `json:"mcp_calls"`
	TodosProcessed int       `json:"todos_processed"`
	TodosSkipped   int       `json:"todos_skipped"`
	TodosFailed    int       `json:"todos_failed"`
	UpdatedAt      time.Time `json:"updated_at"`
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
