package types

import (
	"encoding/json"
	"testing"
	"time"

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

	handler := &FileHandler{}

	// Test timestamp extraction
	ts := handler.ExtractTimestamps(sampleObject, timestamps)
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
	title := handler.ExtractTitle(sampleObject)
	if title != "SecurityHealthSystray.exe" {
		t.Errorf("FileHandler.ExtractTitle = %q, want SecurityHealthSystray.exe", title)
	}

	// Test entity extraction
	entity := handler.ExtractEntity(sampleObject)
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

	handler := &ProcessHandler{}

	// Test timestamp extraction
	ts := handler.ExtractTimestamps(sampleObject, timestamps)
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
	title := handler.ExtractTitle(sampleObject)
	if title != "svchost.exe" {
		t.Errorf("ProcessHandler.ExtractTitle = %q, want svchost.exe", title)
	}

	// Test entity extraction
	entity := handler.ExtractEntity(sampleObject)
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

	ts := ExtractObjectTimestamps(obj)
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
	title := handler.ExtractTitle(sampleObject)
	if title != "reg: Run" {
		t.Errorf("RegistryHandler.ExtractTitle = %q, want reg: Run", title)
	}

	// Test entity extraction
	entity := handler.ExtractEntity(sampleObject)
	if entity != "HKLM\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Run" {
		t.Errorf("RegistryHandler.ExtractEntity = %q, want key path", entity)
	}

	// Test timestamp extraction
	ts := handler.ExtractTimestamps(sampleObject, timestamps)
	if len(ts) != 1 {
		t.Errorf("RegistryHandler.ExtractTimestamps returned %d, want 1", len(ts))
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
	ts := handler.ExtractTimestamps(sampleObject, timestamps)
	if len(ts) != 1 {
		t.Errorf("DefaultHandler.ExtractTimestamps returned %d, want 1", len(ts))
	}
	if ts[0].TimeKind != "TIME" {
		t.Errorf("DefaultHandler.ExtractTimestamps[0].TimeKind = %q, want TIME", ts[0].TimeKind)
	}

	// Test title extraction
	title := handler.ExtractTitle(sampleObject)
	if title != "unknown type" {
		t.Errorf("DefaultHandler.ExtractTitle = %q, want unknown type", title)
	}

	// Test entity extraction
	entity := handler.ExtractEntity(sampleObject)
	if entity != "test-entity" {
		t.Errorf("DefaultHandler.ExtractEntity = %q, want test-entity", entity)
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
			if got := handler.ExtractEntity(tt.object); got != tt.wantEntity {
				t.Fatalf("ExtractEntity() = %q, want %q", got, tt.wantEntity)
			}
			if tt.wantTitle != "" {
				if got := handler.ExtractTitle(tt.object); got != tt.wantTitle {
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
	if _, ok := fileHandler.(*FileHandler); !ok {
		t.Error("Registry.Get(file) should return FileHandler")
	}

	// Test unknown type - should return default
	unknownHandler := r.Get("unknown-type-xyz")
	if _, ok := unknownHandler.(*DefaultHandler); !ok {
		t.Error("Registry.Get(unknown) should return DefaultHandler")
	}
}

func TestTimestampExtractionFromNestedObject(t *testing.T) {
	sampleObject := json.RawMessage(`{
		"type": "file",
		"path": "test.exe",
		"file_times": {
			"modified": "2024-11-14T02:57:15Z",
			"accessed": "2024-11-14T02:57:16Z",
			"created": "2024-11-14T02:57:17Z"
		}
	}`)

	candidates := getNestedTimestamps(sampleObject, "file_times")
	if len(candidates) != 3 {
		t.Errorf("getNestedTimestamps returned %d candidates, want 3", len(candidates))
	}

	// Check that we got the expected prefixed time kinds
	kinds := make(map[string]bool)
	for _, c := range candidates {
		kinds[c.TimeKind] = true
		if c.Source != "file_times" {
			t.Errorf("Expected source file_times, got %s", c.Source)
		}
	}

	expectedKinds := []string{"FILE_TIMES_MODIFIED", "FILE_TIMES_ACCESSED", "FILE_TIMES_CREATED"}
	for _, k := range expectedKinds {
		if !kinds[k] {
			t.Errorf("Missing expected time kind: %s", k)
		}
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
