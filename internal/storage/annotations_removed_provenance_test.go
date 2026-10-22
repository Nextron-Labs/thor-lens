package storage

import (
	"strings"
	"testing"
)

// An agent can remove its own tag or bookmark directly (MCP remove_tag and
// remove_bookmark). That ends every run's claim on the annotation: undoing a
// later run must not bring it back or keep it alive.

func TestRevertDoesNotRestoreBookmarkTheAgentRemoved(t *testing.T) {
	runA := AnnotationProvenance{RunID: "run-A", ScenarioID: "scenario"}
	runB := AnnotationProvenance{RunID: "run-B", ScenarioID: "scenario"}
	tests := []struct {
		name  string
		setup func(t *testing.T, store *AnnotationsStore)
	}{
		{
			name: "label from an earlier run",
			setup: func(t *testing.T, store *AnnotationsStore) {
				mustAnnotate(t, "SetBookmarkWithProvenance(A)", store.SetBookmarkWithProvenance("event-1", "X from A", runA))
			},
		},
		{
			// Run A recorded the older bookmark as its previous value; that
			// bookmark was removed together with A's label.
			name: "label that replaced an older bookmark",
			setup: func(t *testing.T, store *AnnotationsStore) {
				mustAnnotate(t, "SetBookmarkWithCategory(agent)", store.SetBookmarkWithCategory("event-1", "older", AnnotationCategoryAgent))
				mustAnnotate(t, "SetBookmarkWithProvenance(A)", store.SetBookmarkWithProvenance("event-1", "X from A", runA))
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store, err := NewAnnotationsStore(t.TempDir())
			if err != nil {
				t.Fatalf("NewAnnotationsStore() error = %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })

			test.setup(t, store)
			mustAnnotate(t, "DeleteBookmarkWithCategory(agent)", store.DeleteBookmarkWithCategory("event-1", AnnotationCategoryAgent))
			mustAnnotate(t, "SetBookmarkWithProvenance(B)", store.SetBookmarkWithProvenance("event-1", "Y from B", runB))

			result, err := store.RevertAgentAnnotations("run-B")
			if err != nil {
				t.Fatalf("RevertAgentAnnotations(run-B) error = %v", err)
			}
			bookmarks, err := store.GetBookmarks("event-1")
			if err != nil {
				t.Fatalf("GetBookmarks() error = %v", err)
			}
			if len(bookmarks) != 0 {
				t.Fatalf("bookmarks after undoing run B = %s (result %+v), want none: run B created the bookmark after the agent removed the earlier one",
					describeBookmarks(bookmarks), result)
			}
			if result.BookmarksRemoved != 1 || result.BookmarksRestored != 0 || result.BookmarksPreserved != 0 {
				t.Fatalf("revert result = %+v, want one bookmark removed", result)
			}
		})
	}
}

func TestRevertRemovesTagReAddedAfterTheAgentRemovedIt(t *testing.T) {
	runA := AnnotationProvenance{RunID: "run-A", ScenarioID: "scenario"}
	runB := AnnotationProvenance{RunID: "run-B", ScenarioID: "scenario"}
	tests := []struct {
		name   string
		remove func(store *AnnotationsStore) error
	}{
		{"remove_tag", func(store *AnnotationsStore) error {
			return store.DeleteTagWithCategory("event-1", "T", AnnotationCategoryAgent)
		}},
		{"clear agent tags", func(store *AnnotationsStore) error {
			return store.DeleteAllTagsWithCategory(AnnotationCategoryAgent)
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store, err := NewAnnotationsStore(t.TempDir())
			if err != nil {
				t.Fatalf("NewAnnotationsStore() error = %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })

			mustAnnotate(t, "AddTagWithProvenance(A)", store.AddTagWithProvenance("event-1", "T", runA))
			mustAnnotate(t, "remove agent tag", test.remove(store))
			mustAnnotate(t, "AddTagWithProvenance(B)", store.AddTagWithProvenance("event-1", "T", runB))

			result, err := store.RevertAgentAnnotations("run-B")
			if err != nil {
				t.Fatalf("RevertAgentAnnotations(run-B) error = %v", err)
			}
			tags, err := store.GetTags("event-1")
			if err != nil {
				t.Fatalf("GetTags() error = %v", err)
			}
			if len(tags) != 0 || result.TagsRemoved != 1 || result.TagsPreserved != 0 {
				t.Fatalf("after undoing run B: tags = %#v, result = %+v; want the tag run B re-created removed (run A's claim ended with the removal)",
					tags, result)
			}
		})
	}
}

func TestRemovingAgentAnnotationEndsItsProvenanceOnly(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	run := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario"}
	mustAnnotate(t, "AddTagWithProvenance", store.AddTagWithProvenance("event-1", "suspicious", run))
	mustAnnotate(t, "SetBookmarkWithProvenance", store.SetBookmarkWithProvenance("event-1", "agent label", run))
	mustAnnotate(t, "AddCommentWithProvenance", store.AddCommentWithProvenance("event-1", "agent comment", run))
	mustAnnotate(t, "AddTag(human)", store.AddTag("event-1", "suspicious", AnnotationCategoryHuman))
	mustAnnotate(t, "SetBookmark(human)", store.SetBookmark("event-1", "analyst label"))

	openTypes := func() string {
		t.Helper()
		records, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{RunID: "run-1"})
		if err != nil {
			t.Fatalf("GetAnnotationProvenance() error = %v", err)
		}
		var open []string
		for _, record := range records {
			if record.RevertedAt == nil {
				open = append(open, record.AnnotationType)
			}
		}
		return strings.Join(open, ",")
	}

	// The analyst's identical tag and own bookmark are different annotations.
	mustAnnotate(t, "DeleteTag(human)", store.DeleteTag("event-1", "suspicious"))
	mustAnnotate(t, "DeleteBookmark(human)", store.DeleteBookmark("event-1"))
	if got := openTypes(); got != "tag,bookmark,comment" {
		t.Fatalf("open provenance after removing the analyst's annotations = %q, want all of run-1's", got)
	}

	mustAnnotate(t, "DeleteTagWithCategory(agent)", store.DeleteTagWithCategory("event-1", "suspicious", AnnotationCategoryAgent))
	if got := openTypes(); got != "bookmark,comment" {
		t.Fatalf("open provenance after removing the agent tag = %q, want bookmark,comment", got)
	}
	mustAnnotate(t, "DeleteBookmarkWithCategory(agent)", store.DeleteBookmarkWithCategory("event-1", AnnotationCategoryAgent))
	if got := openTypes(); got != "comment" {
		t.Fatalf("open provenance after removing the agent bookmark = %q, want comment", got)
	}
}

// Databases written before removals ended provenance still hold open records
// for annotations removed back then. Opening the store ends them once.
func TestReopenEndsProvenanceOfAnnotationsRemovedEarlier(t *testing.T) {
	dir := t.TempDir()
	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	runA := AnnotationProvenance{RunID: "run-A", ScenarioID: "scenario"}
	runB := AnnotationProvenance{RunID: "run-B", ScenarioID: "scenario"}
	// removeLikeOlderVersions deletes an agent annotation the way remove_tag and
	// remove_bookmark used to: without touching its provenance.
	removeLikeOlderVersions := func(statement string, args ...any) {
		t.Helper()
		if _, err := store.db.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	// Removed, then re-created by run B.
	mustAnnotate(t, "SetBookmarkWithProvenance(A)", store.SetBookmarkWithProvenance("bookmark-recreated", "X from A", runA))
	removeLikeOlderVersions("DELETE FROM bookmarks WHERE event_id = ? AND category = 'agent'", "bookmark-recreated")
	mustAnnotate(t, "SetBookmarkWithProvenance(B)", store.SetBookmarkWithProvenance("bookmark-recreated", "Y from B", runB))
	mustAnnotate(t, "AddTagWithProvenance(A)", store.AddTagWithProvenance("tag-recreated", "T", runA))
	removeLikeOlderVersions("DELETE FROM tags WHERE event_id = ? AND tag = 'T' AND category = 'agent'", "tag-recreated")
	mustAnnotate(t, "AddTagWithProvenance(B)", store.AddTagWithProvenance("tag-recreated", "T", runB))
	// Removed and still absent.
	mustAnnotate(t, "AddTagWithProvenance(A)", store.AddTagWithProvenance("tag-removed", "gone", runA))
	removeLikeOlderVersions("DELETE FROM tags WHERE event_id = ? AND category = 'agent'", "tag-removed")
	mustAnnotate(t, "SetBookmarkWithProvenance(A)", store.SetBookmarkWithProvenance("bookmark-removed", "gone", runA))
	removeLikeOlderVersions("DELETE FROM bookmarks WHERE event_id = ? AND category = 'agent'", "bookmark-removed")
	// Live claims of both runs: a shared tag and a bookmark B relabelled, whose
	// earlier label A's claim keeps as the value to fall back to.
	mustAnnotate(t, "AddTagWithProvenance(A)", store.AddTagWithProvenance("shared", "shared", runA))
	mustAnnotate(t, "AddTagWithProvenance(B)", store.AddTagWithProvenance("shared", "shared", runB))
	mustAnnotate(t, "SetBookmarkWithProvenance(A)", store.SetBookmarkWithProvenance("shared", "first", runA))
	mustAnnotate(t, "SetBookmarkWithProvenance(B)", store.SetBookmarkWithProvenance("shared", "second", runB))

	store = reopenAnnotationsStore(t, store, dir)
	records, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{})
	if err != nil {
		t.Fatalf("GetAnnotationProvenance() error = %v", err)
	}
	var open, ended []string
	for _, record := range records {
		key := record.Provenance.RunID + " " + record.AnnotationType + " " + record.EventID
		if record.RevertedAt == nil {
			open = append(open, key)
		} else {
			ended = append(ended, key)
		}
	}
	wantEnded := []string{
		"run-A bookmark bookmark-recreated",
		"run-A tag tag-recreated",
		"run-A tag tag-removed",
		"run-A bookmark bookmark-removed",
	}
	if strings.Join(ended, "\n") != strings.Join(wantEnded, "\n") {
		t.Fatalf("provenance ended at reopen:\n  %s\nwant:\n  %s\nstill open:\n  %s",
			strings.Join(ended, "\n  "), strings.Join(wantEnded, "\n  "), strings.Join(open, "\n  "))
	}

	opened := dumpAnnotationDatabase(t, store)
	store = reopenAnnotationsStore(t, store, dir)
	for table, rows := range dumpAnnotationDatabase(t, store) {
		if strings.Join(rows, "\n") != strings.Join(opened[table], "\n") {
			t.Fatalf("second reopen changed table %s:\n got  %s\n want %s",
				table, strings.Join(rows, "\n      "), strings.Join(opened[table], "\n      "))
		}
	}

	result, err := store.RevertAgentAnnotations("run-B")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations(run-B) error = %v", err)
	}
	if result.TagsRemoved != 1 || result.TagsPreserved != 1 || result.BookmarksRemoved != 1 || result.BookmarksRestored != 1 {
		t.Fatalf("revert run-B result = %+v, want the re-created tag and bookmark removed and the shared ones kept", result)
	}
	for _, check := range []struct {
		eventID string
		want    string
	}{
		{"bookmark-recreated", ""},
		{"tag-recreated", ""},
		{"shared", "tags=[shared] bookmarks=[agent:first]"},
	} {
		if got := describeEventAnnotations(t, store, check.eventID); got != check.want {
			t.Fatalf("%s after undoing run B = %q, want %q", check.eventID, got, check.want)
		}
	}
}

func mustAnnotate(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s error = %v", what, err)
	}
}

func describeBookmarks(bookmarks []Bookmark) string {
	parts := make([]string, 0, len(bookmarks))
	for _, bookmark := range bookmarks {
		parts = append(parts, bookmark.Category+":"+bookmark.Label)
	}
	return "[" + strings.Join(parts, " ") + "]"
}

func describeEventAnnotations(t *testing.T, store *AnnotationsStore, eventID string) string {
	t.Helper()
	tags, err := store.GetTags(eventID)
	if err != nil {
		t.Fatalf("GetTags(%s) error = %v", eventID, err)
	}
	bookmarks, err := store.GetBookmarks(eventID)
	if err != nil {
		t.Fatalf("GetBookmarks(%s) error = %v", eventID, err)
	}
	if len(tags) == 0 && len(bookmarks) == 0 {
		return ""
	}
	names := make([]string, 0, len(tags))
	for _, tag := range tags {
		names = append(names, tag.Name)
	}
	return "tags=[" + strings.Join(names, " ") + "] bookmarks=" + describeBookmarks(bookmarks)
}
