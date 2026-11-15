package storage

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadCaseWorkCountsCountsTheSavedWorkReadOnly(t *testing.T) {
	caseDir := t.TempDir()
	if counts, err := ReadCaseWorkCounts(caseDir); err != nil || counts != (CaseWorkCounts{}) {
		t.Fatalf("ReadCaseWorkCounts() of a case without work = %+v, %v; want nothing", counts, err)
	}

	store, err := NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []func() error{
		func() error { return store.AddTag("event-1", "lateral", AnnotationCategoryHuman) },
		func() error { return store.AddTag("event-2", "lateral", AnnotationCategoryAgent) },
		func() error { return store.AddComment("event-1", "check the parent") },
		func() error { return store.AddComment("event-2", "withdrawn") },
		func() error { return store.SetBookmark("event-3", "") },
		// A dismissal writes a tag and a comment, which count as the verdict.
		func() error {
			_, err := store.DismissCaseEvent("event-4", CaseDispositionReasonIncorrectAIInterpretation, "")
			return err
		},
		func() error { _, err := store.ConfirmCaseEvent("event-5", CaseConfirmationMalicious, ""); return err },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	comments, err := store.GetComments("event-2")
	if err != nil || len(comments) != 1 {
		t.Fatalf("comments of event-2 = %v, %v", comments, err)
	}
	if _, err := store.DeleteComment("event-2", comments[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	runs, err := sql.Open("sqlite3", filepath.Join(caseDir, "agent_status.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runs.Exec(`CREATE TABLE agent_runs (id INTEGER PRIMARY KEY, run_id TEXT); INSERT INTO agent_runs (run_id) VALUES ('a'), ('b')`); err != nil {
		t.Fatal(err)
	}
	if err := runs.Close(); err != nil {
		t.Fatal(err)
	}
	past := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	before, err := os.ReadDir(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range before {
		if err := os.Chtimes(filepath.Join(caseDir, entry.Name()), past, past); err != nil {
			t.Fatal(err)
		}
	}

	counts, err := ReadCaseWorkCounts(caseDir)
	if err != nil {
		t.Fatalf("ReadCaseWorkCounts() error = %v", err)
	}
	if want := (CaseWorkCounts{Tags: 2, Comments: 1, Verdicts: 2, Bookmarks: 1, AgentRuns: 2}); counts != want {
		t.Fatalf("ReadCaseWorkCounts() = %+v, want %+v", counts, want)
	}
	entries, err := os.ReadDir(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(before) {
		t.Errorf("case files after counting = %d, want the %d before", len(entries), len(before))
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(past) {
			t.Errorf("%s changed when the work was counted (%v)", entry.Name(), info.ModTime())
		}
	}
}
