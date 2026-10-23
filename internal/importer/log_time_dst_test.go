package importer

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

// dstAuditLogLine is an audit-trail log line whose time is the zone-less
// prefix wall, read in the configured log timezone.
func dstAuditLogLine(id, wall string) string {
	return fmt.Sprintf(`{"id":%q,"object":{"type":"log line","line_index":1,"line":"%s, Info CBS Starting TrustedInstaller initialization."},"timestamps":{},"reasons":null,"references":[{"target_id":"File:/mnt/Windows/Logs/CBS/CBS.log","relation_name":"origin"}]}`, id, wall)
}

// dstStandardLogLine is the same log line in a standard THOR v3 assessment.
func dstStandardLogLine(wall string) string {
	return fmt.Sprintf(`{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-12-01T10:41:33Z","hostname":"HOST1","module":"Logscan","scan_id":"scan-1"},"message":"CBS line","subject":{"type":"log line","line_index":75,"line":"%s, Info CBS Starting TrustedInstaller initialization."}}`, wall)
}

// A wall-clock time that a UTC offset change skips or repeats is read with the
// offset before the change and reported as an ambiguous_local_time diagnostic
// that names the zone and the instant used; the record itself is imported
// normally, so it counts as imported with warnings. Both input formats share
// the log-line grammar and must flag it alike.
func TestParseInputLineFlagsAmbiguousLocalLogTimes(t *testing.T) {
	tests := []struct {
		zone      string
		wall      string
		wantTime  string
		wantNotes []string
	}{
		{"Europe/Berlin", "2026-03-29 02:30:00", "2026-03-29T01:30:00Z", []string{"2026-03-29 02:30:00", "Europe/Berlin", "does not exist", "2026-03-29T01:30:00Z"}},
		{"Europe/Berlin", "2026-10-25 02:30:00", "2026-10-25T00:30:00Z", []string{"2026-10-25 02:30:00", "Europe/Berlin", "occurs twice", "2026-10-25T00:30:00Z", "2026-10-25T01:30:00Z"}},
		{"America/New_York", "2026-03-08 02:30:00", "2026-03-08T07:30:00Z", []string{"2026-03-08 02:30:00", "America/New_York", "does not exist", "2026-03-08T07:30:00Z"}},
		{"America/New_York", "2026-11-01 01:30:00", "2026-11-01T05:30:00Z", []string{"2026-11-01 01:30:00", "America/New_York", "occurs twice", "2026-11-01T05:30:00Z", "2026-11-01T06:30:00Z"}},
		{"Australia/Lord_Howe", "2026-10-04 02:15:00", "2026-10-03T15:45:00Z", []string{"2026-10-04 02:15:00", "Australia/Lord_Howe", "does not exist", "2026-10-03T15:45:00Z"}},
		{"Australia/Lord_Howe", "2026-04-05 01:45:00", "2026-04-04T14:45:00Z", []string{"2026-04-05 01:45:00", "Australia/Lord_Howe", "occurs twice", "2026-04-04T14:45:00Z", "2026-04-04T15:15:00Z"}},
		{"Europe/Berlin", "2026-10-25 03:00:00", "2026-10-25T02:00:00Z", nil},
		{"America/New_York", "2026-03-08 03:00:00", "2026-03-08T07:00:00Z", nil},
	}
	for _, test := range tests {
		location, err := time.LoadLocation(test.zone)
		if err != nil {
			t.Fatal(err)
		}
		registry := types.NewRegistryWithLogLocation(location)
		for _, input := range []struct {
			format LogFormat
			line   string
		}{
			{FormatAuditTrail, dstAuditLogLine("cbs-line", test.wall)},
			{FormatThorLog, dstStandardLogLine(test.wall)},
		} {
			t.Run(test.zone+" "+test.wall+" "+input.format.String(), func(t *testing.T) {
				parsed := parseInputLine("dst", input.format, lineWork{lineNum: 1, line: input.line, sourceFile: "CBS.jsonl"}, registry)
				if parsed.fallback || len(parsed.events) != 1 {
					t.Fatalf("parseInputLine() fallback=%v events=%d, want one normalized event", parsed.fallback, len(parsed.events))
				}
				event := parsed.events[0]
				if event.TimeKind != timeline.ExtractedLogTimeKind || event.Ts.UTC().Format(time.RFC3339Nano) != test.wantTime {
					t.Errorf("event time kind=%q timestamp=%s, want %s", event.TimeKind, event.Ts.UTC().Format(time.RFC3339Nano), test.wantTime)
				}
				if test.wantNotes == nil {
					if parsed.diagnostic != nil {
						t.Fatalf("diagnostic = %+v, want none for an unambiguous local time", *parsed.diagnostic)
					}
					return
				}
				if parsed.diagnostic == nil {
					t.Fatal("diagnostic = nil, want ambiguous_local_time")
				}
				if parsed.diagnostic.kind != "ambiguous_local_time" {
					t.Errorf("diagnostic kind = %q, want ambiguous_local_time", parsed.diagnostic.kind)
				}
				for _, note := range test.wantNotes {
					if !strings.Contains(parsed.diagnostic.message, note) {
						t.Errorf("diagnostic message %q does not mention %q", parsed.diagnostic.message, note)
					}
				}
			})
		}
	}
}

