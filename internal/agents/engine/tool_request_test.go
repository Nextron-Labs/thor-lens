package engine

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
)

// TestModelFollowUpNumbersAreNormalizedToArgumentTypes decodes a follow-up the
// way the model clients do (encoding/json into llm.ToolRequest), so numbers
// arrive as float64 and must become the integer or string their argument takes.
func TestModelFollowUpNumbersAreNormalizedToArgumentTypes(t *testing.T) {
	var request llm.ToolRequest
	if err := json.Unmarshal([]byte(`{"tool":"find_related_events","arguments":{
		"event_id": 4711, "time_window_minutes": 15, "max_score": 20.0, "limit": "30"}}`), &request); err != nil {
		t.Fatal(err)
	}
	if _, ok := request.Arguments["limit"].(string); !ok {
		t.Fatalf("decoded limit = %#v, want the string the model sent", request.Arguments["limit"])
	}
	if _, ok := request.Arguments["max_score"].(float64); !ok {
		t.Fatalf("decoded max_score = %#v, want a float64 JSON number", request.Arguments["max_score"])
	}

	normalized, err := normalizeToolRequest(request, nil)
	if err != nil {
		t.Fatalf("normalizeToolRequest() error = %v", err)
	}
	want := map[string]interface{}{"event_id": "4711", "time_window_minutes": 15, "max_score": 20, "limit": 30}
	if !reflect.DeepEqual(normalized.Arguments, want) {
		t.Fatalf("normalized arguments = %#v, want %#v", normalized.Arguments, want)
	}
}

