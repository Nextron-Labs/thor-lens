package mcp

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

// The reasons a population exact field is refused, as both selector modes
// report them under "details".
const (
	populationFieldEmpty       = "field is empty"
	populationFieldUnsupported = "supported fields are normalized event fields or object.<key>[.<key>...]"
	populationPathTooDeep      = "object paths support one to four simple keys"
	populationPathKeyInvalid   = "object path keys must start with a letter or underscore and contain at most 64 letters, digits, or underscores"
)

// TestMCPPopulationSelectorsNormalizeExactFields pins the exact-field grammar
// that match_fields and condition.exact share: a normalized column in any case
// and with surrounding space becomes its lower-case name, and an object path
// keeps the spelling of its one to four keys because JSON keys are
// case-sensitive.
func TestMCPPopulationSelectorsNormalizeExactFields(t *testing.T) {
	handler := newPopulationContractHandler(t)
	key64 := "k" + strings.Repeat("0", 63)
	for _, test := range []struct{ raw, want string }{
		{"Object_Type", "object_type"},
		{" title ", "title"},
		{"ENTITY", "entity"},
		{"Module", "module"},
		{"level", "level"},
		{"Record_Kind", "record_kind"},
		{"OBJECT_ID", "object_id"},
		{"OBJECT.Path", "object.Path"},
		{"Object.ProductName", "object.ProductName"},
		{"object.hashes.sha256", "object.hashes.sha256"},
		{"object.a.b.c.d", "object.a.b.c.d"},
		{"object._x9", "object._x9"},
		{"object." + key64, "object." + key64},
	} {
		t.Run(test.raw, func(t *testing.T) {
			var statistics eventStatisticsResponse
			callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{
				"condition": map[string]any{"exact": map[string]any{test.raw: "value"}},
			}, &statistics)
			if got := statistics.Condition.ExactPredicates; len(got) != 1 || got[0].Field != test.want || got[0].Value != "value" {
				t.Fatalf("condition.exact %q = %#v, want field %q", test.raw, got, test.want)
			}

			result := callPopulationTool(t, handler, "get_event_statistics", map[string]any{
				"event_id": "aaaaaaaaaaaaaaaa", "match_fields": []any{test.raw},
			})
			if result.IsError {
				// The field is valid, but the pivot event has no value there.
				refusal := populationToolRefusal(t, result)
				if refusal["error"] != "Pivot field is unavailable" || refusal["field"] != test.want {
					t.Fatalf("match_fields %q refused = %#v, want field %q", test.raw, refusal, test.want)
				}
				return
			}
			var pivot eventStatisticsResponse
			decodeToolResult(t, result, &pivot)
			if len(pivot.Selector.MatchFields) != 1 || pivot.Selector.MatchFields[0] != test.want {
				t.Fatalf("match_fields %q = %#v, want %q", test.raw, pivot.Selector.MatchFields, test.want)
			}
		})
	}
}

// TestMCPPopulationSelectorsRefuseUnsupportedExactFields pins the fields both
// selector modes refuse and the reason they give.
func TestMCPPopulationSelectorsRefuseUnsupportedExactFields(t *testing.T) {
	handler := newPopulationContractHandler(t)
	for _, test := range []struct{ raw, reason string }{
		{"", populationFieldEmpty},
		{" ", populationFieldEmpty},
		{"hostname", populationFieldUnsupported},
		{"raw_object", populationFieldUnsupported},
		{"object", populationFieldUnsupported},
		{"objectx.path", populationFieldUnsupported},
		{"object .path", populationFieldUnsupported},
		{"object.a.b.c.d.e", populationPathTooDeep},
		{"object.a.b.c.d.", populationPathTooDeep},
		{"object.", populationPathKeyInvalid},
		{"object.1a", populationPathKeyInvalid},
		{"object.a-b", populationPathKeyInvalid},
		{"object.a..b", populationPathKeyInvalid},
		{"object.a b", populationPathKeyInvalid},
		{"object.päth", populationPathKeyInvalid},
		{"object.hashes[0]", populationPathKeyInvalid},
		{"object.paths[*]", populationPathKeyInvalid},
		{"object.$.path", populationPathKeyInvalid},
		{"object." + strings.Repeat("k", 65), populationPathKeyInvalid},
	} {
		t.Run(test.raw, func(t *testing.T) {
			refusal := populationToolRefusal(t, callPopulationTool(t, handler, "get_event_statistics", map[string]any{
				"condition": map[string]any{"exact": map[string]any{test.raw: "value"}},
			}))
			if refusal["error"] != "condition.exact contains an unsupported field" || refusal["field"] != test.raw || refusal["details"] != test.reason {
				t.Fatalf("condition.exact %q refusal = %#v, want reason %q", test.raw, refusal, test.reason)
			}

			refusal = populationToolRefusal(t, callPopulationTool(t, handler, "get_event_statistics", map[string]any{
				"event_id": "aaaaaaaaaaaaaaaa", "match_fields": []any{test.raw},
			}))
			if refusal["error"] != "Invalid match field" || refusal["field"] != test.raw || refusal["details"] != test.reason {
				t.Fatalf("match_fields %q refusal = %#v, want reason %q", test.raw, refusal, test.reason)
			}
		})
	}
}