// The ambiguous lines of a whole import are listed in the diagnostic report
// and counted as imported with warnings, not as timestamp errors, and the case
// records the zone that was used next to the configured log timezone.
func TestRunReportsAmbiguousLocalLogTimesAndTheZoneUsed(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "cbs.jsonl")
	lines := []string{
		dstAuditLogLine("gap", "2026-03-08 02:30:00"),
		dstAuditLogLine("overlap", "2026-11-01 01:30:00"),
		dstAuditLogLine("exact", "2026-11-01 02:30:00"),
	}
	if err := os.WriteFile(logPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	result, err := Run(Config{
		LogPaths: []string{logPath}, CaseName: "dst", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1, LogTimezone: "America/New_York",
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	outcome := CalculateOutcomeCounts(result)
	if result.Diagnostics != 2 || result.TimestampErrors != 0 || outcome.ImportedWithWarnings != 2 || outcome.ImportedNormally != 1 {
		t.Errorf("diagnostics=%d timestamp_errors=%d outcome=%+v, want 2 ambiguous lines imported with warnings",
			result.Diagnostics, result.TimestampErrors, outcome)
	}
	records := readImportDiagnosticRecords(t, caseDir)
	if len(records) != 2 {
		t.Fatalf("diagnostic records = %+v, want 2", records)
	}
	for index, want := range []struct {
		line int64
		note string
	}{{1, "does not exist"}, {2, "occurs twice"}} {
		record := records[index]
		if record.Kind != "ambiguous_local_time" || record.Line != want.line || record.Fallback || !record.Preserved ||
			record.EventID == "" || !strings.Contains(record.Error, want.note) {
			t.Errorf("diagnostic record %d = %+v, want ambiguous_local_time at line %d mentioning %q", index, record, want.line, want.note)
		}
	}

	meta := readMetaKeys(t, caseDir)
	if meta["log_timezone"] != `"America/New_York"` || meta["log_timezone_resolved"] != `"America/New_York"` {
		t.Errorf("meta.json log_timezone=%s log_timezone_resolved=%s, want America/New_York for both",
			meta["log_timezone"], meta["log_timezone_resolved"])
	}
	if meta["import_diagnostics"] != "2" {
		t.Errorf("meta.json import_diagnostics = %s, want 2", meta["import_diagnostics"])
	}
}

// Local stays the recorded log_timezone; log_timezone_resolved names the zone
// it stood for on the importing machine. The test cannot know that zone, so it
// checks that the recorded name is a real zone with the offsets of time.Local
// (or, where the machine's zone has no name, a description of those offsets).
func TestRunRecordsTheZoneThatLocalStandsFor(t *testing.T) {
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "cbs.jsonl")
	if err := os.WriteFile(logPath, []byte(dstAuditLogLine("exact", "2026-07-20 11:41:18")+"\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if _, err := Run(Config{
		LogPaths: []string{logPath}, CaseName: "local", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1, LogTimezone: "",
	}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	meta := readMetaKeys(t, caseDir)
	if meta["log_timezone"] != `"Local"` {
		t.Errorf("meta.json log_timezone = %s, want \"Local\"", meta["log_timezone"])
	}
	var resolved string
	if err := json.Unmarshal([]byte(meta["log_timezone_resolved"]), &resolved); err != nil || resolved == "" || resolved == "Local" {
		t.Fatalf("meta.json log_timezone_resolved = %s, want the zone Local stands for", meta["log_timezone_resolved"])
	}
	location, err := time.LoadLocation(resolved)
	if err != nil {
		if !strings.HasPrefix(resolved, "UTC") {
			t.Fatalf("log_timezone_resolved %q is neither a zone name nor a UTC offset description", resolved)
		}
		return
	}
	for month := time.January; month <= time.December; month++ {
		probe := time.Date(2026, month, 1, 12, 0, 0, 0, time.UTC)
		_, want := probe.In(time.Local).Zone()
		if _, got := probe.In(location).Zone(); got != want {
			t.Errorf("%s offset on %s = %d, time.Local = %d", resolved, probe.Format(time.DateOnly), got, want)
		}
	}
}

// Live receiving parses lines with the same registry and line pipeline as the
// file importer, so a live case must place and flag ambiguous local times
// exactly like a file import of the same records: same event IDs, same
// instants, same diagnostics, same recorded zone.
func TestLiveProjectionResolvesAmbiguousLocalLogTimesLikeTheFileImport(t *testing.T) {
	root := t.TempDir()
	auditPath := filepath.Join(root, "audit.jsonl")
	standardPath := filepath.Join(root, "standard.jsonl")
	writeLiveLines(t, auditPath,
		dstAuditLogLine("gap", "2026-03-29 02:30:00"),
		dstAuditLogLine("overlap", "2026-10-25 02:30:00"),
		dstAuditLogLine("exact", "2026-10-25 03:30:00"),
	)
	writeLiveLines(t, standardPath,
		dstStandardLogLine("2026-03-29 02:15:00"),
		dstStandardLogLine("2026-10-25 02:15:00"),
	)

	wholeDir := filepath.Join(root, "whole", "dst")
	if _, err := Run(Config{
		LogPaths: []string{auditPath, standardPath}, CaseName: "dst", CaseDir: wholeDir,
		EventsDir: filepath.Join(wholeDir, "events"), Workers: 2, LogTimezone: "Europe/Berlin",
	}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	const sessionID = "session-dst"
	liveDir := filepath.Join(root, "live", "dst")
	live, err := OpenLive(LiveConfig{CaseName: "dst", CaseDir: liveDir, SessionID: sessionID, LogTimezone: "Europe/Berlin"})
	if err != nil {
		t.Fatalf("OpenLive() error = %v", err)
	}
	now := time.Now().UTC()
	if _, err := live.Finalize(context.Background(), LiveCheckpoint{
		SessionID: sessionID,
		Sources: []LiveSource{
			{Name: "audit.jsonl", Path: auditPath, CommittedBytes: fileSize(t, auditPath), CommittedRecords: 3, Fallback: true},
			{Name: "standard.jsonl", Path: standardPath, CommittedBytes: fileSize(t, standardPath), CommittedRecords: 2},
		},
		Ingestion: &timeline.IngestionMeta{
			NetworkReceived: true, SessionID: sessionID, Lifecycle: "finalizing", Records: 5, LastReceivedAt: &now,
			Finalization: timeline.IngestionFinalizationMeta{Status: "finalizing"},
		},
	}); err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}

	wantTimes := []string{
		"2026-03-29T01:15:00Z", "2026-03-29T01:30:00Z",
		"2026-10-25T00:15:00Z", "2026-10-25T00:30:00Z", "2026-10-25T02:30:00Z",
	}
	wholeEvents := dstEventTimesByID(t, wholeDir)
	liveEvents := dstEventTimesByID(t, liveDir)
	if got := sortedValues(wholeEvents); strings.Join(got, " ") != strings.Join(wantTimes, " ") {
		t.Errorf("file import timestamps = %v, want %v", got, wantTimes)
	}
	if fmt.Sprint(liveEvents) != fmt.Sprint(wholeEvents) {
		t.Errorf("live events = %v, file import events = %v", liveEvents, wholeEvents)
	}

	wholeDiagnostics := readImportDiagnosticRecords(t, wholeDir)
	liveDiagnostics := readImportDiagnosticRecords(t, liveDir)
	if len(wholeDiagnostics) != 4 || len(liveDiagnostics) != len(wholeDiagnostics) {
		t.Fatalf("diagnostics: file import %d, live %d, want 4 each", len(wholeDiagnostics), len(liveDiagnostics))
	}
	for index := range wholeDiagnostics {
		whole, live := wholeDiagnostics[index], liveDiagnostics[index]
		if whole.Kind != "ambiguous_local_time" || live.Kind != whole.Kind || live.Error != whole.Error || live.EventID != whole.EventID {
			t.Errorf("diagnostic %d: live %+v, file import %+v", index, live, whole)
		}
	}

	wholeMeta := readMetaKeys(t, wholeDir)
	liveMeta := readMetaKeys(t, liveDir)
	for _, key := range []string{"log_timezone", "log_timezone_resolved"} {
		if wholeMeta[key] != `"Europe/Berlin"` || liveMeta[key] != wholeMeta[key] {
			t.Errorf("meta.json %s: live %s, file import %s, want \"Europe/Berlin\"", key, liveMeta[key], wholeMeta[key])
		}
	}
}

// An ambiguous_local_time diagnostic says how a wall-clock time was read, not
// that evidence is missing or damaged. A complete scan whose only diagnostic
// is one keeps its health and its place in population counts, while the
// record still counts as imported with warnings. Any other diagnostic, here an
// unreadable observation time, still marks the scan degraded.
func TestAmbiguousLocalLogTimeKeepsAFileScanHealthyAndEligible(t *testing.T) {
	logLineFinding := func(observed string) string {
		return fmt.Sprintf(`{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":%q,"level":"Alert","module":"Logscan","hostname":"HOST-A","scan_id":"scan-a"},"message":"CBS line","subject":{"type":"log line","line_index":75,"line":"2026-10-25 02:30:00, Info CBS Starting TrustedInstaller initialization."}}`, observed)
	}
	for _, test := range []struct {
		name         string
		finding      string
		wantKind     string
		wantHealth   string
		wantEligible int
	}{
		{"ambiguous local time only", logLineFinding("2026-08-22T12:00:00Z"), "ambiguous_local_time", fileScanHealthHealthy, 1},
		{"another diagnostic", logLineFinding("not a time"), "invalid_timestamp", fileScanHealthDegraded, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			lines := completeFileScanLines("HOST-A", "scan-a")
			lines[1] = test.finding
			dir := t.TempDir()
			logPath := filepath.Join(dir, "thor.jsonl")
			writeLiveLines(t, logPath, lines...)
			caseDir := filepath.Join(dir, "case")
			result, err := Run(Config{
				LogPaths: []string{logPath}, CaseName: "dst-scan", CaseDir: caseDir,
				EventsDir: filepath.Join(caseDir, "events"), Workers: 1, LogTimezone: "Europe/Berlin",
			})
			if err != nil {
				t.Fatalf("Run() error = %v", err)
			}
			if outcome := CalculateOutcomeCounts(result); result.Diagnostics != 1 || outcome.ImportedWithWarnings != 1 {
				t.Errorf("diagnostics=%d outcome=%+v, want one record imported with warnings", result.Diagnostics, outcome)
			}
			if records := readImportDiagnosticRecords(t, caseDir); len(records) != 1 || records[0].Kind != test.wantKind {
				t.Errorf("diagnostic records = %+v, want one %s", records, test.wantKind)
			}
			meta, err := timeline.LoadCaseMeta(caseDir)
			if err != nil {
				t.Fatalf("LoadCaseMeta() error = %v", err)
			}
			ingestion := meta.Ingestion
			if ingestion == nil || len(ingestion.Scans) != 1 {
				t.Fatalf("ingestion = %+v, want one scan", ingestion)
			}
			if ingestion.Health != test.wantHealth || ingestion.PopulationEligibleScans != test.wantEligible ||
				ingestion.Scans[0].PopulationEligible != (test.wantEligible == 1) {
				t.Errorf("health=%q eligible scans=%d scan eligible=%v, want %q and %d",
					ingestion.Health, ingestion.PopulationEligibleScans, ingestion.Scans[0].PopulationEligible, test.wantHealth, test.wantEligible)
			}
			if ingestion.Diagnostics != 1 {
				t.Errorf("ingestion diagnostics = %d, want 1", ingestion.Diagnostics)
			}
		})
	}
}

func readImportDiagnosticRecords(t *testing.T, caseDir string) []ImportDiagnosticRecord {
	t.Helper()
	file, err := os.Open(filepath.Join(caseDir, importDiagnosticReportName))
	if err != nil {
		t.Fatalf("open diagnostic report: %v", err)
	}
	defer file.Close()
	var records []ImportDiagnosticRecord
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64<<10), 16<<20)
	for scanner.Scan() {
		var record ImportDiagnosticRecord
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			t.Fatalf("decode diagnostic record: %v", err)
		}
		records = append(records, record)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read diagnostic report: %v", err)
	}
	sort.SliceStable(records, func(i, j int) bool {
		if records[i].SourceFile != records[j].SourceFile {
			return records[i].SourceFile < records[j].SourceFile
		}
		return records[i].Line < records[j].Line
	})
	return records
}

func dstEventTimesByID(t *testing.T, caseDir string) map[string]string {
	t.Helper()
	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()
	result, err := engine.GetEvents(storage.EventsFilter{Limit: 100, IncludeUntimed: true})
	if err != nil {
		t.Fatalf("GetEvents() error = %v", err)
	}
	times := make(map[string]string, len(result.Events))
	for _, event := range result.Events {
		times[event.EventID] = event.Ts.UTC().Format(time.RFC3339Nano)
	}
	return times
}

func sortedValues(values map[string]string) []string {
	sorted := make([]string, 0, len(values))
	for _, value := range values {
		sorted = append(sorted, value)
	}
	sort.Strings(sorted)
	return sorted
}
