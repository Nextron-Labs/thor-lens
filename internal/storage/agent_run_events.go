package storage

import (
	"fmt"
	"sort"
	"strings"
)

// AgentRunAssessment is an assessment of one agent run that was not undone.
type AgentRunAssessment struct {
	EventID    string
	Verdict    string
	Confidence float64
	DryRun     bool
}

// AgentRunEvents is what one agent run left in the case: its assessments that
// were not undone, and the events that still carry one of its tags, comments
// or bookmarks.
type AgentRunEvents struct {
	Assessments       []AgentRunAssessment
	AnnotatedEventIDs []string
}

// CaseEventIDs returns the run's events in the Case view, sorted: those it
// assessed outside a dry run and those it annotated.
func (r AgentRunEvents) CaseEventIDs() []string {
	set := make(map[string]struct{}, len(r.Assessments)+len(r.AnnotatedEventIDs))
	for _, assessment := range r.Assessments {
		if !assessment.DryRun {
			set[assessment.EventID] = struct{}{}
		}
	}
	for _, eventID := range r.AnnotatedEventIDs {
		set[eventID] = struct{}{}
	}
	eventIDs := make([]string, 0, len(set))
	for eventID := range set {
		eventIDs = append(eventIDs, eventID)
	}
	sort.Strings(eventIDs)
	return eventIDs
}

// GetAgentRunEvents returns what the agent run runID left in the case. A run
// the store knows nothing of has left nothing.
func (s *AnnotationsStore) GetAgentRunEvents(runID string) (AgentRunEvents, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return AgentRunEvents{Assessments: []AgentRunAssessment{}, AnnotatedEventIDs: []string{}}, nil
	}
	assessments, err := s.agentRunAssessments(runID)
	if err != nil {
		return AgentRunEvents{}, fmt.Errorf("load agent run assessments: %w", err)
	}
	annotated, err := queryStrings(s.db, `
		SELECT DISTINCT p.event_id
		FROM annotation_provenance p
		WHERE p.run_id = ? AND `+s.currentProvenance()+`
		ORDER BY p.event_id`, runID)
	if err != nil {
		return AgentRunEvents{}, fmt.Errorf("load agent run annotations: %w", err)
	}
	if annotated == nil {
		annotated = []string{}
	}
	return AgentRunEvents{Assessments: assessments, AnnotatedEventIDs: annotated}, nil
}

// AgentRunChanges counts what one agent run has in the case that its undo
// would withdraw: the annotations it holds an open claim on, each counted
// once, and its assessments that were not undone.
type AgentRunChanges struct {
	RunID       string `json:"run_id"`
	ScenarioID  string `json:"scenario_id"`
	Tags        int    `json:"tags"`
	Comments    int    `json:"comments"`
	Bookmarks   int    `json:"bookmarks"`
	Assessments int    `json:"assessments"`
}

// Total is the number of changes of every kind.
func (c AgentRunChanges) Total() int {
	return c.Tags + c.Comments + c.Bookmarks + c.Assessments
}

// ListAgentRunChanges returns, by run ID, every run that still has a change
// in the case, whatever started it: the service, thorlens-agents or another
// MCP client.
func (s *AnnotationsStore) ListAgentRunChanges() ([]AgentRunChanges, error) {
	rows, err := s.db.Query(`
		SELECT run_id, MAX(scenario_id),
		       COUNT(DISTINCT CASE WHEN kind = 'tag' THEN item END),
		       COUNT(DISTINCT CASE WHEN kind = 'comment' THEN item END),
		       COUNT(DISTINCT CASE WHEN kind = 'bookmark' THEN item END),
		       COUNT(DISTINCT CASE WHEN kind = 'assessment' THEN item END)
		FROM (
			SELECT run_id, scenario_id, annotation_type AS kind,
			       CASE annotation_type
			         WHEN 'tag' THEN event_id || char(31) || value || char(31) || category
			         WHEN 'comment' THEN CAST(annotation_row_id AS TEXT)
			         ELSE event_id || char(31) || category
			       END AS item
			FROM annotation_provenance WHERE reverted_at IS NULL
			UNION ALL
			SELECT run_id, scenario_id, 'assessment', CAST(id AS TEXT)
			FROM ai_assessments WHERE reverted_at IS NULL
		)
		GROUP BY run_id
		ORDER BY run_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []AgentRunChanges{}
	for rows.Next() {
		var run AgentRunChanges
		if err := rows.Scan(&run.RunID, &run.ScenarioID, &run.Tags, &run.Comments, &run.Bookmarks, &run.Assessments); err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

func (s *AnnotationsStore) agentRunAssessments(runID string) ([]AgentRunAssessment, error) {
	rows, err := s.db.Query(`
		SELECT event_id, verdict, confidence, dry_run
		FROM ai_assessments
		WHERE run_id = ? AND reverted_at IS NULL
		ORDER BY event_id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	assessments := []AgentRunAssessment{}
	for rows.Next() {
		var assessment AgentRunAssessment
		if err := rows.Scan(&assessment.EventID, &assessment.Verdict, &assessment.Confidence, &assessment.DryRun); err != nil {
			return nil, err
		}
		assessments = append(assessments, assessment)
	}
	return assessments, rows.Err()
}
