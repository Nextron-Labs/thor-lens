package types

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestParseTimestamp(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantOK  bool
		wantStr string
	}{
		{
			name:    "RFC3339",
			input:   "2026-01-08T14:05:07Z",
			wantOK:  true,
			wantStr: "2026-01-08T14:05:07Z",
		},
		{
			name:    "RFC3339Nano",
			input:   "2024-11-14T02:57:15.6139819Z",
			wantOK:  true,
			wantStr: "2024-11-14T02:57:15.6139819Z",
		},
		{
			name:   "Empty",
			input:  "",
			wantOK: false,
		},
		{
			name:   "Invalid",
			input:  "not a timestamp",
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseTimestamp(tt.input)
			if ok != tt.wantOK {
				t.Errorf("parseTimestamp(%q) ok = %v, want %v", tt.input, ok, tt.wantOK)
			}
			if ok && !got.IsZero() {
				// Just verify it parsed something reasonable
				if got.Year() < 1900 || got.Year() > 2200 {
					t.Errorf("parseTimestamp(%q) = %v, unreasonable year", tt.input, got)
				}
			}
		})
	}
}

func TestFileHandler(t *testing.T) {
	// Sample from references/reference-library/samples/file.jsonl (redacted)
	sampleObject := json.RawMessage(`{
		"type": "file",
		"path": "<REDACTED_PATH>\\SecurityHealthSystray.exe",
		"exists": "yes",
		"extension": ".exe",
		"magic_header": "EXE",
		"hashes": {
			"md5": "c740c442fcd81928b072ef4d0634fe53",
			"sha1": "c2f30d61715afea55498207ce25add2eaad8af98",
			"sha256": "8a40f76fb3cc15f052a02b558541478692b29b93e96f1ccd719681c22065ef7e"
		},
		"file_times": {
			"modified": "2024-11-14T02:57:15.6139819Z",
			"accessed": "2024-11-14T02:57:15.6139819Z",
			"created": "2024-11-14T02:57:15.6139819Z"
		},
		"size": 253952
	}`)

	timestamps := map[string]string{
		"ACCESSED": "2024-11-14T02:57:15Z",
		"CREATED":  "2024-11-14T02:57:15Z",
		"MODIFIED": "2024-11-14T02:57:15Z",
	}

	handler := NewRegistry().Get("file")

	// Test timestamp extraction
	ts := handler.ExtractTimestamps(NewObject(sampleObject), timestamps)
	if len(ts) == 0 {
		t.Error("FileHandler.ExtractTimestamps returned empty")
	}

	// THOR audit trail records expose normalized timestamps at the envelope level.
	// The handler should use those canonical values and avoid duplicating nested file_times.
	foundCreated := false
	foundFileTimes := false
	for _, c := range ts {
		if c.TimeKind == "CREATED" {
			foundCreated = true
		}
		if c.Source == "file_times" {
			foundFileTimes = true
		}
	}
	if !foundCreated {
		t.Error("Expected CREATED timestamp from map")
	}
	if foundFileTimes {
		t.Error("Did not expect duplicate timestamps from file_times when root timestamps are present")
	}

	// Test title extraction
	title := handler.ExtractTitle(NewObject(sampleObject))
	if title != "SecurityHealthSystray.exe" {
		t.Errorf("FileHandler.ExtractTitle = %q, want SecurityHealthSystray.exe", title)
	}

	// Test entity extraction
	entity := handler.ExtractEntity(NewObject(sampleObject))
	if entity != "<REDACTED_PATH>\\SecurityHealthSystray.exe" {
		t.Errorf("FileHandler.ExtractEntity = %q, want path", entity)
	}
}

func TestProcessHandler(t *testing.T) {
	// Sample from references/reference-library/samples/process.jsonl (redacted)
	sampleObject := json.RawMessage(`{
		"type": "process",
		"pid": 256,
		"name": "svchost.exe",
		"command": "<REDACTED_PATH>\\svchost.exe -k LocalSystemNetworkRestricted -p -s DsSvc",
		"owner": "<REDACTED_USER>",
		"created": "2026-01-08T14:05:07Z"
	}`)

	timestamps := map[string]string{
		"CREATED":        "2026-01-08T14:05:07Z",
		"IMAGE_ACCESSED": "2025-04-10T05:43:19Z",
	}

	handler := NewRegistry().Get("process")

	// Test timestamp extraction
	ts := handler.ExtractTimestamps(NewObject(sampleObject), timestamps)
	if len(ts) == 0 {
		t.Error("ProcessHandler.ExtractTimestamps returned empty")
	}

	// THOR audit trail records expose normalized timestamps at the envelope level.
	// The handler should use those canonical values and avoid duplicating object.created.
	foundCreated := false
	foundProcessCreated := false
	for _, c := range ts {
		if c.TimeKind == "CREATED" {
			foundCreated = true
		}
		if c.TimeKind == "PROCESS_CREATED" {
			foundProcessCreated = true
		}
	}
	if !foundCreated {
		t.Error("Expected CREATED timestamp from map")
	}
	if foundProcessCreated {
		t.Error("Did not expect duplicate PROCESS_CREATED timestamp when root timestamps are present")
	}

	// Test title extraction
	title := handler.ExtractTitle(NewObject(sampleObject))
	if title != "svchost.exe" {
		t.Errorf("ProcessHandler.ExtractTitle = %q, want svchost.exe", title)
	}

	// Test entity extraction
	entity := handler.ExtractEntity(NewObject(sampleObject))
	if entity != "<REDACTED_PATH>\\svchost.exe -k LocalSystemNetworkRestricted -p -s DsSvc" {
		t.Errorf("ProcessHandler.ExtractEntity = %q, want command", entity)
	}
}

func TestExtractObjectTimestamps(t *testing.T) {
	obj := json.RawMessage(`{
		"type": "process start",
		"process": "C:\\Windows\\System32\\rare.exe",
		"start_times": [
			"2026-01-08T14:05:07.1234567Z",
			"2026-01-08T14:06:07Z"
		],
		"entry": {
			"TIME": "130960800000000000"
		}
	}`)

	ts := ExtractObjectTimestamps(NewObject(obj))
	if len(ts) != 3 {
		t.Fatalf("ExtractObjectTimestamps() produced %d timestamps, want 3", len(ts))
	}

	kinds := map[string]bool{}
	for _, candidate := range ts {
		kinds[candidate.TimeKind] = true
	}
	if !kinds["START_TIMES"] {
		t.Fatalf("expected START_TIMES in %#v", ts)
	}
	if !kinds["ENTRY_TIME"] {
		t.Fatalf("expected ENTRY_TIME in %#v", ts)
	}
}

