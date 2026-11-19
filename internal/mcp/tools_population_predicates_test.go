package mcp

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// outlierHost is the one host of newRemoteToolHandler whose remote-access
// tool runs from a temporary folder, started by a shell.
const outlierHost = "WS-007"

// newRemoteToolHandler builds the case the commonness workflow is about: ten
// workstations run TeamViewer_Service.exe as a service from Program Files
// (WS-003 from Program Files (x86)), with one file and one process record
// each, and WS-007 also has a copy with another hash in C:\Windows\Temp that
// cmd.exe started. Every host has one unrelated file record as well.
func newRemoteToolHandler(t *testing.T) *Handler {
	t.Helper()
	base := time.Date(2026, 6, 12, 9, 0, 0, 0, time.UTC)
	var events []timeline.Event
	add := func(host, module, objectType, title, entity, object string, score int) {
		index := len(events)
		events = append(events, timeline.Event{
			EventID: fmt.Sprintf("%016x", 0x7000+index), ObjectID: fmt.Sprintf("%s:%s:%d", objectType, host, index),
			Ts: base.Add(time.Duration(index) * time.Minute), TsPrecision: "second", TimeKind: "MODIFIED",
			TimeBasis: timeline.TimeBasisArtifact, ObjectType: objectType, Title: title, Entity: entity,
			RawObject: object, RawReasons: `[]`, RawReferences: `null`, RawRecord: fmt.Sprintf(`{"record":%d}`, index),
			Score: score, Hostname: host, Level: "Notice", Module: module, ScanID: "scan-1", RecordKind: "assessment",
			SourceFile: strings.ToLower(host) + ".jsonl", SourceLine: int64(index + 1),
		})
	}
	file := func(host, path, sha256 string, score int) {
		add(host, "Filescan", "file", "TeamViewer_Service.exe", path,
			fmt.Sprintf(`{"type":"file","path":%q,"hashes":{"sha256":%q},"signer":"TeamViewer Germany GmbH"}`, path, sha256), score)
	}
	process := func(host, path, parent, user string, score int) {
		add(host, "ProcessCheck", "process", "TeamViewer_Service.exe", path,
			fmt.Sprintf(`{"type":"process","image":{"path":%q},"parent":{"image":{"path":%q}},"user":%q,"pid":4242,"modules":["a.dll","b.dll"]}`, path, parent, user), score)
	}
	for index := 1; index <= 10; index++ {
		host := fmt.Sprintf("WS-%03d", index)
		path := `C:\Program Files\TeamViewer\TeamViewer_Service.exe`
		if index == 3 {
			path = `C:\Program Files (x86)\TeamViewer\TeamViewer_Service.exe`
		}
		file(host, path, strings.Repeat("a", 64), 40)
		process(host, path, `C:\Windows\System32\services.exe`, `NT AUTHORITY\SYSTEM`, 40)
		add(host, "Filescan", "file", "notes.txt", `C:\Users\a\notes.txt`, `{"type":"file","path":"C:\\Users\\a\\notes.txt"}`, 0)
	}
	temp := `C:\Windows\Temp\TeamViewer_Service.exe`
	file(outlierHost, temp, strings.Repeat("b", 64), 65)
	process(outlierHost, temp, `C:\Windows\System32\cmd.exe`, `ACME\j.smith`, 75)
	return newCountOrderHandler(t, events)
}

