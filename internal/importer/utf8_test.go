package importer

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// utf8StandardLogLine builds a flat (v2) standard THOR log line. The message
// must not contain characters that need JSON escaping.
func utf8StandardLogLine(message string) string {
	return `{"log_version":"2","time":"2026-01-08T14:05:07Z","hostname":"HOST1","level":"Alert","module":"FileCheck","message":"` +
		message + `","scanid":"scan-1","score":42}`
}

func TestProcessThorLogLineTruncatesTitleOnRuneBoundaries(t *testing.T) {
	tests := []struct {
		name    string
		message string
		want    string
	}{
		{"short message", "Suspicious file", "Suspicious file"},
		{"ASCII at the limit", strings.Repeat("A", 200), strings.Repeat("A", 200)},
		{"ASCII over the limit", strings.Repeat("A", 201), strings.Repeat("A", 197) + "..."},
		{
			"two-byte rune straddling the cut",
			strings.Repeat("A", 196) + "äääBBBBBBB",
			strings.Repeat("A", 196) + "ä...",
		},
		{
			"three-byte rune straddling the cut",
			strings.Repeat("A", 195) + "日本語BBBBBBBBBB",
			strings.Repeat("A", 195) + "日本...",
		},
		{
			"four-byte rune straddling the cut",
			strings.Repeat("A", 194) + "😀😀😀BBBBBBBBBB",
			strings.Repeat("A", 194) + "😀😀😀...",
		},
		{
			"rune starting right after the kept text",
			strings.Repeat("A", 197) + "日BBBBBBBBBB",
			strings.Repeat("A", 197) + "...",
		},
		{
			"Cyrillic message that fits in 200 characters stays whole",
			strings.Repeat("я", 150),
			strings.Repeat("я", 150),
		},
		{
			"long Cyrillic message keeps 197 characters",
			strings.Repeat("я", 250),
			strings.Repeat("я", 197) + "...",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events, err := processThorLogLine("case-a", utf8StandardLogLine(tt.message))
			if err != nil {
				t.Fatalf("processThorLogLine() error = %v", err)
			}
			if len(events) != 1 {
				t.Fatalf("processThorLogLine() produced %d events, want 1", len(events))
			}
			title := events[0].Title
			if !utf8.ValidString(title) {
				t.Fatalf("Title is not valid UTF-8: %q", title)
			}
			if title != tt.want {
				t.Fatalf("Title = %q, want %q", title, tt.want)
			}
		})
	}
}

func gzipBytes(t *testing.T, content []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	if _, err := writer.Write(content); err != nil {
		t.Fatalf("write gzip stream: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close gzip stream: %v", err)
	}
	return buffer.Bytes()
}

// openImportedCase opens an imported case and fails the test unless every
// query succeeds. DuckDB aborts any query that reads an invalid UTF-8 value,
// so these queries are the check that the case is still usable.
func openImportedCase(t *testing.T, caseDir string) (*storage.DuckDBEngine, []storage.EventRow) {
	t.Helper()
	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	if _, err := engine.GetFilteredCounts("", "", "", ""); err != nil {
		t.Fatalf("GetFilteredCounts() error = %v; the imported case is unreadable", err)
	}
	result, err := engine.GetEvents(storage.EventsFilter{Limit: 100, IncludeUntimed: true, SortBy: "timestamp"})
	if err != nil {
		t.Fatalf("GetEvents() error = %v; the imported case is unreadable", err)
	}
	return engine, result.Events
}

func eventAtLine(t *testing.T, events []storage.EventRow, line int64) storage.EventRow {
	t.Helper()
	for _, event := range events {
		if event.SourceLine == line {
			return event
		}
	}
	t.Fatalf("no event for source line %d in %d events", line, len(events))
	return storage.EventRow{}
}