func TestParseWindowsFiletimeRejectsValuesBeyondInt64Nanoseconds(t *testing.T) {
	const windowsEpochOffset = int64(116444736000000000)
	// The last FILETIME whose Unix nanoseconds still fit in an int64 (2262-04-11).
	const lastRepresentable = windowsEpochOffset + math.MaxInt64/100
	for _, test := range []struct {
		raw    string
		wantOK bool
		want   time.Time
	}{
		{raw: "130960800000000000", wantOK: true, want: time.Date(2016, 1, 1, 0, 0, 0, 0, time.UTC)},
		{raw: strconv.FormatInt(lastRepresentable, 10), wantOK: true, want: time.Unix(0, math.MaxInt64/100*100).UTC()},
		{raw: strconv.FormatInt(lastRepresentable+1, 10)},
		{raw: "300000000000000000"},
		{raw: "9223372036854775807"},
		{raw: strconv.FormatInt(windowsEpochOffset, 10)},
	} {
		got, ok := parseWindowsFiletime(test.raw)
		if ok != test.wantOK || !got.Equal(test.want) {
			t.Errorf("parseWindowsFiletime(%s) = %s, %v; want %s, %v", test.raw, got.Format(time.RFC3339Nano), ok, test.want.Format(time.RFC3339Nano), test.wantOK)
		}
	}

	// 0x7FFFFFFFFFFFFFFF is Windows' "never" value; it must not reach the timeline.
	never := json.RawMessage(`{"type":"Windows user","account_expires_time":"9223372036854775807","last_logon_time":"300000000000000000"}`)
	if candidates := ExtractObjectTimestamps(NewObject(never)); len(candidates) != 0 {
		t.Fatalf("ExtractObjectTimestamps() = %#v, want no candidates for out-of-range FILETIMEs", candidates)
	}
}

func TestRegistryHandler(t *testing.T) {
	sampleObject := json.RawMessage(`{
		"type": "registry value",
		"key": "HKLM\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Run",
		"name": "SecurityHealth",
		"value": "C:\\Windows\\System32\\SecurityHealthSystray.exe"
	}`)

	timestamps := map[string]string{
		"MODIFIED": "2024-11-14T02:57:15Z",
	}

	handler := &RegistryHandler{}

	// Test title extraction
	title := handler.ExtractTitle(NewObject(sampleObject))
	if title != "reg: Run" {
		t.Errorf("RegistryHandler.ExtractTitle = %q, want reg: Run", title)
	}

	// Test entity extraction
	entity := handler.ExtractEntity(NewObject(sampleObject))
	if entity != "HKLM\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Run" {
		t.Errorf("RegistryHandler.ExtractEntity = %q, want key path", entity)
	}

	// Test timestamp extraction
	ts := handler.ExtractTimestamps(NewObject(sampleObject), timestamps)
	if len(ts) != 1 {
		t.Errorf("RegistryHandler.ExtractTimestamps returned %d, want 1", len(ts))
	}
}

func TestRegistryValueEntityIncludesUpToFiveReasonMatches(t *testing.T) {
	handler := &RegistryHandler{}
	obj := json.RawMessage(`{
		"type":"registry value",
		"key":"HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Run\\Updater",
		"value":"powershell.exe -ExecutionPolicy Bypass"
	}`)
	reasons := json.RawMessage(`[
		{
			"summary":"Registry value finding",
			"signature":{"score":70},
			"matched":[
				{"data":"Updater","field":"/key"},
				{"data":"alpha1","field":"/value"},
				{"data":"bravo2","field":"/value"},
				{"data":"charlie3","field":"/value"},
				{"data":"delta4","field":"/value"},
				{"data":"echo5","field":"/value"},
				{"data":"foxtrot6","field":"/value"}
			]
		}
	]`)

	got := handler.ExtractEntityWithReasons(NewObject(obj), reasons)
	want := `HKCU\Software\Microsoft\Windows\CurrentVersion\Run\Updater · alpha1 · bravo2 · charlie3 · delta4 · echo5 · +1 matches`
	if got != want {
		t.Fatalf("ExtractEntityWithReasons() = %q, want %q", got, want)
	}
}

func TestRegistryValueEntityFallsBackToBoundedValue(t *testing.T) {
	handler := &RegistryHandler{}
	obj := json.RawMessage(`{"type":"registry value","key":"HKLM\\Software\\Run\\Updater","value":"cmd.exe /c whoami"}`)
	if got, want := handler.ExtractEntityWithReasons(NewObject(obj), nil), `HKLM\Software\Run\Updater = cmd.exe /c whoami`; got != want {
		t.Fatalf("ExtractEntityWithReasons() = %q, want %q", got, want)
	}
}

func TestEventlogHandlerUsesDisagreeingNativeTimestampAsCanonical(t *testing.T) {
	handler := &EventlogHandler{}
	obj := json.RawMessage(`{
		"type":"eventlog entry",
		"entry":{
			"Provider_Name":"Microsoft-Windows-Security-Auditing",
			"EventID":"4688",
			"TimeCreated_SystemTime":"2026-08-03T18:52:12.751214504Z"
		}
	}`)
	got := handler.ExtractTimestamps(NewObject(obj), map[string]string{"EVENT_TIME": "2026-08-03T20:52:12Z"})
	if len(got) != 1 {
		t.Fatalf("ExtractTimestamps() returned %d candidates, want only the provider-native timestamp", len(got))
	}
	if got[0].TimeKind != "EVENT_TIME_NATIVE" || got[0].Source != "object.entry.TimeCreated_SystemTime" {
		t.Fatalf("native candidate = %#v", got[0])
	}
	if formatted := got[0].Value.UTC().Format(time.RFC3339Nano); formatted != "2026-08-03T18:52:12.751214504Z" {
		t.Fatalf("native timestamp = %q", formatted)
	}
}

