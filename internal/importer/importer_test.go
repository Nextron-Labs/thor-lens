package importer

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

const auditTrailLine = `{"id":"file:C:\\Temp\\evil.exe","object":{"type":"file","path":"C:\\Temp\\evil.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:05:07.123456789Z"},"reasons":[{"signature":{"score":80}}],"references":null}`

const untimedAuditTrailLine = `{"id":"named-pipe:\\\\.\\pipe\\evil","object":{"type":"named pipe","pipe":"\\\\.\\pipe\\evil","module":"NamedPipe"},"timestamps":{},"reasons":[{"signature":{"score":75}}],"references":null}`

const flatThorLogLine = `{"log_version":"2","time":"2026-01-08T14:05:07Z","hostname":"HOST1","level":"Alert","module":"FileCheck","message":"Suspicious file","scanid":"scan-1","score":42,"file":{"path":"C:\\Temp\\evil.exe"}}`

const untimedThorLogLine = `{"log_version":"2","hostname":"HOST1","level":"Warning","module":"NamedPipe","message":"Suspicious named pipe","scanid":"scan-1","score":30,"pipe":"\\\\.\\pipe\\evil"}`

const v3ThorFindingLine = `{"type":"THOR finding","meta":{"time":"2026-01-08T14:05:07Z","hostname":"HOST1","level":"Alert","module":"Files","scan_id":"scan-1"},"message":"Suspicious file","score":90,"subject":{"type":"file","path":"C:\\Temp\\evil.exe"},"reasons":[{"signature":{"score":90}}]}`