func TestRunKeepsCaseQueryableWhenInputIsNotValidUTF8(t *testing.T) {
	auditPath := func(path string) string {
		return `{"id":"file:` + path + `","object":{"type":"file","path":"C:\\Temp\\` + path +
			`"},"timestamps":{"MODIFIED":"2026-01-08T14:05:07Z"},"reasons":null,"references":null}`
	}
	tests := []struct {
		name     string
		file     string
		content  string
		wantRows int64
		check    func(t *testing.T, engine *storage.DuckDBEngine, events []storage.EventRow)
	}{
		{
			// The importer manufactured this one itself: cutting the title at byte
			// 197 split the first "ä" of perfectly valid input.
			name:     "title cut inside a multi-byte rune",
			file:     "standard.jsonl",
			content:  utf8StandardLogLine(strings.Repeat("A", 196)+"äääBBBBBBB") + "\n",
			wantRows: 1,
			check: func(t *testing.T, _ *storage.DuckDBEngine, events []storage.EventRow) {
				if want := strings.Repeat("A", 196) + "ä..."; events[0].Title != want {
					t.Fatalf("Title = %q, want %q", events[0].Title, want)
				}
			},
		},
		{
			name:     "stray bytes inside a path",
			file:     "audit.jsonl",
			content:  auditPath("ok.exe") + "\n" + auditPath("f\xff\xfe10.exe") + "\n",
			wantRows: 2,
			check: func(t *testing.T, engine *storage.DuckDBEngine, events []storage.EventRow) {
				detail, err := engine.GetEventDetail(eventAtLine(t, events, 2).EventID)
				if err != nil {
					t.Fatalf("GetEventDetail() error = %v", err)
				}
				if !strings.Contains(detail.RawRecord, "f\uFFFD") || !strings.Contains(detail.RawRecord, "10.exe") {
					t.Fatalf("RawRecord = %q, want the stray bytes replaced by U+FFFD", detail.RawRecord)
				}
				if !strings.Contains(detail.RawObject, "f\uFFFD") || !strings.Contains(detail.StoredEntity, "f\uFFFD") {
					t.Fatalf("RawObject = %q, Entity = %q, want U+FFFD in both", detail.RawObject, detail.StoredEntity)
				}
				if got := eventAtLine(t, events, 1); got.Title != "ok.exe" {
					t.Fatalf("valid neighbour Title = %q, want ok.exe", got.Title)
				}
			},
		},
		{
			name:     "valid multi-byte text is stored unchanged",
			file:     "unicode.jsonl",
			content:  auditPath("日本語😀.exe") + "\n",
			wantRows: 1,
			check: func(t *testing.T, engine *storage.DuckDBEngine, events []storage.EventRow) {
				detail, err := engine.GetEventDetail(events[0].EventID)
				if err != nil {
					t.Fatalf("GetEventDetail() error = %v", err)
				}
				if detail.RawRecord != auditPath("日本語😀.exe") || detail.Title != "日本語😀.exe" {
					t.Fatalf("RawRecord = %q, Title = %q, want the input unchanged", detail.RawRecord, detail.Title)
				}
			},
		},
		{
			name:     "line that is not JSON and not UTF-8",
			file:     "garbage.jsonl",
			content:  "not json \xff\xfe \xe6\x97\n" + auditTrailLine + "\n",
			wantRows: 2,
			check: func(t *testing.T, engine *storage.DuckDBEngine, events []storage.EventRow) {
				fallback := eventAtLine(t, events, 1)
				if fallback.ObjectType != unparsedObjectType {
					t.Fatalf("ObjectType = %q, want %q", fallback.ObjectType, unparsedObjectType)
				}
				detail, err := engine.GetEventDetail(fallback.EventID)
				if err != nil {
					t.Fatalf("GetEventDetail() error = %v", err)
				}
				if !strings.HasPrefix(detail.RawRecord, "not json \uFFFD") || !utf8.ValidString(detail.RawRecord) {
					t.Fatalf("RawRecord = %q, want the stray bytes replaced by U+FFFD", detail.RawRecord)
				}
			},
		},
		{
			name:     "gzip stream in a file without a .gz suffix",
			file:     "mislabeled.jsonl",
			content:  string(gzipBytes(t, []byte(strings.Repeat(auditTrailLine+"\n", 20)))),
			wantRows: 20,
			check: func(t *testing.T, _ *storage.DuckDBEngine, events []storage.EventRow) {
				// The content is decoded as Gzip, so every line is a record
				// and none is a binary unparsed row.
				for _, event := range events {
					if event.ObjectType == unparsedObjectType {
						t.Fatalf("line %d is an unparsed row; want the decoded records", event.SourceLine)
					}
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			caseDir := filepath.Join(dir, "case")
			logPath := filepath.Join(dir, tt.file)
			if err := os.WriteFile(logPath, []byte(tt.content), 0o644); err != nil {
				t.Fatalf("write input: %v", err)
			}

			result, err := Run(Config{
				LogPaths: []string{logPath}, CaseName: "utf8", CaseDir: caseDir,
				EventsDir: filepath.Join(caseDir, "events"), Workers: 2, LogTimezone: "UTC",
			})
			if err != nil {
				t.Fatalf("Run() error = %v", err)
			}
			if tt.wantRows >= 0 && result.TimelineRows != tt.wantRows {
				t.Fatalf("TimelineRows = %d, want %d", result.TimelineRows, tt.wantRows)
			}

			engine, events := openImportedCase(t, caseDir)
			if int64(len(events)) != result.TimelineRows {
				t.Fatalf("query returned %d events, import reported %d rows", len(events), result.TimelineRows)
			}
			if tt.check != nil {
				tt.check(t, engine, events)
			}
		})
	}
}

func TestRunLedgerKeepsHashOfOriginalBytesForRepairedLines(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "garbage.jsonl")
	original := "not json \xff\xfe \xe6\x97"
	if err := os.WriteFile(logPath, []byte(original+"\n"+auditTrailLine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(Config{
		LogPaths: []string{logPath}, CaseName: "ledger", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1, LogTimezone: "UTC",
	}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	data, err := os.ReadFile(filepath.Join(caseDir, importDiagnosticReportName))
	if err != nil {
		t.Fatalf("read diagnostics: %v", err)
	}
	var record ImportDiagnosticRecord
	if err := json.Unmarshal(bytes.TrimSpace(data), &record); err != nil {
		t.Fatalf("decode diagnostics %q: %v", data, err)
	}
	if record.RawSHA256 != sha256Hex(original) {
		t.Fatalf("raw_sha256 = %s, want the digest of the original bytes %s", record.RawSHA256, sha256Hex(original))
	}
}

func TestLiveCaseStaysQueryableWhenSpooledTextIsNotValidUTF8(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "live-utf8")
	spool := filepath.Join(root, "host.jsonl")
	longTitle := strings.Replace(liveTimedAssessment, "File assessment", strings.Repeat("A", 196)+"äääBBBBBBB", 1)
	cutFrame := strings.Replace(liveTimedAssessment, "File assessment", "frame cut inside a rune \xe6\x97", 1)
	strayBytes := strings.Replace(liveTimedAssessment, "timed.exe", "t\xff\xfeimed.exe", 1)
	writeLiveLines(t, spool, liveTimedAssessment, longTitle, cutFrame, strayBytes)

	const sessionID = "session-utf8"
	live, err := OpenLive(LiveConfig{CaseName: "live-utf8", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"})
	if err != nil {
		t.Fatalf("OpenLive() error = %v", err)
	}
	snapshot, err := live.Apply(context.Background(), liveTestCheckpoint(t, sessionID, spool, 4, false, "open"))
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if !snapshot.Materialized || snapshot.Result.InputLines != 4 || snapshot.Result.TimelineRows != 4 {
		t.Fatalf("live snapshot = %#v, want 4 lines and 4 rows", snapshot)
	}

	_, events := openImportedCase(t, caseDir)
	if len(events) != 4 {
		t.Fatalf("query returned %d events, want 4", len(events))
	}
	if got, want := eventAtLine(t, events, 2).Title, strings.Repeat("A", 196)+"ä..."; got != want {
		t.Fatalf("truncated Title = %q, want %q", got, want)
	}
	if got := eventAtLine(t, events, 3).Title; got != "frame cut inside a rune \uFFFD\uFFFD" {
		t.Fatalf("cut frame Title = %q, want the partial rune replaced by U+FFFD", got)
	}
}