func TestEventlogHandlerSuppressesDuplicateNativeTimestamp(t *testing.T) {
	handler := &EventlogHandler{}
	obj := json.RawMessage(`{"type":"eventlog entry","entry":{"TimeCreated_SystemTime":"2026-08-03T18:52:12Z"}}`)
	got := handler.ExtractTimestamps(NewObject(obj), map[string]string{"EVENT_TIME": "2026-08-03T18:52:12Z"})
	if len(got) != 1 || got[0].TimeKind != "EVENT_TIME" {
		t.Fatalf("ExtractTimestamps() = %#v, want one normalized candidate", got)
	}
}

func TestEventlogHandlerBuildsEntityFromHighestScoreReasonAndMatches(t *testing.T) {
	handler := &EventlogHandler{}
	obj := json.RawMessage(`{"type":"eventlog entry","entry":{"Computer":"Win-2025-for-th"}}`)
	reasons := json.RawMessage(`[
		{
			"summary":"YARA rule Defender exclusion",
			"signature":{"score":60},
			"matched":[
				{"data":"Add-MpPreference","field":"/entry/CommandLine"},
				{"data":"ExclusionPath","field":"/entry/CommandLine"}
			]
		},
		{
			"summary":"Sigma rule Suspicious Process By Web Server Process",
			"signature":{"score":70},
			"matched":[
				{"data":{"data":"\\cmd.exe","encoding":"plain"},"field":"/entry/NewProcessName"},
				{"data":{"data":"\\httpd.exe","encoding":"plain"},"field":"/entry/ParentProcessName"},
				{"data":"4688","field":"/entry/EventID"}
			]
		},
		{
			"summary":"Sigma rule Powershell Defender Exclusion",
			"signature":{"score":50},
			"matched":[
				{"data":"Add-MpPreference -ExclusionPath","field":"/entry/CommandLine"}
			]
		}
	]`)

	got := handler.ExtractEntityWithReasons(NewObject(obj), reasons)
	want := `Sigma rule Suspicious Process By Web Server Process · \cmd.exe · \httpd.exe · Add-MpPreference -ExclusionPath · +2 reasons`
	if got != want {
		t.Fatalf("ExtractEntityWithReasons() = %q, want %q", got, want)
	}
}

func TestEventlogHandlerLimitsEntityToFiveMatches(t *testing.T) {
	handler := &EventlogHandler{}
	reasons := json.RawMessage(`[
		{
			"summary":"Sigma rule Many Relevant Strings",
			"signature":{"score":70},
			"matched":[
				{"data":"one","field":"/entry/CommandLine"},
				{"data":"two","field":"/entry/CommandLine"},
				{"data":"three","field":"/entry/CommandLine"},
				{"data":"four","field":"/entry/CommandLine"},
				{"data":"five","field":"/entry/CommandLine"},
				{"data":"six","field":"/entry/CommandLine"}
			]
		}
	]`)

	got := handler.ExtractEntityWithReasons(nil, reasons)
	want := "Sigma rule Many Relevant Strings · one · two · three · four · five · +1 matches"
	if got != want {
		t.Fatalf("ExtractEntityWithReasons() = %q, want %q", got, want)
	}
}

func TestEventlogHandlerReasonEntityFallsBackToObject(t *testing.T) {
	handler := &EventlogHandler{}
	obj := json.RawMessage(`{"type":"eventlog entry","entry":{"Computer":"HOST-1"}}`)
	if got := handler.ExtractEntityWithReasons(NewObject(obj), json.RawMessage(`null`)); got != "HOST-1" {
		t.Fatalf("ExtractEntityWithReasons() = %q, want object fallback", got)
	}
}

func TestLogLineHandlerExtractsKnownSourceTimestamps(t *testing.T) {
	handler := &LogLineHandler{}
	tests := []struct {
		name     string
		line     string
		origin   string
		wantTime string
	}{
		{
			name:     "Apache combined access log",
			line:     `127.0.0.1 - - [03/Aug/2026:20:48:41 +0200] "GET /wp-content/plugins/wp2shell_316380ef/?wppass=whoami HTTP/1.1" 200 12 "-" "curl"`,
			origin:   "File:/mnt/xampp/apache/logs/access.log",
			wantTime: "2026-08-03T18:48:41Z",
		},
		{
			name:     "AnyDesk trace",
			line:     `   info 2026-08-03 18:54:22.141  installer   3596   8596  main - Command Line params: anydesk.exe --install --silent`,
			origin:   `File:/mnt/Users/test/AppData/Roaming/AnyDesk/ad.trace`,
			wantTime: "2026-08-03T18:54:22.141Z",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			obj, err := json.Marshal(map[string]interface{}{
				"type":       "log line",
				"line_index": 1,
				"line":       test.line,
			})
			if err != nil {
				t.Fatal(err)
			}
			references, err := json.Marshal([]map[string]string{{
				"target_id": test.origin, "relation_name": "origin", "relation_type": "derived from",
			}})
			if err != nil {
				t.Fatal(err)
			}
			got := handler.ExtractTimestampsWithReferences(NewObject(obj), map[string]string{}, references)
			if len(got) != 1 {
				t.Fatalf("ExtractTimestamps() returned %d candidates, want 1", len(got))
			}
			if got[0].TimeKind != timeline.ExtractedLogTimeKind {
				t.Fatalf("TimeKind = %q, want %q", got[0].TimeKind, timeline.ExtractedLogTimeKind)
			}
			if formatted := got[0].Value.UTC().Format(time.RFC3339Nano); formatted != test.wantTime {
				t.Fatalf("timestamp = %q, want %q", formatted, test.wantTime)
			}
		})
	}
}

