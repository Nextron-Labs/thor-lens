package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"

	sqlite3 "github.com/mattn/go-sqlite3"
)

// annotationReaderEventIDs are the events seedAnnotationReaderEvents writes,
// followed by one without annotations.
var annotationReaderEventIDs = []string{"event-mixed", "event-bundle", "event-reverted", "event-human", "event-empty"}

// seedAnnotationReaderEvents writes human and agent annotations of every kind:
// a tag text that is both a human and an agent tag, agent tags, bookmarks and
// comments with provenance, a score-shadow bundle, an agent tag whose run was
// reverted, and an event with human annotations only.
func seedAnnotationReaderEvents(t *testing.T, store *AnnotationsStore) {
	t.Helper()
	runA := AnnotationProvenance{
		RunID: "run-a", ScenarioID: "scenario-a", SeedEventID: "event-seed",
		Relationship: "same host", Reason: "beacon to a known C2 address",
	}
	runB := AnnotationProvenance{RunID: "run-b", ScenarioID: "scenario-b"}
	runC := AnnotationProvenance{RunID: "run-c", ScenarioID: "scenario-c"}
	for _, write := range []struct {
		name string
		run  func() error
	}{
		{"human tag", func() error { return store.AddTag("event-mixed", "suspicious", AnnotationCategoryHuman) }},
		{"agent tag with the same text", func() error { return store.AddTagWithProvenance("event-mixed", "suspicious", runA) }},
		{"agent tag", func() error { return store.AddTagWithProvenance("event-mixed", "beacon", runA) }},
		{"second human tag", func() error { return store.AddTag("event-mixed", "reviewed", AnnotationCategoryHuman) }},
		{"human bookmark", func() error { return store.SetBookmark("event-mixed", "analyst pick") }},
		{"agent bookmark", func() error { return store.SetBookmarkWithProvenance("event-mixed", "agent pick", runB) }},
		{"human comment", func() error { return store.AddComment("event-mixed", "analyst note") }},
		{"agent comment", func() error { return store.AddCommentWithProvenance("event-mixed", "[AI agent] beacon", runA) }},
		{"score-shadow bundle", func() error {
			return store.ApplyAgentAnnotationBundle(
				"event-bundle", []string{"webshell", "anydesk"},
				"[AI agent] A webshell silently installed AnyDesk.", true, "AI bookmark",
				validScoreShadowBundleProvenance("event-bundle", "event-seed", "event-parent"),
			)
		}},
		{"agent tag without provenance", func() error { return store.AddTag("event-reverted", "kept", AnnotationCategoryAgent) }},
		{"run claims the existing agent tag", func() error { return store.AddTagWithProvenance("event-reverted", "kept", runC) }},
		{"revert the run", func() error { _, err := store.RevertAgentAnnotations("run-c"); return err }},
		{"human tag z", func() error { return store.AddTag("event-human", "zeta", AnnotationCategoryHuman) }},
		{"human tag a", func() error { return store.AddTag("event-human", "alpha", AnnotationCategoryHuman) }},
		{"human bookmark only", func() error { return store.SetBookmark("event-human", "") }},
		{"first human comment", func() error { return store.AddComment("event-human", "first") }},
		{"second human comment", func() error { return store.AddComment("event-human", "second") }},
	} {
		if err := write.run(); err != nil {
			t.Fatalf("seed %s: %v", write.name, err)
		}
	}
	// The analyst bookmarked event-mixed a day before the agent did.
	for category, createdAt := range map[string]string{
		AnnotationCategoryHuman: "2026-01-01 08:00:00",
		AnnotationCategoryAgent: "2026-01-02 08:00:00",
	} {
		if _, err := store.db.Exec(
			"UPDATE bookmarks SET created_at = ? WHERE event_id = 'event-mixed' AND category = ?",
			createdAt, category,
		); err != nil {
			t.Fatalf("date the %s bookmark: %v", category, err)
		}
	}
}

