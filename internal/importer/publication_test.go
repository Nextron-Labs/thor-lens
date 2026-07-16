package importer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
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

	_, err := Run(Config{
		LogPaths:  []string{logPath},
		CaseName:  "invalid-workers",
		CaseDir:   filepath.Join(dir, "case"),
		EventsDir: filepath.Join(dir, "case", "events"),
		Workers:   0,
	})
	if err == nil || !strings.Contains(err.Error(), "workers must be at least 1") {
		t.Fatalf("Run() error = %v, want worker validation error", err)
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
	if err := os.MkdirAll(caseDir, 0755); err != nil {
		t.Fatalf("create existing case: %v", err)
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
		t.Fatalf("old case sentinel remains after replacement: %v", err)
	}
	if _, err := timeline.LoadCaseMeta(caseDir); err != nil {
		t.Fatalf("load replacement metadata: %v", err)
	}
}

func TestRunPreservesUnsupportedJSONDocument(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "input.json")
	if err := os.WriteFile(logPath, []byte("["+auditTrailLine+"]\n"), 0644); err != nil {
		t.Fatalf("write JSON document fixture: %v", err)
	}

	result, err := Run(Config{
		LogPaths:  []string{logPath},
		CaseName:  "json-document",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.InputLines != 1 || result.FallbackLines != 1 || result.TimelineRows != 1 {
		t.Fatalf(
			"result lines=%d fallback=%d events=%d, want 1, 1, 1",
			result.InputLines,
			result.FallbackLines,
			result.TimelineRows,
		)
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
