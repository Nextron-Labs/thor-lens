package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"sort"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// The population tools publish an outputSchema in tools/list. The MCP
// specification requires a tool with an output schema to return structured
// content that conforms to it, and clients may enforce that: the TypeScript
// SDK's Client.callTool rejects a result whose structuredContent does not
// validate ("Structured content does not match the tool's output schema").
// This test validates real results against the schema the client reads. Each
// tool runs on an imported case and on a receiver case, with arguments that
// produce its empty, paged and filled result shapes, and the whole result is
// checked, not only the fields known to have failed.
func TestPopulationToolResultsConformToTheirOutputSchema(t *testing.T) {
	imported := newContractHandler(t)           // one untracked scan; its finding scores below get_host's default min_score
	received := newPopulationContractHandler(t) // complete, receiving, ineligible and event-only scans
	noMatch := map[string]any{"query": "nothing-matches-this"}
	calls := []struct {
		label     string
		handler   *Handler
		tool      string
		arguments map[string]any
	}{
		{"imported case", imported, "list_scans", map[string]any{}},
		{"imported case, no eligible scan", imported, "list_scans", map[string]any{"population_eligible": false}},
		{"imported case", imported, "get_host", map[string]any{"hostname": "HOST1"}},
		{"imported case, scan with findings", imported, "get_host", map[string]any{"hostname": "host1", "scan_id": "scan-1", "min_score": 0}},
		{"imported case", imported, "get_event_statistics", map[string]any{"condition": map[string]any{"query": "Temp"}}},
		{"imported case, no match", imported, "get_event_statistics", map[string]any{"condition": noMatch}},
		{"imported case", imported, "find_hosts", map[string]any{"condition": map[string]any{"query": "Temp"}}},
		{"imported case, no match", imported, "find_hosts", map[string]any{"condition": noMatch}},
		{"receiver case", received, "list_scans", map[string]any{}},
		{"receiver case, eligible page", received, "list_scans", map[string]any{"population_eligible": true, "limit": 1}},
		{"receiver case, no scan", received, "list_scans", map[string]any{"hostname": "NO-SUCH-HOST"}},
		{"receiver case", received, "get_host", map[string]any{"hostname": "HOST-A"}},
		{"receiver case, event-only host", received, "get_host", map[string]any{"hostname": "HOST-D"}},
		{"receiver case, scan without findings", received, "get_host", map[string]any{"hostname": "HOST-A", "scan_id": "shared-scan", "min_score": 100}},
		{"receiver case, pivot", received, "get_event_statistics", map[string]any{"event_id": "aaaaaaaaaaaaaaaa", "distribution_limit": 1}},
		{"receiver case, full condition", received, "get_event_statistics", map[string]any{"condition": map[string]any{
			"query": "TeamViewer", "exact": map[string]any{"object_type": "file"}, "min_score": 10, "max_score": 100, "detection_bearing": true,
		}}},
		{"receiver case, no match", received, "get_event_statistics", map[string]any{"condition": noMatch}},
		{"receiver case, pivot page", received, "find_hosts", map[string]any{"event_id": "aaaaaaaaaaaaaaaa", "limit": 1}},
		{"receiver case", received, "find_hosts", map[string]any{"condition": map[string]any{"query": "Temp"}}},
		{"receiver case, no match", received, "find_hosts", map[string]any{"condition": noMatch}},
		{"receiver case, every predicate group", received, "get_event_statistics", map[string]any{"condition": map[string]any{
			"query": "TeamViewer", "exact": map[string]any{"object_type": []any{"file", "process"}}, "contains": map[string]any{"entity": "teamviewer"},
			"starts_with": map[string]any{"entity": "c:"}, "ends_with": map[string]any{"title": ".exe"},
			"exclude": map[string]any{"query": "Temp", "exact": map[string]any{"module": "Nothing"}},
		}}},
		{"receiver case, chosen fields and present fields", received, "get_event_statistics", map[string]any{
			"condition": map[string]any{"query": "TeamViewer"}, "include": []any{"present_fields", "samples"}, "fields": []any{"object.path", "level", "object.missing"},
		}},
		{"receiver case, counts alone", received, "get_event_statistics", map[string]any{"condition": map[string]any{"query": "TeamViewer"}, "include": []any{"counts"}}},
		{"receiver case, smallest budget", received, "get_event_statistics", map[string]any{"condition": map[string]any{"query": "TeamViewer"}, "include": []any{"counts"}, "max_bytes": minResponseBudgetBytes}},
		{"receiver case, sample groups and time", received, "get_event_statistics", map[string]any{
			"condition": map[string]any{"query": "TeamViewer"}, "include": []any{"time"}, "sample_by": "module", "samples_per_group": 2, "time_bucket": "month",
		}},
		{"receiver case, no match with sample groups and time", received, "get_event_statistics", map[string]any{"condition": noMatch, "include": []any{"time"}, "sample_by": "object.path"}},
		{"imported case", imported, "get_hosts", map[string]any{"hostnames": []any{"HOST1", "no-such-host"}}},
		{"receiver case", received, "get_hosts", map[string]any{"hostnames": []any{"HOST-A", "HOST-D", "host-b"}}},
		{"receiver case, smallest budget", received, "get_hosts", map[string]any{"hostnames": []any{"HOST-A", "HOST-B", "HOST-C", "HOST-D"}, "max_bytes": minResponseBudgetBytes}},
		{"imported case", imported, "count_conditions", map[string]any{"conditions": []any{map[string]any{"query": "Temp"}, noMatch}}},
		{"receiver case", received, "count_conditions", map[string]any{"conditions": []any{
			map[string]any{"query": "TeamViewer"}, noMatch, map[string]any{"exact": map[string]any{"object_type": "file"}, "exclude": map[string]any{"query": "Temp"}},
		}}},
	}
	for _, call := range calls {
		t.Run(call.label+"/"+call.tool, func(t *testing.T) {
			schema := publishedOutputSchema(t, call.handler, call.tool)
			structured := callForStructuredContent(t, call.handler, call.tool, call.arguments)
			violations := outputSchemaViolations("$", schema, structured)
			sort.Strings(violations)
			for _, violation := range violations {
				t.Error(violation)
			}
		})
	}
}

