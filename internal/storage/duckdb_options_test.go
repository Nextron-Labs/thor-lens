package storage

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// A query engine spills to a directory of its own outside the working
// directory, and leaves memory to the rest of the process. DuckDB's defaults
// are .tmp in the working directory and 80% of the machine's memory for every
// engine.
func TestDuckDBEngineDefaultsKeepSpillsAndMemoryInBounds(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)
	engine, err := NewDuckDBEngine(writeOneEventCase(t))
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	tempDir, memoryLimit := duckDBSettings(t, engine.db)
	if !filepath.IsAbs(tempDir) {
		t.Fatalf("temp_directory = %q, want an absolute path, not one in the working directory", tempDir)
	}
	if !strings.HasPrefix(tempDir, filepath.Clean(os.TempDir())+string(filepath.Separator)) ||
		strings.HasPrefix(tempDir, workDir+string(filepath.Separator)) {
		t.Fatalf("temp_directory = %q, want a directory below %s and outside the working directory", tempDir, os.TempDir())
	}
	if _, err := os.Stat(tempDir); !os.IsNotExist(err) {
		t.Fatalf("stat temp_directory error = %v, want DuckDB to create it only when it spills", err)
	}

	defaults, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer defaults.Close()
	_, defaultMemoryLimit := duckDBSettings(t, defaults)
	if memoryLimit == defaultMemoryLimit {
		t.Fatalf("memory_limit = %q, DuckDB's default; want a lower one", memoryLimit)
	}
}

// writeOneEventCase writes a case with one event and returns its directory.
func writeOneEventCase(t *testing.T) string {
	t.Helper()
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	if err := writer.Write(timeline.Event{
		EventID: "one", ObjectID: "one", Ts: time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC),
		TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file",
	}); err != nil {
		t.Fatalf("write event: %v", err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush events: %v", err)
	}
	return caseDir
}

func duckDBSettings(t *testing.T, db *sql.DB) (tempDir, memoryLimit string) {
	t.Helper()
	if err := db.QueryRow("SELECT current_setting('temp_directory'), current_setting('memory_limit')").Scan(&tempDir, &memoryLimit); err != nil {
		t.Fatal(err)
	}
	return tempDir, memoryLimit
}
