package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

// These tests cover the agent handlers' answers that the other agent API
// tests leave out: the run list's paging and filter, the request errors of the
// run annotations, failing steps and stats queries, malformed configuration
// saves and a scenario request without a path.

// The run list is newest first. limit caps it and falls back to 500 when it is
// not a positive number; status filters it, and a filter that matches nothing
// answers an empty list.
func TestListAgentRunsAnswers(t *testing.T) {
	caseDir := t.TempDir()
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, run := range []struct{ id, status string }{
		{"run-old", "completed"}, {"run-middle", "failed"}, {"run-new", "running"},
	} {
		if err := store.CreateRun(run.id, "Scenario", "scenario.yaml", false); err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateRunStatus(run.id, run.status, ""); err != nil {
			t.Fatal(err)
		}
	}
	execStatusSQL(t, caseDir,
		`UPDATE agent_runs SET started_at = '2026-08-05T10:00:00Z' WHERE run_id = 'run-old'`,
		`UPDATE agent_runs SET started_at = '2026-08-05T11:00:00Z' WHERE run_id = 'run-middle'`,
		`UPDATE agent_runs SET started_at = '2026-08-05T12:00:00Z' WHERE run_id = 'run-new'`,
	)
	handler := &APIHandler{agentService: &AgentService{statusStore: store, workers: make(map[string]*AgentWorker)}}
	list := func(query string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleListAgentRuns, http.MethodGet, "/api/agents/runs"+query, "", "")
	}
	listedIDs := func(query string) string {
		t.Helper()
		response := list(query)
		var runs []status.AgentRun
		if err := json.Unmarshal(response.Body.Bytes(), &runs); err != nil || response.Code != http.StatusOK {
			t.Fatalf("list%s: status %d, body %s, decode error %v", query, response.Code, response.Body.String(), err)
		}
		ids := make([]string, 0, len(runs))
		for _, run := range runs {
			ids = append(ids, run.RunID)
		}
		return strings.Join(ids, ",")
	}

	for _, test := range []struct{ query, want string }{
		{"", "run-new,run-middle,run-old"},
		{"?limit=2", "run-new,run-middle"},
		{"?limit=0", "run-new,run-middle,run-old"},
		{"?limit=-1", "run-new,run-middle,run-old"},
		{"?limit=many", "run-new,run-middle,run-old"},
		{"?status=failed", "run-middle"},
		{"?status=completed&limit=5", "run-old"},
	} {
		if got := listedIDs(test.query); got != test.want {
			t.Errorf("list%s = %s, want %s", test.query, got, test.want)
		}
	}
	requireAgentAnswer(t, "filter without a match", list("?status=pending"), http.StatusOK, `[]`)

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	requireAgentError(t, "store closed", list(""), http.StatusInternalServerError)
}

