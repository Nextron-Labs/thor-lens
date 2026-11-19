package server

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/engine"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

// The tests in this file pin the agent API's answers byte for byte: key order,
// the fields that are left out, and null against an empty list. A change to
// how a handler builds an answer must leave them passing.

// execStatusSQL runs statements on the case's agent status database through a
// second connection. The tests use it to give runs fixed timestamps and to
// recreate a run from before stats rows existed.
func execStatusSQL(t *testing.T, caseDir string, statements ...string) {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(caseDir, "agent_status.sqlite"))
	if err != nil {
		t.Fatalf("open status database: %v", err)
	}
	defer db.Close()
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

// compactGolden drops the layout whitespace of an indented golden; json.Compact
// keeps every other byte, escapes included.
func compactGolden(t *testing.T, golden string) string {
	t.Helper()
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(golden)); err != nil {
		t.Fatalf("golden is not JSON: %v: %s", err, golden)
	}
	return compact.String()
}

// requireAgentAnswer checks the status and that the body is golden, byte for
// byte; the golden may be indented.
func requireAgentAnswer(t *testing.T, what string, response *httptest.ResponseRecorder, want int, golden string) {
	t.Helper()
	compact := compactGolden(t, golden)
	if response.Code != want {
		t.Errorf("%s: status = %d, want %d; body=%s", what, response.Code, want, response.Body.String())
		return
	}
	if got := strings.TrimSuffix(response.Body.String(), "\n"); got != compact {
		t.Errorf("%s: body\n%s\nwant\n%s", what, got, compact)
	}
}

const goldenFullRun = `{
	"annotation_revert_status": "partial",
	"annotations_reverted_at": "2026-08-05T11:00:00Z",
	"completed_at": "2026-08-05T10:30:00Z",
	"dry_run": false,
	"error_message": "LLM call budget reached",
	"limits": {"max_runtime_seconds": 3600, "max_llm_calls": 300, "max_actions": 50, "max_steps": 360, "max_depth": 5},
	"llm_model": "provider/resolved-model",
	"llm_provider": "openrouter",
	"run_id": "run-full",
	"scenario_id": "scenario-1",
	"scenario_name": "Full \u003crun\u003e \u0026 more",
	"scenario_path": "built-in/full.yaml",
	"started_at": "2026-08-05T10:00:00Z",
	"stats": {
		"id": 1, "run_id": "run-full", "events_analyzed": 12, "tags_applied": 2, "comments_added": 1,
		"bookmarks_set": 1, "llm_calls": 3, "http_requests": 5, "input_tokens": 1200, "output_tokens": 300,
		"total_tokens": 1500, "mcp_calls": 7, "todos_processed": 4, "todos_skipped": 1, "todos_failed": 1,
		"steps_taken": 9, "max_depth_reached": 2, "updated_at": "2026-08-05T10:29:00Z"
	},
	"status": "partial",
	"steps": [
		{"id": 1, "run_id": "run-full", "step_index": 0, "step_name": "Find seeds", "step_type": "query",
			"status": "completed", "started_at": "2026-08-05T10:01:00Z", "completed_at": "2026-08-05T10:02:00Z"},
		{"id": 2, "run_id": "run-full", "step_index": 1, "step_name": "Annotate", "step_type": "act",
			"status": "failed", "completed_at": "2026-08-05T10:03:00Z", "error_message": "MCP call failed"}
	]
}`

// A run from before stats rows existed, never started: no stats, no steps,
// and every empty string is still sent.
const goldenLegacyRun = `{
	"annotation_revert_status": "",
	"dry_run": true,
	"llm_model": "",
	"llm_provider": "",
	"run_id": "run-legacy",
	"scenario_id": "",
	"scenario_name": "Legacy run",
	"scenario_path": "legacy.yaml",
	"started_at": "2026-08-05T09:00:00Z",
	"stats": null,
	"status": "pending",
	"steps": null
}`

