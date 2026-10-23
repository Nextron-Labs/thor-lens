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

func TestHandleStartBatchAgentRunsReportsScenariosThatDidNotStart(t *testing.T) {
	scenarioDir := t.TempDir()
	const missionScenario = `version: "1"
id: batch-mission
name: Batch mission
mission: |
  Review the case.
`
	if err := os.WriteFile(filepath.Join(scenarioDir, "mission.yaml"), []byte(missionScenario), 0o644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}
	service, err := NewAgentService(t.TempDir(), scenarioDir)
	if err != nil {
		t.Fatalf("NewAgentService() error = %v", err)
	}
	// Without an MCP server URL the started worker fails at once; Close waits for it.
	t.Cleanup(func() { _ = service.Close() })
	handler := &APIHandler{agentService: service}

	body := `{"scenario_paths":["mission.yaml","missing.yaml"],"dry_run":true,"config":{}}`
	request := httptest.NewRequest(http.MethodPost, "/api/agents/runs/batch", strings.NewReader(body))
	response := httptest.NewRecorder()
	handler.HandleStartBatchAgentRuns(response, request)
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
