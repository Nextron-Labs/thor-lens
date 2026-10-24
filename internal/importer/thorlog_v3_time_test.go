package importer

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestStandardV3TimestampBasisMatrix(t *testing.T) {
	tests := []struct {
		objectType string
		path       string
		timeKind   string
		timeBasis  string
	}{
		{objectType: "file", path: "file_times.modified", timeKind: "MODIFIED", timeBasis: timeline.TimeBasisArtifact},
		{objectType: "file", path: "wer_info.date", timeKind: "DATE", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "process", path: "created", timeKind: "CREATED", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "process", path: "image.file_times.created", timeKind: "IMAGE_CREATED", timeBasis: timeline.TimeBasisArtifact},
		{objectType: "process start", path: "start_times", timeKind: "START_TIMES", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "Windows service", path: "modified", timeKind: "MODIFIED", timeBasis: timeline.TimeBasisArtifact},
		{objectType: "Linux kernel module", path: "file.file_times.modified", timeKind: "FILE_MODIFIED", timeBasis: timeline.TimeBasisArtifact},
		{objectType: "systemd service", path: "unit.file_times.modified", timeKind: "UNIT_MODIFIED", timeBasis: timeline.TimeBasisArtifact},
		{objectType: "scheduled task", path: "last_run", timeKind: "LASTRUN", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "scheduled task", path: "next_run", timeKind: "NEXTRUN", timeBasis: timeline.TimeBasisScheduled},
		{objectType: "registry value", path: "modified", timeKind: "MODIFIED", timeBasis: timeline.TimeBasisArtifact},
		{objectType: "MS Office connection cache entry", path: "modified", timeKind: "MODIFIED", timeBasis: timeline.TimeBasisArtifact},
		{objectType: "LSA session", path: "logon_time", timeKind: "LOGON_TIME", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "Windows user", path: "last_logon", timeKind: "LAST_LOGON", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "web page visit", path: "time", timeKind: "TIME", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "AmCache entry", path: "first_run", timeKind: "FIRST_RUN", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "shim cache entry", path: "timestamp", timeKind: "TIMESTAMP", timeBasis: timeline.TimeBasisArtifact},
		{objectType: "user profile", path: "modified", timeKind: "MODIFIED", timeBasis: timeline.TimeBasisArtifact},
		{objectType: "hotfix summary", path: "last_hotfix", timeKind: "LAST_HOTFIX", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "end of life report", path: "end_of_life", timeKind: "END_OF_LIFE", timeBasis: timeline.TimeBasisScheduled},
		{objectType: "MFT entry", path: "changed", timeKind: "CHANGED", timeBasis: timeline.TimeBasisArtifact},
		{objectType: "USN entry", path: "event_time", timeKind: "EVENT_TIME", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "SRUM Resource Usage Entry", path: "timestamp", timeKind: "TIMESTAMP", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "prefetch info", path: "execution_times", timeKind: "EXECUTION_TIMES", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "eBPF program", path: "load_time", timeKind: "LOAD_TIME", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "DetectionAdd MPLog entry", path: "time", timeKind: "TIME", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "journal log entry", path: "time", timeKind: "TIME", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "quarantine event", path: "timestamp", timeKind: "TIMESTAMP", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "KnowledgeDB entry", path: "started", timeKind: "STARTED", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "User Access Log Entry", path: "last_access", timeKind: "LAST_ACCESS", timeBasis: timeline.TimeBasisOccurrence},
		{objectType: "system information", path: "platform.installed_on", timeKind: "INSTALLED_ON", timeBasis: timeline.TimeBasisArtifact},
	}

	for _, test := range tests {
		t.Run(test.objectType+"/"+test.path, func(t *testing.T) {
			var found standardV3TimestampSpec
			foundMapping := false
			for _, spec := range standardV3TimestampSpecs[test.objectType] {
				if strings.Join(spec.Path, ".") == test.path {
					found = spec
					foundMapping = true
					break
				}
			}
			if !foundMapping {
				t.Fatalf("no mapping for %s.%s", test.objectType, test.path)
			}
			if found.TimeKind != test.timeKind || found.TimeBasis != test.timeBasis {
				t.Fatalf("mapping = (%q, %q), want (%q, %q)", found.TimeKind, found.TimeBasis, test.timeKind, test.timeBasis)
			}
		})
	}
}