func TestNormalizeToolRequestCoercesArgumentTypes(t *testing.T) {
	tests := []struct {
		name    string
		tool    string
		args    map[string]interface{}
		want    map[string]interface{}
		wantErr string
	}{
		{name: "integer from int", tool: "search_events", args: map[string]interface{}{"query": "x", "limit": 7},
			want: map[string]interface{}{"query": "x", "limit": 7}},
		{name: "integer from whole float64", tool: "search_events", args: map[string]interface{}{"query": "x", "limit": float64(25)},
			want: map[string]interface{}{"query": "x", "limit": 25}},
		{name: "integer from negative whole float64", tool: "search_events", args: map[string]interface{}{"query": "x", "min_score": float64(-5)},
			want: map[string]interface{}{"query": "x", "min_score": -5}},
		{name: "integer from fractional float64", tool: "search_events", args: map[string]interface{}{"query": "x", "limit": 2.5},
			wantErr: "search_events.limit must be an integer"},
		{name: "integer from float64 beyond exact range", tool: "search_events", args: map[string]interface{}{"query": "x", "limit": float64(maxExactJSONInteger)},
			wantErr: "search_events.limit must be an integer"},
		{name: "integer from padded numeric string", tool: "search_events", args: map[string]interface{}{"query": "x", "limit": " 12 "},
			want: map[string]interface{}{"query": "x", "limit": 12}},
		{name: "integer from non-numeric string", tool: "search_events", args: map[string]interface{}{"query": "x", "limit": "many"},
			wantErr: "search_events.limit must be an integer"},
		// No model client decodes with UseNumber, so json.Number and int64
		// never reach normalization today; they are rejected, not converted.
		{name: "integer from json.Number", tool: "search_events", args: map[string]interface{}{"query": "x", "limit": json.Number("7")},
			wantErr: "search_events.limit must be an integer"},
		{name: "integer from int64", tool: "search_events", args: map[string]interface{}{"query": "x", "limit": int64(7)},
			wantErr: "search_events.limit must be an integer"},
		{name: "integer from bool", tool: "search_events", args: map[string]interface{}{"query": "x", "limit": true},
			wantErr: "search_events.limit must be an integer"},
		{name: "bool from bool", tool: "search_events", args: map[string]interface{}{"query": "x", "include_untimed": true},
			want: map[string]interface{}{"query": "x", "include_untimed": true}},
		{name: "bool from padded string", tool: "search_events", args: map[string]interface{}{"query": "x", "sort_descending": " TRUE "},
			want: map[string]interface{}{"query": "x", "sort_descending": true}},
		{name: "bool from non-bool string", tool: "search_events", args: map[string]interface{}{"query": "x", "include_untimed": "yes"},
			wantErr: "search_events.include_untimed must be true or false"},
		{name: "bool from float64", tool: "search_events", args: map[string]interface{}{"query": "x", "include_untimed": float64(1)},
			wantErr: "search_events.include_untimed must be true or false"},
		{name: "string from string keeps padding", tool: "search_events", args: map[string]interface{}{"query": "  x  "},
			want: map[string]interface{}{"query": "  x  "}},
		{name: "event ID from whole float64", tool: "get_event", args: map[string]interface{}{"event_id": float64(4711)},
			want: map[string]interface{}{"event_id": "4711"}},
		{name: "event ID from int", tool: "get_event", args: map[string]interface{}{"event_id": 42},
			want: map[string]interface{}{"event_id": "42"}},
		{name: "event ID from fractional float64", tool: "get_event", args: map[string]interface{}{"event_id": 1.5},
			wantErr: "get_event.event_id must be a string"},
		{name: "event ID from float64 beyond exact range", tool: "get_event", args: map[string]interface{}{"event_id": float64(maxExactJSONInteger)},
			wantErr: "get_event.event_id must be a string"},
		{name: "event ID from bool", tool: "get_event", args: map[string]interface{}{"event_id": true},
			wantErr: "get_event.event_id must be a string"},
		{name: "null reads as omitted", tool: "search_events", args: map[string]interface{}{"query": "x", "limit": nil},
			want: map[string]interface{}{"query": "x"}},
		{name: "argument names are trimmed and lower-cased", tool: " Search_Events ", args: map[string]interface{}{" Query ": "x", "LIMIT": float64(5)},
			want: map[string]interface{}{"query": "x", "limit": 5}},
		{name: "argument of another tool", tool: "search_events", args: map[string]interface{}{"query": "x", "radius": 5},
			wantErr: `argument "radius" is not allowed for search_events`},
		{name: "nil arguments", tool: "get_case_info", args: nil, want: map[string]interface{}{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := normalizeToolRequest(llm.ToolRequest{Tool: tt.tool, Arguments: tt.args}, nil)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("normalizeToolRequest() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeToolRequest() error = %v", err)
			}
			if got.Tool != strings.ToLower(strings.TrimSpace(tt.tool)) {
				t.Fatalf("tool = %q, want the trimmed lower-case name", got.Tool)
			}
			if !reflect.DeepEqual(got.Arguments, tt.want) {
				t.Fatalf("arguments = %#v, want %#v", got.Arguments, tt.want)
			}
		})
	}
}

func TestNormalizeToolRequestEventIDFallback(t *testing.T) {
	tests := []struct {
		name    string
		args    map[string]interface{}
		todo    *TodoItem
		want    string
		wantErr string
	}{
		{name: "explicit ID is kept", args: map[string]interface{}{"event_id": "explicit"}, todo: &TodoItem{Lineage: Lineage{ParentEventID: "parent"}, EventID: "own"}, want: "explicit"},
		{name: "parent wins over own event", todo: &TodoItem{Lineage: Lineage{ParentEventID: "parent"}, EventID: "own"}, want: "parent"},
		{name: "own event without parent", todo: &TodoItem{EventID: "own"}, want: "own"},
		{name: "blank ID falls back", args: map[string]interface{}{"event_id": "   "}, todo: &TodoItem{EventID: "own"}, want: "own"},
		{name: "no fallback on the todo", todo: &TodoItem{}, wantErr: "get_events_around_time requires event_id"},
		{name: "no todo", wantErr: "get_events_around_time requires event_id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := normalizeToolRequest(llm.ToolRequest{Tool: "get_events_around_time", Arguments: tt.args}, tt.todo)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("normalizeToolRequest() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeToolRequest() error = %v", err)
			}
			if got.Arguments["event_id"] != tt.want {
				t.Fatalf("event_id = %#v, want %q", got.Arguments["event_id"], tt.want)
			}
		})
	}
	for _, tool := range []string{"get_high_score_events", "search_events", "get_case_info"} {
		if toolRequiresEventID(tool) {
			t.Fatalf("toolRequiresEventID(%q) = true, want false", tool)
		}
	}
}

