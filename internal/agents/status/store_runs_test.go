package status

import (
	"reflect"
	"testing"
	"time"
)

func newRunTestStore(t *testing.T) *StatusStore {
	t.Helper()
	store, err := NewStatusStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// GetRun and ListRuns read the same row shape: every run column, the limits
// snapshot and the stats counters, each into its own field.
func TestStatusStoreReadsEveryRunColumn(t *testing.T) {
	store := newRunTestStore(t)

	const runID = "run-full"
	limits := AgentRunLimits{MaxRuntimeSeconds: 3600, MaxLLMCalls: 300, MaxActions: 80, MaxSteps: 360, MaxDepth: 5}
	if err := store.CreateRunWithLimits(runID, "scenario-id", "Full run", "full.yaml", true, limits); err != nil {
		t.Fatalf("CreateRunWithLimits() error = %v", err)
	}
	if err := store.UpdateRunLLM(runID, "openrouter", "provider/model"); err != nil {
		t.Fatalf("UpdateRunLLM() error = %v", err)
	}
	// Distinct values show that every counter is read from its own column.
	stats := AgentStats{
		EventsAnalyzed: 1, TagsApplied: 2, CommentsAdded: 3, BookmarksSet: 4, LLMCalls: 5,
		HTTPRequests: 6, InputTokens: 7, OutputTokens: 8, TotalTokens: 9, MCPCalls: 10,
		TodosProcessed: 11, TodosSkipped: 12, TodosFailed: 13, StepsTaken: 14, MaxDepthReached: 15,
	}
	if err := store.UpdateStats(runID, stats); err != nil {
		t.Fatalf("UpdateStats() error = %v", err)
	}
	if _, err := store.FinishActiveRun(runID, "partial", "ended early"); err != nil {
		t.Fatalf("FinishActiveRun() error = %v", err)
	}
	if err := store.MarkRunAnnotationsReverted(runID, "completed"); err != nil {
		t.Fatalf("MarkRunAnnotationsReverted() error = %v", err)
	}
	// Fixed timestamps in both stored formats: CURRENT_TIMESTAMP and RFC 3339.
	if _, err := store.db.Exec(`UPDATE agent_runs
		SET started_at = '2026-01-02 03:04:05', completed_at = '2026-01-02T04:05:06Z',
			annotations_reverted_at = '2026-01-02T05:06:07Z'
		WHERE run_id = ?`, runID); err != nil {
		t.Fatalf("set timestamps: %v", err)
	}

	completedAt := time.Date(2026, 1, 2, 4, 5, 6, 0, time.UTC)
	revertedAt := time.Date(2026, 1, 2, 5, 6, 7, 0, time.UTC)
	want := AgentRun{
		RunID:                  runID,
		ScenarioID:             "scenario-id",
		ScenarioName:           "Full run",
		ScenarioPath:           "full.yaml",
		LLMProvider:            "openrouter",
		LLMModel:               "provider/model",
		Status:                 "partial",
		StartedAt:              time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		CompletedAt:            &completedAt,
		ErrorMessage:           "ended early",
		DryRun:                 true,
		AnnotationsRevertedAt:  &revertedAt,
		AnnotationRevertStatus: "completed",
		Limits:                 &limits,
		// The run carries the counters only, not the stats row's own ID, run ID
		// or update time.
		Stats: &stats,
	}

	run, err := store.GetRun(runID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if run.ID <= 0 {
		t.Fatalf("GetRun() ID = %d, want the row ID", run.ID)
	}
	want.ID = run.ID
	assertRun(t, "GetRun()", *run, want)

	runs, err := store.ListRuns("", 10)
	if err != nil {
		t.Fatalf("ListRuns() error = %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("ListRuns() returned %d runs, want 1", len(runs))
	}
	assertRun(t, "ListRuns()", runs[0], want)
}

// A run that has not used anything yet has no stats or limits object, and a
// missing run is reported by its ID.
func TestStatusStoreOmitsUnusedStatsAndLimits(t *testing.T) {
	store := newRunTestStore(t)

	if err := store.CreateRun("run-fresh", "Fresh run", "fresh.yaml", false); err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	run, err := store.GetRun("run-fresh")
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if run.Status != "pending" || run.DryRun || run.Stats != nil || run.Limits != nil ||
		run.CompletedAt != nil || run.AnnotationsRevertedAt != nil || run.ErrorMessage != "" {
		t.Fatalf("fresh run = %#v", run)
	}
	runs, err := store.ListRuns("pending", 10)
	if err != nil {
		t.Fatalf("ListRuns() error = %v", err)
	}
	if len(runs) != 1 || runs[0].RunID != "run-fresh" || runs[0].Stats != nil || runs[0].Limits != nil {
		t.Fatalf("listed fresh runs = %#v", runs)
	}

	if _, err := store.GetRun("run-missing"); err == nil || err.Error() != "run not found: run-missing" {
		t.Fatalf("GetRun(missing) error = %v, want run not found: run-missing", err)
	}
}

// ListRuns filters by status, returns the newest runs first, honors the limit
// and returns an empty (not nil) slice when nothing matches.
func TestStatusStoreListRunsFiltersOrdersAndLimits(t *testing.T) {
	store := newRunTestStore(t)

	for _, run := range []struct{ id, status, startedAt string }{
		{"run-a", "completed", "2026-01-01 10:00:00"},
		{"run-b", "completed", "2026-01-01 12:00:00"},
		{"run-c", "pending", "2026-01-01 11:00:00"},
	} {
		if err := store.CreateRun(run.id, run.id, "scenario.yaml", false); err != nil {
			t.Fatalf("CreateRun(%s) error = %v", run.id, err)
		}
		if _, err := store.db.Exec("UPDATE agent_runs SET status = ?, started_at = ? WHERE run_id = ?",
			run.status, run.startedAt, run.id); err != nil {
			t.Fatalf("set %s status: %v", run.id, err)
		}
	}

	for _, test := range []struct {
		status string
		limit  int
		want   []string
	}{
		{"", 10, []string{"run-b", "run-c", "run-a"}},
		{"", 2, []string{"run-b", "run-c"}},
		{"completed", 10, []string{"run-b", "run-a"}},
		{"failed", 10, []string{}},
	} {
		runs, err := store.ListRuns(test.status, test.limit)
		if err != nil {
			t.Fatalf("ListRuns(%q, %d) error = %v", test.status, test.limit, err)
		}
		if runs == nil {
			t.Fatalf("ListRuns(%q, %d) = nil, want an empty slice", test.status, test.limit)
		}
		got := make([]string, len(runs))
		for i, run := range runs {
			got[i] = run.RunID
		}
		if !reflect.DeepEqual(got, test.want) {
			t.Fatalf("ListRuns(%q, %d) = %q, want %q", test.status, test.limit, got, test.want)
		}
	}
}

func assertRun(t *testing.T, call string, got, want AgentRun) {
	t.Helper()
	timeFields := []struct {
		name      string
		got, want *time.Time
	}{
		{"StartedAt", &got.StartedAt, &want.StartedAt},
		{"CompletedAt", got.CompletedAt, want.CompletedAt},
		{"AnnotationsRevertedAt", got.AnnotationsRevertedAt, want.AnnotationsRevertedAt},
	}
	for _, field := range timeFields {
		if (field.got == nil) != (field.want == nil) ||
			field.got != nil && !field.got.Equal(*field.want) {
			t.Fatalf("%s %s = %v, want %v", call, field.name, field.got, field.want)
		}
	}
	got.StartedAt, got.CompletedAt, got.AnnotationsRevertedAt = time.Time{}, nil, nil
	want.StartedAt, want.CompletedAt, want.AnnotationsRevertedAt = time.Time{}, nil, nil
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %#v\nstats %#v limits %#v\nwant %#v\nstats %#v limits %#v",
			call, got, got.Stats, got.Limits, want, want.Stats, want.Limits)
	}
}
