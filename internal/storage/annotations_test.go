package storage

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestGetEventAnnotationsBatch(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.AddTag("event-1", "suspicious", "agent"); err != nil {
		t.Fatalf("AddTag() error = %v", err)
	}
	if err := store.AddComment("event-1", "comment"); err != nil {
		t.Fatalf("AddComment() error = %v", err)
	}
	if err := store.SetBookmark("event-2", "review"); err != nil {
		t.Fatalf("SetBookmark() error = %v", err)
	}

	annotations, err := store.GetEventAnnotationsBatch([]string{"event-1", "event-2", "event-1"})
	if err != nil {
		t.Fatalf("GetEventAnnotationsBatch() error = %v", err)
	}
	if len(annotations) != 2 {
		t.Fatalf("annotation count = %d, want 2", len(annotations))
	}
	if len(annotations["event-1"].Tags) != 1 || annotations["event-1"].CommentCount != 1 {
		t.Fatalf("event-1 annotations = %#v", annotations["event-1"])
	}
	if !annotations["event-2"].Bookmarked {
		t.Fatalf("event-2 annotations = %#v, want bookmarked", annotations["event-2"])
	}
}

func TestGetCommentedEventIDs(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.AddComment("event-1", "first"); err != nil {
		t.Fatalf("AddComment() error = %v", err)
	}
	if err := store.AddComment("event-1", "second"); err != nil {
		t.Fatalf("AddComment() error = %v", err)
	}
	if err := store.AddComment("event-2", "third"); err != nil {
		t.Fatalf("AddComment() error = %v", err)
	}

	eventIDs, err := store.GetCommentedEventIDs()
	if err != nil {
		t.Fatalf("GetCommentedEventIDs() error = %v", err)
	}
	if len(eventIDs) != 2 {
		t.Fatalf("event IDs = %#v, want 2 distinct IDs", eventIDs)
	}
	got := make(map[string]bool, len(eventIDs))
	for _, eventID := range eventIDs {
		got[eventID] = true
	}
	if !got["event-1"] || !got["event-2"] {
		t.Fatalf("event IDs = %#v, want event-1 and event-2", eventIDs)
	}
}

func TestGetCommentsParsesSQLiteTimestamp(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const createdAt = "2026-07-17 10:24:01"
	if _, err := store.db.Exec(
		"INSERT INTO comments (event_id, comment, created_at) VALUES (?, ?, ?)",
		"event-1", "timestamped", createdAt,
	); err != nil {
		t.Fatalf("insert comment: %v", err)
	}

	comments, err := store.GetComments("event-1")
	if err != nil {
		t.Fatalf("GetComments() error = %v", err)
	}
	if len(comments) != 1 {
		t.Fatalf("comments = %#v, want one", comments)
	}
	want := time.Date(2026, time.July, 17, 10, 24, 1, 0, time.UTC)
	if !comments[0].CreatedAt.Equal(want) {
		t.Fatalf("created_at = %v, want %v", comments[0].CreatedAt, want)
	}
}

func TestAnnotationEventIDsByCategory(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.AddTag("human-event", "reviewed", AnnotationCategoryHuman); err != nil {
		t.Fatalf("AddTag(human) error = %v", err)
	}
	if err := store.AddTag("agent-event", "suspicious", AnnotationCategoryAgent); err != nil {
		t.Fatalf("AddTag(agent) error = %v", err)
	}
	if err := store.AddComment("human-event", "analyst note"); err != nil {
		t.Fatalf("AddComment(human) error = %v", err)
	}
	if err := store.AddCommentWithCategory("agent-event", "agent note", AnnotationCategoryAgent); err != nil {
		t.Fatalf("AddComment(agent) error = %v", err)
	}
	if err := store.SetBookmark("human-event", "analyst"); err != nil {
		t.Fatalf("SetBookmark(human) error = %v", err)
	}
	if err := store.SetBookmarkWithCategory("agent-event", "agent", AnnotationCategoryAgent); err != nil {
		t.Fatalf("SetBookmark(agent) error = %v", err)
	}
	if err := store.SetBookmarkWithCategory("human-event", "also agent", AnnotationCategoryAgent); err != nil {
		t.Fatalf("SetBookmark(second origin) error = %v", err)
	}

	tests := []struct {
		name       string
		load       func([]string) ([]string, error)
		categories []string
		want       map[string]bool
	}{
		{"human tags", store.GetTaggedEventIDsByCategories, []string{"human"}, map[string]bool{"human-event": true}},
		{"agent tags", store.GetTaggedEventIDsByCategories, []string{"agent"}, map[string]bool{"agent-event": true}},
		{"human comments", store.GetCommentedEventIDsByCategories, []string{"human"}, map[string]bool{"human-event": true}},
		{"agent comments", store.GetCommentedEventIDsByCategories, []string{"agent"}, map[string]bool{"agent-event": true}},
		{"human bookmarks", store.GetBookmarkedEventIDsByCategories, []string{"human"}, map[string]bool{"human-event": true}},
		{"agent bookmarks", store.GetBookmarkedEventIDsByCategories, []string{"agent"}, map[string]bool{"human-event": true, "agent-event": true}},
		{"either bookmark origin", store.GetBookmarkedEventIDsByCategories, []string{"human", "agent"}, map[string]bool{"human-event": true, "agent-event": true}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := test.load(test.categories)
			if err != nil {
				t.Fatalf("load() error = %v", err)
			}
			if len(got) != len(test.want) {
				t.Fatalf("event IDs = %#v, want %#v", got, test.want)
			}
			for _, eventID := range got {
				if !test.want[eventID] {
					t.Fatalf("unexpected event ID %q in %#v", eventID, got)
				}
			}
		})
	}

	comments, err := store.GetComments("agent-event")
	if err != nil || len(comments) != 1 || comments[0].Category != AnnotationCategoryAgent {
		t.Fatalf("agent comments = %#v, err = %v", comments, err)
	}
	annotations, err := store.GetEventAnnotations("human-event")
	if err != nil {
		t.Fatalf("GetEventAnnotations() error = %v", err)
	}
	if len(annotations.BookmarkCategories) != 2 {
		t.Fatalf("bookmark categories = %#v, want both origins", annotations.BookmarkCategories)
	}
}

