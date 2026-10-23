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

const v3ThorAssessmentLine = `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-01-08T14:05:07Z","hostname":"HOST1","level":"Notice","module":"SHIMCache","scan_id":"scan-1"},"message":"Shim cache assessment","score":50,"subject":{"type":"shim cache entry","path":"C:\\Temp\\example.exe"},"reasons":[{"signature":{"score":50}}]}`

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

func TestAuditTrailAndStandardLogShareEntityForKindWithoutHandler(t *testing.T) {
	auditLine := `{"id":"mutex:1","object":{"type":"mutex","mutex":"\\BaseNamedObjects\\SM0:2684:120:WilError_03"},"timestamps":{},"reasons":null,"references":null}`
	standardLine := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-24T10:00:00Z","hostname":"HOST1","level":"Info","module":"Mutex","scan_id":"scan-1"},"message":"mutex found","score":0,"subject":{"type":"mutex","mutex":"\\BaseNamedObjects\\SM0:2684:120:WilError_03"},"reasons":null}`
	want := `\BaseNamedObjects\SM0:2684:120:WilError_03`

	auditEvents, err := processLine("case-a", auditLine, types.NewRegistry())
	if err != nil {
		t.Fatalf("processLine() error = %v", err)
	}
	standardEvents, err := processThorLogLine("case-a", standardLine)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(auditEvents) != 1 || len(standardEvents) != 1 {
		t.Fatalf("events = %d audit, %d standard, want 1 each", len(auditEvents), len(standardEvents))
	}
	if got := auditEvents[0].Entity; got != want {
		t.Fatalf("audit-trail Entity = %q, want %q", got, want)
	}
	if got := standardEvents[0].Entity; got != want {
		t.Fatalf("standard-log Entity = %q, want %q", got, want)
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

func TestProcessV3ThorAssessmentUsesSubjectType(t *testing.T) {
	events, err := processThorLogLine("case-a", v3ThorAssessmentLine)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("processThorLogLine() produced %d events, want 1", len(events))
	}

	evt := events[0]
	if evt.ObjectType != "shim cache entry" {
		t.Fatalf("ObjectType = %q, want shim cache entry", evt.ObjectType)
	}
	if evt.Hostname != "HOST1" {
		t.Fatalf("Hostname = %q, want HOST1", evt.Hostname)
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
	var record ImportDiagnosticRecord
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatalf("decode parse error report: %v", err)
	}
	if record.Line != 2 {
		t.Fatalf("parse error line = %d, want 2", record.Line)
	}
	if record.SourceFile != filepath.Base(logPath) {
		t.Fatalf("parse error source_file = %q, want logical source name %q", record.SourceFile, filepath.Base(logPath))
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
	if result.SourceRecords != 2 || result.TimelineTimedRows != 1 || result.ObservationOnlyRows != 0 || result.FullyUntimedRows != 1 {
		t.Fatalf(
			"semantic counts source=%d timed=%d observation-only=%d fully-untimed=%d, want 2/1/0/1",
			result.SourceRecords, result.TimelineTimedRows, result.ObservationOnlyRows, result.FullyUntimedRows,
		)
	}
	if result.SourceObjectTypeCounts["file"] != 1 || result.SourceObjectTypeCounts["named pipe"] != 1 {
		t.Fatalf("source object type counts = %#v, want one file and one named pipe", result.SourceObjectTypeCounts)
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
	if meta.SourceRecords != 2 || meta.TimelineTimedRows != 1 || meta.ObservationOnlyRows != 0 || meta.FullyUntimedRows != 1 {
		t.Fatalf("meta semantic counts = %#v, want source/timed/observation/fully 2/1/0/1", meta)
	}
	if meta.SourceObjectTypeCounts["file"] != 1 || meta.SourceObjectTypeCounts["named pipe"] != 1 {
		t.Fatalf("meta source object type counts = %#v", meta.SourceObjectTypeCounts)
	}
	wantTs := time.Date(2026, 1, 8, 14, 5, 7, 123456789, time.UTC)
	if meta.MinTs == nil || !meta.MinTs.Equal(wantTs) {
		t.Fatalf("meta MinTs = %v, want %s", meta.MinTs, wantTs)
	}
	if meta.MaxTs == nil || !meta.MaxTs.Equal(wantTs) {
		t.Fatalf("meta MaxTs = %v, want %s", meta.MaxTs, wantTs)
	}
}

func TestRunSeparatesObservationOnlyMessagesFromFullyUntimedAssessments(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "standard-v3.jsonl")
	message := `{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:41:33Z","hostname":"HOST1","level":"Info","module":"Startup","scan_id":"scan-1"},"message":"THOR started","fields":{}}`
	timedAssessment := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:34Z","hostname":"HOST1","level":"Info","module":"FileScan","scan_id":"scan-1"},"message":"File assessment","score":0,"subject":{"type":"file","path":"C:\\Temp\\timed.exe","file_times":{"modified":"2026-08-21T09:00:00Z"}},"reasons":[]}`
	if err := os.WriteFile(logPath, []byte(v3ThorAssessmentLine+"\n"+timedAssessment+"\n"+message+"\n"), 0644); err != nil {
		t.Fatalf("write v3 log: %v", err)
	}
	result, err := Run(Config{
		LogPaths: []string{logPath}, CaseName: "semantic-v3", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.SourceRecords != 3 || result.TimelineRows != 3 || result.TimelineTimedRows != 1 ||
		result.ObservationOnlyRows != 1 || result.FullyUntimedRows != 1 || result.UntimedRows != 2 {
		t.Fatalf("semantic result counts = %#v, want source/events/timed/observation/fully/untimed 3/3/1/1/1/2", result)
	}
	if result.TimeBasisCounts[timeline.TimeBasisNone] != 2 || result.TimeBasisCounts[timeline.TimeBasisArtifact] != 1 ||
		result.RecordKindCounts["assessment"] != 2 || result.RecordKindCounts["message"] != 1 {
		t.Fatalf("semantic dimension counts: time basis=%#v record kind=%#v", result.TimeBasisCounts, result.RecordKindCounts)
	}
	if result.AssessmentSourceRecords != 2 || result.TimedAssessmentRecords != 1 || result.DetectionBearingSourceRecords != 1 {
		t.Fatalf("assessment coverage counts = %d/%d/%d, want 2/1/1", result.AssessmentSourceRecords, result.TimedAssessmentRecords, result.DetectionBearingSourceRecords)
	}
	if len(result.FileResults) != 1 || result.FileResults[0].AssessmentSourceRecords != 2 ||
		result.FileResults[0].TimedAssessmentRecords != 1 || result.FileResults[0].DetectionBearingSourceRecords != 1 {
		t.Fatalf("per-file assessment coverage = %#v, want 2/1/1", result.FileResults)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatalf("LoadCaseMeta() error = %v", err)
	}
	if meta.ObservationOnlyRows != 1 || meta.FullyUntimedRows != 1 || meta.TimeBasisCounts[timeline.TimeBasisNone] != 2 ||
		meta.AssessmentSourceRecords != 2 || meta.TimedAssessmentRecords != 1 || meta.DetectionBearingSourceRecords != 1 {
		t.Fatalf("semantic metadata = %#v", meta)
	}
}

func TestRunNormalizesOutOfRangeAssessmentBeforeIDsAndMetadata(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "standard-v3-out-of-range.jsonl")
	line := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2300-01-02T00:00:00Z","hostname":"HOST1","level":"Notice","module":"FileScan","scan_id":"scan-1"},"message":"Future-dated file assessment","score":0,"subject":{"type":"file","path":"C:\\Temp\\future.exe","file_times":{"modified":"2300-01-01T00:00:00Z"}},"reasons":[]}`
	if err := os.WriteFile(logPath, []byte(line+"\n"), 0644); err != nil {
		t.Fatalf("write out-of-range v3 log: %v", err)
	}

	result, err := Run(Config{
		LogPaths: []string{logPath}, CaseName: "out-of-range-v3", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.SourceRecords != 1 || result.TimelineRows != 1 || result.UntimedRows != 1 ||
		result.TimelineTimedRows != 0 || result.ObservationOnlyRows != 0 || result.FullyUntimedRows != 1 {
		t.Fatalf("out-of-range result counts = %#v", result)
	}
	if result.AssessmentSourceRecords != 1 || result.TimedAssessmentRecords != 0 ||
		result.TimeBasisCounts[timeline.TimeBasisNone] != 1 || result.TimeBasisCounts[timeline.TimeBasisArtifact] != 0 {
		t.Fatalf("out-of-range assessment coverage/time basis = %#v", result)
	}
	if len(result.FileResults) != 1 || result.FileResults[0].UntimedRows != 1 ||
		result.FileResults[0].FullyUntimedRows != 1 || result.FileResults[0].TimedAssessmentRecords != 0 {
		t.Fatalf("out-of-range per-file counts = %#v", result.FileResults)
	}

	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatalf("LoadCaseMeta() error = %v", err)
	}
	if meta.MinTs != nil || meta.MaxTs != nil || meta.UntimedRows != 1 || meta.TimelineTimedRows != 0 ||
		meta.FullyUntimedRows != 1 || meta.TimedAssessmentRecords != 0 ||
		meta.TimeBasisCounts[timeline.TimeBasisNone] != 1 || meta.TimeBasisCounts[timeline.TimeBasisArtifact] != 0 {
		t.Fatalf("out-of-range metadata = %#v", meta)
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
		t.Fatalf("stored events = %#v, want one", events.Events)
	}
	stored := events.Events[0]
	if stored.TimeKind != storage.InvalidOutOfRangeTimeKind || stored.TsPrecision != timeline.UntimedTsPrecision ||
		stored.TimeBasis != timeline.TimeBasisNone || stored.RecordKind != "assessment" || stored.ObservedAt != nil {
		t.Fatalf("stored out-of-range semantics = %#v", stored)
	}
	detail, err := engine.GetEventDetail(stored.EventID)
	if err != nil {
		t.Fatalf("GetEventDetail() error = %v", err)
	}
	if !strings.Contains(detail.RawRecord, "2300-01-01T00:00:00Z") || !strings.Contains(detail.RawRecord, "2300-01-02T00:00:00Z") {
		t.Fatalf("raw source timestamps were not retained: %s", detail.RawRecord)
	}
}

func TestHasNonEmptyReasonsUsesJSONStructure(t *testing.T) {
	tests := []struct {
		raw  string
		want bool
	}{
		{raw: "", want: false},
		{raw: "null", want: false},
		{raw: " [ ] ", want: false},
		{raw: `{}`, want: false},
		{raw: `[{"signature":{}}]`, want: true},
		{raw: `{"signature":{}}`, want: true},
		{raw: `"reason"`, want: false},
		{raw: `[{`, want: false},
	}
	for _, test := range tests {
		if got := hasNonEmptyReasons(test.raw); got != test.want {
			t.Errorf("hasNonEmptyReasons(%q) = %t, want %t", test.raw, got, test.want)
		}
	}
}

// Golden pairs from one THOR 11 scan that wrote both an audit trail and a
// standard JSON log v3: the reason scores of the audit record, in record
// order, and the score THOR logged for the same object. The standard log
// shows at most two reasons ("Limited to 2 reasons"), so its own reason list
// cannot reproduce scores such as the 8-reason entry below.
func TestCalculateScoreMatchesThorScoreForCompleteReasonLists(t *testing.T) {
	for _, test := range []struct {
		scores []float64
		want   int
	}{
		{scores: []float64{50}, want: 50},
		{scores: []float64{30, 20}, want: 37},
		{scores: []float64{55, 55}, want: 67},
		{scores: []float64{60, 60}, want: 72},
		{scores: []float64{65, 60}, want: 76},
		{scores: []float64{70, 70}, want: 81},
		{scores: []float64{85, 60}, want: 90},
		{scores: []float64{60, 35, 30}, want: 69},
		{scores: []float64{70, 70, 70}, want: 84},
		{scores: []float64{85, 70, 70}, want: 92},
		{scores: []float64{65, 65, 60, 50}, want: 81},
		{scores: []float64{80, 75, 65, 65, 60}, want: 91},
		{scores: []float64{70, 70, 70, 65, 60, 60, 60, 20}, want: 86},
		{scores: []float64{70, 65, 65, 65, 65, 65, 65, 65, 65, 65}, want: 86},
		{scores: []float64{70, 70, 70, 70, 70, 70, 70, 70, 70, 70, 70, 70, 65, 65, 65}, want: 87},
		{scores: []float64{90, 75, 75, 75, 70, 70, 70, 70, 70, 70, 70, 70, 70, 70, 70, 70, 65, 65, 65, 60, 55, 50}, want: 96},
		{scores: []float64{75, 75, 70, 70, 70, 70, 70, 70, 70, 70, 70, 70, 70, 70, 65, 65, 65, 65, 65, 65, 65, 65, 65, 65, 65, 65, 60, 60, 60, 60, 60, 60, 60, 60, 60, 60, 50}, want: 89},
	} {
		reasons := make([]Reason, 0, len(test.scores))
		for _, score := range test.scores {
			reasons = append(reasons, Reason{Type: "reason", Signature: Signature{Score: score}})
		}
		raw, err := json.Marshal(reasons)
		if err != nil {
			t.Fatal(err)
		}
		if got := calculateScore(raw); got != test.want {
			t.Errorf("calculateScore(%v) = %d, want THOR's %d", test.scores, got, test.want)
		}
	}

	// THOR's rule for negative (false-positive filter) reason scores is not
	// documented, so the derived score leaves them out (see README).
	if got := calculateScore(json.RawMessage(`[{"signature":{"score":75}},{"signature":{"score":-30}},{"signature":{"score":0}}]`)); got != 75 {
		t.Fatalf("calculateScore with a negative reason = %d, want 75", got)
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
