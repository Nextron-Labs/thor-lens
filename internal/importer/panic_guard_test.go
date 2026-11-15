package importer

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

const (
	panicLineMarker = "panic-on-parse"
	panicLineValue  = "test: line parse panicked"
	panickingLine   = `{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:41:36Z","hostname":"HOST1","level":"Info","module":"Startup","scan_id":"scan-1"},"message":"` + panicLineMarker + `","fields":{}}`
)

// panicOnMarkedLines makes the parse of a line that holds panicLineMarker
// panic until the test ends, in the live projection and in file imports. The
// tests that call it are not parallel, and the parse workers they start have
// ended when they end.
func panicOnMarkedLines(t *testing.T) {
	t.Helper()
	live, file := liveLineParser, fileLineParser
	liveLineParser = func(caseName string, line liveLine, registry *types.Registry) parsedLine {
		if strings.Contains(line.work.line, panicLineMarker) {
			panic(panicLineValue)
		}
		return live(caseName, line, registry)
	}
	fileLineParser = func(run *importRun, input inputFile, work lineWork) parsedLine {
		if strings.Contains(work.line, panicLineMarker) {
			panic(panicLineValue)
		}
		return file(run, input, work)
	}
	t.Cleanup(func() { liveLineParser, fileLineParser = live, file })
}

// captureConcurrentImportLog sends the global logger to a buffer until the
// test ends. Unlike captureImportLog, it takes log entries from every
// goroutine: the parse workers and the collector log the panics they recover.
func captureConcurrentImportLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	logs := &bytes.Buffer{}
	previous := log.Logger
	log.Logger = zerolog.New(zerolog.SyncWriter(logs))
	t.Cleanup(func() { log.Logger = previous })
	return logs
}

// requireInternalErrorDiagnostic checks that the only diagnostic of a case is
// the panicking line, kept as an unparsed record with an internal_error
// diagnostic that does not hold the panic value.
func requireInternalErrorDiagnostic(t *testing.T, caseDir string, line int64) {
	t.Helper()
	diagnostics := readImportDiagnostics(t, caseDir)
	if len(diagnostics) != 1 {
		t.Fatalf("diagnostics = %#v, want the panicking line alone", diagnostics)
	}
	diagnostic := diagnostics[0]
	if diagnostic.Kind != "internal_error" || diagnostic.Line != line || !diagnostic.Fallback || !diagnostic.Preserved ||
		diagnostic.RawLine != panickingLine || diagnostic.EventID == "" || strings.Contains(diagnostic.Error, panicLineValue) {
		t.Fatalf("diagnostic = %#v, want line %d kept unparsed as an internal_error without the panic value", diagnostic, line)
	}
	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	counts, err := engine.GetFilteredCounts("", "", "", "")
	if err != nil || counts.ObjectTypes[unparsedObjectType] != 1 {
		t.Fatalf("case counts = %#v, error = %v; want the panicking line as one unparsed record", counts, err)
	}
}

// A line whose parse panics in a live batch becomes an unparsed record with
// an internal_error diagnostic, and the batch is published with the lines
// around it. A restart does not parse it again: the projection has passed it.
func TestLiveBatchKeepsALineWhoseParsePanicsAsUnparsed(t *testing.T) {
	panicOnMarkedLines(t)
	logs := captureConcurrentImportLog(t)
	root := t.TempDir()
	caseDir := filepath.Join(root, "live-case")
	spool := filepath.Join(root, "host.jsonl")
	writeLiveLines(t, spool, liveUntimedAssessment, panickingLine, liveTimedAssessment)
	config := LiveConfig{CaseName: "live-case", CaseDir: caseDir, SessionID: "session-panic", LogTimezone: "UTC", Workers: 2}
	live, err := OpenLive(config)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := liveTestCheckpoint(t, config.SessionID, spool, 3, false, "open")
	snapshot, err := live.Apply(context.Background(), checkpoint)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !snapshot.CaughtUp || snapshot.Result.InputLines != 3 || snapshot.Result.NormalizedLines != 2 ||
		snapshot.Result.FallbackLines != 1 || snapshot.Result.Diagnostics != 1 {
		t.Fatalf("snapshot = %#v, want three lines, one of them unparsed", snapshot)
	}
	requireInternalErrorDiagnostic(t, caseDir, 2)
	if !strings.Contains(logs.String(), panicLineValue) || !strings.Contains(logs.String(), `"stack"`) {
		t.Fatalf("log = %s, want the panic value and its stack", logs.String())
	}

	restarted, err := OpenLive(config)
	if err != nil {
		t.Fatal(err)
	}
	again, err := restarted.Apply(context.Background(), checkpoint)
	if err != nil || again.Revision != snapshot.Revision || again.Result.Diagnostics != 1 {
		t.Fatalf("Apply after a restart = %#v, %v; want revision %d unchanged", again, err, snapshot.Revision)
	}
}

