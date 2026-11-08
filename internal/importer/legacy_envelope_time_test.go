package importer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

// legacyEnvelopeRecord is a legacy audit-trail record: no type envelope field.
func legacyEnvelopeRecord(id, object, timestamps string) string {
	return `{"id":"` + id + `","object":` + object + `,"timestamps":{` + timestamps + `},"reasons":null,"references":null}`
}

// In some logs of hosts that are not on UTC, the legacy envelope holds the local
// wall clock of a time marked Z, truncated to the second, while the object
// states the same time with its real offset. The offset of each time is its
// own, so it follows daylight saving time. A time whose object proves nothing
// keeps its value.
func TestLegacyEnvelopeTimeMovesToTheInstantItsObjectStates(t *testing.T) {
	for _, test := range []struct {
		name, object, timestamps, want string
	}{
		{
			"the last run, as the review found it",
			`{"type":"scheduled task","name":"a","last_run":"2026-06-02T18:24:07-07:00"}`,
			`"LASTRUN":"2026-06-02T18:24:07Z"`,
			"LASTRUN@2026-06-03T01:24:07Z",
		},
		{
			"each time with the offset it was stated with",
			`{"type":"file","path":"C:\\a.exe","file_times":{"modified":"2019-12-07T01:08:41-08:00","accessed":"2026-07-28T03:48:05-07:00"}}`,
			`"MODIFIED":"2019-12-07T01:08:41Z","ACCESSED":"2026-07-28T03:48:05Z"`,
			"MODIFIED@2019-12-07T09:08:41Z ACCESSED@2026-07-28T10:48:05Z",
		},
		{
			"an object with fractions and an envelope without",
			`{"type":"file","path":"/mnt/Users","file_times":{"modified":"2026-08-03T10:41:29.0510308+02:00"}}`,
			`"MODIFIED":"2026-08-03T10:41:29Z"`,
			"MODIFIED@2026-08-03T08:41:29Z",
		},
		{
			"a nested field",
			`{"type":"Windows service","key_name":"a","image":{"path":"C:\\a.exe","file_times":{"created":"2026-01-08T10:00:00+01:00"}}}`,
			`"IMAGE_CREATED":"2026-01-08T10:00:00Z"`,
			"IMAGE_CREATED@2026-01-08T09:00:00Z",
		},
		{
			"a kind legacy records name differently: prefetch",
			`{"type":"prefetch info","execution_times":["2025-03-02T04:08:32-08:00","2025-03-03T04:08:32-08:00"]}`,
			`"LAST_EXECUTION_TIME":"2025-03-03T04:08:32Z"`,
			"LAST_EXECUTION_TIME@2025-03-03T12:08:32Z",
		},
		{
			"a kind legacy records name differently: autorun",
			`{"type":"autorun entry","image":{"path":"C:\\a.exe","file_times":{"modified":"2019-12-07T01:08:41-08:00"}}}`,
			`"MODIFIED":"2019-12-07T01:08:41Z"`,
			"MODIFIED@2019-12-07T09:08:41Z",
		},

		{
			"an envelope that holds the stated instant stays",
			`{"type":"file","path":"C:\\a.exe","file_times":{"modified":"2026-01-14T19:34:16.8567305+01:00"}}`,
			`"MODIFIED":"2026-01-14T18:34:16.8567305Z"`,
			"MODIFIED@2026-01-14T18:34:16.8567305Z",
		},
		{
			"a field in UTC next to shifted ones stays",
			`{"type":"AmCache entry","path":"C:\\a.exe","created":"2026-06-25T12:00:00Z","first_run":"2026-08-03T10:51:10+02:00"}`,
			`"CREATED":"2026-06-25T12:00:00Z","FIRST_RUN":"2026-08-03T10:51:10Z"`,
			"CREATED@2026-06-25T12:00:00Z FIRST_RUN@2026-08-03T08:51:10Z",
		},

		{
			"no field keeps its value",
			`{"type":"file","path":"C:\\a.exe"}`,
			`"MODIFIED":"2026-08-03T10:41:29Z"`,
			"MODIFIED@2026-08-03T10:41:29Z",
		},
		{
			"a field of another time keeps its value",
			`{"type":"file","path":"C:\\a.exe","file_times":{"modified":"2026-08-03T11:41:29+02:00"}}`,
			`"MODIFIED":"2026-08-03T10:41:29Z"`,
			"MODIFIED@2026-08-03T10:41:29Z",
		},
		{
			"another field with the same wall clock proves nothing",
			`{"type":"file","path":"C:\\a.exe","file_times":{"created":"2026-08-03T10:41:29+02:00"}}`,
			`"MODIFIED":"2026-08-03T10:41:29Z"`,
			"MODIFIED@2026-08-03T10:41:29Z",
		},
		{
			"a zone-less field proves nothing",
			`{"type":"file","path":"C:\\a.exe","file_times":{"modified":"2026-08-03T10:41:29"}}`,
			`"MODIFIED":"2026-08-03T10:41:29Z"`,
			"MODIFIED@2026-08-03T10:41:29Z",
		},
		{
			"an envelope with an offset of its own is not marked Z",
			`{"type":"file","path":"C:\\a.exe","file_times":{"modified":"2026-08-03T10:41:29+02:00"}}`,
			`"MODIFIED":"2026-08-03T10:41:29+03:00"`,
			"MODIFIED@2026-08-03T07:41:29Z",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			line := legacyEnvelopeRecord("record", test.object, test.timestamps)
			events := unsetDateEvents(t, FormatAuditTrail, line)
			if got := unsetDateEventSummary(events); got != test.want {
				t.Fatalf("events = %s, want %s", got, test.want)
			}
		})
	}
}