func TestAgentRunAnswerGolden(t *testing.T) {
	caseDir := t.TempDir()
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const runID = "run-full"
	limits := status.AgentRunLimits{MaxRuntimeSeconds: 3600, MaxLLMCalls: 300, MaxActions: 50, MaxSteps: 360, MaxDepth: 5}
	for _, step := range []func() error{
		func() error {
			return store.CreateRunWithLimits(runID, "scenario-1", "Full <run> & more", "built-in/full.yaml", false, limits)
		},
		func() error { return store.UpdateRunLLM(runID, "openrouter", "provider/resolved-model") },
		func() error { return store.AddStep(runID, 0, "Find seeds", "query") },
		func() error { return store.AddStep(runID, 1, "Annotate", "act") },
		func() error { return store.UpdateStepStatus(runID, 0, "running", "") },
		func() error { return store.UpdateStepStatus(runID, 0, "completed", "") },
		func() error { return store.UpdateStepStatus(runID, 1, "failed", "MCP call failed") },
		func() error {
			return store.UpdateStats(runID, status.AgentStats{
				EventsAnalyzed: 12, TagsApplied: 2, CommentsAdded: 1, BookmarksSet: 1, LLMCalls: 3,
				HTTPRequests: 5, InputTokens: 1200, OutputTokens: 300, TotalTokens: 1500, MCPCalls: 7,
				TodosProcessed: 4, TodosSkipped: 1, TodosFailed: 1, StepsTaken: 9, MaxDepthReached: 2,
			})
		},
		func() error { return store.UpdateRunStatus(runID, "partial", "LLM call budget reached") },
		func() error { return store.MarkRunAnnotationsReverted(runID, "partial") },
		func() error { return store.CreateRun("run-legacy", "Legacy run", "legacy.yaml", true) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	execStatusSQL(t, caseDir,
		`UPDATE agent_runs SET started_at = '2026-08-05T10:00:00Z', completed_at = '2026-08-05T10:30:00Z',
			annotations_reverted_at = '2026-08-05T11:00:00Z' WHERE run_id = 'run-full'`,
		`UPDATE agent_steps SET started_at = '2026-08-05T10:01:00Z', completed_at = '2026-08-05T10:02:00Z'
			WHERE run_id = 'run-full' AND step_index = 0`,
		`UPDATE agent_steps SET completed_at = '2026-08-05T10:03:00Z' WHERE run_id = 'run-full' AND step_index = 1`,
		`UPDATE agent_stats SET updated_at = '2026-08-05T10:29:00Z' WHERE run_id = 'run-full'`,
		// SQLite's CURRENT_TIMESTAMP format, as the column default writes it.
		`UPDATE agent_runs SET started_at = '2026-08-05 09:00:00' WHERE run_id = 'run-legacy'`,
		`DELETE FROM agent_stats WHERE run_id = 'run-legacy'`,
	)

	handler := &APIHandler{agentService: &AgentService{statusStore: store, workers: make(map[string]*AgentWorker)}}
	get := func(runID string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleGetAgentRun, http.MethodGet, "/api/agents/runs/"+runID, runID, "")
	}
	requireAgentAnswer(t, "full run", get("run-full"), http.StatusOK, goldenFullRun)
	requireAgentAnswer(t, "legacy run", get("run-legacy"), http.StatusOK, goldenLegacyRun)
	requireAgentAnswer(t, "unknown run", get("run-unknown"), http.StatusNotFound, `{"error":"run not found: run-unknown"}`)
}

// The durable trace has "sequence"; the live log does not. Both send every
// other field, empty or not, and "result_count" only when it is set. An
// answer from the durable trace also says how many entries it has and
// whether more come before or after the page.
const goldenStoredThinking = `{
	"count": 2,
	"entries": [
		{"decision": "", "details": "score \u003e= 60", "event_id": "evt-1", "kind": "tool_request",
			"metadata": {"filters": ["score"], "limit": 50}, "phase": "querying", "query": "score_min=60",
			"result_count": 3, "sequence": 1, "summary": "Searching \u003cevents\u003e",
			"timestamp": "2026-08-05T11:00:00Z", "todo_id": "todo-1", "tool_name": "search_events"},
		{"decision": "stop", "details": "", "event_id": "", "kind": "decision", "metadata": null,
			"phase": "deciding", "query": "", "result_count": 0, "sequence": 2, "summary": "Done",
			"timestamp": "2026-08-05T11:00:01.5Z", "todo_id": "", "tool_name": ""}
	],
	"more_after": false,
	"more_before": false,
	"total": 2
}`

const goldenStoredThinkingLast = `{
	"count": 1,
	"entries": [
		{"decision": "stop", "details": "", "event_id": "", "kind": "decision", "metadata": null,
			"phase": "deciding", "query": "", "result_count": 0, "sequence": 2, "summary": "Done",
			"timestamp": "2026-08-05T11:00:01.5Z", "todo_id": "", "tool_name": ""}
	],
	"more_after": false,
	"more_before": true,
	"total": 2
}`

const goldenLiveThinking = `{
	"count": 2,
	"entries": [
		{"decision": "", "details": "score \u003e= 60", "event_id": "evt-1", "kind": "tool_request",
			"metadata": {"filters": ["score"], "limit": 50}, "phase": "querying", "query": "score_min=60",
			"result_count": 0, "summary": "Searching \u003cevents\u003e",
			"timestamp": "2026-08-05T11:00:00Z", "todo_id": "todo-1", "tool_name": "search_events"},
		{"decision": "", "details": "", "event_id": "", "kind": "", "metadata": null,
			"phase": "planning", "query": "", "summary": "Planning",
			"timestamp": "2026-08-05T11:00:01.5Z", "todo_id": "", "tool_name": ""}
	]
}`

const goldenLiveThinkingLast = `{
	"count": 1,
	"entries": [
		{"decision": "", "details": "", "event_id": "", "kind": "", "metadata": null,
			"phase": "planning", "query": "", "summary": "Planning",
			"timestamp": "2026-08-05T11:00:01.5Z", "todo_id": "", "tool_name": ""}
	]
}`

// newIdleTestEngine returns an engine that never runs; its MCP and LLM URLs
// are never contacted.
func newIdleTestEngine(t *testing.T) *engine.Engine {
	t.Helper()
	eng, err := engine.NewEngine(engine.EngineConfig{
		MCPServerURL: "http://127.0.0.1:1/mcp",
		LLMProvider:  llm.ProviderOllama,
		LLMConfig:    llm.ProviderConfig{BaseURL: "http://127.0.0.1:1", Model: "test"},
	})
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	return eng
}

func TestAgentThinkingAnswerGolden(t *testing.T) {
	store, err := status.NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	three, zero := 3, 0
	first := time.Date(2026, time.August, 5, 11, 0, 0, 0, time.UTC)
	second := first.Add(1500 * time.Millisecond)

	// A run that has ended: its trace comes from the status store.
	if err := store.CreateRunWithScenarioID("run-stored", "scenario-1", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveInvestigationTrace("run-stored", []status.InvestigationTraceEntry{
		{
			Timestamp: first, Phase: "querying", Kind: "tool_request", Summary: "Searching <events>",
			Details: "score >= 60", EventID: "evt-1", TodoID: "todo-1", ToolName: "search_events",
			Query: "score_min=60", ResultCount: &three, Metadata: map[string]any{"limit": 50, "filters": []any{"score"}},
		},
		{Timestamp: second, Phase: "deciding", Kind: "decision", Summary: "Done", ResultCount: &zero, Decision: "stop"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateRunStatus("run-stored", "completed", ""); err != nil {
		t.Fatal(err)
	}

	// A run whose worker is active: its log comes from the engine.
	worker := NewAgentWorker("run-live", &scenario.Scenario{}, "scenario.yaml", nil, store, false, 0)
	eng := newIdleTestEngine(t)
	if !worker.publishEngine(eng) {
		t.Fatal("engine was not published")
	}
	eng.GetThinkingLog().AddStructured(engine.ThinkingEntry{
		Timestamp: first, Phase: engine.PhaseQuerying, Kind: "tool_request", Summary: "Searching <events>",
		Details: "score >= 60", EventID: "evt-1", TodoID: "todo-1", ToolName: "search_events",
		Query: "score_min=60", ResultCount: &zero, Metadata: map[string]any{"limit": 50, "filters": []any{"score"}},
	})
	eng.GetThinkingLog().AddStructured(engine.ThinkingEntry{Timestamp: second, Phase: engine.PhasePlanning, Summary: "Planning"})

	handler := &APIHandler{agentService: &AgentService{
		statusStore: store,
		workers:     map[string]*AgentWorker{"run-live": worker},
	}}
	thinking := func(runID, query string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleGetAgentThinking, http.MethodGet,
			"/api/agents/runs/"+runID+"/thinking"+query, runID, "")
	}
	requireAgentAnswer(t, "stored trace", thinking("run-stored", ""), http.StatusOK, goldenStoredThinking)
	requireAgentAnswer(t, "stored trace, limit 1", thinking("run-stored", "?limit=1"), http.StatusOK, goldenStoredThinkingLast)
	requireAgentAnswer(t, "stored trace, invalid limit", thinking("run-stored", "?limit=x"), http.StatusOK, goldenStoredThinking)
	requireAgentAnswer(t, "live log", thinking("run-live", ""), http.StatusOK, goldenLiveThinking)
	requireAgentAnswer(t, "live log, limit 1", thinking("run-live", "?limit=1"), http.StatusOK, goldenLiveThinkingLast)
	requireAgentAnswer(t, "live log, zero limit", thinking("run-live", "?limit=0"), http.StatusOK, goldenLiveThinking)
}

func TestAgentProgressAnswers(t *testing.T) {
	store, err := status.NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	starting := NewAgentWorker("run-starting", &scenario.Scenario{}, "scenario.yaml", nil, store, false, 0)
	idle := NewAgentWorker("run-idle", &scenario.Scenario{}, "scenario.yaml", nil, store, false, 0)
	if !idle.publishEngine(newIdleTestEngine(t)) {
		t.Fatal("engine was not published")
	}
	handler := &APIHandler{agentService: &AgentService{
		statusStore: store,
		workers:     map[string]*AgentWorker{"run-starting": starting, "run-idle": idle},
	}}
	progress := func(runID string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleGetAgentProgress, http.MethodGet, "/api/agents/runs/"+runID+"/progress", runID, "")
	}
	requireAgentAnswer(t, "unknown run", progress("run-unknown"), http.StatusNotFound,
		`{"error":"run not found or completed: run-unknown"}`)
	requireAgentAnswer(t, "run without an engine yet", progress("run-starting"), http.StatusOK, `{"status":"no_engine"}`)
	requireAgentAnswer(t, "idle engine", progress("run-idle"), http.StatusOK, `{
		"control_state": "idle", "current_todo": "", "failed": 0, "pending": 0,
		"processed": 0, "skipped": 0, "total_discovered": 0
	}`)
}

// TestRevertAgentRunAnnotationsAnswers covers the revert's refusals and the
// legacy fallback: a run that recorded annotations in its stats but left no
// provenance has them counted as skipped, so its revert is partial.
func TestRevertAgentRunAnnotationsAnswers(t *testing.T) {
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
	for _, run := range []struct {
		id, status string
		dryRun     bool
	}{
		{"run-pending", "", false},
		{"run-running", "running", false},
		{"run-dry", "completed", true},
		{"run-legacy", "completed", false},
		{"run-clean", "failed", false},
		{"run-store-closed", "cancelled", false},
	} {
		if err := store.CreateRunWithScenarioID(run.id, "scenario-1", "Scenario", "scenario.yaml", run.dryRun); err != nil {
			t.Fatal(err)
		}
		if run.status != "" {
			if err := store.UpdateRunStatus(run.id, run.status, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := store.UpdateStats("run-legacy", status.AgentStats{TagsApplied: 2, CommentsAdded: 1, BookmarksSet: 1}); err != nil {
		t.Fatal(err)
	}

	service := &AgentService{statusStore: store, workers: make(map[string]*AgentWorker), annotations: annotations}
	handler := &APIHandler{annotations: annotations, agentService: service}
	revertWith := func(handler *APIHandler, runID string) *httptest.ResponseRecorder {
		return serveAgentRequest(handler.HandleRevertAgentRunAnnotations, http.MethodPost,
			"/api/agents/runs/"+runID+"/revert-annotations", runID, "")
	}
	revert := func(runID string) *httptest.ResponseRecorder { return revertWith(handler, runID) }

	requireAgentAnswer(t, "unknown run", revert("run-unknown"), http.StatusNotFound,
		`{"error":"no run record and no changes in the case for agent run run-unknown"}`)
	for _, runID := range []string{"run-pending", "run-running"} {
		requireAgentAnswer(t, runID, revert(runID), http.StatusConflict,
			`{"error":"stop the agent run before undoing its annotations"}`)
	}
	requireAgentAnswer(t, "dry run", revert("run-dry"), http.StatusBadRequest, `{"error":"dry runs do not change case annotations"}`)
	requireAgentAnswer(t, "legacy run", revert("run-legacy"), http.StatusOK, `{
		"result": {"run_id": "run-legacy", "assessments_reverted": 0, "tags_removed": 0, "tags_preserved": 0,
			"comments_removed": 0, "bookmarks_removed": 0, "bookmarks_restored": 0, "bookmarks_preserved": 0,
			"skipped": 4, "exclusion_filters_removed": 0},
		"status": "partial"
	}`)
	requireAgentAnswer(t, "legacy run, again", revert("run-legacy"), http.StatusConflict,
		`{"error":"annotations for this run have already been undone"}`)
	requireAgentAnswer(t, "run without annotations", revert("run-clean"), http.StatusOK, `{
		"result": {"run_id": "run-clean", "assessments_reverted": 0, "tags_removed": 0, "tags_preserved": 0,
			"comments_removed": 0, "bookmarks_removed": 0, "bookmarks_restored": 0, "bookmarks_preserved": 0,
			"skipped": 0, "exclusion_filters_removed": 0},
		"status": "completed"
	}`)
	for runID, want := range map[string]string{"run-legacy": "partial", "run-clean": "completed"} {
		run, err := store.GetRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		if run.AnnotationRevertStatus != want || run.AnnotationsRevertedAt == nil {
			t.Errorf("%s: revert status = %q at %v, want %q with a time", runID, run.AnnotationRevertStatus, run.AnnotationsRevertedAt, want)
		}
	}

	withoutAnnotations := &APIHandler{agentService: &AgentService{statusStore: store, workers: make(map[string]*AgentWorker)}}
	requireAgentAnswer(t, "no annotations store", revertWith(withoutAnnotations, "run-store-closed"),
		http.StatusServiceUnavailable, `{"error":"Annotations store not available"}`)

	if err := annotations.Close(); err != nil {
		t.Fatal(err)
	}
	requireAgentError(t, "annotations store closed", revert("run-store-closed"), http.StatusInternalServerError)
	if run, err := store.GetRun("run-store-closed"); err != nil || run.AnnotationRevertStatus != "" {
		t.Errorf("failed revert marked the run: %+v, %v", run, err)
	}
}

const goldenScenarioMission = `version: "2"
id: mission
name: Mission <one>
description: Review & report
annotation_context: human_only
limits:
  max_total_actions: 25
goals:
  - id: review
    description: Review the case
    success_criteria: Every finding is reviewed
mission: |
  Review the case.
`

// goldenScenarioList is the answer for the fixture of TestScenarioListAnswerGolden;
// <dir> stands for the scenario directory. A link inside the directory is
// listed under its target's path; a link that leaves the directory, or whose
// target is not a YAML file, is reported after the files that do not validate.
const goldenScenarioList = `{
	"count": 3,
	"directory": "<dir>",
	"errors": [
		"<dir>/broken.yaml: failed to load scenario: failed to parse scenario YAML: yaml: line 1: did not find expected ',' or ']'",
		"<dir>/invalid.yaml: scenario validation failed: scenario id is required",
		"<dir>/escape.yaml: invalid scenario path - scenario path must be inside <dir>",
		"<dir>/text-target.yaml: invalid scenario path - scenario file must have a .yaml or .yml extension"
	],
	"max_active_runs": 4,
	"scenarios": [
		{"id": "mission", "path": "built-in/mission.yaml", "name": "Mission \u003cone\u003e", "description": "Review \u0026 report",
			"version": "2", "steps": 0, "goal_count": 1, "annotation_context": "human_only",
			"limits": {"max_total_actions": 25},
			"effective_limits": {"max_runtime_seconds": 1800, "max_llm_calls": 100, "max_llm_tokens": 750000, "max_actions": 25, "max_steps": 1000, "max_depth": 4}},
		{"id": "mission", "path": "built-in/mission.yaml", "name": "Mission \u003cone\u003e", "description": "Review \u0026 report",
			"version": "2", "steps": 0, "goal_count": 1, "annotation_context": "human_only",
			"limits": {"max_total_actions": 25},
			"effective_limits": {"max_runtime_seconds": 1800, "max_llm_calls": 100, "max_llm_tokens": 750000, "max_actions": 25, "max_steps": 1000, "max_depth": 4}},
		{"id": "batch-mission", "path": "custom/second.yml", "name": "Batch mission", "description": "", "version": "1", "steps": 0,
			"goal_count": 0, "annotation_context": "all",
			"effective_limits": {"max_runtime_seconds": 1800, "max_llm_calls": 100, "max_llm_tokens": 750000, "max_actions": 500, "max_steps": 1000, "max_depth": 4}}
	]
}`

func TestScenarioListAnswerGolden(t *testing.T) {
	root := t.TempDir()
	scenarioDir := filepath.Join(root, "scenarios")
	for path, content := range map[string]string{
		filepath.Join(root, "outside.yaml"):                         testMissionScenario,
		filepath.Join(scenarioDir, "built-in", "mission.yaml"):      goldenScenarioMission,
		filepath.Join(scenarioDir, "custom", "second.yml"):          testMissionScenario,
		filepath.Join(scenarioDir, "broken.yaml"):                   "id: [unclosed\n",
		filepath.Join(scenarioDir, "invalid.yaml"):                  "version: \"1\"\nname: No id\nmission: Review the case.\n",
		filepath.Join(scenarioDir, "notes.txt"):                     testMissionScenario,
		filepath.Join(scenarioDir, ".hidden", "hidden.yaml"):        "id: [unclosed\n",
		filepath.Join(scenarioDir, "test-fixtures", "fixture.yaml"): "id: [unclosed\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"alias.yaml":       filepath.Join("built-in", "mission.yaml"),
		"escape.yaml":      filepath.Join("..", "outside.yaml"),
		"text-target.yaml": "notes.txt",
	} {
		if err := os.Symlink(target, filepath.Join(scenarioDir, link)); err != nil {
			t.Skipf("symbolic links are not available here: %v", err)
		}
	}
	// The service resolves the directory's links when it checks a path, so give
	// it the resolved directory: every path in the answer is then one string.
	resolvedDir, err := filepath.EvalSymlinks(scenarioDir)
	if err != nil {
		t.Fatal(err)
	}

	list := func(dir string) string {
		handler := &APIHandler{agentService: &AgentService{scenarioDir: dir}}
		response := serveAgentRequest(handler.HandleListScenarios, http.MethodGet, "/api/agents/scenarios", "", "")
		if response.Code != http.StatusOK {
			t.Fatalf("list %s: status = %d body=%s", dir, response.Code, response.Body.String())
		}
		// The answer holds dir as a JSON string, which on Windows has \\ for
		// each separator; the golden writes / after <dir>.
		body := response.Body.String()
		for _, replace := range [][2]string{{dir + string(filepath.Separator), "<dir>/"}, {dir, "<dir>"}} {
			escaped, err := json.Marshal(replace[0])
			if err != nil {
				t.Fatal(err)
			}
			body = strings.ReplaceAll(body, strings.Trim(string(escaped), `"`), replace[1])
		}
		return strings.TrimSuffix(body, "\n")
	}
	if got, want := list(resolvedDir), compactGolden(t, goldenScenarioList); got != want {
		t.Errorf("scenario list\n%s\nwant\n%s", got, want)
	}
	missing := `{"count":0,"directory":"<dir>","errors":["Scenario directory does not exist: <dir>"],"max_active_runs":4,"scenarios":[]}`
	if got := list(filepath.Join(resolvedDir, "missing")); got != missing {
		t.Errorf("missing directory\n%s\nwant\n%s", got, missing)
	}
}

// TestAgentRoutesNeedTheServiceAndARunID pins what lets the agent handlers
// skip two checks: without the agent service every agent route answers 503
// before a handler, and no request with an empty run ID reaches a handler.
// The mux answers such a request itself, with a redirect or a plain-text
// error; a handler would have answered JSON.
func TestAgentRoutesNeedTheServiceAndARunID(t *testing.T) {
	store, err := status.NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, runID := range []string{"run-1", "run-2"} {
		if err := store.CreateRun(runID, "Scenario", "scenario.yaml", false); err != nil {
			t.Fatal(err)
		}
	}
	handler := NewAPIHandler(nil, nil, t.TempDir(), &AgentService{statusStore: store, workers: make(map[string]*AgentWorker)})
	withoutAgents, withAgents := http.NewServeMux(), http.NewServeMux()
	registerCaseAPIRoutes(withoutAgents, handler, false)
	registerCaseAPIRoutes(withAgents, handler, true)

	requireMuxAnswer := func(t *testing.T, routes http.Handler, method, target string) *httptest.ResponseRecorder {
		t.Helper()
		response := routeResponse(t, routes, method, target, "")
		if contentType := response.Header().Get("Content-Type"); strings.HasPrefix(contentType, "application/json") {
			t.Errorf("%s %s reached a handler: status %d, body %s", method, target, response.Code, response.Body.String())
		}
		return response
	}
	agentRequests := []struct{ method, target string }{
		{http.MethodGet, "/api/agents/runs"},
		{http.MethodPost, "/api/agents/runs"},
		{http.MethodPost, "/api/agents/runs/batch"},
		{http.MethodGet, "/api/agents/runs/run-1"},
		{http.MethodDelete, "/api/agents/runs/run-1"},
		{http.MethodGet, "/api/agents/config"},
		{http.MethodPost, "/api/agents/config"},
		{http.MethodGet, "/api/agents/scenarios"},
		{http.MethodGet, "/api/agents/scenarios/content"},
		{http.MethodPut, "/api/agents/scenarios/content"},
	}
	runActions := []struct{ method, action string }{
		{http.MethodPost, "stop"}, {http.MethodPost, "pause"}, {http.MethodPost, "resume"},
		{http.MethodGet, "steps"}, {http.MethodGet, "stats"}, {http.MethodGet, "thinking"},
		{http.MethodGet, "annotations"}, {http.MethodPost, "revert-annotations"}, {http.MethodGet, "progress"},
	}
	for _, action := range runActions {
		agentRequests = append(agentRequests, struct{ method, target string }{action.method, "/api/agents/runs/run-1/" + action.action})
	}
	t.Run("without the agent service", func(t *testing.T) {
		for _, request := range agentRequests {
			response := routeResponse(t, withoutAgents, request.method, request.target, "")
			if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "AI agents are not available") {
				t.Errorf("%s %s: status = %d, body %s; want 503 saying that agents are not available",
					request.method, request.target, response.Code, response.Body.String())
			}
		}
	})
	t.Run("with an empty run ID", func(t *testing.T) {
		requireMuxAnswer(t, withAgents, http.MethodGet, "/api/agents/runs/")
		requireMuxAnswer(t, withAgents, http.MethodDelete, "/api/agents/runs/")
		for _, action := range runActions {
			requireMuxAnswer(t, withAgents, action.method, "/api/agents/runs//"+action.action)
		}
	})
	t.Run("with the agent service", func(t *testing.T) {
		var runs []status.AgentRun
		requireRouteOK(t, withAgents, http.MethodGet, "/api/agents/runs?limit=1", "", &runs)
		if len(runs) != 1 {
			t.Errorf("runs with limit=1: %d, want 1", len(runs))
		}
		requireRouteOK(t, withAgents, http.MethodGet, "/api/agents/runs?status=running", "", &runs)
		if len(runs) != 0 {
			t.Errorf("running runs: %d, want 0", len(runs))
		}
		// No route starts all scenarios: the path is a run ID, which only
		// GET and DELETE take.
		if response := requireMuxAnswer(t, withAgents, http.MethodPost, "/api/agents/runs/all"); response.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST /api/agents/runs/all: status = %d, want 405", response.Code)
		}
		requireRouteError(t, withAgents, http.MethodGet, "/api/agents/runs/run-unknown", "", http.StatusNotFound,
			"run not found: run-unknown")
	})
}
