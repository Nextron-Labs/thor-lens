package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

func TestAgentServiceReturnsPersistedThinkingAfterCompletion(t *testing.T) {
	store, err := status.NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.CreateRunWithScenarioID("run-complete", "scenario-1", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatalf("CreateRunWithScenarioID() error = %v", err)
	}
	if err := store.SaveInvestigationTrace("run-complete", []status.InvestigationTraceEntry{
		{
			Timestamp: time.Date(2026, time.August, 5, 11, 0, 0, 0, time.UTC),
			Phase:     "querying",
			Kind:      "query",
			Summary:   "Executing query",
			Query:     "score_min=60",
		},
	}); err != nil {
		t.Fatalf("SaveInvestigationTrace() error = %v", err)
	}
	if err := store.UpdateRunStatus("run-complete", "completed", ""); err != nil {
		t.Fatalf("UpdateRunStatus() error = %v", err)
	}

	service := &AgentService{statusStore: store, workers: make(map[string]*AgentWorker)}
	entries, err := service.GetThinkingLog("run-complete", 50)
	if err != nil {
		t.Fatalf("GetThinkingLog() error = %v", err)
	}
	if len(entries) != 1 || entries[0].Kind != "query" || entries[0].Query != "score_min=60" {
		t.Fatalf("persisted thinking entries = %#v", entries)
	}
}

