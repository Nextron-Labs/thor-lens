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

// An archive member whose DOS date and time fields are zero has no time:
// decoding year 1980, month 0, day 0 normalizes to 1979-11-30T00:00:00Z, as
// Go's archive/zip does, and THOR logs that. No format may place it on the
// timeline. The earliest real DOS date, 1980-01-01T00:00:00Z, is a value
// archivers write on purpose and extracted files keep as their modification
// time (the shim cache entry below is a Chrome installer unpacked so), so it
// stays on the timeline in every format.
func TestUnsetDOSDateIsDroppedAndTheEarliestDOSDateKept(t *testing.T) {
	const created = "2026-01-13T08:28:36Z"
	legacy := func(timestamps string) string {
		return `{"id":"member","object":{"type":"file","path":"C:\\Temp\\setup.zip\\setup.ini","unpack_source":["ZIP"]},"timestamps":{` + timestamps + `},"reasons":null,"references":null}`
	}
	audit := func(timestamps string) string {
		return `{"type":"THOR audit record","id":"member","object":{"type":"file","path":"C:\\Temp\\setup.zip\\setup.ini","unpack_source":["ZIP"]},"timestamps":{` + timestamps + `,"OBSERVED":"2026-10-04T08:01:00Z"},"reasons":null,"references":null,"log_version":"v3.0.0"}`
	}
	standard := func(fileTimes string) string {
		return `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-10-04T08:01:00Z","hostname":"HOST1","module":"Filescan","scan_id":"scan-1"},"message":"File assessment","subject":{"type":"file","path":"C:\\Temp\\setup.zip\\setup.ini","file_times":{` + fileTimes + `},"unpack_source":["ZIP"]}}`
	}
	shimCache := func(value string) string {
		return `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-10-04T08:01:00Z","hostname":"HOST1","module":"SHIMCache","scan_id":"scan-1"},"message":"shim cache entry found","subject":{"type":"shim cache entry","timestamp":"` + value + `","exec_flag":false,"path":"C:\\Windows\\SystemTemp\\chrome_Unpacker_BeginUnzipping2228\\chrome_installer_uncompressed.exe"}}`
	}

	for _, test := range []struct {
		name   string
		format LogFormat
		line   string
		want   string
	}{
		{"legacy unset only", FormatAuditTrail, legacy(`"MODIFIED":"1979-11-30T00:00:00Z"`), timeline.UntimedTimeKind},
		{"legacy unset and created", FormatAuditTrail, legacy(`"MODIFIED":"1979-11-30T00:00:00Z","CREATED":"` + created + `"`), "CREATED@" + created},
		{"v3 audit unset only", FormatAuditTrail, audit(`"MODIFIED":"1979-11-30T00:00:00Z"`), timeline.UntimedTimeKind},
		{"v3 audit unset and created", FormatAuditTrail, audit(`"MODIFIED":"1979-11-30T00:00:00Z","CREATED":"` + created + `"`), "CREATED@" + created},
		{"standard v3 unset only", FormatThorLog, standard(`"modified":"1979-11-30T00:00:00Z"`), timeline.UntimedTimeKind},
		{"standard v3 unset and created", FormatThorLog, standard(`"modified":"1979-11-30T00:00:00Z","created":"` + created + `"`), "CREATED@" + created},

		{"legacy earliest DOS date", FormatAuditTrail, legacy(`"MODIFIED":"1980-01-01T00:00:00Z"`), "MODIFIED@1980-01-01T00:00:00Z"},
		{"v3 audit earliest DOS date", FormatAuditTrail, audit(`"MODIFIED":"1980-01-01T00:00:00Z"`), "MODIFIED@1980-01-01T00:00:00Z"},
		{"standard v3 earliest DOS date", FormatThorLog, standard(`"modified":"1980-01-01T00:00:00Z"`), "MODIFIED@1980-01-01T00:00:00Z"},
		{"standard v3 shim cache earliest DOS date", FormatThorLog, shimCache("1980-01-01T00:00:00Z"), "TIMESTAMP@1980-01-01T00:00:00Z"},
		{"legacy a second after the unset DOS date", FormatAuditTrail, legacy(`"MODIFIED":"1979-11-30T00:00:01Z"`), "MODIFIED@1979-11-30T00:00:01Z"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := unsetDateEventSummary(unsetDateEvents(t, test.format, test.line)); got != test.want {
				t.Fatalf("events = %s, want %s", got, test.want)
			}
		})
	}
}
