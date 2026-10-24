package importer

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The file import and the live projection share one line limit; the live
// projection names it defaultLiveRecordSize (64 MiB).
const oversizeTestLineBytes = defaultLiveRecordSize + 4096

const (
	oversizeTestPrefix = `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-01-08T14:05:07Z","hostname":"HOST1","level":"Notice","module":"SHIMCache","scan_id":"scan-1"},"message":"Huge assessment","score":50,"subject":{"type":"shim cache entry","path":"`
	oversizeTestSuffix = `"},"reasons":[{"signature":{"score":50}}]}`
)

// oversizeTestInput is the five lines of the oversize-line input: two records,
// line3, a blank line, and a record.
func oversizeTestInput(line3 string) []string {
	return []string{v3ThorAssessmentLine, liveMessage, line3, "", liveTimedAssessment}
}

// writeOversizeTestInput writes oversizeTestInput to path with a THOR record of
// oversizeTestLineBytes bytes on line 3, ending in CRLF. The record is written
// in pieces, so the test never holds it. It returns the SHA-256 of the record
// without its line terminator and its first and last 1024 bytes.
func writeOversizeTestInput(t *testing.T, path string) (sum, head, tail string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	writer := bufio.NewWriter(file)
	hash := sha256.New()
	record := io.MultiWriter(writer, hash)

	filler := oversizeTestLineBytes - len(oversizeTestPrefix) - len(oversizeTestSuffix)
	chunk := strings.Repeat("A", 1<<20)
	for index, line := range oversizeTestInput("") {
		if index != 2 {
			if _, err := writer.WriteString(line + "\n"); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if _, err := io.WriteString(record, oversizeTestPrefix); err != nil {
			t.Fatal(err)
		}
		for left := filler; left > 0; left -= len(chunk) {
			if _, err := io.WriteString(record, chunk[:min(left, len(chunk))]); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := io.WriteString(record, oversizeTestSuffix); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.WriteString("\r\n"); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatal(err)
	}
	head = oversizeTestPrefix + strings.Repeat("A", 1024-len(oversizeTestPrefix))
	tail = strings.Repeat("A", 1024-len(oversizeTestSuffix)) + oversizeTestSuffix
	return hex.EncodeToString(hash.Sum(nil)), head, tail
}

func readImportDiagnostics(t *testing.T, caseDir string) []ImportDiagnosticRecord {
	t.Helper()
	file, err := os.Open(filepath.Join(caseDir, importDiagnosticReportName))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var records []ImportDiagnosticRecord
	decoder := json.NewDecoder(file)
	for {
		var record ImportDiagnosticRecord
		if err := decoder.Decode(&record); err == io.EOF {
			return records
		} else if err != nil {
			t.Fatalf("decode %s: %v", importDiagnosticReportName, err)
		}
		records = append(records, record)
	}
}

// A line longer than the import line limit is not loaded: it becomes one
// unparsed row that keeps the line's SHA-256 and its first and last 1024
// bytes, with an oversize_line diagnostic. Every other line keeps its number
// and its event ID.
func TestRunStoresALineOverTheLimitAsOneFallbackRow(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "input", "huge.jsonl")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	sum, head, tail := writeOversizeTestInput(t, logPath)
	caseDir := filepath.Join(dir, "case")

	result, err := Run(Config{
		LogPaths: []string{logPath}, CaseName: "oversize", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 2, LogTimezone: "UTC",
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	// Every input line is accounted for: input = normalized + fallback + blank.
	want := map[string]int64{
		"InputLines": 5, "BlankLines": 1, "NormalizedLines": 3, "FallbackLines": 1,
		"SourceRecords": 4, "TimelineRows": 4, "ParseErrors": 1, "Diagnostics": 1,
	}
	assertEncodedCounters(t, "FileResults[0]", result.FileResults[0], want)
	assertEncodedCounters(t, "Result", result, want)
	if counts := CalculateOutcomeCounts(result); counts != (OutcomeSummary{ImportedNormally: 3, Unparsed: 1, NeedsReview: 1}) {
		t.Fatalf("CalculateOutcomeCounts() = %+v, want 3 imported normally and 1 unparsed", counts)
	}

	engine, events := openImportedCase(t, caseDir)
	if len(events) != 4 {
		t.Fatalf("case holds %d events, want 4", len(events))
	}
	fallback := eventAtLine(t, events, 3)
	if fallback.ObjectType != unparsedObjectType {
		t.Fatalf("line 3 ObjectType = %q, want %q", fallback.ObjectType, unparsedObjectType)
	}
	// The row is named after the whole line, not after what it keeps of it.
	if want := fmt.Sprintf("unparsed:huge.jsonl:3:%s", sum[:16]); fallback.ObjectID != want {
		t.Fatalf("line 3 ObjectID = %q, want %q", fallback.ObjectID, want)
	}
	detail, err := engine.GetEventDetail(fallback.EventID)
	if err != nil {
		t.Fatalf("GetEventDetail() error = %v", err)
	}
	for name, value := range map[string]string{"RawRecord": detail.RawRecord, "RawObject": detail.RawObject} {
		if len(value) > 4096 || !strings.HasPrefix(value, head) || !strings.HasSuffix(value, tail) {
			t.Fatalf("line 3 %s holds %d bytes, want the first and last 1024 bytes of the line (prefix %q..., suffix ...%q)",
				name, len(value), value[:min(len(value), 64)], value[max(0, len(value)-64):])
		}
	}
	var reasons struct {
		Diagnostic struct {
			Kind      string `json:"kind"`
			RawSHA256 string `json:"raw_sha256"`
			Line      int64  `json:"line"`
		} `json:"import_diagnostic"`
	}
	if err := json.Unmarshal([]byte(detail.RawReasons), &reasons); err != nil {
		t.Fatalf("decode RawReasons %q: %v", detail.RawReasons, err)
	}
	if reasons.Diagnostic.Kind != "oversize_line" || reasons.Diagnostic.RawSHA256 != sum || reasons.Diagnostic.Line != 3 {
		t.Fatalf("RawReasons = %s, want kind oversize_line, line 3 and the SHA-256 of the whole line %s", detail.RawReasons, sum)
	}

	diagnostics := readImportDiagnostics(t, caseDir)
	if len(diagnostics) != 1 {
		t.Fatalf("import diagnostic report holds %d records, want 1", len(diagnostics))
	}
	diagnostic := diagnostics[0]
	if diagnostic.Kind != "oversize_line" || diagnostic.Line != 3 || !diagnostic.Fallback || !diagnostic.Preserved ||
		diagnostic.EventID != fallback.EventID || diagnostic.RawSHA256 != sum {
		t.Fatalf("diagnostic = {Kind:%q Line:%d Fallback:%t Preserved:%t EventID:%q RawSHA256:%q}, want oversize_line on line 3 for event %q with SHA-256 %s",
			diagnostic.Kind, diagnostic.Line, diagnostic.Fallback, diagnostic.Preserved, diagnostic.EventID, diagnostic.RawSHA256, fallback.EventID, sum)
	}
	if len(diagnostic.RawLine) > 4096 || !strings.HasPrefix(diagnostic.RawLine, head) || !strings.HasSuffix(diagnostic.RawLine, tail) {
		t.Fatalf("diagnostic RawLine holds %d bytes, want the first and last 1024 bytes of the line", len(diagnostic.RawLine))
	}

	// The same input with a short line 3 gives the other rows the same IDs.
	referencePath := writeLogFile(t, "huge.jsonl", strings.Join(oversizeTestInput("not a record"), "\n")+"\n")
	referenceCase := filepath.Join(dir, "reference")
	if _, err := Run(Config{
		LogPaths: []string{referencePath}, CaseName: "oversize", CaseDir: referenceCase,
		EventsDir: filepath.Join(referenceCase, "events"), Workers: 2, LogTimezone: "UTC",
	}); err != nil {
		t.Fatalf("reference Run() error = %v", err)
	}
	_, referenceEvents := openImportedCase(t, referenceCase)
	for _, line := range []int64{1, 2, 5} {
		if got, want := eventAtLine(t, events, line).EventID, eventAtLine(t, referenceEvents, line).EventID; got != want {
			t.Errorf("line %d EventID = %q, want %q as without the oversize line", line, got, want)
		}
	}
}

// Format detection does not load a line over the limit either. It decides on
// the next line, and the JSON-document check still sees the start of the line.
func TestDetectFormatDoesNotLoadALineOverTheLimit(t *testing.T) {
	for _, test := range []struct {
		name    string
		start   string
		want    LogFormat
		wantErr error
	}{
		{"line that is not a record", "x", FormatThorLog, nil},
		{"JSON array", "[{", FormatUnknown, ErrUnsupportedJSONDocument},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "huge.jsonl")
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			writer := bufio.NewWriter(file)
			_, _ = writer.WriteString(test.start)
			chunk := strings.Repeat("x", 1<<20)
			for left := oversizeTestLineBytes - len(test.start); left > 0; left -= len(chunk) {
				_, _ = writer.WriteString(chunk[:min(left, len(chunk))])
			}
			_, _ = writer.WriteString("\n" + v3ThorAssessmentLine + "\n")
			if err := writer.Flush(); err != nil {
				t.Fatal(err)
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}

			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			got, err := DetectFormat(path)
			runtime.ReadMemStats(&after)
			if got != test.want || !errors.Is(err, test.wantErr) {
				t.Fatalf("DetectFormat() = %s, %v; want %s, %v", got, err, test.want, test.wantErr)
			}
			// At most the limit of the line is held, never the whole line.
			if allocated := after.TotalAlloc - before.TotalAlloc; allocated > defaultLiveRecordSize*3/2 {
				t.Fatalf("DetectFormat() allocated %d bytes for a %d-byte line, want at most %d",
					allocated, oversizeTestLineBytes, defaultLiveRecordSize*3/2)
			}
		})
	}
}
