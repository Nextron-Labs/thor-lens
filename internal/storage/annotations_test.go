package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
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

func TestGetEventAnnotationsFullBatchIncludesActiveCommentProvenance(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	provenance := validScoreShadowBundleProvenance("child-event", "seed-event", "parent-event")
	if err := store.ApplyAgentAnnotationBundle(
		"child-event",
		[]string{"anydesk"},
		"[AI agent] A webshell silently installed AnyDesk.",
		false,
		"",
		provenance,
	); err != nil {
		t.Fatalf("ApplyAgentAnnotationBundle() error = %v", err)
	}
	if err := store.AddComment("child-event", "Human analyst note"); err != nil {
		t.Fatalf("AddComment() error = %v", err)
	}

	annotations, err := store.GetEventAnnotationsFullBatch([]string{"child-event"})
	if err != nil {
		t.Fatalf("GetEventAnnotationsFullBatch() error = %v", err)
	}
	comments := annotations["child-event"].Comments
	if len(comments) != 2 {
		t.Fatalf("comments = %#v, want agent and human comments", comments)
	}
	var agentComment, humanComment *Comment
	for i := range comments {
		switch comments[i].Category {
		case AnnotationCategoryAgent:
			agentComment = &comments[i]
		case AnnotationCategoryHuman:
			humanComment = &comments[i]
		}
	}
	if agentComment == nil || agentComment.Provenance == nil {
		t.Fatalf("agent comment provenance missing from full batch: %#v", comments)
	}
	got := agentComment.Provenance
	if got.RunID != provenance.RunID || got.ScenarioID != provenance.ScenarioID ||
		got.SeedEventID != provenance.SeedEventID || got.ParentEventID != provenance.ParentEventID ||
		got.RelationType != provenance.RelationType || got.Relationship != provenance.Relationship ||
		got.GateVersion != provenance.GateVersion || len(got.EvidenceEventIDs) != 3 {
		t.Fatalf("full batch provenance = %#v, want exact structured correlation", got)
	}
	if humanComment == nil || humanComment.Provenance != nil {
		t.Fatalf("human comment inherited agent provenance: %#v", humanComment)
	}
}

// The comment readers resolve the active provenance of every comment with a
// correlated subquery. Without an index on the annotation row id each lookup
// scans the whole provenance table (about 1 s for a 200-event page at 80k
// provenance rows), so the plan is pinned here for the statement GetComments
// and GetEventAnnotationsFullBatch run.
func TestCommentProvenanceLookupsUseRowIndex(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	tests := []struct {
		name     string
		eventIDs []string
	}{
		{"GetComments", []string{"event-1"}},
		{"GetEventAnnotationsFullBatch", []string{"event-1", "event-2"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			placeholders, args := annotationIDArgs(test.eventIDs)
			details := commentQueryPlan(t, store, commentsQuery(placeholders, store.liveComment("+c.")), args)
			var lookups []string
			for _, detail := range details {
				if strings.Contains(detail, "latest") {
					lookups = append(lookups, detail)
				}
			}
			if len(lookups) != 1 || !strings.Contains(lookups[0], "idx_annotation_provenance_row") {
				t.Fatalf("provenance lookup plan = %q, want one search on idx_annotation_provenance_row (full plan %q)", lookups, details)
			}
			requireCommentSearchByEvent(t, details)
		})
	}
}

// The event list's comment counts, like the comments themselves, search the
// comments of the page's events. idx_comments_live, led by deleted_at, would
// visit every live comment of the case instead.
func TestCommentCountsSearchTheEventIndex(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	placeholders, args := annotationIDArgs([]string{"event-1", "event-2"})
	requireCommentSearchByEvent(t, commentQueryPlan(t, store, commentCountsQuery(placeholders, store.liveComment("+c.")), args))
}

func commentQueryPlan(t *testing.T, store *AnnotationsStore, query string, args []any) []string {
	t.Helper()
	rows, err := store.db.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN error = %v", err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatalf("scan plan row: %v", err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read plan: %v", err)
	}
	return details
}

