package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// These tests read the catalogue the way a client does: through a tools/list
// request sent to HandleMessage, decoded from its JSON encoding. What they
// check is therefore what clients see, not the Go values the tools were built
// from.

// listedTool is one entry of a tools/list result.
type listedTool struct {
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	InputSchema  map[string]any  `json:"inputSchema"`
	OutputSchema map[string]any  `json:"outputSchema"`
	Annotations  toolAnnotations `json:"annotations"`
}

// toolAnnotations keeps the hints as pointers so a missing hint is visible.
type toolAnnotations struct {
	ReadOnlyHint    *bool `json:"readOnlyHint"`
	DestructiveHint *bool `json:"destructiveHint"`
	IdempotentHint  *bool `json:"idempotentHint"`
	OpenWorldHint   *bool `json:"openWorldHint"`
}

func listToolsOverRPC(t *testing.T, h *Handler) []listedTool {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(h.server.HandleMessage(context.Background(), payload))
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Result struct {
			Tools      []listedTool `json:"tools"`
			NextCursor string       `json:"nextCursor"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(encoded, &response); err != nil {
		t.Fatalf("decode tools/list response: %v", err)
	}
	if response.Error != nil {
		t.Fatalf("tools/list failed: %s", response.Error.Message)
	}
	if response.Result.NextCursor != "" {
		t.Fatalf("tools/list is paginated (nextCursor %q); these tests read only the first page", response.Result.NextCursor)
	}
	return response.Result.Tools
}

// toolClasses is the published catalogue. A read tool changes nothing; an
// annotate tool adds or updates rows of the annotation store (tags, comments,
// bookmarks, selections); a hide tool saves an exclusion filter, which hides
// evidence from every view; a remove tool deletes annotations or filters.
// Renaming or removing a tool breaks clients and scenarios that call it by
// name, so a change here must be deliberate.
var toolClasses = map[string]string{
	"add_comment":                   "annotate",
	"add_exclusion_filter":          "hide",
	"add_tag":                       "annotate",
	"add_to_selection":              "annotate",
	"apply_agent_annotation_bundle": "annotate",
	"begin_agent_run":               "annotate",
	"bulk_add_tag":                  "annotate",
	"bulk_add_to_selection":         "annotate",
	"create_selection":              "annotate",
	"count_conditions":              "read",
	"find_hosts":                    "read",
	"find_related_events":           "read",
	"get_bookmarked_events":         "read",
	"get_buckets_by_score":          "read",
	"get_buckets_by_type":           "read",
	"get_case_info":                 "read",
	"get_event":                     "read",
	"get_event_comments":            "read",
	"get_event_statistics":          "read",
	"get_event_tags":                "read",
	"get_events_around_time":        "read",
	"get_events_by_ids":             "read",
	"get_events_by_tags":            "read",
	"get_file_activity":             "read",
	"get_filtered_counts":           "read",
	"get_high_score_events":         "read",
	"get_host":                      "read",
	"get_hosts":                     "read",
	"get_hostname_counts":           "read",
	"get_log_line_neighborhood":     "read",
	"get_object_type_counts":        "read",
	"get_process_activity":          "read",
	"get_process_tree":              "read",
	"get_registry_activity":         "read",
	"get_schema":                    "read",
	"get_selection_events":          "read",
	"get_time_buckets":              "read",
	"get_time_kind_counts":          "read",
	"get_top_entities":              "read",
	"list_bookmarks":                "read",
	"list_exclusion_filters":        "read",
	"list_scans":                    "read",
	"list_selections":               "read",
	"list_tags":                     "read",
	"end_agent_run":                 "remove",
	"remove_bookmark":               "remove",
	"remove_exclusion_filter":       "remove",
	"remove_from_selection":         "remove",
	"remove_tag":                    "remove",
	"search_events":                 "read",
	"set_bookmark":                  "annotate",
	"summarize_time_range":          "read",
}

// Tool names are lower-case snake case of at most 64 characters, which model
// APIs accept as function names (OpenAI caps them at 64).
var publishedToolNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func TestToolsListPublishesTheRegisteredCatalogue(t *testing.T) {
	handler := newContractHandler(t)
	tools := listToolsOverRPC(t, handler)
	if len(tools) != RegisteredToolCount {
		t.Errorf("tools/list returned %d tools, setup metadata constant RegisteredToolCount = %d", len(tools), RegisteredToolCount)
	}
	if registered := len(handler.server.ListTools()); len(tools) != registered {
		t.Errorf("tools/list returned %d tools, the server has %d registered", len(tools), registered)
	}

	published := make([]string, 0, len(tools))
	for _, tool := range tools {
		published = append(published, tool.Name)
		if !publishedToolNamePattern.MatchString(tool.Name) {
			t.Errorf("tool name %q does not match %s", tool.Name, publishedToolNamePattern)
		}
		if tool.Description == "" {
			t.Errorf("%s has no description", tool.Name)
		}
	}
	if !sort.StringsAreSorted(published) {
		t.Errorf("tools/list order is not sorted by name: %v", published)
	}
	want := make([]string, 0, len(toolClasses))
	for name := range toolClasses {
		want = append(want, name)
	}
	sort.Strings(want)
	sort.Strings(published)
	if !reflect.DeepEqual(published, want) {
		t.Errorf("tools/list names:\n got: %v\nwant: %v", published, want)
	}
}

// maxToolsListBytes bounds the tools/list response. A client holds the whole
// catalogue in every prompt of its model, and a self-hosted model with a small
// context window has little room beside it, so a tool, an argument or a
// sentence that grows the catalogue past this bound must be a deliberate
// change. The response is 111,802 bytes; -v prints its size per tool.
const maxToolsListBytes = 113_000

func TestToolsListStaysWithinItsSize(t *testing.T) {
	handler := newContractHandler(t)
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(handler.server.HandleMessage(context.Background(), payload))
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Result struct {
			Tools []map[string]json.RawMessage `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(encoded, &response); err != nil {
		t.Fatalf("decode tools/list response: %v", err)
	}
	t.Logf("%-30s %7s %7s %7s %7s", "tool", "bytes", "descr.", "input", "output")
	for _, tool := range response.Result.Tools {
		whole, err := json.Marshal(tool)
		if err != nil {
			t.Fatal(err)
		}
		var name string
		if err := json.Unmarshal(tool["name"], &name); err != nil {
			t.Fatal(err)
		}
		t.Logf("%-30s %7d %7d %7d %7d", name, len(whole), len(tool["description"]), len(tool["inputSchema"]), len(tool["outputSchema"]))
	}
	if len(encoded) > maxToolsListBytes {
		t.Errorf("tools/list is %d bytes, more than maxToolsListBytes = %d", len(encoded), maxToolsListBytes)
	}
}

// MCP clients read a tool's annotations to decide which calls need the user's
// approval. Every tool publishes all four hints, a tool that writes never
// claims to be read-only, and a tool that claims to be read-only never claims
// to be destructive.
func TestToolsListAnnotationsNeverUnderstateWrites(t *testing.T) {
	handler := newContractHandler(t)
	tools := map[string]listedTool{}
	for _, tool := range listToolsOverRPC(t, handler) {
		tools[tool.Name] = tool
		hints := tool.Annotations
		if hints.ReadOnlyHint == nil || hints.DestructiveHint == nil || hints.IdempotentHint == nil || hints.OpenWorldHint == nil {
			t.Errorf("%s publishes incomplete annotations %+v", tool.Name, hints)
			continue
		}
		if toolClasses[tool.Name] != "read" && *hints.ReadOnlyHint {
			t.Errorf("%s changes the annotation store but publishes readOnlyHint true", tool.Name)
		}
		if *hints.ReadOnlyHint && *hints.DestructiveHint {
			t.Errorf("%s publishes both readOnlyHint and destructiveHint", tool.Name)
		}
	}

	// The population tools read only the case's own evidence.
	for _, name := range []string{"find_hosts", "get_event_statistics", "get_host", "list_scans"} {
		hints := tools[name].Annotations
		if hints.ReadOnlyHint == nil || !*hints.ReadOnlyHint || hints.IdempotentHint == nil || !*hints.IdempotentHint ||
			hints.OpenWorldHint == nil || *hints.OpenWorldHint {
			t.Errorf("%s annotations = %+v, want read-only, idempotent and closed-world", name, hints)
		}
	}
}

// classHints are the annotations each tool class publishes, in the order
// readOnlyHint, destructiveHint, idempotentHint, openWorldHint. Clients ask
// for approval by these hints: a read tool changes nothing, an annotate tool
// only adds or updates annotations, and a remove tool deletes them; repeating
// a removal changes nothing more. An annotate tool is not idempotent because a
// second add_comment without run provenance adds a second comment. A hide tool
// deletes nothing but takes evidence out of every view, so it is destructive
// for the analyst; saving the same pattern again changes nothing more. No tool
// reaches beyond the active case, so none is open-world.
var classHints = map[string][4]bool{
	"read":     {true, false, true, false},
	"annotate": {false, false, false, false},
	"hide":     {false, true, true, false},
	"remove":   {false, true, true, false},
}

func TestToolAnnotationsByClass(t *testing.T) {
	handler := newContractHandler(t)
	for _, tool := range listToolsOverRPC(t, handler) {
		want, ok := classHints[toolClasses[tool.Name]]
		if !ok {
			t.Errorf("%s has no class in toolClasses", tool.Name)
			continue
		}
		hints := tool.Annotations
		if hints.ReadOnlyHint == nil || hints.DestructiveHint == nil || hints.IdempotentHint == nil || hints.OpenWorldHint == nil {
			t.Errorf("%s publishes incomplete annotations %+v", tool.Name, hints)
			continue
		}
		got := [4]bool{*hints.ReadOnlyHint, *hints.DestructiveHint, *hints.IdempotentHint, *hints.OpenWorldHint}
		if got != want {
			t.Errorf("%s (%s) publishes readOnlyHint=%v destructiveHint=%v idempotentHint=%v openWorldHint=%v, want %v",
				tool.Name, toolClasses[tool.Name], got[0], got[1], got[2], got[3], want)
		}
	}
}

// schemaKeywords lists, per JSON Schema type, the keywords a published schema
// may use besides type and description. A keyword that is valid JSON Schema
// for another type (minimum on a string, say) is silently ignored by
// validators, so it is reported as a mistake.
var schemaKeywords = map[string]map[string]bool{
	"string":  {"enum": true, "format": true, "minLength": true, "maxLength": true},
	"number":  {"enum": true, "minimum": true, "maximum": true},
	"integer": {"enum": true, "minimum": true, "maximum": true},
	"boolean": {},
	"array":   {"items": true, "minItems": true, "maxItems": true, "uniqueItems": true},
	"object":  {"properties": true, "required": true, "additionalProperties": true, "maxProperties": true},
	"null":    {},
}

// checkPublishedSchema reports every way schema is not a well-formed JSON
// Schema of the subset that the tools use. type is one type name or a list of
// them, such as ["array", "null"].
func checkPublishedSchema(path string, schema map[string]any) []string {
	var problems []string
	report := func(format string, args ...any) {
		problems = append(problems, path+": "+fmt.Sprintf(format, args...))
	}
	var kinds []string
	switch declared := schema["type"].(type) {
	case string:
		kinds = []string{declared}
	case []any:
		for _, entry := range declared {
			name, _ := entry.(string)
			kinds = append(kinds, name)
		}
	}
	allowed := map[string]bool{"type": true, "description": true}
	has := map[string]bool{}
	for _, kind := range kinds {
		keywords, known := schemaKeywords[kind]
		if !known || has[kind] {
			kinds = nil
			break
		}
		has[kind] = true
		for keyword := range keywords {
			allowed[keyword] = true
		}
	}
	if len(kinds) == 0 {
		report("type %#v is not one of string, number, integer, boolean, array, object, null or a list of them", schema["type"])
		return problems
	}
	keys := make([]string, 0, len(schema))
	for key := range schema {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !allowed[key] {
			report("keyword %q does not apply to type %v", key, schema["type"])
		}
	}
	if description, present := schema["description"]; present {
		if text, ok := description.(string); !ok || text == "" {
			report("description %#v is not a non-empty string", description)
		}
	}
	if raw, present := schema["enum"]; present {
		values, ok := raw.([]any)
		if !ok || len(values) == 0 {
			report("enum %#v is not a non-empty array", raw)
		}
		seen := map[any]bool{}
		for _, value := range values {
			typed := false
			for _, kind := range kinds {
				typed = typed || schemaValueHasType(value, kind)
			}
			if !typed {
				report("enum value %#v is not of type %v", value, schema["type"])
			}
			if seen[value] {
				report("enum value %#v is repeated", value)
			}
			seen[value] = true
		}
	}
	checkBounds := func(lower, upper string, integer bool) {
		var bounds [2]*float64
		for index, key := range []string{lower, upper} {
			raw, present := schema[key]
			if !present {
				continue
			}
			value, ok := raw.(float64)
			if !ok || integer && (value < 0 || value != math.Trunc(value)) {
				report("%s %#v is not a valid bound", key, raw)
				continue
			}
			bounds[index] = &value
		}
		if bounds[0] != nil && bounds[1] != nil && *bounds[0] > *bounds[1] {
			report("%s %v is greater than %s %v", lower, *bounds[0], upper, *bounds[1])
		}
	}
	checkBounds("minimum", "maximum", false)
	checkBounds("minLength", "maxLength", true)
	checkBounds("minItems", "maxItems", true)
	checkBounds("minProperties", "maxProperties", true)
	if raw, present := schema["uniqueItems"]; present {
		if _, ok := raw.(bool); !ok {
			report("uniqueItems %#v is not a boolean", raw)
		}
	}
	if raw, present := schema["format"]; present {
		if text, ok := raw.(string); !ok || text == "" {
			report("format %#v is not a non-empty string", raw)
		}
	}
	if has["array"] {
		items, ok := schema["items"].(map[string]any)
		if !ok {
			report("array has no items schema")
		} else {
			problems = append(problems, checkPublishedSchema(path+".items", items)...)
		}
	}
	if has["object"] {
		properties := map[string]any{}
		if raw, present := schema["properties"]; present {
			var ok bool
			if properties, ok = raw.(map[string]any); !ok {
				report("properties %#v is not an object", raw)
			}
		}
		names := make([]string, 0, len(properties))
		for name := range properties {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			property, ok := properties[name].(map[string]any)
			if !ok {
				report("property %s is not a schema object", name)
				continue
			}
			problems = append(problems, checkPublishedSchema(path+"."+name, property)...)
		}
		if raw, present := schema["required"]; present {
			required, ok := raw.([]any)
			if !ok {
				report("required %#v is not an array", raw)
			}
			seen := map[string]bool{}
			for _, entry := range required {
				name, ok := entry.(string)
				if _, declared := properties[name]; !ok || !declared {
					report("required entry %#v is not a declared property", entry)
				}
				if seen[name] {
					report("required entry %q is repeated", name)
				}
				seen[name] = true
			}
		}
		switch additional := schema["additionalProperties"].(type) {
		case nil, bool:
		case map[string]any:
			problems = append(problems, checkPublishedSchema(path+".additionalProperties", additional)...)
		default:
			report("additionalProperties %#v is neither a boolean nor a schema", additional)
		}
	}
	return problems
}

func schemaValueHasType(value any, kind string) bool {
	switch kind {
	case "string":
		_, ok := value.(string)
		return ok
	case "number":
		_, ok := value.(float64)
		return ok
	case "integer":
		number, ok := value.(float64)
		return ok && number == math.Trunc(number)
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "null":
		return value == nil
	}
	return false
}

func TestToolsListSchemasAreWellFormedJSONSchema(t *testing.T) {
	handler := newContractHandler(t)
	for _, tool := range listToolsOverRPC(t, handler) {
		// A tool without arguments omits properties, which JSON Schema allows.
		input := tool.InputSchema
		if input["type"] != "object" {
			t.Errorf("%s inputSchema type = %#v, want object", tool.Name, input["type"])
		}
		for _, problem := range checkPublishedSchema(tool.Name+".inputSchema", input) {
			t.Error(problem)
		}
		// An argument description is the only guidance a model gets.
		properties, _ := input["properties"].(map[string]any)
		for name, raw := range properties {
			if property, _ := raw.(map[string]any); property["description"] == nil {
				t.Errorf("%s argument %s has no description", tool.Name, name)
			}
		}
		if tool.OutputSchema != nil {
			if tool.OutputSchema["type"] != "object" {
				t.Errorf("%s outputSchema type = %#v, want object", tool.Name, tool.OutputSchema["type"])
			}
			for _, problem := range checkPublishedSchema(tool.Name+".outputSchema", tool.OutputSchema) {
				t.Error(problem)
			}
		}
	}
}

// argumentGateKeywords are the keywords the argument gate (arguments.go)
// enforces before a handler runs. Another keyword publishes a rule that only
// the handler can enforce, so it is allowed only on the arguments listed in
// argumentsWithHandlerRules.
var argumentGateKeywords = map[string]bool{"type": true, "description": true, "enum": true, "minimum": true, "maximum": true, "items": true}

// Each value says how the handler treats the extra keywords. The population
// handlers are lenient where that is harmless: an empty match_fields selects
// the default fields, and repeated fields or states are dropped.
var argumentsWithHandlerRules = map[string]string{
	"count_conditions.conditions":       "item count, and each item as a condition: TestToolsListHandlerEnforcedKeywords, TestCountConditionsRefusals",
	"find_hosts.condition":              "fields, bounds and predicate count: TestToolsListHandlerEnforcedKeywords",
	"find_hosts.match_fields":           "item count and length: TestToolsListHandlerEnforcedKeywords",
	"get_event_statistics.condition":    "fields, bounds and predicate count: TestToolsListHandlerEnforcedKeywords",
	"get_event_statistics.fields":       "item count and length: TestToolsListHandlerEnforcedKeywords; a repeated field is distributed once",
	"get_event_statistics.include":      "uniqueItems: a repeated part is included once",
	"get_hosts.hostnames":               "item count and length: TestToolsListHandlerEnforcedKeywords; a repeated host is compared once",
	"get_event_statistics.match_fields": "item count and length: TestToolsListHandlerEnforcedKeywords",
	"list_scans.states":                 "uniqueItems: repeated states select the same scans",
}

// TestToolsListSchemasAreTheRulesTheArgumentGateEnforces derives, from every
// argument schema that tools/list publishes, values that the schema forbids:
// a value of another type, a fraction for an integer, a value outside the
// published enum, below the minimum or above the maximum, and an array item
// that breaks the item schema. The argument gate must reject each one before
// the handler runs, with an error that names the argument and repeats the
// published rule, and must reject an undeclared argument with the published
// argument list. docs/MCP.md ("Tool arguments") promises exactly this.
func TestToolsListSchemasAreTheRulesTheArgumentGateEnforces(t *testing.T) {
	handler := newContractHandler(t)
	probes := 0
	for _, tool := range listToolsOverRPC(t, handler) {
		properties, _ := tool.InputSchema["properties"].(map[string]any)
		declared := make([]any, 0, len(properties))
		for name := range properties {
			declared = append(declared, name)
		}
		sort.Slice(declared, func(i, j int) bool { return declared[i].(string) < declared[j].(string) })

		unknown := dispatchTool(t, handler, tool.Name, map[string]any{"not_a_declared_argument": 1})
		assertToolErrorMentions(t, tool.Name+" with an undeclared argument", unknown, "not_a_declared_argument")
		if unknown.IsError {
			details := decodeJSONObject(t, unknown.Text)
			if !reflect.DeepEqual(details["allowed_arguments"], declared) {
				t.Errorf("%s allowed_arguments = %v, tools/list declares %v", tool.Name, details["allowed_arguments"], declared)
			}
		}

		for name, raw := range properties {
			schema := raw.(map[string]any)
			if kind, _ := schema["type"].(string); kind == "" || kind == "null" {
				t.Errorf("%s argument %s has type %#v; the argument gate reads one non-null type name", tool.Name, name, schema["type"])
			}
			for keyword := range schema {
				if _, listed := argumentsWithHandlerRules[tool.Name+"."+name]; !argumentGateKeywords[keyword] && !listed {
					t.Errorf("%s argument %s publishes %q, which the argument gate does not enforce", tool.Name, name, keyword)
				}
			}
			for _, probe := range forbiddenArgumentValues(name, schema) {
				probes++
				call := fmt.Sprintf("%s %s=%#v (%s)", tool.Name, name, probe.value, probe.breaks)
				result := dispatchTool(t, handler, tool.Name, map[string]any{name: probe.value})
				assertToolErrorMentions(t, call, result, probe.argument)
				if !result.IsError {
					continue
				}
				details := decodeJSONObject(t, result.Text)
				if details["argument"] != probe.argument {
					t.Errorf("%s: error names argument %#v, want %q: %s", call, details["argument"], probe.argument, result.Text)
				}
				for key, want := range probe.details {
					if !reflect.DeepEqual(details[key], want) {
						t.Errorf("%s: error %s = %#v, tools/list publishes %#v", call, key, details[key], want)
					}
				}
			}
		}
	}
	if probes < 100 {
		t.Fatalf("only %d argument probes ran; the catalogue lost its argument schemas", probes)
	}
}

type forbiddenArgument struct {
	value    any
	argument string         // the argument the error must name
	breaks   string         // the published rule the value breaks
	details  map[string]any // error fields that must repeat the published rule
}

// forbiddenArgumentValues returns values that schema forbids and that the gate
// cannot read losslessly as the declared type (a numeric string is a valid
// number, a number a valid string).
func forbiddenArgumentValues(name string, schema map[string]any) []forbiddenArgument {
	var probes []forbiddenArgument
	add := func(value any, breaks string, details map[string]any) {
		probes = append(probes, forbiddenArgument{value: value, argument: name, breaks: breaks, details: details})
	}
	switch schema["type"] {
	case "string":
		add(true, "type", nil)
	case "number":
		add("not-a-number", "type", nil)
	case "integer":
		add("not-a-number", "type", nil)
		add(1.5, "integer", nil)
	case "boolean":
		add("not-a-boolean", "type", nil)
	case "array":
		add(true, "type", nil)
		if items, ok := schema["items"].(map[string]any); ok {
			for _, item := range forbiddenArgumentValues(name+"[0]", items) {
				item.value = []any{item.value}
				item.breaks = "items " + item.breaks
				probes = append(probes, item)
			}
		}
	case "object":
		add("not-an-object", "type", nil)
	}
	if values, ok := schema["enum"].([]any); ok {
		add("not-a-published-value", "enum", map[string]any{"allowed_values": values})
	}
	step := 0.5
	if schema["type"] == "integer" {
		step = 1
	}
	if minimum, ok := schema["minimum"].(float64); ok {
		add(minimum-step, "minimum", map[string]any{"minimum": minimum})
	}
	if maximum, ok := schema["maximum"].(float64); ok {
		add(maximum+step, "maximum", map[string]any{"maximum": maximum})
	}
	return probes
}

// TestToolsListHandlerEnforcedKeywords covers the published rules that the
// argument gate leaves to the population handlers: the item count and item
// length of match_fields, and the fields, bounds and predicate count of
// condition.
func TestToolsListHandlerEnforcedKeywords(t *testing.T) {
	handler := newPopulationContractHandler(t)
	pivot := "aaaaaaaaaaaaaaaa"
	tooManyValues := make([]any, storage.MaxPopulationPredicateValues+1)
	for index := range tooManyValues {
		tooManyValues[index] = fmt.Sprintf("value-%d", index)
	}
	query := map[string]any{"query": "Temp"}
	for _, test := range []struct {
		breaks, tool string
		args         map[string]any
		want         []string
	}{
		{"fields maxItems", "get_event_statistics", map[string]any{"condition": query, "fields": []any{"module", "title", "entity", "level", "path", "sha256", "sha1", "md5", "object_id"}}, []string{"fields", "8"}},
		{"fields items minLength", "get_event_statistics", map[string]any{"condition": query, "fields": []any{""}}, []string{"Invalid distribution field"}},
		{"hostnames maxItems", "get_hosts", map[string]any{"hostnames": []any{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"}}, []string{"hostnames", "10"}},
		{"hostnames minItems", "get_hosts", map[string]any{"hostnames": []any{}}, []string{"hostnames is required"}},
		{"conditions maxItems", "count_conditions", map[string]any{"conditions": slices.Repeat([]any{query}, maxCountedConditions+1)}, []string{"conditions", "12"}},
		{"conditions minItems", "count_conditions", map[string]any{"conditions": []any{}}, []string{"conditions is required"}},
		{"conditions items additionalProperties", "count_conditions", map[string]any{"conditions": []any{query, map[string]any{"query": "Temp", "not_a_field": true}}}, []string{"conditions[1]", "not_a_field"}},
	} {
		result := dispatchTool(t, handler, test.tool, test.args)
		assertToolErrorMentions(t, test.tool+" "+test.breaks, result, test.want...)
	}
	for _, tool := range []string{"get_event_statistics", "find_hosts"} {
		tests := []struct {
			breaks string
			args   map[string]any
			want   []string
		}{
			{"match_fields maxItems", map[string]any{"event_id": pivot, "match_fields": []any{"object_type", "title", "entity", "module", "level"}}, []string{"match_fields", "4"}},
			{"match_fields items minLength", map[string]any{"event_id": pivot, "match_fields": []any{""}}, []string{"Invalid match field"}},
			{"condition additionalProperties", map[string]any{"condition": map[string]any{"query": "Temp", "not_a_field": true}}, []string{"not_a_field"}},
			{"condition.min_score maximum", map[string]any{"condition": map[string]any{"query": "Temp", "min_score": 101}}, []string{"condition.min_score"}},
			{"condition.exact maxProperties", map[string]any{"condition": map[string]any{"exact": map[string]any{"title": "a", "entity": "b", "module": "c", "level": "d", "object_id": "e"}}}, []string{"condition.exact", "4"}},
			{"condition.contains value maxItems", map[string]any{"condition": map[string]any{"contains": map[string]any{"title": tooManyValues}}}, []string{"condition.contains", "20"}},
			{"condition.exclude additionalProperties", map[string]any{"condition": map[string]any{"query": "Temp", "exclude": map[string]any{"not_a_field": true}}}, []string{"condition.exclude", "not_a_field"}},
		}
		for _, test := range tests {
			result := dispatchTool(t, handler, tool, test.args)
			assertToolErrorMentions(t, tool+" "+test.breaks, result, test.want...)
		}
	}
}

// TestToolsListRequiredArgumentsAreEnforced omits each published required
// argument in turn while supplying valid values for the others. The argument
// gate does not check presence; every handler must, and must do so before it
// writes.
func TestToolsListRequiredArgumentsAreEnforced(t *testing.T) {
	fixture := newArgumentFixture(t)
	handler := fixture.handler
	valid := map[string]any{
		"event_id": fixture.evil, "event_ids": []any{fixture.evil},
		"tag": "required-probe", "tags": []any{"required-probe"},
		"comment": "required probe", "pattern": "required-probe", "name": "required probe",
		"selection_id": 1, "id": 1, "hostname": "HOST1",
		"from": "2026-01-08T00:00:00Z", "to": "2026-01-09T00:00:00Z",
	}
	// apply_agent_annotation_bundle rejects a call without complete provenance
	// before it looks at tags and comment, so the probe supplies it.
	extra := map[string]map[string]any{
		"apply_agent_annotation_bundle": {
			"run_id": "run-1", "scenario_id": "score-shadow-correlation", "seed_event_id": fixture.backdoor,
			"parent_event_id": fixture.backdoor, "relationship": "same source", "relation_type": "same_source_log",
			"evidence_event_ids": []any{fixture.evil, fixture.backdoor}, "candidate_family": "probe", "severity": "high",
			"disposition": "suspicious", "gate_version": storage.AnnotationGateScoreShadowV1, "reason": "probe",
		},
	}
	// The bundle reports a missing tag list as "requires at least one tag".
	mentions := map[string]string{"apply_agent_annotation_bundle.tags": "tag"}
	checked := 0
	for _, tool := range listToolsOverRPC(t, handler) {
		required, _ := tool.InputSchema["required"].([]any)
		for _, omittedEntry := range required {
			omitted := omittedEntry.(string)
			arguments := map[string]any{}
			for name, value := range extra[tool.Name] {
				arguments[name] = value
			}
			for _, entry := range required {
				if name := entry.(string); name != omitted {
					value, ok := valid[name]
					if !ok {
						t.Fatalf("no valid value for required argument %s of %s; add one to this test", name, tool.Name)
					}
					arguments[name] = value
				}
			}
			checked++
			mention, overridden := mentions[tool.Name+"."+omitted]
			if !overridden {
				mention = omitted
			}
			result := dispatchTool(t, handler, tool.Name, arguments)
			assertToolErrorMentions(t, fmt.Sprintf("%s without %s", tool.Name, omitted), result, mention)
		}
	}
	if checked < 30 {
		t.Fatalf("only %d required arguments were checked; the catalogue lost its required lists", checked)
	}

	// None of the rejected calls wrote anything.
	annotations, err := handler.annotations.GetEventAnnotations(fixture.evil)
	if err != nil {
		t.Fatal(err)
	}
	if len(annotations.Tags) != 1 || annotations.Tags[0].Name != "a" || annotations.Bookmarked || annotations.CommentCount != 0 {
		t.Errorf("rejected calls changed the annotations of %s: %+v", fixture.evil, annotations)
	}
	if selections, err := handler.annotations.ListSelections(); err != nil || len(selections) != 0 {
		t.Errorf("rejected calls created selections %+v (err %v)", selections, err)
	}
	if filters, err := handler.annotations.GetExclusionFilters(); err != nil || len(filters) != 1 {
		t.Errorf("rejected calls changed the exclusion filters to %+v (err %v)", filters, err)
	}
}
