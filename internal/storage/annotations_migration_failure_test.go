package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	sqlite3 "github.com/mattn/go-sqlite3"
)

// rfc3339Timestamp matches the reverted_at values written when an opening ends
// stale provenance; two openings differ in them by the clock alone.
var rfc3339Timestamp = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z`)

func dumpAnnotationFileWithoutOpeningTimes(t *testing.T, dir string) map[string][]string {
	t.Helper()
	dump := dumpAnnotationFile(t, dir)
	for _, rows := range dump {
		for i, row := range rows {
			rows[i] = rfc3339Timestamp.ReplaceAllString(row, "<opening time>")
		}
	}
	return dump
}

// copyAnnotationDatabase copies the closed case database in from into a new
// directory, so that every copy holds the same rows and timestamps.
func copyAnnotationDatabase(t *testing.T, from string) string {
	t.Helper()
	to := t.TempDir()
	for _, suffix := range []string{"", "-wal"} {
		data, err := os.ReadFile(filepath.Join(from, "annotations.sqlite"+suffix))
		if errors.Is(err, os.ErrNotExist) && suffix != "" {
			continue
		}
		if err != nil {
			t.Fatalf("copy database: %v", err)
		}
		if err := os.WriteFile(filepath.Join(to, "annotations.sqlite"+suffix), data, 0o644); err != nil {
			t.Fatalf("copy database: %v", err)
		}
	}
	return to
}

func annotationSchemaVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("PRAGMA user_version: %v", err)
	}
	return version
}

// An upgrade that fails at any statement must return the failure and leave the
// database as it was, so that the next opening upgrades it exactly as an
// uninterrupted upgrade would have. A failure that is swallowed leaves a store
// without a column it writes; an upgrade that commits part of its work can skip
// the category backfill for good, because the next opening no longer sees a
// database without categories.
func TestAnnotationsUpgradeFailureIsReportedAndChangesNothing(t *testing.T) {
	for _, schema := range historicAnnotationSchemas() {
		t.Run(schema.name, func(t *testing.T) {
			template := t.TempDir()
			createHistoricAnnotationDatabase(t, template, schema)
			legacy := dumpAnnotationFile(t, template)

			upgraded := copyAnnotationDatabase(t, template)
			store, err := NewAnnotationsStore(upgraded)
			if err != nil {
				t.Fatalf("NewAnnotationsStore() error = %v", err)
			}
			if err := store.Close(); err != nil {
				t.Fatalf("Close() error = %v", err)
			}
			uninterrupted := dumpAnnotationFileWithoutOpeningTimes(t, upgraded)

			statements := countMigrationStatements(t, schema)
			for failAt := int64(1); failAt <= statements; failAt++ {
				t.Run(fmt.Sprintf("statement %d of %d", failAt, statements), func(t *testing.T) {
					dir := copyAnnotationDatabase(t, template)
					injector := &statementFailureInjector{}
					injector.failAt.Store(failAt)
					failing := openStatementFailureStore(t, dir, injector)
					err := failing.migrate(dir)
					if !injector.fired.Load() {
						t.Fatal("the injected failure was never returned")
					}
					if closeErr := failing.db.Close(); closeErr != nil {
						t.Fatalf("Close() error = %v", closeErr)
					}
					if !errors.Is(err, errInjectedStatementFailure) {
						t.Fatalf("migrate() error = %v, want the injected failure", err)
					}
					requireSameDump(t, "the failed upgrade", dumpAnnotationFile(t, dir), legacy)

					store, err := NewAnnotationsStore(dir)
					if err != nil {
						t.Fatalf("opening after the failed upgrade: %v", err)
					}
					if err := store.Close(); err != nil {
						t.Fatalf("Close() error = %v", err)
					}
					requireSameDump(t, "the retried upgrade", dumpAnnotationFileWithoutOpeningTimes(t, dir), uninterrupted)
				})
			}
		})
	}
}

// lastSchemaWithoutPayloadDigests is a database last opened by the release
// before #112: the only change an upgrade has to make is to add
// annotation_provenance.payload_digest.
func lastSchemaWithoutPayloadDigests(t *testing.T) historicAnnotationSchema {
	t.Helper()
	schemas := historicAnnotationSchemas()
	schema := schemas[len(schemas)-2]
	if strings.Contains(strings.Join(schema.ddl, "\n"), "payload_digest") {
		t.Fatalf("%s already has payload digests", schema.name)
	}
	// That release (86641f6, #106) ended stale provenance when it opened the
	// database, so no stale record is left for this opening to end.
	schema.seed = append(append([]string{}, schema.seed...), historicSeedEndedBookmarkProvenance)
	return schema
}

// requireSQLiteError fails the test unless err carries the SQLite error code
// want. If the store opened anyway, it shows what a later write runs into.
func requireSQLiteError(t *testing.T, what string, store *AnnotationsStore, err error, want sqlite3.ErrNo) {
	t.Helper()
	var sqliteErr sqlite3.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code == want {
		return
	}
	if err == nil && store != nil {
		_, writeErr := store.AddCommentWithProvenanceIfMissing(
			"event-1", "[AI agent] note", AnnotationProvenance{RunID: "run-new", ScenarioID: "scenario-1"},
		)
		t.Fatalf("%s returned a store; an agent comment then fails with: %v", what, writeErr)
	}
	t.Fatalf("%s error = %v, want %v", what, err, want)
}

// A locked database cannot be upgraded. Opening it must fail with that cause
// instead of returning a store that lacks the columns it writes.
func TestAnnotationsUpgradeReportsLockedDatabase(t *testing.T) {
	dir := t.TempDir()
	createHistoricAnnotationDatabase(t, dir, lastSchemaWithoutPayloadDigests(t))
	release := holdAnnotationWriteLock(t, dir)
	store, err := openAnnotationsStoreWithBusyTimeout(t, dir)
	release()
	requireSQLiteError(t, "opening a locked database that needs an upgrade", store, err, sqlite3.ErrBusy)

	store, err = NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("opening after the lock was released: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	exerciseAnnotationStore(t, store)
}

// A read-only database cannot be upgraded either.
func TestAnnotationsUpgradeReportsReadOnlyDatabase(t *testing.T) {
	dir := t.TempDir()
	createHistoricAnnotationDatabase(t, dir, lastSchemaWithoutPayloadDigests(t))
	path := filepath.Join(dir, "annotations.sqlite")
	// SQLite creates the -wal and -shm files with the permissions of the
	// database file, so making it writable again means all of them.
	setMode := func(mode os.FileMode) {
		t.Helper()
		files, err := filepath.Glob(path + "*")
		if err != nil {
			t.Fatalf("list database files: %v", err)
		}
		for _, file := range files {
			if err := os.Chmod(file, mode); err != nil {
				t.Fatalf("chmod %s: %v", file, err)
			}
		}
	}
	setMode(0o444)
	t.Cleanup(func() { setMode(0o644) })
	if file, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
		_ = file.Close()
		t.Skip("the read-only file is still writable (running as root?)")
	}
	store, err := NewAnnotationsStore(dir)
	if store != nil {
		t.Cleanup(func() { _ = store.Close() })
	}
	requireSQLiteError(t, "opening a read-only database that needs an upgrade", store, err, sqlite3.ErrReadonly)

	setMode(0o644)
	store, err = NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("opening the writable database: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	exerciseAnnotationStore(t, store)
}

// Opening records the schema version, the same for a new database and for an
// upgraded one, so that later openings can tell the database is current.
func TestAnnotationsStoreRecordsSchemaVersion(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	current := annotationSchemaVersion(t, store.db)
	if current <= 0 {
		t.Fatalf("schema version of a new database = %d, want a positive version", current)
	}
	for _, schema := range historicAnnotationSchemas() {
		t.Run(schema.name, func(t *testing.T) {
			dir := t.TempDir()
			createHistoricAnnotationDatabase(t, dir, schema)
			store, err := NewAnnotationsStore(dir)
			if err != nil {
				t.Fatalf("NewAnnotationsStore() error = %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			if got := annotationSchemaVersion(t, store.db); got != current {
				t.Fatalf("schema version after the upgrade = %d, want %d", got, current)
			}
		})
	}
}

// A database written by a newer build may depend on changes this build does
// not know. Opening it must fail and leave it untouched.
func TestAnnotationsStoreRefusesNewerSchemaVersion(t *testing.T) {
	dir := t.TempDir()
	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	mustAnnotate(t, "AddTag", store.AddTag("event-1", "reviewed", AnnotationCategoryHuman))
	if err := store.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	newer, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(dir, "annotations.sqlite"), "_busy_timeout=5000"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	if _, err := newer.Exec("PRAGMA user_version = 1000"); err != nil {
		newer.Close()
		t.Fatalf("set a newer schema version: %v", err)
	}
	if err := newer.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}
	before := dumpAnnotationFile(t, dir)

	store, err = NewAnnotationsStore(dir)
	if err == nil {
		_ = store.Close()
		t.Fatal("NewAnnotationsStore() opened a database of a newer schema version")
	}
	if !strings.Contains(err.Error(), "1000") {
		t.Fatalf("NewAnnotationsStore() error = %v, want it to name the database's schema version", err)
	}
	requireSameDump(t, "the refused opening", dumpAnnotationFile(t, dir), before)
}