func TestStandardV3SentinelTimestamps(t *testing.T) {
	for _, value := range []string{
		"0001-01-01T00:00:00Z",
		"1601-01-01T00:00:00Z",
		"1899-12-30T00:00:00Z",
		"1970-01-01T00:00:00Z",
		"1999-11-30T00:00:00Z",
	} {
		if !isStandardV3SentinelTimestamp(mustV3TestTime(t, value)) {
			t.Errorf("isStandardV3SentinelTimestamp(%s) = false, want true", value)
		}
	}
	if isStandardV3SentinelTimestamp(mustV3TestTime(t, "1970-01-01T00:00:01Z")) {
		t.Fatal("non-sentinel timestamp was rejected")
	}
}

// THOR writes an unset (zero) Windows FILETIME as 2185-07-21T23:34:33.709551616Z,
// for example for the target times in LNK link information.
func TestThorUnsetFiletimeIsSentinel(t *testing.T) {
	if !isStandardV3SentinelTimestamp(mustV3TestTime(t, "2185-07-21T23:34:33.709551616Z")) {
		t.Fatal("THOR's unset FILETIME is not treated as a sentinel")
	}
	for _, value := range []string{"2185-07-21T23:34:33.709551615Z", "2185-07-21T23:34:33Z", "2185-07-21T00:00:00Z"} {
		if isStandardV3SentinelTimestamp(mustV3TestTime(t, value)) {
			t.Errorf("isStandardV3SentinelTimestamp(%s) = true, want false", value)
		}
	}

	line := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:33Z","hostname":"HOST1","module":"Filescan","scan_id":"scan-1"},"message":"File assessment","subject":{"type":"file","path":"C:\\Users\\Public\\Desktop\\example.lnk","file_times":{"modified":"2185-07-21T23:34:33.709551616Z","created":"2026-04-28T19:04:26Z"}}}`
	events, err := processThorLogLine("case-a", line)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(events) != 1 || events[0].TimeKind != "CREATED" || !events[0].Ts.Equal(mustV3TestTime(t, "2026-04-28T19:04:26Z")) {
		t.Fatalf("events = %#v, want only CREATED", events)
	}
}

func TestProcessV3AssessmentSeparatesObservationFromTimeline(t *testing.T) {
	line := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:33.4165627Z","hostname":"HOST1","level":"Notice","module":"NamedPipe","scan_id":"scan-1"},"message":"Named pipe assessment","score":25,"subject":{"type":"named pipe","pipe":"\\\\.\\pipe\\example"},"reasons":[]}`

	events, err := processThorLogLine("case-a", line)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("processThorLogLine() produced %d events, want 1", len(events))
	}

	evt := events[0]
	if evt.TimeKind != timeline.UntimedTimeKind || evt.TimeBasis != timeline.TimeBasisNone {
		t.Fatalf("time = (%q, %q), want (%q, %q)", evt.TimeKind, evt.TimeBasis, timeline.UntimedTimeKind, timeline.TimeBasisNone)
	}
	if !evt.Ts.Equal(timeline.UntimedTimestamp()) {
		t.Fatalf("Ts = %s, want untimed sentinel", evt.Ts)
	}
	wantObserved := mustV3TestTime(t, "2026-08-22T10:41:33.4165627Z")
	if evt.ObservedAt == nil || !evt.ObservedAt.Equal(wantObserved) {
		t.Fatalf("ObservedAt = %v, want %s", evt.ObservedAt, wantObserved)
	}
	if evt.Module != "NamedPipe" || evt.ScanID != "scan-1" || evt.RecordKind != "assessment" {
		t.Fatalf("provenance = module %q scan %q kind %q", evt.Module, evt.ScanID, evt.RecordKind)
	}
}

