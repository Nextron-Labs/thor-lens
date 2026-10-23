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
		Counters: importer.Counters{
			InputLines:      3,
			NormalizedLines: 2,
			FallbackLines:   1,
			TimelineRows:    3,
			UntimedRows:     2,
			Diagnostics:     2,
		},
		ParseErrorReport: "import_diagnostics.jsonl",
		FileResults: []importer.FileResult{{
			Path:   "/evidence/audit.jsonl",
			Format: importer.FormatAuditTrail,
			Counters: importer.Counters{
				InputLines:    3,
				FallbackLines: 1,
				TimelineRows:  3,
				UntimedRows:   2,
				Diagnostics:   2,
			},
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
	counts := calculateImportOutcomeCounts(&importer.Result{Counters: importer.Counters{
		InputLines:      3,
		NormalizedLines: 2,
		FallbackLines:   1,
		Diagnostics:     2,
	}})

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

func TestValidateCaseNameRejectsPathsAndHiddenNames(t *testing.T) {
	for _, name := range []string{".", "..", ".hidden", "../escape", "nested/case", `nested\case`, " leading", "trailing "} {
		if err := validateCaseName(name); err == nil {
			t.Fatalf("validateCaseName(%q) succeeded, want error", name)
		}
	}
	for _, name := range []string{"incident-42", "Incident 42", "host.audit"} {
		if err := validateCaseName(name); err != nil {
			t.Fatalf("validateCaseName(%q) error = %v", name, err)
		}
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
		&importer.Result{Counters: importer.Counters{InputLines: 4, NormalizedLines: 4, TimelineRows: 5}},
	)

	if !strings.Contains(output.String(), "IMPORT COMPLETED SUCCESSFULLY") {
		t.Fatalf("clean summary does not use success heading:\n%s", output.String())
	}
}

// A Notepad-style file: a UTF-8 byte order mark before the first record and
// blank lines between and after the records.
func TestRunImportSkipsByteOrderMarkAndBlankLinesWithoutWarnings(t *testing.T) {
	resetImportFlags := captureImportFlags()
	defer resetImportFlags()

	dir := t.TempDir()
	logPath := filepath.Join(dir, "notepad.jsonl")
	content := "\xef\xbb\xbf" + replaceTestAuditLine + "\r\n\r\n   \r\n" + replaceTestAuditLine + "\r\n\t\r\n"
	if err := os.WriteFile(logPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}
	importLogPaths = []string{logPath}
	importLogDir = ""
	importCase = "notepad"
	importCasesDir = filepath.Join(dir, "cases")
	importWorkers = 1
	importLogTimezone = "UTC"
	importReplace = false
	importDiscardPrevious = false

	stdout, stderr, err := runImportCommand(t)
	if err != nil {
		t.Fatalf("runImport() error = %v", err)
	}
	if strings.Contains(stderr, "WARNINGS") {
		t.Fatalf("import reported warnings:\n%s", stderr)
	}
	for _, want := range []string{
		"IMPORT COMPLETED SUCCESSFULLY",
		"audit_trail  2 source records -> 2 stored rows",
		"Source records read:             2",
		"Blank lines skipped:             3",
		"Records that could not be parsed: 0",
		"Records lost:                     0",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("summary does not contain %q:\n%s", want, stdout)
		}
	}
}

func captureImportFlags() func() {
	oldPaths := importLogPaths
	oldDir := importLogDir
	oldCase := importCase
	oldCasesDir := importCasesDir
	oldWorkers := importWorkers
	oldReplace := importReplace
	oldDiscardPrevious := importDiscardPrevious
	oldLogTimezone := importLogTimezone
	return func() {
		importLogPaths = oldPaths
		importLogDir = oldDir
		importCase = oldCase
		importCasesDir = oldCasesDir
		importWorkers = oldWorkers
		importReplace = oldReplace
		importDiscardPrevious = oldDiscardPrevious
		importLogTimezone = oldLogTimezone
	}
}

func writeEmptyFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0644); err != nil {
		t.Fatalf("write file %s: %v", path, err)
	}
}
