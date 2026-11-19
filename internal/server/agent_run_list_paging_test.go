package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/status"
)

// after_run lists the runs that follow the named run, so a client reads the
// whole history one page at a time: every run once, newest first. Runs that
// started in the same second are ordered newest first too.
func TestListAgentRunsPagesAfterARun(t *testing.T) {
	caseDir := t.TempDir()
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, runID := range []string{"run-1", "run-2", "run-3", "run-4", "run-5"} {
		if err := store.CreateRun(runID, "Scenario", "scenario.yaml", false); err != nil {
			t.Fatal(err)
		}
	}
	execStatusSQL(t, caseDir,
		`UPDATE agent_runs SET started_at = '2026-08-05 10:00:00' WHERE run_id IN ('run-1', 'run-2')`,
		`UPDATE agent_runs SET started_at = '2026-08-05 11:00:00' WHERE run_id IN ('run-3', 'run-4')`,
		`UPDATE agent_runs SET started_at = '2026-08-05 12:00:00' WHERE run_id = 'run-5'`,
		`UPDATE agent_runs SET status = 'completed' WHERE run_id IN ('run-1', 'run-4', 'run-5')`,
	)
	handler := &APIHandler{agentService: &AgentService{statusStore: store, workers: make(map[string]*AgentWorker)}}
	list := func(query string) []string {
		t.Helper()
		response := serveAgentRequest(handler.HandleListAgentRuns, http.MethodGet, "/api/agents/runs"+query, "", "")
		var runs []status.AgentRun
		if err := json.Unmarshal(response.Body.Bytes(), &runs); err != nil || response.Code != http.StatusOK {
			t.Fatalf("list%s: status %d, body %s, decode error %v", query, response.Code, response.Body.String(), err)
		}
		ids := make([]string, 0, len(runs))
		for _, run := range runs {
			ids = append(ids, run.RunID)
		}
		return ids
	}

	var read []string
	for page, query := 0, "?limit=2"; page < 5; page++ {
		ids := list(query)
		read = append(read, ids...)
		if len(ids) < 2 {
			break
		}
		query = "?limit=2&after_run=" + ids[len(ids)-1]
	}
	if got := strings.Join(read, ","); got != "run-5,run-4,run-3,run-2,run-1" {
		t.Fatalf("paged list = %s, want run-5,run-4,run-3,run-2,run-1", got)
	}
	if got := strings.Join(list("?status=completed&after_run=run-4"), ","); got != "run-1" {
		t.Fatalf("completed runs after run-4 = %s, want run-1", got)
	}

	requireAgentError(t, "unknown cursor run",
		serveAgentRequest(handler.HandleListAgentRuns, http.MethodGet, "/api/agents/runs?after_run=run-gone", "", ""),
		http.StatusBadRequest)
}