// TestToolArgumentGetters pins the getters on raw, unnormalized values: they
// read JSON-decoded and parsed values leniently and fall back otherwise.
func TestToolArgumentGetters(t *testing.T) {
	request := llm.ToolRequest{Arguments: map[string]interface{}{
		"int": 3, "int64": int64(4), "float": 5.9, "number": json.Number("7"), "fraction": json.Number("7.5"),
		"digits": " 12 ", "word": "many", "flag": true, "flag_text": " false ", "blank": "   ", "padded": "  value ",
	}}

	intTests := []struct {
		name string
		want int
	}{
		{"int", 3}, {"int64", 4}, {"float", 5}, {"number", 7}, {"fraction", -1},
		{"digits", 12}, {"word", -1}, {"flag", -1}, {"missing", -1},
	}
	for _, tt := range intTests {
		if got := toolIntArgument(request, tt.name, -1); got != tt.want {
			t.Errorf("toolIntArgument(%q) = %d, want %d", tt.name, got, tt.want)
		}
	}

	boolTests := []struct {
		name string
		want bool
	}{
		{"flag", true}, {"flag_text", false}, {"word", true}, {"int", true}, {"missing", true},
	}
	for _, tt := range boolTests {
		if got := toolBoolArgument(request, tt.name, true); got != tt.want {
			t.Errorf("toolBoolArgument(%q) = %t, want %t", tt.name, got, tt.want)
		}
	}

	stringTests := []struct {
		name string
		want string
	}{
		{"padded", "value"}, {"blank", "fallback"}, {"int", "fallback"}, {"missing", "fallback"},
	}
	for _, tt := range stringTests {
		if got := toolStringArgument(request, tt.name, "fallback"); got != tt.want {
			t.Errorf("toolStringArgument(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}

	limitTests := []struct {
		limit    interface{}
		fallback int
		want     int
	}{
		{limit: 20, fallback: 50, want: 20},
		{limit: 0, fallback: 50, want: 50},
		{limit: -3, fallback: 50, want: 50},
		{limit: 500, fallback: 50, want: maxFollowUpResults},
		{limit: "many", fallback: 50, want: 50},
		{limit: nil, fallback: 150, want: maxFollowUpResults},
	}
	for _, tt := range limitTests {
		limited := llm.ToolRequest{Arguments: map[string]interface{}{}}
		if tt.limit != nil {
			limited.Arguments["limit"] = tt.limit
		}
		if got := boundedToolLimit(limited, tt.fallback); got != tt.want {
			t.Errorf("boundedToolLimit(limit=%#v, fallback=%d) = %d, want %d", tt.limit, tt.fallback, got, tt.want)
		}
	}
}

func TestParseToolRequestString(t *testing.T) {
	tests := []struct {
		query   string
		want    llm.ToolRequest
		wantErr string
	}{
		{query: ` Get_Event( Event_ID = "42" ) `, want: llm.ToolRequest{Tool: "get_event", Arguments: map[string]interface{}{"event_id": "42"}}},
		{query: `search_events(query='a, b (c)', limit=5,)`, want: llm.ToolRequest{Tool: "search_events", Arguments: map[string]interface{}{"query": "a, b (c)", "limit": "5"}}},
		{query: `get_case_info()`, want: llm.ToolRequest{Tool: "get_case_info", Arguments: map[string]interface{}{}}},
		{query: `search_events`, wantErr: `unsupported query "search_events"`},
		{query: `(query='x')`, wantErr: `unsupported query "(query='x')"`},
		{query: `search_events(query='x') limit=5`, wantErr: `unsupported query "search_events(query='x') limit=5"`},
		{query: `search_events(query=(x))`, wantErr: `invalid query "search_events(query=(x))": unexpected parenthesis`},
		{query: `search_events(query='x)`, wantErr: `invalid query "search_events(query='x)": unbalanced quote`},
		{query: `search_events(query)`, wantErr: `invalid query argument "query"`},
		{query: `search_events(query=)`, wantErr: `invalid query argument "query="`},
		{query: `search_events(=x)`, wantErr: `invalid query argument "=x"`},
		{query: `search_events(limit=1, LIMIT=2)`, wantErr: `duplicate query argument "limit"`},
		{query: `search_events(query='a'b)`, wantErr: `unbalanced quoted value for "query"`},
		{query: `search_events(query=a'b')`, wantErr: `unbalanced quoted value for "query"`},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			got, err := parseToolRequestString(tt.query)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("parseToolRequestString() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseToolRequestString() error = %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("parseToolRequestString() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestToolRequestFromTodo(t *testing.T) {
	structured := llm.ToolRequest{Tool: "get_event", Arguments: map[string]interface{}{"event_id": "e1"}}
	defaultSeeds := llm.ToolRequest{Tool: "get_high_score_events", Arguments: map[string]interface{}{
		"min_score": 70, "limit": defaultHighScorePageSize,
	}}
	tests := []struct {
		name    string
		todo    *TodoItem
		query   string
		want    llm.ToolRequest
		wantErr string
	}{
		{name: "structured value", todo: &TodoItem{Metadata: map[string]interface{}{"tool_request": structured}}, query: "get_case_info()", want: structured},
		{name: "structured pointer", todo: &TodoItem{Metadata: map[string]interface{}{"tool_request": &structured}}, want: structured},
		{name: "nil structured pointer", todo: &TodoItem{Metadata: map[string]interface{}{"tool_request": (*llm.ToolRequest)(nil)}},
			wantErr: "invalid structured tool request"},
		{name: "decoded JSON object", todo: &TodoItem{Metadata: map[string]interface{}{"tool_request": map[string]interface{}{
			"tool": "search_events", "arguments": map[string]interface{}{"query": "x", "limit": float64(5)},
		}}}, want: llm.ToolRequest{Tool: "search_events", Arguments: map[string]interface{}{"query": "x", "limit": float64(5)}}},
		{name: "decoded JSON object without tool", todo: &TodoItem{Metadata: map[string]interface{}{"tool_request": map[string]interface{}{
			"arguments": map[string]interface{}{"query": "x"},
		}}}, wantErr: "invalid structured tool request"},
		{name: "not an object", todo: &TodoItem{Metadata: map[string]interface{}{"tool_request": "get_case_info()"}},
			wantErr: "invalid structured tool request"},
		{name: "not encodable", todo: &TodoItem{Metadata: map[string]interface{}{"tool_request": make(chan int)}},
			wantErr: "invalid structured tool request"},
		{name: "empty query", todo: &TodoItem{}, want: defaultSeeds},
		{name: "blank query without todo", query: "   ", want: defaultSeeds},
		{name: "query string", todo: &TodoItem{Metadata: map[string]interface{}{"query": "unused"}}, query: "get_event(event_id=e1)", want: structured},
		{name: "invalid query string", query: "get_event", wantErr: `unsupported query "get_event"`},
	}
	engine := &Engine{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := engine.toolRequestFromTodo(tt.todo, tt.query)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("toolRequestFromTodo() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("toolRequestFromTodo() error = %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("toolRequestFromTodo() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestLooksLikeToolRequest(t *testing.T) {
	for value, want := range map[string]bool{
		" Search_Events(query='x')": true,
		"get_case_info()":           true,
		"search_events":             false,
		"add_tag(event_id=e1)":      false,
		"look at search_events(":    false,
	} {
		if got := looksLikeToolRequest(value); got != want {
			t.Errorf("looksLikeToolRequest(%q) = %t, want %t", value, got, want)
		}
	}
}
