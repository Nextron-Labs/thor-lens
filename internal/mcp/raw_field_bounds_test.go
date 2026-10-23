package mcp

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// defaultRawFieldBytes is the default max_raw_bytes: 32 KiB per raw_* field.
const defaultRawFieldBytes = 32 * 1024

// largeLogLines returns count untimed log-line records of one origin file whose
// line is lineBytes long.
func largeLogLines(count, lineBytes int) []string {
	origin := `[{"target_id":"File:C:\\logs\\large.log","relation_name":"origin"}]`
	lines := make([]string, 0, count)
	for index := range count {
		lines = append(lines, fmt.Sprintf(`{"id":"large-line-%d","object":{"type":"log line","line_index":%d,"line":"%s"},"timestamps":{},"reasons":null,"references":%s}`,
			index, index, strings.Repeat("L", lineBytes), origin))
	}
	return lines
}

// assertRawFieldCut checks that a raw field longer than maxBytes is its first
// bytes followed by the population tools' marker, maxBytes long in all, and
// that a shorter field, or any field when maxBytes is 0, is complete.
func assertRawFieldCut(t *testing.T, name, got, complete string, maxBytes int) {
	t.Helper()
	if maxBytes == 0 || len(complete) <= maxBytes {
		if got != complete {
			t.Errorf("%s is %d bytes, want the complete %d bytes", name, len(got), len(complete))
		}
		return
	}
	marker := fmt.Sprintf("...[truncated sha256=%x bytes=%d]", sha256.Sum256([]byte(complete)), len(complete))
	want := complete[:maxBytes-len(marker)] + marker
	if got != want {
		t.Errorf("%s is %d bytes ending in %q; want %d bytes: the first %d bytes of the %d-byte field and %q",
			name, len(got), got[max(0, len(got)-120):], maxBytes, maxBytes-len(marker), len(complete), marker)
	}
}

// A YARA match on a rules file made one get_event result 743 KB. Each raw_*
// field is cut to max_raw_bytes (32 KiB by default) and says so with the
// marker the population tools use; max_raw_bytes 0 returns the complete
// fields.
func TestGetEventTruncatesHugeRawFieldsWithMarker(t *testing.T) {
	const contentBytes = 300 * 1024
	handler := newContractHandlerFromContent(t, largeAuditTrailLine("huge.bin", contentBytes)+"\n", "")
	eventID := eventIDForObject(t, handler, `file:C:\Temp\huge.bin`)
	complete, err := handler.query.GetEventDetail(eventID)
	if err != nil {
		t.Fatal(err)
	}
	if len(complete.RawObject) < contentBytes || len(complete.RawRecord) < contentBytes || complete.RawReasons == "" {
		t.Fatalf("fixture: raw_object %d, raw_record %d, raw_reasons %d bytes", len(complete.RawObject), len(complete.RawRecord), len(complete.RawReasons))
	}

	for _, test := range []struct {
		name      string
		arguments map[string]any
		maxBytes  int // 0: complete
	}{
		{"default", map[string]any{"event_id": eventID}, defaultRawFieldBytes},
		{"max_raw_bytes 1024", map[string]any{"event_id": eventID, "max_raw_bytes": 1024}, 1024},
		{"max_raw_bytes 0", map[string]any{"event_id": eventID, "max_raw_bytes": 0}, 0},
	} {
		result := dispatchTool(t, handler, "get_event", test.arguments)
		if result.IsError || result.RPCError != "" {
			t.Errorf("get_event %s failed: %.300q", test.name, result.Text)
			continue
		}
		var event EventDetailResponse
		if err := json.Unmarshal([]byte(result.Text), &event); err != nil {
			t.Fatalf("decode get_event %s: %v", test.name, err)
		}
		assertRawFieldCut(t, "get_event "+test.name+" raw_object", event.RawObject, complete.RawObject, test.maxBytes)
		assertRawFieldCut(t, "get_event "+test.name+" raw_record", event.RawRecord, complete.RawRecord, test.maxBytes)
		assertRawFieldCut(t, "get_event "+test.name+" raw_reasons", event.RawReasons, complete.RawReasons, test.maxBytes)
		if event.EventID != eventID || event.Title != complete.Title {
			t.Errorf("get_event %s: event %s %q, want %s %q", test.name, event.EventID, event.Title, eventID, complete.Title)
		}
	}
}

