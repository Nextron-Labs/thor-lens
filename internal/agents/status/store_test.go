package status

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

func TestSQLiteDSNKeepsPlainPathsUnlessTheyContainQuestionMark(t *testing.T) {
	const params = "_journal_mode=WAL&_busy_timeout=5000"
	tests := []struct {
		name string
		path string
		want string
	}{
		{"plain path", "/cases/a b/agent_status.sqlite", "/cases/a b/agent_status.sqlite?" + params},
		{"windows path", `C:\Cases\50%off #1\agent_status.sqlite`, `C:\Cases\50%off #1\agent_status.sqlite?` + params},
		{"question mark", "/cases/what?/agent_status.sqlite", "file:/cases/what%3F/agent_status.sqlite?" + params},
		{"question mark and other URI characters", "/cases/q?a=b #1/agent_status.sqlite", "file:/cases/q%3Fa=b%20%231/agent_status.sqlite?" + params},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := sqliteDSN(test.path, params); got != test.want {
				t.Fatalf("sqliteDSN(%q) = %q, want %q", test.path, got, test.want)
			}
		})
	}
}

// go-sqlite3 splits its DSN at the first '?', so a '?' inside the case folder
// path used to open a different file next to the case folder.
func TestStatusStoreOpensCaseFolderWithQuestionMark(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("'?' is not a valid character in Windows file names")
	}
	// Each name also carries a character that is special in URIs, because paths
	// containing '?' are opened as escaped file: URIs.
	for _, name := range []string{"what?", "?lead", "a??b", "q?a=b", "a#b?c", "50%off?", "x&y=z?", "sp ace?", "quo'te?", "ünï?"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			caseDir := filepath.Join(root, name)
			if err := os.MkdirAll(caseDir, 0o755); err != nil {
				t.Fatalf("create case folder: %v", err)
			}
			store, err := NewStatusStore(caseDir)
			if err != nil {
				t.Fatalf("NewStatusStore() error = %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			if err := store.CreateRun("run-1", "Scenario", "scenario.yaml", false); err != nil {
				t.Fatalf("CreateRun() error = %v", err)
			}

			if _, err := os.Stat(filepath.Join(caseDir, "agent_status.sqlite")); err != nil {
				t.Fatalf("agent_status.sqlite was not created inside the case folder: %v", err)
			}
			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatalf("read cases root: %v", err)
			}
			if len(entries) != 1 || entries[0].Name() != name {
				names := make([]string, len(entries))
				for i, entry := range entries {
					names[i] = entry.Name()
				}
				t.Fatalf("entries next to the case folder = %q, want only %q", names, name)
			}

			var journalMode string
			if err := store.db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil || journalMode != "wal" {
				t.Fatalf("journal_mode = %q, err = %v; connection parameters were not applied", journalMode, err)
			}
			var foreignKeys int
			if err := store.db.QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys); err != nil || foreignKeys != 1 {
				t.Fatalf("foreign_keys = %d, err = %v; connection parameters were not applied", foreignKeys, err)
			}
		})
	}
}

func TestStatusStoresForQuestionMarkCaseFoldersDoNotShareState(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("'?' is not a valid character in Windows file names")
	}
	root := t.TempDir()
	open := func(name string) *StatusStore {
		t.Helper()
		caseDir := filepath.Join(root, name)
		if err := os.MkdirAll(caseDir, 0o755); err != nil {
			t.Fatalf("create case folder: %v", err)
		}
		store, err := NewStatusStore(caseDir)
		if err != nil {
			t.Fatalf("NewStatusStore(%s) error = %v", name, err)
		}
		t.Cleanup(func() { _ = store.Close() })
		return store
	}
	runIDs := func(store *StatusStore) []string {
		t.Helper()
		runs, err := store.ListRuns("", 10)
		if err != nil {
			t.Fatalf("ListRuns() error = %v", err)
		}
		ids := make([]string, len(runs))
		for i, run := range runs {
			ids[i] = run.RunID
		}
		return ids
	}

	first := open("q?a")
	if err := first.CreateRun("run-a", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatalf("CreateRun(first) error = %v", err)
	}
	second := open("q?b")
	if got := runIDs(second); len(got) != 0 {
		t.Fatalf("second case sees the first case's runs: %q", got)
	}
	if err := second.CreateRun("run-b", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatalf("CreateRun(second) error = %v", err)
	}
	if got := runIDs(first); len(got) != 1 || got[0] != "run-a" {
		t.Fatalf("first case runs = %q, want only run-a", got)
	}
	if got := runIDs(second); len(got) != 1 || got[0] != "run-b" {
		t.Fatalf("second case runs = %q, want only run-b", got)
	}
}