// A line whose parse panics in a file import becomes an unparsed record with
// an internal_error diagnostic; the import completes.
func TestImportKeepsALineWhoseParsePanicsAsUnparsed(t *testing.T) {
	panicOnMarkedLines(t)
	dir := t.TempDir()
	logPath := filepath.Join(dir, "host.jsonl")
	writeLiveLines(t, logPath, liveUntimedAssessment, panickingLine, liveTimedAssessment)
	caseDir := filepath.Join(dir, "case")
	result, err := Run(Config{
		LogPaths: []string{logPath}, CaseName: "case", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 2, LogTimezone: "UTC",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.InputLines != 3 || result.NormalizedLines != 2 || result.FallbackLines != 1 || result.Diagnostics != 1 {
		t.Fatalf("result = %#v, want three lines, one of them unparsed", result.Counters)
	}
	requireInternalErrorDiagnostic(t, caseDir, 2)
}

// panickingEventWriter panics on its first write, as a bug in the Parquet
// writer would.
type panickingEventWriter struct{ stubEventWriter }

func (w *panickingEventWriter) Write(timeline.Event) error { panic("test: event write panicked") }

// A panic in the collector, which writes the events, fails the import like a
// failed write: the reader stops, the staging is removed and Run returns an
// error that names the line.
func TestImportFailsWhenWritingAnEventPanics(t *testing.T) {
	dir := t.TempDir()
	logPath := writeReaderProgressInput(t, dir)
	logs := captureConcurrentImportLog(t)
	caseDir := filepath.Join(dir, "case")
	_, err := runWithWriterFactory(Config{
		LogPaths: []string{logPath}, CaseName: "case", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	}, func(string) (eventWriter, error) {
		return &panickingEventWriter{}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "internal error") || !strings.Contains(err.Error(), "line 1") ||
		strings.Contains(err.Error(), "test: event write panicked") {
		t.Fatalf("runWithWriterFactory() error = %v, want an internal error at line 1 without the panic value", err)
	}
	if readAllOfTheInput(logs) {
		t.Errorf("the reader read all %d lines after the collector panicked", readerProgressLines)
	}
	if !strings.Contains(logs.String(), "test: event write panicked") {
		t.Errorf("log = %s, want the panic value", logs.String())
	}
	requireNothingStaged(t, dir, "case")
}

type panickingReader struct{}

func (panickingReader) Read([]byte) (int, error) { panic("test: decompression panicked") }

// A panic while a file is read or decompressed is a read error, which fails
// the import after importFile has stopped its parse workers and collector.
// Run reads through the real decompressors, so the test calls the guard.
func TestReadingAFileThatPanicsIsAReadError(t *testing.T) {
	run := &importRun{}
	_, _, err := run.readLinesGuarded(inputFile{path: "input.jsonl.zst"}, panickingReader{}, make(chan lineWork, 1))
	if err == nil || !strings.Contains(err.Error(), "read input.jsonl.zst: internal error") ||
		strings.Contains(err.Error(), "test: decompression panicked") {
		t.Fatalf("readLinesGuarded() error = %v, want an internal read error without the panic value", err)
	}
}