// The event ID covers the time: a moved row has the ID of the instant it now
// sits at, not of the time the envelope claimed.
func TestLegacyEnvelopeTimeMovedRowHasTheIDOfItsInstant(t *testing.T) {
	line := legacyEnvelopeRecord("task", `{"type":"scheduled task","name":"a","last_run":"2026-06-02T18:24:07-07:00"}`, `"LASTRUN":"2026-06-02T18:24:07Z"`)
	events := unsetDateEvents(t, FormatAuditTrail, line)
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	want := timeline.GenerateEventID("unset-dates", "task", "scheduled task", "LASTRUN", mustV3TestTime(t, "2026-06-03T01:24:07Z"))
	if events[0].EventID != want {
		t.Errorf("event ID = %s, want %s", events[0].EventID, want)
	}
	if !strings.Contains(events[0].RawRecord, `"LASTRUN":"2026-06-02T18:24:07Z"`) {
		t.Errorf("raw record lost the envelope time: %s", events[0].RawRecord)
	}
	if events[0].TsPrecision != "second" {
		t.Errorf("precision = %s, want second", events[0].TsPrecision)
	}
}

// Only legacy envelopes hold the local wall clock. A v3 audit record says what
// it says, and the event log's own time decides for an event log entry, as it
// did before.
func TestLegacyEnvelopeTimeRuleLeavesOtherRecordsAlone(t *testing.T) {
	for _, test := range []struct {
		name, line, want string
	}{
		{
			"v3 audit record",
			`{"type":"THOR audit record","id":"a","object":{"type":"file","path":"/a","file_times":{"modified":"2026-08-03T10:41:29+02:00"}},"timestamps":{"MODIFIED":"2026-08-03T10:41:29Z","OBSERVED":"2026-10-04T08:01:00Z"},"reasons":null,"references":null,"log_version":"v3.0.0"}`,
			"MODIFIED@2026-08-03T10:41:29Z",
		},
		{
			"event log entry with a native time",
			legacyEnvelopeRecord("a", `{"type":"eventlog entry","entry":{"EventID":1,"TimeCreated_SystemTime":"2026-07-20T09:44:15Z"}}`, `"EVENT_TIME":"2026-07-20T11:44:15Z"`),
			"EVENT_TIME_NATIVE@2026-07-20T09:44:15Z",
		},
		{
			"event log entry whose native time is the envelope time",
			legacyEnvelopeRecord("a", `{"type":"eventlog entry","entry":{"EventID":1,"TimeCreated_SystemTime":"2026-07-20T09:44:15Z"}}`, `"EVENT_TIME":"2026-07-20T09:44:15Z"`),
			"EVENT_TIME@2026-07-20T09:44:15Z",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := unsetDateEventSummary(unsetDateEvents(t, FormatAuditTrail, test.line)); got != test.want {
				t.Fatalf("events = %s, want %s", got, test.want)
			}
		})
	}
}