func TestReferencedEventIDsIncludesDistinctInvestigationTraceEvents(t *testing.T) {
	store, err := NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.CreateRun("run-references", "scenario", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	for sequence, eventID := range []string{"event-b", "event-a", "event-b", ""} {
		_, err := store.AppendInvestigationTrace("run-references", InvestigationTraceEntry{
			Sequence: int64(sequence + 1), Timestamp: time.Now().UTC(), Phase: "test",
			Summary: "reference", EventID: eventID,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.ReferencedEventIDs()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "event-a" || got[1] != "event-b" {
		t.Fatalf("ReferencedEventIDs() = %#v", got)
	}
}

// The trace of a run whose changes were undone, and of a dry run, which
// changed nothing, is history: its events keep no scan from being removed.
func TestReferencedEventIDsLeaveOutUndoneAndDryRunTraces(t *testing.T) {
	store, err := NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, run := range []struct {
		id, eventID string
		dryRun      bool
	}{
		{"run-live", "event-live", false},
		{"run-undone", "event-undone", false},
		{"run-dry", "event-dry", true},
	} {
		if err := store.CreateRun(run.id, "scenario", "scenario.yaml", run.dryRun); err != nil {
			t.Fatal(err)
		}
		if _, err := store.AppendInvestigationTrace(run.id, InvestigationTraceEntry{
			Sequence: 1, Timestamp: time.Now().UTC(), Phase: "test", Summary: "reference", EventID: run.eventID,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.MarkRunAnnotationsReverted("run-undone", "completed"); err != nil {
		t.Fatal(err)
	}
	got, err := store.ReferencedEventIDs()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "event-live" {
		t.Fatalf("ReferencedEventIDs() = %#v, want only the trace of the run that was not undone", got)
	}
}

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

func TestStatusStoreDoesNotOverwriteTerminalRunOrStep(t *testing.T) {
	store, err := NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const runID = "run-terminal"
	if err := store.CreateRun(runID, "Terminal run", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	if err := store.AddStep(runID, 0, "Dynamic Investigation", "mission"); err != nil {
		t.Fatal(err)
	}
	settled, err := store.FinishActiveRun(runID, "completed", "")
	if err != nil {
		t.Fatal(err)
	}
	if !settled {
		t.Fatal("FinishActiveRun() did not settle an active run")
	}
	if err := store.UpdateStepStatus(runID, 0, "cancelled", "late stop"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateRunStatus(runID, "cancelled", "late stop"); err != nil {
		t.Fatal(err)
	}
	if err := store.AddStep(runID, 1, "Late step", "mission"); err == nil {
		t.Fatal("AddStep() added work to a terminal run")
	}

	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "completed" || run.ErrorMessage != "" {
		t.Fatalf("terminal run was overwritten: %#v", run)
	}
	steps, err := store.GetRunSteps(runID)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0].Status != "completed" || steps[0].ErrorMessage != "" {
		t.Fatalf("terminal step was overwritten: %#v", steps)
	}
}

func TestStatusStorePersistsRunLimitsAndExactBudgetUsage(t *testing.T) {
	store, err := NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const runID = "run-budget"
	wantLimits := AgentRunLimits{
		MaxRuntimeSeconds: 3600,
		MaxLLMCalls:       300,
		MaxActions:        80,
		MaxSteps:          360,
		MaxDepth:          5,
	}
	if err := store.CreateRunWithLimits(runID, "score-shadow", "Score shadow", "scenario.yaml", false, wantLimits); err != nil {
		t.Fatalf("CreateRunWithLimits() error = %v", err)
	}
	if err := store.UpdateStats(runID, AgentStats{
		LLMCalls:        15,
		TagsApplied:     3,
		StepsTaken:      27,
		MaxDepthReached: 2,
	}); err != nil {
		t.Fatalf("UpdateStats() error = %v", err)
	}

	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if run.Limits == nil || *run.Limits != wantLimits {
		t.Fatalf("run limits = %#v, want %#v", run.Limits, wantLimits)
	}
	if run.Stats == nil || run.Stats.StepsTaken != 27 || run.Stats.MaxDepthReached != 2 {
		t.Fatalf("run stats = %#v", run.Stats)
	}

	runs, err := store.ListRuns("", 10)
	if err != nil {
		t.Fatalf("ListRuns() error = %v", err)
	}
	if len(runs) != 1 || runs[0].Limits == nil || *runs[0].Limits != wantLimits ||
		runs[0].Stats == nil || runs[0].Stats.StepsTaken != 27 {
		t.Fatalf("listed runs = %#v", runs)
	}
}

func TestStatusStoreCancelsOrphanedActiveRunsAndSteps(t *testing.T) {
	store, err := NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	for _, runID := range []string{"run-pending", "run-running", "run-complete"} {
		if err := store.CreateRun(runID, runID, "scenario.yaml", false); err != nil {
			t.Fatal(err)
		}
		if err := store.AddStep(runID, 0, "Dynamic Investigation", "mission"); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.UpdateRunStatus("run-running", "running", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateStepStatus("run-running", 0, "running", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateRunStatus("run-complete", "completed", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateStepStatus("run-complete", 0, "completed", ""); err != nil {
		t.Fatal(err)
	}

	const message = "Interrupted by service restart"
	affected, err := store.CancelAllActiveRuns(message)
	if err != nil {
		t.Fatalf("CancelAllActiveRuns() error = %v", err)
	}
	if affected != 2 {
		t.Fatalf("CancelAllActiveRuns() affected = %d, want 2", affected)
	}
	for _, runID := range []string{"run-pending", "run-running"} {
		run, err := store.GetRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		if run.Status != "cancelled" || run.CompletedAt == nil || run.ErrorMessage != message {
			t.Fatalf("reconciled run %s = %#v", runID, run)
		}
		steps, err := store.GetRunSteps(runID)
		if err != nil {
			t.Fatal(err)
		}
		if len(steps) != 1 || steps[0].Status != "cancelled" || steps[0].ErrorMessage != message {
			t.Fatalf("reconciled steps %s = %#v", runID, steps)
		}
	}
	completed, err := store.GetRun("run-complete")
	if err != nil {
		t.Fatal(err)
	}
	if completed.Status != "completed" || completed.ErrorMessage != "" {
		t.Fatalf("completed run was changed: %#v", completed)
	}

	cancelled, err := store.CancelActiveRun("run-complete", "should not apply")
	if err != nil {
		t.Fatal(err)
	}
	if cancelled {
		t.Fatal("CancelActiveRun() changed a terminal run")
	}
}

func TestStatusStorePersistsAnnotationRevertState(t *testing.T) {
	store, err := NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const runID = "run-reverted"
	if err := store.CreateRun(runID, "Reverted run", "scenario.yaml", false); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateRunStatus(runID, "completed", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkRunAnnotationsReverted(runID, "completed"); err != nil {
		t.Fatal(err)
	}

	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.AnnotationsRevertedAt == nil || run.AnnotationRevertStatus != "completed" {
		t.Fatalf("run revert state = %#v", run)
	}
	runs, err := store.ListRuns("completed", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].AnnotationsRevertedAt == nil || runs[0].AnnotationRevertStatus != "completed" {
		t.Fatalf("listed run revert state = %#v", runs)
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
	wantStats := AgentStats{
		TodosFailed:  1,
		HTTPRequests: 7,
		InputTokens:  1200,
		OutputTokens: 345,
		TotalTokens:  1545,
	}
	if err := store.UpdateStats("run-migrated", wantStats); err != nil {
		t.Fatalf("UpdateStats() after migration error = %v", err)
	}
	stats, err := store.GetRunStats("run-migrated")
	if err != nil {
		t.Fatalf("GetRunStats() after migration error = %v", err)
	}
	if stats.TodosFailed != wantStats.TodosFailed ||
		stats.HTTPRequests != wantStats.HTTPRequests ||
		stats.InputTokens != wantStats.InputTokens ||
		stats.OutputTokens != wantStats.OutputTokens ||
		stats.TotalTokens != wantStats.TotalTokens {
		t.Fatalf("migrated stats = %#v, want telemetry %#v", stats, wantStats)
	}
}

func TestStatusStorePersistsInvestigationTrace(t *testing.T) {
	store, err := NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const runID = "run-trace"
	if err := store.CreateRunWithScenarioID(runID, "score-shadow", "Score shadow", "scenario.yaml", false); err != nil {
		t.Fatalf("CreateRunWithScenarioID() error = %v", err)
	}
	count := 37
	started := time.Date(2026, time.August, 5, 10, 0, 0, 0, time.UTC)
	entries := []InvestigationTraceEntry{
		{Timestamp: started, Phase: "querying", Kind: "query", Summary: "Executing query", Query: "score_min=60"},
		{Timestamp: started.Add(time.Second), Phase: "querying", Kind: "retrieval", Summary: "Context retrieved", ResultCount: &count, Metadata: map[string]any{"source": "timeline"}},
		{Timestamp: started.Add(2 * time.Second), Phase: "deciding", Kind: "decision", Summary: "Correlated event", Decision: "annotate", EventID: "event-0", TodoID: "todo-1"},
	}
	if err := store.SaveInvestigationTrace(runID, entries); err != nil {
		t.Fatalf("SaveInvestigationTrace() error = %v", err)
	}

	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if run.ScenarioID != "score-shadow" {
		t.Fatalf("ScenarioID = %q, want score-shadow", run.ScenarioID)
	}
	trace, err := store.GetInvestigationTrace(runID, 2)
	if err != nil {
		t.Fatalf("GetInvestigationTrace() error = %v", err)
	}
	if len(trace) != 2 || trace[0].Sequence != 2 || trace[1].Sequence != 3 {
		t.Fatalf("recent trace = %#v", trace)
	}
	if trace[0].ResultCount == nil || *trace[0].ResultCount != count || trace[0].Metadata["source"] != "timeline" {
		t.Fatalf("retrieval trace = %#v", trace[0])
	}
	if trace[1].Decision != "annotate" || trace[1].EventID != "event-0" {
		t.Fatalf("decision trace = %#v", trace[1])
	}

	sequence, err := store.AppendInvestigationTrace(runID, InvestigationTraceEntry{
		Phase: "acting", Kind: "action", Summary: "Annotation written",
	})
	if err != nil {
		t.Fatalf("AppendInvestigationTrace() error = %v", err)
	}
	if sequence != 4 {
		t.Fatalf("appended sequence = %d, want 4", sequence)
	}
	if err := store.DeleteRun(runID); err != nil {
		t.Fatalf("DeleteRun() error = %v", err)
	}
	trace, err = store.GetInvestigationTrace(runID, 10)
	if err != nil {
		t.Fatalf("GetInvestigationTrace(after delete) error = %v", err)
	}
	if len(trace) != 0 {
		t.Fatalf("trace survived run deletion: %#v", trace)
	}
}

func TestStatusStoreMigratesScenarioIDOnLegacyRunTable(t *testing.T) {
	caseDir := t.TempDir()
	dbPath := filepath.Join(caseDir, "agent_status.sqlite")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	_, err = db.Exec(`CREATE TABLE agent_runs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		run_id TEXT NOT NULL UNIQUE,
		scenario_name TEXT NOT NULL,
		scenario_path TEXT NOT NULL,
		status TEXT NOT NULL,
		started_at TEXT DEFAULT CURRENT_TIMESTAMP,
		completed_at TEXT,
		error_message TEXT,
		dry_run BOOLEAN DEFAULT 0
	)`)
	if err != nil {
		t.Fatalf("create legacy agent_runs: %v", err)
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
		todos_failed INTEGER DEFAULT 0,
		updated_at TEXT DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		t.Fatalf("create legacy agent_stats: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO agent_runs
		(run_id, scenario_name, scenario_path, status, dry_run)
		VALUES ('run-existing', 'Existing', 'old.yaml', 'completed', 0)`); err != nil {
		t.Fatalf("insert legacy run: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO agent_stats (run_id, events_analyzed, llm_calls)
		VALUES ('run-existing', 4, 2)`); err != nil {
		t.Fatalf("insert legacy stats: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	store, err := NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("NewStatusStore() migration error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	existing, err := store.GetRun("run-existing")
	if err != nil {
		t.Fatalf("GetRun(existing) after migration error = %v", err)
	}
	if existing.ScenarioID != "" || existing.LLMProvider != "" || existing.LLMModel != "" ||
		existing.Stats == nil || existing.Stats.EventsAnalyzed != 4 || existing.Stats.LLMCalls != 2 ||
		existing.Stats.HTTPRequests != 0 || existing.Stats.TotalTokens != 0 {
		t.Fatalf("existing run after migration = %#v", existing)
	}
	if err := store.CreateRunWithScenarioID("run-new", "scenario-id", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatalf("CreateRunWithScenarioID() after migration error = %v", err)
	}
	if err := store.UpdateRunLLM("run-new", "openrouter", "provider/resolved-model"); err != nil {
		t.Fatalf("UpdateRunLLM() after migration error = %v", err)
	}
	run, err := store.GetRun("run-new")
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if run.ScenarioID != "scenario-id" || run.LLMProvider != "openrouter" || run.LLMModel != "provider/resolved-model" {
		t.Fatalf("migrated run metadata = %#v", run)
	}
	runs, err := store.ListRuns("", 10)
	if err != nil {
		t.Fatalf("ListRuns() error = %v", err)
	}
	var listedNew *AgentRun
	for index := range runs {
		if runs[index].RunID == "run-new" {
			listedNew = &runs[index]
			break
		}
	}
	if len(runs) != 2 || listedNew == nil || listedNew.LLMProvider != "openrouter" || listedNew.LLMModel != "provider/resolved-model" {
		t.Fatalf("listed migrated run metadata = %#v", runs)
	}
}
