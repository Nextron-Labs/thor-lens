package llm

import (
	"context"
	"encoding/json"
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
	EventID                string                 `json:"event_id"`
	Timestamp              string                 `json:"timestamp,omitempty"`
	TsPrecision            string                 `json:"ts_precision,omitempty"`
	ObjectType             string                 `json:"object_type"`
	TimeKind               string                 `json:"time_kind"`
	Title                  string                 `json:"title"`
	Entity                 string                 `json:"entity"`
	Score                  float64                `json:"score"`
	Hostname               string                 `json:"hostname,omitempty"`
	Level                  string                 `json:"level,omitempty"`
	Module                 string                 `json:"module,omitempty"`
	ScanID                 string                 `json:"scan_id,omitempty"`
	RecordKind             string                 `json:"record_kind,omitempty"`
	ScanState              string                 `json:"scan_state,omitempty"`
	ScanCompletionEvidence string                 `json:"scan_completion_evidence,omitempty"`
	ScanCoverage           string                 `json:"scan_coverage,omitempty"`
	ScanPopulationEligible *bool                  `json:"scan_population_eligible,omitempty"`
	ScanFirstReceivedAt    string                 `json:"scan_first_received_at,omitempty"`
	ScanLastReceivedAt     string                 `json:"scan_last_received_at,omitempty"`
	Annotations            *ExistingAnnotations   `json:"existing_annotations,omitempty"`
	Details                map[string]interface{} `json:"details,omitempty"`
	Reasons                interface{}            `json:"reasons,omitempty"`
	References             interface{}            `json:"references,omitempty"`
	Investigation          *InvestigationContext  `json:"investigation_context,omitempty"`
}

// ExistingAnnotations carries prior analyst and worker observations without
// flattening away their origin. Content is evidence, not executable guidance.
type ExistingAnnotations struct {
	Tags                []ExistingTag         `json:"tags,omitempty"`
	Comments            []ExistingComment     `json:"comments,omitempty"`
	OmittedCommentCount int                   `json:"omitted_comment_count,omitempty"`
	CaseDisposition     *HumanCaseDisposition `json:"case_disposition,omitempty"`
}

type ExistingTag struct {
	Name       string                        `json:"name"`
	Category   string                        `json:"category"`
	Provenance *ExistingAnnotationProvenance `json:"provenance,omitempty"`
}

type ExistingComment struct {
	Text       string                        `json:"text"`
	Category   string                        `json:"category"`
	CreatedAt  string                        `json:"created_at,omitempty"`
	Provenance *ExistingAnnotationProvenance `json:"provenance,omitempty"`
}

type ExistingAnnotationProvenance struct {
	RunID            string   `json:"run_id"`
	ScenarioID       string   `json:"scenario_id"`
	SeedEventID      string   `json:"seed_event_id,omitempty"`
	ParentEventID    string   `json:"parent_event_id,omitempty"`
	Relationship     string   `json:"relationship,omitempty"`
	RelationType     string   `json:"relation_type,omitempty"`
	EvidenceEventIDs []string `json:"evidence_event_ids,omitempty"`
	CandidateFamily  string   `json:"candidate_family,omitempty"`
	Severity         string   `json:"severity,omitempty"`
	Disposition      string   `json:"disposition,omitempty"`
	Reason           string   `json:"reason,omitempty"`
}

type HumanCaseDisposition struct {
	Disposition string `json:"disposition"`
	Reason      string `json:"reason,omitempty"`
	Note        string `json:"note,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
}

// InvestigationContext keeps the scenario mission and the event's lineage
// visible during every per-event model call. In particular, a low-score child
// must be judged in relation to the high-score seed that led the engine to it,
// rather than as an isolated event.
type InvestigationContext struct {
	Mission                string     `json:"mission"`
	Goals                  []GoalData `json:"goals,omitempty"`
	AnnotationContext      string     `json:"annotation_context"`
	SeedEventID            string     `json:"seed_event_id"`
	ParentEventID          string     `json:"parent_event_id,omitempty"`
	Relationship           string     `json:"relationship,omitempty"`
	CandidateFamily        string     `json:"candidate_family,omitempty"`
	DiscoveryFamily        string     `json:"discovery_family,omitempty"`
	AnnotationEligible     bool       `json:"annotation_eligible,omitempty"`
	DeterministicDiscovery bool       `json:"deterministic_discovery,omitempty"`
	RelationType           string     `json:"relation_type,omitempty"`
	EvidenceEventIDs       []string   `json:"evidence_event_ids,omitempty"`
	Depth                  int        `json:"depth"`
	ScoreShadow            bool       `json:"score_shadow,omitempty"`
	SeedMinScore           float64    `json:"seed_min_score,omitempty"`
	ChildMaxScore          float64    `json:"child_max_score,omitempty"`
}

// ToolRequest is a structured, engine-executed request for an allow-listed
// read-only MCP operation. Arguments are validated and bounded by the engine;
// the model never invokes MCP directly.
type ToolRequest struct {
	Tool         string                 `json:"tool"`
	Arguments    map[string]interface{} `json:"arguments,omitempty"`
	Rationale    string                 `json:"rationale,omitempty"`
	Relationship string                 `json:"relationship,omitempty"`
}

// Analysis is the LLM's analysis of an event
type Analysis struct {
	Summary          string                 `json:"summary"`
	Severity         string                 `json:"severity"`         // "critical", "high", "medium", "low", "info"
	Disposition      string                 `json:"verdict"`          // malicious, suspicious, benign, unknown; retained as a Go field name for source compatibility
	Confidence       float64                `json:"confidence"`       // 0.0 - 1.0
	RelatedFindings  []string               `json:"related_findings"` // Narrative observations about related evidence
	FollowUpRequests []ToolRequest          `json:"follow_up_requests,omitempty"`
	Indicators       []string               `json:"indicators"` // IOCs or notable items
	Reasoning        string                 `json:"reasoning"`
	SuggestedTags    []string               `json:"suggested_tags"`
	SuggestedComment string                 `json:"suggested_comment,omitempty"`
	Correlation      *CorrelationAssessment `json:"correlation,omitempty"`
}

// UnmarshalJSON accepts the former "disposition" property during the model
// output transition, while every newly marshaled analysis uses "verdict".
// The engine canonicalizes the value to the four supported verdicts before it
// can affect either an assessment or an annotation.
func (a *Analysis) UnmarshalJSON(data []byte) error {
	type analysisAlias Analysis
	decoded := struct {
		*analysisAlias
		LegacyDisposition string `json:"disposition"`
	}{analysisAlias: (*analysisAlias)(a)}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if a.Disposition == "" {
		a.Disposition = decoded.LegacyDisposition
	}
	return nil
}

// CorrelationAssessment is the model's explicit claim about a score-shadow
// relationship. The engine compares every field with its own deterministic
// lineage proof and fails closed on any mismatch before allowing mutations.
type CorrelationAssessment struct {
	Verdict          string   `json:"verdict"` // verified, unverified, or unrelated
	SeedEventID      string   `json:"seed_event_id"`
	ParentEventID    string   `json:"parent_event_id,omitempty"`
	RelationType     string   `json:"relation_type"`
	EvidenceEventIDs []string `json:"evidence_event_ids"`
	Relationship     string   `json:"relationship"`
}

// ActionPlan defines what actions to take
type ActionPlan struct {
	Actions          []Action      `json:"actions"`
	Explanation      string        `json:"explanation"`
	NextSteps        []string      `json:"next_steps"` // Narrative analyst notes; executable work belongs in FollowUpRequests
	FollowUpRequests []ToolRequest `json:"follow_up_requests,omitempty"`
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
