package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// A registration of another client lives while the run calls with its token:
// it expires after externalRunIdleTimeout without one, and touch renews it.
// A built-in run never expires and cannot be ended over MCP.
func TestAgentRunRegistryExpiresIdleExternalRuns(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	registry := newAgentRunRegistry()
	registry.now = func() time.Time { return now }

	runID, token, err := registry.Begin("triage")
	if err != nil || !strings.HasPrefix(runID, "mcp-run-") || len(token) != 64 {
		t.Fatalf("Begin = %q, %q, %v; want an mcp-run- ID and a 64-digit token", runID, token, err)
	}
	builtInToken, err := registry.register("run-built-in", "triage", false)
	if err != nil {
		t.Fatal(err)
	}

	now = now.Add(externalRunIdleTimeout - time.Second)
	registry.touch(token)
	now = now.Add(externalRunIdleTimeout - time.Second)
	if err := registry.Verify(runID, "triage", token); err != nil {
		t.Fatalf("Verify after a renewing call = %v, want accepted", err)
	}
	now = now.Add(externalRunIdleTimeout + time.Second)
	if err := registry.Verify(runID, "triage", token); err == nil || !strings.Contains(err.Error(), "not a registered, running agent run") {
		t.Fatalf("Verify of an idle run = %v, want it expired", err)
	}
	if err := registry.Verify("run-built-in", "triage", builtInToken); err != nil {
		t.Fatalf("Verify of an idle built-in run = %v, want accepted", err)
	}
	if err := registry.End("run-built-in", builtInToken); err == nil {
		t.Fatal("End of a built-in run was accepted")
	}
	if !registry.unregister("run-built-in") || registry.Verify("run-built-in", "triage", builtInToken) == nil {
		t.Fatal("a built-in run stayed registered after its worker ended")
	}
}

// The undo preview reports what the undo then does, the Case lanes the run's
// events leave, and changes nothing; the runs without a record are listed
// until they are undone, and the undo ends a registered run's registration.
func TestRevertPreviewListAndRevocationOfAnExternalRun(t *testing.T) {
	service, host, eventID := newProvenanceService(t)
	var registration struct {
		RunID    string `json:"run_id"`
		RunToken string `json:"run_token"`
	}
	begun := callProvenanceTool(t, service, "", "begin_agent_run", map[string]any{"scenario_id": "triage"})
	if begun.IsError || json.Unmarshal([]byte(begun.Text), &registration) != nil {
		t.Fatalf("begin_agent_run = %+v", begun)
	}
	tag := func(value string) provenanceToolResult {
		return callProvenanceTool(t, service, registration.RunToken, "add_tag", map[string]any{
			"event_id": eventID, "tag": value, "run_id": registration.RunID, "scenario_id": "triage",
		})
	}
	if result := tag("external"); result.IsError {
		t.Fatalf("add_tag = %+v", result)
	}
	if _, _, err := host.runtime.annotations.UpsertAIAssessmentWithOutcome(storage.AIAssessment{
		EventID: eventID, RunID: registration.RunID, ScenarioID: "triage", Verdict: storage.AIAssessmentVerdictMalicious,
		Confidence: 0.9, Summary: "malicious", SchemaVersion: 1,
	}); err != nil {
		t.Fatal(err)
	}
	get := func(path string, into any) {
		t.Helper()
		response, err := http.Get(service.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		raw, _ := io.ReadAll(response.Body)
		if response.StatusCode != http.StatusOK || json.Unmarshal(raw, into) != nil {
			t.Fatalf("GET %s = %d %s", path, response.StatusCode, raw)
		}
	}

	var listed struct {
		Runs []storage.AgentRunChanges `json:"runs"`
	}
	get("/api/agents/annotation-runs", &listed)
	want := storage.AgentRunChanges{RunID: registration.RunID, ScenarioID: "triage", Tags: 1, Assessments: 1}
	if len(listed.Runs) != 1 || listed.Runs[0] != want {
		t.Fatalf("annotation-only runs = %+v, want [%+v]", listed.Runs, want)
	}
	var preview struct {
		Result    storage.AgentAnnotationRevertResult `json:"result"`
		LaneExits map[string]int                      `json:"lane_exits"`
	}
	get("/api/agents/runs/"+registration.RunID+"/revert-preview", &preview)
	if preview.Result.TagsRemoved != 1 || preview.Result.AssessmentsReverted != 1 || len(preview.LaneExits) != 1 || preview.LaneExits[caseLaneActionable] != 1 {
		// The event scores 80: a benign verdict would leave it in Needs review
		// before and after the undo, so a harmful one shows the lane it leaves.
		t.Fatalf("preview = %+v, want 1 tag, 1 assessment and 1 event leaving Actionable", preview)
	}
	if tags := eventTagValues(t, service, eventID); len(tags) != 1 {
		t.Fatalf("event tags after the preview = %v, want the run's tag", tags)
	}

	response, err := http.Post(service.URL+"/api/agents/runs/"+registration.RunID+"/revert-annotations", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	var reverted struct {
		Result storage.AgentAnnotationRevertResult `json:"result"`
	}
	raw, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK || json.Unmarshal(raw, &reverted) != nil || reverted.Result != preview.Result {
		t.Fatalf("revert = %d %s, want the previewed result %+v", response.StatusCode, raw, preview.Result)
	}
	if result := tag("after-undo"); !result.IsError {
		t.Fatalf("add_tag after the undo = %+v, want the run's registration ended", result)
	}
	get("/api/agents/annotation-runs", &listed)
	if len(listed.Runs) != 0 {
		t.Fatalf("annotation-only runs after the undo = %+v, want none", listed.Runs)
	}
}