func TestProcessV3FileUsesOnlyExplicitArtifactTimes(t *testing.T) {
	line := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:33Z","hostname":"HOST1","module":"Files","scan_id":"scan-1"},"message":"File assessment","subject":{"type":"file","path":"C:\\Temp\\sample.exe","file_times":{"created":"2026-01-08T14:05:07Z","modified":"2026-01-08T14:06:07.123Z","accessed":"1601-01-01T00:00:00Z"},"pe_info":{"creation_timestamp":"2025-01-01T00:00:00Z"},"link_info":{"created":"2024-01-01T00:00:00Z"}}}`

	events, err := processThorLogLine("case-a", line)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("processThorLogLine() produced %d events, want CREATED and MODIFIED only", len(events))
	}

	wants := []struct {
		kind      string
		value     string
		precision string
	}{
		{kind: "CREATED", value: "2026-01-08T14:05:07Z", precision: "second"},
		{kind: "MODIFIED", value: "2026-01-08T14:06:07.123Z", precision: "nanosecond"},
	}
	for i, want := range wants {
		if events[i].TimeKind != want.kind || events[i].TimeBasis != timeline.TimeBasisArtifact {
			t.Fatalf("event[%d] time = (%q, %q), want (%q, %q)", i, events[i].TimeKind, events[i].TimeBasis, want.kind, timeline.TimeBasisArtifact)
		}
		if !events[i].Ts.Equal(mustV3TestTime(t, want.value)) {
			t.Fatalf("event[%d].Ts = %s, want %s", i, events[i].Ts, want.value)
		}
		if events[i].TsPrecision != want.precision {
			t.Fatalf("event[%d].TsPrecision = %q, want %q", i, events[i].TsPrecision, want.precision)
		}
	}
}

func TestProcessV3ProcessStartSortsAndDeduplicatesOccurrenceTimes(t *testing.T) {
	line := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:33Z","hostname":"HOST1","module":"ProcessCheck","scan_id":"scan-1"},"message":"Process start assessment","subject":{"type":"process start","process":"C:\\Windows\\example.exe","start_times":["2026-01-08T14:06:07Z","2026-01-08T14:05:07.1234567Z","2026-01-08T14:06:07Z"]}}`

	events, err := processThorLogLine("case-a", line)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("processThorLogLine() produced %d events, want 2 unique start times", len(events))
	}
	for i, want := range []string{"2026-01-08T14:05:07.1234567Z", "2026-01-08T14:06:07Z"} {
		if events[i].TimeKind != "START_TIMES" || events[i].TimeBasis != timeline.TimeBasisOccurrence {
			t.Fatalf("event[%d] time = (%q, %q), want START_TIMES occurrence", i, events[i].TimeKind, events[i].TimeBasis)
		}
		if !events[i].Ts.Equal(mustV3TestTime(t, want)) {
			t.Fatalf("event[%d].Ts = %s, want %s", i, events[i].Ts, want)
		}
	}
}

func TestProcessV3EventlogPrefersProviderNativeOccurrenceTime(t *testing.T) {
	line := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:33Z","hostname":"HOST1","module":"Eventlog","scan_id":"scan-1"},"message":"Eventlog assessment","subject":{"type":"eventlog entry","time":"2026-01-08T12:00:00Z","entry":{"EventID":"4688","Provider_Name":"Microsoft-Windows-Security-Auditing","TimeCreated_SystemTime":"2026-01-08T14:05:07.1234567Z"}}}`

	events, err := processThorLogLine("case-a", line)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("processThorLogLine() produced %d events, want only provider-native event time", len(events))
	}
	evt := events[0]
	if evt.TimeKind != "EVENT_TIME_NATIVE" || evt.TimeBasis != timeline.TimeBasisOccurrence {
		t.Fatalf("time = (%q, %q), want EVENT_TIME_NATIVE occurrence", evt.TimeKind, evt.TimeBasis)
	}
	if !evt.Ts.Equal(mustV3TestTime(t, "2026-01-08T14:05:07.1234567Z")) {
		t.Fatalf("Ts = %s, want provider-native timestamp", evt.Ts)
	}
}

func TestProcessV3EventlogUsesV3SchemaTimeWithoutNativeField(t *testing.T) {
	line := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:33Z","hostname":"HOST1","module":"Eventlog","scan_id":"scan-1"},"message":"Eventlog assessment","subject":{"type":"eventlog entry","event_id":4688,"time":"2026-01-08T14:05:07.1234567Z","channel":"Security","entry":{}}}`

	events, err := processThorLogLine("case-a", line)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(events) != 1 || events[0].TimeKind != "EVENT_TIME" || events[0].TimeBasis != timeline.TimeBasisOccurrence {
		t.Fatalf("events = %#v, want EVENT_TIME occurrence", events)
	}
	if !events[0].Ts.Equal(mustV3TestTime(t, "2026-01-08T14:05:07.1234567Z")) {
		t.Fatalf("Ts = %s, want schema event time", events[0].Ts)
	}
}