// annotationsJSON encodes annotations for comparison, treating an empty list
// like a missing one as the API encoding does.
func annotationsJSON(t *testing.T, annotations *EventAnnotations) string {
	t.Helper()
	if annotations == nil {
		return "null"
	}
	normalized := *annotations
	if len(normalized.Tags) == 0 {
		normalized.Tags = nil
	}
	if len(normalized.BookmarkCategories) == 0 {
		normalized.BookmarkCategories = nil
	}
	if len(normalized.Bookmarks) == 0 {
		normalized.Bookmarks = nil
	}
	if len(normalized.Comments) == 0 {
		normalized.Comments = nil
	}
	encoded, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		t.Fatalf("encode annotations: %v", err)
	}
	return string(encoded)
}

// annotationSummary is what GetEventAnnotationsBatch returns for the event
// list: the tags without provenance, the bookmark categories and the comment
// count.
func annotationSummary(annotations *EventAnnotations) *EventAnnotations {
	summary := &EventAnnotations{
		Bookmarked:         annotations.Bookmarked,
		BookmarkCategories: annotations.BookmarkCategories,
		CommentCount:       annotations.CommentCount,
	}
	for _, tag := range annotations.Tags {
		summary.Tags = append(summary.Tags, Tag{Name: tag.Name, Category: tag.Category})
	}
	return summary
}

// The event detail (GetEventAnnotations and GetComments), the Case View and its
// exports (GetEventAnnotationsFullBatch), the event list
// (GetEventAnnotationsBatch) and the MCP tools (GetTags, GetBookmarks,
// GetComments) must report the same annotations of an event: the same
// provenance and the same order.
func TestAnnotationReadersAgree(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	seedAnnotationReaderEvents(t, store)

	full, err := store.GetEventAnnotationsFullBatch(annotationReaderEventIDs)
	if err != nil {
		t.Fatalf("GetEventAnnotationsFullBatch() error = %v", err)
	}
	summaries, err := store.GetEventAnnotationsBatch(annotationReaderEventIDs)
	if err != nil {
		t.Fatalf("GetEventAnnotationsBatch() error = %v", err)
	}
	for _, eventID := range annotationReaderEventIDs {
		t.Run(eventID, func(t *testing.T) {
			single, err := store.GetEventAnnotations(eventID)
			if err != nil {
				t.Fatalf("GetEventAnnotations() error = %v", err)
			}
			tags, err := store.GetTags(eventID)
			if err != nil {
				t.Fatalf("GetTags() error = %v", err)
			}
			bookmarks, err := store.GetBookmarks(eventID)
			if err != nil {
				t.Fatalf("GetBookmarks() error = %v", err)
			}
			comments, err := store.GetComments(eventID)
			if err != nil {
				t.Fatalf("GetComments() error = %v", err)
			}
			if got, want := annotationsJSON(t, &EventAnnotations{Tags: tags}), annotationsJSON(t, &EventAnnotations{Tags: single.Tags}); got != want {
				t.Errorf("GetTags() = %s\nGetEventAnnotations().Tags = %s", got, want)
			}
			if got, want := annotationsJSON(t, &EventAnnotations{Bookmarks: bookmarks}), annotationsJSON(t, &EventAnnotations{Bookmarks: single.Bookmarks}); got != want {
				t.Errorf("GetBookmarks() = %s\nGetEventAnnotations().Bookmarks = %s", got, want)
			}

			detail := *single
			detail.Comments = comments
			want := annotationsJSON(t, &detail)
			if got := annotationsJSON(t, full[eventID]); got != want {
				t.Errorf("GetEventAnnotationsFullBatch() = %s\nevent detail (GetEventAnnotations and GetComments) = %s", got, want)
			}
			if got, want := annotationsJSON(t, summaries[eventID]), annotationsJSON(t, annotationSummary(&detail)); got != want {
				t.Errorf("GetEventAnnotationsBatch() = %s\nsummary of the event detail = %s", got, want)
			}
		})
	}

	// The seed must exercise what the readers used to disagree on.
	mixed := full["event-mixed"]
	if mixed == nil || len(mixed.Tags) != 4 || len(mixed.Bookmarks) != 2 || len(mixed.Comments) != 2 {
		t.Fatalf("event-mixed full batch = %s, want 4 tags, 2 bookmarks and 2 comments", annotationsJSON(t, mixed))
	}
	for _, tag := range mixed.Tags {
		if (tag.Category == AnnotationCategoryAgent) != (tag.Provenance != nil) {
			t.Errorf("event-mixed tag %q (%s) provenance = %#v, want provenance exactly on agent tags", tag.Name, tag.Category, tag.Provenance)
		}
	}
	for _, bookmark := range mixed.Bookmarks {
		if (bookmark.Category == AnnotationCategoryAgent) != (bookmark.Provenance != nil) {
			t.Errorf("event-mixed %s bookmark provenance = %#v, want provenance exactly on the agent bookmark", bookmark.Category, bookmark.Provenance)
		}
	}
	if reverted := full["event-reverted"]; reverted == nil || len(reverted.Tags) != 1 || reverted.Tags[0].Provenance != nil {
		t.Errorf("event-reverted full batch = %s, want the kept tag without the reverted run's provenance", annotationsJSON(t, reverted))
	}
}

