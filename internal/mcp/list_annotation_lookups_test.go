package mcp

import (
	"database/sql"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mattn/go-sqlite3"
)

// countSQLiteStatements counts the statements that SQLite prepares on every
// connection opened after the call, such as those of an annotations store the
// test opens next. go-sqlite3 prepares each query anew and SQLite asks the
// authorizer about each statement as it prepares it: once with SQLITE_SELECT
// for a query (and for each sub-select in it) and once with
// SQLITE_TRANSACTION for BEGIN or ROLLBACK. The
// hook is removed when the test ends; tests of this package do not run in
// parallel.
func countSQLiteStatements(t *testing.T) *atomic.Int64 {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	driver, ok := db.Driver().(*sqlite3.SQLiteDriver)
	_ = db.Close()
	if !ok {
		t.Fatalf("the sqlite3 driver is %T", db.Driver())
	}
	var statements atomic.Int64
	driver.ConnectHook = func(conn *sqlite3.SQLiteConn) error {
		conn.RegisterAuthorizer(func(action int, _, _, _ string) int {
			if action == sqlite3.SQLITE_SELECT || action == sqlite3.SQLITE_TRANSACTION {
				statements.Add(1)
			}
			return sqlite3.SQLITE_OK
		})
		return nil
	}
	t.Cleanup(func() { driver.ConnectHook = nil })
	return &statements
}

// A list tool reads the annotations and case dispositions of a page together:
// a page of 500 events costs the same few statements as a page of one. It
// used to read them event by event, 4,001 statements for a page of 500.
func TestSearchEventsReadsAnnotationsOncePerPage(t *testing.T) {
	statements := countSQLiteStatements(t)
	handler := newContractHandlerFromContent(t, strings.Join(largeRowAuditTrailLines(MaxLimit, 8), "\n")+"\n", "")
	fixture, err := handler.query.GetEvents(storage.EventsFilter{Limit: MaxLimit})
	if err != nil || len(fixture.Events) != MaxLimit {
		t.Fatalf("fixture events: %d, %v", len(fixture.Events), err)
	}
	ids := make([]string, 5)
	for i := range ids {
		ids[i] = fixture.Events[i].EventID
	}
	if err := handler.annotations.AddTag(ids[0], "first", storage.AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.AddCommentWithCategory(ids[1], "second", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.SetBookmark(ids[2], "third"); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.annotations.DismissCaseEvent(ids[3], "duplicate", ""); err != nil {
		t.Fatal(err)
	}

	search := func(limit int) (int64, []EventResponse) {
		t.Helper()
		before := statements.Load()
		result := dispatchTool(t, handler, "search_events", map[string]any{"limit": limit})
		if result.IsError || result.RPCError != "" {
			t.Fatalf("search_events limit %d failed: %.300q", limit, result.Text)
		}
		var page struct {
			Events []EventResponse `json:"events"`
		}
		if err := json.Unmarshal([]byte(result.Text), &page); err != nil {
			t.Fatalf("decode %.300q: %v", result.Text, err)
		}
		if len(page.Events) != limit {
			t.Fatalf("search_events limit %d returned %d events", limit, len(page.Events))
		}
		return statements.Load() - before, page.Events
	}

	single, _ := search(1)
	if single == 0 {
		t.Fatal("search_events ran no SQLite statement: the counter does not see the annotations store")
	}
	many, events := search(MaxLimit)
	t.Logf("search_events: %d SQLite statements for a page of 1 event, %d for a page of %d", single, many, MaxLimit)
	if many != single {
		t.Errorf("search_events ran %d SQLite statements for a page of %d events and %d for one: it reads annotations event by event",
			many, MaxLimit, single)
	}

	byID := make(map[string]EventResponse, len(events))
	for _, event := range events {
		byID[event.EventID] = event
	}
	if tags := byID[ids[0]].Tags; len(tags) != 1 || tags[0].Name != "first" || tags[0].Category != storage.AnnotationCategoryHuman {
		t.Errorf("tags of the tagged event = %#v, want the human tag first", tags)
	}
	if count := byID[ids[1]].CommentCount; count != 1 {
		t.Errorf("comment count of the commented event = %d, want 1", count)
	}
	if event := byID[ids[2]]; !event.Bookmarked || len(event.BookmarkCategories) != 1 {
		t.Errorf("bookmark of the bookmarked event = %t %v, want one bookmark", event.Bookmarked, event.BookmarkCategories)
	}
	if disposition := byID[ids[3]].CaseDisposition; disposition == nil || disposition.Status != storage.CaseDispositionDismissed {
		t.Errorf("case disposition of the dismissed event = %#v, want dismissed", disposition)
	}
	if event := byID[ids[4]]; len(event.Tags) != 0 || event.CommentCount != 0 || event.Bookmarked || event.CaseDisposition != nil {
		t.Errorf("an event without annotations has %#v", event)
	}
}