// THOR's unset dates reach a non-UTC log in two shapes. A zero OLE date is an
// instant, 1899-12-30T00:00:00Z, shown in local time: the object states
// 1899-12-29T16:00:00-08:00 and the envelope 1899-12-29T16:00:00Z. A zero DOS
// date of a CAB member is decoded in local time: the object states
// 1979-11-30T00:00:00+01:00, and the envelope has its wall clock or its
// instant. Neither is a time. No format may place them on the timeline.
func TestShiftedUnsetDatesAreDropped(t *testing.T) {
	const created = "2026-01-13T08:28:36Z"
	task := func(nextRun, envelope string) string {
		return legacyEnvelopeRecord("task", `{"type":"scheduled task","name":"a","next_run":"`+nextRun+`"}`, `"NEXTRUN":"`+envelope+`"`)
	}
	member := func(modified, timestamps string) string {
		return legacyEnvelopeRecord("member", `{"type":"file","path":"C:\\a.cab\\b.ini","unpack_source":["CAB"],"file_times":{"modified":"`+modified+`","created":"`+created+`"}}`, timestamps)
	}
	audit := func(modified string) string {
		return `{"type":"THOR audit record","id":"member","object":{"type":"file","path":"C:\\a.cab\\b.ini","file_times":{"modified":"` + modified + `"}},"timestamps":{"OBSERVED":"2026-10-04T08:01:00Z"},"reasons":null,"references":null,"log_version":"v3.0.0"}`
	}
	standard := func(modified string) string {
		return `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-10-04T08:01:00Z","hostname":"HOST1","module":"Filescan","scan_id":"scan-1"},"message":"File assessment","subject":{"type":"file","path":"C:\\a.cab\\b.ini","file_times":{"modified":"` + modified + `"},"unpack_source":["CAB"]}}`
	}

	for _, test := range []struct {
		name   string
		format LogFormat
		line   string
		want   string
	}{
		{"OLE zero shown in local time", FormatAuditTrail, task("1899-12-29T16:00:00-08:00", "1899-12-29T16:00:00Z"), timeline.UntimedTimeKind},
		{"OLE zero east of UTC", FormatAuditTrail, task("1899-12-30T01:00:00+01:00", "1899-12-30T01:00:00Z"), timeline.UntimedTimeKind},
		{"OLE zero with a right envelope", FormatAuditTrail, task("1899-12-30T01:00:00+01:00", "1899-12-30T00:00:00Z"), timeline.UntimedTimeKind},
		{"OLE zero decoded in local time", FormatAuditTrail, task("1899-12-30T00:00:00-08:00", "1899-12-30T00:00:00Z"), timeline.UntimedTimeKind},
		{"FILETIME zero shown in local time, with the fraction only in the object", FormatAuditTrail, legacyEnvelopeRecord("prefetch", `{"type":"prefetch info","executable":{"path":"C:\\a.exe","file_times":{"accessed":"2185-07-21T15:34:33.709551616-08:00"}}}`, `"EXECUTABLE_ACCESSED":"2185-07-21T15:34:33Z"`), timeline.UntimedTimeKind},

		{"CAB member, envelope with the wall clock", FormatAuditTrail, member("1979-11-30T00:00:00+01:00", `"MODIFIED":"1979-11-30T00:00:00Z","CREATED":"`+created+`"`), "CREATED@" + created},
		{"CAB member, envelope with the instant", FormatAuditTrail, member("1979-11-30T00:00:00+01:00", `"MODIFIED":"1979-11-29T23:00:00Z","CREATED":"`+created+`"`), "CREATED@" + created},
		{"CAB member, v3 audit", FormatAuditTrail, audit("1979-11-30T00:00:00+01:00"), timeline.UntimedTimeKind},
		{"CAB member, standard v3", FormatThorLog, standard("1979-11-30T00:00:00+01:00"), timeline.UntimedTimeKind},

		{"a second later is a time, legacy", FormatAuditTrail, member("1979-11-30T00:00:01+01:00", `"MODIFIED":"1979-11-30T00:00:01Z"`), "MODIFIED@1979-11-29T23:00:01Z"},
		{"a second later is a time, standard v3", FormatThorLog, standard("1979-11-30T00:00:01+01:00"), "MODIFIED@1979-11-29T23:00:01Z"},
		{"the earliest DOS date in local time stays", FormatAuditTrail, member("1980-01-01T00:00:00+01:00", `"MODIFIED":"1980-01-01T00:00:00Z"`), "MODIFIED@1979-12-31T23:00:00Z"},
		{"a real next run stays", FormatAuditTrail, task("2026-06-03T18:00:00-07:00", "2026-06-03T18:00:00Z"), "NEXTRUN@2026-06-04T01:00:00Z"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := unsetDateEventSummary(unsetDateEvents(t, test.format, test.line)); got != test.want {
				t.Fatalf("events = %s, want %s", got, test.want)
			}
		})
	}
}