// TestPopulationEvidenceKeepsEmptyListsAsArrays pins the helpers that build
// the lists of get_event_statistics and get_host: an empty list encodes as [],
// never null, because the output schema declares an array. Storage always
// reports warnings today, so only this test reaches an empty warning list.
func TestPopulationEvidenceKeepsEmptyListsAsArrays(t *testing.T) {
	distributions, samples, bounds := boundPopulationEvidence([]storage.PopulationDistribution{{Dimension: "module"}}, nil, "representative_samples[]")
	encoded, err := json.Marshal(map[string]any{
		"dominant_values": distributions[0].Values,
		"samples":         samples,
		"warnings":        populationOutputWarnings(nil, bounds),
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"dominant_values":[],"samples":[],"warnings":[]}`; string(encoded) != want {
		t.Fatalf("empty population lists = %s, want %s", encoded, want)
	}
}

// publishedOutputSchema returns a tool's outputSchema as tools/list encodes it.
func publishedOutputSchema(t *testing.T, h *Handler, name string) map[string]any {
	t.Helper()
	registered := h.server.GetTool(name)
	if registered == nil {
		t.Fatalf("%s is not registered", name)
	}
	encoded, err := json.Marshal(registered.Tool)
	if err != nil {
		t.Fatal(err)
	}
	var tool struct {
		OutputSchema map[string]any `json:"outputSchema"`
	}
	if err := json.Unmarshal(encoded, &tool); err != nil {
		t.Fatal(err)
	}
	if tool.OutputSchema == nil {
		t.Fatalf("%s publishes no outputSchema", name)
	}
	return tool.OutputSchema
}

// callForStructuredContent calls a tool through HandleMessage and returns the
// structuredContent of a successful result, decoded as a client decodes it. A
// client without structured-content support reads the text fallback instead,
// so that must decode to the same value.
func callForStructuredContent(t *testing.T, h *Handler, name string, arguments map[string]any) any {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": arguments},
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(h.server.HandleMessage(context.Background(), payload))
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			StructuredContent any `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(encoded, &response); err != nil {
		t.Fatal(err)
	}
	if response.Result.IsError || response.Result.StructuredContent == nil {
		t.Fatalf("%s %v did not return structured content: %s", name, arguments, encoded)
	}
	if len(response.Result.Content) != 1 || response.Result.Content[0].Type != "text" {
		t.Fatalf("%s %v content = %s, want one text fallback", name, arguments, encoded)
	}
	var fallback any
	if err := json.Unmarshal([]byte(response.Result.Content[0].Text), &fallback); err != nil {
		t.Fatalf("%s text fallback is not JSON: %v", name, err)
	}
	if !reflect.DeepEqual(fallback, response.Result.StructuredContent) {
		t.Errorf("%s text fallback differs from structuredContent:\n%s", name, encoded)
	}
	return response.Result.StructuredContent
}

// TestOutputSchemaViolationsReportsEachRule keeps the validator above honest:
// a validator that accepts everything would let every conformance test pass.
func TestOutputSchemaViolationsReportsEachRule(t *testing.T) {
	schema := map[string]any{
		"type":     "object",
		"required": []any{"flag", "items"},
		"properties": map[string]any{
			"flag":     map[string]any{"type": "boolean"},
			"optional": map[string]any{"type": []any{"boolean", "null"}},
			"count":    map[string]any{"type": "integer"},
			"items":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		},
	}
	tests := []struct {
		value string
		want  []string
	}{
		{`{"flag": true, "optional": null, "count": 2, "items": []}`, nil},
		{`{"flag": false, "optional": true, "items": ["a"]}`, nil},
		{`{"flag": null, "items": []}`, []string{"$.flag: schema type boolean, result null"}},
		{`{"flag": true, "items": null}`, []string{"$.items: schema type array, result null"}},
		{`{"flag": true, "items": [1]}`, []string{"$.items[0]: schema type string, result 1"}},
		{`{"flag": true, "count": 1.5, "items": []}`, []string{"$.count: schema type integer, result 1.5"}},
		{`{"optional": "yes"}`, []string{
			"$.optional: schema type [boolean null], result \"yes\"",
			"$: required property flag is missing",
			"$: required property items is missing",
		}},
	}
	for _, test := range tests {
		var value any
		if err := json.Unmarshal([]byte(test.value), &value); err != nil {
			t.Fatal(err)
		}
		got := outputSchemaViolations("$", schema, value)
		sort.Strings(got)
		want := append([]string(nil), test.want...)
		sort.Strings(want)
		if fmt.Sprintf("%q", got) != fmt.Sprintf("%q", want) {
			t.Errorf("violations of %s = %q, want %q", test.value, got, want)
		}
	}
}

// outputSchemaViolations validates value against the JSON Schema subset that
// the output schemas use: type, properties, required, additionalProperties and
// items.
func outputSchemaViolations(path string, schema map[string]any, value any) []string {
	if declared, present := schema["type"]; present && !jsonValueHasSchemaType(value, declared) {
		encoded, _ := json.Marshal(value)
		return []string{fmt.Sprintf("%s: schema type %v, result %s", path, declared, encoded)}
	}
	var violations []string
	switch typed := value.(type) {
	case map[string]any:
		properties, _ := schema["properties"].(map[string]any)
		required, _ := schema["required"].([]any)
		for _, entry := range required {
			name, _ := entry.(string)
			if _, present := typed[name]; !present {
				violations = append(violations, fmt.Sprintf("%s: required property %s is missing", path, name))
			}
		}
		for name, item := range typed {
			if property, declared := properties[name].(map[string]any); declared {
				violations = append(violations, outputSchemaViolations(path+"."+name, property, item)...)
				continue
			}
			switch additional := schema["additionalProperties"].(type) {
			case bool:
				if !additional {
					violations = append(violations, fmt.Sprintf("%s: property %s is not in the schema", path, name))
				}
			case map[string]any:
				violations = append(violations, outputSchemaViolations(path+"."+name, additional, item)...)
			}
		}
	case []any:
		if items, ok := schema["items"].(map[string]any); ok {
			for index, item := range typed {
				violations = append(violations, outputSchemaViolations(fmt.Sprintf("%s[%d]", path, index), items, item)...)
			}
		}
	}
	return violations
}

func jsonValueHasSchemaType(value, declared any) bool {
	if names, ok := declared.([]any); ok {
		for _, name := range names {
			if jsonValueHasSchemaType(value, name) {
				return true
			}
		}
		return false
	}
	switch declared {
	case "null":
		return value == nil
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "number":
		_, ok := value.(float64)
		return ok
	case "integer":
		number, ok := value.(float64)
		return ok && number == math.Trunc(number)
	case "array":
		_, ok := value.([]any)
		return ok
	case "object":
		_, ok := value.(map[string]any)
		return ok
	}
	return false
}
