package importer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

type stubEventWriter struct {
	events    []timeline.Event
	failAfter int
	writeErr  error
	closeErr  error
}

func (w *stubEventWriter) Write(event timeline.Event) error {
	if w.writeErr != nil && len(w.events) >= w.failAfter {
		return w.writeErr
	}
	w.events = append(w.events, event)
	return nil
}

func (w *stubEventWriter) Flush() error { return nil }
func (w *stubEventWriter) Close() error { return w.closeErr }

func TestRunRejectsInvalidWorkerCount(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "input.jsonl")
	if err := os.WriteFile(logPath, []byte(auditTrailLine+"\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	for _, workers := range []int{0, 65} {
		_, err := Run(Config{
			LogPaths:  []string{logPath},
			CaseName:  "invalid-workers",
			CaseDir:   filepath.Join(dir, "case"),
			EventsDir: filepath.Join(dir, "case", "events"),
			Workers:   workers,
		})
		if err == nil || !strings.Contains(err.Error(), "workers must be between 1 and 64") {
			t.Errorf("Run() with %d workers: error = %v, want worker validation error", workers, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "case")); !os.IsNotExist(err) {
		t.Errorf("a rejected import created the case: %v", err)
	}
}

func TestRunRejectsInvalidLogTimezone(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "input.jsonl")
	if err := os.WriteFile(logPath, []byte(auditTrailLine+"\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	_, err := Run(Config{
		LogPaths:    []string{logPath},
		CaseName:    "invalid-timezone",
		CaseDir:     filepath.Join(dir, "case"),
		EventsDir:   filepath.Join(dir, "case", "events"),
		Workers:     1,
		LogTimezone: "Mars/Olympus_Mons",
	})
	if err == nil || !strings.Contains(err.Error(), "load log timezone") {
		t.Fatalf("Run() error = %v, want log timezone validation error", err)
	}
}

func TestRunRejectsInputThatIsNotARegularFile(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "cases", "directory-input")
	valid := writeLogFile(t, "valid.jsonl", auditTrailLine+"\n")
	inputDir := filepath.Join(dir, "logs.jsonl")
	if err := os.Mkdir(inputDir, 0o755); err != nil {
		t.Fatalf("create input directory: %v", err)
	}

	_, err := Run(Config{
		LogPaths: []string{valid, inputDir}, CaseName: "directory-input", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	})
	want := inputDir + " is not a regular file (pipes and devices are not supported)"
	if err == nil || err.Error() != want {
		t.Fatalf("Run() error = %v, want %q", err, want)
	}
	if _, statErr := os.Stat(caseDir); !os.IsNotExist(statErr) {
		t.Fatalf("rejected import published a case: %v", statErr)
	}
}

func TestRunKeepsReportingMissingInputFromTheOpen(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.jsonl")
	caseDir := filepath.Join(dir, "case")

	_, err := Run(Config{
		LogPaths: []string{missing}, CaseName: "missing", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	})
	if !errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("Run() error = %v, want the open error for a missing file", err)
	}
}

