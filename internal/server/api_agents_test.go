package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testMissionScenario = `version: "1"
id: batch-mission
name: Batch mission
mission: |
  Review the case.
`

// newAgentStartTestHandler returns an API handler whose agent service reads
// the given files from its scenario directory. The MCP URL is never contacted:
// the requests send "config":{}, which enables no LLM provider, so a started
// run fails at once; Close waits for it.
func newAgentStartTestHandler(t *testing.T, scenarios map[string]string) (*APIHandler, *AgentService) {
	t.Helper()
	scenarioDir := t.TempDir()
	for name, content := range scenarios {
		if err := os.WriteFile(filepath.Join(scenarioDir, name), []byte(content), 0o644); err != nil {
			t.Fatalf("write scenario %s: %v", name, err)
		}
	}
	service, err := NewAgentService(t.TempDir(), scenarioDir)
	if err != nil {
		t.Fatalf("NewAgentService() error = %v", err)
	}
	t.Cleanup(func() { _ = service.Close() })
	service.SetMCPServerURL("http://127.0.0.1:1/mcp")
	return &APIHandler{agentService: service}, service
}

// serveAgentRequest calls one agent handler directly. runID, when set, is the
// request's {run_id} path value.
func serveAgentRequest(handle http.HandlerFunc, method, target, runID, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	if runID != "" {
		request.SetPathValue("run_id", runID)
	}
	response := httptest.NewRecorder()
	handle(response, request)
	return response
}

func TestHandleStartBatchAgentRunsReportsScenariosThatDidNotStart(t *testing.T) {
	handler, _ := newAgentStartTestHandler(t, map[string]string{"mission.yaml": testMissionScenario})

	body := `{"scenario_paths":["mission.yaml","missing.yaml"],"dry_run":true,"config":{}}`
	response := serveAgentRequest(handler.HandleStartBatchAgentRuns, http.MethodPost, "/api/agents/runs/batch", "", body)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}

	var result struct {
		RunIDs []string `json:"run_ids"`
		Failed []struct {
			ScenarioPath string `json:"scenario_path"`
			Error        string `json:"error"`
		} `json:"failed"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(result.RunIDs) != 1 {
		t.Fatalf("run_ids = %v, want one started run; body=%s", result.RunIDs, response.Body.String())
	}
	if len(result.Failed) != 1 || result.Failed[0].ScenarioPath != "missing.yaml" || result.Failed[0].Error == "" {
		t.Fatalf("failed = %+v, want missing.yaml with its error; body=%s", result.Failed, response.Body.String())
	}
}

// A misspelled field such as "dryrun" used to be ignored, so the request
// started a live, annotating run instead of the dry run it asked for.
func TestAgentRunStartRejectsUnknownFieldsAndTrailingData(t *testing.T) {
	handler, service := newAgentStartTestHandler(t, map[string]string{"mission.yaml": testMissionScenario})
	oversizedPath := strings.Repeat("a", maxRequestBodyBytes) + ".yaml"
	for _, test := range []struct {
		name   string
		handle http.HandlerFunc
		target string
		body   string
	}{
		{"single, misspelled dry_run", handler.HandleStartAgentRun, "/api/agents/runs",
			`{"scenario_path":"mission.yaml","dryrun":true,"config":{}}`},
		{"single, second JSON value", handler.HandleStartAgentRun, "/api/agents/runs",
			`{"scenario_path":"mission.yaml","dry_run":true,"config":{}} {}`},
		{"single, body over the size limit", handler.HandleStartAgentRun, "/api/agents/runs",
			`{"scenario_path":"` + oversizedPath + `","dry_run":true,"config":{}}`},
		{"batch, misspelled dry_run", handler.HandleStartBatchAgentRuns, "/api/agents/runs/batch",
			`{"scenario_paths":["mission.yaml"],"dryrun":true,"config":{}}`},
		{"batch, second JSON value", handler.HandleStartBatchAgentRuns, "/api/agents/runs/batch",
			`{"scenario_paths":["mission.yaml"],"dry_run":true,"config":{}} {}`},
		{"batch, body over the size limit", handler.HandleStartBatchAgentRuns, "/api/agents/runs/batch",
			`{"scenario_paths":["` + oversizedPath + `"],"dry_run":true,"config":{}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := serveAgentRequest(test.handle, http.MethodPost, test.target, "", test.body)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%.200s", response.Code, response.Body.String())
			}
		})
	}
	runs, err := service.ListRuns("", 10)
	if err != nil {
		t.Fatalf("ListRuns() error = %v", err)
	}
	if len(runs) != 0 {
		t.Fatalf("rejected requests started %d run(s); first dry_run=%v", len(runs), runs[0].DryRun)
	}
}
