package storage

import (
	"strings"
	"testing"
	"time"
)

func TestRevertAgentAnnotationsRunID(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	mustAnnotate(t, "AddTagWithProvenance", store.AddTagWithProvenance("event-1", "suspicious",
		AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario"}))

	for _, runID := range []string{"", "  "} {
		result, err := store.RevertAgentAnnotations(runID)
		if err == nil || err.Error() != "run_id is required" {
			t.Fatalf("RevertAgentAnnotations(%q) = %+v, error %v; want run_id is required", runID, result, err)
		}
		if result != (AgentAnnotationRevertResult{}) {
			t.Fatalf("RevertAgentAnnotations(%q) result = %+v, want zero", runID, result)
		}
	}
	if got := describeEventAnnotations(t, store, "event-1"); got != "tags=[suspicious] bookmarks=[]" {
		t.Fatalf("event-1 after rejected reverts = %q, want the tag kept", got)
	}

	// The run ID is trimmed.
	result, err := store.RevertAgentAnnotations(" run-1 ")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations(%q) error = %v", " run-1 ", err)
	}
	if want := (AgentAnnotationRevertResult{RunID: "run-1", TagsRemoved: 1}); result != want {
		t.Fatalf("RevertAgentAnnotations(%q) = %+v, want %+v", " run-1 ", result, want)
	}
}

// A revert that fails changes nothing, so it reports nothing either: the
// result is zero, not the counts of the work that was rolled back.
func TestRevertAgentAnnotationsFailureReturnsZeroResult(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	run := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario"}
	mustAnnotate(t, "AddTagWithProvenance", store.AddTagWithProvenance("event-1", "suspicious", run))
	mustAnnotate(t, "AddCommentWithProvenance", store.AddCommentWithProvenance("event-1", "agent note", run))
	mustAnnotate(t, "SetBookmarkWithProvenance", store.SetBookmarkWithProvenance("event-1", "agent label", run))
	if _, err := store.UpsertAIAssessment(validAIAssessment("event-1", "run-1", "scenario", time.Time{})); err != nil {
		t.Fatalf("UpsertAIAssessment() error = %v", err)
	}
	// Ending the run's provenance records is the revert's last write.
	if _, err := store.db.Exec(`
		CREATE TRIGGER fail_revert BEFORE UPDATE OF reverted_at ON annotation_provenance
		BEGIN SELECT RAISE(ABORT, 'injected revert failure'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	before := dumpAnnotationDatabase(t, store)

	result, err := store.RevertAgentAnnotations("run-1")
	if err == nil || !strings.Contains(err.Error(), "injected revert failure") {
		t.Fatalf("RevertAgentAnnotations() error = %v, want the injected failure", err)
	}
	if result != (AgentAnnotationRevertResult{}) {
		t.Fatalf("RevertAgentAnnotations() result = %+v with error %v, want zero", result, err)
	}
	for table, rows := range dumpAnnotationDatabase(t, store) {
		if strings.Join(rows, "\n") != strings.Join(before[table], "\n") {
			t.Fatalf("failed revert changed table %s:\n got  %s\n want %s",
				table, strings.Join(rows, "\n      "), strings.Join(before[table], "\n      "))
		}
	}
}

func TestRevertAgentAnnotationsTwiceChangesNothingTheSecondTime(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	run := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario"}
	mustAnnotate(t, "AddTagWithProvenance", store.AddTagWithProvenance("event-1", "suspicious", run))
	mustAnnotate(t, "AddCommentWithProvenance", store.AddCommentWithProvenance("event-1", "agent note", run))
	mustAnnotate(t, "SetBookmarkWithProvenance", store.SetBookmarkWithProvenance("event-1", "agent label", run))
	mustAnnotate(t, "AddTag(human)", store.AddTag("event-1", "reviewed", AnnotationCategoryHuman))

	first, err := store.RevertAgentAnnotations("run-1")
	if err != nil {
		t.Fatalf("first RevertAgentAnnotations() error = %v", err)
	}
	if want := (AgentAnnotationRevertResult{RunID: "run-1", TagsRemoved: 1, CommentsRemoved: 1, BookmarksRemoved: 1}); first != want {
		t.Fatalf("first revert = %+v, want %+v", first, want)
	}
	reverted := dumpAnnotationDatabase(t, store)

	second, err := store.RevertAgentAnnotations("run-1")
	if err != nil {
		t.Fatalf("second RevertAgentAnnotations() error = %v", err)
	}
	if want := (AgentAnnotationRevertResult{RunID: "run-1"}); second != want {
		t.Fatalf("second revert = %+v, want %+v", second, want)
	}
	// The second revert leaves every table as the first one left it.
	for table, rows := range dumpAnnotationDatabase(t, store) {
		if strings.Join(rows, "\n") != strings.Join(reverted[table], "\n") {
			t.Fatalf("second revert changed table %s:\n got  %s\n want %s",
				table, strings.Join(rows, "\n      "), strings.Join(reverted[table], "\n      "))
		}
	}
	if got := describeEventAnnotations(t, store, "event-1"); got != "tags=[reviewed] bookmarks=[]" {
		t.Fatalf("event-1 after both reverts = %q, want only the analyst's tag", got)
	}
}

// Undoing a run leaves a bookmark alone once its label is no longer the run's:
// another run relabelled it, or it was relabelled without attribution.
func TestRevertKeepsBookmarkRelabelledAfterTheRun(t *testing.T) {
	runA := AnnotationProvenance{RunID: "run-A", ScenarioID: "scenario"}
	runB := AnnotationProvenance{RunID: "run-B", ScenarioID: "scenario"}

	t.Run("by a later run", func(t *testing.T) {
		store, err := NewAnnotationsStore(t.TempDir())
		if err != nil {
			t.Fatalf("NewAnnotationsStore() error = %v", err)
		}
		t.Cleanup(func() { _ = store.Close() })
		mustAnnotate(t, "SetBookmarkWithProvenance(A)", store.SetBookmarkWithProvenance("event-1", "X from A", runA))
		mustAnnotate(t, "SetBookmarkWithProvenance(B)", store.SetBookmarkWithProvenance("event-1", "Y from B", runB))

		result, err := store.RevertAgentAnnotations("run-A")
		if err != nil {
			t.Fatalf("RevertAgentAnnotations(run-A) error = %v", err)
		}
		if want := (AgentAnnotationRevertResult{RunID: "run-A", BookmarksPreserved: 1}); result != want {
			t.Fatalf("revert run-A = %+v, want %+v", result, want)
		}
		bookmarks, err := store.GetBookmarks("event-1")
		if err != nil {
			t.Fatalf("GetBookmarks() error = %v", err)
		}
		if len(bookmarks) != 1 || bookmarks[0].Label != "Y from B" || bookmarks[0].Provenance == nil || bookmarks[0].Provenance.RunID != "run-B" {
			t.Fatalf("bookmarks after undoing run A = %#v, want run B's label", bookmarks)
		}

		// Run A created the bookmark and is undone, so undoing run B removes it
		// instead of falling back to A's label.
		result, err = store.RevertAgentAnnotations("run-B")
		if err != nil {
			t.Fatalf("RevertAgentAnnotations(run-B) error = %v", err)
		}
		if want := (AgentAnnotationRevertResult{RunID: "run-B", BookmarksRemoved: 1}); result != want {
			t.Fatalf("revert run-B = %+v, want %+v", result, want)
		}
		if got := describeEventAnnotations(t, store, "event-1"); got != "" {
			t.Fatalf("event-1 after undoing both runs = %q, want no annotations", got)
		}
	})

	t.Run("without attribution", func(t *testing.T) {
		store, err := NewAnnotationsStore(t.TempDir())
		if err != nil {
			t.Fatalf("NewAnnotationsStore() error = %v", err)
		}
		t.Cleanup(func() { _ = store.Close() })
		mustAnnotate(t, "SetBookmarkWithProvenance(A)", store.SetBookmarkWithProvenance("event-1", "X from A", runA))
		mustAnnotate(t, "SetBookmarkWithCategory(agent)", store.SetBookmarkWithCategory("event-1", "relabelled", AnnotationCategoryAgent))

		result, err := store.RevertAgentAnnotations("run-A")
		if err != nil {
			t.Fatalf("RevertAgentAnnotations(run-A) error = %v", err)
		}
		if want := (AgentAnnotationRevertResult{RunID: "run-A", BookmarksPreserved: 1}); result != want {
			t.Fatalf("revert run-A = %+v, want %+v", result, want)
		}
		if got := describeEventAnnotations(t, store, "event-1"); got != "tags=[] bookmarks=[agent:relabelled]" {
			t.Fatalf("event-1 after undoing run A = %q, want the relabelled bookmark kept", got)
		}
		current, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{RunID: "run-A", CurrentOnly: true})
		if err != nil || len(current) != 0 {
			t.Fatalf("current run-A provenance = %#v, err = %v; want none", current, err)
		}
	})
}

// A tag one run shares with another stays until the run that created it and
// every run that claimed it are undone, in either order. A tag that existed
// before any run claimed it stays.
func TestRevertRemovesSharedTagOnlyWhenARunCreatedIt(t *testing.T) {
	runA := AnnotationProvenance{RunID: "run-A", ScenarioID: "scenario"}
	runB := AnnotationProvenance{RunID: "run-B", ScenarioID: "scenario"}

	t.Run("creator undone first", func(t *testing.T) {
		store, err := NewAnnotationsStore(t.TempDir())
		if err != nil {
			t.Fatalf("NewAnnotationsStore() error = %v", err)
		}
		t.Cleanup(func() { _ = store.Close() })
		mustAnnotate(t, "AddTagWithProvenance(A)", store.AddTagWithProvenance("event-1", "T", runA))
		mustAnnotate(t, "AddTagWithProvenance(B)", store.AddTagWithProvenance("event-1", "T", runB))

		result, err := store.RevertAgentAnnotations("run-A")
		if err != nil {
			t.Fatalf("RevertAgentAnnotations(run-A) error = %v", err)
		}
		if want := (AgentAnnotationRevertResult{RunID: "run-A", TagsPreserved: 1}); result != want {
			t.Fatalf("revert run-A = %+v, want %+v", result, want)
		}
		tags, err := store.GetTags("event-1")
		if err != nil || len(tags) != 1 || tags[0].Provenance == nil || tags[0].Provenance.RunID != "run-B" {
			t.Fatalf("tags after undoing run A = %#v, err = %v; want T attributed to run B", tags, err)
		}

		// Run B did not create the tag, but run A's undone record shows an agent
		// run did.
		result, err = store.RevertAgentAnnotations("run-B")
		if err != nil {
			t.Fatalf("RevertAgentAnnotations(run-B) error = %v", err)
		}
		if want := (AgentAnnotationRevertResult{RunID: "run-B", TagsRemoved: 1}); result != want {
			t.Fatalf("revert run-B = %+v, want %+v", result, want)
		}
		if got := describeEventAnnotations(t, store, "event-1"); got != "" {
			t.Fatalf("event-1 after undoing both runs = %q, want no annotations", got)
		}
	})

	t.Run("tag existed before the run", func(t *testing.T) {
		store, err := NewAnnotationsStore(t.TempDir())
		if err != nil {
			t.Fatalf("NewAnnotationsStore() error = %v", err)
		}
		t.Cleanup(func() { _ = store.Close() })
		mustAnnotate(t, "AddTag(agent)", store.AddTag("event-1", "T", AnnotationCategoryAgent))
		mustAnnotate(t, "AddTagWithProvenance(A)", store.AddTagWithProvenance("event-1", "T", runA))

		result, err := store.RevertAgentAnnotations("run-A")
		if err != nil {
			t.Fatalf("RevertAgentAnnotations(run-A) error = %v", err)
		}
		if want := (AgentAnnotationRevertResult{RunID: "run-A", TagsPreserved: 1}); result != want {
			t.Fatalf("revert run-A = %+v, want %+v", result, want)
		}
		tags, err := store.GetTags("event-1")
		if err != nil || len(tags) != 1 || tags[0].Category != AnnotationCategoryAgent || tags[0].Provenance != nil {
			t.Fatalf("tags after undoing run A = %#v, err = %v; want the earlier agent tag without attribution", tags, err)
		}
	})
}

// Provenance written before the store recorded what each change did
// (mutation_recorded = 0) cannot tell whether the run created the annotation.
// A revert leaves such a tag or bookmark exactly as it is and counts it as
// skipped: the annotation stays and so does the run's claim on it, so it keeps
// its attribution for the manual review the skip asks for, and every later
// revert of the run skips it again.
func TestRevertSkipsAnnotationsWithLegacyProvenance(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	mustAnnotate(t, "AddTag(agent)", store.AddTag("event-1", "legacy", AnnotationCategoryAgent))
	mustAnnotate(t, "SetBookmarkWithCategory(agent)", store.SetBookmarkWithCategory("event-1", "legacy label", AnnotationCategoryAgent))
	// The mutation columns take their defaults, as for records that older
	// versions wrote before the columns were added.
	if _, err := store.db.Exec(`
		INSERT INTO annotation_provenance (annotation_type, event_id, value, category, run_id, scenario_id)
		VALUES ('tag', 'event-1', 'legacy', 'agent', 'run-1', 'scenario'),
		       ('bookmark', 'event-1', 'legacy label', 'agent', 'run-1', 'scenario')`); err != nil {
		t.Fatalf("insert legacy provenance: %v", err)
	}

	result, err := store.RevertAgentAnnotations("run-1")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations() error = %v", err)
	}
	if want := (AgentAnnotationRevertResult{RunID: "run-1", TagsPreserved: 1, BookmarksPreserved: 1, Skipped: 2}); result != want {
		t.Fatalf("revert = %+v, want %+v", result, want)
	}
	if got := describeEventAnnotations(t, store, "event-1"); got != "tags=[legacy] bookmarks=[agent:legacy label]" {
		t.Fatalf("event-1 after the revert = %q, want both legacy annotations kept", got)
	}
	open, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{RunID: "run-1", CurrentOnly: true})
	if err != nil {
		t.Fatalf("GetAnnotationProvenance(current) error = %v", err)
	}
	if got := strings.Join(provenanceKeys(open), ", "); got != "run-1 tag event-1 legacy, run-1 bookmark event-1 legacy label" {
		t.Fatalf("current run-1 provenance after the revert = %q, want the tag's and the bookmark's", got)
	}
	tags, err := store.GetTags("event-1")
	if err != nil || len(tags) != 1 || tags[0].Provenance == nil || tags[0].Provenance.RunID != "run-1" {
		t.Fatalf("tags after the revert = %#v, err = %v; want the legacy tag still attributed to run-1", tags, err)
	}

	result, err = store.RevertAgentAnnotations("run-1")
	if err != nil {
		t.Fatalf("second RevertAgentAnnotations() error = %v", err)
	}
	if want := (AgentAnnotationRevertResult{RunID: "run-1", TagsPreserved: 1, BookmarksPreserved: 1, Skipped: 2}); result != want {
		t.Fatalf("second revert = %+v, want %+v", result, want)
	}
}

// Removing a bookmark ends its provenance in the same transaction, and opening
// the store ends what older versions left open. A bookmark row deleted without
// either, as older versions did, is passed over: nothing is restored and the
// run's record ends.
func TestRevertPassesOverBookmarkAlreadyRemoved(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	mustAnnotate(t, "SetBookmarkWithProvenance", store.SetBookmarkWithProvenance("event-1", "agent label",
		AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario"}))
	if _, err := store.db.Exec("DELETE FROM bookmarks WHERE event_id = 'event-1'"); err != nil {
		t.Fatalf("delete bookmark: %v", err)
	}

	result, err := store.RevertAgentAnnotations("run-1")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations() error = %v", err)
	}
	if want := (AgentAnnotationRevertResult{RunID: "run-1"}); result != want {
		t.Fatalf("revert = %+v, want %+v", result, want)
	}
	if got := describeEventAnnotations(t, store, "event-1"); got != "" {
		t.Fatalf("event-1 after the revert = %q, want no bookmark restored", got)
	}
	records, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{RunID: "run-1"})
	if err != nil || len(records) != 1 || records[0].RevertedAt == nil {
		t.Fatalf("run-1 provenance after the revert = %#v, err = %v; want the record ended", records, err)
	}
}

// A tag or comment row deleted without ending its provenance, as older
// versions and direct database edits did, is passed over like a removed
// bookmark: nothing is counted and the run's record ends. A comment record
// without a row ID names no comment, so no comment is removed for it.
func TestRevertPassesOverTagAndCommentAlreadyRemoved(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	run := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario"}
	mustAnnotate(t, "AddTagWithProvenance", store.AddTagWithProvenance("event-1", "suspicious", run))
	mustAnnotate(t, "AddCommentWithProvenance", store.AddCommentWithProvenance("event-1", "agent note", run))
	mustAnnotate(t, "AddCommentWithCategory(agent)", store.AddCommentWithCategory("event-1", "unattributed note", AnnotationCategoryAgent))
	for _, statement := range []string{
		"DELETE FROM tags WHERE event_id = 'event-1'",
		"DELETE FROM comments WHERE comment = 'agent note'",
		`INSERT INTO annotation_provenance (annotation_type, event_id, value, category, run_id, scenario_id, mutation_recorded, mutation_created)
		 VALUES ('comment', 'event-1', 'unattributed note', 'agent', 'run-1', 'scenario', 1, 1)`,
	} {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}

	result, err := store.RevertAgentAnnotations("run-1")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations() error = %v", err)
	}
	if want := (AgentAnnotationRevertResult{RunID: "run-1"}); result != want {
		t.Fatalf("revert = %+v, want %+v", result, want)
	}
	comments, err := store.GetComments("event-1")
	if err != nil || len(comments) != 1 || comments[0].Comment != "unattributed note" {
		t.Fatalf("comments after the revert = %#v, err = %v; want the comment without a recorded row kept", comments, err)
	}
	requireRunProvenanceEnded(t, store, "run-1", 3)
}

// A run that added the same tag twice or relabelled its own bookmark has
// several records for one annotation. The revert counts the annotation once,
// decides by all of its records and ends every one of them.
func TestRevertCountsAnAnnotationWithSeveralRecordsOnce(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	run := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario"}
	mustAnnotate(t, "AddTagWithProvenance", store.AddTagWithProvenance("event-1", "suspicious", run))
	mustAnnotate(t, "AddTagWithProvenance(again)", store.AddTagWithProvenance("event-1", "suspicious", run))
	mustAnnotate(t, "SetBookmarkWithProvenance", store.SetBookmarkWithProvenance("event-1", "first", run))
	mustAnnotate(t, "SetBookmarkWithProvenance(relabel)", store.SetBookmarkWithProvenance("event-1", "second", run))

	result, err := store.RevertAgentAnnotations("run-1")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations() error = %v", err)
	}
	if want := (AgentAnnotationRevertResult{RunID: "run-1", TagsRemoved: 1, BookmarksRemoved: 1}); result != want {
		t.Fatalf("revert = %+v, want %+v", result, want)
	}
	if got := describeEventAnnotations(t, store, "event-1"); got != "" {
		t.Fatalf("event-1 after the revert = %q, want no annotations", got)
	}
	requireRunProvenanceEnded(t, store, "run-1", 4)
}

// Undoing a run whose label another run replaced and which then relabelled
// the bookmark again falls back to the other run's label. Undoing the other
// run afterwards removes the bookmark: the run that created it is undone.
func TestRevertFallsBackToTheLabelOfAnotherRunInBetween(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	runA := AnnotationProvenance{RunID: "run-A", ScenarioID: "scenario"}
	runB := AnnotationProvenance{RunID: "run-B", ScenarioID: "scenario"}
	mustAnnotate(t, "SetBookmarkWithProvenance(A)", store.SetBookmarkWithProvenance("event-1", "X from A", runA))
	mustAnnotate(t, "SetBookmarkWithProvenance(B)", store.SetBookmarkWithProvenance("event-1", "Y from B", runB))
	mustAnnotate(t, "SetBookmarkWithProvenance(A again)", store.SetBookmarkWithProvenance("event-1", "Z from A", runA))

	result, err := store.RevertAgentAnnotations("run-A")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations(run-A) error = %v", err)
	}
	if want := (AgentAnnotationRevertResult{RunID: "run-A", BookmarksRestored: 1}); result != want {
		t.Fatalf("revert run-A = %+v, want %+v", result, want)
	}
	bookmarks, err := store.GetBookmarks("event-1")
	if err != nil || len(bookmarks) != 1 || bookmarks[0].Label != "Y from B" || bookmarks[0].Provenance == nil || bookmarks[0].Provenance.RunID != "run-B" {
		t.Fatalf("bookmarks after undoing run A = %#v, err = %v; want run B's label", bookmarks, err)
	}

	result, err = store.RevertAgentAnnotations("run-B")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations(run-B) error = %v", err)
	}
	if want := (AgentAnnotationRevertResult{RunID: "run-B", BookmarksRemoved: 1}); result != want {
		t.Fatalf("revert run-B = %+v, want %+v", result, want)
	}
	if got := describeEventAnnotations(t, store, "event-1"); got != "" {
		t.Fatalf("event-1 after undoing both runs = %q, want no annotations", got)
	}
}

// Undoing a run changes only that run's annotations and records: the same tag
// on another event, another run's annotations, the analyst's annotations and
// agent annotations without provenance stay as they were.
func TestRevertLeavesOtherEventsAndRunsAlone(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	run1 := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario"}
	run2 := AnnotationProvenance{RunID: "run-2", ScenarioID: "scenario"}
	mustAnnotate(t, "AddTag(human)", store.AddTag("event-1", "T", AnnotationCategoryHuman))
	mustAnnotate(t, "AddTagWithProvenance(1)", store.AddTagWithProvenance("event-1", "T", run1))
	mustAnnotate(t, "AddCommentWithProvenance(1)", store.AddCommentWithProvenance("event-1", "run-1 note", run1))
	mustAnnotate(t, "SetBookmarkWithProvenance(1)", store.SetBookmarkWithProvenance("event-1", "run-1 label", run1))
	mustAnnotate(t, "AddTagWithProvenance(2)", store.AddTagWithProvenance("event-2", "T", run2))
	mustAnnotate(t, "AddCommentWithProvenance(2)", store.AddCommentWithProvenance("event-2", "run-2 note", run2))
	mustAnnotate(t, "SetBookmarkWithProvenance(2)", store.SetBookmarkWithProvenance("event-2", "run-2 label", run2))
	mustAnnotate(t, "AddTag(agent)", store.AddTag("event-3", "T", AnnotationCategoryAgent))
	mustAnnotate(t, "AddComment(human)", store.AddComment("event-3", "analyst note"))
	mustAnnotate(t, "SetBookmarkWithCategory(agent)", store.SetBookmarkWithCategory("event-3", "unattributed", AnnotationCategoryAgent))
	before := dumpAnnotationDatabase(t, store)

	result, err := store.RevertAgentAnnotations("run-1")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations(run-1) error = %v", err)
	}
	if want := (AgentAnnotationRevertResult{RunID: "run-1", TagsRemoved: 1, CommentsRemoved: 1, BookmarksRemoved: 1}); result != want {
		t.Fatalf("revert run-1 = %+v, want %+v", result, want)
	}
	if got := describeEventAnnotations(t, store, "event-1"); got != "tags=[T] bookmarks=[]" {
		t.Fatalf("event-1 after undoing run-1 = %q, want only the analyst's tag", got)
	}
	// Every row that does not belong to event-1 or to run-1 is unchanged.
	after := dumpAnnotationDatabase(t, store)
	for _, table := range []string{"tags", "comments", "bookmarks", "annotation_provenance"} {
		if got, want := rowsWithout(after[table], "event-1", "run-1"), rowsWithout(before[table], "event-1", "run-1"); got != want {
			t.Fatalf("undoing run-1 changed other rows of %s:\n got  %s\n want %s", table, got, want)
		}
	}
	current, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{RunID: "run-2", CurrentOnly: true})
	if err != nil || len(current) != 3 {
		t.Fatalf("current run-2 provenance = %#v, err = %v; want all three records", current, err)
	}
}

// rowsWithout joins the dumped rows that mention none of the given values.
func rowsWithout(rows []string, values ...string) string {
	kept := make([]string, 0, len(rows))
next:
	for _, row := range rows {
		for _, value := range values {
			if strings.Contains(row, `"`+value+`"`) {
				continue next
			}
		}
		kept = append(kept, row)
	}
	return strings.Join(kept, "\n      ")
}

// requireRunProvenanceEnded checks that the run has the given number of
// provenance records and that none of them is open.
func requireRunProvenanceEnded(t *testing.T, store *AnnotationsStore, runID string, records int) {
	t.Helper()
	got, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{RunID: runID})
	if err != nil || len(got) != records {
		t.Fatalf("%s provenance = %#v, err = %v; want %d records", runID, got, err, records)
	}
	for _, record := range got {
		if record.RevertedAt == nil {
			t.Fatalf("%s %s record %q is still open after the revert", runID, record.AnnotationType, record.Value)
		}
	}
}