// TestMCPPopulationPivotSelectorFields pins the pivot defaults, duplicate
// handling and the field count limit of match_fields.
func TestMCPPopulationPivotSelectorFields(t *testing.T) {
	handler := newPopulationContractHandler(t)
	for name, test := range map[string]struct {
		matchFields any
		want        []string
	}{
		"default":            {nil, []string{"object_type", "entity"}},
		"empty list":         {[]any{}, []string{"object_type", "entity"}},
		"duplicate spelling": {[]any{"entity", " ENTITY ", "Entity"}, []string{"entity"}},
		"four fields":        {[]any{"title", "module", "level", "object.ProductName"}, []string{"title", "module", "level", "object.ProductName"}},
	} {
		t.Run(name, func(t *testing.T) {
			args := map[string]any{"event_id": "aaaaaaaaaaaaaaaa"}
			if test.matchFields != nil {
				args["match_fields"] = test.matchFields
			}
			var response eventStatisticsResponse
			callRegisteredPopulationTool(t, handler, "get_event_statistics", args, &response)
			if strings.Join(response.Selector.MatchFields, ",") != strings.Join(test.want, ",") || len(response.Condition.ExactPredicates) != len(test.want) {
				t.Fatalf("match fields = %#v, predicates = %#v, want %#v", response.Selector.MatchFields, response.Condition.ExactPredicates, test.want)
			}
		})
	}

	refusal := populationToolRefusal(t, callPopulationTool(t, handler, "get_event_statistics", map[string]any{
		"event_id": "aaaaaaaaaaaaaaaa", "match_fields": []any{"title", "module", "level", "entity", "object_id"},
	}))
	if refusal["error"] != "match_fields accepts at most 4 fields" {
		t.Fatalf("five match fields refusal = %#v", refusal)
	}
}

// TestMCPPopulationPivotFieldValueReadsScalars pins how a pivot reads each
// normalized column and an object path of the pivot event.
func TestMCPPopulationPivotFieldValueReadsScalars(t *testing.T) {
	event := &storage.EventRow{
		ObjectType: "file", Title: " Title ", StoredEntity: "stored-entity", Module: "Filescan",
		Level: "Alert", RecordKind: "assessment", ObjectID: "object-1",
		RawObject: `{"path":"C:\\a.exe","size":42,"ratio":0.5,"signed":true,"nested":{"a":{"b":{"c":"deep"}}},` +
			`"list":["x"],"object":{"k":"v"},"none":null,"blank":"  ","long":"` + strings.Repeat("x", maxPopulationExactValueBytes+1) + `"}`,
	}
	for field, want := range map[string]string{
		"object_type": "file", "title": "Title", "entity": "stored-entity", "module": "Filescan",
		"level": "Alert", "record_kind": "assessment", "object_id": "object-1",
		"object.path": `C:\a.exe`, "object.size": "42", "object.ratio": "0.5", "object.signed": "true",
		"object.nested.a.b.c": "deep",
	} {
		value, err := populationPivotFieldValue(event, field)
		if err != nil || value != want {
			t.Errorf("populationPivotFieldValue(%q) = %q, %v; want %q", field, value, err, want)
		}
	}
	for field, want := range map[string]string{
		"object.missing":     "object path does not exist",
		"object.path.x":      "object path is not scalar",
		"object.list":        "object path must resolve to a string, number, or boolean",
		"object.object":      "object path must resolve to a string, number, or boolean",
		"object.none":        "object path must resolve to a string, number, or boolean",
		"object.blank":       "field is empty",
		"object.long":        "field exceeds the 4096-byte exact-pivot limit",
		"object.nested.a.b":  "object path must resolve to a string, number, or boolean",
		"object.nested.a.bc": "object path does not exist",
	} {
		if _, err := populationPivotFieldValue(event, field); err == nil || err.Error() != want {
			t.Errorf("populationPivotFieldValue(%q) error = %v, want %q", field, err, want)
		}
	}
	if _, err := populationPivotFieldValue(&storage.EventRow{RawObject: "not-json"}, "object.path"); err == nil || err.Error() != "raw object is not valid JSON" {
		t.Errorf("invalid raw object error = %v", err)
	}
	if _, err := populationPivotFieldValue(&storage.EventRow{}, "module"); err == nil || err.Error() != "field is empty" {
		t.Errorf("empty column error = %v", err)
	}
	// A column storage adds to its exact fields must be readable from a pivot.
	for _, field := range storage.PopulationExactFields() {
		if _, err := populationPivotFieldValue(event, field); err != nil {
			t.Errorf("pivot cannot read exact field %q: %v", field, err)
		}
	}
}