func TestDetectFormat(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    LogFormat
	}{
		{
			name:    "audit trail JSONL",
			content: auditTrailLine + "\n",
			want:    FormatAuditTrail,
		},
		{
			name:    "flat THOR JSON log",
			content: flatThorLogLine + "\n",
			want:    FormatThorLog,
		},
		{
			name:    "v3 THOR JSON log",
			content: v3ThorFindingLine + "\n",
			want:    FormatThorLog,
		},
		{
			name:    "skips invalid preamble",
			content: "not json\n" + auditTrailLine + "\n",
			want:    FormatAuditTrail,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeLogFile(t, "input.jsonl", tt.content)
			got, err := DetectFormat(path)
			if err != nil {
				t.Fatalf("DetectFormat() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("DetectFormat() = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestDetectFormatGzip(t *testing.T) {
	path := writeGzipLogFile(t, "input.jsonl.gz", auditTrailLine+"\n")
	got, err := DetectFormat(path)
	if err != nil {
		t.Fatalf("DetectFormat() error = %v", err)
	}
	if got != FormatAuditTrail {
		t.Fatalf("DetectFormat() = %s, want %s", got, FormatAuditTrail)
	}
}

func TestRunImportsGzipLog(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := writeGzipLogFile(t, "input.jsonl.gz", auditTrailLine+"\n")

	result, err := Run(Config{
		LogPaths:  []string{logPath},
		CaseName:  "gzip",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.TimelineRows != 1 {
		t.Fatalf("TimelineRows = %d, want 1", result.TimelineRows)
	}
	if result.ParseErrors != 0 {
		t.Fatalf("ParseErrors = %d, want 0", result.ParseErrors)
	}
}

func TestDetectFormatUnsupportedJSONDocument(t *testing.T) {
	path := writeLogFile(t, "input.json", "["+auditTrailLine+"]")
	got, err := DetectFormat(path)
	if !errors.Is(err, ErrUnsupportedJSONDocument) {
		t.Fatalf("DetectFormat() error = %v, want ErrUnsupportedJSONDocument", err)
	}
	if got != FormatUnknown {
		t.Fatalf("DetectFormat() = %s, want %s", got, FormatUnknown)
	}
}

func TestProcessAuditTrailLine(t *testing.T) {
	events, err := processLine("case-a", auditTrailLine, types.NewRegistry())
	if err != nil {
		t.Fatalf("processLine() error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("processLine() produced %d events, want 1", len(events))
	}

	evt := events[0]
	wantTs := time.Date(2026, 1, 8, 14, 5, 7, 123456789, time.UTC)
	if !evt.Ts.Equal(wantTs) {
		t.Fatalf("event Ts = %s, want %s", evt.Ts, wantTs)
	}
	if evt.TsPrecision != "nanosecond" {
		t.Fatalf("TsPrecision = %q, want nanosecond", evt.TsPrecision)
	}
	if evt.ObjectType != "file" {
		t.Fatalf("ObjectType = %q, want file", evt.ObjectType)
	}
	if evt.TimeKind != "MODIFIED" {
		t.Fatalf("TimeKind = %q, want MODIFIED", evt.TimeKind)
	}
	if evt.Title != "evil.exe" {
		t.Fatalf("Title = %q, want evil.exe", evt.Title)
	}
	if evt.Entity != `C:\Temp\evil.exe` {
		t.Fatalf("Entity = %q, want C:\\Temp\\evil.exe", evt.Entity)
	}
	if evt.Score != 80 {
		t.Fatalf("Score = %d, want 80", evt.Score)
	}
	if evt.RawRecord != auditTrailLine {
		t.Fatalf("RawRecord did not preserve the complete audit trail line")
	}
}

func TestProcessAuditTrailLineUsesReasonsForEventlogEntity(t *testing.T) {
	line := `{"id":"eventlog:1","object":{"type":"eventlog entry","entry":{"Computer":"HOST-1","EventID":"4688","Provider_Name":"Microsoft-Windows-Security-Auditing"}},"timestamps":{"EVENT_TIME":"2026-08-03T18:52:12Z"},"reasons":[{"summary":"Sigma rule Suspicious Process","signature":{"score":70},"matched":[{"data":{"data":"\\cmd.exe","encoding":"plain"},"field":"/entry/NewProcessName"}]}],"references":null}`

	events, err := processLine("case-a", line, types.NewRegistry())
	if err != nil {
		t.Fatalf("processLine() error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("processLine() produced %d events, want 1", len(events))
	}
	if got, want := events[0].Entity, `Sigma rule Suspicious Process · \cmd.exe`; got != want {
		t.Fatalf("Entity = %q, want %q", got, want)
	}
}

func TestProcessAuditTrailLineUsesMatchesForRegistryValueEntity(t *testing.T) {
	line := `{"id":"registry:1","object":{"type":"registry value","key":"HKCU\\Software\\Run\\Updater","value":"powershell.exe -enc AAAA"},"timestamps":{"MODIFIED":"2026-08-03T18:52:12Z"},"reasons":[{"summary":"Suspicious Registry Value","signature":{"score":70},"matched":[{"data":"powershell.exe","field":"/value"},{"data":"-enc","field":"/value"}]}],"references":null}`

	events, err := processLine("case-a", line, types.NewRegistry())
	if err != nil {
		t.Fatalf("processLine() error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("processLine() produced %d events, want 1", len(events))
	}
	if got, want := events[0].Entity, `HKCU\Software\Run\Updater · powershell.exe · -enc`; got != want {
		t.Fatalf("Entity = %q, want %q", got, want)
	}
}

func TestProcessAuditTrailLineFallsBackToObjectTimestamps(t *testing.T) {
	line := `{"id":"process-start:rare","object":{"type":"process start","process":"C:\\Windows\\System32\\rare.exe","start_times":["2026-01-08T14:05:07.1234567Z","2026-01-08T14:06:07Z"]},"timestamps":{},"reasons":[{"signature":{"score":50}}],"references":null}`

	events, err := processLine("case-a", line, types.NewRegistry())
	if err != nil {
		t.Fatalf("processLine() error = %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("processLine() produced %d events, want 2", len(events))
	}
	for _, evt := range events {
		if evt.TimeKind != "START_TIMES" {
			t.Fatalf("TimeKind = %q, want START_TIMES", evt.TimeKind)
		}
		if evt.ObjectType != "process start" {
			t.Fatalf("ObjectType = %q, want process start", evt.ObjectType)
		}
		if evt.Score != 50 {
			t.Fatalf("Score = %d, want 50", evt.Score)
		}
	}
}

func TestProcessAuditTrailLineImportsUntimedRecord(t *testing.T) {
	events, err := processLine("case-a", untimedAuditTrailLine, types.NewRegistry())
	if err != nil {
		t.Fatalf("processLine() error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("processLine() produced %d events, want 1", len(events))
	}

	evt := events[0]
	if evt.TimeKind != timeline.UntimedTimeKind {
		t.Fatalf("TimeKind = %q, want %q", evt.TimeKind, timeline.UntimedTimeKind)
	}
	if evt.TsPrecision != timeline.UntimedTsPrecision {
		t.Fatalf("TsPrecision = %q, want %q", evt.TsPrecision, timeline.UntimedTsPrecision)
	}
	if !evt.Ts.Equal(timeline.UntimedTimestamp()) {
		t.Fatalf("Ts = %s, want %s", evt.Ts, timeline.UntimedTimestamp())
	}
	if evt.ObjectType != "named pipe" {
		t.Fatalf("ObjectType = %q, want named pipe", evt.ObjectType)
	}
	if evt.Entity != `\\.\pipe\evil` {
		t.Fatalf("Entity = %q, want named pipe value", evt.Entity)
	}
	if evt.Score != 75 {
		t.Fatalf("Score = %d, want 75", evt.Score)
	}
}

func TestProcessFlatThorLogLine(t *testing.T) {
	events, err := processThorLogLine("case-a", flatThorLogLine)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("processThorLogLine() produced %d events, want 1", len(events))
	}

	evt := events[0]
	if evt.TimeKind != "LOGGED" {
		t.Fatalf("TimeKind = %q, want LOGGED", evt.TimeKind)
	}
	if evt.ObjectType != "FileCheck" {
		t.Fatalf("ObjectType = %q, want FileCheck", evt.ObjectType)
	}
	if evt.Hostname != "HOST1" {
		t.Fatalf("Hostname = %q, want HOST1", evt.Hostname)
	}
	if evt.Level != "Alert" {
		t.Fatalf("Level = %q, want Alert", evt.Level)
	}
	if evt.Score != 42 {
		t.Fatalf("Score = %d, want 42", evt.Score)
	}
	if evt.Entity != `C:\Temp\evil.exe` {
		t.Fatalf("Entity = %q, want C:\\Temp\\evil.exe", evt.Entity)
	}
}

func TestProcessFlatThorLogLineImportsUntimedRecord(t *testing.T) {
	events, err := processThorLogLine("case-a", untimedThorLogLine)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("processThorLogLine() produced %d events, want 1", len(events))
	}

	evt := events[0]
	if evt.TimeKind != timeline.UntimedTimeKind {
		t.Fatalf("TimeKind = %q, want %q", evt.TimeKind, timeline.UntimedTimeKind)
	}
	if evt.TsPrecision != timeline.UntimedTsPrecision {
		t.Fatalf("TsPrecision = %q, want %q", evt.TsPrecision, timeline.UntimedTsPrecision)
	}
	if !evt.Ts.Equal(timeline.UntimedTimestamp()) {
		t.Fatalf("Ts = %s, want %s", evt.Ts, timeline.UntimedTimestamp())
	}
	if evt.ObjectType != "NamedPipe" {
		t.Fatalf("ObjectType = %q, want NamedPipe", evt.ObjectType)
	}
}

func TestProcessV3ThorFindingLine(t *testing.T) {
	events, err := processThorLogLine("case-a", v3ThorFindingLine)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("processThorLogLine() produced %d events, want 1", len(events))
	}

	evt := events[0]
	if evt.ObjectType != "file" {
		t.Fatalf("ObjectType = %q, want file", evt.ObjectType)
	}
	if evt.Hostname != "HOST1" {
		t.Fatalf("Hostname = %q, want HOST1", evt.Hostname)
	}
	if evt.Level != "Alert" {
		t.Fatalf("Level = %q, want Alert", evt.Level)
	}
	if evt.Entity != `C:\Temp\evil.exe` {
		t.Fatalf("Entity = %q, want C:\\Temp\\evil.exe", evt.Entity)
	}
	if evt.RawObject != `{"type":"file","path":"C:\\Temp\\evil.exe"}` {
		t.Fatalf("RawObject = %q, want v3 subject JSON", evt.RawObject)
	}
	if evt.RawRecord != v3ThorFindingLine {
		t.Fatalf("RawRecord did not preserve the complete THOR v3 line")
	}
}

func TestParserErrors(t *testing.T) {
	if _, err := processLine("case-a", "{", types.NewRegistry()); err == nil {
		t.Fatal("processLine() error = nil, want malformed JSON error")
	}
	if _, err := processThorLogLine("case-a", "{"); err == nil {
		t.Fatal("processThorLogLine() error = nil, want malformed JSON error")
	}
}

func TestRunPreservesFilesWithUnknownFormat(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "input.log")
	if err := os.WriteFile(logPath, []byte("not json\nalso not json\n"), 0644); err != nil {
		t.Fatalf("write unsupported log: %v", err)
	}

	result, err := Run(Config{
		LogPaths:  []string{logPath},
		CaseName:  "unsupported",
		CaseDir:   filepath.Join(dir, "case"),
		EventsDir: filepath.Join(dir, "case", "events"),
		Workers:   1,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.InputLines != 2 || result.FallbackLines != 2 || result.TimelineRows != 2 {
		t.Fatalf(
			"result lines=%d fallback=%d events=%d, want 2, 2, 2",
			result.InputLines,
			result.FallbackLines,
			result.TimelineRows,
		)
	}
}

func TestRunPreservesUnknownFilesAlongsideSupportedInputs(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	supportedPath := filepath.Join(dir, "supported.jsonl")
	unsupportedPath := filepath.Join(dir, "unsupported.jsonl")
	if err := os.WriteFile(supportedPath, []byte(auditTrailLine+"\n"), 0644); err != nil {
		t.Fatalf("write supported log: %v", err)
	}
	if err := os.WriteFile(unsupportedPath, []byte("not json\n"), 0644); err != nil {
		t.Fatalf("write unsupported log: %v", err)
	}

	result, err := Run(Config{
		LogPaths:  []string{supportedPath, unsupportedPath},
		CaseName:  "with-skipped",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(result.SkippedFiles) != 0 {
		t.Fatalf("SkippedFiles length = %d, want 0", len(result.SkippedFiles))
	}
	if result.NormalizedLines != 1 || result.FallbackLines != 1 {
		t.Fatalf("line accounting normalized=%d fallback=%d, want 1 and 1", result.NormalizedLines, result.FallbackLines)
	}

	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatalf("LoadCaseMeta() error = %v", err)
	}
	if len(meta.SkippedFiles) != 0 {
		t.Fatalf("meta SkippedFiles length = %d, want 0", len(meta.SkippedFiles))
	}
}

func TestRunRecordsParseErrors(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "input.jsonl")
	content := auditTrailLine + "\n" + `{"id":"broken","object":` + "\n"
	if err := os.WriteFile(logPath, []byte(content), 0644); err != nil {
		t.Fatalf("write mixed log: %v", err)
	}

	result, err := Run(Config{
		LogPaths:  []string{logPath},
		CaseName:  "with-errors",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.TimelineRows != 2 {
		t.Fatalf("TimelineRows = %d, want 2", result.TimelineRows)
	}
	if result.ParseErrors != 1 {
		t.Fatalf("ParseErrors = %d, want 1", result.ParseErrors)
	}
	if result.NormalizedLines != 1 || result.FallbackLines != 1 {
		t.Fatalf(
			"line accounting normalized=%d fallback=%d, want 1 and 1",
			result.NormalizedLines,
			result.FallbackLines,
		)
	}
	if result.Diagnostics != 1 {
		t.Fatalf("Diagnostics = %d, want 1", result.Diagnostics)
	}
	if result.ParseErrorReport != importDiagnosticReportName {
		t.Fatalf("ParseErrorReport = %q, want %q", result.ParseErrorReport, importDiagnosticReportName)
	}

	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatalf("LoadCaseMeta() error = %v", err)
	}
	if meta.ParseErrors != 1 {
		t.Fatalf("meta ParseErrors = %d, want 1", meta.ParseErrors)
	}
	if meta.FallbackLines != 1 || meta.NormalizedLines != 1 {
		t.Fatalf("meta line accounting normalized=%d fallback=%d, want 1 and 1", meta.NormalizedLines, meta.FallbackLines)
	}
	if meta.ParseErrorReport != importDiagnosticReportName {
		t.Fatalf("meta ParseErrorReport = %q, want %q", meta.ParseErrorReport, importDiagnosticReportName)
	}

	reportPath := filepath.Join(caseDir, importDiagnosticReportName)
	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("read parse error report: %v", err)
	}
	var record ParseErrorRecord
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatalf("decode parse error report: %v", err)
	}
	if record.Line != 2 {
		t.Fatalf("parse error line = %d, want 2", record.Line)
	}
	if record.Format != FormatAuditTrail.String() {
		t.Fatalf("parse error format = %q, want %q", record.Format, FormatAuditTrail.String())
	}
	if record.Error == "" {
		t.Fatal("parse error message is empty")
	}
	if !record.Preserved || !record.Fallback {
		t.Fatalf("diagnostic preserved=%t fallback=%t, want true and true", record.Preserved, record.Fallback)
	}
	if record.EventID == "" {
		t.Fatal("diagnostic event_id is empty")
	}
	if !strings.Contains(record.RawLine, "broken") {
		t.Fatalf("raw line = %q, want dropped input line", record.RawLine)
	}
	if record.RawSHA256 == "" {
		t.Fatal("raw_sha256 is empty")
	}

	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("open imported case: %v", err)
	}
	defer engine.Close()
	searchResult, err := engine.GetEvents(storage.EventsFilter{
		Search:     "broken",
		ObjectType: unparsedObjectType,
		Limit:      10,
	})
	if err != nil {
		t.Fatalf("search fallback event: %v", err)
	}
	if len(searchResult.Events) != 1 {
		t.Fatalf("search fallback events = %d, want 1", len(searchResult.Events))
	}
}

func TestRunImportsUntimedRecordsWithoutExtendingCaseRange(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "input.jsonl")
	content := auditTrailLine + "\n" + untimedAuditTrailLine + "\n"
	if err := os.WriteFile(logPath, []byte(content), 0644); err != nil {
		t.Fatalf("write mixed log: %v", err)
	}

	result, err := Run(Config{
		LogPaths:  []string{logPath},
		CaseName:  "with-untimed",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.TimelineRows != 2 {
		t.Fatalf("TimelineRows = %d, want 2", result.TimelineRows)
	}
	if result.UntimedRows != 1 {
		t.Fatalf("UntimedRows = %d, want 1", result.UntimedRows)
	}
	if result.ParseErrors != 0 {
		t.Fatalf("ParseErrors = %d, want 0", result.ParseErrors)
	}

	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatalf("LoadCaseMeta() error = %v", err)
	}
	if meta.UntimedRows != 1 {
		t.Fatalf("meta UntimedRows = %d, want 1", meta.UntimedRows)
	}
	wantTs := time.Date(2026, 1, 8, 14, 5, 7, 123456789, time.UTC)
	if meta.MinTs == nil || !meta.MinTs.Equal(wantTs) {
		t.Fatalf("meta MinTs = %v, want %s", meta.MinTs, wantTs)
	}
	if meta.MaxTs == nil || !meta.MaxTs.Equal(wantTs) {
		t.Fatalf("meta MaxTs = %v, want %s", meta.MaxTs, wantTs)
	}
}

func writeLogFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write log file: %v", err)
	}
	return path
}

func writeGzipLogFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create gzip log file: %v", err)
	}
	gz := gzip.NewWriter(file)
	if _, err := gz.Write([]byte(content)); err != nil {
		file.Close()
		t.Fatalf("write gzip log file: %v", err)
	}
	if err := gz.Close(); err != nil {
		file.Close()
		t.Fatalf("close gzip writer: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close gzip log file: %v", err)
	}
	return path
}