func TestLogLineHandlerExtractsGenericPrefixTimestamps(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	handler := &LogLineHandler{defaultLocation: berlin}
	tests := []struct {
		name       string
		line       string
		references json.RawMessage
		wantTime   string
	}{
		{
			name:     "Windows CBS local time",
			line:     "2026-07-20 11:41:18, Info CBS Starting TrustedInstaller initialization.",
			wantTime: "2026-07-20T09:41:18Z",
		},
		{
			name:     "fractional local time",
			line:     "2026-07-20 10:04:59.895: [INFO] OnDoneLoading",
			wantTime: "2026-07-20T08:04:59.895Z",
		},
		{
			name:     "explicit compact offset",
			line:     "2026-07-20 12:07:07+0200: Installing service...",
			wantTime: "2026-07-20T10:07:07Z",
		},
		{
			name:     "bracketed RFC3339 UTC",
			line:     "[2026-08-03T19:09:19.509Z] detection",
			wantTime: "2026-08-03T19:09:19.509Z",
		},
		{
			name:       "Defender support log is UTC without marker",
			line:       "2026-08-03T19:09:19.509 DETECTION_ADD#2 HackTool:Win32/Test",
			references: json.RawMessage(`[{"target_id":"File:/mnt/ProgramData/Microsoft/Windows Defender/Support/MPLog-20260720-182805.log","relation_name":"origin"}]`),
			wantTime:   "2026-08-03T19:09:19.509Z",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			obj, err := json.Marshal(map[string]interface{}{
				"type": "log line",
				"line": test.line,
			})
			if err != nil {
				t.Fatal(err)
			}
			got := handler.ExtractTimestampsWithReferences(NewObject(obj), nil, test.references)
			if len(got) != 1 {
				t.Fatalf("ExtractTimestampsWithReferences() = %#v, want one candidate", got)
			}
			if got[0].TimeKind != timeline.ExtractedLogTimeKind {
				t.Fatalf("TimeKind = %q, want %q", got[0].TimeKind, timeline.ExtractedLogTimeKind)
			}
			if formatted := got[0].Value.Format(time.RFC3339Nano); formatted != test.wantTime {
				t.Fatalf("timestamp = %q, want %q", formatted, test.wantTime)
			}
		})
	}
}

func TestLogLineHandlerReadsOffsetAfterSpace(t *testing.T) {
	// A UTC default makes a dropped offset visible: the naive reading differs
	// from the correct one by the offset itself.
	handler := &LogLineHandler{defaultLocation: time.UTC}
	tests := []struct {
		name       string
		line       string
		wantTime   string
		wantSource string
	}{
		{
			name:       "compact offset after a space",
			line:       "2026-07-20 11:41:18 +0200 Service started",
			wantTime:   "2026-07-20T09:41:18Z",
			wantSource: "object.line.ymd_prefix.explicit_offset",
		},
		{
			name:       "fractional seconds and extended offset after a space",
			line:       "2026-07-20 11:41:18.123 -05:00 Service started",
			wantTime:   "2026-07-20T16:41:18.123Z",
			wantSource: "object.line.ymd_prefix.explicit_offset",
		},
		{
			name:       "bracketed offset after a space",
			line:       "[2026-07-20 11:41:18 +0200] Service started",
			wantTime:   "2026-07-20T09:41:18Z",
			wantSource: "object.line.ymd_prefix.explicit_offset",
		},
		{
			name:       "hour-only offset attached to the seconds",
			line:       "2026-07-20 11:41:18+02 Service started",
			wantTime:   "2026-07-20T09:41:18Z",
			wantSource: "object.line.ymd_prefix.explicit_offset",
		},
		{
			name:       "dash separator is message text",
			line:       "2026-07-20 11:41:18 - Service started",
			wantTime:   "2026-07-20T11:41:18Z",
			wantSource: "object.line.ymd_prefix.configured_UTC",
		},
		{
			name:       "signed two-digit number after a space is message text",
			line:       "2026-07-20 11:41:18 +12 retries left",
			wantTime:   "2026-07-20T11:41:18Z",
			wantSource: "object.line.ymd_prefix.configured_UTC",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			obj, err := json.Marshal(map[string]string{"type": "log line", "line": test.line})
			if err != nil {
				t.Fatal(err)
			}
			got := handler.ExtractTimestamps(NewObject(obj), nil)
			if len(got) != 1 {
				t.Fatalf("ExtractTimestamps() = %#v, want one candidate", got)
			}
			if formatted := got[0].Value.Format(time.RFC3339Nano); formatted != test.wantTime {
				t.Fatalf("timestamp = %q, want %q", formatted, test.wantTime)
			}
			if got[0].Source != test.wantSource {
				t.Fatalf("Source = %q, want %q", got[0].Source, test.wantSource)
			}
		})
	}
}

