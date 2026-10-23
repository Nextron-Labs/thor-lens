package storage

import (
	"strings"
	"testing"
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
// A revert keeps such annotations and counts them as skipped. The run's claim
// on a kept tag ends; its claim on a kept bookmark stays open, so the bookmark
// keeps its attribution and every later revert of the run skips it again.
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
	if got := provenanceKeys(open); len(got) != 1 || got[0] != "run-1 bookmark event-1 legacy label" {
		t.Fatalf("current run-1 provenance after the revert = %q, want the bookmark's only", got)
	}

	result, err = store.RevertAgentAnnotations("run-1")
	if err != nil {
		t.Fatalf("second RevertAgentAnnotations() error = %v", err)
	}
	if want := (AgentAnnotationRevertResult{RunID: "run-1", BookmarksPreserved: 1, Skipped: 1}); result != want {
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
