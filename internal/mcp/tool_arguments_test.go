package mcp

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// These tests send tool arguments through HandleMessage, the JSON-RPC entry
// point shared by every transport, so argument decoding runs exactly as it does
// for a real client. newArgumentFixture is in builtin_client_test.go.

func withArgument(arguments map[string]any, key string, value any) map[string]any {
	result := make(map[string]any, len(arguments)+1)
	for name, existing := range arguments {
		result[name] = existing
	}
	result[key] = value
	return result
}

// Clients built on OpenAI strict mode or pydantic Optional fields send null or
// "" for an optional argument they do not use. That must select the default,
// exactly as if the key were absent.
func TestToolArgumentNullOrEmptyMeansOmitted(t *testing.T) {
	fixture := newArgumentFixture(t)
	tests := []struct {
		tool string
		args map[string]any
		key  string
	}{
		{"search_events", nil, "max_score"},
		{"search_events", nil, "min_score"},
		{"search_events", nil, "limit"},
		{"search_events", nil, "include_untimed"},
		{"search_events", nil, "sort_by"},
		{"get_high_score_events", nil, "min_score"},
		{"get_high_score_events", nil, "respect_exclusions"},
		{"get_log_line_neighborhood", map[string]any{"event_id": fixture.line}, "radius"},
		{"get_log_line_neighborhood", map[string]any{"event_id": fixture.line}, "limit"},
		{"get_events_around_time", map[string]any{"event_id": fixture.evil}, "window_minutes"},
		{"find_related_events", map[string]any{"event_id": fixture.backdoor}, "time_window_minutes"},
		{"get_events_by_tags", map[string]any{"tags": []any{"a", "b"}}, "logic"},
		{"get_time_buckets", nil, "bucket"},
		{"list_scans", nil, "limit"},
		{"get_event_statistics", map[string]any{"condition": map[string]any{"query": "dll"}}, "respect_exclusions"},
	}
	for _, test := range tests {
		t.Run(test.tool+"/"+test.key, func(t *testing.T) {
			omitted := dispatchTool(t, fixture.handler, test.tool, test.args)
			if omitted.IsError || omitted.RPCError != "" {
				t.Fatalf("%s without %s failed: %#v", test.tool, test.key, omitted)
			}
			for _, empty := range []any{nil, "", "  "} {
				got := dispatchTool(t, fixture.handler, test.tool, withArgument(test.args, test.key, empty))
				if got.IsError || got.RPCError != "" || got.Text != omitted.Text {
					t.Errorf("%s with %s=%#v differs from omitting it:\n got: %.300s\nwant: %.300s", test.tool, test.key, empty, got.Text+got.RPCError, omitted.Text)
				}
			}
		})
	}
}

// A value that cannot be read as the declared type, lies outside the declared
// range, or names an argument the tool does not have is a tool error that names
// the argument instead of a silently substituted default.
func TestToolArgumentErrorsNameTheArgument(t *testing.T) {
	fixture := newArgumentFixture(t)
	tests := []struct {
		name string
		tool string
		args map[string]any
		want []string
	}{
		{"non-numeric number", "search_events", map[string]any{"max_score": "abc"}, []string{"max_score"}},
		{"non-numeric integer", "search_events", map[string]any{"limit": "ten"}, []string{"limit"}},
		{"fractional integer", "search_events", map[string]any{"limit": 2.5}, []string{"limit"}},
		{"object for an integer", "search_events", map[string]any{"limit": map[string]any{"a": 1}}, []string{"limit"}},
		{"non-boolean boolean", "search_events", map[string]any{"include_untimed": "yes"}, []string{"include_untimed"}},
		{"boolean for a string", "search_events", map[string]any{"query": true}, []string{"query"}},
		{"non-string array item", "get_events_by_ids", map[string]any{"event_ids": []any{fixture.evil, 5}}, []string{"event_ids"}},
		{"typo", "search_events", map[string]any{"min_scor": 90}, []string{"min_scor", "min_score"}},
		{"two typos", "search_events", map[string]any{"scan_state": "complete", "object_typ": "process"}, []string{"scan_state", "object_typ", "scan_states", "object_type"}},
		{"argument for a tool without arguments", "get_case_info", map[string]any{"verbose": true}, []string{"verbose"}},
		{"zero limit", "search_events", map[string]any{"limit": 0}, []string{"limit"}},
		{"negative limit", "get_events_around_time", map[string]any{"event_id": fixture.evil, "limit": -3}, []string{"limit"}},
		{"limit above maximum", "search_events", map[string]any{"limit": 501}, []string{"limit", "500"}},
		{"negative offset", "search_events", map[string]any{"offset": -1}, []string{"offset"}},
		{"score above 100", "get_top_entities", map[string]any{"min_score": 101}, []string{"min_score"}},
		{"radius above maximum", "get_log_line_neighborhood", map[string]any{"event_id": fixture.line, "radius": 10001}, []string{"radius"}},
		{"overflowing window", "get_events_around_time", map[string]any{"event_id": fixture.evil, "window_minutes": 2147483647}, []string{"window_minutes"}},
		{"overflowing related window", "find_related_events", map[string]any{"event_id": fixture.backdoor, "time_window_minutes": 2147483647}, []string{"time_window_minutes"}},
		{"unknown logic", "get_events_by_tags", map[string]any{"tags": []any{"a"}, "logic": "xor"}, []string{"logic", "and", "or"}},
		{"unknown filter type", "add_exclusion_filter", map[string]any{"pattern": "tmp", "filter_type": "glob"}, []string{"filter_type", "entity", "path"}},
		{"unknown bucket", "get_time_buckets", map[string]any{"bucket": "decade"}, []string{"bucket", "hour"}},
		{"unknown sort", "search_events", map[string]any{"sort_by": "relevance"}, []string{"sort_by"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := dispatchTool(t, fixture.handler, test.tool, test.args)
			assertToolErrorMentions(t, fmt.Sprintf("%s %v", test.tool, test.args), result, test.want...)
		})
	}

	// Arguments that are not a JSON object never reach a handler.
	for _, arguments := range []any{"str", []any{1, 2}, 5} {
		result := dispatchRPC(t, context.Background(), fixture.handler, "tools/call", map[string]any{"name": "search_events", "arguments": arguments})
		assertToolErrorMentions(t, fmt.Sprintf("search_events arguments %#v", arguments), result, "arguments")
	}
}