// A zone-less wall-clock time that a UTC offset change skips (a gap) or
// repeats (an overlap) is read with the offset in effect before the change,
// as RFC 5545 section 3.3.5 does: a skipped time moves forward by the length
// of the gap, a repeated time is its first occurrence. The expected instants
// follow from the transitions alone; Go's own choice differs with the sign of
// the zone offset. Lord Howe shifts by 30 minutes, and 2045 lies beyond the
// transition table, where the zone's POSIX rule applies.
func TestLogLineHandlerReadsDSTGapsAndOverlapsWithTheOffsetBeforeTheChange(t *testing.T) {
	tests := []struct {
		zone     string
		wall     string
		wantTime string
	}{
		// Europe/Berlin: 2026-03-29 01:00Z +01:00 -> +02:00, 2026-10-25 01:00Z +02:00 -> +01:00.
		{"Europe/Berlin", "2026-03-29 01:59:59", "2026-03-29T00:59:59Z"},
		{"Europe/Berlin", "2026-03-29 02:00:00", "2026-03-29T01:00:00Z"},
		{"Europe/Berlin", "2026-03-29 02:30:00", "2026-03-29T01:30:00Z"},
		{"Europe/Berlin", "2026-03-29 03:00:00", "2026-03-29T01:00:00Z"},
		{"Europe/Berlin", "2026-10-25 01:59:59", "2026-10-24T23:59:59Z"},
		{"Europe/Berlin", "2026-10-25 02:00:00", "2026-10-25T00:00:00Z"},
		{"Europe/Berlin", "2026-10-25 02:30:00", "2026-10-25T00:30:00Z"},
		{"Europe/Berlin", "2026-10-25 02:59:59.250", "2026-10-25T00:59:59.25Z"},
		{"Europe/Berlin", "2026-10-25 03:00:00", "2026-10-25T02:00:00Z"},
		{"Europe/Berlin", "2045-03-26 02:30:00", "2045-03-26T01:30:00Z"},
		{"Europe/Berlin", "2045-10-29 02:30:00", "2045-10-29T00:30:00Z"},
		// America/New_York: 2026-03-08 07:00Z -05:00 -> -04:00, 2026-11-01 06:00Z -04:00 -> -05:00.
		{"America/New_York", "2026-03-08 01:59:59", "2026-03-08T06:59:59Z"},
		{"America/New_York", "2026-03-08 02:30:00", "2026-03-08T07:30:00Z"},
		{"America/New_York", "2026-03-08 03:00:00", "2026-03-08T07:00:00Z"},
		{"America/New_York", "2026-11-01 00:59:59", "2026-11-01T04:59:59Z"},
		{"America/New_York", "2026-11-01 01:30:00", "2026-11-01T05:30:00Z"},
		{"America/New_York", "2026-11-01 02:00:00", "2026-11-01T07:00:00Z"},
		{"America/New_York", "2045-03-12 02:30:00", "2045-03-12T07:30:00Z"},
		{"America/New_York", "2045-11-05 01:30:00", "2045-11-05T05:30:00Z"},
		// Australia/Lord_Howe: 2026-04-04 15:00Z +11:00 -> +10:30, 2026-10-03 15:30Z +10:30 -> +11:00.
		{"Australia/Lord_Howe", "2026-04-05 01:29:59", "2026-04-04T14:29:59Z"},
		{"Australia/Lord_Howe", "2026-04-05 01:45:00", "2026-04-04T14:45:00Z"},
		{"Australia/Lord_Howe", "2026-04-05 02:00:00", "2026-04-04T15:30:00Z"},
		{"Australia/Lord_Howe", "2026-10-04 01:59:59", "2026-10-03T15:29:59Z"},
		{"Australia/Lord_Howe", "2026-10-04 02:15:00", "2026-10-03T15:45:00Z"},
		{"Australia/Lord_Howe", "2026-10-04 02:30:00", "2026-10-03T15:30:00Z"},
	}

	for _, test := range tests {
		t.Run(test.zone+" "+test.wall, func(t *testing.T) {
			location, err := time.LoadLocation(test.zone)
			if err != nil {
				t.Fatal(err)
			}
			handler := &LogLineHandler{defaultLocation: location}
			obj, err := json.Marshal(map[string]string{"type": "log line", "line": test.wall + ", Info CBS Starting"})
			if err != nil {
				t.Fatal(err)
			}
			got := handler.ExtractTimestamps(NewObject(obj), nil)
			if len(got) != 1 {
				t.Fatalf("ExtractTimestamps() = %#v, want one candidate", got)
			}
			if formatted := got[0].Value.Format(time.RFC3339Nano); formatted != test.wantTime {
				t.Errorf("timestamp = %s, want %s", formatted, test.wantTime)
			}
			if want := "object.line.ymd_prefix.configured_" + test.zone; got[0].Source != want {
				t.Errorf("Source = %q, want %q", got[0].Source, want)
			}
		})
	}
}

func TestLogLineHandlerRejectsAmbiguousOrInvalidPrefixTimestamps(t *testing.T) {
	handler := &LogLineHandler{defaultLocation: time.UTC}
	for _, line := range []string{
		"04/01/2024 08:14:48.707 ambiguous numeric date",
		"2026-02-30 12:00:00 impossible date",
		"message contains 2026-08-03 19:09:19 but does not start with it",
	} {
		obj, err := json.Marshal(map[string]string{"type": "log line", "line": line})
		if err != nil {
			t.Fatal(err)
		}
		if got := handler.ExtractTimestamps(NewObject(obj), nil); len(got) != 0 {
			t.Fatalf("line %q produced candidates %#v", line, got)
		}
	}
}

func TestLogLineHandlerRequiresMatchingOrigin(t *testing.T) {
	handler := &LogLineHandler{}
	obj := json.RawMessage(`{"type":"log line","line_index":1,"line":"info 2026-08-03 18:54:22.141 service - ordinary application message"}`)
	references := json.RawMessage(`[{"target_id":"File:/var/log/application.log","relation_name":"origin"}]`)
	if got := handler.ExtractTimestampsWithReferences(NewObject(obj), map[string]string{}, references); len(got) != 0 {
		t.Fatalf("ExtractTimestampsWithReferences() = %#v, want no candidates for unrelated source", got)
	}
}

func TestLogLineHandlerDoesNotParseArbitraryEmbeddedDates(t *testing.T) {
	handler := &LogLineHandler{}
	obj := json.RawMessage(`{"type":"log line","line_index":7,"line":"IOC published 2026-08-03 18:54:22.141 and reviewed [03/Aug/2026:20:48:41 +0200]"}`)
	if got := handler.ExtractTimestamps(NewObject(obj), map[string]string{}); len(got) != 0 {
		t.Fatalf("ExtractTimestamps() = %#v, want no candidates", got)
	}
}

func TestLogLineHandlerPrefersStructuredTimestamp(t *testing.T) {
	handler := &LogLineHandler{}
	obj := json.RawMessage(`{"type":"log line","line_index":1,"line":"127.0.0.1 - - [03/Aug/2026:20:48:41 +0200] \"GET / HTTP/1.1\" 200 1"}`)
	got := handler.ExtractTimestamps(NewObject(obj), map[string]string{"LOG_TIME": "2026-08-03T19:00:00Z"})
	if len(got) != 1 || got[0].TimeKind != "LOG_TIME" || got[0].Source != "timestamps" {
		t.Fatalf("ExtractTimestamps() = %#v, want the structured timestamp only", got)
	}
}

func TestDefaultHandler(t *testing.T) {
	sampleObject := json.RawMessage(`{
		"type": "unknown type",
		"name": "test-entity"
	}`)

	timestamps := map[string]string{
		"TIME": "2026-01-08T14:05:07Z",
	}

	handler := &DefaultHandler{}

	// Test timestamp extraction
	ts := handler.ExtractTimestamps(NewObject(sampleObject), timestamps)
	if len(ts) != 1 {
		t.Errorf("DefaultHandler.ExtractTimestamps returned %d, want 1", len(ts))
	}
	if ts[0].TimeKind != "TIME" {
		t.Errorf("DefaultHandler.ExtractTimestamps[0].TimeKind = %q, want TIME", ts[0].TimeKind)
	}

	// Test title extraction
	title := handler.ExtractTitle(NewObject(sampleObject))
	if title != "unknown type" {
		t.Errorf("DefaultHandler.ExtractTitle = %q, want unknown type", title)
	}

	// Test entity extraction
	entity := handler.ExtractEntity(NewObject(sampleObject))
	if entity != "test-entity" {
		t.Errorf("DefaultHandler.ExtractEntity = %q, want test-entity", entity)
	}
}

