package importer

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// utf8ByteOrderMarkBytes is the UTF-8 byte order mark that Windows Notepad and
// PowerShell's Out-File write at the start of a UTF-8 file.
const utf8ByteOrderMarkBytes = "\xef\xbb\xbf"

// blankLinesInput holds three records on lines 2, 4 and 6 and four lines that
// are not records: an empty first line, spaces, a tab, and an empty last line
// ending in CRLF. Line 4 ends in CRLF too.
func blankLinesInput() string {
	return "\n" + liveMessage + "\n   \n" + v3ThorAssessmentLine + "\r\n\t\n" + liveTimedAssessment + "\n\r\n"
}

// assertEncodedCounters compares counters of value by their JSON key, the form
// in which they are persisted and reported. A missing key counts as zero.
func assertEncodedCounters(t *testing.T, name string, value any, want map[string]int64) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
	for key, wantValue := range want {
		var got int64
		if raw, ok := fields[key]; ok {
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("decode %s.%s = %s: %v", name, key, raw, err)
			}
		}
		if got != wantValue {
			t.Errorf("%s.%s = %d, want %d\n%s", name, key, got, wantValue, data)
		}
	}
}

func TestDetectFormatIgnoresUTF8ByteOrderMark(t *testing.T) {
	for _, test := range []struct {
		name    string
		file    string
		content string
		want    LogFormat
		wantErr error
	}{
		{"standard log", "input.jsonl", utf8ByteOrderMarkBytes + v3ThorAssessmentLine + "\n", FormatThorLog, nil},
		{"audit trail", "input.jsonl", utf8ByteOrderMarkBytes + auditTrailLine + "\n", FormatAuditTrail, nil},
		// The first line decides, not the first line without the mark.
		{"first line decides", "input.jsonl", utf8ByteOrderMarkBytes + auditTrailLine + "\n" + flatThorLogLine + "\n", FormatAuditTrail, nil},
		{"inside gzip", "input.jsonl.gz", string(gzipBytes(t, []byte(utf8ByteOrderMarkBytes+auditTrailLine+"\n"))), FormatAuditTrail, nil},
		{"JSON array", "input.json", utf8ByteOrderMarkBytes + "[" + auditTrailLine + "]\n", FormatUnknown, ErrUnsupportedJSONDocument},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := writeLogFile(t, test.file, test.content)
			got, err := DetectFormat(path)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("DetectFormat() error = %v, want %v", err, test.wantErr)
			}
			if got != test.want {
				t.Fatalf("DetectFormat() = %s, want %s", got, test.want)
			}
		})
	}
}

func TestRunImportsTheRecordAfterAUTF8ByteOrderMark(t *testing.T) {
	for _, test := range []struct {
		name  string
		lines []string
	}{
		{"first of three records", []string{v3ThorAssessmentLine, liveMessage, liveTimedAssessment}},
		// Format detection sees no other line.
		{"only record", []string{v3ThorAssessmentLine}},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			caseDir := filepath.Join(dir, "case")
			logPath := filepath.Join(dir, "notepad.jsonl")
			content := utf8ByteOrderMarkBytes + strings.Join(test.lines, "\n") + "\n"
			if err := os.WriteFile(logPath, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}

			result, err := Run(Config{
				LogPaths: []string{logPath}, CaseName: "bom", CaseDir: caseDir,
				EventsDir: filepath.Join(caseDir, "events"), Workers: 2, LogTimezone: "UTC",
			})
			if err != nil {
				t.Fatalf("Run() error = %v", err)
			}
			if format := result.FileResults[0].Format; format != FormatThorLog {
				t.Fatalf("Format = %s, want %s", format, FormatThorLog)
			}
			records := int64(len(test.lines))
			if result.NormalizedLines != records || result.FallbackLines != 0 || result.Diagnostics != 0 {
				t.Fatalf("normalized = %d, fallback = %d, diagnostics = %d; want %d records imported without diagnostics",
					result.NormalizedLines, result.FallbackLines, result.Diagnostics, records)
			}

			engine, events := openImportedCase(t, caseDir)
			first := eventAtLine(t, events, 1)
			if first.ObjectType == unparsedObjectType {
				t.Fatalf("line 1 was stored as an %q", unparsedObjectType)
			}
			detail, err := engine.GetEventDetail(first.EventID)
			if err != nil {
				t.Fatalf("GetEventDetail() error = %v", err)
			}
			if detail.RawRecord != v3ThorAssessmentLine {
				t.Fatalf("RawRecord = %q, want the record without the byte order mark", detail.RawRecord)
			}
		})
	}
}

