package importer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The accounting fixtures are two inputs, a THOR log and a legacy audit trail,
// whose per-file and combined counters are pairwise different wherever the
// accounting identities allow it (InputLines always equals SourceRecords and
// FallbackLines always equals ParseErrors). A counter that lands in the wrong
// field, at the wrong level or in the wrong progress snapshot therefore
// changes at least one assertion built on them.
const (
	accountingMultiTimeAssessment = `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:34Z","hostname":"HOST1","level":"Info","module":"FileScan","scan_id":"scan-1"},"message":"File assessment","score":40,"subject":{"type":"file","path":"C:\\Temp\\multi.exe","file_times":{"modified":"2026-08-21T09:00:00Z","created":"2026-08-20T09:00:00Z"}},"reasons":[{"signature":{"score":40}}]}`
	accountingLogLine             = `{"id":"cbs-line","object":{"type":"log line","line_index":1,"line":"2026-07-20 11:41:18, Info CBS Starting TrustedInstaller initialization."},"timestamps":{},"reasons":null,"references":[{"target_id":"File:/mnt/Windows/Logs/CBS/CBS.log","relation_name":"origin"}]}`
	accountingTwoTimestamps       = `{"id":"file:C:\\Temp\\two.exe","object":{"type":"file","path":"C:\\Temp\\two.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:05:07Z","CREATED":"2026-01-07T10:00:00Z"},"reasons":[{"signature":{"score":80}}],"references":null}`
	accountingBrokenAuditLine     = `{"id":"broken","object":`
)

// accountingThorLogLines holds 15 lines: 4 untimed assessments with reasons,
// 2 timed assessments without, 1 observation-only message, 1 timed flat line,
// 2 flat lines with an invalid time, 3 unparsable lines and 2 assessments
// that expand into two timeline rows each. The first timed line is neither
// the earliest nor the latest, so the case time range depends on every line.
func accountingThorLogLines() []string {
	invalidTime := strings.Replace(flatThorLogLine, "2026-01-08T14:05:07Z", "not-a-time", 1)
	return []string{
		flatThorLogLine, v3ThorAssessmentLine, liveTimedAssessment, liveMessage, invalidTime,
		"not json", accountingMultiTimeAssessment, v3ThorAssessmentLine, liveTimedAssessment, invalidTime,
		v3ThorAssessmentLine, "not json", accountingMultiTimeAssessment, v3ThorAssessmentLine, "not json",
	}
}

// accountingAuditTrailLines holds 12 legacy audit lines: 2 timed, 2 untimed,
// 2 with an extracted log-line time, 1 with two timestamps, 1 with an invalid
// timestamp and 4 unparsable ones.
func accountingAuditTrailLines() []string {
	invalidTime := strings.Replace(auditTrailLine, "2026-01-08T14:05:07.123456789Z", "not-a-time", 1)
	return []string{
		auditTrailLine, untimedAuditTrailLine, accountingLogLine, accountingTwoTimestamps,
		accountingBrokenAuditLine, invalidTime, auditTrailLine, untimedAuditTrailLine,
		accountingLogLine, accountingBrokenAuditLine, accountingBrokenAuditLine, accountingBrokenAuditLine,
	}
}

type accountingFixture struct {
	paths []string
	sizes []int64
}

// writeAccountingFixture writes the THOR log as input one and the audit trail
// as input two below dir.
func writeAccountingFixture(t *testing.T, dir string) accountingFixture {
	t.Helper()
	fixture := accountingFixture{}
	for _, input := range []struct {
		name  string
		lines []string
	}{
		{"one.jsonl", accountingThorLogLines()},
		{"two.jsonl", accountingAuditTrailLines()},
	} {
		path := filepath.Join(dir, input.name)
		content := strings.Join(input.lines, "\n") + "\n"
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatalf("write accounting fixture %s: %v", input.name, err)
		}
		fixture.paths = append(fixture.paths, path)
		fixture.sizes = append(fixture.sizes, int64(len(content)))
	}
	return fixture
}