func TestAgentServiceStopRunCancelsMissingWorkerRecord(t *testing.T) {
	store, err := status.NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const runID = "run-orphaned"
	if err := store.CreateRun(runID, "Orphaned run", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateRunStatus(runID, "running", ""); err != nil {
		t.Fatal(err)
	}

	service := &AgentService{statusStore: store, workers: make(map[string]*AgentWorker)}
	if err := service.StopRun(runID); err != nil {
		t.Fatalf("StopRun() error = %v", err)
	}
	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "cancelled" || run.CompletedAt == nil || run.ErrorMessage != orphanedWorkerMessage {
		t.Fatalf("orphaned run = %#v", run)
	}
}

func TestAgentServiceStopRunRetainsWorkerUntilExecutionReturns(t *testing.T) {
	store, err := status.NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const runID = "run-stopping"
	if err := store.CreateRun(runID, "Stopping", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateRunStatus(runID, "running", ""); err != nil {
		t.Fatal(err)
	}
	worker := NewAgentWorker(runID, nil, "scenario.yaml", nil, store, false, 0)
	runCtx, cancelRun := context.WithCancel(context.Background())
	worker.SetRunCancel(cancelRun)
	service := &AgentService{statusStore: store, workers: map[string]*AgentWorker{runID: worker}}

	if err := service.StopRun(runID); err != nil {
		t.Fatalf("StopRun() error = %v", err)
	}
	if runCtx.Err() != context.Canceled {
		t.Fatalf("run context error = %v, want context.Canceled", runCtx.Err())
	}
	if got := service.ActiveRunCount(); got != 1 {
		t.Fatalf("active run count while worker is stopping = %d, want 1", got)
	}
}

func TestAgentServiceStopRunDoesNotOverwriteCompletedWorker(t *testing.T) {
	store, err := status.NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const runID = "run-completed-before-stop"
	if err := store.CreateRun(runID, "Already complete", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateRunStatus(runID, "completed", ""); err != nil {
		t.Fatal(err)
	}
	worker := NewAgentWorker(runID, nil, "scenario.yaml", nil, store, false, 0)
	service := &AgentService{statusStore: store, workers: map[string]*AgentWorker{runID: worker}}

	if err := service.StopRun(runID); err != nil {
		t.Fatalf("StopRun() error = %v", err)
	}
	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "completed" || run.ErrorMessage != "" {
		t.Fatalf("completed run was overwritten by late stop: %#v", run)
	}
}

func TestAgentServiceDeleteRunWaitsForExecutionReturn(t *testing.T) {
	store, err := status.NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const runID = "run-delete-waits"
	if err := store.CreateRun(runID, "Delete waits", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	worker := NewAgentWorker(runID, nil, "scenario.yaml", nil, store, false, 0)
	runCtx, cancelRun := context.WithCancel(context.Background())
	worker.SetRunCancel(cancelRun)
	service := &AgentService{statusStore: store, workers: map[string]*AgentWorker{runID: worker}}

	deleteDone := make(chan error, 1)
	go func() { deleteDone <- service.DeleteRun(runID) }()
	select {
	case <-runCtx.Done():
	case <-time.After(testWaitTimeout):
		t.Fatal("DeleteRun did not cancel the worker")
	}
	select {
	case err := <-deleteDone:
		t.Fatalf("DeleteRun returned before worker execution ended: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	service.mu.Lock()
	delete(service.workers, runID)
	service.mu.Unlock()
	worker.markDone()
	select {
	case err := <-deleteDone:
		if err != nil {
			t.Fatalf("DeleteRun() error = %v", err)
		}
	case <-time.After(testWaitTimeout):
		t.Fatal("DeleteRun did not return after worker execution ended")
	}
	if _, err := store.GetRun(runID); err == nil {
		t.Fatal("DeleteRun retained the completed run record")
	}
}

func TestNewAgentServiceReconcilesRunsFromPreviousProcess(t *testing.T) {
	caseDir := t.TempDir()
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateRun("run-interrupted", "Interrupted", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateRunStatus("run-interrupted", "running", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	service, err := NewAgentService(caseDir, t.TempDir())
	if err != nil {
		t.Fatalf("NewAgentService() error = %v", err)
	}
	t.Cleanup(func() { _ = service.Close() })
	run, err := service.GetRunStatus("run-interrupted")
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "cancelled" || run.ErrorMessage != restartInterruptionMessage {
		t.Fatalf("reconciled run = %#v", run)
	}
}

func TestAgentRunAPIsExposeLLMTelemetry(t *testing.T) {
	statusStore, err := status.NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = statusStore.Close() })
	const runID = "run-telemetry"
	wantLimits := status.AgentRunLimits{
		MaxRuntimeSeconds: 3600,
		MaxLLMCalls:       300,
		MaxActions:        50,
		MaxSteps:          360,
		MaxDepth:          5,
	}
	if err := statusStore.CreateRunWithLimits(runID, "scenario-1", "Scenario", "scenario.yaml", false, wantLimits); err != nil {
		t.Fatal(err)
	}
	if err := statusStore.UpdateRunLLM(runID, "openrouter", "provider/resolved-model"); err != nil {
		t.Fatal(err)
	}
	wantStats := status.AgentStats{
		LLMCalls:     3,
		HTTPRequests: 5,
		InputTokens:  1200,
		OutputTokens: 300,
		TotalTokens:  1500,
	}
	if err := statusStore.UpdateStats(runID, wantStats); err != nil {
		t.Fatal(err)
	}

	handler := &APIHandler{agentService: &AgentService{
		statusStore: statusStore,
		workers:     make(map[string]*AgentWorker),
	}}

	runRequest := httptest.NewRequest(http.MethodGet, "/api/agents/runs/"+runID, nil)
	runRequest.SetPathValue("run_id", runID)
	runResponse := httptest.NewRecorder()
	handler.HandleGetAgentRun(runResponse, runRequest)
	if runResponse.Code != http.StatusOK {
		t.Fatalf("run status = %d body=%s", runResponse.Code, runResponse.Body.String())
	}
	var runPayload struct {
		LLMProvider string                 `json:"llm_provider"`
		LLMModel    string                 `json:"llm_model"`
		Limits      *status.AgentRunLimits `json:"limits"`
		Stats       status.AgentStats      `json:"stats"`
	}
	if err := json.Unmarshal(runResponse.Body.Bytes(), &runPayload); err != nil {
		t.Fatalf("decode run response: %v", err)
	}
	if runPayload.LLMProvider != "openrouter" || runPayload.LLMModel != "provider/resolved-model" ||
		runPayload.Limits == nil || *runPayload.Limits != wantLimits ||
		runPayload.Stats.HTTPRequests != wantStats.HTTPRequests || runPayload.Stats.TotalTokens != wantStats.TotalTokens {
		t.Fatalf("run payload = %#v", runPayload)
	}

	statsRequest := httptest.NewRequest(http.MethodGet, "/api/agents/runs/"+runID+"/stats", nil)
	statsRequest.SetPathValue("run_id", runID)
	statsResponse := httptest.NewRecorder()
	handler.HandleGetAgentRunStats(statsResponse, statsRequest)
	if statsResponse.Code != http.StatusOK {
		t.Fatalf("stats status = %d body=%s", statsResponse.Code, statsResponse.Body.String())
	}
	var statsPayload status.AgentStats
	if err := json.Unmarshal(statsResponse.Body.Bytes(), &statsPayload); err != nil {
		t.Fatalf("decode stats response: %v", err)
	}
	if statsPayload.HTTPRequests != wantStats.HTTPRequests || statsPayload.InputTokens != wantStats.InputTokens ||
		statsPayload.OutputTokens != wantStats.OutputTokens || statsPayload.TotalTokens != wantStats.TotalTokens {
		t.Fatalf("stats payload = %#v", statsPayload)
	}
}

func TestHandleGetAgentRunAnnotationsFiltersByRunAndType(t *testing.T) {
	caseDir := t.TempDir()
	statusStore, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = statusStore.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = annotations.Close() })

	if err := statusStore.CreateRunWithScenarioID("run-1", "scenario-1", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	if err := statusStore.CreateRunWithScenarioID("run-2", "scenario-2", "Scenario 2", "scenario-2.yaml", false); err != nil {
		t.Fatal(err)
	}
	if err := annotations.AddTagWithProvenance("event-1", "correlated", storage.AnnotationProvenance{
		RunID: "run-1", ScenarioID: "scenario-1", SeedEventID: "seed-1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := annotations.AddCommentWithProvenance("event-1", "comment", storage.AnnotationProvenance{
		RunID: "run-1", ScenarioID: "scenario-1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := annotations.AddTagWithProvenance("event-2", "other", storage.AnnotationProvenance{
		RunID: "run-2", ScenarioID: "scenario-2",
	}); err != nil {
		t.Fatal(err)
	}

	handler := &APIHandler{
		annotations: annotations,
		agentService: &AgentService{
			statusStore: statusStore,
			workers:     make(map[string]*AgentWorker),
		},
	}
	request := httptest.NewRequest(http.MethodGet, "/api/agents/runs/run-1/annotations?type=tag", nil)
	request.SetPathValue("run_id", "run-1")
	response := httptest.NewRecorder()
	handler.HandleGetAgentRunAnnotations(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	var payload struct {
		RunID       string                               `json:"run_id"`
		Annotations []storage.AnnotationProvenanceRecord `json:"annotations"`
		Count       int                                  `json:"count"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if payload.RunID != "run-1" || payload.Count != 1 || len(payload.Annotations) != 1 {
		t.Fatalf("payload = %#v", payload)
	}
	if payload.Annotations[0].AnnotationType != "tag" || payload.Annotations[0].Provenance.SeedEventID != "seed-1" {
		t.Fatalf("annotation = %#v", payload.Annotations[0])
	}
}

// GET /api/agents/runs/{run_id}/annotations says when records follow the
// ones it returns, and after_id reads them.
func TestHandleGetAgentRunAnnotationsPagesByID(t *testing.T) {
	caseDir := t.TempDir()
	statusStore, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = statusStore.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = annotations.Close() })
	if err := statusStore.CreateRunWithScenarioID("run-1", "scenario-1", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	provenance := storage.AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1"}
	for _, tag := range []string{"first", "second", "third"} {
		if err := annotations.AddTagWithProvenance("event-1", tag, provenance); err != nil {
			t.Fatal(err)
		}
	}
	handler := &APIHandler{
		annotations: annotations,
		agentService: &AgentService{
			statusStore: statusStore,
			workers:     make(map[string]*AgentWorker),
		},
	}
	type page struct {
		Annotations []storage.AnnotationProvenanceRecord `json:"annotations"`
		Count       int                                  `json:"count"`
		Truncated   bool                                 `json:"truncated"`
	}
	get := func(query string) (int, page, string) {
		request := httptest.NewRequest(http.MethodGet, "/api/agents/runs/run-1/annotations?"+query, nil)
		request.SetPathValue("run_id", "run-1")
		response := httptest.NewRecorder()
		handler.HandleGetAgentRunAnnotations(response, request)
		var payload page
		if response.Code == http.StatusOK {
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode %s: %v", query, err)
			}
		}
		return response.Code, payload, response.Body.String()
	}
	values := func(records []storage.AnnotationProvenanceRecord) []string {
		got := make([]string, 0, len(records))
		for _, record := range records {
			got = append(got, record.Value)
		}
		return got
	}

	for _, test := range []struct {
		name, query string
		want        []string
		truncated   bool
	}{
		{"every record", "", []string{"first", "second", "third"}, false},
		{"limit below the records", "limit=2", []string{"first", "second"}, true},
		{"limit at the records", "limit=3", []string{"first", "second", "third"}, false},
	} {
		code, payload, body := get(test.query)
		if code != http.StatusOK {
			t.Fatalf("%s: status = %d body=%s", test.name, code, body)
		}
		if got := values(payload.Annotations); !slices.Equal(got, test.want) || payload.Count != len(test.want) || payload.Truncated != test.truncated {
			t.Fatalf("%s: annotations %q, count %d, truncated %v; want %q, %d, %v",
				test.name, got, payload.Count, payload.Truncated, test.want, len(test.want), test.truncated)
		}
	}

	_, first, _ := get("limit=2")
	code, next, body := get(fmt.Sprintf("limit=2&after_id=%d", first.Annotations[1].ID))
	if code != http.StatusOK {
		t.Fatalf("next page: status = %d body=%s", code, body)
	}
	if got := values(next.Annotations); !slices.Equal(got, []string{"third"}) || next.Truncated {
		t.Fatalf("next page = %q, truncated %v; want [third], false", got, next.Truncated)
	}

	for _, query := range []string{"after_id=-1", "after_id=x"} {
		if code, _, body := get(query); code != http.StatusBadRequest || !strings.Contains(body, "after_id") {
			t.Fatalf("%s: status = %d body=%s; want 400 naming after_id", query, code, body)
		}
	}
}

func TestHandleRevertAgentRunAnnotationsKeepsAuditRun(t *testing.T) {
	caseDir := t.TempDir()
	statusStore, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = statusStore.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = annotations.Close() })

	const runID = "run-revert"
	if err := statusStore.CreateRunWithScenarioID(runID, "scenario-1", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	if err := statusStore.UpdateRunStatus(runID, "completed", ""); err != nil {
		t.Fatal(err)
	}
	provenance := storage.AnnotationProvenance{RunID: runID, ScenarioID: "scenario-1"}
	if err := annotations.AddTagWithProvenance("event-1", "correlated", provenance); err != nil {
		t.Fatal(err)
	}
	if err := annotations.AddCommentWithProvenance("event-1", "agent comment", provenance); err != nil {
		t.Fatal(err)
	}

	handler := &APIHandler{
		annotations: annotations,
		agentService: &AgentService{
			statusStore: statusStore,
			workers:     make(map[string]*AgentWorker),
			annotations: annotations,
		},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/agents/runs/"+runID+"/revert-annotations", nil)
	request.SetPathValue("run_id", runID)
	response := httptest.NewRecorder()
	handler.HandleRevertAgentRunAnnotations(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	var payload struct {
		Status string                              `json:"status"`
		Result storage.AgentAnnotationRevertResult `json:"result"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Status != "completed" || payload.Result.TagsRemoved != 1 || payload.Result.CommentsRemoved != 1 {
		t.Fatalf("payload = %#v", payload)
	}
	run, err := statusStore.GetRun(runID)
	if err != nil {
		t.Fatalf("audit run was deleted: %v", err)
	}
	if run.AnnotationRevertStatus != "completed" || run.AnnotationsRevertedAt == nil {
		t.Fatalf("run revert state = %#v", run)
	}
	current, err := annotations.GetAnnotationProvenance(storage.AnnotationProvenanceFilter{
		RunID: runID, CurrentOnly: true,
	})
	if err != nil || len(current) != 0 {
		t.Fatalf("current annotations = %#v, err=%v", current, err)
	}

	retry := httptest.NewRecorder()
	handler.HandleRevertAgentRunAnnotations(retry, request)
	if retry.Code != http.StatusConflict {
		t.Fatalf("retry status = %d, want conflict; body=%s", retry.Code, retry.Body.String())
	}
}