func requireCommentSearchByEvent(t *testing.T, details []string) {
	t.Helper()
	if !slices.ContainsFunc(details, func(detail string) bool {
		return strings.HasPrefix(detail, "SEARCH c USING ") && strings.Contains(detail, "INDEX idx_comments_event_id (event_id=?)")
	}) {
		t.Fatalf("comments are not searched by event (plan %q)", details)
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

func TestIdenticalHumanAndAgentTagsCoexistAndDeleteIndependently(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const (
		eventID = "event-1"
		tagName = "correlated"
	)
	if err := store.AddTag(eventID, tagName, AnnotationCategoryHuman); err != nil {
		t.Fatalf("AddTag(human) error = %v", err)
	}
	if err := store.AddTagWithProvenance(eventID, tagName, AnnotationProvenance{
		RunID: "run-1", ScenarioID: "score-shadow", SeedEventID: "seed-1",
	}); err != nil {
		t.Fatalf("AddTagWithProvenance(agent) error = %v", err)
	}

	tags, err := store.GetTags(eventID)
	if err != nil {
		t.Fatalf("GetTags() error = %v", err)
	}
	if len(tags) != 2 {
		t.Fatalf("tags = %#v, want identical human and agent rows", tags)
	}
	byCategory := make(map[string]Tag, len(tags))
	for _, tag := range tags {
		byCategory[tag.Category] = tag
	}
	if byCategory[AnnotationCategoryHuman].Provenance != nil {
		t.Fatalf("human tag provenance = %#v, want nil", byCategory[AnnotationCategoryHuman].Provenance)
	}
	if provenance := byCategory[AnnotationCategoryAgent].Provenance; provenance == nil || provenance.RunID != "run-1" {
		t.Fatalf("agent tag provenance = %#v, want run-1", provenance)
	}

	if err := store.DeleteTagWithCategory(eventID, tagName, AnnotationCategoryAgent); err != nil {
		t.Fatalf("DeleteTagWithCategory(agent) error = %v", err)
	}
	tags, err = store.GetTags(eventID)
	if err != nil || len(tags) != 1 || tags[0].Category != AnnotationCategoryHuman {
		t.Fatalf("tags after agent delete = %#v, err = %v; want human tag", tags, err)
	}
	if err := store.DeleteTag(eventID, tagName); err != nil {
		t.Fatalf("DeleteTag(human) error = %v", err)
	}
	tags, err = store.GetTags(eventID)
	if err != nil || len(tags) != 0 {
		t.Fatalf("tags after human delete = %#v, err = %v; want none", tags, err)
	}
}

func TestAddTagIfMissingReportsWhetherItAddedTheTag(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	for _, step := range []struct {
		tag, category string
		want          bool
	}{
		{"reviewed", AnnotationCategoryHuman, true},
		{"reviewed", AnnotationCategoryHuman, false},
		{"reviewed", AnnotationCategoryAgent, true},
		{"reviewed", AnnotationCategoryAgent, false},
		{"other", AnnotationCategoryHuman, true},
	} {
		created, err := store.AddTagIfMissing("event-1", step.tag, step.category)
		if err != nil || created != step.want {
			t.Fatalf("AddTagIfMissing(%s, %s) = %v, %v; want %v", step.tag, step.category, created, err, step.want)
		}
	}
	if _, err := store.AddTagIfMissing("event-1", ReservedCaseDispositionTag, AnnotationCategoryHuman); err != ErrReservedCaseDispositionTag {
		t.Fatalf("AddTagIfMissing(reserved) error = %v, want %v", err, ErrReservedCaseDispositionTag)
	}
	tags, err := store.GetTags("event-1")
	if err != nil || len(tags) != 3 {
		t.Fatalf("tags = %#v, err = %v; want reviewed twice (human, agent) and other", tags, err)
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
	if err := store.AddTag("legacy-event", "reviewed", AnnotationCategoryAgent); err != nil {
		t.Fatalf("add same agent tag after migration: %v", err)
	}
	migratedTags, err := store.GetTags("legacy-event")
	if err != nil || len(migratedTags) != 2 {
		t.Fatalf("same-text tags after migration = %#v, err = %v; want both categories", migratedTags, err)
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

// reopenAnnotationsStore closes store and opens the same case folder again, as
// a server restart or a case re-activation does.
func reopenAnnotationsStore(t *testing.T, store *AnnotationsStore, dir string) *AnnotationsStore {
	t.Helper()
	if err := store.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	reopened, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("reopen annotations store: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	return reopened
}

func TestReopenKeepsHumanBookmarkNearAgentAnnotations(t *testing.T) {
	dir := t.TempDir()
	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	provenance := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1"}
	if err := store.AddTagWithProvenance("event-1", "suspicious", provenance); err != nil {
		t.Fatalf("AddTagWithProvenance() error = %v", err)
	}
	if err := store.AddCommentWithProvenance("event-1", "[AI agent] Looks malicious.", provenance); err != nil {
		t.Fatalf("AddCommentWithProvenance() error = %v", err)
	}
	// The analyst reacts to the live AI annotations within seconds.
	if err := store.SetBookmark("event-1", "analyst bookmark"); err != nil {
		t.Fatalf("SetBookmark() error = %v", err)
	}

	store = reopenAnnotationsStore(t, store, dir)
	bookmarks, err := store.GetBookmarks("event-1")
	if err != nil {
		t.Fatalf("GetBookmarks() error = %v", err)
	}
	if len(bookmarks) != 1 || bookmarks[0].Category != AnnotationCategoryHuman || bookmarks[0].Label != "analyst bookmark" {
		t.Fatalf("bookmarks after reopen = %#v, want the analyst bookmark to stay human", bookmarks)
	}
}

func TestReopenKeepsHumanCommentWithAgentPrefix(t *testing.T) {
	dir := t.TempDir()
	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const (
		pasted = "[AI agent] summary pasted from the report"
		agent  = "[AI agent] written by an agent"
	)
	if err := store.AddComment("event-1", pasted); err != nil {
		t.Fatalf("AddComment() error = %v", err)
	}
	if err := store.AddCommentWithCategory("event-1", agent, AnnotationCategoryAgent); err != nil {
		t.Fatalf("AddCommentWithCategory() error = %v", err)
	}

	store = reopenAnnotationsStore(t, store, dir)
	comments, err := store.GetComments("event-1")
	if err != nil {
		t.Fatalf("GetComments() error = %v", err)
	}
	categories := make(map[string]string, len(comments))
	for _, comment := range comments {
		categories[comment.Comment] = comment.Category
	}
	if len(categories) != 2 || categories[pasted] != AnnotationCategoryHuman || categories[agent] != AnnotationCategoryAgent {
		t.Fatalf("comment categories after reopen = %#v, want pasted=human and agent=agent", categories)
	}
}

// dumpAnnotationDatabase renders every table row, every schema object and the
// schema version of the store's database as text so two openings can be
// compared exactly.
func dumpAnnotationDatabase(t *testing.T, store *AnnotationsStore) map[string][]string {
	t.Helper()
	queryLines := func(query string) []string {
		rows, err := store.db.Query(query)
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		defer rows.Close()
		columns, err := rows.Columns()
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		var lines []string
		for rows.Next() {
			values := make([]any, len(columns))
			targets := make([]any, len(columns))
			for i := range values {
				targets[i] = &values[i]
			}
			if err := rows.Scan(targets...); err != nil {
				t.Fatalf("%s: %v", query, err)
			}
			lines = append(lines, fmt.Sprintf("%#v", values))
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return lines
	}

	var tables []string
	nameRows, err := store.db.Query("SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name")
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	for nameRows.Next() {
		var name string
		if err := nameRows.Scan(&name); err != nil {
			nameRows.Close()
			t.Fatalf("scan table name: %v", err)
		}
		tables = append(tables, name)
	}
	if err := nameRows.Close(); err != nil {
		t.Fatalf("list tables: %v", err)
	}

	dump := map[string][]string{
		"sqlite_master":       queryLines("SELECT type, name, tbl_name, sql FROM sqlite_master ORDER BY type, name"),
		"pragma user_version": queryLines("PRAGMA user_version"),
	}
	for _, table := range tables {
		dump[table] = queryLines("SELECT * FROM " + table + " ORDER BY rowid")
	}
	return dump
}

func TestReopenLeavesCurrentSchemaDatabaseUnchanged(t *testing.T) {
	dir := t.TempDir()
	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	run := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1"}
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s error = %v", what, err)
		}
	}
	// Human and agent annotations of every kind, including identical tag text
	// from both origins and the situations that look like legacy rows: an
	// analyst bookmark made right after agent annotations and a human comment
	// that starts with the agent prefix.
	must("AddTag(human)", store.AddTag("event-1", "reviewed", AnnotationCategoryHuman))
	must("AddTag(same text, human)", store.AddTag("event-1", "suspicious", AnnotationCategoryHuman))
	must("AddTagWithProvenance", store.AddTagWithProvenance("event-1", "suspicious", run))
	must("AddCommentWithProvenance", store.AddCommentWithProvenance("event-1", "[AI agent] Looks malicious.", run))
	must("SetBookmark(human)", store.SetBookmark("event-1", "analyst bookmark"))
	must("AddComment(prefix)", store.AddComment("event-2", "[AI agent] summary pasted from the report"))
	must("SetBookmarkWithProvenance", store.SetBookmarkWithProvenance("event-2", "agent bookmark", run))
	must("ApplyAgentAnnotationBundle", store.ApplyAgentAnnotationBundle(
		"child-event", []string{"anydesk"}, "[AI agent] Installed by a webshell.", true, "child bookmark",
		validScoreShadowBundleProvenance("child-event", "seed-event", "parent-event"),
	))
	selectionID, err := store.CreateSelection("case set")
	must("CreateSelection", err)
	must("AddToSelection", store.AddToSelection(selectionID, "event-1"))
	_, _, err = store.AddExclusionFilter("noise", "entity")
	must("AddExclusionFilter", err)
	_, err = store.DismissCaseEvent("event-3", CaseDispositionReasonFalsePositive, "reviewed")
	must("DismissCaseEvent", err)
	_, err = store.UpsertAIAssessment(validAIAssessment("event-1", "run-1", "scenario-1", time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC)))
	must("UpsertAIAssessment", err)

	want := dumpAnnotationDatabase(t, store)
	for _, table := range []string{"tags", "comments", "bookmarks", "annotation_provenance", "selection_events", "exclusion_filters", "case_dispositions", "ai_assessments"} {
		if len(want[table]) == 0 {
			t.Fatalf("fixture left table %s empty; the comparison would prove nothing", table)
		}
	}
	for opening := 1; opening <= 2; opening++ {
		store = reopenAnnotationsStore(t, store, dir)
		got := dumpAnnotationDatabase(t, store)
		if len(got) != len(want) {
			t.Fatalf("reopen %d: tables = %d, want %d", opening, len(got), len(want))
		}
		for table, wantRows := range want {
			if gotRows := got[table]; strings.Join(gotRows, "\n") != strings.Join(wantRows, "\n") {
				t.Fatalf("reopen %d changed table %s:\n got  %s\n want %s",
					opening, table, strings.Join(gotRows, "\n      "), strings.Join(wantRows, "\n      "))
			}
		}
	}
}

func TestLegacyCategoryBackfillRunsOnlyWhenUpgrading(t *testing.T) {
	const legacyRows = `
		INSERT INTO comments (event_id, comment) VALUES ('legacy-event', 'analyst note');
		INSERT INTO comments (event_id, comment) VALUES ('agent-event', '[AI agent] automated note');
	`
	tests := []struct {
		name   string
		schema string
	}{
		{
			name: "no category columns",
			schema: `
				CREATE TABLE tags (event_id TEXT NOT NULL, tag TEXT NOT NULL, created_at TEXT DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY (event_id, tag));
				CREATE TABLE comments (id INTEGER PRIMARY KEY AUTOINCREMENT, event_id TEXT NOT NULL, comment TEXT NOT NULL, created_at TEXT DEFAULT CURRENT_TIMESTAMP);
				CREATE TABLE bookmarks (event_id TEXT PRIMARY KEY, label TEXT, created_at TEXT DEFAULT CURRENT_TIMESTAMP);
			`,
		},
		{
			name: "only tags categorized",
			schema: `
				CREATE TABLE tags (event_id TEXT NOT NULL, tag TEXT NOT NULL, category TEXT DEFAULT 'human', created_at TEXT DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY (event_id, tag));
				CREATE TABLE comments (id INTEGER PRIMARY KEY AUTOINCREMENT, event_id TEXT NOT NULL, comment TEXT NOT NULL, created_at TEXT DEFAULT CURRENT_TIMESTAMP);
				CREATE TABLE bookmarks (event_id TEXT PRIMARY KEY, label TEXT, created_at TEXT DEFAULT CURRENT_TIMESTAMP);
			`,
		},
		{
			// The ALTER statements run one table at a time, so a crash can leave
			// bookmarks as the only table without the column.
			name: "upgrade interrupted before bookmarks",
			schema: `
				CREATE TABLE tags (event_id TEXT NOT NULL, tag TEXT NOT NULL, category TEXT DEFAULT 'human', created_at TEXT DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY (event_id, tag));
				CREATE TABLE comments (id INTEGER PRIMARY KEY AUTOINCREMENT, event_id TEXT NOT NULL, comment TEXT NOT NULL, category TEXT DEFAULT 'human', created_at TEXT DEFAULT CURRENT_TIMESTAMP);
				CREATE TABLE bookmarks (event_id TEXT PRIMARY KEY, label TEXT, created_at TEXT DEFAULT CURRENT_TIMESTAMP);
			`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			legacy, err := sql.Open("sqlite3", filepath.Join(dir, "annotations.sqlite"))
			if err != nil {
				t.Fatalf("open legacy database: %v", err)
			}
			if _, err := legacy.Exec(test.schema + legacyRows); err != nil {
				legacy.Close()
				t.Fatalf("create legacy database: %v", err)
			}
			if err := legacy.Close(); err != nil {
				t.Fatalf("close legacy database: %v", err)
			}

			categoryOf := func(store *AnnotationsStore, eventID string) string {
				t.Helper()
				comments, err := store.GetComments(eventID)
				if err != nil || len(comments) != 1 {
					t.Fatalf("GetComments(%s) = %#v, err = %v", eventID, comments, err)
				}
				return comments[0].Category
			}
			store, err := NewAnnotationsStore(dir)
			if err != nil {
				t.Fatalf("upgrade legacy database: %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			if got := categoryOf(store, "agent-event"); got != AnnotationCategoryAgent {
				t.Fatalf("legacy agent comment category after upgrade = %s, want the backfill to recover it", got)
			}
			if got := categoryOf(store, "legacy-event"); got != AnnotationCategoryHuman {
				t.Fatalf("legacy analyst comment category after upgrade = %s", got)
			}

			// Once upgraded, the database is current: the backfill must not run
			// again and relabel analyst annotations.
			if err := store.AddComment("pasted-event", "[AI agent] pasted by an analyst"); err != nil {
				t.Fatalf("AddComment() error = %v", err)
			}
			store = reopenAnnotationsStore(t, store, dir)
			if got := categoryOf(store, "pasted-event"); got != AnnotationCategoryHuman {
				t.Fatalf("analyst comment category after reopen = %s, want human", got)
			}
			if got := categoryOf(store, "agent-event"); got != AnnotationCategoryAgent {
				t.Fatalf("legacy agent comment category after reopen = %s", got)
			}
		})
	}
}

func TestSQLiteDSNKeepsPlainPathsUnlessTheyContainQuestionMark(t *testing.T) {
	const params = "_journal_mode=WAL&_busy_timeout=5000"
	tests := []struct {
		name string
		path string
		want string
	}{
		{"plain path", "/cases/a b/annotations.sqlite", "/cases/a b/annotations.sqlite?" + params},
		{"windows path", `C:\Cases\50%off #1\annotations.sqlite`, `C:\Cases\50%off #1\annotations.sqlite?` + params},
		{"question mark", "/cases/what?/annotations.sqlite", "file:/cases/what%3F/annotations.sqlite?" + params},
		{"question mark and other URI characters", "/cases/q?a=b #1/annotations.sqlite", "file:/cases/q%3Fa=b%20%231/annotations.sqlite?" + params},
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
func TestAnnotationsStoreOpensCaseFolderWithQuestionMark(t *testing.T) {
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
			store, err := NewAnnotationsStore(caseDir)
			if err != nil {
				t.Fatalf("NewAnnotationsStore() error = %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			if err := store.AddComment("event-1", "note"); err != nil {
				t.Fatalf("AddComment() error = %v", err)
			}

			if _, err := os.Stat(filepath.Join(caseDir, "annotations.sqlite")); err != nil {
				t.Fatalf("annotations.sqlite was not created inside the case folder: %v", err)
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

func TestAnnotationsStoresForQuestionMarkCaseFoldersDoNotShareState(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("'?' is not a valid character in Windows file names")
	}
	root := t.TempDir()
	open := func(name string) *AnnotationsStore {
		t.Helper()
		caseDir := filepath.Join(root, name)
		if err := os.MkdirAll(caseDir, 0o755); err != nil {
			t.Fatalf("create case folder: %v", err)
		}
		store, err := NewAnnotationsStore(caseDir)
		if err != nil {
			t.Fatalf("NewAnnotationsStore(%s) error = %v", name, err)
		}
		t.Cleanup(func() { _ = store.Close() })
		return store
	}
	commentsOf := func(store *AnnotationsStore) []string {
		t.Helper()
		comments, err := store.GetComments("event-1")
		if err != nil {
			t.Fatalf("GetComments() error = %v", err)
		}
		texts := make([]string, len(comments))
		for i, comment := range comments {
			texts[i] = comment.Comment
		}
		return texts
	}

	first := open("q?a")
	if err := first.AddComment("event-1", "first case note"); err != nil {
		t.Fatalf("AddComment(first) error = %v", err)
	}
	second := open("q?b")
	if got := commentsOf(second); len(got) != 0 {
		t.Fatalf("second case sees the first case's comments: %q", got)
	}
	if err := second.AddComment("event-1", "second case note"); err != nil {
		t.Fatalf("AddComment(second) error = %v", err)
	}
	if got := commentsOf(first); len(got) != 1 || got[0] != "first case note" {
		t.Fatalf("first case comments = %q, want only its own note", got)
	}
	if got := commentsOf(second); len(got) != 1 || got[0] != "second case note" {
		t.Fatalf("second case comments = %q, want only its own note", got)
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

func TestAgentAnnotationProvenancePersistsAcrossRuns(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	first := AnnotationProvenance{
		RunID:        "run-1",
		ScenarioID:   "score-shadow",
		SeedEventID:  "seed-60",
		Relationship: "same-process-chain",
		Reason:       "Child process of the high-score seed",
		Metadata:     map[string]any{"score": float64(0)},
	}
	second := AnnotationProvenance{
		RunID:        "run-2",
		ScenarioID:   "persistence-sweep",
		SeedEventID:  "seed-81",
		Relationship: "same-path",
		Reason:       "Shares the web-shell directory",
	}

	if err := store.AddTagWithProvenance("event-1", "correlated", first); err != nil {
		t.Fatalf("AddTagWithProvenance(first) error = %v", err)
	}
	if err := store.AddTagWithProvenance("event-1", "correlated", second); err != nil {
		t.Fatalf("AddTagWithProvenance(second) error = %v", err)
	}
	if err := store.AddCommentWithProvenance("event-1", "Correlated evidence", first); err != nil {
		t.Fatalf("AddCommentWithProvenance() error = %v", err)
	}
	if err := store.SetBookmarkWithProvenance("event-1", "Score shadow", first); err != nil {
		t.Fatalf("SetBookmarkWithProvenance() error = %v", err)
	}
	if err := store.AddTag("event-human", "reviewed", AnnotationCategoryHuman); err != nil {
		t.Fatalf("AddTag(human) error = %v", err)
	}

	tags, err := store.GetTags("event-1")
	if err != nil {
		t.Fatalf("GetTags() error = %v", err)
	}
	if len(tags) != 1 || tags[0].Provenance == nil || tags[0].Provenance.RunID != "run-2" {
		t.Fatalf("latest tag provenance = %#v, want run-2", tags)
	}
	humanTags, err := store.GetTags("event-human")
	if err != nil || len(humanTags) != 1 || humanTags[0].Provenance != nil {
		t.Fatalf("human tags = %#v, err = %v", humanTags, err)
	}

	comments, err := store.GetComments("event-1")
	if err != nil {
		t.Fatalf("GetComments() error = %v", err)
	}
	if len(comments) != 1 || comments[0].Provenance == nil || comments[0].Provenance.Reason != first.Reason {
		t.Fatalf("comment provenance = %#v", comments)
	}
	bookmarks, err := store.GetBookmarks("event-1")
	if err != nil {
		t.Fatalf("GetBookmarks() error = %v", err)
	}
	if len(bookmarks) != 1 || bookmarks[0].Provenance == nil || bookmarks[0].Provenance.SeedEventID != "seed-60" {
		t.Fatalf("bookmark provenance = %#v", bookmarks)
	}

	all, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{EventID: "event-1"})
	if err != nil {
		t.Fatalf("GetAnnotationProvenance(event) error = %v", err)
	}
	if len(all) != 4 {
		t.Fatalf("provenance records = %#v, want 4", all)
	}
	runOne, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{RunID: "run-1"})
	if err != nil {
		t.Fatalf("GetAnnotationProvenance(run) error = %v", err)
	}
	if len(runOne) != 3 {
		t.Fatalf("run-1 provenance records = %#v, want 3", runOne)
	}
	if runOne[0].Provenance.Metadata["score"] != float64(0) {
		t.Fatalf("metadata = %#v", runOne[0].Provenance.Metadata)
	}
}

func TestAgentCommentWithProvenanceIsIdempotentPerEventAndRun(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	provenance := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1"}
	if created, err := store.AddCommentWithProvenanceIfMissing("event-1", "first wording", provenance); err != nil || !created {
		t.Fatalf("AddCommentWithProvenanceIfMissing(first) = %v, %v; want true, nil", created, err)
	}
	if created, err := store.AddCommentWithProvenanceIfMissing("event-1", "first wording", provenance); err != nil || created {
		t.Fatalf("AddCommentWithProvenanceIfMissing(identical retry) = %v, %v; want false, nil", created, err)
	}
	if created, err := store.AddCommentWithProvenanceIfMissing("event-1", "retry wording", provenance); !errors.Is(err, ErrAgentAnnotationConflict) || created {
		t.Fatalf("AddCommentWithProvenanceIfMissing(other wording) = %v, %v; want false, ErrAgentAnnotationConflict", created, err)
	}

	comments, err := store.GetComments("event-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 || comments[0].Comment != "first wording" {
		t.Fatalf("comments = %#v, want the first comment only", comments)
	}
	records, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{
		EventID: "event-1", AnnotationType: "comment",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("comment provenance records = %#v, want one", records)
	}
}

func TestRevertAgentAnnotationsPreservesSharedAndHumanAnnotations(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	first := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1"}
	second := AnnotationProvenance{RunID: "run-2", ScenarioID: "scenario-2"}
	if err := store.AddTag("event-1", "correlated", AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}
	if err := store.AddTagWithProvenance("event-1", "correlated", first); err != nil {
		t.Fatal(err)
	}
	if err := store.AddTagWithProvenance("event-1", "correlated", second); err != nil {
		t.Fatal(err)
	}
	if err := store.AddCommentWithProvenance("event-1", "first run comment", first); err != nil {
		t.Fatal(err)
	}
	if err := store.SetBookmark("event-1", "human bookmark"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetBookmarkWithProvenance("event-1", "first run", first); err != nil {
		t.Fatal(err)
	}
	if err := store.SetBookmarkWithProvenance("event-1", "second run", second); err != nil {
		t.Fatal(err)
	}

	secondResult, err := store.RevertAgentAnnotations("run-2")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations(run-2) error = %v", err)
	}
	if secondResult.TagsPreserved != 1 || secondResult.BookmarksRestored != 1 || secondResult.Skipped != 0 {
		t.Fatalf("run-2 result = %#v", secondResult)
	}
	tags, err := store.GetTags("event-1")
	if err != nil || len(tags) != 2 {
		t.Fatalf("tags after run-2 revert = %#v, err=%v", tags, err)
	}
	bookmarks, err := store.GetBookmarks("event-1")
	if err != nil || len(bookmarks) != 2 {
		t.Fatalf("bookmarks after run-2 revert = %#v, err=%v", bookmarks, err)
	}
	for _, bookmark := range bookmarks {
		if bookmark.Category == AnnotationCategoryAgent && bookmark.Label != "first run" {
			t.Fatalf("agent bookmark after run-2 revert = %#v", bookmark)
		}
		if bookmark.Category == AnnotationCategoryHuman && bookmark.Label != "human bookmark" {
			t.Fatalf("human bookmark changed = %#v", bookmark)
		}
	}
	currentSecond, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{
		RunID: "run-2", CurrentOnly: true,
	})
	if err != nil || len(currentSecond) != 0 {
		t.Fatalf("current run-2 provenance = %#v, err=%v", currentSecond, err)
	}

	firstResult, err := store.RevertAgentAnnotations("run-1")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations(run-1) error = %v", err)
	}
	if firstResult.TagsRemoved != 1 || firstResult.CommentsRemoved != 1 || firstResult.BookmarksRemoved != 1 || firstResult.Skipped != 0 {
		t.Fatalf("run-1 result = %#v", firstResult)
	}
	tags, err = store.GetTags("event-1")
	if err != nil || len(tags) != 1 || tags[0].Category != AnnotationCategoryHuman {
		t.Fatalf("tags after run-1 revert = %#v, err=%v", tags, err)
	}
	comments, err := store.GetComments("event-1")
	if err != nil || len(comments) != 0 {
		t.Fatalf("comments after run-1 revert = %#v, err=%v", comments, err)
	}
	bookmarks, err = store.GetBookmarks("event-1")
	if err != nil || len(bookmarks) != 1 || bookmarks[0].Category != AnnotationCategoryHuman {
		t.Fatalf("bookmarks after run-1 revert = %#v, err=%v", bookmarks, err)
	}

	history, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{RunID: "run-1"})
	if err != nil || len(history) != 3 {
		t.Fatalf("run-1 audit history = %#v, err=%v", history, err)
	}
	for _, record := range history {
		if record.RevertedAt == nil {
			t.Fatalf("provenance was not marked reverted: %#v", record)
		}
	}
}

func TestRevertAgentAnnotationsRestoresPreexistingAgentBookmark(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.SetBookmarkWithCategory("event-1", "legacy agent bookmark", AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}
	if err := store.SetBookmarkWithProvenance("event-1", "new run bookmark", AnnotationProvenance{
		RunID: "run-1", ScenarioID: "scenario-1",
	}); err != nil {
		t.Fatal(err)
	}
	result, err := store.RevertAgentAnnotations("run-1")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations() error = %v", err)
	}
	if result.BookmarksRestored != 1 || result.BookmarksRemoved != 0 || result.Skipped != 0 {
		t.Fatalf("result = %#v", result)
	}
	bookmarks, err := store.GetBookmarks("event-1")
	if err != nil || len(bookmarks) != 1 || bookmarks[0].Label != "legacy agent bookmark" {
		t.Fatalf("bookmarks = %#v, err=%v", bookmarks, err)
	}
}

func TestBookmarkProvenanceMatchesCurrentLabelAndCategory(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	provenance := AnnotationProvenance{
		RunID: "run-1", ScenarioID: "score-shadow", SeedEventID: "seed-1",
	}
	if err := store.SetBookmarkWithProvenance("event-1", "old label", provenance); err != nil {
		t.Fatalf("SetBookmarkWithProvenance() error = %v", err)
	}
	if err := store.SetBookmarkWithCategory("event-1", "new label", AnnotationCategoryAgent); err != nil {
		t.Fatalf("SetBookmarkWithCategory() error = %v", err)
	}
	if err := store.SetBookmark("event-1", "old label"); err != nil {
		t.Fatalf("SetBookmark(human) error = %v", err)
	}

	bookmarks, err := store.GetBookmarks("event-1")
	if err != nil {
		t.Fatalf("GetBookmarks() error = %v", err)
	}
	if len(bookmarks) != 2 {
		t.Fatalf("bookmarks = %#v, want human and agent rows", bookmarks)
	}
	for _, bookmark := range bookmarks {
		if bookmark.Provenance != nil {
			t.Fatalf("bookmark %s/%q inherited stale provenance %#v", bookmark.Category, bookmark.Label, bookmark.Provenance)
		}
	}

	second := AnnotationProvenance{
		RunID: "run-2", ScenarioID: "score-shadow", SeedEventID: "seed-2",
	}
	if err := store.SetBookmarkWithProvenance("event-1", "new label", second); err != nil {
		t.Fatalf("SetBookmarkWithProvenance(second) error = %v", err)
	}
	bookmarks, err = store.GetBookmarks("event-1")
	if err != nil {
		t.Fatalf("GetBookmarks(second) error = %v", err)
	}
	for _, bookmark := range bookmarks {
		if bookmark.Category == AnnotationCategoryAgent {
			if bookmark.Provenance == nil || bookmark.Provenance.RunID != "run-2" {
				t.Fatalf("agent bookmark provenance = %#v, want matching run-2 label", bookmark.Provenance)
			}
		} else if bookmark.Provenance != nil {
			t.Fatalf("human bookmark provenance = %#v, want nil", bookmark.Provenance)
		}
	}
}

func TestAgentAnnotationProvenanceRequiresRunAndScenario(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.AddTagWithProvenance("event-1", "invalid", AnnotationProvenance{ScenarioID: "scenario"}); err == nil {
		t.Fatal("AddTagWithProvenance() accepted missing run_id")
	}
	if err := store.AddCommentWithProvenance("event-1", "invalid", AnnotationProvenance{RunID: "run"}); err == nil {
		t.Fatal("AddCommentWithProvenance() accepted missing scenario_id")
	}
	tags, err := store.GetTags("event-1")
	if err != nil || len(tags) != 0 {
		t.Fatalf("invalid annotation wrote data: tags=%#v err=%v", tags, err)
	}
}

func TestApplyAgentAnnotationBundleIsAtomicAndRoundTripsStructuredProvenance(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	provenance := validScoreShadowBundleProvenance("child-event", "seed-event", "seed-event")
	provenance.EvidenceEventIDs = append(provenance.EvidenceEventIDs, "child-event")
	provenance.Metadata = map[string]any{"custom": "preserved"}
	if err := store.ApplyAgentAnnotationBundle(
		"child-event",
		[]string{" correlated ", "needs-review", "correlated"},
		" factual relationship comment ",
		true,
		"Score shadow",
		provenance,
	); err != nil {
		t.Fatalf("ApplyAgentAnnotationBundle() error = %v", err)
	}
	if err := store.ApplyAgentAnnotationBundle(
		"child-event",
		[]string{"correlated", "new-on-retry"},
		"different retry wording",
		true,
		"Changed retry label",
		provenance,
	); !errors.Is(err, ErrAgentAnnotationConflict) {
		t.Fatalf("ApplyAgentAnnotationBundle(retry with other content) error = %v, want ErrAgentAnnotationConflict", err)
	}

	tags, err := store.GetTags("child-event")
	if err != nil || len(tags) != 2 {
		t.Fatalf("tags = %#v, err = %v; want two deduplicated tags", tags, err)
	}
	comments, err := store.GetComments("child-event")
	if err != nil || len(comments) != 1 || comments[0].Comment != "factual relationship comment" {
		t.Fatalf("comments = %#v, err = %v", comments, err)
	}
	bookmarks, err := store.GetBookmarks("child-event")
	if err != nil || len(bookmarks) != 1 || bookmarks[0].Label != "Score shadow" {
		t.Fatalf("bookmarks = %#v, err = %v", bookmarks, err)
	}

	records, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{EventID: "child-event"})
	if err != nil {
		t.Fatalf("GetAnnotationProvenance() error = %v", err)
	}
	if len(records) != 4 {
		t.Fatalf("provenance records = %#v, want two tags, one comment, and one bookmark", records)
	}
	for _, record := range records {
		got := record.Provenance
		if got.ParentEventID != "seed-event" || got.RelationType != "same_source_log" ||
			got.CandidateFamily != "apache-webshell" || got.Severity != "high" ||
			got.Disposition != "suspicious" || got.GateVersion != AnnotationGateScoreShadowV1 {
			t.Fatalf("structured provenance did not round trip: %#v", got)
		}
		if len(got.EvidenceEventIDs) != 2 || got.EvidenceEventIDs[0] != "child-event" || got.EvidenceEventIDs[1] != "seed-event" {
			t.Fatalf("evidence IDs = %#v, want deduplicated child and seed/parent", got.EvidenceEventIDs)
		}
		if got.Metadata["custom"] != "preserved" || got.Metadata[provenanceMetadataGateVersion] != AnnotationGateScoreShadowV1 {
			t.Fatalf("metadata_json = %#v, want custom and structured fields", got.Metadata)
		}
	}
}

func TestApplyAgentAnnotationBundleRollsBackEveryWrite(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if _, err := store.db.Exec(`
		CREATE TRIGGER fail_bundle_comment
		BEFORE INSERT ON comments
		BEGIN
			SELECT RAISE(ABORT, 'synthetic comment failure');
		END`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	err = store.ApplyAgentAnnotationBundle(
		"child-event",
		[]string{"correlated"},
		"factual relationship comment",
		true,
		"Score shadow",
		validScoreShadowBundleProvenance("child-event", "seed-event", "seed-event"),
	)
	if err == nil {
		t.Fatal("ApplyAgentAnnotationBundle() succeeded despite synthetic comment failure")
	}

	tags, tagErr := store.GetTags("child-event")
	comments, commentErr := store.GetComments("child-event")
	bookmarks, bookmarkErr := store.GetBookmarks("child-event")
	records, provenanceErr := store.GetAnnotationProvenance(AnnotationProvenanceFilter{EventID: "child-event"})
	if tagErr != nil || commentErr != nil || bookmarkErr != nil || provenanceErr != nil {
		t.Fatalf("read after rollback: tag=%v comment=%v bookmark=%v provenance=%v", tagErr, commentErr, bookmarkErr, provenanceErr)
	}
	if len(tags) != 0 || len(comments) != 0 || len(bookmarks) != 0 || len(records) != 0 {
		t.Fatalf("partial bundle survived rollback: tags=%#v comments=%#v bookmarks=%#v provenance=%#v", tags, comments, bookmarks, records)
	}
}

func TestApplyAgentAnnotationBundleRejectsIncompleteOrUnsafeInput(t *testing.T) {
	tests := []struct {
		name       string
		tags       []string
		comment    string
		provenance func() AnnotationProvenance
	}{
		{name: "missing tag", comment: "comment", provenance: func() AnnotationProvenance {
			return validScoreShadowBundleProvenance("child", "seed", "seed")
		}},
		{name: "missing comment", tags: []string{"correlated"}, provenance: func() AnnotationProvenance {
			return validScoreShadowBundleProvenance("child", "seed", "seed")
		}},
		{name: "missing gate version", tags: []string{"correlated"}, comment: "comment", provenance: func() AnnotationProvenance {
			value := validScoreShadowBundleProvenance("child", "seed", "seed")
			value.GateVersion = ""
			return value
		}},
		{name: "missing parent", tags: []string{"correlated"}, comment: "comment", provenance: func() AnnotationProvenance {
			value := validScoreShadowBundleProvenance("child", "seed", "seed")
			value.ParentEventID = ""
			return value
		}},
		{name: "evidence omits child", tags: []string{"correlated"}, comment: "comment", provenance: func() AnnotationProvenance {
			value := validScoreShadowBundleProvenance("child", "seed", "seed")
			value.EvidenceEventIDs = []string{"seed"}
			return value
		}},
		{name: "low severity", tags: []string{"correlated"}, comment: "comment", provenance: func() AnnotationProvenance {
			value := validScoreShadowBundleProvenance("child", "seed", "seed")
			value.Severity = "low"
			return value
		}},
		{name: "routine disposition", tags: []string{"correlated"}, comment: "comment", provenance: func() AnnotationProvenance {
			value := validScoreShadowBundleProvenance("child", "seed", "seed")
			value.Disposition = "routine"
			return value
		}},
		{name: "temporal-only relation", tags: []string{"correlated"}, comment: "comment", provenance: func() AnnotationProvenance {
			value := validScoreShadowBundleProvenance("child", "seed", "seed")
			value.RelationType = "temporal_only"
			return value
		}},
		{name: "family match is not proof", tags: []string{"correlated"}, comment: "comment", provenance: func() AnnotationProvenance {
			value := validScoreShadowBundleProvenance("child", "seed", "seed")
			value.RelationType = "family_match"
			return value
		}},
		{name: "unknown relation is not proof", tags: []string{"correlated"}, comment: "comment", provenance: func() AnnotationProvenance {
			value := validScoreShadowBundleProvenance("child", "seed", "seed")
			value.RelationType = "same_campaign_probably"
			return value
		}},
		{name: "unknown disposition", tags: []string{"correlated"}, comment: "comment", provenance: func() AnnotationProvenance {
			value := validScoreShadowBundleProvenance("child", "seed", "seed")
			value.Disposition = "unknown"
			return value
		}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store, err := NewAnnotationsStore(t.TempDir())
			if err != nil {
				t.Fatalf("NewAnnotationsStore() error = %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			err = store.ApplyAgentAnnotationBundle("child", test.tags, test.comment, false, "", test.provenance())
			if err == nil {
				t.Fatal("ApplyAgentAnnotationBundle() accepted invalid input")
			}
			records, readErr := store.GetAnnotationProvenance(AnnotationProvenanceFilter{EventID: "child"})
			if readErr != nil || len(records) != 0 {
				t.Fatalf("invalid bundle wrote provenance: records=%#v err=%v", records, readErr)
			}
		})
	}
}

func TestScoreShadowGateRejectsIndividualAnnotationMutations(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	provenance := validScoreShadowBundleProvenance("child", "seed", "seed")
	mutations := []struct {
		name string
		run  func() error
	}{
		{name: "tag", run: func() error {
			return store.AddTagWithProvenance("child", "correlated", provenance)
		}},
		{name: "comment", run: func() error {
			return store.AddCommentWithProvenance("child", "relationship", provenance)
		}},
		{name: "bookmark", run: func() error {
			return store.SetBookmarkWithProvenance("child", "Score shadow", provenance)
		}},
	}
	for _, mutation := range mutations {
		t.Run(mutation.name, func(t *testing.T) {
			if err := mutation.run(); err == nil || !strings.Contains(err.Error(), "atomic") {
				t.Fatalf("individual %s mutation error = %v, want atomic-bundle rejection", mutation.name, err)
			}
		})
	}

	tags, tagErr := store.GetTags("child")
	comments, commentErr := store.GetComments("child")
	bookmarks, bookmarkErr := store.GetBookmarks("child")
	records, provenanceErr := store.GetAnnotationProvenance(AnnotationProvenanceFilter{EventID: "child"})
	if tagErr != nil || commentErr != nil || bookmarkErr != nil || provenanceErr != nil {
		t.Fatalf("read after rejection: tag=%v comment=%v bookmark=%v provenance=%v", tagErr, commentErr, bookmarkErr, provenanceErr)
	}
	if len(tags) != 0 || len(comments) != 0 || len(bookmarks) != 0 || len(records) != 0 {
		t.Fatalf("individual mutations wrote data: tags=%#v comments=%#v bookmarks=%#v provenance=%#v", tags, comments, bookmarks, records)
	}
}

func TestStructuredProvenanceHydratesFromLegacyMetadataJSON(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	legacy := AnnotationProvenance{
		RunID: "run-legacy", ScenarioID: "score-shadow", SeedEventID: "seed",
		Relationship: "same source log", Reason: "legacy metadata producer",
		Metadata: map[string]any{
			provenanceMetadataParentEventID:    "parent",
			provenanceMetadataRelationType:     "same_source_log",
			provenanceMetadataEvidenceEventIDs: []any{"child", "seed", "parent"},
			provenanceMetadataCandidateFamily:  "apache-webshell",
			provenanceMetadataSeverity:         "medium",
			provenanceMetadataDisposition:      "suspicious",
			provenanceMetadataGateVersion:      AnnotationGateScoreShadowV1,
		},
	}
	if err := store.AddCommentWithProvenance("child", "legacy structured metadata", legacy); err != nil {
		t.Fatalf("AddCommentWithProvenance() error = %v", err)
	}
	comments, err := store.GetComments("child")
	if err != nil || len(comments) != 1 || comments[0].Provenance == nil {
		t.Fatalf("comments = %#v, err = %v", comments, err)
	}
	got := comments[0].Provenance
	if got.ParentEventID != "parent" || got.RelationType != "same_source_log" ||
		len(got.EvidenceEventIDs) != 3 || got.CandidateFamily != "apache-webshell" ||
		got.Severity != "medium" || got.Disposition != "suspicious" || got.GateVersion != AnnotationGateScoreShadowV1 {
		t.Fatalf("legacy metadata did not hydrate structured provenance: %#v", got)
	}
}

func validScoreShadowBundleProvenance(childEventID, seedEventID, parentEventID string) AnnotationProvenance {
	return AnnotationProvenance{
		RunID:            "run-score-shadow",
		ScenarioID:       "score-shadow-correlation",
		SeedEventID:      seedEventID,
		ParentEventID:    parentEventID,
		Relationship:     "same Apache source log and web-shell endpoint",
		RelationType:     "same_source_log",
		EvidenceEventIDs: []string{childEventID, seedEventID, parentEventID},
		CandidateFamily:  "apache-webshell",
		Severity:         "high",
		Disposition:      "suspicious",
		GateVersion:      AnnotationGateScoreShadowV1,
		Reason:           "Verified correlated activity",
	}
}
