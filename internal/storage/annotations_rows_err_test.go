package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"

	sqlite3 "github.com/mattn/go-sqlite3"
)

var errInjectedRowsFailure = errors.New("injected result set failure")

// rowsFailureInjector makes one chosen result set fail when it is first read.
// go-sqlite3 reports a failed sqlite3_step (a full disk while spilling a temp
// B-tree, an I/O error) only by Rows.Next returning false with the cause in
// Rows.Err; Rows.Close() then returns nil. A scan loop that checks only Close()
// therefore keeps whatever it read before the failure as if it were complete.
type rowsFailureInjector struct {
	failAt atomic.Int64 // 1-based result set that fails; 0 disables injection
	opened atomic.Int64 // result sets opened so far
	fired  atomic.Bool  // the injected failure was returned to a reader
}

// rowsFailureConnector opens real SQLite connections whose result sets can fail
// as described on rowsFailureInjector. Statements, schema, and data stay real.
type rowsFailureConnector struct {
	dsn      string
	injector *rowsFailureInjector
}

func (c *rowsFailureConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := (&sqlite3.SQLiteDriver{}).Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &rowsFailureConn{SQLiteConn: conn.(*sqlite3.SQLiteConn), injector: c.injector}, nil
}

func (c *rowsFailureConnector) Driver() driver.Driver { return &sqlite3.SQLiteDriver{} }

type rowsFailureConn struct {
	*sqlite3.SQLiteConn
	injector *rowsFailureInjector
}

func (c *rowsFailureConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := c.SQLiteConn.QueryContext(ctx, query, args)
	if err != nil || c.injector.opened.Add(1) != c.injector.failAt.Load() {
		return rows, err
	}
	return &failingRows{Rows: rows, injector: c.injector}, nil
}

// failingRows fails on the first read. database/sql reports a failed step the
// same way whether it happens on the first row or a later one: Next returns
// false and Err returns the cause.
type failingRows struct {
	driver.Rows
	injector *rowsFailureInjector
}

func (r *failingRows) Next([]driver.Value) error {
	r.injector.fired.Store(true)
	return errInjectedRowsFailure
}

// newRowsFailureStore returns a store on a fresh case database whose
// connections are wrapped by a rowsFailureConnector.
func newRowsFailureStore(t *testing.T) (*AnnotationsStore, *rowsFailureInjector) {
	t.Helper()
	dir := t.TempDir()
	schema, err := NewAnnotationsStore(dir) // creates and migrates annotations.sqlite
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	if err := schema.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	injector := &rowsFailureInjector{}
	db := sql.OpenDB(&rowsFailureConnector{
		dsn:      filepath.Join(dir, "annotations.sqlite") + "?_journal_mode=WAL&_foreign_keys=on&_busy_timeout=5000&_txlock=immediate",
		injector: injector,
	})
	t.Cleanup(func() { _ = db.Close() })
	return &AnnotationsStore{db: db}, injector
}

// requireRowsFailuresSurface calls read once to learn how many result sets it
// opens, then calls it again on a freshly seeded store for each of them with
// that result set failing when first read. Every call must return the failure.
// Counting result sets instead of naming statements keeps the check valid when
// queries are reworded or merged. verify, when set, inspects the store after
// each failed call.
func requireRowsFailuresSurface(
	t *testing.T,
	seed func(t *testing.T, store *AnnotationsStore),
	read func(store *AnnotationsStore) error,
	verify func(t *testing.T, store *AnnotationsStore),
) {
	t.Helper()
	prepare := func(t *testing.T) (*AnnotationsStore, *rowsFailureInjector) {
		t.Helper()
		store, injector := newRowsFailureStore(t)
		seed(t, store)
		injector.opened.Store(0)
		return store, injector
	}

	store, injector := prepare(t)
	if err := read(store); err != nil {
		t.Fatalf("read without an injected failure error = %v", err)
	}
	resultSets := injector.opened.Load()
	if resultSets == 0 {
		t.Fatal("read opened no result sets")
	}

	for failAt := int64(1); failAt <= resultSets; failAt++ {
		t.Run(fmt.Sprintf("result set %d of %d", failAt, resultSets), func(t *testing.T) {
			store, injector := prepare(t)
			injector.failAt.Store(failAt)
			err := read(store)
			if !injector.fired.Load() {
				t.Fatal("the injected failure was never read")
			}
			if !errors.Is(err, errInjectedRowsFailure) {
				t.Fatalf("error = %v, want the injected failure instead of a silently truncated result", err)
			}
			injector.failAt.Store(0)
			if verify != nil {
				verify(t, store)
			}
		})
	}
}

func TestStoreReadsReportRowIterationFailures(t *testing.T) {
	provenance := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1"}
	// Two agent tags, one agent comment, and two agent bookmarks for run-1, next
	// to human annotations that must never be reported as run-1's.
	const runProvenanceRecords = 5
	seed := func(t *testing.T, store *AnnotationsStore) {
		t.Helper()
		for _, write := range []struct {
			name string
			run  func() error
		}{
			{"human tag", func() error { return store.AddTag("event-1", "reviewed", AnnotationCategoryHuman) }},
			{"agent tag 1", func() error { return store.AddTagWithProvenance("event-1", "suspicious", provenance) }},
			{"agent tag 2", func() error { return store.AddTagWithProvenance("event-2", "suspicious", provenance) }},
			{"human comment", func() error { return store.AddComment("event-1", "analyst note") }},
			{"agent comment", func() error { return store.AddCommentWithProvenance("event-1", "agent note", provenance) }},
			{"human bookmark", func() error { return store.SetBookmark("event-2", "analyst") }},
			{"agent bookmark 1", func() error { return store.SetBookmarkWithProvenance("event-1", "agent bookmark", provenance) }},
			{"agent bookmark 2", func() error { return store.SetBookmarkWithProvenance("event-2", "agent bookmark", provenance) }},
		} {
			if err := write.run(); err != nil {
				t.Fatalf("seed %s error = %v", write.name, err)
			}
		}
	}

	t.Run("event annotations batch", func(t *testing.T) {
		requireRowsFailuresSurface(t, seed, func(store *AnnotationsStore) error {
			_, err := store.GetEventAnnotationsBatch([]string{"event-1", "event-2"})
			return err
		}, nil)
	})

	t.Run("event annotations full batch", func(t *testing.T) {
		requireRowsFailuresSurface(t, seed, func(store *AnnotationsStore) error {
			_, err := store.GetEventAnnotationsFullBatch([]string{"event-1", "event-2"})
			return err
		}, nil)
	})

	// A truncated list of the run's annotations must abort the revert. Carrying
	// on would end in the bulk update that marks every provenance row of the run
	// reverted, so annotations the loop never saw would lose their only record.
	t.Run("revert agent annotations", func(t *testing.T) {
		requireRowsFailuresSurface(t, seed, func(store *AnnotationsStore) error {
			_, err := store.RevertAgentAnnotations("run-1")
			return err
		}, func(t *testing.T, store *AnnotationsStore) {
			current, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{RunID: "run-1", CurrentOnly: true})
			if err != nil || len(current) != runProvenanceRecords {
				t.Fatalf("current run-1 provenance after the failed revert = %#v, err = %v; want all %d records", current, err, runProvenanceRecords)
			}
		})
	})
}