func TestRunAcceptsSymlinkToRegularFile(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	target := writeLogFile(t, "target.jsonl", auditTrailLine+"\n")
	link := filepath.Join(dir, "link.jsonl")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symbolic links are unavailable: %v", err)
	}

	result, err := Run(Config{
		LogPaths: []string{link}, CaseName: "symlink", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.InputLines != 1 || result.TimelineRows != 1 {
		t.Fatalf("result lines=%d rows=%d, want 1 and 1", result.InputLines, result.TimelineRows)
	}
}

func TestRunRecordsExtractedLogTimestampsAndTimezone(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "input.jsonl")
	line := `{"id":"cbs-line","object":{"type":"log line","line_index":1,"line":"2026-07-20 11:41:18, Info CBS Starting TrustedInstaller initialization."},"timestamps":{},"reasons":null,"references":[{"target_id":"File:/mnt/Windows/Logs/CBS/CBS.log","relation_name":"origin"}]}`
	if err := os.WriteFile(logPath, []byte(line+"\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	result, err := Run(Config{
		LogPaths:    []string{logPath},
		CaseName:    "extracted-log-time",
		CaseDir:     caseDir,
		EventsDir:   filepath.Join(caseDir, "events"),
		Workers:     1,
		LogTimezone: "Europe/Berlin",
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.ExtractedLogTimes != 1 || result.UntimedRows != 0 {
		t.Fatalf("extracted=%d untimed=%d, want 1 and 0", result.ExtractedLogTimes, result.UntimedRows)
	}

	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatalf("LoadCaseMeta() error = %v", err)
	}
	if meta.ExtractedLogTimes != 1 || meta.LogTimezone != "Europe/Berlin" {
		t.Fatalf("case metadata extracted=%d timezone=%q", meta.ExtractedLogTimes, meta.LogTimezone)
	}

	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()
	events, err := engine.GetEvents(storage.EventsFilter{Limit: 10})
	if err != nil {
		t.Fatalf("GetEvents() error = %v", err)
	}
	if len(events.Events) != 1 {
		t.Fatalf("events = %d, want 1", len(events.Events))
	}
	got := events.Events[0]
	if got.TimeKind != timeline.ExtractedLogTimeKind || got.Ts.UTC().Format(time.RFC3339) != "2026-07-20T09:41:18Z" {
		t.Fatalf("event time kind=%q timestamp=%s", got.TimeKind, got.Ts.UTC().Format(time.RFC3339Nano))
	}
}

// The configured log timezone has to reach every input's parser. Whatever the
// machine's local zone is, at most one of the two zones equals it.
func TestRunAppliesConfiguredLogTimezoneToEveryInput(t *testing.T) {
	line := `{"id":"cbs-line","object":{"type":"log line","line_index":1,"line":"2026-07-20 11:41:18, Info CBS Starting TrustedInstaller initialization."},"timestamps":{},"reasons":null,"references":[{"target_id":"File:/mnt/Windows/Logs/CBS/CBS.log","relation_name":"origin"}]}`
	for _, test := range []struct{ zone, want string }{
		{"Asia/Tokyo", "2026-07-20T02:41:18Z"},
		{"America/Los_Angeles", "2026-07-20T18:41:18Z"},
	} {
		t.Run(test.zone, func(t *testing.T) {
			dir := t.TempDir()
			var inputs []string
			for _, name := range []string{"first.jsonl", "second.jsonl"} {
				path := filepath.Join(dir, name)
				if err := os.WriteFile(path, []byte(line+"\n"), 0644); err != nil {
					t.Fatalf("write fixture: %v", err)
				}
				inputs = append(inputs, path)
			}
			writer := &stubEventWriter{}
			caseDir := filepath.Join(dir, "case")
			_, err := runWithWriterFactory(Config{
				LogPaths: inputs, CaseName: "log-timezone", CaseDir: caseDir,
				EventsDir: filepath.Join(caseDir, "events"), Workers: 1, LogTimezone: test.zone,
			}, func(string) (eventWriter, error) { return writer, nil })
			if err != nil {
				t.Fatalf("runWithWriterFactory() error = %v", err)
			}
			if len(writer.events) != len(inputs) {
				t.Fatalf("events = %d, want %d", len(writer.events), len(inputs))
			}
			for index, event := range writer.events {
				if event.TimeKind != timeline.ExtractedLogTimeKind || event.Ts.UTC().Format(time.RFC3339) != test.want {
					t.Errorf("input %d event time kind=%q timestamp=%s, want %s", index, event.TimeKind, event.Ts.UTC().Format(time.RFC3339), test.want)
				}
			}
		})
	}
}

func TestRunPersistsImmutableNetworkIngestionMetadata(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "host-scan.jsonl")
	if err := os.WriteFile(logPath, []byte(auditTrailLine+"\n"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	finalizedAt := time.Date(2026, 8, 22, 14, 5, 6, 0, time.UTC)
	ingestion := &timeline.IngestionMeta{
		NetworkReceived:     true,
		Transport:           "tls",
		SessionID:           "session-1",
		Sessions:            1,
		ConnectionsAccepted: 2,
		DeniedConnections:   3,
		TransportErrors:     4,
		Lifecycle:           "published",
		Health:              "healthy",
		Completeness:        "reported_complete",
		Coverage:            "count_consistent",
		Records:             1,
		Finalization: timeline.IngestionFinalizationMeta{
			Status: "published", FinalizedAt: finalizedAt, AllowPartial: false,
		},
		Scans: []timeline.IngestionScanMeta{{
			ScanEvidence: timeline.ScanEvidence{
				Hostname: "HOST-A", ScanID: "scan-1", Records: 1,
				Assessments:    map[string]int64{"warnings": 1},
				FinishObserved: true, CompletionMarkerCount: 1,
			},
			Coverage: "count_consistent", PopulationEligible: true,
		}},
	}

	_, err := runWithWriterFactory(Config{
		LogPaths: []string{logPath}, CaseName: "network-meta", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1, LogTimezone: "UTC",
		Ingestion: ingestion,
	}, func(string) (eventWriter, error) {
		// Mutation after Run begins must not alter the staged case metadata.
		ingestion.Health = "failed"
		ingestion.Scans[0].Assessments["warnings"] = 99
		return &stubEventWriter{}, nil
	})
	if err != nil {
		t.Fatalf("runWithWriterFactory() error = %v", err)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatalf("LoadCaseMeta() error = %v", err)
	}
	if meta.Ingestion == nil || !meta.Ingestion.NetworkReceived || meta.Ingestion.Health != "healthy" ||
		meta.Ingestion.SessionID != "session-1" || meta.Ingestion.ConnectionsAccepted != 2 ||
		meta.Ingestion.DeniedConnections != 3 || meta.Ingestion.TransportErrors != 4 ||
		len(meta.Ingestion.Scans) != 1 || meta.Ingestion.Scans[0].Assessments["warnings"] != 1 ||
		meta.Ingestion.Scans[0].CompletionMarkerCount != 1 ||
		!meta.Ingestion.Finalization.FinalizedAt.Equal(finalizedAt) {
		t.Fatalf("persisted ingestion metadata = %#v", meta.Ingestion)
	}
}

func TestRunDoesNotPublishCaseAfterEventWriteFailure(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "input.jsonl")
	if err := os.WriteFile(logPath, []byte(auditTrailLine+"\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	writer := &stubEventWriter{writeErr: errors.New("injected write failure")}
	_, err := runWithWriterFactory(Config{
		LogPaths:  []string{logPath},
		CaseName:  "write-failure",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	}, func(string) (eventWriter, error) {
		return writer, nil
	})
	if err == nil || !strings.Contains(err.Error(), "injected write failure") {
		t.Fatalf("runWithWriterFactory() error = %v, want injected write failure", err)
	}
	if _, statErr := os.Stat(caseDir); !os.IsNotExist(statErr) {
		t.Fatalf("case was published after write failure: stat error = %v", statErr)
	}
	stages, globErr := filepath.Glob(filepath.Join(dir, ".case.import-*"))
	if globErr != nil {
		t.Fatalf("glob staging directories: %v", globErr)
	}
	if len(stages) != 0 {
		t.Fatalf("staging directories remain after failure: %v", stages)
	}
}

func TestRunReturnsTheErrorOfTheEventWriterFactory(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "input.jsonl")
	if err := os.WriteFile(logPath, []byte(auditTrailLine+"\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	factoryErr := errors.New("injected writer failure")
	_, err := runWithWriterFactory(Config{
		LogPaths:  []string{logPath},
		CaseName:  "case",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	}, func(string) (eventWriter, error) {
		return nil, factoryErr
	})
	if err != factoryErr {
		t.Fatalf("runWithWriterFactory() error = %v, want %v", err, factoryErr)
	}
	requireNothingStaged(t, dir, "case")
}

func TestRunDoesNotPublishCaseAfterWriterCloseFailure(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "input.jsonl")
	if err := os.WriteFile(logPath, []byte(auditTrailLine+"\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	writer := &stubEventWriter{closeErr: errors.New("injected close failure")}
	_, err := runWithWriterFactory(Config{
		LogPaths:  []string{logPath},
		CaseName:  "close-failure",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	}, func(string) (eventWriter, error) {
		return writer, nil
	})
	if err == nil || !strings.Contains(err.Error(), "injected close failure") {
		t.Fatalf("runWithWriterFactory() error = %v, want injected close failure", err)
	}
	if _, statErr := os.Stat(caseDir); !os.IsNotExist(statErr) {
		t.Fatalf("case was published after close failure: stat error = %v", statErr)
	}
}

func TestRunDoesNotPublishCaseWhenDiagnosticLedgerCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "input.jsonl")
	if err := os.WriteFile(logPath, []byte("not-json\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	_, err := runWithWriterFactory(Config{
		LogPaths:  []string{logPath},
		CaseName:  "diagnostic-failure",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	}, func(eventsDir string) (eventWriter, error) {
		diagnosticPath := filepath.Join(filepath.Dir(eventsDir), importDiagnosticReportName)
		if err := os.MkdirAll(diagnosticPath, 0755); err != nil {
			return nil, err
		}
		return &stubEventWriter{}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "record import diagnostic") {
		t.Fatalf("runWithWriterFactory() error = %v, want diagnostic ledger failure", err)
	}
	if _, statErr := os.Stat(caseDir); !os.IsNotExist(statErr) {
		t.Fatalf("case was published after diagnostic failure: stat error = %v", statErr)
	}
}

func TestRunRejectsExistingCaseUnlessReplaceIsExplicit(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	if err := os.MkdirAll(filepath.Join(caseDir, "events"), 0755); err != nil {
		t.Fatalf("create existing case: %v", err)
	}
	if err := (&timeline.CaseMeta{CaseName: "existing"}).Save(caseDir); err != nil {
		t.Fatalf("write existing case metadata: %v", err)
	}
	sentinelPath := filepath.Join(caseDir, "sentinel")
	if err := os.WriteFile(sentinelPath, []byte("old case"), 0644); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}
	logPath := filepath.Join(dir, "input.jsonl")
	if err := os.WriteFile(logPath, []byte(auditTrailLine+"\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	cfg := Config{
		LogPaths:  []string{logPath},
		CaseName:  "existing",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	}
	_, err := Run(cfg)
	if !errors.Is(err, ErrCaseExists) {
		t.Fatalf("Run() error = %v, want ErrCaseExists", err)
	}
	if data, readErr := os.ReadFile(sentinelPath); readErr != nil || string(data) != "old case" {
		t.Fatalf("existing case changed after rejection: data=%q error=%v", data, readErr)
	}

	cfg.Replace = true
	if _, err := Run(cfg); err != nil {
		t.Fatalf("Run(replace) error = %v", err)
	}
	if _, err := os.Stat(sentinelPath); !os.IsNotExist(err) {
		t.Fatalf("old case sentinel remains in the replacement case: %v", err)
	}
	// The old case was moved aside, not deleted.
	kept, globErr := filepath.Glob(filepath.Join(dir, ".replaced-case-*"))
	if globErr != nil || len(kept) != 1 {
		t.Fatalf("kept previous cases = %v, error %v; want exactly one", kept, globErr)
	}
	if data, readErr := os.ReadFile(filepath.Join(kept[0], "sentinel")); readErr != nil || string(data) != "old case" {
		t.Fatalf("old case sentinel was not kept: data=%q error=%v", data, readErr)
	}
	if _, err := timeline.LoadCaseMeta(caseDir); err != nil {
		t.Fatalf("load replacement metadata: %v", err)
	}
}

// A JSON document is rejected with the error that says what THOR Lens
// expects, also next to valid input, as UTF-16 input is.
func TestRunRejectsUnsupportedJSONDocument(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
		valid   bool
	}{
		{"one-line array", "[" + auditTrailLine + "]\n", false},
		{"pretty-printed array", "[\n  " + auditTrailLine + ",\n  " + untimedAuditTrailLine + "\n]\n", false},
		{"pretty-printed object", "{\n  \"events\": [\n    " + auditTrailLine + "\n  ]\n}\n", false},
		{"array next to a valid input", "[" + auditTrailLine + "]\n", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			caseDir := filepath.Join(dir, "case")
			logPath := filepath.Join(dir, "input.json")
			if err := os.WriteFile(logPath, []byte(test.content), 0644); err != nil {
				t.Fatalf("write JSON document fixture: %v", err)
			}
			paths := []string{logPath}
			if test.valid {
				paths = append([]string{writeLogFile(t, "valid.jsonl", auditTrailLine+"\n")}, paths...)
			}

			_, err := Run(Config{
				LogPaths:  paths,
				CaseName:  "json-document",
				CaseDir:   caseDir,
				EventsDir: filepath.Join(caseDir, "events"),
				Workers:   1,
			})
			if !errors.Is(err, ErrUnsupportedJSONDocument) || !strings.Contains(err.Error(), logPath) {
				t.Fatalf("Run() error = %v, want ErrUnsupportedJSONDocument for %s", err, logPath)
			}
			if _, statErr := os.Stat(caseDir); !os.IsNotExist(statErr) {
				t.Fatalf("failed import published a case: %v", statErr)
			}
		})
	}
}

func TestRunRecordsInvalidTimestampWithoutDroppingRecord(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "input.jsonl")
	line := strings.Replace(flatThorLogLine, "2026-01-08T14:05:07Z", "not-a-time", 1)
	if err := os.WriteFile(logPath, []byte(line+"\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	result, err := Run(Config{
		LogPaths:  []string{logPath},
		CaseName:  "invalid-time",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.NormalizedLines != 1 || result.FallbackLines != 0 || result.TimestampErrors != 1 {
		t.Fatalf(
			"normalized=%d fallback=%d timestamp_errors=%d, want 1, 0, 1",
			result.NormalizedLines,
			result.FallbackLines,
			result.TimestampErrors,
		)
	}
	if result.UntimedRows != 1 {
		t.Fatalf("UntimedRows = %d, want 1", result.UntimedRows)
	}
}

func TestAuditRecordWithoutTimestampsFieldIsNormalizedAsUntimed(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "input.jsonl")
	line := `{"id":"named-pipe:missing-time","object":{"type":"named pipe","pipe":"missing-time"},"reasons":null,"references":null}`
	if err := os.WriteFile(logPath, []byte(line+"\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	result, err := Run(Config{
		LogPaths:  []string{logPath},
		CaseName:  "missing-timestamps",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.NormalizedLines != 1 || result.FallbackLines != 0 || result.UntimedRows != 1 {
		t.Fatalf(
			"normalized=%d fallback=%d untimed=%d, want 1, 0, 1",
			result.NormalizedLines,
			result.FallbackLines,
			result.UntimedRows,
		)
	}
	if result.Diagnostics != 1 {
		t.Fatalf("Diagnostics = %d, want 1", result.Diagnostics)
	}
}

func TestGzipAndPlainImportsProduceEquivalentEvents(t *testing.T) {
	dir := t.TempDir()
	content := auditTrailLine + "\n" + untimedAuditTrailLine + "\n"
	plainPath := filepath.Join(dir, "input.jsonl")
	if err := os.WriteFile(plainPath, []byte(content), 0644); err != nil {
		t.Fatalf("write plain fixture: %v", err)
	}
	gzipPath := writeGzipLogFile(t, "input.jsonl.gz", content)

	plainCase := filepath.Join(dir, "plain-case")
	gzipCase := filepath.Join(dir, "gzip-case")
	for _, input := range []struct {
		path    string
		caseDir string
	}{
		{path: plainPath, caseDir: plainCase},
		{path: gzipPath, caseDir: gzipCase},
	} {
		_, err := Run(Config{
			LogPaths:  []string{input.path},
			CaseName:  "equivalent",
			CaseDir:   input.caseDir,
			EventsDir: filepath.Join(input.caseDir, "events"),
			Workers:   2,
		})
		if err != nil {
			t.Fatalf("import %s: %v", input.path, err)
		}
	}

	plainEvents := readEventIdentity(t, plainCase)
	gzipEvents := readEventIdentity(t, gzipCase)
	if !reflect.DeepEqual(plainEvents, gzipEvents) {
		t.Fatalf("plain and gzip events differ:\nplain=%v\ngzip=%v", plainEvents, gzipEvents)
	}
}

func TestDuplicateLogicalBasenamesUseReversibleSourcePaths(t *testing.T) {
	dir := t.TempDir()
	paths := []string{
		filepath.Join(dir, "host-a", "input.jsonl"),
		filepath.Join(dir, "host-b", "input.jsonl"),
	}
	for _, path := range paths {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatalf("create source directory: %v", err)
		}
		if err := os.WriteFile(path, []byte(auditTrailLine+"\n"), 0644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	caseDir := filepath.Join(dir, "case")
	if _, err := Run(Config{
		LogPaths: paths, CaseName: "duplicate-basename", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 2,
	}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()
	result, err := engine.GetEvents(storage.EventsFilter{Limit: 10})
	if err != nil {
		t.Fatalf("GetEvents() error = %v", err)
	}
	if len(result.Events) != 2 {
		t.Fatalf("events = %#v, want one event per source", result.Events)
	}
	if result.Events[0].EventID == result.Events[1].EventID {
		t.Fatalf("duplicate basenames received colliding event ID %q", result.Events[0].EventID)
	}
	gotSources := make(map[string]bool, 2)
	for _, event := range result.Events {
		if event.SourceLine != 1 {
			t.Fatalf("source line = %d, want 1 for %#v", event.SourceLine, event)
		}
		gotSources[event.SourceFile] = true
	}
	// The shortest path suffix that tells the inputs apart, never the
	// absolute path.
	for _, want := range []string{"host-a/input.jsonl", "host-b/input.jsonl"} {
		if !gotSources[want] {
			t.Fatalf("source provenance = %#v, missing reversible path %q", gotSources, want)
		}
	}
}

func TestSourceLineIdentityPreventsStandardLogEventIDCollisions(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	first := flatThorLogLine
	second := strings.Replace(flatThorLogLine, `C:\\Temp\\evil.exe`, `C:\\Temp\\other.exe`, 1)
	logPath := filepath.Join(dir, "input.jsonl")
	if err := os.WriteFile(logPath, []byte(first+"\n"+second+"\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	if _, err := Run(Config{
		LogPaths:  []string{logPath},
		CaseName:  "identity",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   2,
	}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	events := readEventIdentity(t, caseDir)
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2", len(events))
	}
	if events[0] == events[1] {
		t.Fatalf("distinct source lines received the same event identity: %q", events[0])
	}
}

func TestAssignSourceEventIDsRemainStableWhenEarlierCandidateIsInserted(t *testing.T) {
	work := lineWork{
		lineNum:    17,
		line:       `{"id":"record-1","timestamps":{"MODIFIED":"2026-08-22T12:00:00Z"}}`,
		sourceFile: "/evidence/input.jsonl",
	}
	later := timeline.Event{
		ObjectID:    "record-1",
		ObjectType:  "file",
		TimeKind:    "MODIFIED",
		TimeBasis:   timeline.TimeBasisArtifact,
		Ts:          time.Date(2026, 8, 22, 12, 0, 0, 0, time.UTC),
		TsPrecision: "second",
	}

	original := []timeline.Event{later}
	assignSourceEventIDs("stable-case", work, original)
	originalLaterID := original[0].EventID

	earlier := later
	earlier.TimeKind = "CREATED"
	earlier.Ts = time.Date(2026, 8, 21, 12, 0, 0, 0, time.UTC)
	expanded := []timeline.Event{earlier, later}
	assignSourceEventIDs("stable-case", work, expanded)

	if expanded[1].EventID != originalLaterID {
		t.Fatalf("later candidate ID changed after an earlier candidate was inserted: got %q, want %q", expanded[1].EventID, originalLaterID)
	}
}

func TestAssignSourceEventIDsDisambiguateIdenticalCandidatesDeterministically(t *testing.T) {
	work := lineWork{
		lineNum:    23,
		line:       `{"id":"record-2","timestamps":{"STARTED":"2026-08-22T12:00:00Z"}}`,
		sourceFile: "/evidence/input.jsonl",
	}
	candidate := timeline.Event{
		ObjectID:    "record-2",
		ObjectType:  "process start",
		TimeKind:    "STARTED",
		TimeBasis:   timeline.TimeBasisOccurrence,
		Ts:          time.Date(2026, 8, 22, 12, 0, 0, 0, time.UTC),
		TsPrecision: "second",
	}

	firstImport := []timeline.Event{candidate, candidate}
	assignSourceEventIDs("stable-case", work, firstImport)
	if firstImport[0].EventID == firstImport[1].EventID {
		t.Fatalf("identical candidates received the same event ID %q", firstImport[0].EventID)
	}

	secondImport := []timeline.Event{candidate, candidate}
	assignSourceEventIDs("stable-case", work, secondImport)
	for i := range firstImport {
		if secondImport[i].EventID != firstImport[i].EventID {
			t.Fatalf("duplicate candidate %d ID changed across imports: got %q, want %q", i, secondImport[i].EventID, firstImport[i].EventID)
		}
	}

	differentBasis := []timeline.Event{candidate, candidate}
	differentBasis[1].TimeBasis = timeline.TimeBasisArtifact
	assignSourceEventIDs("stable-case", work, differentBasis)
	if differentBasis[0].EventID == differentBasis[1].EventID {
		t.Fatalf("candidates with different time bases received the same event ID %q", differentBasis[0].EventID)
	}
}

func TestAssignSourceEventIDsKeepFallbackDiagnosticsStable(t *testing.T) {
	work := lineWork{
		lineNum:    31,
		line:       `{"malformed":`,
		sourceFile: "/evidence/input.jsonl",
	}
	diagnostic := &lineDiagnostic{kind: diagnosticMalformedJSON, message: "unexpected end of JSON input"}

	first := []timeline.Event{fallbackEvent("stable-case", work, diagnostic)}
	second := []timeline.Event{fallbackEvent("stable-case", work, diagnostic)}
	assignSourceEventIDs("stable-case", work, first)
	assignSourceEventIDs("stable-case", work, second)

	if first[0].EventID != second[0].EventID {
		t.Fatalf("fallback event ID changed across imports: got %q, want %q", second[0].EventID, first[0].EventID)
	}
	if first[0].RawReasons != second[0].RawReasons || !strings.Contains(first[0].RawReasons, diagnosticMalformedJSON) {
		t.Fatalf("fallback diagnostic provenance is not stable: first=%q second=%q", first[0].RawReasons, second[0].RawReasons)
	}
	if first[0].SourceFile != "input.jsonl" || first[0].SourceLine != work.lineNum {
		t.Fatalf("fallback source provenance = %q:%d, want input.jsonl:%d", first[0].SourceFile, first[0].SourceLine, work.lineNum)
	}
	if first[0].TimeKind != timeline.UntimedTimeKind || first[0].TsPrecision != timeline.UntimedTsPrecision ||
		first[0].TimeBasis != timeline.TimeBasisNone || first[0].RecordKind != "diagnostic" || !timeline.IsUntimedEvent(first[0]) {
		t.Fatalf("fallback semantic invariant = %#v, want untimed/none/diagnostic", first[0])
	}
}

func TestAuditTrailTimestampCandidatesAreDeterministicallySorted(t *testing.T) {
	line := `{"id":"file:stable","object":{"type":"file","path":"C:\\Temp\\stable.exe"},"timestamps":{"MODIFIED":"2026-08-22T12:00:00Z","CREATED":"2026-08-21T12:00:00Z","ACCESSED":"2026-08-21T12:00:00Z"},"reasons":null,"references":null}`
	wantKinds := []string{"ACCESSED", "CREATED", "MODIFIED"}

	for attempt := 0; attempt < 20; attempt++ {
		events, err := processLine("stable-case", line, types.NewRegistry())
		if err != nil {
			t.Fatalf("processLine() attempt %d: %v", attempt, err)
		}
		if len(events) != len(wantKinds) {
			t.Fatalf("processLine() attempt %d produced %d events, want %d", attempt, len(events), len(wantKinds))
		}
		for i, want := range wantKinds {
			if events[i].TimeKind != want {
				t.Fatalf("processLine() attempt %d event %d kind = %q, want %q", attempt, i, events[i].TimeKind, want)
			}
		}
	}
}

func TestAuditTrailExpandedEventIDsRepeatAcrossImports(t *testing.T) {
	dir := t.TempDir()
	line := `{"id":"file:repeat","object":{"type":"file","path":"C:\\Temp\\repeat.exe"},"timestamps":{"MODIFIED":"2026-08-22T12:00:00Z","CREATED":"2026-08-21T12:00:00Z"},"reasons":null,"references":null}`
	logPath := filepath.Join(dir, "input.jsonl")
	if err := os.WriteFile(logPath, []byte(line+"\n"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	caseDirs := []string{filepath.Join(dir, "first-case"), filepath.Join(dir, "second-case")}
	for _, caseDir := range caseDirs {
		if _, err := Run(Config{
			LogPaths:  []string{logPath},
			CaseName:  "repeat-case",
			CaseDir:   caseDir,
			EventsDir: filepath.Join(caseDir, "events"),
			Workers:   2,
		}); err != nil {
			t.Fatalf("import into %s: %v", caseDir, err)
		}
	}

	first := readEventIdentity(t, caseDirs[0])
	second := readEventIdentity(t, caseDirs[1])
	if len(first) != 2 || len(second) != 2 {
		t.Fatalf("expanded rows = (%d, %d), want (2, 2)", len(first), len(second))
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("repeat import identities differ:\nfirst=%v\nsecond=%v", first, second)
	}
}

func readEventIdentity(t *testing.T, caseDir string) []string {
	t.Helper()
	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("open case %s: %v", caseDir, err)
	}
	defer engine.Close()
	result, err := engine.GetEvents(storage.EventsFilter{Limit: 100})
	if err != nil {
		t.Fatalf("query case %s: %v", caseDir, err)
	}
	identities := make([]string, 0, len(result.Events))
	for _, event := range result.Events {
		identities = append(identities, fmt.Sprintf(
			"%s|%s|%s|%s|%s|%s",
			event.EventID,
			event.ObjectID,
			event.TimeKind,
			event.ObjectType,
			event.Title,
			event.Entity,
		))
	}
	return identities
}