// The run annotations need the annotations store, a positive limit and a known
// annotation type; a run without annotations answers an empty list.
func TestAgentRunAnnotationsAnswers(t *testing.T) {
	caseDir := t.TempDir()
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = annotations.Close() })
	for _, runID := range []string{"run-annotated", "run-clean"} {
		if err := store.CreateRunWithScenarioID(runID, "scenario-1", "Scenario", "scenario.yaml", false); err != nil {
			t.Fatal(err)
		}
	}
	provenance := storage.AnnotationProvenance{RunID: "run-annotated", ScenarioID: "scenario-1"}
	for _, add := range []func() error{
		func() error { return annotations.AddTagWithProvenance("event-1", "suspicious", provenance) },
		func() error { return annotations.AddTagWithProvenance("event-2", "correlated", provenance) },
		func() error { return annotations.AddCommentWithProvenance("event-1", "Looks odd", provenance) },
	} {
		if err := add(); err != nil {
			t.Fatal(err)
		}
	}
	service := &AgentService{statusStore: store, workers: make(map[string]*AgentWorker)}
	handler := &APIHandler{annotations: annotations, agentService: service}
	get := func(handler *APIHandler, runID, query string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleGetAgentRunAnnotations, http.MethodGet,
			"/api/agents/runs/"+runID+"/annotations"+query, runID, "")
	}
	count := func(query string) (int, []string) {
		t.Helper()
		response := get(handler, "run-annotated", query)
		var answer struct {
			RunID       string `json:"run_id"`
			Count       int    `json:"count"`
			Annotations []struct {
				AnnotationType string `json:"annotation_type"`
			} `json:"annotations"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil || response.Code != http.StatusOK {
			t.Fatalf("annotations%s: status %d, body %s, decode error %v", query, response.Code, response.Body.String(), err)
		}
		if answer.RunID != "run-annotated" || answer.Count != len(answer.Annotations) {
			t.Errorf("annotations%s: run %q, count %d for %d annotations", query, answer.RunID, answer.Count, len(answer.Annotations))
		}
		types := make([]string, 0, len(answer.Annotations))
		for _, annotation := range answer.Annotations {
			types = append(types, annotation.AnnotationType)
		}
		return answer.Count, types
	}

	if got, _ := count(""); got != 3 {
		t.Errorf("all annotations = %d, want 3", got)
	}
	if got, _ := count("?limit=2"); got != 2 {
		t.Errorf("annotations with limit 2 = %d, want 2", got)
	}
	if got, types := count("?type=comment"); got != 1 || types[0] != "comment" {
		t.Errorf("comments = %d %v, want the one comment", got, types)
	}
	if got, _ := count("?type=bookmark"); got != 0 {
		t.Errorf("bookmarks = %d, want 0", got)
	}
	requireAgentAnswer(t, "run without annotations", get(handler, "run-clean", ""), http.StatusOK,
		`{"annotations":[],"count":0,"run_id":"run-clean","truncated":false}`)
	for _, query := range []string{"?limit=many", "?limit=0", "?limit=-3"} {
		requireAgentAnswer(t, "limit "+query, get(handler, "run-annotated", query), http.StatusBadRequest,
			`{"error":"limit must be a positive integer"}`)
	}
	requireAgentAnswer(t, "unknown type", get(handler, "run-annotated", "?type=flag"), http.StatusBadRequest,
		`{"error":"type must be tag, comment, or bookmark"}`)
	requireAgentAnswer(t, "unknown run with a bad limit", get(handler, "run-unknown", "?limit=0"), http.StatusNotFound,
		`{"error":"run not found: run-unknown"}`)
	requireAgentAnswer(t, "no annotations store", get(&APIHandler{agentService: service}, "run-annotated", ""),
		http.StatusServiceUnavailable, `{"error":"Annotations store not available"}`)

	if err := annotations.Close(); err != nil {
		t.Fatal(err)
	}
	requireAgentError(t, "annotations store closed", get(handler, "run-annotated", ""), http.StatusInternalServerError)
}

// A steps query that fails for a run that exists is a server error.
func TestAgentRunStepsReportAFailingQuery(t *testing.T) {
	caseDir := t.TempDir()
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.CreateRun("run-1", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	execStatusSQL(t, caseDir, `DROP TABLE agent_steps`)
	handler := &APIHandler{agentService: &AgentService{statusStore: store, workers: make(map[string]*AgentWorker)}}

	requireAgentError(t, "steps", serveAgentRequest(handler.HandleGetAgentRunSteps, http.MethodGet,
		"/api/agents/runs/run-1/steps", "run-1", ""), http.StatusInternalServerError)
}

// A run whose steps or statistics cannot be read answers 500, as /steps and
// /stats do, instead of a run without steps or statistics.
func TestAgentRunReportsFailingStepsAndStatsQueries(t *testing.T) {
	for _, test := range []struct{ name, breakQuery string }{
		{"steps", `DROP TABLE agent_steps`},
		{"stats", `ALTER TABLE agent_stats RENAME COLUMN updated_at TO touched_at`},
	} {
		t.Run(test.name, func(t *testing.T) {
			caseDir := t.TempDir()
			store, err := status.NewStatusStore(caseDir)
			if err != nil {
				t.Fatalf("NewStatusStore() error = %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			if err := store.CreateRun("run-1", "Scenario", "scenario.yaml", false); err != nil {
				t.Fatal(err)
			}
			execStatusSQL(t, caseDir, test.breakQuery)
			handler := &APIHandler{agentService: &AgentService{statusStore: store, workers: make(map[string]*AgentWorker)}}

			requireAgentError(t, "run", serveAgentRequest(handler.HandleGetAgentRun, http.MethodGet,
				"/api/agents/runs/run-1", "run-1", ""), http.StatusInternalServerError)
		})
	}
}

// A configuration save whose body is not one known JSON object is refused and
// leaves the stored file alone.
func TestAgentConfigSaveRejectsMalformedBodies(t *testing.T) {
	restoreCWD := chdirTemp(t)
	defer restoreCWD()
	const stored = "default_provider: ollama\nproviders:\n  ollama:\n    enabled: true\n    model: stored-model\n"
	writeAgentConfigFile(t, stored)
	handler := &APIHandler{agentService: &AgentService{}}

	for _, test := range []struct{ name, body string }{
		{"misspelled field", `{"default_provder":"ollama"}`},
		{"second JSON value", `{} {}`},
		{"not JSON", `default_provider: ollama`},
		{"empty body", ``},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := serveAgentRequest(handler.HandleSaveAgentConfig, http.MethodPost, "/api/agents/config", "", test.body)
			requireAgentError(t, "save", response, http.StatusBadRequest)
			if !strings.Contains(response.Body.String(), "Invalid request: ") {
				t.Errorf("save: body = %s, want an invalid request", response.Body.String())
			}
			if got := readAgentConfigFile(t); got != stored {
				t.Errorf("stored config changed to:\n%s", got)
			}
		})
	}
}

// Reading or saving a scenario needs its path.
func TestScenarioEditorNeedsAPath(t *testing.T) {
	handler := &APIHandler{agentService: &AgentService{scenarioDir: t.TempDir()}}
	requireAgentAnswer(t, "get", serveAgentRequest(handler.HandleGetScenario, http.MethodGet,
		"/api/agents/scenarios/content", "", ""), http.StatusBadRequest, `{"error":"path is required"}`)
	requireAgentAnswer(t, "save", serveAgentRequest(handler.HandleSaveScenario, http.MethodPut,
		"/api/agents/scenarios/content?path=", "", `{"content":""}`), http.StatusBadRequest, `{"error":"path is required"}`)
}
