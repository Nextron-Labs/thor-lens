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

// The Start Agent dialog shows the budget a run starts with and matches past
// runs to the scenario by its id: each entry carries both, the budget being
// the file's limits with the runtime defaults for the ones it leaves out.
func TestScenarioListReportsIDAndEffectiveLimits(t *testing.T) {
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
		Scenarios []struct {
			Path            string         `json:"path"`
			ID              string         `json:"id"`
			EffectiveLimits map[string]any `json:"effective_limits"`
		} `json:"scenarios"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode scenario list: %v", err)
	}
	want := map[string]struct {
		id     string
		limits map[string]any
	}{
		// No limits section: every runtime default.
		"goals-without-limits.yaml": {"goals-without-limits", map[string]any{
			"max_runtime_seconds": float64(1800), "max_llm_calls": float64(100), "max_llm_tokens": float64(750000), "max_actions": float64(500),
			"max_steps": float64(1000), "max_depth": float64(4),
		}},
		// max_total_actions and max_runtime declared; max_steps only in prose.
		"comment-in-prose.yaml": {"comment-in-prose", map[string]any{
			"max_runtime_seconds": float64(900), "max_llm_calls": float64(100), "max_llm_tokens": float64(750000), "max_actions": float64(25),
			"max_steps": float64(1000), "max_depth": float64(4),
		}},
	}
	if len(response.Scenarios) != len(want) {
		t.Fatalf("scenarios = %+v, want %d", response.Scenarios, len(want))
	}
	for _, info := range response.Scenarios {
		expected, ok := want[info.Path]
		if !ok {
			t.Errorf("unexpected scenario %q", info.Path)
			continue
		}
		if info.ID != expected.id {
			t.Errorf("%s: id = %q, want %q", info.Path, info.ID, expected.id)
		}
		if !reflect.DeepEqual(info.EffectiveLimits, expected.limits) {
			t.Errorf("%s: effective_limits = %v, want %v", info.Path, info.EffectiveLimits, expected.limits)
		}
	}
}
