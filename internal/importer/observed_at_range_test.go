package importer

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

// The three places an observation time comes from: meta.time of a standard
// v3 record, time of an audit message and timestamps.OBSERVED of an audit
// record. Each template takes the observation time.
const (
	observedRangeV3Assessment = `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":%q,"hostname":"HOST-A","level":"Alert","module":"Filescan","scan_id":"scan-a"},"message":"File assessment","score":70,"subject":{"type":"file","path":"C:\\Temp\\a.exe","file_times":{"modified":"2026-08-21T09:00:00Z"}},"reasons":[{"signature":{"score":70}}]}`
	observedRangeAuditMessage = `{"type":"THOR audit message","time":%q,"level":"Info","module":"Report","message":"Assessments","fields":{},"log_version":"v3.0.0"}`
	observedRangeAuditRecord  = `{"type":"THOR audit record","id":"file:/tmp/a","object":{"type":"file","path":"/tmp/a"},"timestamps":{"MODIFIED":"2026-08-21T09:00:00Z","OBSERVED":%q},"reasons":null,"references":null,"log_version":"v3.0.0"}`
)

var observedRangePlaces = []struct {
	name     string
	format   LogFormat
	template string
	timeKind string
}{
	{"meta.time", FormatThorLog, observedRangeV3Assessment, "MODIFIED"},
	{"audit message time", FormatAuditTrail, observedRangeAuditMessage, timeline.UntimedTimeKind},
	{"audit OBSERVED", FormatAuditTrail, observedRangeAuditRecord, "MODIFIED"},
}

// A valid observation time that the nanosecond timestamp columns cannot hold
// is dropped from observed_at like an unreadable one, and like an unreadable
// one it is reported as an invalid_timestamp diagnostic that names the value.
// The rest of the record is imported as before. Times at the edges of the
// storable range are kept, and THOR's unset times stay silent.
func TestParseLiveLineReportsObservedAtOutsideStorableRange(t *testing.T) {
	registry := types.NewRegistry()
	for _, place := range observedRangePlaces {
		for _, test := range []struct {
			value          string
			wantDiagnostic bool
			wantObserved   bool
		}{
			{value: "1650-06-15T12:00:00Z", wantDiagnostic: true},
			{value: "1677-09-21T23:59:59Z", wantDiagnostic: true},
			{value: "2262-04-11T23:47:17Z", wantDiagnostic: true},
			{value: "2300-01-01T12:00:00Z", wantDiagnostic: true},
			{value: "2300-01-01T12:00:00+02:00", wantDiagnostic: true},
			{value: "not a time", wantDiagnostic: true},
			{value: "1677-09-22T00:00:00Z", wantObserved: true},
			{value: "2262-04-11T23:47:16Z", wantObserved: true},
			{value: "2026-08-22T10:41:33Z", wantObserved: true},
			{value: "0001-01-01T00:00:00Z"},
			{value: "1601-01-01T00:00:00Z"},
		} {
			t.Run(place.name+" "+test.value, func(t *testing.T) {
				line := fmt.Sprintf(place.template, test.value)
				parsed := parseLiveLine("observed-range", liveLine{
					work:   lineWork{lineNum: 1, line: line, sourceFile: "input.jsonl", sourceIdentity: "input.jsonl"},
					format: place.format, source: "input.jsonl",
				}, registry)
				if parsed.fallback || len(parsed.events) != 1 {
					t.Fatalf("fallback=%v events=%d, want one normalized event", parsed.fallback, len(parsed.events))
				}
				event := parsed.events[0]
				if event.TimeKind != place.timeKind || event.RawRecord != line {
					t.Errorf("time kind %q, raw record kept %v; want %q and the line", event.TimeKind, event.RawRecord == line, place.timeKind)
				}
				if (event.ObservedAt != nil) != test.wantObserved {
					t.Errorf("observed_at = %v, want kept %v", event.ObservedAt, test.wantObserved)
				}
				if !test.wantDiagnostic {
					if parsed.diagnostic != nil {
						t.Errorf("diagnostic = %+v, want none", *parsed.diagnostic)
					}
					return
				}
				if parsed.diagnostic == nil {
					t.Fatal("diagnostic = nil, want invalid_timestamp")
				}
				if parsed.diagnostic.kind != diagnosticInvalidTimestamp {
					t.Errorf("diagnostic kind = %q, want %q", parsed.diagnostic.kind, diagnosticInvalidTimestamp)
				}
				// An unreadable OBSERVED is named by its kind, as before.
				named := test.value
				if place.name == "audit OBSERVED" {
					named = "OBSERVED"
				}
				if !strings.Contains(parsed.diagnostic.message, named) {
					t.Errorf("diagnostic message %q does not name %q", parsed.diagnostic.message, named)
				}
			})
		}
	}
}

