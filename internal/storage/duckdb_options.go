package storage

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// DuckDBOptions are the resources a query engine may use.
type DuckDBOptions struct {
	// MemoryLimitMiB caps the memory DuckDB holds for queries; a query that
	// needs more spills to TempDir. 0 is DefaultQueryMemoryMiB.
	MemoryLimitMiB int64
	// TempDir is the directory an engine spills to, in a directory of its own
	// that DuckDB creates on the first spill and removes when the engine
	// closes. Empty is the operating system's temporary directory.
	TempDir string
}

var (
	defaultQueryMemoryOnce sync.Once
	defaultQueryMemoryMiB  int64
)

// DefaultQueryMemoryMiB returns the memory limit of an engine without one:
// half of the memory DuckDB detects, the machine's or the container's. DuckDB's
// own default, 80% for every engine, leaves too little for the imports and the
// network receiver of the same process and for the page cache that serves the
// Parquet files. It is 0 when DuckDB's default cannot be read; DuckDB's
// default then applies.
func DefaultQueryMemoryMiB() int64 {
	defaultQueryMemoryOnce.Do(func() {
		db, err := sql.Open("duckdb", "")
		if err != nil {
			return
		}
		defer db.Close()
		var limit string
		if err := db.QueryRow("SELECT current_setting('memory_limit')").Scan(&limit); err != nil {
			return
		}
		// DuckDB's default is 80% of the memory it detects.
		if bytes, ok := parseDuckDBSize(limit); ok {
			defaultQueryMemoryMiB = bytes / 8 * 5 >> 20
		}
	})
	return defaultQueryMemoryMiB
}

// duckDBSizeUnits are the units DuckDB prints sizes in.
var duckDBSizeUnits = map[string]float64{
	"byte": 1, "bytes": 1,
	"KiB": 1 << 10, "MiB": 1 << 20, "GiB": 1 << 30, "TiB": 1 << 40, "PiB": 1 << 50,
	"kB": 1e3, "KB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12, "PB": 1e15,
}

// parseDuckDBSize reads a size as DuckDB prints it, such as "19.1 GiB".
func parseDuckDBSize(text string) (int64, bool) {
	number, unit, found := strings.Cut(strings.TrimSpace(text), " ")
	multiplier, known := duckDBSizeUnits[unit]
	value, err := strconv.ParseFloat(number, 64)
	if !found || !known || err != nil || value <= 0 {
		return 0, false
	}
	return int64(value * multiplier), true
}

// duckDBDSN returns the DSN of an in-memory database with options.
func duckDBDSN(options DuckDBOptions) (string, error) {
	if options.MemoryLimitMiB < 0 {
		return "", fmt.Errorf("query memory limit %d MiB is negative", options.MemoryLimitMiB)
	}
	memoryLimit := options.MemoryLimitMiB
	if memoryLimit == 0 {
		memoryLimit = DefaultQueryMemoryMiB()
	}
	tempRoot := options.TempDir
	if strings.TrimSpace(tempRoot) == "" {
		tempRoot = os.TempDir()
	} else if err := os.MkdirAll(tempRoot, 0o700); err != nil {
		return "", fmt.Errorf("create the query temp directory: %w", err)
	}
	tempRoot, err := filepath.Abs(tempRoot)
	if err != nil {
		return "", fmt.Errorf("resolve the query temp directory: %w", err)
	}
	// Engines of one process and of several share the root, never a
	// directory: DuckDB names its files the same in every one.
	var suffix [8]byte
	_, _ = rand.Read(suffix[:]) // crypto/rand.Read never returns an error
	values := url.Values{}
	values.Set("temp_directory", filepath.Join(tempRoot, "thorlens-duckdb-"+hex.EncodeToString(suffix[:])))
	if memoryLimit > 0 {
		values.Set("memory_limit", strconv.FormatInt(memoryLimit, 10)+"MiB")
	}
	return "?" + values.Encode(), nil
}