// The samples are object shapes from real audit trails whose entity used to be
// empty: kinds without a dedicated handler, and event-log entries (such as ETW
// records read from .etl files) that carry neither message data nor a computer.
func TestEntityFallbacksForKindsWithoutHandler(t *testing.T) {
	registry := NewRegistry()
	tests := []struct {
		name       string
		object     string
		wantEntity string
	}{
		{
			name:       "USN entry file name",
			object:     `{"type":"USN entry","event_time":"2026-08-03T11:09:20.5158635+02:00","filename":"FailoverCluster-Package~31bf3856ad364e35~amd64.cat","reasons":["CLOSE","FILE_DELETE"]}`,
			wantEntity: "FailoverCluster-Package~31bf3856ad364e35~amd64.cat",
		},
		{
			name:       "mutex name",
			object:     `{"type":"mutex","mutex":"\\PendingRenameMutex"}`,
			wantEntity: `\PendingRenameMutex`,
		},
		{
			name:       "event object name",
			object:     `{"type":"event","event":"\\BaseNamedObjects\\WkssvcToAgentStopEvent"}`,
			wantEntity: `\BaseNamedObjects\WkssvcToAgentStopEvent`,
		},
		{
			name:       "DNS cache entry host and address",
			object:     `{"type":"DNS cache entry","host":"ts-frontend.trafficmanager.net","ip":"72.145.35.144"}`,
			wantEntity: "ts-frontend.trafficmanager.net → 72.145.35.144",
		},
		{
			name:       "hosts file entry host and address",
			object:     `{"type":"hosts file entry","host":"zerokelvinac.com","ip":"192.168.56.101"}`,
			wantEntity: "zerokelvinac.com → 192.168.56.101",
		},
		{
			name:       "host without address",
			object:     `{"type":"DNS cache entry","host":"intranet.example"}`,
			wantEntity: "intranet.example",
		},
		{
			name:       "prefetch info executable path",
			object:     `{"type":"prefetch info","executable":{"type":"file","path":"C:\\PROGRAM FILES\\7-ZIP\\7ZG.EXE","exists":"yes"},"execution_count":1,"execution_times":["2025-03-03T04:13:25-08:00"]}`,
			wantEntity: `C:\PROGRAM FILES\7-ZIP\7ZG.EXE`,
		},
		{
			name:       "ETW image load payload field",
			object:     `{"type":"eventlog entry","entry":{"EventID":"0","Provider_Guid":"{2CB15D1D-5FC1-11D2-ABE1-00A0C911F518}","Version":"3","Level":"0","Task":"0","Opcode":"3","Keywords":"0x0","TimeCreated_SystemTime":"2025-03-03T04:32:12.6302002-08:00","Correlation_ActivityID":"{00000000-0000-0000-0000-000000000000}","Execution_ProcessID":"4","Execution_ThreadID":"112","DefaultBase":"0x0","FileName":"\\SystemRoot\\system32\\ntoskrnl.exe","ImageBase":"0xFFFFF8020C800000","ImageSize":"0x1046000","ProcessId":"0","SignatureLevel":"0"}}`,
			wantEntity: `FileName=\SystemRoot\system32\ntoskrnl.exe`,
		},
		{
			name:       "ETW payload text is whitespace-normalized",
			object:     `{"type":"eventlog entry","entry":{"EventID":"1","Provider_Guid":"{00000000-0000-0000-0000-000000000001}","Security_UserID":"S-1-5-18","Status":"0x0","msg":"GetCost failed\n   (hr:0x800704C6)"}}`,
			wantEntity: "msg=GetCost failed (hr:0x800704C6)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			object := json.RawMessage(tt.object)
			handler := registry.Get(getStringField(NewObject(object), "type"))
			if got := handler.ExtractEntity(NewObject(object)); got != tt.wantEntity {
				t.Fatalf("ExtractEntity() = %q, want %q", got, tt.wantEntity)
			}
			if reasonAware, ok := handler.(ReasonAwareTypeHandler); ok {
				if got := reasonAware.ExtractEntityWithReasons(NewObject(object), json.RawMessage(`null`)); got != tt.wantEntity {
					t.Fatalf("ExtractEntityWithReasons() = %q, want %q", got, tt.wantEntity)
				}
			}
		})
	}
}