func TestRunAccountsEveryCounterPerFileAndInTotal(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	fixture := writeAccountingFixture(t, dir)

	result, err := Run(Config{
		LogPaths: fixture.paths, CaseName: "accounting", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1, LogTimezone: "UTC",
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	wantFiles := []string{
		`{"Path":"one.jsonl","Format":2,"InputLines":15,"InputBytes":3456,"NormalizedLines":12,"FallbackLines":3,"TimelineRows":17,"UntimedRows":10,"SourceRecords":15,"TimelineTimedRows":7,"ObservationOnlyRows":1,"FullyUntimedRows":9,"AssessmentSourceRecords":8,"TimedAssessmentRecords":4,"DetectionBearingSourceRecords":6,"ExtractedLogTimes":0,"ParseErrors":3,"TimestampErrors":2,"Diagnostics":5,"ParseErrorReport":"import_diagnostics.jsonl"}`,
		`{"Path":"two.jsonl","Format":1,"InputLines":12,"InputBytes":1819,"NormalizedLines":8,"FallbackLines":4,"TimelineRows":13,"UntimedRows":7,"SourceRecords":12,"TimelineTimedRows":6,"ObservationOnlyRows":0,"FullyUntimedRows":7,"AssessmentSourceRecords":0,"TimedAssessmentRecords":0,"DetectionBearingSourceRecords":0,"ExtractedLogTimes":2,"ParseErrors":4,"TimestampErrors":1,"Diagnostics":5,"ParseErrorReport":"import_diagnostics.jsonl"}`,
	}
	if len(result.FileResults) != len(wantFiles) {
		t.Fatalf("FileResults = %d, want %d", len(result.FileResults), len(wantFiles))
	}
	for index := range result.FileResults {
		if result.FileResults[index].Path != fixture.paths[index] {
			t.Fatalf("FileResults[%d].Path = %q, want %q", index, result.FileResults[index].Path, fixture.paths[index])
		}
		// The path is the only temp-dir dependent value.
		result.FileResults[index].Path = filepath.Base(result.FileResults[index].Path)
		assertJSON(t, fmt.Sprintf("FileResults[%d]", index), result.FileResults[index], wantFiles[index])
	}
	wantResult := `{"InputLines":27,"InputBytes":5275,"NormalizedLines":20,"FallbackLines":7,"TimelineRows":30,"UntimedRows":17,"SourceRecords":27,"TimelineTimedRows":13,"ObservationOnlyRows":1,"FullyUntimedRows":16,"AssessmentSourceRecords":8,"TimedAssessmentRecords":4,"DetectionBearingSourceRecords":6,"SourceObjectTypeCounts":{"FileCheck":3,"file":8,"log line":2,"message":1,"named pipe":2,"shim cache entry":4,"unparsed record":7},"TimeBasisCounts":{"artifact":6,"none":14,"occurrence":1},"RecordKindCounts":{"assessment":10,"diagnostic":7,"log":3,"message":1},"ExtractedLogTimes":2,"ParseErrors":7,"TimestampErrors":3,"Diagnostics":10,"ParseErrorReport":"import_diagnostics.jsonl","SkippedFiles":null,"FileResults":[` +
		wantFiles[0] + `,` + wantFiles[1] + `]}`
	assertJSON(t, "Result", result, wantResult)

	data, err := os.ReadFile(filepath.Join(caseDir, "meta.json"))
	if err != nil {
		t.Fatalf("read meta.json: %v", err)
	}
	var meta map[string]json.RawMessage
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatalf("decode meta.json: %v", err)
	}
	wantMeta := map[string]string{
		"input_lines":                      "27",
		"input_bytes":                      "5275",
		"normalized_lines":                 "20",
		"fallback_lines":                   "7",
		"parse_errors":                     "7",
		"timestamp_errors":                 "3",
		"import_diagnostics":               "10",
		"parse_error_report":               `"import_diagnostics.jsonl"`,
		"timeline_rows":                    "30",
		"untimed_rows":                     "17",
		"source_records":                   "27",
		"timeline_timed_rows":              "13",
		"observation_only_rows":            "1",
		"fully_untimed_rows":               "16",
		"assessment_source_records":        "8",
		"timed_assessment_records":         "4",
		"detection_bearing_source_records": "6",
		"extracted_log_times":              "2",
		"object_type_counts":               `{"FileCheck":3,"file":11,"log line":2,"message":1,"named pipe":2,"shim cache entry":4,"unparsed record":7}`,
		"source_object_type_counts":        `{"FileCheck":3,"file":8,"log line":2,"message":1,"named pipe":2,"shim cache entry":4,"unparsed record":7}`,
		"time_basis_counts":                `{"artifact":6,"none":14,"occurrence":1}`,
		"record_kind_counts":               `{"assessment":10,"diagnostic":7,"log":3,"message":1}`,
		"min_ts":                           `"2026-01-07T10:00:00Z"`,
		"max_ts":                           `"2026-08-21T09:00:00Z"`,
	}
	for key, want := range wantMeta {
		got := compactJSON(t, meta[key])
		if got != want {
			t.Errorf("meta.json %s = %s, want %s", key, got, want)
		}
	}
}

// Result and FileResult are encoded into live batch metadata, state.json and
// the case summary. Their key set, key order and value placement must not
// change when their counters are restructured; see also
// TestLiveBatchMetadataEncodingMatchesPersistedBatches.
func TestResultAndFileResultJSONFieldOrderIsStable(t *testing.T) {
	const fileResult = `{"Path":"one.jsonl","Format":2,"InputLines":101,"InputBytes":102,"NormalizedLines":103,"FallbackLines":104,"TimelineRows":105,"UntimedRows":106,"SourceRecords":107,"TimelineTimedRows":108,"ObservationOnlyRows":109,"FullyUntimedRows":110,"AssessmentSourceRecords":111,"TimedAssessmentRecords":112,"DetectionBearingSourceRecords":113,"ExtractedLogTimes":114,"ParseErrors":115,"TimestampErrors":116,"Diagnostics":117,"ParseErrorReport":"import_diagnostics.jsonl"}`
	const result = `{"InputLines":1,"InputBytes":2,"NormalizedLines":3,"FallbackLines":4,"TimelineRows":5,"UntimedRows":6,"SourceRecords":7,"TimelineTimedRows":8,"ObservationOnlyRows":9,"FullyUntimedRows":10,"AssessmentSourceRecords":11,"TimedAssessmentRecords":12,"DetectionBearingSourceRecords":13,"SourceObjectTypeCounts":{"file":18},"TimeBasisCounts":{"artifact":19},"RecordKindCounts":{"assessment":20},"ExtractedLogTimes":14,"ParseErrors":15,"TimestampErrors":16,"Diagnostics":17,"ParseErrorReport":"import_diagnostics.jsonl","SkippedFiles":["skipped.jsonl"],"FileResults":[` + fileResult + `]}`

	var decodedFile FileResult
	if err := json.Unmarshal([]byte(fileResult), &decodedFile); err != nil {
		t.Fatalf("decode FileResult: %v", err)
	}
	assertJSON(t, "FileResult", decodedFile, fileResult)
	assertJSON(t, "*FileResult", &decodedFile, fileResult)

	var decoded Result
	if err := json.Unmarshal([]byte(result), &decoded); err != nil {
		t.Fatalf("decode Result: %v", err)
	}
	assertJSON(t, "Result", decoded, result)
	assertJSON(t, "*Result", &decoded, result)
	if decoded.Diagnostics != 17 || decoded.ExtractedLogTimes != 14 || decoded.InputLines != 1 ||
		decoded.FileResults[0].Diagnostics != 117 || decoded.FileResults[0].InputLines != 101 {
		t.Fatalf("decoded counters landed in the wrong fields: %#v", decoded)
	}
}

func assertJSON(t *testing.T, name string, value any, want string) {
	t.Helper()
	got, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	if string(got) != want {
		t.Errorf("%s JSON changed:\n got: %s\nwant: %s", name, got, want)
	}
}

func compactJSON(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var buffer bytes.Buffer
	if err := json.Compact(&buffer, raw); err != nil {
		t.Fatalf("compact %q: %v", raw, err)
	}
	return buffer.String()
}