// legacyEnvelopeCaseMeta imports each of contents as a legacy audit trail file
// and returns meta.json as it is written.
func legacyEnvelopeCaseMeta(t *testing.T, contents ...string) (*Result, map[string]any) {
	t.Helper()
	caseDir := filepath.Join(t.TempDir(), "case")
	var paths []string
	for index, content := range contents {
		paths = append(paths, writeLogFile(t, fmt.Sprintf("audit-%d.jsonl", index), content))
	}
	result, err := Run(Config{LogPaths: paths, CaseName: "legacy-envelope", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(caseDir, "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]any
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	return result, meta
}

// A file with a proven shift says how many times moved and how many have
// nothing that could prove theirs: they keep their value. The range and row
// counts of the case follow the moved times.
func TestLegacyEnvelopeTimesAreCountedInTheCase(t *testing.T) {
	shifted := legacyEnvelopeRecord("task", `{"type":"scheduled task","name":"a","last_run":"2026-06-02T18:24:07-07:00","next_run":"1899-12-29T16:00:00-08:00"}`, `"LASTRUN":"2026-06-02T18:24:07Z","NEXTRUN":"1899-12-29T16:00:00Z"`)
	unproven := legacyEnvelopeRecord("file", `{"type":"file","path":"C:\\a.exe"}`, `"MODIFIED":"2026-06-02T12:00:00Z"`)
	result, meta := legacyEnvelopeCaseMeta(t, shifted+"\n"+unproven+"\n")

	if got := meta["legacy_envelope_times_moved"]; got != float64(2) {
		t.Errorf("legacy_envelope_times_moved = %v, want 2", got)
	}
	if got := meta["legacy_envelope_times_unchecked"]; got != float64(1) {
		t.Errorf("legacy_envelope_times_unchecked = %v, want 1", got)
	}
	if got, want := meta["min_ts"], "2026-06-02T12:00:00Z"; got != want {
		t.Errorf("min_ts = %v, want %s (the unset next run left the range)", got, want)
	}
	if got, want := meta["max_ts"], "2026-06-03T01:24:07Z"; got != want {
		t.Errorf("max_ts = %v, want %s", got, want)
	}
	if result.TimelineTimedRows != 2 || result.FullyUntimedRows != 0 {
		t.Errorf("timed %d, fully untimed %d, want 2, 0", result.TimelineTimedRows, result.FullyUntimedRows)
	}

	// A second file without a moved time adds nothing: its time may well be
	// right, and nothing in it says otherwise.
	_, meta = legacyEnvelopeCaseMeta(t, shifted+"\n"+unproven+"\n", unproven+"\n")
	if got := meta["legacy_envelope_times_unchecked"]; got != float64(1) {
		t.Errorf("legacy_envelope_times_unchecked of two files = %v, want 1", got)
	}
}

// Without a moved time a file reports nothing, so the output of a UTC host, and
// of a host whose envelopes hold the right instants, stays what it was: no key
// is added, and an envelope time keeps the event ID of its value.
func TestLegacyEnvelopeTimesOfAUTCHostChangeNothing(t *testing.T) {
	const modified = "2026-06-02T12:00:00Z"
	for _, test := range []struct {
		name, object string
	}{
		{"object in UTC", `{"type":"file","path":"C:\\a.exe","file_times":{"modified":"2026-06-02T12:00:00.5Z"}}`},
		{"object with an offset and a right envelope", `{"type":"file","path":"C:\\a.exe","file_times":{"modified":"2026-06-02T14:00:00+02:00"}}`},
		{"no field", `{"type":"file","path":"C:\\a.exe"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			line := legacyEnvelopeRecord("file", test.object, `"MODIFIED":"`+modified+`"`)
			_, meta := legacyEnvelopeCaseMeta(t, line+"\n")
			for _, key := range []string{"legacy_envelope_times_moved", "legacy_envelope_times_unchecked"} {
				if value, exists := meta[key]; exists {
					t.Errorf("%s = %v, want no key", key, value)
				}
			}
			events := unsetDateEvents(t, FormatAuditTrail, line)
			want := timeline.GenerateEventID("unset-dates", "file", "file", "MODIFIED", mustV3TestTime(t, modified))
			if len(events) != 1 || events[0].EventID != want || !events[0].Ts.Equal(mustV3TestTime(t, modified)) {
				t.Errorf("events = %+v, want one at %s with ID %s", events, modified, want)
			}
		})
	}
}

// A live batch whose source falls back to the audit trail parser reads moved
// times like an import. Its metadata, whose encoding is hashed into the batch
// ID, does not change: the counts stay out of it.
func TestLegacyEnvelopeTimeInALiveBatch(t *testing.T) {
	line := legacyEnvelopeRecord("task", `{"type":"scheduled task","name":"a","last_run":"2026-06-02T18:24:07-07:00"}`, `"LASTRUN":"2026-06-02T18:24:07Z"`)
	parsed := parseLiveLine("live", liveLine{
		work:   lineWork{lineNum: 1, line: line, sourceFile: "source.jsonl"},
		format: FormatAuditTrail, source: "source.jsonl",
	}, types.NewRegistry())
	if got, want := unsetDateEventSummary(parsed.events), "LASTRUN@2026-06-03T01:24:07Z"; got != want {
		t.Fatalf("events = %s, want %s", got, want)
	}

	delta := newLiveDelta()
	accumulateLiveParsedLine(&delta, make(map[string]struct{}), parsed)
	encoded, err := json.Marshal(delta)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(encoded)), "envelope") {
		t.Errorf("live batch metadata names the envelope counts: %s", encoded)
	}
}