// observedRangeRows are the rows that a file import and a live projection of
// the fixture of TestImportAndLiveProjectionReportObservedAtOutsideStorableRange
// hold, as earlier releases import them: the out-of-range observation times
// change nothing but the diagnostics.
var observedRangeRows = []string{
	"audit.jsonl:1 c6b75e0075000776 MODIFIED 2026-08-21T09:00:00Z observed_at=-",
	"audit.jsonl:2 62d5d216c10fdbcd MODIFIED 2026-08-21T09:00:00Z observed_at=-",
	"audit.jsonl:3 0b1fd6e5fb845db7 MODIFIED 2026-08-21T09:00:00Z observed_at=-",
	"audit.jsonl:4 556e09bbf647d444 MODIFIED 2026-08-21T09:00:00Z observed_at=2026-08-22T10:41:33Z",
	"audit.jsonl:5 7f07f26c0b5616f5 UNTIMED 1970-01-01T00:00:00Z observed_at=-",
	"audit.jsonl:6 7261f36f8e2bf25e UNTIMED 1970-01-01T00:00:00Z observed_at=-",
	"audit.jsonl:7 40ee3ac1fb723718 UNTIMED 1970-01-01T00:00:00Z observed_at=-",
	"audit.jsonl:8 b0d01d02eaab6845 UNTIMED 1970-01-01T00:00:00Z observed_at=2026-08-22T10:41:33Z",
	"thor.jsonl:1 a0e720ec152ed2fc MODIFIED 2026-08-21T09:00:00Z observed_at=-",
	"thor.jsonl:2 990011d46b6d387f MODIFIED 2026-08-21T09:00:00Z observed_at=-",
	"thor.jsonl:3 a94751159ca09c69 MODIFIED 2026-08-21T09:00:00Z observed_at=-",
	"thor.jsonl:4 491a21e02fdee87c MODIFIED 2026-08-21T09:00:00Z observed_at=2026-08-22T10:41:33Z",
}