// Entities that are already set must not change, and the generic handler must
// not label whole log records: read paths re-derive the entity from raw_object,
// which holds the complete line for JSON log v1/v2 and THOR messages, and a
// non-empty derived value replaces the stored one.
func TestEntityFallbacksKeepExistingEntities(t *testing.T) {
	registry := NewRegistry()
	tests := []struct {
		name       string
		objectType string
		object     string
		wantEntity string
	}{
		{
			name:       "generic path keeps precedence over file name",
			objectType: "MFT entry",
			object:     `{"type":"MFT entry","path":"C:\\$AttrDef","size":2560,"dir":false,"filename":"$AttrDef","flags":1}`,
			wantEntity: `C:\$AttrDef`,
		},
		{
			name:       "systemd service keeps command",
			objectType: "systemd service",
			object:     `{"type":"systemd service","command":"/usr/sbin/plymouthd --mode=reboot","run_as_user":"root","unit":{"type":"file","path":"/usr/lib/systemd/system/plymouth-reboot.service"}}`,
			wantEntity: "/usr/sbin/plymouthd --mode=reboot",
		},
		{
			name:       "event-log computer keeps precedence over payload",
			objectType: "eventlog entry",
			object:     `{"type":"eventlog entry","entry":{"Computer":"HOST-1","EventID":"4688","CommandLine":"cmd.exe /c whoami"}}`,
			wantEntity: "HOST-1",
		},
		{
			name:       "ETW record with only numbers, handles and GUIDs stays empty",
			objectType: "eventlog entry",
			object:     `{"type":"eventlog entry","entry":{"EventID":"12","Provider_Guid":"{2A274310-42D5-4019-B816-E4B8C7ABE95C}","Version":"2","Level":"4","Keywords":"0x8000000000000020","Execution_ProcessID":"4","ByteOffset":"0x0","FileKey":"0x0","ProcessKey":"0xFFFFD58BA869C044","ByteLength":"512","Flags":"0x40","StartTime":"7230277","Enabled":"true","Placeholder":"%%1937","Unknown":"-"}}`,
			wantEntity: "",
		},
		{
			name:       "JSON log v3 message line",
			objectType: "message",
			object:     `{"type":"THOR message","meta":{"time":"2026-02-10T07:58:00.1625223Z","level":"Info","module":"Startup","scan_id":"S-Fu0gxxYhzM0","hostname":"EC2AMAZ-7OF8JSO"},"message":"Thor Version: 10.8.0","fields":{},"log_version":"v3.0.0"}`,
			wantEntity: "",
		},
		{
			name:       "JSON log v1 hosts line with an address but no host field",
			objectType: "Hosts",
			object:     `{"time":"2026-03-27T23:26:49Z","hostname":"rune","level":"Info","module":"Hosts","message":"Hosts entry","scanid":"S-zLvlFFhWwmY","entry":"localhost","ip":"127.0.0.1","log_version":"v1.0.0"}`,
			wantEntity: "",
		},
		{
			name:       "JSON log v1 service line with a string executable",
			objectType: "ServiceCheck",
			object:     `{"time":"2026-03-27T23:36:43Z","hostname":"rune","level":"Info","module":"ServiceCheck","message":"Service entry","scanid":"S-tyBKvXTB7cw","unit":"sshd-keygen@","executable":"/usr/libexec/openssh/sshd-keygen","log_version":"v2.0.0"}`,
			wantEntity: "",
		},
		{
			name:       "audit system information record",
			objectType: "system information",
			object:     `{"type":"system information","hostname":"hetzner","domain":"","uptime":13226163000000000,"cpu_count":4,"timezone":"UTC","language":"en_US","system_type":"Server"}`,
			wantEntity: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := registry.Get(tt.objectType).ExtractEntity(NewObject(json.RawMessage(tt.object))); got != tt.wantEntity {
				t.Fatalf("ExtractEntity() = %q, want %q", got, tt.wantEntity)
			}
		})
	}
}

func TestEntityExtractionByObjectType(t *testing.T) {
	registry := NewRegistry()
	tests := []struct {
		name       string
		objectType string
		object     json.RawMessage
		wantEntity string
		wantTitle  string
	}{
		{
			name:       "environment variable",
			objectType: "environment variable",
			object:     json.RawMessage(`{"type":"environment variable","variable":"CommonProgramFiles(x86)","value":"C:\\Program Files (x86)\\Common Files"}`),
			wantEntity: `CommonProgramFiles(x86)=C:\Program Files (x86)\Common Files`,
		},
		{
			name:       "process handle",
			objectType: "process handle",
			object:     json.RawMessage(`{"type":"process handle","name":"\\REGISTRY\\MACHINE\\SOFTWARE","handle":364,"handle_type":"Key"}`),
			wantEntity: `\REGISTRY\MACHINE\SOFTWARE`,
		},
		{
			name:       "process start",
			objectType: "process start",
			object:     json.RawMessage(`{"type":"process start","process":"C:\\Program Files\\Updater.exe"}`),
			wantEntity: `C:\Program Files\Updater.exe`,
			wantTitle:  "Updater.exe",
		},
		{
			name:       "process connection numeric port",
			objectType: "process connection",
			object:     json.RawMessage(`{"type":"process connection","ip":"0.0.0.0","port":49665,"remote_ip":"0.0.0.0","status":"LISTEN"}`),
			wantEntity: "0.0.0.0:49665",
		},
		{
			name:       "Windows service",
			objectType: "Windows service",
			object:     json.RawMessage(`{"type":"Windows service","key_name":"UpdaterSvc","service_name":"Updater Service","image":{"path":"C:\\Program Files\\Updater\\updater.exe"}}`),
			wantEntity: `C:\Program Files\Updater\updater.exe`,
			wantTitle:  "svc: UpdaterSvc",
		},
		{
			name:       "network share",
			objectType: "network share",
			object:     json.RawMessage(`{"type":"network share","name":"ADMIN$","path":"C:\\Windows"}`),
			wantEntity: `ADMIN$ → C:\Windows`,
		},
		{
			name:       "firewall rule",
			objectType: "firewall rule",
			object:     json.RawMessage(`{"type":"firewall rule","name":"Web Server","path":"C:\\web.exe","local_ports":["80","443"],"remote_ports":null,"inbound":true,"protocol":"TCP"}`),
			wantEntity: `Web Server · IN · TCP · local:80,443 · C:\web.exe`,
		},
		{
			name:       "web download",
			objectType: "web download",
			object:     json.RawMessage(`{"type":"web download","url":"https://example.test/download?token=secret","file":{"path":"C:\\Users\\analyst\\Downloads\\tool.exe"}}`),
			wantEntity: `C:\Users\analyst\Downloads\tool.exe`,
		},
		{
			name:       "web page visit keeps URL",
			objectType: "web page visit",
			object:     json.RawMessage(`{"type":"web page visit","url":"https://example.test/page"}`),
			wantEntity: "https://example.test/page",
		},
		{
			name:       "PowerShell module cache command",
			objectType: "PowerShell module analysis cache module entry",
			object:     json.RawMessage(`{"type":"PowerShell module analysis cache module entry","path":"C:\\Modules\\NetTCPIP.psd1","command":"Add-NetRoute"}`),
			wantEntity: "Add-NetRoute",
		},
		{
			name:       "hotfix summary",
			objectType: "hotfix summary",
			object:     json.RawMessage(`{"type":"hotfix summary","last_hotfix":"2025-12-10T00:00:00Z"}`),
			wantEntity: "2025-12-10T00:00:00Z",
		},
		{
			name:       "LSA session",
			objectType: "LSA session",
			object:     json.RawMessage(`{"type":"LSA session","domain":"ACME","user":"analyst","session_type":"RemoteInteractive"}`),
			wantEntity: `ACME\analyst`,
			wantTitle:  "RemoteInteractive",
		},
		{
			name:       "WMI element",
			objectType: "WMI element",
			object:     json.RawMessage(`{"type":"WMI element","event_filter_name":"SCM Event Log Filter","event_consumer_name":"SCM Event Log Consumer","key":"Binding 0"}`),
			wantEntity: "SCM Event Log Filter",
		},
		{
			name:       "event log entry",
			objectType: "eventlog entry",
			object: json.RawMessage(`{
				"type":"eventlog entry",
				"entry":{
					"Provider_Name":"PowerShell",
					"EventID":"400",
					"Data_3":"NewEngineState=Available\nPreviousEngineState=None\nSequenceNumber=13\nHostName=ConsoleHost"
				}
			}`),
			wantEntity: "NewEngineState=Available; PreviousEngineState=None; SequenceNumber=13",
			wantTitle:  "PowerShell [400]",
		},
		{
			name:       "shim cache summary",
			objectType: "shim cache",
			object:     json.RawMessage(`{"type":"shim cache","entries":1024,"last_known_entries":0}`),
			wantEntity: "1024 entries",
		},
		{
			name:       "shim database application",
			objectType: "shim database entry",
			object: json.RawMessage(`{
				"type":"shim database entry",
				"entry":{
					"EXE_APP_NAME":"Adobe Flash Player",
					"EXE_EXE_NAME":"flashplayerplugin_1*.exe"
				}
			}`),
			wantEntity: "Adobe Flash Player | flashplayerplugin_1*.exe",
		},
		{
			name:       "shim database metadata",
			objectType: "shim database entry",
			object:     json.RawMessage(`{"type":"shim database entry","entry":{"DATABASE_ID":"e7c07f663e8d1340977e7f9af3a5a5df"}}`),
			wantEntity: "DATABASE_ID=e7c07f663e8d1340977e7f9af3a5a5df",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := registry.Get(tt.objectType)
			if got := handler.ExtractEntity(NewObject(tt.object)); got != tt.wantEntity {
				t.Fatalf("ExtractEntity() = %q, want %q", got, tt.wantEntity)
			}
			if tt.wantTitle != "" {
				if got := handler.ExtractTitle(NewObject(tt.object)); got != tt.wantTitle {
					t.Fatalf("ExtractTitle() = %q, want %q", got, tt.wantTitle)
				}
			}
		})
	}
}

