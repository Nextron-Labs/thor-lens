package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func TestCollectLogPathsIncludesGzipLogs(t *testing.T) {
	resetImportFlags := captureImportFlags()
	defer resetImportFlags()

	dir := t.TempDir()
	writeEmptyFile(t, filepath.Join(dir, "scan.jsonl.gz"))
	writeEmptyFile(t, filepath.Join(dir, "scan.log.gz"))
	writeEmptyFile(t, filepath.Join(dir, "notes.txt"))

	importLogDir = dir

	paths, err := collectLogPaths()
	if err != nil {
		t.Fatalf("collectLogPaths() error = %v", err)
	}
	sort.Strings(paths)

	want := []string{
		filepath.Join(dir, "scan.jsonl.gz"),
		filepath.Join(dir, "scan.log.gz"),
	}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("collectLogPaths() = %#v, want %#v", paths, want)
	}
}

func TestCollectLogPathsDedupesCompressedPairs(t *testing.T) {
	resetImportFlags := captureImportFlags()
	defer resetImportFlags()

	dir := t.TempDir()
	writeEmptyFile(t, filepath.Join(dir, "scan.jsonl"))
	writeEmptyFile(t, filepath.Join(dir, "scan.jsonl.gz"))
	writeEmptyFile(t, filepath.Join(dir, "other.json.gz"))

	importLogDir = dir

	paths, err := collectLogPaths()
	if err != nil {
		t.Fatalf("collectLogPaths() error = %v", err)
	}
	sort.Strings(paths)

	want := []string{
		filepath.Join(dir, "other.json.gz"),
		filepath.Join(dir, "scan.jsonl"),
	}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("collectLogPaths() = %#v, want %#v", paths, want)
	}
}

func captureImportFlags() func() {
	oldPaths := importLogPaths
	oldDir := importLogDir
	oldCase := importCase
	oldWorkers := importWorkers
	oldReplace := importReplace
	return func() {
		importLogPaths = oldPaths
		importLogDir = oldDir
		importCase = oldCase
		importWorkers = oldWorkers
		importReplace = oldReplace
	}
}

func writeEmptyFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0644); err != nil {
		t.Fatalf("write file %s: %v", path, err)
	}
}
