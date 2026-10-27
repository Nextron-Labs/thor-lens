package importer

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

// unsetDateEvents returns the events parsing line yields, which must be a
// normal record.
func unsetDateEvents(t *testing.T, format LogFormat, line string) []timeline.Event {
	t.Helper()
	parsed := parseInputLine("unset-dates", format, lineWork{lineNum: 1, line: line, sourceFile: "unset.jsonl"}, types.NewRegistry())
	if parsed.fallback || parsed.diagnostic != nil {
		t.Fatalf("parseInputLine() fallback=%v diagnostic=%+v, want a normal record", parsed.fallback, parsed.diagnostic)
	}
	return parsed.events
}

func unsetDateEventSummary(events []timeline.Event) string {
	summary := make([]string, 0, len(events))
	for _, event := range events {
		if timeline.IsUntimedEvent(event) {
			summary = append(summary, event.TimeKind)
			continue
		}
		summary = append(summary, event.TimeKind+"@"+event.Ts.UTC().Format(time.RFC3339Nano))
	}
	return strings.Join(summary, " ")
}

// legacyScheduledTask is a legacy audit-trail record (no type envelope
// field) of a scheduled task with the given envelope timestamps.
func legacyScheduledTask(id, timestamps string) string {
	return `{"id":"` + id + `","object":{"type":"scheduled task","name":"` + id + `","path":"C:\\Windows\\System32\\Tasks\\` + id + `","enabled":true},"timestamps":{` + timestamps + `},"reasons":null,"references":null}`
}

// Task Scheduler reports a task without a next run as the OLE Automation date
// zero, 1899-12-30T00:00:00Z, and THOR logs it as NEXTRUN. JSON log v3 and v3
// audit records already leave it off the timeline. A legacy audit record must
// not place it there or in the case range either; its real times keep their
// event IDs, and a record with no other time becomes one UNTIMED row.
func TestLegacyAuditRecordDoesNotPlaceTheUnsetOLEDate(t *testing.T) {
	const unset = "1899-12-30T00:00:00Z"
	const lastRun = "2026-01-08T00:51:41Z"
	ran := legacyScheduledTask("task-ran", `"LASTRUN":"`+lastRun+`","NEXTRUN":"`+unset+`"`)
	never := legacyScheduledTask("task-never", `"NEXTRUN":"`+unset+`"`)
	objectTime := `{"id":"line-1","object":{"type":"log line","line_index":1,"time":"` + unset + `","line":"no time here"},"timestamps":{},"reasons":null,"references":null}`

	for _, test := range []struct {
		name, line, want string
	}{
		{"next run with a last run", ran, "LASTRUN@" + lastRun},
		{"next run only", never, timeline.UntimedTimeKind},
		{"object time", objectTime, timeline.UntimedTimeKind},
	} {
		t.Run(test.name, func(t *testing.T) {
			events := unsetDateEvents(t, FormatAuditTrail, test.line)
			if got := unsetDateEventSummary(events); got != test.want {
				t.Fatalf("events = %s, want %s", got, test.want)
			}
		})
	}

	lastRunTime := mustV3TestTime(t, lastRun)
	for _, event := range unsetDateEvents(t, FormatAuditTrail, ran) {
		want := timeline.GenerateEventID("unset-dates", "task-ran", "scheduled task", "LASTRUN", lastRunTime)
		if event.TimeKind == "LASTRUN" && event.EventID != want {
			t.Errorf("LASTRUN event ID = %s, want the unchanged %s", event.EventID, want)
		}
	}

	caseDir := filepath.Join(t.TempDir(), "case")
	path := writeLogFile(t, "audit.jsonl", ran+"\n"+never+"\n")
	result, err := Run(Config{LogPaths: []string{path}, CaseName: "unset-ole-date", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	if meta.MinTs == nil || meta.MaxTs == nil || !meta.MinTs.Equal(lastRunTime) || !meta.MaxTs.Equal(lastRunTime) {
		t.Errorf("case time range = %v .. %v, want %s", meta.MinTs, meta.MaxTs, lastRun)
	}
	if result.SourceRecords != 2 || result.TimelineTimedRows != 1 || result.FullyUntimedRows != 1 {
		t.Errorf("result counts = timed %d, fully untimed %d, source %d; want 1, 1, 2",
			result.TimelineTimedRows, result.FullyUntimedRows, result.SourceRecords)
	}
}