func TestRunSkipsAndCountsBlankLines(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "blank.jsonl")
	if err := os.WriteFile(logPath, []byte(blankLinesInput()), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := Run(Config{
		LogPaths: []string{logPath}, CaseName: "blank", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 2, LogTimezone: "UTC",
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	// Every input line is accounted for: input = normalized + fallback + blank.
	want := map[string]int64{
		"InputLines": 7, "BlankLines": 4, "NormalizedLines": 3, "FallbackLines": 0,
		"SourceRecords": 3, "TimelineRows": 3, "Diagnostics": 0,
	}
	assertEncodedCounters(t, "FileResults[0]", result.FileResults[0], want)
	assertEncodedCounters(t, "Result", result, want)
	if counts := CalculateOutcomeCounts(result); counts != (OutcomeSummary{ImportedNormally: 3}) {
		t.Fatalf("CalculateOutcomeCounts() = %+v, want 3 records imported normally and nothing lost", counts)
	}
	if _, err := os.Stat(filepath.Join(caseDir, importDiagnosticReportName)); !os.IsNotExist(err) {
		t.Fatalf("blank lines produced an import diagnostic report: %v", err)
	}

	_, events := openImportedCase(t, caseDir)
	if len(events) != 3 {
		t.Fatalf("case holds %d events, want the 3 records", len(events))
	}
	// Blank lines keep their place in the numbering: every record keeps the
	// source line it has in the file.
	for _, line := range []int64{2, 4, 6} {
		if event := eventAtLine(t, events, line); event.ObjectType == unparsedObjectType {
			t.Fatalf("line %d was stored as an %q", line, unparsedObjectType)
		}
	}

	data, err := os.ReadFile(filepath.Join(caseDir, "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]json.RawMessage
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"input_lines": "7", "blank_lines": "4", "source_records": "3", "parse_errors": "0"} {
		if got := string(meta[key]); got != want {
			t.Errorf("meta.json %s = %s, want %s", key, got, want)
		}
	}
}

func TestRunRejectsInputWithoutANonBlankLine(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
	}{
		{"empty file", ""},
		{"empty lines", "\n\n\n"},
		{"whitespace-only lines", "   \n\t\r\n \t \n"},
		{"UTF-8 byte order mark alone", utf8ByteOrderMarkBytes},
		{"UTF-8 byte order mark and empty lines", utf8ByteOrderMarkBytes + "\n\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			caseDir := filepath.Join(dir, "cases", "blank")
			logPath := filepath.Join(dir, "blank.jsonl")
			if err := os.WriteFile(logPath, []byte(test.content), 0o644); err != nil {
				t.Fatal(err)
			}

			_, err := Run(Config{
				LogPaths: []string{logPath}, CaseName: "blank", CaseDir: caseDir,
				EventsDir: filepath.Join(caseDir, "events"), Workers: 1, LogTimezone: "UTC",
			})
			if err == nil || !strings.Contains(err.Error(), "no input records found") {
				t.Fatalf("Run() error = %v, want no input records found", err)
			}
			if _, statErr := os.Stat(caseDir); !os.IsNotExist(statErr) {
				t.Fatalf("failed import published a case: %v", statErr)
			}
		})
	}
}

// A blank-only input next to one with records adds no records, like an empty
// file does.
func TestRunImportsBlankOnlyInputNextToRecordsLikeAnEmptyFile(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	valid := writeLogFile(t, "valid.jsonl", auditTrailLine+"\n")
	blank := writeLogFile(t, "blank.jsonl", "\n  \n")

	result, err := Run(Config{
		LogPaths: []string{valid, blank}, CaseName: "blank", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1, LogTimezone: "UTC",
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	assertEncodedCounters(t, "FileResults[1]", result.FileResults[1], map[string]int64{
		"InputLines": 2, "BlankLines": 2, "NormalizedLines": 0, "FallbackLines": 0, "SourceRecords": 0, "TimelineRows": 0,
	})
	assertEncodedCounters(t, "Result", result, map[string]int64{
		"InputLines": 3, "BlankLines": 2, "NormalizedLines": 1, "FallbackLines": 0, "SourceRecords": 1, "TimelineRows": 1,
	})
}

// BlankLines is the last counter in both encodings. It is omitted when zero,
// so every Result and FileResult without blank lines, including those in
// persisted live batch metadata, encodes exactly as before the counter
// existed (see TestResultAndFileResultJSONFieldOrderIsStable).
func TestResultAndFileResultEncodeBlankLinesAfterDiagnostics(t *testing.T) {
	const fileResult = `{"Path":"one.jsonl","Format":2,"InputLines":101,"InputBytes":102,"NormalizedLines":103,"FallbackLines":104,"TimelineRows":105,"UntimedRows":106,"SourceRecords":107,"TimelineTimedRows":108,"ObservationOnlyRows":109,"FullyUntimedRows":110,"AssessmentSourceRecords":111,"TimedAssessmentRecords":112,"DetectionBearingSourceRecords":113,"ExtractedLogTimes":114,"ParseErrors":115,"TimestampErrors":116,"Diagnostics":117,"BlankLines":118,"ParseErrorReport":"import_diagnostics.jsonl"}`
	const result = `{"InputLines":1,"InputBytes":2,"NormalizedLines":3,"FallbackLines":4,"TimelineRows":5,"UntimedRows":6,"SourceRecords":7,"TimelineTimedRows":8,"ObservationOnlyRows":9,"FullyUntimedRows":10,"AssessmentSourceRecords":11,"TimedAssessmentRecords":12,"DetectionBearingSourceRecords":13,"SourceObjectTypeCounts":{"file":19},"TimeBasisCounts":{"artifact":20},"RecordKindCounts":{"assessment":21},"ExtractedLogTimes":14,"ParseErrors":15,"TimestampErrors":16,"Diagnostics":17,"BlankLines":18,"ParseErrorReport":"import_diagnostics.jsonl","SkippedFiles":["skipped.jsonl"],"FileResults":[` + fileResult + `]}`

	var decodedFile FileResult
	if err := json.Unmarshal([]byte(fileResult), &decodedFile); err != nil {
		t.Fatalf("decode FileResult: %v", err)
	}
	assertJSON(t, "FileResult", decodedFile, fileResult)

	var decoded Result
	if err := json.Unmarshal([]byte(result), &decoded); err != nil {
		t.Fatalf("decode Result: %v", err)
	}
	assertJSON(t, "Result", decoded, result)
	assertJSON(t, "*Result", &decoded, result)
}