// TestMCPPopulationConditionAccepts pins what an explicit condition accepts
// and the filter it becomes.
func TestMCPPopulationConditionAccepts(t *testing.T) {
	handler := newPopulationContractHandler(t)
	for name, test := range map[string]struct {
		condition map[string]any
		check     func(eventStatisticsResponse) bool
	}{
		"trimmed query": {map[string]any{"query": "  TeamViewer  "}, func(r eventStatisticsResponse) bool {
			return r.Selector.Query == "TeamViewer" && r.Condition.Search == "TeamViewer" && r.Matches.SourceRecords == 2
		}},
		"null keys are absent": {map[string]any{"query": "TeamViewer", "exact": nil, "min_score": nil, "max_score": nil}, func(r eventStatisticsResponse) bool {
			return r.Condition.MinScore == 0 && r.Condition.MaxScore == nil && len(r.Condition.ExactPredicates) == 0 && r.Matches.SourceRecords == 2
		}},
		"null query with exact": {map[string]any{"query": nil, "exact": map[string]any{"object_type": "file"}}, func(r eventStatisticsResponse) bool {
			return r.Selector.Query == "" && len(r.Condition.ExactPredicates) == 1
		}},
		"trimmed exact value": {map[string]any{"exact": map[string]any{"object_type": " FILE "}}, func(r eventStatisticsResponse) bool {
			return len(r.Condition.ExactPredicates) == 1 && r.Condition.ExactPredicates[0].Value == "FILE"
		}},
		"four exact predicates": {map[string]any{"exact": map[string]any{"object_type": "file", "module": "files", "level": "warning", "object.ProductName": "teamviewer"}}, func(r eventStatisticsResponse) bool {
			return len(r.Condition.ExactPredicates) == 4 && r.Matches.SourceRecords == 2
		}},
		"same field and value twice": {map[string]any{"exact": map[string]any{"title": "TeamViewer finding", "Title": "teamviewer FINDING"}}, func(r eventStatisticsResponse) bool {
			return len(r.Condition.ExactPredicates) == 1 && r.Condition.ExactPredicates[0].Field == "title" && r.Matches.SourceRecords == 2
		}},
		"object keys differing in case": {map[string]any{"exact": map[string]any{"object.ProductName": "TeamViewer", "object.productname": "TeamViewer"}}, func(r eventStatisticsResponse) bool {
			return len(r.Condition.ExactPredicates) == 2 && r.Matches.SourceRecords == 0
		}},
		"integer score bounds": {map[string]any{"query": "TeamViewer", "min_score": 80, "max_score": 90}, func(r eventStatisticsResponse) bool {
			return r.Condition.MinScore == 80 && r.Condition.MaxScore != nil && *r.Condition.MaxScore == 90 && r.Matches.SourceRecords == 1
		}},
		"equal score bounds": {map[string]any{"query": "TeamViewer", "min_score": 70.0, "max_score": 70.0}, func(r eventStatisticsResponse) bool {
			return r.Condition.MinScore == 70 && r.Condition.MaxScore != nil && *r.Condition.MaxScore == 70 && r.Matches.SourceRecords == 1
		}},
		"max score alone": {map[string]any{"query": "TeamViewer", "max_score": 0}, func(r eventStatisticsResponse) bool {
			return r.Condition.MaxScore != nil && *r.Condition.MaxScore == 0 && r.Matches.SourceRecords == 0
		}},
		"detection bearing": {map[string]any{"exact": map[string]any{"object_type": "file"}, "detection_bearing": false}, func(r eventStatisticsResponse) bool {
			return r.Condition.DetectionBearing != nil && !*r.Condition.DetectionBearing && r.Matches.SourceRecords == 2
		}},
		// Like every other key, a null detection_bearing is absent.
		"null detection bearing": {map[string]any{"query": "TeamViewer", "detection_bearing": nil}, func(r eventStatisticsResponse) bool {
			return r.Condition.DetectionBearing == nil && r.Matches.SourceRecords == 2
		}},
	} {
		t.Run(name, func(t *testing.T) {
			var response eventStatisticsResponse
			callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{"condition": test.condition}, &response)
			if response.Selector.Mode != "explicit_filter" || !test.check(response) {
				t.Fatalf("condition %#v gave selector %#v, condition %#v, matches %#v", test.condition, response.Selector, response.Condition, response.Matches)
			}
		})
	}
}

