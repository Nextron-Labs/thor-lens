package status

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func TestStatusStorePersistsPartialRunAndFailedTodos(t *testing.T) {
	store, err := NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const runID = "run-partial"
	const message = "Investigation ended with 2 failed todos and pending work"
	if err := store.CreateRun(runID, "Partial run", "scenario.yaml", false); err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if err := store.AddStep(runID, 0, "Dynamic Investigation", "mission"); err != nil {
		t.Fatalf("AddStep() error = %v", err)
	}
	if err := store.UpdateStats(runID, AgentStats{EventsAnalyzed: 4, TodosProcessed: 3, TodosFailed: 2}); err != nil {
		t.Fatalf("UpdateStats() error = %v", err)
	}
	if err := store.UpdateStepStatus(runID, 0, "partial", message); err != nil {
		t.Fatalf("UpdateStepStatus() error = %v", err)
	}
	if err := store.UpdateRunStatus(runID, "partial", message); err != nil {
		t.Fatalf("UpdateRunStatus() error = %v", err)
	}

	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if run.Status != "partial" || run.CompletedAt == nil || run.ErrorMessage != message {
		t.Fatalf("partial run = %#v", run)
	}
	if run.Stats == nil || run.Stats.TodosFailed != 2 {
		t.Fatalf("partial run stats = %#v", run.Stats)
	}

	steps, err := store.GetRunSteps(runID)
	if err != nil {
		t.Fatalf("GetRunSteps() error = %v", err)
	}
	if len(steps) != 1 || steps[0].Status != "partial" || steps[0].CompletedAt == nil || steps[0].ErrorMessage != message {
		t.Fatalf("partial steps = %#v", steps)
	}

	runs, err := store.ListRuns("partial", 10)
	if err != nil {
		t.Fatalf("ListRuns() error = %v", err)
	}
	if len(runs) != 1 || runs[0].RunID != runID || runs[0].Stats == nil || runs[0].Stats.TodosFailed != 2 {
		t.Fatalf("partial runs = %#v", runs)
	}
}

func TestStatusStoreMigratesTodosFailedColumn(t *testing.T) {
	caseDir := t.TempDir()
	dbPath := filepath.Join(caseDir, "agent_status.sqlite")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	_, err = db.Exec(`CREATE TABLE agent_stats (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		run_id TEXT NOT NULL UNIQUE,
		events_analyzed INTEGER DEFAULT 0,
		tags_applied INTEGER DEFAULT 0,
		comments_added INTEGER DEFAULT 0,
		bookmarks_set INTEGER DEFAULT 0,
		llm_calls INTEGER DEFAULT 0,
		mcp_calls INTEGER DEFAULT 0,
		todos_processed INTEGER DEFAULT 0,
		todos_skipped INTEGER DEFAULT 0,
		updated_at TEXT DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	store, err := NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("NewStatusStore() migration error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.CreateRun("run-migrated", "Migrated", "scenario.yaml", false); err != nil {
		t.Fatalf("CreateRun() after migration error = %v", err)
	}
	if err := store.UpdateStats("run-migrated", AgentStats{TodosFailed: 1}); err != nil {
		t.Fatalf("UpdateStats() after migration error = %v", err)
	}
	stats, err := store.GetRunStats("run-migrated")
	if err != nil {
		t.Fatalf("GetRunStats() after migration error = %v", err)
	}
	if stats.TodosFailed != 1 {
		t.Fatalf("TodosFailed = %d, want 1", stats.TodosFailed)
	}
}
