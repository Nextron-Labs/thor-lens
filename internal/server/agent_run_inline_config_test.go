package server

import (
	"net/http"
	"strings"
	"testing"
)

// C-03: a run start cannot bring its own provider settings. Before, the
// settings in "config" replaced the stored configuration for that run, so the
// run sent case evidence to whatever base URL the request named.
func TestAgentRunStartRefusesProviderSettingsInTheRequest(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()
	llmEndpoint, received := newRefusingLLM(t)
	lens := newAgentTestLens(t, lifecycleCompletePage)
	handler, service := newAgentStartTestHandler(t, map[string]string{"mission.yaml": testMissionScenario})
	service.SetMCPServerURL(lens.URL + "/mcp")
	inline := `{"default_provider":"ollama","providers":{"ollama":{"enabled":true,"model":"request-model","base_url":"` +
		llmEndpoint.URL + `"}}}`

	for _, test := range []struct {
		name   string
		handle http.HandlerFunc
		target string
		body   string
	}{
		{"single, provider settings", handler.HandleStartAgentRun, "/api/agents/runs",
			`{"scenario_path":"mission.yaml","dry_run":true,"config":` + inline + `}`},
		{"batch, provider settings", handler.HandleStartBatchAgentRuns, "/api/agents/runs/batch",
			`{"scenario_paths":["mission.yaml"],"dry_run":true,"config":` + inline + `}`},
		{"single, empty config", handler.HandleStartAgentRun, "/api/agents/runs",
			`{"scenario_path":"mission.yaml","dry_run":true,"config":{}}`},
		{"batch, null config", handler.HandleStartBatchAgentRuns, "/api/agents/runs/batch",
			`{"scenario_paths":["mission.yaml"],"dry_run":true,"config":null}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := serveAgentRequest(test.handle, http.MethodPost, test.target, "", test.body)
			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "stored agent configuration") {
				t.Errorf("status = %d, body %s; want 400 that points to the stored agent configuration",
					response.Code, response.Body.String())
			}
		})
	}
	waitForAgentWorkers(t, service)
	if got := received(); len(got) != 0 {
		t.Errorf("the base URL named in the request received %d model request(s), want none", len(got))
	}
	if runs, err := service.ListRuns("", 10); err != nil || len(runs) != 0 {
		t.Errorf("runs = %d (error %v), want none", len(runs), err)
	}
}