func TestProcessV3ScheduledTaskClassifiesOccurrenceAndScheduledTimes(t *testing.T) {
	line := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:33Z","hostname":"HOST1","module":"Tasks","scan_id":"scan-1"},"message":"Task assessment","subject":{"type":"scheduled task","name":"Example","last_run":"2026-01-08T14:05:07Z","next_run":"2026-09-01T00:00:00Z"}}`

	events, err := processThorLogLine("case-a", line)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("processThorLogLine() produced %d events, want 2", len(events))
	}
	if events[0].TimeKind != "LASTRUN" || events[0].TimeBasis != timeline.TimeBasisOccurrence {
		t.Fatalf("last run = (%q, %q), want LASTRUN occurrence", events[0].TimeKind, events[0].TimeBasis)
	}
	if events[1].TimeKind != "NEXTRUN" || events[1].TimeBasis != timeline.TimeBasisScheduled {
		t.Fatalf("next run = (%q, %q), want NEXTRUN scheduled", events[1].TimeKind, events[1].TimeBasis)
	}
}

func TestProcessV3ScheduledTaskFiltersKnownSentinels(t *testing.T) {
	line := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:33Z","hostname":"HOST1","module":"Tasks","scan_id":"scan-1"},"message":"Task assessment","subject":{"type":"scheduled task","name":"Never run","last_run":"1999-11-30T00:00:00Z","next_run":"1899-12-30T00:00:00Z"}}`

	events, err := processThorLogLine("case-a", line)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(events) != 1 || events[0].TimeKind != timeline.UntimedTimeKind || events[0].TimeBasis != timeline.TimeBasisNone {
		t.Fatalf("events = %#v, want one untimed event", events)
	}
}

func TestProcessV3LogLineUsesOriginContextForStrictTimestampGrammar(t *testing.T) {
	withOrigin := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:33Z","hostname":"HOST1","module":"Logscan","scan_id":"scan-1"},"message":"AnyDesk trace finding","subject":{"type":"log line","line_index":75,"line":"   info 2026-04-28 19:11:05.883 gsvc Connecting"},"context":[{"object":{"type":"file","path":"C:\\ProgramData\\AnyDesk\\ad_svc.trace"},"relations":[{"relation_type":"derived from","relation_name":"origin","unique":true}]}]}`
	withoutOrigin := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:33Z","hostname":"HOST1","module":"Logscan","scan_id":"scan-1"},"message":"Unattributed log line","subject":{"type":"log line","line_index":75,"line":"   info 2026-04-28 19:11:05.883 gsvc Connecting"}}`

	timed, err := processThorLogLine("case-a", withOrigin)
	if err != nil {
		t.Fatalf("processThorLogLine(with origin) error = %v", err)
	}
	if len(timed) != 1 || timed[0].TimeKind != timeline.ExtractedLogTimeKind || timed[0].TimeBasis != timeline.TimeBasisOccurrence {
		t.Fatalf("timed event = %#v, want extracted occurrence time", timed)
	}
	if !timed[0].Ts.Equal(mustV3TestTime(t, "2026-04-28T19:11:05.883Z")) {
		t.Fatalf("Ts = %s, want AnyDesk UTC timestamp", timed[0].Ts)
	}
	if timed[0].RawReferences == "" {
		t.Fatal("RawReferences is empty, want adapted origin reference")
	}

	untimed, err := processThorLogLine("case-a", withoutOrigin)
	if err != nil {
		t.Fatalf("processThorLogLine(without origin) error = %v", err)
	}
	if len(untimed) != 1 || untimed[0].TimeKind != timeline.UntimedTimeKind {
		t.Fatalf("event without origin = %#v, want untimed", untimed)
	}
}

func TestProcessV3MessageIsObservationOnly(t *testing.T) {
	line := `{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:41:33.4165627Z","hostname":"HOST1","level":"Info","module":"Startup","scan_id":"scan-1"},"message":"THOR finished","fields":{"end_time":"2026-08-22T10:45:00Z"}}`

	events, err := processThorLogLine("case-a", line)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("processThorLogLine() produced %d events, want 1", len(events))
	}
	evt := events[0]
	if evt.TimeKind != timeline.UntimedTimeKind || evt.TimeBasis != timeline.TimeBasisNone || evt.RecordKind != "message" {
		t.Fatalf("message time/kind = (%q, %q, %q), want UNTIMED none message", evt.TimeKind, evt.TimeBasis, evt.RecordKind)
	}
	if evt.ObservedAt == nil || !evt.ObservedAt.Equal(mustV3TestTime(t, "2026-08-22T10:41:33.4165627Z")) {
		t.Fatalf("ObservedAt = %v, want meta.time", evt.ObservedAt)
	}
}