func TestRegistry(t *testing.T) {
	r := NewRegistry()

	// Test known type
	fileHandler := r.Get("file")
	if _, ok := fileHandler.(*specHandler); !ok {
		t.Error("Registry.Get(file) should return the file row of typeSpecs")
	}

	// Test unknown type - should return default
	unknownHandler := r.Get("unknown-type-xyz")
	if _, ok := unknownHandler.(*DefaultHandler); !ok {
		t.Error("Registry.Get(unknown) should return DefaultHandler")
	}
}

func TestEventIDStability(t *testing.T) {
	// Test that the same inputs always produce the same event ID
	caseName := "test-case"
	objectID := "File:C:\\test.exe"
	objectType := "file"
	timeKind := "CREATED"
	ts, _ := time.Parse(time.RFC3339, "2026-01-08T14:05:07Z")

	// Use the actual timeline package's GenerateEventID
	id1 := timeline.GenerateEventID(caseName, objectID, objectType, timeKind, ts)
	id2 := timeline.GenerateEventID(caseName, objectID, objectType, timeKind, ts)

	if id1 != id2 {
		t.Errorf("Event IDs should be stable: %s != %s", id1, id2)
	}

	// Test that different inputs produce different IDs
	id3 := timeline.GenerateEventID(caseName, objectID, objectType, "MODIFIED", ts)
	if id1 == id3 {
		t.Error("Different time_kind should produce different event ID")
	}
}

func TestSummarizeMultilineTruncatesOnRuneBoundaries(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"short summary", "one\ntwo", "one; two"},
		{"ASCII at the limit", strings.Repeat("a", 200), strings.Repeat("a", 200)},
		{"ASCII over the limit", strings.Repeat("a", 201), strings.Repeat("a", 197) + "..."},
		{
			"two-byte rune straddling the cut",
			strings.Repeat("a", 196) + "äbcdefg",
			strings.Repeat("a", 196) + "ä...",
		},
		{
			"three-byte rune straddling the cut",
			strings.Repeat("a", 195) + "日bcdefghij",
			strings.Repeat("a", 195) + "日b...",
		},
		{
			"four-byte rune straddling the cut",
			strings.Repeat("a", 194) + "😀bcdefghij",
			strings.Repeat("a", 194) + "😀bc...",
		},
		{
			"rune starting right after the kept text",
			strings.Repeat("a", 197) + "日bcdef",
			strings.Repeat("a", 197) + "...",
		},
		{
			"Cyrillic text that fits in 200 characters stays whole",
			strings.Repeat("я", 150),
			strings.Repeat("я", 150),
		},
		{
			"CJK text that fits in 200 characters stays whole",
			strings.Repeat("日本語", 40),
			strings.Repeat("日本語", 40),
		},
		{
			"long Cyrillic text keeps 197 characters",
			strings.Repeat("я", 250),
			strings.Repeat("я", 197) + "...",
		},
		{
			"lines are joined before truncating",
			strings.Repeat("日", 100) + "\n\n" + strings.Repeat("本", 100) + "\nx",
			strings.Repeat("日", 100) + "; " + strings.Repeat("本", 95) + "...",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := summarizeMultiline(tt.input, 3, 200)
			if !utf8.ValidString(got) {
				t.Fatalf("summarizeMultiline() returned invalid UTF-8: %q", got)
			}
			if got != tt.want {
				t.Fatalf("summarizeMultiline() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEventlogHandlerEntityKeepsNonASCIISummaryValid(t *testing.T) {
	text := strings.Repeat("я", 150)
	obj, err := json.Marshal(map[string]any{
		"type":  "eventlog entry",
		"entry": map[string]any{"Data_3": text},
	})
	if err != nil {
		t.Fatalf("marshal object: %v", err)
	}
	got := (&EventlogHandler{}).ExtractEntity(NewObject(obj))
	if !utf8.ValidString(got) {
		t.Fatalf("ExtractEntity() returned invalid UTF-8: %q", got)
	}
	if got != text {
		t.Fatalf("ExtractEntity() = %d runes, want the unmodified %d-rune summary", utf8.RuneCountInString(got), len([]rune(text)))
	}
}
