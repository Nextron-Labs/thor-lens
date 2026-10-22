package mcp

import (
	"context"
	"strings"
	"testing"
)

// eventLookupTools are the tools that resolve caller-supplied event IDs
// against the evidence store before doing anything else.
var eventLookupTools = []struct {
	tool string
	args func(eventID string) map[string]any
}{
	{"get_event", func(id string) map[string]any { return map[string]any{"event_id": id} }},
	{"get_events_by_ids", func(id string) map[string]any { return map[string]any{"event_ids": []any{id}} }},
	{"get_events_around_time", func(id string) map[string]any { return map[string]any{"event_id": id} }},
	{"find_related_events", func(id string) map[string]any { return map[string]any{"event_id": id} }},
	{"bulk_add_tag", func(id string) map[string]any { return map[string]any{"event_ids": []any{id}, "tag": "lookup-probe"} }},
	{"get_event_statistics", func(id string) map[string]any { return map[string]any{"event_id": id} }},
}

// reportsMissingEvent reports whether a tool answer tells the caller that an
// event does not exist or that its ID is malformed.
func reportsMissingEvent(result rpcResult) bool {
	text := strings.ToLower(result.Text)
	return strings.Contains(text, "not found") || strings.Contains(text, "not_found") || strings.Contains(text, "are valid")
}

// TestEventLookupsDistinguishNotFoundFromStoreFailure pins the difference
// between an event that does not exist and a lookup that failed. Only the first
// is "not found". A request interrupted by a case deactivation or a client
// disconnect, or an engine that cannot answer, must surface as a failure that
// names its cause, so a client neither concludes that the event is absent nor
// that its ID is malformed.
func TestEventLookupsDistinguishNotFoundFromStoreFailure(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	const missingID = "0000000000000000" // well-formed, matches no event

	for _, lookup := range eventLookupTools {
		if result := dispatchTool(t, handler, lookup.tool, lookup.args(fileID)); result.IsError || result.RPCError != "" {
			t.Fatalf("%s(existing event) failed: %#v", lookup.tool, result)
		}
		if result := dispatchTool(t, handler, lookup.tool, lookup.args(missingID)); !reportsMissingEvent(result) {
			t.Fatalf("%s(missing event) does not report the event as not found: %#v", lookup.tool, result)
		}
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, lookup := range eventLookupTools {
		result := dispatchToolContext(t, cancelled, handler, lookup.tool, lookup.args(fileID))
		assertLookupFailure(t, lookup.tool+" (cancelled request)", result, "context canceled")
	}

	if err := handler.query.Close(); err != nil {
		t.Fatal(err)
	}
	for _, lookup := range eventLookupTools {
		result := dispatchTool(t, handler, lookup.tool, lookup.args(fileID))
		assertLookupFailure(t, lookup.tool+" (closed engine)", result, "database is closed")
	}
}

func assertLookupFailure(t *testing.T, call string, result rpcResult, cause string) {
	t.Helper()
	if !result.IsError {
		t.Errorf("%s: failed lookup returned a successful result: %s", call, result.Text)
		return
	}
	if reportsMissingEvent(result) {
		t.Errorf("%s: failed lookup is reported as a missing event: %s", call, result.Text)
	}
	if !strings.Contains(result.Text, cause) {
		t.Errorf("%s: error does not name the failure %q: %s", call, cause, result.Text)
	}
}