func assertToolErrorMentions(t *testing.T, call string, result rpcResult, want ...string) {
	t.Helper()
	if result.RPCError != "" || !result.IsError {
		t.Fatalf("%s: isError=%v rpcError=%q, want a tool error; text: %.300s", call, result.IsError, result.RPCError, result.Text)
	}
	for _, fragment := range want {
		if !strings.Contains(result.Text, fragment) {
			t.Errorf("%s: error %q does not mention %q", call, result.Text, fragment)
		}
	}
}

// Enumerated string arguments match case-insensitively and run as their
// canonical value; they never fall back to the default.
func TestToolArgumentEnumsAreCaseInsensitive(t *testing.T) {
	fixture := newArgumentFixture(t)
	tests := []struct {
		tool             string
		canonical, cased map[string]any
	}{
		{"get_events_by_tags",
			map[string]any{"tags": []any{"a", "b"}, "logic": "and"},
			map[string]any{"tags": []any{"a", "b"}, "logic": "AND"}},
		{"get_time_buckets", map[string]any{"bucket": "hour"}, map[string]any{"bucket": "Hour"}},
		{"search_events", map[string]any{"sort_by": "score"}, map[string]any{"sort_by": "SCORE"}},
		{"search_events",
			map[string]any{"scan_states": "complete", "scan_state_mode": "exclude"},
			map[string]any{"scan_states": "Complete", "scan_state_mode": "EXCLUDE"}},
		{"list_scans", map[string]any{"states": []any{"complete"}}, map[string]any{"states": []any{"COMPLETE"}}},
	}
	for _, test := range tests {
		t.Run(fmt.Sprintf("%s %v", test.tool, test.cased), func(t *testing.T) {
			want := dispatchTool(t, fixture.handler, test.tool, test.canonical)
			if want.IsError || want.RPCError != "" {
				t.Fatalf("%s %v failed: %#v", test.tool, test.canonical, want)
			}
			if got := dispatchTool(t, fixture.handler, test.tool, test.cased); got.Text != want.Text {
				t.Errorf("%s %v:\n got: %.300s\nwant: %.300s", test.tool, test.cased, got.Text, want.Text)
			}
		})
	}

	// Only backdoor.dll carries both tags; the fixture's saved filter hides it.
	if and := decodeJSONObject(t, dispatchTool(t, fixture.handler, "get_events_by_tags", map[string]any{"tags": []any{"a", "b"}, "logic": "AND", "respect_exclusions": false}).Text); and["logic"] != "and" || and["count"] != 1.0 {
		t.Errorf("get_events_by_tags logic=AND ran as logic=%v with %v events, want and with 1", and["logic"], and["count"])
	}
	added := dispatchTool(t, fixture.handler, "add_exclusion_filter", map[string]any{"pattern": "Temp", "filter_type": "Path", "confirm": true})
	if added.IsError || decodeJSONObject(t, added.Text)["filter_type"] != "path" {
		t.Errorf("add_exclusion_filter filter_type=Path = %s, want a path filter", added.Text)
	}
}

