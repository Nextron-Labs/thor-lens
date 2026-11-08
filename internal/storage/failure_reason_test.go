package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcboeker/go-duckdb"
)

// TestFailureReasonOfRealDriverErrors makes the drivers fail for real, so a new
// driver version that reports a failure differently fails this test. Every
// error is wrapped as the stores wrap theirs.
func TestFailureReasonOfRealDriverErrors(t *testing.T) {
	openSQLite := func(t *testing.T, path, params string) *sql.DB {
		t.Helper()
		db, err := sql.Open("sqlite3", sqliteDSN(path, params))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		db.SetMaxOpenConns(1)
		return db
	}
	exec := func(t *testing.T, db *sql.DB, statements ...string) {
		t.Helper()
		for _, statement := range statements {
			if _, err := db.Exec(statement); err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
		}
	}
	newSQLite := func(t *testing.T) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "annotations.sqlite")
		exec(t, openSQLite(t, path, "_journal_mode=WAL"), `CREATE TABLE tags (name TEXT PRIMARY KEY)`, `INSERT INTO tags VALUES ('x')`)
		return path
	}
	queryDuckDB := func(t *testing.T, query string) error {
		t.Helper()
		db, err := sql.Open("duckdb", "")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var ignored any
		return db.QueryRow(query).Scan(&ignored)
	}

	for _, test := range []struct {
		name string
		fail func(t *testing.T) error
		want string
	}{
		{"SQLite: disk full", func(t *testing.T) error {
			db := openSQLite(t, newSQLite(t), "")
			exec(t, db, `PRAGMA max_page_count = 1`)
			_, err := db.Exec(`INSERT INTO tags SELECT hex(zeroblob(100000))`)
			return err
		}, ReasonDiskFull},
		{"SQLite: lock held by another connection", func(t *testing.T) error {
			path := newSQLite(t)
			holder := openSQLite(t, path, "")
			exec(t, holder, `BEGIN EXCLUSIVE`)
			defer exec(t, holder, `ROLLBACK`)
			_, err := openSQLite(t, path, "_busy_timeout=1").Exec(`INSERT INTO tags VALUES ('y')`)
			return err
		}, "another program is holding a lock on the case database"},
		{"SQLite: read-only database", func(t *testing.T) error {
			_, err := openSQLite(t, newSQLite(t), "_query_only=1").Exec(`INSERT INTO tags VALUES ('y')`)
			return err
		}, "the case database is read-only"},
		{"SQLite: a file that is not a database", func(t *testing.T) error {
			path := filepath.Join(t.TempDir(), "annotations.sqlite")
			if err := os.WriteFile(path, []byte(strings.Repeat("not a database", 100)), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := openSQLite(t, path, "").Exec(`INSERT INTO tags VALUES ('y')`)
			return err
		}, "the case database cannot be read"},
		{"SQLite: a failed constraint says nothing to the analyst", func(t *testing.T) error {
			_, err := openSQLite(t, newSQLite(t), "").Exec(`INSERT INTO tags VALUES ('x')`)
			return err
		}, ""},
		{"SQLite: a missing table says nothing to the analyst", func(t *testing.T) error {
			_, err := openSQLite(t, newSQLite(t), "").Exec(`SELECT * FROM comments`)
			return err
		}, ""},
		{"closed store", func(t *testing.T) error {
			db := openSQLite(t, newSQLite(t), "")
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			_, err := db.Exec(`SELECT 1`)
			return err
		}, ""},
		{"annotations of a newer build", func(t *testing.T) error {
			dir := t.TempDir()
			exec(t, openSQLite(t, filepath.Join(dir, "annotations.sqlite"), ""), `PRAGMA user_version = 9999`)
			_, err := NewAnnotationsStore(dir)
			return err
		}, "annotations.sqlite has schema version 9999, but this THOR Lens build supports versions 0 to " +
			fmt.Sprint(len(annotationMigrations)) + ": open the case with the newer THOR Lens build that wrote it"},
		{"DuckDB: damaged Parquet file", func(t *testing.T) error {
			path := filepath.Join(t.TempDir(), "part-0000.parquet")
			if err := os.WriteFile(path, []byte("not a parquet file"), 0o644); err != nil {
				t.Fatal(err)
			}
			return queryDuckDB(t, fmt.Sprintf(`SELECT * FROM read_parquet('%s')`, path))
		}, "a case evidence file cannot be read"},
		{"DuckDB: missing Parquet file", func(t *testing.T) error {
			return queryDuckDB(t, fmt.Sprintf(`SELECT * FROM read_parquet('%s')`, filepath.Join(t.TempDir(), "gone.parquet")))
		}, "a case evidence file cannot be read"},
		{"DuckDB: a query error says nothing to the analyst", func(t *testing.T) error {
			return queryDuckDB(t, `SELECT no_such_column FROM range(1)`)
		}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := test.fail(t)
			if err == nil {
				t.Fatal("the driver did not fail")
			}
			if got := FailureReason(fmt.Errorf("add tag: %w", err)); got != test.want {
				t.Errorf("FailureReason(%q) = %q, want %q", err, got, test.want)
			}
		})
	}
}

// DuckDB reads the case's files as the service's user, and this test may run as
// root, so these errors are DuckDB's own text instead of real failures.
func TestFailureReasonOfDuckDBFileErrors(t *testing.T) {
	for _, test := range []struct {
		failure *duckdb.Error
		want    string
	}{
		{&duckdb.Error{Type: duckdb.ErrorTypeIO, Msg: `IO Error: Could not write file "x.tmp": No space left on device`}, ReasonDiskFull},
		{&duckdb.Error{Type: duckdb.ErrorTypeIO, Msg: `IO Error: Could not write to file "x.tmp": There is not enough space on the disk.`}, ReasonDiskFull},
		{&duckdb.Error{Type: duckdb.ErrorTypeIO, Msg: `IO Error: Cannot open file "x.parquet": Permission denied`}, "permission denied on a case evidence file"},
		{&duckdb.Error{Type: duckdb.ErrorTypeIO, Msg: `IO Error: Cannot open file "x.parquet": Access is denied.`}, "permission denied on a case evidence file"},
		// A query error can quote a line of its SQL, which names read_parquet.
		{&duckdb.Error{Type: duckdb.ErrorTypeBinder, Msg: `Binder Error: Referenced column "x" not found LINE 1: SELECT x FROM read_parquet('y.parquet')`}, ""},
	} {
		if got := FailureReason(test.failure); got != test.want {
			t.Errorf("FailureReason(%q) = %q, want %q", test.failure, got, test.want)
		}
	}
	if got := FailureReason(errors.New("plain")); got != "" {
		t.Errorf("FailureReason(plain) = %q, want none", got)
	}
}