func TestProcessV3DoesNotSearchUnmappedTimestampFields(t *testing.T) {
	line := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:33Z","hostname":"HOST1","module":"Mutex","scan_id":"scan-1"},"message":"Mutex assessment","subject":{"type":"mutex","mutex":"example","timestamp":"2026-01-08T14:05:07Z"}}`

	events, err := processThorLogLine("case-a", line)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(events) != 1 || events[0].TimeKind != timeline.UntimedTimeKind {
		t.Fatalf("events = %#v, want unmapped object to remain untimed", events)
	}
}

func TestProcessV3HotfixUsesOccurrenceBasis(t *testing.T) {
	line := `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:33Z","hostname":"HOST1","module":"Patches","scan_id":"scan-1"},"message":"Hotfix summary","subject":{"type":"hotfix summary","last_hotfix":"2026-04-16T00:00:00Z"}}`

	events, err := processThorLogLine("case-a", line)
	if err != nil {
		t.Fatalf("processThorLogLine() error = %v", err)
	}
	if len(events) != 1 || events[0].TimeKind != "LAST_HOTFIX" || events[0].TimeBasis != timeline.TimeBasisOccurrence {
		t.Fatalf("events = %#v, want LAST_HOTFIX occurrence", events)
	}
}

// Times at the edges of the years 0 to 9999 in UTC reach the timeline row as
// before: storage normalization makes an unstorable subject time an
// INVALID_OUT_OF_RANGE row and drops an unstorable meta.time, and THOR's unset
// times (#136) stay sentinels. Every row leaves the importer encodable.
func TestProcessV3BoundaryTimesLeaveEncodableRows(t *testing.T) {
	const line = `{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":%q,"hostname":"HOST1","module":"Filescan","scan_id":"scan-1"},"message":"File assessment","subject":{"type":"file","path":"C:\\Temp\\a.exe","file_times":{"modified":%q}}}`
	const observed = "2026-08-22T10:41:33Z"
	for _, test := range []struct {
		metaTime, modified string
		wantKind           string
		wantObserved       bool
	}{
		{metaTime: "0000-01-01T00:00:00+01:00", modified: "0000-01-01T00:00:00+01:00", wantKind: storage.InvalidOutOfRangeTimeKind},
		{metaTime: "0000-01-01T00:00:00-01:00", modified: "0000-01-01T00:00:00-01:00", wantKind: storage.InvalidOutOfRangeTimeKind},
		{metaTime: "9999-12-31T23:59:59-01:00", modified: "9999-12-31T23:59:59-01:00", wantKind: storage.InvalidOutOfRangeTimeKind},
		{metaTime: "9999-12-31T23:59:59+01:00", modified: "9999-12-31T23:59:59+01:00", wantKind: storage.InvalidOutOfRangeTimeKind},
		{metaTime: observed, modified: "0001-01-01T00:00:00Z", wantKind: timeline.UntimedTimeKind, wantObserved: true},
		{metaTime: observed, modified: "2185-07-21T23:34:33.709551616Z", wantKind: timeline.UntimedTimeKind, wantObserved: true},
	} {
		events, err := processThorLogLine("case-a", fmt.Sprintf(line, test.metaTime, test.modified))
		if err != nil || len(events) != 1 {
			t.Errorf("meta.time %s, modified %s: %d events, error %v; want one event", test.metaTime, test.modified, len(events), err)
			continue
		}
		event := events[0]
		storage.NormalizeEventTimestamps(&event)
		if event.TimeKind != test.wantKind || (event.ObservedAt != nil) != test.wantObserved {
			t.Errorf("meta.time %s, modified %s: time kind %s, observed_at %v; want %s, observed_at kept %t",
				test.metaTime, test.modified, event.TimeKind, event.ObservedAt, test.wantKind, test.wantObserved)
		}
		if _, err := json.Marshal(event); err != nil {
			t.Errorf("meta.time %s, modified %s: row cannot be encoded: %v", test.metaTime, test.modified, err)
		}
	}
}

func mustV3TestTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		t.Fatalf("parse test timestamp %q: %v", value, err)
	}
	return parsed.UTC()
}
