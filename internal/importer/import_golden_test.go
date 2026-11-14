package importer

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

var updateImportGolden = flag.Bool("update-import-golden", false, "rewrite testdata/import_golden.txt from the current output")

const importGoldenFile = "testdata/import_golden.txt"

// importGoldenAuditLines is a v3 audit trail that starts with a byte order
// mark and holds the Init messages that name the host and scan of the records
// after them, blank lines, records without a usable time and unparsable lines.
func importGoldenAuditLines() []string {
	const nativeEventlog = `{"type":"THOR audit record","id":"eventlog:example","object":{"type":"eventlog entry","time":"2026-09-01T12:00:00Z","entry":{"EventID":1,"TimeCreated_SystemTime":"2026-09-01T10:00:00.1234567Z"}},"timestamps":{"EVENT_TIME":"2026-09-01T12:00:00Z"},"log_version":"v3.0.0"}`
	const noTimestamps = `{"type":"THOR audit record","id":"file:no-times","object":{"type":"file","path":"/tmp/no-times"},"reasons":[{"signature":{"score":30}}],"references":null,"log_version":"v3.0.0"}`
	const noObject = `{"type":"THOR audit record","id":"file:no-object","object":null,"log_version":"v3.0.0"}`
	return []string{
		"\xef\xbb\xbf" + auditV3Startup, auditV3Observed, auditV3System, "", auditV3Invocation,
		auditV3Observed, auditV3File, "   ", nativeEventlog, noTimestamps, noObject, `[1,2]`,
		auditTrailLine, `{"type":"THOR audit message","time":"later","module":"Info","message":"no time"}`,
	}
}

// goldenRecordingWriter writes to a Parquet writer and keeps every event in
// the order the import wrote it.
type goldenRecordingWriter struct {
	*storage.ParquetWriter
	events []timeline.Event
}

func (w *goldenRecordingWriter) Write(event timeline.Event) error {
	w.events = append(w.events, event)
	return w.ParquetWriter.Write(event)
}

// TestRunWritesTheGoldenCase pins everything a whole-file import of three
// inputs (a JSON log, a legacy audit trail and a gzip-compressed v3 audit
// trail) produces with one worker, which fixes the order: the Result, every
// progress snapshot, the log, every event in write order, the diagnostics
// report, meta.json and the Parquet rows. Rewrite the file with
// -update-import-golden only for an intended output change.
func TestRunWritesTheGoldenCase(t *testing.T) {
	dir := t.TempDir()
	fixture := writeAccountingFixture(t, dir)
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	if _, err := gz.Write([]byte(strings.Join(importGoldenAuditLines(), "\n") + "\n")); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(dir, "three.jsonl.gz")
	if err := os.WriteFile(auditPath, compressed.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	paths := append(fixture.paths, auditPath)

	caseDir := filepath.Join(dir, "golden")
	logs := captureImportLog(t)
	var progress []Progress
	var writer *goldenRecordingWriter
	result, err := runWithWriterFactory(Config{
		LogPaths: paths, CaseName: "golden", CaseDir: caseDir, EventsDir: filepath.Join(caseDir, "events"),
		Workers: 1, LogTimezone: "Europe/Berlin",
		Progress: func(snapshot Progress) { progress = append(progress, snapshot) },
	}, func(eventsDir string) (eventWriter, error) {
		parquet, err := storage.NewParquetWriter(eventsDir)
		writer = &goldenRecordingWriter{ParquetWriter: parquet}
		return writer, err
	})
	if err != nil {
		t.Fatalf("runWithWriterFactory() error = %v", err)
	}

	var got bytes.Buffer
	section := func(name string) { fmt.Fprintf(&got, "## %s\n", name) }
	line := func(value any) {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		got.Write(encoded)
		got.WriteByte('\n')
	}
	withoutDir := func(path string) string {
		return strings.TrimPrefix(filepath.ToSlash(path), filepath.ToSlash(dir)+"/")
	}

	for index := range result.FileResults {
		result.FileResults[index].Path = withoutDir(result.FileResults[index].Path)
	}
	section("result")
	line(result)
	section("progress")
	for _, snapshot := range progress {
		snapshot.CurrentFile = withoutDir(snapshot.CurrentFile)
		line(snapshot)
	}
	section("log")
	// The log holds the input paths as JSON strings, which on Windows have \\
	// for each separator.
	logDir, err := json.Marshal(dir + string(filepath.Separator))
	if err != nil {
		t.Fatal(err)
	}
	got.WriteString(strings.ReplaceAll(logs.String(), strings.Trim(string(logDir), `"`), ""))
	section("events")
	for _, event := range writer.events {
		line(event)
	}
	section(importDiagnosticReportName)
	diagnostics, err := os.ReadFile(filepath.Join(caseDir, importDiagnosticReportName))
	if err != nil {
		t.Fatal(err)
	}
	got.Write(diagnostics)
	content := importedCaseContent(t, caseDir)
	names := make([]string, 0, len(content))
	for name := range content {
		names = append(names, filepath.ToSlash(name))
	}
	sort.Strings(names)
	for _, name := range names {
		lines := content[filepath.FromSlash(name)]
		switch {
		case name == "meta.json":
			var meta map[string]any
			if err := json.Unmarshal([]byte(lines[0]), &meta); err != nil {
				t.Fatal(err)
			}
			delete(meta, "tool_version")
			section(name)
			line(meta)
		case strings.HasSuffix(name, ".parquet"):
			digest := sha256.Sum256([]byte(strings.Join(lines, "\n")))
			section(fmt.Sprintf("%s: %d rows, sha256 %s", name, len(lines), hex.EncodeToString(digest[:])))
		case name != importDiagnosticReportName:
			section(name)
			got.WriteString(strings.Join(lines, "\n") + "\n")
		}
	}

	if *updateImportGolden {
		if err := os.WriteFile(importGoldenFile, got.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(importGoldenFile)
	if err != nil {
		t.Fatalf("read %s (rewrite it with -update-import-golden): %v", importGoldenFile, err)
	}
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if bytes.Equal(got.Bytes(), want) {
		return
	}
	gotLines := strings.Split(got.String(), "\n")
	wantLines := strings.Split(string(want), "\n")
	reported := 0
	for i := 0; i < len(gotLines) || i < len(wantLines); i++ {
		var gotLine, wantLine string
		if i < len(gotLines) {
			gotLine = gotLines[i]
		}
		if i < len(wantLines) {
			wantLine = wantLines[i]
		}
		if gotLine != wantLine {
			t.Errorf("line %d differs from %s\nwant %s\ngot  %s", i+1, importGoldenFile, wantLine, gotLine)
			if reported++; reported == 10 {
				t.Fatalf("more differences left out (%d lines want, %d got)", len(wantLines), len(gotLines))
			}
		}
	}
}