// The predicate groups of a condition select the dominant pattern, and
// exclude selects what deviates from it, which one text search and exact
// values could not.
func TestPopulationConditionPredicatesSelectThePatternAndItsOutliers(t *testing.T) {
	handler := newRemoteToolHandler(t)
	programFiles := []any{`C:\Program Files\`, `C:\Program Files (x86)\`}
	for _, test := range []struct {
		name      string
		condition map[string]any
		records   int64
		hosts     int64
	}{
		{"query alone", map[string]any{"query": "TeamViewer_Service.exe"}, 22, 10},
		{"starts_with one prefix", map[string]any{"starts_with": map[string]any{"object.path": `c:\program files\`}}, 9, 9},
		{"starts_with a list", map[string]any{"starts_with": map[string]any{"object.path": programFiles}}, 10, 10},
		{"starts_with a column", map[string]any{"starts_with": map[string]any{"entity": `C:\Windows\Temp\`}}, 2, 1},
		{"ends_with", map[string]any{"ends_with": map[string]any{"object.path": `\teamviewer_service.EXE`}}, 11, 10},
		{"contains", map[string]any{"contains": map[string]any{"object.parent.image.path": "cmd"}}, 1, 1},
		{"exact list", map[string]any{"exact": map[string]any{"module": []any{"filescan", "ProcessCheck"}, "title": "TeamViewer_Service.exe"}}, 22, 10},
		{"exact list of one", map[string]any{"exact": map[string]any{"object.user": []any{`acme\j.smith`}}}, 1, 1},
		{"groups combine", map[string]any{
			"query": "TeamViewer", "exact": map[string]any{"object_type": "file"},
			"ends_with": map[string]any{"title": ".exe"}, "contains": map[string]any{"object.signer": "teamviewer"},
		}, 11, 10},
		{"exclude prefixes", map[string]any{
			"query": "TeamViewer_Service.exe", "exact": map[string]any{"object_type": "file"},
			"exclude": map[string]any{"starts_with": map[string]any{"object.path": programFiles}},
		}, 1, 1},
		{"exclude keeps events without the field", map[string]any{
			"query":   "TeamViewer_Service.exe",
			"exclude": map[string]any{"starts_with": map[string]any{"object.path": programFiles}},
		}, 12, 10},
		{"exclude any of several", map[string]any{
			"query": "TeamViewer_Service.exe",
			"exclude": map[string]any{
				"contains": map[string]any{"entity": `\temp\`},
				"exact":    map[string]any{"object.parent.image.path": `C:\Windows\System32\cmd.exe`, "module": "ProcessCheck"},
			},
		}, 10, 10},
		{"exclude query", map[string]any{"exact": map[string]any{"title": "TeamViewer_Service.exe"}, "exclude": map[string]any{"query": `Windows\Temp`}}, 20, 10},
		{"exclude a list value", map[string]any{"query": "TeamViewer", "exclude": map[string]any{"exact": map[string]any{"object.hashes.sha256": []any{strings.Repeat("a", 64)}}}}, 12, 10},
		{"object or array is not a scalar", map[string]any{"contains": map[string]any{"object.modules": "a.dll"}}, 0, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			var statistics eventStatisticsResponse
			callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{"condition": test.condition}, &statistics)
			if statistics.Matches.SourceRecords != test.records || statistics.Matches.AffectedHosts != test.hosts {
				t.Errorf("matches = %d source records on %d hosts, want %d on %d", statistics.Matches.SourceRecords, statistics.Matches.AffectedHosts, test.records, test.hosts)
			}
			var hosts findHostsResponse
			callRegisteredPopulationTool(t, handler, "find_hosts", map[string]any{"condition": test.condition}, &hosts)
			if hosts.Total != test.hosts {
				t.Errorf("find_hosts total = %d, want %d", hosts.Total, test.hosts)
			}
		})
	}

	var outlier findHostsResponse
	callRegisteredPopulationTool(t, handler, "find_hosts", map[string]any{"condition": map[string]any{
		"query": "TeamViewer_Service.exe", "exclude": map[string]any{"starts_with": map[string]any{"entity": programFiles}},
	}}, &outlier)
	if len(outlier.Hosts) != 1 || !strings.EqualFold(outlier.Hosts[0].Hostname, outlierHost) {
		t.Errorf("hosts outside the dominant pattern = %+v, want only %s", outlier.Hosts, outlierHost)
	}
}

// The reply echoes the predicates as they were applied, so a condition can be
// reviewed and used again: normalized fields, values without duplicates, the
// excluded ones marked.
func TestPopulationConditionEchoesItsPredicates(t *testing.T) {
	handler := newRemoteToolHandler(t)
	var statistics eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{"condition": map[string]any{
		"query":       "TeamViewer",
		"exact":       map[string]any{"Module": []any{"ProcessCheck", "Filescan", "filescan"}, "object_type": "file"},
		"starts_with": map[string]any{" Entity ": `C:\Program Files`},
		"exclude":     map[string]any{"query": " notes ", "contains": map[string]any{"object.path": []any{`\Temp\`}}},
	}}, &statistics)
	condition := statistics.Condition
	if want := []storage.PopulationExactPredicate{{Field: "object_type", Value: "file"}}; !reflect.DeepEqual(condition.ExactPredicates, want) {
		t.Errorf("exact_predicates = %+v, want %+v", condition.ExactPredicates, want)
	}
	want := []storage.PopulationPredicate{
		{Field: "entity", Operator: storage.PopulationOperatorStartsWith, Values: []string{`C:\Program Files`}},
		{Field: "module", Operator: storage.PopulationOperatorEquals, Values: []string{"Filescan", "ProcessCheck"}},
		{Field: "object.path", Operator: storage.PopulationOperatorContains, Values: []string{`\Temp\`}, Exclude: true},
	}
	if !reflect.DeepEqual(condition.Predicates, want) {
		t.Errorf("predicates = %+v, want %+v", condition.Predicates, want)
	}
	if condition.ExcludeSearch != "notes" || condition.Search != "TeamViewer" {
		t.Errorf("search = %q, exclude_search = %q", condition.Search, condition.ExcludeSearch)
	}
}

func TestPopulationConditionPredicateRefusals(t *testing.T) {
	handler := newRemoteToolHandler(t)
	many := make([]any, storage.MaxPopulationPredicateValues+1)
	for index := range many {
		many[index] = fmt.Sprintf("value-%d", index)
	}
	for name, test := range map[string]struct {
		condition map[string]any
		message   string
		details   map[string]any
	}{
		"contains string":         {map[string]any{"contains": "entity=temp"}, "condition.contains must be a JSON object", nil},
		"number value":            {map[string]any{"contains": map[string]any{"entity": 7}}, "condition.contains values must be non-empty strings or lists of them", map[string]any{"field": "entity"}},
		"blank value":             {map[string]any{"starts_with": map[string]any{"entity": "  "}}, "condition.starts_with values must be non-empty strings or lists of them", map[string]any{"field": "entity"}},
		"number in a list":        {map[string]any{"exact": map[string]any{"module": []any{"Filescan", 7}}}, "condition.exact values must be non-empty strings or lists of them", map[string]any{"field": "module"}},
		"empty list":              {map[string]any{"ends_with": map[string]any{"title": []any{}}}, "condition.ends_with lists must hold 1 to 20 values", map[string]any{"field": "title"}},
		"too many values":         {map[string]any{"exact": map[string]any{"title": many}}, "condition.exact lists must hold 1 to 20 values", map[string]any{"field": "title"}},
		"long value":              {map[string]any{"contains": map[string]any{"entity": strings.Repeat("x", maxPopulationExactValueBytes+1)}}, "condition.contains value is too long", map[string]any{"field": "entity"}},
		"unsupported field":       {map[string]any{"contains": map[string]any{"hostname": "ws"}}, "condition.contains contains an unsupported field", map[string]any{"field": "hostname"}},
		"five predicates":         {map[string]any{"contains": map[string]any{"object_type": "a", "title": "b", "entity": "c", "module": "d", "level": "e"}}, "condition.contains accepts at most 4 predicates", nil},
		"one field twice":         {map[string]any{"contains": map[string]any{"title": "a", "Title": "b"}}, "condition.contains gives one field two values", map[string]any{"field": "title"}},
		"value and list":          {map[string]any{"exact": map[string]any{"title": "a", "Title": []any{"b"}}}, "condition.exact gives one field two values", map[string]any{"field": "title"}},
		"exclude alone":           {map[string]any{"exclude": map[string]any{"query": "temp"}}, "condition requires query or at least one predicate", nil},
		"empty exclude":           {map[string]any{"query": "TeamViewer", "exclude": map[string]any{}}, "condition.exclude requires query or at least one predicate", nil},
		"exclude string":          {map[string]any{"query": "TeamViewer", "exclude": "temp"}, "condition.exclude must be a JSON object", nil},
		"exclude unknown key":     {map[string]any{"query": "TeamViewer", "exclude": map[string]any{"min_score": 5}}, "condition.exclude contains an unsupported field", map[string]any{"field": "min_score"}},
		"exclude nested":          {map[string]any{"query": "TeamViewer", "exclude": map[string]any{"exclude": map[string]any{"query": "x"}}}, "condition.exclude contains an unsupported field", map[string]any{"field": "exclude"}},
		"exclude bad value":       {map[string]any{"query": "TeamViewer", "exclude": map[string]any{"exact": map[string]any{"title": true}}}, "condition.exclude.exact values must be non-empty strings or lists of them", map[string]any{"field": "title"}},
		"exclude long query":      {map[string]any{"query": "TeamViewer", "exclude": map[string]any{"query": strings.Repeat("q", 513)}}, "condition.exclude.query must be 512 characters or fewer", nil},
		"exclude five predicates": {map[string]any{"query": "TeamViewer", "exclude": map[string]any{"exact": map[string]any{"object_type": "a", "title": "b", "entity": "c", "module": "d", "level": "e"}}}, "condition.exclude.exact accepts at most 4 predicates", nil},
	} {
		t.Run(name, func(t *testing.T) {
			for _, tool := range []string{"get_event_statistics", "find_hosts"} {
				refusal := populationToolRefusal(t, callPopulationTool(t, handler, tool, map[string]any{"condition": test.condition}))
				if refusal["error"] != test.message {
					t.Fatalf("%s refusal = %#v, want %q", tool, refusal, test.message)
				}
				for key, want := range test.details {
					if refusal[key] != want {
						t.Fatalf("%s refusal %s = %#v, want %#v", tool, key, refusal[key], want)
					}
				}
			}
		})
	}
}

// fields distributes the fields the caller names, among them any scalar
// object path, so the parent process and the user of a finding are visible
// and not only its path and hashes. Every distribution says how many distinct
// values exist and how many records carry one.
func TestGetEventStatisticsDistributesTheFieldsItIsGiven(t *testing.T) {
	handler := newRemoteToolHandler(t)
	var statistics eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{
		"condition": map[string]any{"query": "TeamViewer_Service.exe"},
		"fields":    []any{"object.parent.image.path", " Object.user ", "module", "LEVEL", "path", "object.modules", "object.missing", "module"},
	}, &statistics)
	if want := []string{"distributions", "samples"}; !reflect.DeepEqual(statistics.Include, want) {
		t.Errorf("include = %v, want %v", statistics.Include, want)
	}
	names := make([]string, 0, len(statistics.Distributions))
	byName := map[string]storage.PopulationDistribution{}
	for _, distribution := range statistics.Distributions {
		names = append(names, distribution.Dimension)
		byName[distribution.Dimension] = distribution
	}
	if want := []string{"object.parent.image.path", "object.user", "module", "level", "path", "object.modules", "object.missing"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("distributions = %v, want %v", names, want)
	}

	parent := byName["object.parent.image.path"]
	if parent.DistinctValues != 2 || parent.SourceRecordsWithValue != 11 || len(parent.Values) != 2 {
		t.Fatalf("parent distribution = %+v, want 2 distinct values over 11 records", parent)
	}
	dominant, rare := parent.Values[0], parent.Values[1]
	if dominant.Value != `C:\Windows\System32\services.exe` || dominant.SourceRecords != 10 || dominant.AffectedHosts != 10 || dominant.ObjectType != "process" {
		t.Errorf("dominant parent = %+v", dominant)
	}
	if rare.Value != `C:\Windows\System32\cmd.exe` || rare.SourceRecords != 1 || rare.AffectedHosts != 1 {
		t.Errorf("rare parent = %+v", rare)
	}
	if user := byName["object.user"]; user.DistinctValues != 2 || user.SourceRecordsWithValue != 11 {
		t.Errorf("user distribution = %+v", user)
	}
	if path := byName["path"]; path.DistinctValues != 6 || path.SourceRecordsWithValue != 22 {
		t.Errorf("path distribution = %+v, want 3 paths for each of file and process over 22 records", path)
	}
	if level := byName["level"]; level.DistinctValues != 1 || level.SourceRecordsWithValue != 22 || level.Values[0].Value != "Notice" {
		t.Errorf("level distribution = %+v", level)
	}
	// An array is not a scalar a predicate could select, and a field no
	// record carries has no value: both are reported as empty, not left out.
	for _, name := range []string{"object.modules", "object.missing"} {
		if empty := byName[name]; empty.DistinctValues != 0 || empty.SourceRecordsWithValue != 0 || len(empty.Values) != 0 {
			t.Errorf("%s distribution = %+v, want none", name, empty)
		}
	}

	for name, test := range map[string]struct {
		fields  []any
		message string
	}{
		"unknown column": {[]any{"hostname"}, "Invalid distribution field"},
		"bad path":       {[]any{"object.a-b"}, "Invalid distribution field"},
		"too deep":       {[]any{"object.a.b.c.d.e"}, "Invalid distribution field"},
	} {
		refusal := populationToolRefusal(t, callPopulationTool(t, handler, "get_event_statistics", map[string]any{
			"condition": map[string]any{"query": "TeamViewer"}, "fields": test.fields,
		}))
		if refusal["error"] != test.message || refusal["field"] != test.fields[0] {
			t.Errorf("%s: refusal = %#v, want %q for %v", name, refusal, test.message, test.fields[0])
		}
	}
}

// include selects the parts of the reply. present_fields lists the object
// fields the matches carry, with the share of records that carry each, so a
// caller finds the field to distribute without guessing its name.
func TestGetEventStatisticsIncludeSelectsPartsAndPresentFields(t *testing.T) {
	handler := newRemoteToolHandler(t)
	condition := map[string]any{"query": "TeamViewer_Service.exe"}

	var counts eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{"condition": condition, "include": []any{"counts"}}, &counts)
	if len(counts.Include) != 0 || len(counts.Distributions) != 0 || len(counts.RepresentativeSamples) != 0 || counts.PresentFields != nil {
		t.Errorf("include counts returned include %v, %d distributions, %d samples, present_fields %v", counts.Include, len(counts.Distributions), len(counts.RepresentativeSamples), counts.PresentFields)
	}
	if counts.Matches.SourceRecords != 22 || counts.Matches.AffectedHosts != 10 {
		t.Errorf("counts = %+v", counts.Matches)
	}

	var present eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{"condition": condition, "include": []any{"present_fields", "present_fields"}}, &present)
	if want := []string{"present_fields"}; !reflect.DeepEqual(present.Include, want) || len(present.Distributions) != 0 || len(present.RepresentativeSamples) != 0 {
		t.Errorf("include = %v with %d distributions and %d samples, want %v alone", present.Include, len(present.Distributions), len(present.RepresentativeSamples), want)
	}
	fields := present.PresentFields
	if fields == nil || !fields.Complete || fields.SourceRecords != 22 || fields.Total != len(fields.Fields) {
		t.Fatalf("present_fields = %+v", fields)
	}
	got := map[string]storage.PopulationPresentField{}
	for _, field := range fields.Fields {
		got[field.Field] = field
	}
	for field, want := range map[string]storage.PopulationPresentField{
		"object.type":              {Type: "string", SourceRecords: 22},
		"object.path":              {Type: "string", SourceRecords: 11},
		"object.hashes.sha256":     {Type: "string", SourceRecords: 11},
		"object.signer":            {Type: "string", SourceRecords: 11},
		"object.image.path":        {Type: "string", SourceRecords: 11},
		"object.parent.image.path": {Type: "string", SourceRecords: 11},
		"object.user":              {Type: "string", SourceRecords: 11},
		"object.pid":               {Type: "number", SourceRecords: 11},
		"object.modules":           {Type: "array", SourceRecords: 11},
	} {
		want.Field = field
		if got[field] != want {
			t.Errorf("present field %s = %+v, want %+v", field, got[field], want)
		}
	}
	if len(got) != 9 || fields.Fields[0].Field != "object.type" {
		t.Errorf("present fields = %+v, want the nine fields of the fixture, the most widely carried first", fields.Fields)
	}

	// fields asks for distributions even when include names another part.
	var both eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{
		"condition": condition, "include": []any{"present_fields"}, "fields": []any{"object.user"},
	}, &both)
	if want := []string{"present_fields", "distributions"}; !reflect.DeepEqual(both.Include, want) || len(both.Distributions) != 1 || both.PresentFields == nil {
		t.Errorf("include = %v with %d distributions, want %v and the one distribution", both.Include, len(both.Distributions), want)
	}
}

// count_conditions answers a sweep of conditions in one call: per condition
// the matches of the whole case, in the order given, read against one
// denominator.
func TestCountConditionsCountsEachConditionInOrder(t *testing.T) {
	handler := newRemoteToolHandler(t)
	conditions := []any{
		map[string]any{"query": "TeamViewer_Service.exe"},
		map[string]any{"query": "anydesk"},
		map[string]any{"starts_with": map[string]any{"entity": `C:\Windows\Temp\`}},
		map[string]any{"query": "TeamViewer", "exclude": map[string]any{"contains": map[string]any{"entity": "program files"}}},
		map[string]any{"exact": map[string]any{"title": "notes.txt"}},
	}
	var response conditionCountsResponse
	callRegisteredPopulationTool(t, handler, "count_conditions", map[string]any{"conditions": conditions}, &response)
	if len(response.Conditions) != len(conditions) || response.CountBasis != "source_records" || response.DataVersion == 0 {
		t.Fatalf("response = %+v", response)
	}
	for index, want := range [][2]int64{{22, 10}, {0, 0}, {2, 1}, {2, 1}, {10, 10}} {
		count := response.Conditions[index]
		if count.Index != index || count.Matches.SourceRecords != want[0] || count.Matches.AffectedHosts != want[1] {
			t.Errorf("conditions[%d] = index %d, %d source records on %d hosts; want %d on %d", index, count.Index, count.Matches.SourceRecords, count.Matches.AffectedHosts, want[0], want[1])
		}
		if !reflect.DeepEqual(count.Condition, conditions[index]) {
			t.Errorf("conditions[%d] echoes %v, want %v", index, count.Condition, conditions[index])
		}
	}

	// Each count is the count get_event_statistics gives the same condition.
	for index, condition := range conditions {
		var statistics eventStatisticsResponse
		callRegisteredPopulationTool(t, handler, "get_event_statistics", map[string]any{"condition": condition, "include": []any{"counts"}}, &statistics)
		if statistics.Matches != response.Conditions[index].Matches {
			t.Errorf("conditions[%d] matches = %+v, get_event_statistics %+v", index, response.Conditions[index].Matches, statistics.Matches)
		}
	}
}

func TestCountConditionsRefusals(t *testing.T) {
	handler := newRemoteToolHandler(t)
	query := map[string]any{"query": "TeamViewer"}
	for name, test := range map[string]struct {
		conditions any
		message    string
	}{
		"missing":             {nil, "conditions is required"},
		"empty":               {[]any{}, "conditions is required"},
		"too many":            {slices.Repeat([]any{query}, maxCountedConditions+1), "conditions accepts at most 12 conditions"},
		"score only":          {[]any{query, map[string]any{"min_score": 50}}, "conditions[1] requires query or at least one predicate"},
		"unknown key":         {[]any{map[string]any{"hostname": "ws"}}, "conditions[0] contains an unsupported field"},
		"bad predicate value": {[]any{query, query, map[string]any{"contains": map[string]any{"title": 7}}}, "conditions[2].contains values must be non-empty strings or lists of them"},
		"bad exclude":         {[]any{map[string]any{"query": "x", "exclude": map[string]any{}}}, "conditions[0].exclude requires query or at least one predicate"},
	} {
		arguments := map[string]any{}
		if test.conditions != nil {
			arguments["conditions"] = test.conditions
		}
		refusal := populationToolRefusal(t, callPopulationTool(t, handler, "count_conditions", arguments))
		if refusal["error"] != test.message {
			t.Errorf("%s: refusal = %#v, want %q", name, refusal, test.message)
		}
	}
	notObjects := dispatchTool(t, handler, "count_conditions", map[string]any{"conditions": []any{"TeamViewer"}})
	if !notObjects.IsError || !strings.Contains(notObjects.Text, "conditions[0] must be a JSON object") {
		t.Errorf("a string condition answered %.200q", notObjects.Text)
	}
}

// The new parts answer within max_bytes too: present_fields and the
// distributions get shorter, and count_conditions keeps every count and
// leaves out the echo of the conditions.
func TestStatisticsPartsAndConditionCountsFitMaxBytes(t *testing.T) {
	handler := newRemoteToolHandler(t)
	long := strings.Repeat("TeamViewer_Service.exe ", 20)
	conditions := make([]any, 0, maxCountedConditions)
	for index := range maxCountedConditions {
		conditions = append(conditions, map[string]any{"query": "TeamViewer", "exclude": map[string]any{"contains": map[string]any{"entity": []any{long, fmt.Sprintf("%s%d", long, index)}}}})
	}
	complete := dispatchTool(t, handler, "count_conditions", map[string]any{"conditions": conditions})
	if complete.IsError || len(complete.Text) <= 8192 {
		t.Fatalf("fixture: count_conditions is %d bytes (%.200q); the test needs more than 8192", len(complete.Text), complete.Text)
	}
	result := dispatchTool(t, handler, "count_conditions", map[string]any{"conditions": conditions, "max_bytes": 8192})
	if result.IsError || len(result.Text) > 8192 {
		t.Fatalf("count_conditions with max_bytes 8192: error %t, %d bytes: %.300q", result.IsError, len(result.Text), result.Text)
	}
	var response conditionCountsResponse
	if err := json.Unmarshal([]byte(result.Text), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Conditions) != maxCountedConditions || response.ResponseBudget == nil || response.ResponseBudget.Cut[0].Field != "conditions[].condition" {
		t.Fatalf("response = %.400q", result.Text)
	}
	for index, count := range response.Conditions {
		if count.Index != index || count.Condition != nil || count.Matches.SourceRecords != 22 {
			t.Errorf("conditions[%d] = %+v, want the count without the echo", index, count)
		}
	}

	arguments := map[string]any{
		"condition": map[string]any{"query": "TeamViewer_Service.exe"}, "include": []any{"present_fields", "distributions"},
		"fields": []any{"object.parent.image.path", "object.user", "path", "entity"},
	}
	full := dispatchTool(t, handler, "get_event_statistics", arguments)
	maxBytes := max(minResponseBudgetBytes, len(full.Text)*4/5)
	if full.IsError || len(full.Text) <= maxBytes {
		t.Fatalf("fixture: get_event_statistics is %d bytes; the test needs more than %d", len(full.Text), maxBytes)
	}
	cut := dispatchTool(t, handler, "get_event_statistics", withArguments(arguments, map[string]any{"max_bytes": maxBytes}))
	if cut.IsError || len(cut.Text) > maxBytes {
		t.Fatalf("get_event_statistics with max_bytes %d: error %t, %d bytes: %.300q", maxBytes, cut.IsError, len(cut.Text), cut.Text)
	}
	var statistics eventStatisticsResponse
	if err := json.Unmarshal([]byte(cut.Text), &statistics); err != nil {
		t.Fatal(err)
	}
	if statistics.Matches.SourceRecords != 22 || statistics.PresentFields == nil || statistics.PresentFields.Total != 9 || statistics.ResponseBudget == nil {
		t.Fatalf("statistics = %.400q", cut.Text)
	}
	if parent := statistics.Distributions[0]; parent.DistinctValues != 2 || parent.SourceRecordsWithValue != 11 {
		t.Errorf("a cut distribution lost its denominators: %+v", parent)
	}
}

// At the smallest budget the statistics keep every count and the denominator
// cohort, and leave out what each reply repeats: the explanations of units
// and comparison, and the cohorts that hold neither scans nor matches.
func TestStatisticsLeaveOutExplanationsBeforeRefusing(t *testing.T) {
	handler := newPopulationGoldenHandler(t)
	arguments := map[string]any{"condition": map[string]any{"query": "tool"}, "include": []any{"counts"}}
	var complete eventStatisticsResponse
	callRegisteredPopulationTool(t, handler, "get_event_statistics", arguments, &complete)
	if complete.CountBases == nil || complete.OutputBounds == nil || complete.Selector.Warning == "" || complete.ResponseBudget != nil {
		t.Fatalf("a reply without a budget lacks its explanations: %+v", complete)
	}

	result := dispatchTool(t, handler, "get_event_statistics", withArguments(arguments, map[string]any{"max_bytes": minResponseBudgetBytes}))
	if result.IsError || len(result.Text) > minResponseBudgetBytes {
		t.Fatalf("get_event_statistics with max_bytes %d: error %t, %d bytes: %.300q", minResponseBudgetBytes, result.IsError, len(result.Text), result.Text)
	}
	var cut eventStatisticsResponse
	if err := json.Unmarshal([]byte(result.Text), &cut); err != nil {
		t.Fatal(err)
	}
	if cut.CountBases != nil || cut.OutputBounds != nil || cut.Selector.Comparison != "" || cut.Selector.Warning != "" || cut.ResponseBudget == nil {
		t.Errorf("the cut reply keeps explanations or has no note: %.400q", result.Text)
	}
	if cut.Matches != complete.Matches || cut.Unattributed != complete.Unattributed || !reflect.DeepEqual(cut.Warnings, complete.Warnings) ||
		!reflect.DeepEqual(cut.PopulationContext, complete.PopulationContext) || cut.Selector.Query != "tool" {
		t.Errorf("the cut reply changed a count, a warning or the population context")
	}
	kept := map[string]populationCohortResponse{}
	for _, cohort := range cut.Cohorts {
		kept[cohort.Key] = cohort
	}
	for _, cohort := range complete.Cohorts {
		holds := cohort.AbsenceIsNegativeEvidence || cohort.TotalScans > 0 || cohort.Matches.SourceRecords > 0
		if got, listed := kept[cohort.Key]; listed != holds || listed && !reflect.DeepEqual(got, cohort) {
			t.Errorf("cohort %s: listed %t, want %t unchanged", cohort.Key, listed, holds)
		}
	}
	if len(cut.Cohorts) == len(complete.Cohorts) {
		t.Fatalf("fixture: every cohort holds scans or matches; the test needs an empty one")
	}
	var cohortCut *responseBudgetCut
	for index, entry := range cut.ResponseBudget.Cut {
		if entry.Field == "cohorts" {
			cohortCut = &cut.ResponseBudget.Cut[index]
		}
	}
	if cohortCut == nil || cohortCut.Returned != len(cut.Cohorts) || cohortCut.Available != len(complete.Cohorts) {
		t.Errorf("response_budget = %+v, want the cut of cohorts", cut.ResponseBudget)
	}
}

// find_hosts within the smallest budget pages through every host: the page
// ends early, and the texts that every reply repeats are left out when not
// even one host fits beside them.
func TestFindHostsPagesThroughEveryHostWithinTheSmallestBudget(t *testing.T) {
	handler := newRemoteToolHandler(t)
	arguments := map[string]any{"condition": map[string]any{"query": "TeamViewer_Service.exe"}}
	var complete findHostsResponse
	callRegisteredPopulationTool(t, handler, "find_hosts", arguments, &complete)
	if len(complete.Hosts) != 10 || complete.CountBases == nil || complete.ResponseBudget != nil {
		t.Fatalf("fixture: %d hosts, count_bases %v", len(complete.Hosts), complete.CountBases)
	}

	var hostnames []string
	offset := 0
	for pages := 0; ; pages++ {
		if pages > 10 {
			t.Fatal("paging does not end")
		}
		result := dispatchTool(t, handler, "find_hosts", withArguments(arguments, map[string]any{"max_bytes": minResponseBudgetBytes, "offset": offset}))
		if result.IsError || len(result.Text) > minResponseBudgetBytes {
			t.Fatalf("page at offset %d: error %t, %d bytes: %.300q", offset, result.IsError, len(result.Text), result.Text)
		}
		var page findHostsResponse
		if err := json.Unmarshal([]byte(result.Text), &page); err != nil {
			t.Fatal(err)
		}
		if page.Total != 10 || page.Count != len(page.Hosts) || len(page.Hosts) == 0 || page.CountBases != nil || page.ResponseBudget == nil {
			t.Fatalf("page at offset %d = %.400q", offset, result.Text)
		}
		for _, host := range page.Hosts {
			hostnames = append(hostnames, host.Hostname)
		}
		if !page.HasMore {
			break
		}
		if page.NextOffset == nil || *page.NextOffset != offset+len(page.Hosts) || page.ResponseBudget.Cut[0].Field != "hosts" {
			t.Fatalf("page at offset %d: next_offset %v, response_budget %+v", offset, page.NextOffset, page.ResponseBudget)
		}
		offset = *page.NextOffset
	}
	want := make([]string, 0, len(complete.Hosts))
	for _, host := range complete.Hosts {
		want = append(want, host.Hostname)
	}
	if !slices.Equal(hostnames, want) || offset == 0 {
		t.Errorf("hosts read through cut pages = %v (last offset %d), want %v over several pages", hostnames, offset, want)
	}
}