// queryHook calls a write once, just before a chosen result set opens. The
// result sets of all connections of a queryHookConnector count together.
type queryHook struct {
	fireAt atomic.Int64 // 1-based result set before which write runs; 0 disables it
	opened atomic.Int64 // result sets opened since the hook was armed
	fired  atomic.Bool
	write  atomic.Pointer[func()]
}

// arm makes the hook run write before the n-th result set opened from now on.
func (h *queryHook) arm(n int64, write func()) {
	h.write.Store(&write)
	h.fired.Store(false)
	h.opened.Store(0)
	h.fireAt.Store(n)
}

type queryHookConnector struct {
	dsn  string
	hook *queryHook
}

func (c *queryHookConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := (&sqlite3.SQLiteDriver{}).Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &queryHookConn{SQLiteConn: conn.(*sqlite3.SQLiteConn), hook: c.hook}, nil
}

func (c *queryHookConnector) Driver() driver.Driver { return &sqlite3.SQLiteDriver{} }

type queryHookConn struct {
	*sqlite3.SQLiteConn
	hook *queryHook
}

func (c *queryHookConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if c.hook.opened.Add(1) == c.hook.fireAt.Load() {
		c.hook.fireAt.Store(0)
		(*c.hook.write.Load())()
		c.hook.fired.Store(true)
	}
	return c.SQLiteConn.QueryContext(ctx, query, args)
}

// newQueryHookStore returns a store on a fresh case database whose connections
// run the returned hook, and the case directory.
func newQueryHookStore(t *testing.T) (*AnnotationsStore, *queryHook, string) {
	t.Helper()
	dir := t.TempDir()
	schema, err := NewAnnotationsStore(dir) // creates and migrates annotations.sqlite
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	if err := schema.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	hook := &queryHook{}
	db := sql.OpenDB(&queryHookConnector{
		dsn:  sqliteDSN(filepath.Join(dir, "annotations.sqlite"), "_journal_mode=WAL&_foreign_keys=on&_busy_timeout=5000&_txlock=immediate"),
		hook: hook,
	})
	t.Cleanup(func() { _ = db.Close() })
	return &AnnotationsStore{db: db}, hook, dir
}

