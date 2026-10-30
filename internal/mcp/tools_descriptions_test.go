package mcp

import (
	"regexp"
	"strings"
	"testing"
)

// argumentDescription returns the description that tools/list publishes for
// one argument of one tool.
func argumentDescription(t *testing.T, tools []listedTool, tool, argument string) string {
	t.Helper()
	for _, listed := range tools {
		if listed.Name != tool {
			continue
		}
		properties, _ := listed.InputSchema["properties"].(map[string]any)
		schema, _ := properties[argument].(map[string]any)
		description, _ := schema["description"].(string)
		if description == "" {
			t.Fatalf("%s publishes no description for %s", tool, argument)
		}
		return description
	}
	t.Fatalf("tools/list has no tool %s", tool)
	return ""
}

// listedEventCount calls a tool that lists events and returns its count.
func listedEventCount(t *testing.T, handler *Handler, tool string, args map[string]any) float64 {
	t.Helper()
	result := dispatchTool(t, handler, tool, args)
	if result.IsError || result.RPCError != "" {
		t.Fatalf("%s %v failed: %s%s", tool, args, result.Text, result.RPCError)
	}
	count, _ := decodeJSONObject(t, result.Text)["count"].(float64)
	return count
}

// TestArgumentDescriptionsMatchWhatTheArgumentsDo pins two argument
// descriptions to the behavior they describe. Each example object_type that
// search_events names finds events in a case that has events of that type.
// The activity tools run search_events' text search, so their query says what
// search_events' query says, object IDs and references included.
func TestArgumentDescriptionsMatchWhatTheArgumentsDo(t *testing.T) {
	handler := newEventGoldenHandler(t)
	tools := listToolsOverRPC(t, handler)

	objectType := argumentDescription(t, tools, "search_events", "object_type")
	examples := regexp.MustCompile(`\(e\.g\., ([^)]*)\)`).FindStringSubmatch(objectType)
	if examples == nil {
		t.Fatalf("search_events object_type %q gives no examples", objectType)
	}
	for _, example := range strings.Split(examples[1], ",") {
		example = strings.Trim(strings.TrimSpace(example), `'"`)
		if count := listedEventCount(t, handler, "search_events", map[string]any{"object_type": example, "limit": 1}); count == 0 {
			t.Errorf("search_events object_type example %q matches no event of a case with file, process, registry and log line events", example)
		}
	}

	query := argumentDescription(t, tools, "search_events", "query")
	for _, tool := range []string{"get_file_activity", "get_process_activity", "get_registry_activity"} {
		if got := argumentDescription(t, tools, tool, "query"); got != query {
			t.Errorf("%s query = %q, want search_events' %q: it runs the same search", tool, got, query)
		}
	}
	// "file:evil" is in no title, entity or raw object, only in object IDs
	// and references.
	if count := listedEventCount(t, handler, "get_file_activity", map[string]any{"query": "file:evil"}); count == 0 {
		t.Errorf("get_file_activity query file:evil found nothing; the object ID search this test relies on is gone")
	}
}

// TestHostnameFilterSaysItMatchesTheStoredSpelling pins how the tools match a
// hostname and that search_events says so. Its hostname filter compares the
// stored hostname exactly, as the web API's does and as get_hostname_counts
// keys its counts, while get_host and list_scans compare hostnames
// case-insensitively. A caller that takes a hostname from a prompt must
// therefore learn from the description that "ws1" does not find WS1.
func TestHostnameFilterSaysItMatchesTheStoredSpelling(t *testing.T) {
	handler := newEventGoldenHandler(t)
	if count := listedEventCount(t, handler, "search_events", map[string]any{"hostname": "WS1"}); count == 0 {
		t.Fatal("search_events hostname WS1 found nothing")
	}
	if count := listedEventCount(t, handler, "search_events", map[string]any{"hostname": "ws1"}); count != 0 {
		t.Fatalf("search_events hostname ws1 found %v events; the filter is no longer exact", count)
	}
	counts := decodeJSONObject(t, dispatchTool(t, handler, "get_hostname_counts", map[string]any{}).Text)
	assertJSONSubset(t, "get_hostname_counts", counts, map[string]any{"hostname_counts": map[string]any{"WS1": 16.0}})
	host := decodeJSONObject(t, dispatchTool(t, handler, "get_host", map[string]any{"hostname": "ws1"}).Text)
	assertJSONSubset(t, "get_host ws1", host, map[string]any{"hostname": "WS1"})

	tools := listToolsOverRPC(t, handler)
	description := strings.ToLower(argumentDescription(t, tools, "search_events", "hostname"))
	for _, fragment := range []string{"case-sensitive", "get_hostname_counts"} {
		if !strings.Contains(description, fragment) {
			t.Errorf("search_events hostname %q does not mention %q", description, fragment)
		}
	}
}