// TestMCPPopulationConditionRefusals pins each refusal of a population
// selector and its message.
func TestMCPPopulationConditionRefusals(t *testing.T) {
	handler := newPopulationContractHandler(t)
	query := map[string]any{"query": "TeamViewer"}
	withQuery := func(key string, value any) map[string]any {
		return map[string]any{"condition": map[string]any{"query": "TeamViewer", key: value}}
	}
	exact := func(values map[string]any) map[string]any {
		return map[string]any{"condition": map[string]any{"exact": values}}
	}
	for name, test := range map[string]struct {
		args    map[string]any
		message string
		details map[string]any
	}{
		"neither":                {map[string]any{}, "exactly one of event_id or condition is required", nil},
		"both":                   {map[string]any{"event_id": "aaaaaaaaaaaaaaaa", "condition": query}, "exactly one of event_id or condition is required", nil},
		"match fields alone":     {map[string]any{"condition": query, "match_fields": []any{"entity"}}, "match_fields is only valid with event_id", nil},
		"condition string":       {map[string]any{"condition": "query=TeamViewer"}, "condition must be a JSON object", nil},
		"condition array":        {map[string]any{"condition": []any{query}}, "condition must be a JSON object", nil},
		"unknown key":            {withQuery("hostname", "HOST-A"), "condition contains an unsupported field", map[string]any{"field": "hostname"}},
		"key in another case":    {map[string]any{"condition": map[string]any{"Query": "TeamViewer"}}, "condition contains an unsupported field", map[string]any{"field": "Query"}},
		"key folding to a key":   {withQuery("min_ſcore", 90), "condition contains an unsupported field", map[string]any{"field": "min_ſcore"}},
		"non-string query":       {map[string]any{"condition": map[string]any{"query": 42}}, "condition.query must be a string", nil},
		"long query":             {map[string]any{"condition": map[string]any{"query": strings.Repeat("q", 513)}}, "condition.query must be 512 characters or fewer", nil},
		"exact string":           {map[string]any{"condition": map[string]any{"exact": "object_type=file"}}, "condition.exact must be a JSON object", nil},
		"exact array":            {map[string]any{"condition": map[string]any{"exact": []any{"object_type"}}}, "condition.exact must be a JSON object", nil},
		"five exact predicates":  {exact(map[string]any{"object_type": "file", "title": "t", "entity": "e", "module": "m", "level": "l"}), "condition.exact accepts at most 4 predicates", nil},
		"non-string exact value": {exact(map[string]any{"object_type": 42}), "condition.exact values must be non-empty strings or lists of them", map[string]any{"field": "object_type"}},
		"object exact value":     {exact(map[string]any{"object.hashes": map[string]any{"sha256": "x"}}), "condition.exact values must be non-empty strings or lists of them", map[string]any{"field": "object.hashes"}},
		"null exact value":       {exact(map[string]any{"module": nil}), "condition.exact values must be non-empty strings or lists of them", map[string]any{"field": "module"}},
		"blank exact value":      {exact(map[string]any{"module": "  "}), "condition.exact values must be non-empty strings or lists of them", map[string]any{"field": "module"}},
		"long exact value": {
			exact(map[string]any{"entity": strings.Repeat("x", maxPopulationExactValueBytes+1)}),
			"condition.exact value is too long", map[string]any{"field": "entity", "max_bytes": float64(maxPopulationExactValueBytes)},
		},
		"score only":                {map[string]any{"condition": map[string]any{"min_score": 70}}, "condition requires query or at least one predicate", map[string]any{"hint": "Give query or a predicate under exact, contains, starts_with or ends_with. Score bounds and exclude alone do not define a finding or characteristic."}},
		"blank query only":          {map[string]any{"condition": map[string]any{"query": "   "}}, "condition requires query or at least one predicate", nil},
		"empty exact only":          {exact(map[string]any{}), "condition requires query or at least one predicate", nil},
		"string min score":          {withQuery("min_score", "70"), "condition.min_score must be a number", nil},
		"boolean max score":         {withQuery("max_score", true), "condition.max_score must be a number", nil},
		"negative min score":        {withQuery("min_score", -1), "condition.min_score must be between 0 and 100", nil},
		"min score above 100":       {withQuery("min_score", 100.5), "condition.min_score must be between 0 and 100", nil},
		"max score above 100":       {withQuery("max_score", 101), "condition.max_score must be between 0 and 100", nil},
		"min above max":             {map[string]any{"condition": map[string]any{"query": "TeamViewer", "min_score": 80, "max_score": 79.5}}, "condition.min_score must be less than or equal to condition.max_score", nil},
		"string detection bearing":  {withQuery("detection_bearing", "true"), "condition.detection_bearing must be a boolean", nil},
		"numeric detection bearing": {withQuery("detection_bearing", 1), "condition.detection_bearing must be a boolean", nil},
	} {
		t.Run(name, func(t *testing.T) {
			refusal := populationToolRefusal(t, callPopulationTool(t, handler, "get_event_statistics", test.args))
			if refusal["error"] != test.message {
				t.Fatalf("refusal = %#v, want %q", refusal, test.message)
			}
			for key, want := range test.details {
				if refusal[key] != want {
					t.Fatalf("refusal %s = %#v, want %#v (refusal %#v)", key, refusal[key], want, refusal)
				}
			}
		})
	}
}

