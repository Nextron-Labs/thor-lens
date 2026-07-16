package timeline

import (
	"testing"
	"time"
)

func TestGenerateEventID(t *testing.T) {
	ts, _ := time.Parse(time.RFC3339, "2026-01-08T14:05:07Z")

	tests := []struct {
		name       string
		caseName   string
		objectID   string
		objectType string
		timeKind   string
		ts         time.Time
	}{
		{
			name:       "file event",
			caseName:   "demo",
			objectID:   "File:C:\\Windows\\notepad.exe",
			objectType: "file",
			timeKind:   "MODIFIED",
			ts:         ts,
		},
		{
			name:       "process event",
			caseName:   "demo",
			objectID:   "628f378a-340b-431a-8fc3-3494e7f14500",
			objectType: "process",
			timeKind:   "CREATED",
			ts:         ts,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Test stability - same inputs produce same output
			id1 := GenerateEventID(tt.caseName, tt.objectID, tt.objectType, tt.timeKind, tt.ts)
			id2 := GenerateEventID(tt.caseName, tt.objectID, tt.objectType, tt.timeKind, tt.ts)

			if id1 != id2 {
				t.Errorf("Event ID not stable: %s != %s", id1, id2)
			}

			// Test length - should be 16 hex chars
			if len(id1) != 16 {
				t.Errorf("Event ID length = %d, want 16", len(id1))
			}

			// Test that it's valid hex
			for _, c := range id1 {
				if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
					t.Errorf("Event ID contains non-hex char: %c", c)
				}
			}
		})
	}
}

func TestGenerateEventID_DifferentInputs(t *testing.T) {
	ts, _ := time.Parse(time.RFC3339, "2026-01-08T14:05:07Z")

	baseID := GenerateEventID("demo", "File:C:\\test.exe", "file", "CREATED", ts)

	// Different case name
	id1 := GenerateEventID("other", "File:C:\\test.exe", "file", "CREATED", ts)
	if id1 == baseID {
		t.Error("Different case name should produce different ID")
	}

	// Different object ID
	id2 := GenerateEventID("demo", "File:C:\\other.exe", "file", "CREATED", ts)
	if id2 == baseID {
		t.Error("Different object ID should produce different ID")
	}

	// Different time kind
	id3 := GenerateEventID("demo", "File:C:\\test.exe", "file", "MODIFIED", ts)
	if id3 == baseID {
		t.Error("Different time kind should produce different ID")
	}

	// Different timestamp
	ts2, _ := time.Parse(time.RFC3339, "2026-01-08T14:05:08Z")
	id4 := GenerateEventID("demo", "File:C:\\test.exe", "file", "CREATED", ts2)
	if id4 == baseID {
		t.Error("Different timestamp should produce different ID")
	}
}

func TestGenerateEventID_PreservesNanoseconds(t *testing.T) {
	ts1, _ := time.Parse(time.RFC3339Nano, "2026-01-08T14:05:07.000000001Z")
	ts2, _ := time.Parse(time.RFC3339Nano, "2026-01-08T14:05:07.000000002Z")

	id1 := GenerateEventID("demo", "File:C:\\test.exe", "file", "CREATED", ts1)
	id2 := GenerateEventID("demo", "File:C:\\test.exe", "file", "CREATED", ts2)

	if id1 == id2 {
		t.Error("Different nanosecond timestamps should produce different IDs")
	}
}

func TestEventStruct(t *testing.T) {
	ts := time.Now().UTC()

	evt := Event{
		EventID:       "abc123def456789a",
		ObjectID:      "File:C:\\test.exe",
		Ts:            ts,
		TsPrecision:   "second",
		TimeKind:      "CREATED",
		ObjectType:    "file",
		Title:         "test.exe",
		Entity:        "C:\\test.exe",
		RawObject:     `{"type":"file"}`,
		RawReasons:    `null`,
		RawReferences: `null`,
	}

	if evt.EventID == "" {
		t.Error("EventID should not be empty")
	}
	if evt.ObjectType != "file" {
		t.Error("ObjectType should be file")
	}
}
