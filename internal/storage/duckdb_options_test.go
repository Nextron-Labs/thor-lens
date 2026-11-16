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

// The options set the memory limit and the directory below which an engine
// spills; two engines never share their spill directory, and the directory
// goes away with the engine.
func TestDuckDBEngineAppliesItsOptions(t *testing.T) {
	caseDir := writeOneEventCase(t)
	root := filepath.Join(t.TempDir(), "spill root")
	options := DuckDBOptions{MemoryLimitMiB: 64, TempDir: root}
	first, err := NewDuckDBEngineWithOptions(caseDir, options)
	if err != nil {
		t.Fatalf("NewDuckDBEngineWithOptions() error = %v", err)
	}
	defer first.Close()
	second, err := NewDuckDBEngineWithOptions(caseDir, options)
	if err != nil {
		t.Fatalf("NewDuckDBEngineWithOptions() error = %v", err)
	}
	defer second.Close()

	firstTemp, memoryLimit := duckDBSettings(t, first.db)
	secondTemp, _ := duckDBSettings(t, second.db)
	if memoryLimit != "64.0 MiB" {
		t.Fatalf("memory_limit = %q, want 64.0 MiB", memoryLimit)
	}
	if filepath.Dir(firstTemp) != root || filepath.Dir(secondTemp) != root || firstTemp == secondTemp {
		t.Fatalf("temp_directory = %q and %q, want two directories below %s", firstTemp, secondTemp, root)
	}

	// A sort that does not fit into the limit spills. Two threads keep it
	// quick: every thread holds buffers of its own.
	if _, err := first.db.Exec("SET threads = 2"); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := first.db.QueryRow("SELECT count(*) FROM (SELECT i, md5(i::VARCHAR) AS h FROM range(2000000) t(i) ORDER BY h)").Scan(&count); err != nil {
		t.Fatalf("spilling query error = %v", err)
	}
	if _, err := os.Stat(firstTemp); err != nil {
		t.Fatalf("the spilling query left no temp directory: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(firstTemp); !os.IsNotExist(err) {
		t.Fatalf("stat temp directory after Close error = %v, want it removed", err)
	}
}

func TestParseDuckDBSize(t *testing.T) {
	for text, want := range map[string]int64{
		"19.5 GiB": 39 << 29, "512.0 MiB": 512 << 20, "1.5 TiB": 3 << 39, "0 bytes": -1, "": -1, "12 parsecs": -1,
	} {
		got, ok := parseDuckDBSize(text)
		if (want < 0) == ok || (ok && got != want) {
			t.Errorf("parseDuckDBSize(%q) = %d, %t; want %d", text, got, ok, want)
		}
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
