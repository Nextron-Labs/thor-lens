package importer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testRowLimit is the most timeline rows one record may have.
const testRowLimit = 64

// rowLimitTimes returns count times, a minute apart from the start of August
// 2026, as THOR writes them.
func rowLimitTimes(count int) []time.Time {
	times := make([]time.Time, count)
	for index := range times {
		times[index] = time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(index) * time.Minute)
	}
	return times
}

// rowLimitStandardRecord is a JSON log v3 process start with count start
// times. The receiver accepts it, so it reaches the live projection too.
func rowLimitStandardRecord(count int) string {
	quoted := make([]string, count)
	for index, value := range rowLimitTimes(count) {
		quoted[index] = `"` + value.Format(time.RFC3339) + `"`
	}
	return `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:37Z","hostname":"HOST1","level":"Notice","module":"Eventlog","scan_id":"scan-1"},` +
		`"message":"Noteworthy process start found","score":50,"subject":{"type":"process start","process":"C:\\Temp\\often.exe","start_times":[` +
		strings.Join(quoted, ",") + `]},"reasons":[]}`
}

// rowLimitAuditRecord is an audit-trail record with count timestamps.
func rowLimitAuditRecord(count int) string {
	fields := make([]string, count)
	for index, value := range rowLimitTimes(count) {
		fields[index] = fmt.Sprintf(`"TIME_%04d":%q`, index, value.Format(time.RFC3339))
	}
	return `{"id":"many-times","object":{"type":"file","path":"C:\\Temp\\often.exe"},"timestamps":{` + strings.Join(fields, ",") + `},"reasons":[]}`
}

// requireRowLimit checks the events and the diagnostics of a case that holds
// a record with times times on line 2, after a message on line 1.
func requireRowLimit(t *testing.T, caseDir string, times int, timelineRows int64) {
	t.Helper()
	keep := min(times, testRowLimit)
	if want := int64(keep + 1); timelineRows != want {
		t.Fatalf("the case holds %d timeline rows, want %d: the message and %d of the record's %d", timelineRows, want, keep, times)
	}
	_, events := openImportedCase(t, caseDir)
	var kept []time.Time
	for _, event := range events {
		if event.SourceLine == 2 {
			kept = append(kept, event.Ts.UTC())
		}
	}
	if want := rowLimitTimes(keep); fmt.Sprint(kept) != fmt.Sprint(want) {
		t.Fatalf("the record's rows are at %v, want its first %d times %v", kept, keep, want)
	}

	diagnostics := []ImportDiagnosticRecord(nil)
	if _, err := os.Stat(filepath.Join(caseDir, importDiagnosticReportName)); err == nil {
		diagnostics = readImportDiagnostics(t, caseDir)
	}
	if times <= testRowLimit {
		if len(diagnostics) != 0 {
			t.Fatalf("diagnostics = %+v, want none for a record within the limit", diagnostics)
		}
		return
	}
	if len(diagnostics) != 1 {
		t.Fatalf("diagnostics = %+v, want one for line 2", diagnostics)
	}
	diagnostic := diagnostics[0]
	dropped := fmt.Sprintf("%d", times-testRowLimit)
	if diagnostic.Kind != "row_limit" || diagnostic.Line != 2 || diagnostic.Fallback || !diagnostic.Preserved ||
		!strings.Contains(diagnostic.Error, fmt.Sprintf("%d", times)) || !strings.Contains(diagnostic.Error, dropped) {
		t.Fatalf("diagnostic = {Kind:%q Line:%d Fallback:%t Preserved:%t Error:%q}, want row_limit on line 2 that says it had %d rows and %s were dropped",
			diagnostic.Kind, diagnostic.Line, diagnostic.Fallback, diagnostic.Preserved, diagnostic.Error, times, dropped)
	}
}

// A record with more times than a record may have timeline rows keeps the
// rows of its first testRowLimit times and gets a row_limit diagnostic that
// says how many rows it had and how many were dropped; its raw record keeps
// every time. Each row carries the whole raw record, so without the limit a
// record of a few megabytes would expand into gigabytes. The file import and
// the live projection apply the same limit.
func TestARecordKeepsAtMostTheRowLimit(t *testing.T) {
	for _, test := range []struct {
		name   string
		record func(int) string
		times  int
	}{
		{name: "standard log at the limit", record: rowLimitStandardRecord, times: testRowLimit},
		{name: "standard log over the limit", record: rowLimitStandardRecord, times: 1000},
		{name: "audit trail over the limit", record: rowLimitAuditRecord, times: testRowLimit + 1},
	} {
		input := test.record(test.times)
		first := liveMessage
		if strings.HasPrefix(test.name, "audit") {
			first = `{"id":"first","object":{"type":"file","path":"C:\\Temp\\first.exe"},"timestamps":{"MODIFIED":"2026-08-01T00:00:00Z"},"reasons":[]}`
		}
		t.Run("file import/"+test.name, func(t *testing.T) {
			path := writeLogFile(t, "many.jsonl", first+"\n"+input+"\n")
			caseDir := filepath.Join(t.TempDir(), "case")
			result, err := Run(Config{
				LogPaths: []string{path}, CaseName: "row-limit", CaseDir: caseDir,
				EventsDir: filepath.Join(caseDir, "events"), Workers: 2, LogTimezone: "UTC",
			})
			if err != nil {
				t.Fatalf("Run() error = %v", err)
			}
			requireRowLimit(t, caseDir, test.times, result.TimelineRows)
		})
		if strings.HasPrefix(test.name, "audit") {
			continue
		}
		t.Run("live/"+test.name, func(t *testing.T) {
			root := t.TempDir()
			spool := filepath.Join(root, "host.jsonl")
			writeLiveLines(t, spool, first, input)
			live, err := OpenLive(LiveConfig{
				CaseName: "row-limit", CaseDir: filepath.Join(root, "row-limit"),
				SessionID: "session-row-limit", LogTimezone: "UTC",
			})
			if err != nil {
				t.Fatal(err)
			}
			snapshot, err := live.Apply(context.Background(), liveTestCheckpoint(t, "session-row-limit", spool, 2, false, "open"))
			if err != nil {
				t.Fatalf("Apply() error = %v", err)
			}
			requireRowLimit(t, filepath.Join(root, "row-limit"), test.times, snapshot.Result.TimelineRows)
		})
	}
}