// Conversions that lose nothing stay accepted: a numeric string for a number,
// a number for a string (data_version is returned as a number), and "true" or
// "false" for a boolean. Request _meta is not an argument.
func TestToolArgumentLosslessConversionsAndRequestMeta(t *testing.T) {
	fixture := newArgumentFixture(t)
	tests := []struct {
		tool               string
		canonical, lenient map[string]any
	}{
		{"search_events", map[string]any{"limit": 1}, map[string]any{"limit": "1"}},
		{"search_events", map[string]any{"min_score": 80}, map[string]any{"min_score": "80"}},
		{"search_events", map[string]any{"include_untimed": true}, map[string]any{"include_untimed": "TRUE"}},
		{"search_events", map[string]any{"data_version": "1"}, map[string]any{"data_version": 1}},
	}
	for _, test := range tests {
		t.Run(fmt.Sprintf("%s %v", test.tool, test.lenient), func(t *testing.T) {
			want := dispatchTool(t, fixture.handler, test.tool, test.canonical)
			got := dispatchTool(t, fixture.handler, test.tool, test.lenient)
			if want.IsError || got.IsError || got.Text != want.Text {
				t.Errorf("%s %v:\n got: %.300s\nwant: %.300s", test.tool, test.lenient, got.Text, want.Text)
			}
		})
	}

	meta := map[string]any{
		"thor_lens_case_activation_id": fixture.handler.caseActivationID,
		"thor_lens_data_version":       1,
	}
	result := dispatchRPC(t, context.Background(), fixture.handler, "tools/call", map[string]any{
		"name": "search_events", "arguments": map[string]any{"limit": 1}, "_meta": meta,
	})
	if result.IsError || result.RPCError != "" {
		t.Fatalf("search_events with request _meta failed: %#v", result)
	}
	result = dispatchTool(t, fixture.handler, "get_case_info", map[string]any{"_meta": meta})
	if result.IsError || result.RPCError != "" {
		t.Fatalf("get_case_info with _meta inside arguments failed: %#v", result)
	}
}

// TestLimitArgumentsDeclareTheirBounds checks that every limit argument
// declares an integer of at least one and a maximum, so the argument gate
// refuses what parsePositiveBoundedArgument would otherwise have to handle.
func TestLimitArgumentsDeclareTheirBounds(t *testing.T) {
	handler := newContractHandler(t)
	checked := 0
	for name, tool := range handler.server.ListTools() {
		for argument, schema := range compileToolArguments(tool.Tool.InputSchema).properties {
			if argument != "limit" && !strings.HasSuffix(argument, "_limit") {
				continue
			}
			checked++
			if schema.kind != "integer" || schema.minimum == nil || *schema.minimum != 1 || schema.maximum == nil {
				t.Errorf("%s.%s is not declared as an integer from 1 to a maximum: %#v", name, argument, schema)
			}
		}
	}
	if checked < 15 {
		t.Fatalf("checked %d limit arguments, want every one of at least 15", checked)
	}
}

// TestArrayArgumentsDeclareStringItems checks that every array argument
// declares string items, so the argument gate refuses what
// parseStrictStringArray would otherwise have to handle.
func TestArrayArgumentsDeclareStringItems(t *testing.T) {
	handler := newContractHandler(t)
	checked := 0
	for name, tool := range handler.server.ListTools() {
		for argument, schema := range compileToolArguments(tool.Tool.InputSchema).properties {
			if schema.kind != "array" {
				continue
			}
			checked++
			// count_conditions takes condition objects, which its handler
			// decodes as get_event_statistics decodes its one condition.
			if name == "count_conditions" && argument == "conditions" {
				if schema.items == nil || schema.items.kind != "object" {
					t.Errorf("%s.%s does not declare object items: %#v", name, argument, schema)
				}
				continue
			}
			if schema.items == nil || schema.items.kind != "string" {
				t.Errorf("%s.%s does not declare string items: %#v", name, argument, schema)
			}
		}
	}
	if checked < 9 {
		t.Fatalf("checked %d array arguments, want every one of at least 9", checked)
	}
}

// mcp-go stores a bound with the type it was given: mcp.Min(1) stores an int,
// mcp.Min(1.5) a float64. The gate reads every number type a bound can have.
func TestArgumentSchemaReadsBoundsOfEveryNumberType(t *testing.T) {
	for _, bounds := range []struct{ minimum, maximum any }{
		{1, 500}, {int64(1), int64(500)}, {1.0, 500.0},
	} {
		schema := compileArgumentSchema(map[string]any{"type": "integer", "minimum": bounds.minimum, "maximum": bounds.maximum})
		if schema.minimum == nil || *schema.minimum != 1 || schema.maximum == nil || *schema.maximum != 500 {
			t.Errorf("bounds %T %v..%v compiled to minimum %v maximum %v, want 1..500", bounds.minimum, bounds.minimum, bounds.maximum, schema.minimum, schema.maximum)
		}
	}
}
