package server

import (
	"net/http"
	"strings"
	"testing"
)

// A start whose limits the run cannot keep as written is refused with 400
// and a message that names the limit, and creates no run. Before, a
// sub-second max_runtime was recorded as 0 and ran for the 30-minute default.
func TestAgentRunStartRefusesLimitsItCannotKeep(t *testing.T) {
	scenario := func(limits string) string {
		return strings.Replace(lifecycleScenario, "deterministic_discovery:", limits+"deterministic_discovery:", 1)
	}
	tests := []struct {
		name    string
		limits  string
		body    string
		wantErr string
	}{
		{name: "sub-second runtime", limits: "limits:\n  max_runtime: 500ms\n", wantErr: `max_runtime \"500ms\"`},
		{name: "fractional runtime", limits: "limits:\n  max_runtime: 1500ms\n", wantErr: `max_runtime \"1500ms\"`},
		{name: "negative runtime", limits: "limits:\n  max_runtime: -5m\n", wantErr: `max_runtime \"-5m\"`},
		{name: "runtime over a day", limits: "limits:\n  max_runtime: 25h\n", wantErr: `max_runtime \"25h\"`},
		{name: "negative call budget", limits: "limits:\n  max_llm_calls: -1\n", wantErr: "max_llm_calls -1"},
		{name: "call budget out of range", limits: "limits:\n  max_llm_calls: 1000000\n", wantErr: "max_llm_calls 1000000"},
		{name: "negative max_actions", body: `{"scenario_path":"limits.yaml","dry_run":true,"max_actions":-3}`, wantErr: "max_actions -3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storeLifecycleConfig(t, "http://127.0.0.1:1")
			handler, service := newAgentStartTestHandler(t, map[string]string{"limits.yaml": scenario(tt.limits)})
			body := tt.body
			if body == "" {
				body = lifecycleStartBody("limits.yaml")
			}

			response := serveAgentRequest(handler.HandleStartAgentRun, http.MethodPost, "/api/agents/runs", "", body)

			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), tt.wantErr) {
				t.Fatalf("start: status = %d, body = %s; want 400 naming %s", response.Code, response.Body.String(), tt.wantErr)
			}
			if runs, err := service.ListRuns("", 10); err != nil || len(runs) != 0 {
				t.Fatalf("runs = %d (error %v), want none", len(runs), err)
			}
		})
	}
}
