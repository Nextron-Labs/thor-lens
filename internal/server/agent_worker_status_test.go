package server

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/NextronSystems/thor-lens/internal/agents/status"
	_ "github.com/mattn/go-sqlite3"
)

// failRunningStatusUpdates makes every UPDATE that sets a run to "running" fail
// inside SQLite, while terminal updates keep working. A closed database cannot
// stand in for this: it would also fail the settle call under test.
func failRunningStatusUpdates(t *testing.T, caseDir string) {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(caseDir, "agent_status.sqlite"))
	if err != nil {
		t.Fatalf("open status database: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`
		CREATE TRIGGER fail_running_status BEFORE UPDATE OF status ON agent_runs
		WHEN NEW.status = 'running'
		BEGIN SELECT RAISE(ABORT, 'simulated status update failure'); END`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
}

func TestAgentWorkerRunSettlesRunWhenRunningStatusUpdateFails(t *testing.T) {
	caseDir := t.TempDir()
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const runID = "run-status-update-fails"
	if err := store.CreateRunWithScenarioID(runID, "scenario", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatalf("CreateRunWithScenarioID() error = %v", err)
	}
	failRunningStatusUpdates(t, caseDir)
	if err := store.UpdateRunStatus(runID, "running", ""); err == nil {
		t.Fatal("UpdateRunStatus(running) succeeded; the fault injection is not active")
	}

	worker := NewAgentWorker(runID, &scenario.Scenario{ID: "scenario", Mission: "Review findings"}, "scenario.yaml", nil, store, false, 0)
	worker.Run(context.Background())

	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if run.Status != "failed" || run.CompletedAt == nil {
		t.Fatalf("run = status %q completed %v, want a failed run with a completion time instead of a run that stays pending", run.Status, run.CompletedAt)
	}
	for _, want := range []string{"failed to update run status", "simulated status update failure"} {
		if !strings.Contains(run.ErrorMessage, want) {
			t.Fatalf("run error message = %q, want it to contain %q", run.ErrorMessage, want)
		}
	}
}
