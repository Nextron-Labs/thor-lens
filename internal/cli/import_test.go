package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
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

func TestPrintImportSummaryExplainsWarningsAndPreservation(t *testing.T) {
	result := &importer.Result{
		InputLines:       3,
		NormalizedLines:  2,
		FallbackLines:    1,
		TimelineRows:     3,
		UntimedRows:      2,
		Diagnostics:      2,
		ParseErrorReport: "import_diagnostics.jsonl",
		FileResults: []importer.FileResult{{
			Path:             "/evidence/audit.jsonl",
			Format:           importer.FormatAuditTrail,
			InputLines:       3,
			FallbackLines:    1,
			TimelineRows:     3,
			UntimedRows:      2,
			Diagnostics:      2,
			ParseErrorReport: "import_diagnostics.jsonl",
		}},
	}

	var output bytes.Buffer
	printImportSummary(
		&output,
		"investigation1",
		filepath.Join("cases", "investigation1"),
		[]string{"/evidence/audit.jsonl"},
		"Local",
		42*time.Millisecond,
		result,
	)

	text := output.String()
	for _, want := range []string{
		"IMPORT COMPLETED WITH WARNINGS",
		"Source records read:             3",
		"Records imported normally:       1",
		"Records imported with warnings:  1",
		"Records that could not be parsed: 1",
		"Raw content preserved:          Yes",
		"Records lost:                     0",
		"Total records needing review:     2",
		filepath.Join("cases", "investigation1", "import_diagnostics.jsonl"),
		"No source records were discarded.",
		"remain searchable in THOR Lens",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("summary does not contain %q:\n%s", want, text)
		}
	}
	for _, internalTerm := range []string{"Fallback:", "Diagnostics:", "Normalized:"} {
		if strings.Contains(text, internalTerm) {
			t.Fatalf("summary exposes internal term %q:\n%s", internalTerm, text)
		}
	}
}

func TestCalculateImportOutcomeCountsDoesNotDoubleCountDiagnostics(t *testing.T) {
	counts := calculateImportOutcomeCounts(&importer.Result{
		InputLines:      3,
		NormalizedLines: 2,
		FallbackLines:   1,
		Diagnostics:     2,
	})

	want := importOutcomeCounts{
		ImportedNormally:     1,
		ImportedWithWarnings: 1,
		Unparsed:             1,
		Lost:                 0,
		NeedsReview:          2,
	}
	if counts != want {
		t.Fatalf("calculateImportOutcomeCounts() = %#v, want %#v", counts, want)
	}
}

func TestPrintImportSummaryUsesSuccessHeadingForCleanImport(t *testing.T) {
	var output bytes.Buffer
	printImportSummary(
		&output,
		"clean",
		filepath.Join("cases", "clean"),
		[]string{"clean.jsonl"},
		"UTC",
		time.Second,
		&importer.Result{InputLines: 4, NormalizedLines: 4, TimelineRows: 5},
	)

	if !strings.Contains(output.String(), "IMPORT COMPLETED SUCCESSFULLY") {
		t.Fatalf("clean summary does not use success heading:\n%s", output.String())
	}
}

func captureImportFlags() func() {
	oldPaths := importLogPaths
	oldDir := importLogDir
	oldCase := importCase
	oldWorkers := importWorkers
	oldReplace := importReplace
	oldLogTimezone := importLogTimezone
	return func() {
		importLogPaths = oldPaths
		importLogDir = oldDir
		importCase = oldCase
		importWorkers = oldWorkers
		importReplace = oldReplace
		importLogTimezone = oldLogTimezone
	}
}

func writeEmptyFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0644); err != nil {
		t.Fatalf("write file %s: %v", path, err)
	}
}