// An annotation reader reports the annotations of one moment. Another process
// (an agent run, a second browser tab) that changes the event between two of
// the reader's statements must not leave it reporting bookmark categories
// without their bookmark or a comment count that differs from the comments.
// The write runs before each result set in turn; every read must equal the
// state before the write or the state after it.
func TestAnnotationReadersReadOneSnapshot(t *testing.T) {
	const eventID = "event-mixed"
	readers := []struct {
		name string
		read func(store *AnnotationsStore) (*EventAnnotations, error)
	}{
		{"GetEventAnnotationsBatch", func(store *AnnotationsStore) (*EventAnnotations, error) {
			annotations, err := store.GetEventAnnotationsBatch([]string{eventID})
			return annotations[eventID], err
		}},
		{"GetEventAnnotationsFullBatch", func(store *AnnotationsStore) (*EventAnnotations, error) {
			annotations, err := store.GetEventAnnotationsFullBatch([]string{eventID})
			return annotations[eventID], err
		}},
		{"GetEventAnnotations", func(store *AnnotationsStore) (*EventAnnotations, error) {
			return store.GetEventAnnotations(eventID)
		}},
	}
	for _, reader := range readers {
		t.Run(reader.name, func(t *testing.T) {
			prepare := func(t *testing.T) (*AnnotationsStore, *queryHook, string) {
				t.Helper()
				store, hook, dir := newQueryHookStore(t)
				seedAnnotationReaderEvents(t, store)
				return store, hook, dir
			}
			read := func(t *testing.T, store *AnnotationsStore) string {
				t.Helper()
				annotations, err := reader.read(store)
				if err != nil {
					t.Fatalf("%s() error = %v", reader.name, err)
				}
				return annotationsJSON(t, annotations)
			}

			store, hook, _ := prepare(t)
			hook.arm(0, func() {})
			read(t, store)
			resultSets := hook.opened.Load()
			if resultSets == 0 {
				t.Fatal("the reader opened no result sets")
			}

			for fireAt := int64(1); fireAt <= resultSets; fireAt++ {
				t.Run(fmt.Sprintf("write before result set %d of %d", fireAt, resultSets), func(t *testing.T) {
					store, hook, dir := prepare(t)
					before := read(t, store)
					writer, err := NewAnnotationsStore(dir)
					if err != nil {
						t.Fatalf("open a second store: %v", err)
					}
					t.Cleanup(func() { _ = writer.Close() })
					hook.arm(fireAt, func() {
						for _, write := range []func() error{
							func() error { return writer.DeleteBookmarkWithCategory(eventID, AnnotationCategoryAgent) },
							func() error { return writer.AddTag(eventID, "late", AnnotationCategoryHuman) },
							func() error { return writer.AddComment(eventID, "late note") },
						} {
							if err := write(); err != nil {
								t.Errorf("concurrent write: %v", err)
							}
						}
					})
					got := read(t, store)
					if !hook.fired.Load() {
						t.Fatal("the concurrent write never ran")
					}
					after := read(t, store)
					if before == after {
						t.Fatal("the concurrent write changed nothing")
					}
					if got != before && got != after {
						t.Fatalf("%s() = %s\nwant the state before the write = %s\nor the state after it = %s", reader.name, got, before, after)
					}
				})
			}
		})
	}
}

