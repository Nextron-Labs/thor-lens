package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The scenario Overview shows these values; they must come from the parsed
// scenario, not from text that only looks like YAML keys.
const goalsWithoutLimitsYAML = `version: 1
id: goals-without-limits
name: Goals without limits
annotation_context: human_only
goals:
  - id: find-persistence
    description: Identify persistence mechanisms
    success_criteria: Relevant mechanisms are reviewed
  - id: explain-findings
    description: Explain each finding
    success_criteria: Every assessment has a factual summary
mission: |
  Review the case for persistence mechanisms.
`

const commentInProseYAML = `version: 1
id: comment-in-prose
name: Comment only in prose
limits:
  max_total_actions: 25
  max_runtime: 15m
goals:
  - id: summarize
    description: Summarize the strongest finding
    success_criteria: One factual summary
mission: |
  Summarize the strongest finding. Do not leave a comment on routine events.
  Budget guidance for the analyst, not enforced by the engine:
  max_steps: 9999
`

func TestScenarioListReportsParsedGoalsLimitsAndAnnotationContext(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"goals-without-limits.yaml": goalsWithoutLimitsYAML,
		"comment-in-prose.yaml":     commentInProseYAML,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	handler := &APIHandler{agentService: &AgentService{scenarioDir: root}}

	recorder := httptest.NewRecorder()
	handler.HandleListScenarios(recorder, httptest.NewRequest(http.MethodGet, "/api/agents/scenarios", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("list scenarios status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		Scenarios []map[string]any `json:"scenarios"`
		Errors    []string         `json:"errors"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode scenario list: %v", err)
	}
	if len(response.Errors) != 0 {
		t.Fatalf("scenario list errors = %q, want none", response.Errors)
	}
	byPath := make(map[string]map[string]any, len(response.Scenarios))
	for _, info := range response.Scenarios {
		path, _ := info["path"].(string)
		byPath[path] = info
	}

	tests := []struct {
		path              string
		goalCount         float64
		annotationContext string
		limits            map[string]any
	}{
		{
			// Goals without a limits section: the old Overview counted zero goals.
			path:              "goals-without-limits.yaml",
			goalCount:         2,
			annotationContext: "human_only",
			limits:            nil,
		},
		{
			// "comment" and "max_steps: 9999" appear only in the mission prose,
			// and limits precede goals.
			path:              "comment-in-prose.yaml",
			goalCount:         1,
			annotationContext: "all",
			limits:            map[string]any{"max_total_actions": float64(25), "max_runtime": "15m"},
		},
	}
	for _, test := range tests {
		t.Run(test.path, func(t *testing.T) {
			info, ok := byPath[test.path]
			if !ok {
				t.Fatalf("scenario %q missing from list %v", test.path, response.Scenarios)
			}
			if got, ok := info["goal_count"]; !ok || got != test.goalCount {
				t.Errorf("goal_count = %v (present %t), want %v", got, ok, test.goalCount)
			}
			if got, ok := info["annotation_context"]; !ok || got != test.annotationContext {
				t.Errorf("annotation_context = %v (present %t), want %q", got, ok, test.annotationContext)
			}
			gotLimits, present := info["limits"]
			if test.limits == nil {
				if present {
					t.Errorf("limits = %v, want absent", gotLimits)
				}
				return
			}
			if !reflect.DeepEqual(gotLimits, test.limits) {
				t.Errorf("limits = %v (present %t), want %v", gotLimits, present, test.limits)
			}
		})
	}
}