func TestAnnotationCategoryMigrationPreservesLegacyData(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(dir, "annotations.sqlite"))
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	legacySchema := `
		CREATE TABLE tags (event_id TEXT NOT NULL, tag TEXT NOT NULL, category TEXT DEFAULT 'human', created_at TEXT DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY (event_id, tag));
		CREATE TABLE comments (id INTEGER PRIMARY KEY AUTOINCREMENT, event_id TEXT NOT NULL, comment TEXT NOT NULL, created_at TEXT DEFAULT CURRENT_TIMESTAMP);
		CREATE TABLE bookmarks (event_id TEXT PRIMARY KEY, label TEXT, created_at TEXT DEFAULT CURRENT_TIMESTAMP);
		INSERT INTO tags (event_id, tag) VALUES ('legacy-event', 'reviewed');
		INSERT INTO tags (event_id, tag, category, created_at) VALUES ('agent-event', 'suspicious', 'agent', '2026-07-17 10:24:00');
		INSERT INTO comments (event_id, comment) VALUES ('legacy-event', 'analyst note');
		INSERT INTO comments (event_id, comment, created_at) VALUES ('agent-event', '[AI agent] automated note', '2026-07-17 10:24:01');
		INSERT INTO bookmarks (event_id, label) VALUES ('legacy-event', 'important');
		INSERT INTO bookmarks (event_id, label, created_at) VALUES ('agent-event', 'automated', '2026-07-17 10:24:00');
	`
	if _, err := db.Exec(legacySchema); err != nil {
		db.Close()
		t.Fatalf("create legacy database: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("migrate legacy database: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	humanComments, err := store.GetComments("legacy-event")
	if err != nil || len(humanComments) != 1 || humanComments[0].Category != AnnotationCategoryHuman {
		t.Fatalf("human comments = %#v, err = %v", humanComments, err)
	}
	agentComments, err := store.GetComments("agent-event")
	if err != nil || len(agentComments) != 1 || agentComments[0].Category != AnnotationCategoryAgent {
		t.Fatalf("agent comments = %#v, err = %v", agentComments, err)
	}
	if err := store.SetBookmarkWithCategory("legacy-event", "agent bookmark", AnnotationCategoryAgent); err != nil {
		t.Fatalf("add agent bookmark after migration: %v", err)
	}
	annotations, err := store.GetEventAnnotations("legacy-event")
	if err != nil {
		t.Fatalf("GetEventAnnotations() error = %v", err)
	}
	if len(annotations.Tags) != 1 || annotations.Tags[0].Category != AnnotationCategoryHuman {
		t.Fatalf("migrated tags = %#v", annotations.Tags)
	}
	if len(annotations.BookmarkCategories) != 2 {
		t.Fatalf("migrated bookmark categories = %#v", annotations.BookmarkCategories)
	}
	agentAnnotations, err := store.GetEventAnnotations("agent-event")
	if err != nil {
		t.Fatalf("GetEventAnnotations(agent) error = %v", err)
	}
	if len(agentAnnotations.BookmarkCategories) != 1 || agentAnnotations.BookmarkCategories[0] != AnnotationCategoryAgent {
		t.Fatalf("migrated agent bookmark categories = %#v", agentAnnotations.BookmarkCategories)
	}
}

func TestSelectionForeignKeysAreEnforced(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.AddToSelection(999, "event-1"); err == nil {
		t.Fatal("AddToSelection() accepted a missing selection")
	}
}
