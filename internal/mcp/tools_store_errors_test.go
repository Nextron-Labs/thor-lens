package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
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

// TestListToolsFailWhenAnnotationsCannotBeLoaded pins that list rows never
// silently lose their tags, bookmarks or comment counts. get_event already
// fails when the annotation store cannot answer; the list tools must do the
// same instead of returning rows that look unannotated.
func TestListToolsFailWhenAnnotationsCannotBeLoaded(t *testing.T) {
	origin := `[{"target_id":"File:C:\\logs\\app.log","relation_name":"origin"}]`
	auditLines := []string{
		contractAuditTrailLine,
		`{"id":"line-1","object":{"type":"log line","line_index":1,"line":"first"},"timestamps":{},"reasons":null,"references":` + origin + `}`,
		`{"id":"line-2","object":{"type":"log line","line_index":2,"line":"second"},"timestamps":{},"reasons":null,"references":` + origin + `}`,
	}
	handler := newContractHandlerFromContent(t, strings.Join(auditLines, "\n")+"\n", contractThorLogLine+"\n")
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	lineID := eventIDForObject(t, handler, "line-1")

	// Every row a tool returns shows this tag while the store works.
	const probe = "enrichment-probe"
	all, err := handler.query.GetEvents(storage.EventsFilter{IncludeUntimed: true, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range all.Events {
		if err := handler.annotations.AddTag(event.EventID, probe, storage.AnnotationCategoryHuman); err != nil {
			t.Fatal(err)
		}
	}
	if err := handler.annotations.SetBookmarkWithCategory(fileID, "", storage.AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		tool string
		args map[string]any
	}{
		{"search_events", map[string]any{}},
		{"get_high_score_events", map[string]any{"min_score": 1}},
		{"get_events_around_time", map[string]any{"timestamp": "2026-01-08T14:05:07Z"}},
		{"get_events_by_tags", map[string]any{"tags": []any{probe}}},
		{"get_bookmarked_events", map[string]any{}},
		{"get_file_activity", map[string]any{}},
		{"find_related_events", map[string]any{"event_id": fileID}},
		{"get_log_line_neighborhood", map[string]any{"event_id": lineID}},
	}
	for _, test := range tests {
		if live := dispatchTool(t, handler, test.tool, test.args); live.IsError || !strings.Contains(compactJSONText(t, live.Text), `"name":"`+probe+`"`) {
			t.Fatalf("%s %v with a working store: want rows carrying the %q tag, got %#v", test.tool, test.args, probe, live)
		}
	}

	if err := handler.annotations.Close(); err != nil {
		t.Fatal(err)
	}
	for _, test := range tests {
		result := dispatchTool(t, handler, test.tool, test.args)
		if !result.IsError {
			t.Errorf("%s %v returned rows without their annotations: %s", test.tool, test.args, result.Text)
			continue
		}
		if !strings.Contains(result.Text, "database is closed") {
			t.Errorf("%s %v: error does not name the failure: %s", test.tool, test.args, result.Text)
		}
	}
}

// compactJSONText removes the insignificant whitespace from a tool's JSON
// text, so a check does not depend on how the result is indented.
func compactJSONText(t *testing.T, text string) string {
	t.Helper()
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(text)); err != nil {
		t.Fatalf("tool result is not JSON: %v: %s", err, text)
	}
	return compact.String()
}

// TestWriteFailuresDoNotGuessACause pins that a write tool whose store fails
// names the failure and does not offer a cause it has not checked:
// create_selection answers a taken name apart, and add_exclusion_filter
// answers a saved pattern with created: false, so neither name nor pattern
// explains a failed write.
func TestWriteFailuresDoNotGuessACause(t *testing.T) {
	handler := newContractHandler(t)
	if err := handler.annotations.Close(); err != nil {
		t.Fatal(err)
	}
	for _, call := range []toolCall{
		{"create_selection", map[string]any{"name": "fresh"}},
		{"add_exclusion_filter", map[string]any{"pattern": "fresh pattern"}},
	} {
		result := dispatchTool(t, handler, call.tool, call.args)
		if problem := jsonToolErrorProblem(handler, result); problem != "" {
			t.Fatalf("%s: %s", call.tool, problem)
		}
		if !strings.Contains(result.Text, "database is closed") {
			t.Errorf("%s: answer does not name the failure: %s", call.tool, result.Text)
		}
		if hint, present := decodeJSONObject(t, result.Text)["hint"]; present {
			t.Errorf("%s: a failed write carries the hint %q, which guesses a cause", call.tool, hint)
		}
	}
}