// The readers take no write lock: a writer that holds its transaction open
// neither blocks them (they would fail with "database is locked" after the
// busy timeout) nor shows them its uncommitted rows.
func TestAnnotationReadersDoNotWaitForWriters(t *testing.T) {
	dir := t.TempDir()
	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	seedAnnotationReaderEvents(t, store)
	want, err := store.GetEventAnnotationsFullBatch(annotationReaderEventIDs)
	if err != nil {
		t.Fatalf("GetEventAnnotationsFullBatch() error = %v", err)
	}

	writer, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("open a second store: %v", err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	tx, err := writer.db.Begin() // BEGIN IMMEDIATE: holds the write lock
	if err != nil {
		t.Fatalf("begin the writer's transaction: %v", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO tags (event_id, tag, category) VALUES ('event-mixed', 'uncommitted', 'human')"); err != nil {
		t.Fatalf("write inside the open transaction: %v", err)
	}

	got, err := store.GetEventAnnotationsFullBatch(annotationReaderEventIDs)
	if err != nil {
		t.Fatalf("GetEventAnnotationsFullBatch() while a writer holds its transaction: %v", err)
	}
	for _, eventID := range annotationReaderEventIDs {
		if got, want := annotationsJSON(t, got[eventID]), annotationsJSON(t, want[eventID]); got != want {
			t.Errorf("%s while a writer holds its transaction = %s\nwant the committed state = %s", eventID, got, want)
		}
	}
	if _, err := store.GetEventAnnotationsBatch(annotationReaderEventIDs); err != nil {
		t.Fatalf("GetEventAnnotationsBatch() while a writer holds its transaction: %v", err)
	}
	if _, err := store.GetEventAnnotations("event-mixed"); err != nil {
		t.Fatalf("GetEventAnnotations() while a writer holds its transaction: %v", err)
	}
}

// BenchmarkEventAnnotationsBatch times the batch readers on a case with 5,000
// annotated events, each with a human and an agent tag, a human and an agent
// comment, and one or two bookmarks, all agent annotations with provenance:
//
//	go test -run '^$' -bench BenchmarkEventAnnotationsBatch ./internal/storage/
//
// The pages match the API: up to 2,000 events in the event list
// (GetEventAnnotationsBatch), 200 in a Case View page and the whole case in an
// export (GetEventAnnotationsFullBatch).
func BenchmarkEventAnnotationsBatch(b *testing.B) {
	const events = 5000
	store, err := NewAnnotationsStore(b.TempDir())
	if err != nil {
		b.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	b.Cleanup(func() { _ = store.Close() })
	eventIDs := seedAnnotationBenchmarkEvents(b, store, events)

	for _, bench := range []struct {
		name   string
		events int
		read   func([]string) (map[string]*EventAnnotations, error)
	}{
		{"batch/events=2000", 2000, store.GetEventAnnotationsBatch},
		{"full_batch/events=200", 200, store.GetEventAnnotationsFullBatch},
		{fmt.Sprintf("full_batch/events=%d", events), events, store.GetEventAnnotationsFullBatch},
	} {
		b.Run(bench.name, func(b *testing.B) {
			page := eventIDs[:bench.events]
			for i := 0; i < b.N; i++ {
				annotations, err := bench.read(page)
				if err != nil || len(annotations) != len(page) {
					b.Fatalf("read %d events = %d results, %v", len(page), len(annotations), err)
				}
			}
		})
	}
}

// seedAnnotationBenchmarkEvents writes the benchmark annotations in one
// transaction, row for row as the store's writers record them, and returns the
// event IDs.
func seedAnnotationBenchmarkEvents(b *testing.B, store *AnnotationsStore, events int) []string {
	b.Helper()
	tx, err := store.db.Begin()
	if err != nil {
		b.Fatalf("begin seed: %v", err)
	}
	defer tx.Rollback()
	provenance := func(annotationType string, rowID *int64, eventID, value string) {
		if _, err := tx.Exec(`
			INSERT INTO annotation_provenance (
				annotation_type, annotation_row_id, event_id, value, category,
				run_id, scenario_id, seed_event_id, relationship, reason, metadata_json,
				mutation_recorded, mutation_created
			) VALUES (?, ?, ?, ?, 'agent', 'run-1', 'scenario-1', 'event-000000', 'same host', 'benchmark', '{"severity":"high"}', 1, 1)`,
			annotationType, rowID, eventID, value,
		); err != nil {
			b.Fatalf("seed provenance: %v", err)
		}
	}
	eventIDs := make([]string, events)
	for i := range eventIDs {
		eventID := fmt.Sprintf("event-%06d", i)
		eventIDs[i] = eventID
		for _, statement := range []string{
			"INSERT INTO tags (event_id, tag, category) VALUES (?, 'reviewed', 'human')",
			"INSERT INTO tags (event_id, tag, category) VALUES (?, 'suspicious', 'agent')",
			"INSERT INTO bookmarks (event_id, label, category) VALUES (?, 'agent pick', 'agent')",
			"INSERT INTO comments (event_id, comment, category) VALUES (?, 'analyst note', 'human')",
		} {
			if _, err := tx.Exec(statement, eventID); err != nil {
				b.Fatalf("seed annotations: %v", err)
			}
		}
		provenance("tag", nil, eventID, "suspicious")
		provenance("bookmark", nil, eventID, "agent pick")
		if i%2 == 0 {
			if _, err := tx.Exec("INSERT INTO bookmarks (event_id, label, category) VALUES (?, 'analyst pick', 'human')", eventID); err != nil {
				b.Fatalf("seed bookmark: %v", err)
			}
		}
		result, err := tx.Exec("INSERT INTO comments (event_id, comment, category) VALUES (?, '[AI agent] note', 'agent')", eventID)
		if err != nil {
			b.Fatalf("seed comment: %v", err)
		}
		commentID, err := result.LastInsertId()
		if err != nil {
			b.Fatalf("seed comment id: %v", err)
		}
		provenance("comment", &commentID, eventID, "[AI agent] note")
	}
	if err := tx.Commit(); err != nil {
		b.Fatalf("commit seed: %v", err)
	}
	return eventIDs
}
