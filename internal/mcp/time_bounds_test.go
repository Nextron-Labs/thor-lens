package mcp

import (
	"testing"
)

const storableRange = "between 1677-09-22T00:00:00Z and 2262-04-11T23:47:16Z"

// A time argument outside the stored event times (nanoseconds since 1970 in
// 64 bits) is refused with the range, as the web API refuses it. DuckDB failed
// the query for it, and the tools answered with the driver's conversion error.
// A value that is no timestamp is refused with the expected form.
func TestTimeArgumentsOutsideTheStorableRangeAreRefused(t *testing.T) {
	handler := newContractHandler(t)
	for _, test := range []struct {
		tool      string
		arguments map[string]any
		argument  string
		message   string
	}{
		{"search_events", map[string]any{"from": "1601-01-01T00:00:00Z"}, "from", "from must be " + storableRange},
		{"search_events", map[string]any{"to": "2262-04-12"}, "to", "to must be " + storableRange},
		{"search_events", map[string]any{"from": "yesterday"}, "from", "from must be an ISO 8601 timestamp"},
		{"get_file_activity", map[string]any{"from": "1601-01-01T00:00:00Z"}, "from", "from must be " + storableRange},
		{"get_process_activity", map[string]any{"to": "9999-12-31T00:00:00Z"}, "to", "to must be " + storableRange},
		{"get_registry_activity", map[string]any{"from": "1677-09-21T23:59:59Z"}, "from", "from must be " + storableRange},
		{"summarize_time_range", map[string]any{"from": "1601-01-01T00:00:00Z", "to": "2026-01-01T00:00:00Z"}, "from", "from must be " + storableRange},
		{"get_time_buckets", map[string]any{"from": "1601-01-01T00:00:00Z"}, "from", "from must be " + storableRange},
		{"get_buckets_by_type", map[string]any{"to": "2262-04-11T23:00:00-05:00"}, "to", "to must be " + storableRange},
		{"get_buckets_by_score", map[string]any{"from": "1601-01-01T00:00:00Z"}, "from", "from must be " + storableRange},
		{"get_filtered_counts", map[string]any{"to": "2262-04-12T00:00:00Z"}, "to", "to must be " + storableRange},
		{"get_events_around_time", map[string]any{"timestamp": "1601-01-01T00:00:00Z"}, "timestamp", "timestamp must be " + storableRange},
	} {
		t.Run(test.tool+"/"+test.message, func(t *testing.T) {
			result := dispatchTool(t, handler, test.tool, test.arguments)
			if !result.IsError {
				t.Fatalf("%s %v succeeded: %s", test.tool, test.arguments, result.Text)
			}
			assertJSONSubset(t, test.tool, decodeJSONObject(t, result.Text), map[string]any{
				"error": test.message, "argument": test.argument,
			})
		})
	}
}

// The ends of the range are valid bounds.
func TestTimeArgumentsAcceptTheEndsOfTheStorableRange(t *testing.T) {
	handler := newContractHandler(t)
	for _, tool := range []string{"search_events", "get_file_activity", "summarize_time_range", "get_time_buckets", "get_buckets_by_type", "get_buckets_by_score", "get_filtered_counts"} {
		result := dispatchTool(t, handler, tool, map[string]any{"from": "1677-09-22T00:00:00Z", "to": "2262-04-11T23:47:16Z"})
		if result.IsError {
			t.Errorf("%s over the storable range failed: %s", tool, result.Text)
		}
	}
}