// TestMCPPopulationConditionSchemaListsTheDecodedKeys pins that the input
// schema of condition, whose keys decoding accepts, names every decoded key.
func TestMCPPopulationConditionSchemaListsTheDecodedKeys(t *testing.T) {
	var decoded []string
	arguments := reflect.TypeFor[populationConditionArguments]()
	for index := range arguments.NumField() {
		decoded = append(decoded, arguments.Field(index).Tag.Get("json"))
	}
	slices.Sort(decoded)
	if schema := slices.Sorted(maps.Keys(populationConditionProperties)); !slices.Equal(schema, decoded) {
		t.Fatalf("condition schema keys = %v, decoded keys = %v", schema, decoded)
	}
}

// TestMCPGetSchemaDescribesThePopulationSelector pins the population_analysis
// section of get_schema.
func TestMCPGetSchemaDescribesThePopulationSelector(t *testing.T) {
	handler := newPopulationContractHandler(t)
	var schema struct {
		PopulationAnalysis json.RawMessage `json:"population_analysis"`
	}
	decodeToolResult(t, callPopulationTool(t, handler, "get_schema", nil), &schema)
	want := `{"default_distribution_fields":["object_type","module","entity","title","score_band","path","sha256","sha1","md5"],` +
		`"further_distribution_fields":["level","record_kind","object_id"],` +
		`"condition_predicate_groups":["exact","contains","starts_with","ends_with"],` +
		`"condition_exclude":"condition.exclude takes query and the same predicate groups; an event that matches any part of it is left out",` +
		`"statistics_include_parts":["counts","distributions","samples","present_fields","time"],` +
		`"identity_units":["source_records","hosts","composite_hostname_scan_id"],` +
		`"pivot_default_match_fields":["object_type","entity"],` +
		`"relationship_note":"Shared characteristics and prevalence are population observations, not forensic evidence relationships.",` +
		`"scalar_object_field_syntax":"object.<key>[.<key>...] (one to four simple, case-sensitive JSON keys)",` +
		`"selector_modes":["pivot_exact","explicit_filter"],` +
		`"supported_exact_fields":["object_type","title","entity","module","level","record_kind","object_id"]}`
	var got, wantValue any
	if err := json.Unmarshal(schema.PopulationAnalysis, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, wantValue) {
		t.Fatalf("get_schema population_analysis =\n%s\nwant\n%s", schema.PopulationAnalysis, want)
	}
}

func callPopulationTool(t *testing.T, handler *Handler, name string, args map[string]any) *mcpgo.CallToolResult {
	t.Helper()
	tool := handler.server.GetTool(name)
	if tool == nil {
		t.Fatalf("%s is not registered", name)
	}
	result, err := tool.Handler(context.Background(), callArgs(args))
	return mustCall(t, result, err)
}

func populationToolRefusal(t *testing.T, result *mcpgo.CallToolResult) map[string]any {
	t.Helper()
	var refusal map[string]any
	decodeToolError(t, result, &refusal)
	return refusal
}