// A file import and a live projection report each observation time outside
// the storable range as an invalid_timestamp diagnostic and count it as a
// timestamp error, as they do for an unreadable one, and import the rows of
// those records as before.
func TestImportAndLiveProjectionReportObservedAtOutsideStorableRange(t *testing.T) {
	values := []string{"1650-06-15T12:00:00Z", "2300-01-01T12:00:00Z", "not a time", "2026-08-22T10:41:33Z"}
	var thorLines, auditLines []string
	for _, value := range values {
		thorLines = append(thorLines, fmt.Sprintf(observedRangeV3Assessment, value))
	}
	for _, value := range values {
		auditLines = append(auditLines, fmt.Sprintf(observedRangeAuditRecord, value))
	}
	for _, value := range values {
		auditLines = append(auditLines, fmt.Sprintf(observedRangeAuditMessage, value))
	}
	root := t.TempDir()
	thorPath := filepath.Join(root, "thor.jsonl")
	auditPath := filepath.Join(root, "audit.jsonl")
	writeLiveLines(t, thorPath, thorLines...)
	writeLiveLines(t, auditPath, auditLines...)

	const caseName = "observed-range"
	wholeDir := filepath.Join(root, "whole", caseName)
	result, err := Run(Config{
		LogPaths: []string{auditPath, thorPath}, CaseName: caseName, CaseDir: wholeDir,
		EventsDir: filepath.Join(wholeDir, "events"), Workers: 2, LogTimezone: "UTC",
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.Diagnostics != 9 || result.TimestampErrors != 9 {
		t.Errorf("file import diagnostics=%d timestamp_errors=%d, want 9 each", result.Diagnostics, result.TimestampErrors)
	}

	const sessionID = "session-observed-range"
	liveDir := filepath.Join(root, "live", caseName)
	live, err := OpenLive(LiveConfig{CaseName: caseName, CaseDir: liveDir, SessionID: sessionID, LogTimezone: "UTC"})
	if err != nil {
		t.Fatalf("OpenLive() error = %v", err)
	}
	now := time.Now().UTC()
	if _, err := live.Finalize(context.Background(), LiveCheckpoint{
		SessionID: sessionID,
		Sources: []LiveSource{
			{Name: "audit.jsonl", Path: auditPath, CommittedBytes: fileSize(t, auditPath), CommittedRecords: int64(len(auditLines)), Fallback: true},
			{Name: "thor.jsonl", Path: thorPath, CommittedBytes: fileSize(t, thorPath), CommittedRecords: int64(len(thorLines))},
		},
		Ingestion: &timeline.IngestionMeta{
			NetworkReceived: true, SessionID: sessionID, Lifecycle: "finalizing",
			Records: int64(len(auditLines) + len(thorLines)), LastReceivedAt: &now,
			Finalization: timeline.IngestionFinalizationMeta{Status: "finalizing"},
		},
	}); err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}

	for name, caseDir := range map[string]string{"file import": wholeDir, "live projection": liveDir} {
		meta := readMetaKeys(t, caseDir)
		if meta["import_diagnostics"] != "9" || meta["timestamp_errors"] != "9" {
			t.Errorf("%s meta.json import_diagnostics=%s timestamp_errors=%s, want 9 each",
				name, meta["import_diagnostics"], meta["timestamp_errors"])
		}

		rows := observedRangeRowsOf(t, caseDir)
		if strings.Join(rows, "\n") != strings.Join(observedRangeRows, "\n") {
			t.Errorf("%s rows:\n%s\nwant:\n%s", name, strings.Join(rows, "\n"), strings.Join(observedRangeRows, "\n"))
		}

		eventIDs := make(map[string]string, len(rows))
		for _, row := range rows {
			fields := strings.Fields(row)
			eventIDs[fields[0]] = fields[1]
		}
		got := make(map[string]ImportDiagnosticRecord)
		for _, record := range readImportDiagnosticRecords(t, caseDir) {
			got[fmt.Sprintf("%s:%d", record.SourceFile, record.Line)] = record
		}
		for _, want := range []struct {
			position, value string
		}{
			{"thor.jsonl:1", values[0]}, {"thor.jsonl:2", values[1]}, {"thor.jsonl:3", values[2]},
			{"audit.jsonl:1", "OBSERVED"}, {"audit.jsonl:2", "OBSERVED"}, {"audit.jsonl:3", "OBSERVED"},
			{"audit.jsonl:5", values[0]}, {"audit.jsonl:6", values[1]}, {"audit.jsonl:7", values[2]},
		} {
			record, found := got[want.position]
			delete(got, want.position)
			if !found {
				t.Errorf("%s: no diagnostic for %s", name, want.position)
				continue
			}
			if record.Kind != diagnosticInvalidTimestamp || !record.Preserved || record.Fallback ||
				record.EventID != eventIDs[want.position] || !strings.Contains(record.Error, want.value) {
				t.Errorf("%s: diagnostic for %s = %+v, want a preserved invalid_timestamp for event %s naming %q",
					name, want.position, record, eventIDs[want.position], want.value)
			}
		}
		for position, record := range got {
			t.Errorf("%s: unexpected diagnostic for %s: %+v", name, position, record)
		}
	}
}

// observedRangeRowsOf lists the rows of a case by source position with their
// event ID, time kind, timestamp and observation time.
func observedRangeRowsOf(t *testing.T, caseDir string) []string {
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
	rows := make([]string, 0, len(result.Events))
	for _, event := range result.Events {
		observed := "-"
		if event.ObservedAt != nil {
			observed = event.ObservedAt.UTC().Format(time.RFC3339Nano)
		}
		rows = append(rows, fmt.Sprintf("%s:%d %s %s %s observed_at=%s", event.SourceFile, event.SourceLine,
			event.EventID, event.TimeKind, event.Ts.UTC().Format(time.RFC3339Nano), observed))
	}
	sort.Strings(rows)
	return rows
}
