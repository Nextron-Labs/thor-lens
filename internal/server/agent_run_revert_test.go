package server

import (
	"net/http"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

// A run whose annotations the analyst removed after it ended has nothing left
// in the case, so undoing it is complete. Only a run that left no provenance at
// all, written by an earlier version, has the annotations its record counts
// reported as skipped (TestRevertAgentRunAnnotationsAnswers).
func TestRevertIsCompleteWhenTheAnalystRemovedEverythingOfTheRun(t *testing.T) {
	caseDir := t.TempDir()
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = annotations.Close() })

	const runID = "run-cleaned-up"
	if err := store.CreateRunWithScenarioID(runID, "scenario-1", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateRunStatus(runID, "completed", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateStats(runID, status.AgentStats{TagsApplied: 2}); err != nil {
		t.Fatal(err)
	}
	provenance := storage.AnnotationProvenance{RunID: runID, ScenarioID: "scenario-1"}
	for _, event := range []string{"event-1", "event-2"} {
		if err := annotations.AddTagWithProvenance(event, "agent-noise", provenance); err != nil {
			t.Fatal(err)
		}
		// The analyst removes the agent tag, which ends the run's claim on it.
		if err := annotations.DeleteTagWithCategory(event, "agent-noise", storage.AnnotationCategoryAgent); err != nil {
			t.Fatal(err)
		}
	}

	handler := &APIHandler{annotations: annotations, agentService: &AgentService{
		statusStore: store, workers: make(map[string]*AgentWorker), annotations: annotations,
	}}
	const nothingLeft = `{"run_id": "run-cleaned-up", "assessments_reverted": 0, "tags_removed": 0, "tags_preserved": 0,
		"comments_removed": 0, "bookmarks_removed": 0, "bookmarks_restored": 0, "bookmarks_preserved": 0,
		"skipped": 0, "exclusion_filters_removed": 0}`
	requireAgentAnswer(t, "preview", serveAgentRequest(handler.HandleGetAgentRunRevertPreview, http.MethodGet,
		"/api/agents/runs/"+runID+"/revert-preview", runID, ""), http.StatusOK,
		`{"lane_exits": {}, "result": `+nothingLeft+`, "run_id": "run-cleaned-up"}`)
	requireAgentAnswer(t, "revert", serveAgentRequest(handler.HandleRevertAgentRunAnnotations, http.MethodPost,
		"/api/agents/runs/"+runID+"/revert-annotations", runID, ""), http.StatusOK,
		`{"result": `+nothingLeft+`, "status": "completed"}`)
	if run, err := store.GetRun(runID); err != nil || run.AnnotationRevertStatus != "completed" {
		t.Fatalf("run after the undo = %+v (err %v), want revert status completed", run, err)
	}
}
