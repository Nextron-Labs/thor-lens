package status

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

// A status database records the schema version it has, so that a later build
// can tell it from a newer one. It had none before, like every database an
// older build wrote; opening one of those records the version and keeps its
// runs.
func TestNewStatusStoreRecordsItsSchemaVersion(t *testing.T) {
	caseDir := t.TempDir()
	store, err := NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	if err := store.CreateRun("run-before", "Before", "before.yaml", false); err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	created := statusSchemaVersionOf(t, caseDir)
	if created <= 0 {
		t.Fatalf("a new status database has schema version %d, want one above 0", created)
	}

	// An older build's database: the same schema, no version.
	setStatusSchemaVersion(t, caseDir, 0)
	store, err = NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("NewStatusStore() of an unversioned database error = %v", err)
	}
	defer store.Close()
	if got := statusSchemaVersionOf(t, caseDir); got != created {
		t.Fatalf("an upgraded status database has schema version %d, want %d", got, created)
	}
	if _, err := store.GetRun("run-before"); err != nil {
		t.Fatalf("GetRun() of the run written before the upgrade error = %v", err)
	}
}

// A build refuses a status database that a newer build wrote, as it refuses a
// newer annotations database, and leaves it as it is.
func TestNewStatusStoreRefusesANewerSchemaVersion(t *testing.T) {
	caseDir := t.TempDir()
	const newer = 1 << 20
	setStatusSchemaVersion(t, caseDir, newer)

	store, err := NewStatusStore(caseDir)
	if err == nil {
		store.Close()
		t.Fatal("NewStatusStore() opened a status database of a newer build")
	}
	for _, want := range []string{"agent_status.sqlite", fmt.Sprintf("schema version %d", newer), "newer THOR Lens"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("NewStatusStore() error = %q, want it to contain %q", err, want)
		}
	}
	if got := statusSchemaVersionOf(t, caseDir); got != newer {
		t.Fatalf("schema version after the refusal = %d, want %d", got, newer)
	}
	if tables := statusTableCount(t, caseDir); tables != 0 {
		t.Fatalf("the refused database has %d tables, want it left as it was", tables)
	}
}

func openStatusDatabase(t *testing.T, caseDir string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(caseDir, "agent_status.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func statusSchemaVersionOf(t *testing.T, caseDir string) int {
	t.Helper()
	db := openStatusDatabase(t, caseDir)
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return version
}

func setStatusSchemaVersion(t *testing.T, caseDir string, version int) {
	t.Helper()
	db := openStatusDatabase(t, caseDir)
	if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func statusTableCount(t *testing.T, caseDir string) int {
	t.Helper()
	db := openStatusDatabase(t, caseDir)
	var count int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'table'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return count
}