// get_events_by_ids and get_log_line_neighborhood cut their raw fields the
// same way, so a few large events no longer exceed the result bound.
func TestEventListToolsTruncateHugeRawFields(t *testing.T) {
	lines := largeLogLines(3, 40*1024)
	for index := range 5 {
		lines = append(lines, largeAuditTrailLine(fmt.Sprintf("large-%d.bin", index), 100*1024))
	}
	handler := newContractHandlerFromContent(t, strings.Join(lines, "\n")+"\n", "")
	large := make([]any, 0, 5)
	for index := range 5 {
		large = append(large, eventIDForObject(t, handler, fmt.Sprintf(`file:C:\Temp\large-%d.bin`, index)))
	}
	complete := func(eventID string) (rawObject, rawRecord string) {
		t.Helper()
		event, err := handler.query.GetEventDetail(eventID)
		if err != nil {
			t.Fatal(err)
		}
		return event.RawObject, event.RawRecord
	}

	// Two 100 KiB events: 400 KiB of raw fields, 128 KiB once cut.
	for _, test := range []struct {
		name      string
		arguments map[string]any
		maxBytes  int
	}{
		{"default", map[string]any{"event_ids": large[:2]}, defaultRawFieldBytes},
		{"max_raw_bytes 2048", map[string]any{"event_ids": large[:2], "max_raw_bytes": 2048}, 2048},
	} {
		result := dispatchTool(t, handler, "get_events_by_ids", test.arguments)
		if result.IsError || result.RPCError != "" {
			t.Errorf("get_events_by_ids %s failed: %.300q", test.name, result.Text)
			continue
		}
		var got eventsByIDsResult
		if err := json.Unmarshal([]byte(result.Text), &got); err != nil {
			t.Fatalf("decode get_events_by_ids %s: %v", test.name, err)
		}
		if len(got.Events) != 2 {
			t.Fatalf("get_events_by_ids %s returned %d events, want 2", test.name, len(got.Events))
		}
		for _, event := range got.Events {
			rawObject, rawRecord := complete(event.EventID)
			assertRawFieldCut(t, "get_events_by_ids "+test.name+" raw_object", event.RawObject, rawObject, test.maxBytes)
			assertRawFieldCut(t, "get_events_by_ids "+test.name+" raw_record", event.RawRecord, rawRecord, test.maxBytes)
		}
	}

	// Five events stay above the bound once cut: the hint names max_raw_bytes.
	result := dispatchTool(t, handler, "get_events_by_ids", map[string]any{"event_ids": large})
	if !result.IsError || !strings.Contains(result.Text, "response bound") || !strings.Contains(result.Text, "max_raw_bytes") {
		t.Errorf("get_events_by_ids of five large events = %.300q; want the bound error naming max_raw_bytes", result.Text)
	}

	line := eventIDForObject(t, handler, "large-line-1")
	for _, test := range []struct {
		name      string
		arguments map[string]any
		maxBytes  int // 0: complete
	}{
		{"default", map[string]any{"event_id": line, "radius": 1}, defaultRawFieldBytes},
		{"max_raw_bytes 0", map[string]any{"event_id": line, "radius": 1, "max_raw_bytes": 0}, 0},
	} {
		result := dispatchTool(t, handler, "get_log_line_neighborhood", test.arguments)
		if result.IsError || result.RPCError != "" {
			t.Errorf("get_log_line_neighborhood %s failed: %.300q", test.name, result.Text)
			continue
		}
		var neighborhood struct {
			Pivot  logLineNeighborhoodPivotResponse   `json:"pivot"`
			Events []logLineNeighborhoodEventResponse `json:"events"`
		}
		if err := json.Unmarshal([]byte(result.Text), &neighborhood); err != nil {
			t.Fatalf("decode get_log_line_neighborhood %s: %v", test.name, err)
		}
		if len(neighborhood.Events) != 2 {
			t.Fatalf("get_log_line_neighborhood %s returned %d neighbors, want 2", test.name, len(neighborhood.Events))
		}
		rawObject, _ := complete(neighborhood.Pivot.EventID)
		assertRawFieldCut(t, "get_log_line_neighborhood "+test.name+" pivot raw_object", neighborhood.Pivot.RawObject, rawObject, test.maxBytes)
		for _, event := range neighborhood.Events {
			rawObject, _ := complete(event.EventID)
			assertRawFieldCut(t, "get_log_line_neighborhood "+test.name+" raw_object", event.RawObject, rawObject, test.maxBytes)
		}
	}
}

// The built-in agents decode raw_object, raw_reasons and raw_references as
// JSON, which a cut field is not. Through the client they use, get_event and
// get_log_line_neighborhood return every raw field complete.
func TestBuiltInEngineReadsCompleteRawFields(t *testing.T) {
	lines := append(largeLogLines(3, 40*1024), largeAuditTrailLine("huge.bin", 300*1024))
	handler := newContractHandlerFromContent(t, strings.Join(lines, "\n")+"\n", "")
	endpoint := httptest.NewServer(handler.ServeHTTP())
	defer endpoint.Close()
	client := mcpclient.NewClient(endpoint.URL)

	huge := eventIDForObject(t, handler, `file:C:\Temp\huge.bin`)
	event, err := client.GetEvent(t.Context(), huge)
	if err != nil {
		t.Fatalf("GetEvent: %v", err)
	}
	complete, err := handler.query.GetEventDetail(huge)
	if err != nil {
		t.Fatal(err)
	}
	if event.RawObject != complete.RawObject || event.RawRecord != complete.RawRecord || !json.Valid([]byte(event.RawObject)) {
		t.Errorf("GetEvent raw_object %d bytes, raw_record %d bytes; want the complete %d and %d bytes",
			len(event.RawObject), len(event.RawRecord), len(complete.RawObject), len(complete.RawRecord))
	}

	neighborhood, err := client.GetLogLineNeighborhood(t.Context(), eventIDForObject(t, handler, "large-line-1"), 1, 10)
	if err != nil {
		t.Fatalf("GetLogLineNeighborhood: %v", err)
	}
	if len(neighborhood.Events) != 2 {
		t.Fatalf("GetLogLineNeighborhood returned %d neighbors, want 2", len(neighborhood.Events))
	}
	for _, neighbor := range neighborhood.Events {
		complete, err := handler.query.GetEventDetail(neighbor.EventID)
		if err != nil {
			t.Fatal(err)
		}
		if neighbor.RawObject != complete.RawObject || !json.Valid([]byte(neighbor.RawObject)) {
			t.Errorf("GetLogLineNeighborhood raw_object of %s is %d bytes, want the complete %d bytes",
				neighbor.EventID, len(neighbor.RawObject), len(complete.RawObject))
		}
	}
}
