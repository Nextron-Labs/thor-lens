package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func TestSearchEventsUsesCurrentToolParameterNames(t *testing.T) {
	var receivedArgs map[string]interface{}
	maxScore := 80

	server := newMCPTestServer(t, func(req toolCallRequest) string {
		if req.Params.Name != "search_events" {
			t.Fatalf("tool name = %q, want search_events", req.Params.Name)
		}
		receivedArgs = req.Params.Arguments
		return `{"events":[],"has_more":true,"next_offset":25,"data_version":42,"exclusion_version":"filters-7"}`
	})
	defer server.Close()

	client := NewClient(server.URL + "/sse")
	page, err := client.SearchEventsPage(context.Background(), SearchParams{
		Query:            "evil.exe",
		MinScore:         70,
		MaxScore:         &maxScore,
		IncludeUntimed:   true,
		ObjectType:       "file",
		TimeFrom:         "2026-01-08T14:00:00Z",
		TimeTo:           "2026-01-08T15:00:00Z",
		SortBy:           "score",
		SortDescending:   true,
		DataVersion:      42,
		ExclusionVersion: "filters-7",
		Limit:            25,
	})
	if err != nil {
		t.Fatalf("SearchEvents() error = %v", err)
	}

	if receivedArgs["from"] != "2026-01-08T14:00:00Z" {
		t.Fatalf("from arg = %#v, want current from parameter", receivedArgs["from"])
	}
	if receivedArgs["to"] != "2026-01-08T15:00:00Z" {
		t.Fatalf("to arg = %#v, want current to parameter", receivedArgs["to"])
	}
	if _, ok := receivedArgs["time_from"]; ok {
		t.Fatal("SearchEvents() sent deprecated time_from argument")
	}
	if _, ok := receivedArgs["time_to"]; ok {
		t.Fatal("SearchEvents() sent deprecated time_to argument")
	}
	if receivedArgs["max_score"] != float64(80) {
		t.Fatalf("max_score arg = %#v, want 80", receivedArgs["max_score"])
	}
	if receivedArgs["include_untimed"] != true {
		t.Fatalf("include_untimed arg = %#v, want true", receivedArgs["include_untimed"])
	}
	if receivedArgs["sort_by"] != "score" || receivedArgs["sort_descending"] != true {
		t.Fatalf("sort args = (%#v, %#v), want score descending", receivedArgs["sort_by"], receivedArgs["sort_descending"])
	}
	if receivedArgs["data_version"] != "42" {
		t.Fatalf("data_version arg = %#v, want string 42", receivedArgs["data_version"])
	}
	if receivedArgs["exclusion_version"] != "filters-7" {
		t.Fatalf("exclusion_version arg = %#v, want filters-7", receivedArgs["exclusion_version"])
	}
	if page.DataVersion != 42 || page.ExclusionVersion != "filters-7" || !page.HasMore || page.NextOffset != 25 {
		t.Fatalf("search page metadata = %#v", page)
	}
}

func TestGetHighScoreEventsUpToPaginatesAndPreservesScoreOrder(t *testing.T) {
	var offsets []int
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		if req.Params.Name != "get_high_score_events" {
			t.Fatalf("tool name = %q, want get_high_score_events", req.Params.Name)
		}
		offset := int(req.Params.Arguments["offset"].(float64))
		offsets = append(offsets, offset)
		switch offset {
		case 0:
			return `{"events":[{"event_id":"high","score":95},{"event_id":"second","score":90}],"has_more":true,"next_offset":2}`
		case 2:
			return `{"events":[{"event_id":"third","score":80},{"event_id":"fourth","score":70}],"has_more":false}`
		default:
			t.Fatalf("unexpected offset %d", offset)
			return `{}`
		}
	})
	defer server.Close()

	client := NewClient(server.URL)
	result, err := client.GetHighScoreEventsUpTo(context.Background(), 70, 2, 4)
	if err != nil {
		t.Fatalf("GetHighScoreEventsUpTo() error = %v", err)
	}
	if result.Pages != 2 || result.HasMore || len(result.Events) != 4 {
		t.Fatalf("result = %#v, want 4 events across 2 complete pages", result)
	}
	for i, want := range []string{"high", "second", "third", "fourth"} {
		if result.Events[i].EventID != want {
			t.Fatalf("event %d = %q, want %q", i, result.Events[i].EventID, want)
		}
	}
	if len(offsets) != 2 || offsets[0] != 0 || offsets[1] != 2 {
		t.Fatalf("offsets = %#v, want [0 2]", offsets)
	}
}

func TestGetEventPreservesAnnotationAttributionAndDisposition(t *testing.T) {
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		if req.Params.Name != "get_event" {
			t.Fatalf("tool name = %q, want get_event", req.Params.Name)
		}
		return `{
			"event_id":"event-1",
			"hostname":"HOST-A","scan_id":"scan-a","scan_state":"receiving",
			"scan_completion_evidence":"completion_not_observed","scan_coverage":"unknown",
			"scan_population_eligible":false,
			"scan_first_received_at":"2026-08-21T07:59:00Z","scan_last_received_at":"2026-08-21T08:03:00Z",
			"tags":[
				{"name":"analyst-reviewed","category":"human"},
				{"name":"agent-reviewed","category":"agent","provenance":{"run_id":"run-1","scenario_id":"scenario-1"}}
			],
			"comments":[
				{"id":1,"comment":"Analyst note","category":"human","created_at":"2026-08-21T08:00:00Z"},
				{"id":2,"comment":"Worker note","category":"agent","created_at":"2026-08-21T08:01:00Z","provenance":{"run_id":"run-1","scenario_id":"scenario-1"}}
			],
			"case_disposition":{"disposition":"dismissed","reason":"false_positive","note":"Validated by analyst","category":"human","created_at":"2026-08-21T08:02:00Z","updated_at":"2026-08-21T08:02:00Z"}
		}`
	})
	defer server.Close()

	event, err := NewClient(server.URL).GetEvent(context.Background(), "event-1")
	if err != nil {
		t.Fatalf("GetEvent() error = %v", err)
	}
	if len(event.Tags) != 2 || event.Tags[1].Provenance == nil || event.Tags[1].Provenance.RunID != "run-1" {
		t.Fatalf("tags = %#v", event.Tags)
	}
	if len(event.Comments) != 2 || event.Comments[0].Category != "human" || event.Comments[1].Provenance == nil {
		t.Fatalf("comments = %#v", event.Comments)
	}
	if event.CaseDisposition == nil || event.CaseDisposition.Disposition != "dismissed" || event.CaseDisposition.Reason != "false_positive" {
		t.Fatalf("case disposition = %#v", event.CaseDisposition)
	}
	if event.ScanID != "scan-a" || event.ScanState != "receiving" ||
		event.ScanCompletionEvidence != "completion_not_observed" || event.ScanCoverage != "unknown" ||
		event.ScanPopulationEligible == nil || *event.ScanPopulationEligible ||
		event.ScanFirstReceivedAt == nil || event.ScanLastReceivedAt == nil {
		t.Fatalf("live scan provenance = %#v", event)
	}
	if got := event.ScanLastReceivedAt.UTC().Format(time.RFC3339); got != "2026-08-21T08:03:00Z" {
		t.Fatalf("scan last received = %q", got)
	}
}

func TestGetCaseInfoPreservesIngestionAndPopulationContext(t *testing.T) {
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		if req.Params.Name != "get_case_info" {
			t.Fatalf("tool name = %q, want get_case_info", req.Params.Name)
		}
		return `{
			"case_name":"live-case","data_version":7,
			"ingestion":{"network_received":true,"lifecycle":"open","identified_scans":1,
				"scans":[{"hostname":"HOST-A","scan_id":"scan-a","records":12,"finish_observed":false,"coverage":"unknown","population_eligible":false}],
				"finalization":{"status":"open","finalized_at":"0001-01-01T00:00:00Z","allow_partial":false}},
			"population_context":{"data_version":7,"tracked_scans":1,
				"scan_states":{"receiving":1,"complete":0,"partial":0,"unknown":0},
				"population_eligible_scans":0,"population_ineligible_scans":1,
				"denominator_scope":"population_eligible_scans_only",
				"warning":"Receiving scans are not negative evidence."}
		}`
	})
	defer server.Close()

	info, err := NewClient(server.URL).GetCaseInfo(context.Background())
	if err != nil {
		t.Fatalf("GetCaseInfo() error = %v", err)
	}
	if info.DataVersion != 7 || info.Ingestion == nil || info.Ingestion.Lifecycle != "open" ||
		len(info.Ingestion.Scans) != 1 || info.Ingestion.Scans[0].ScanID != "scan-a" {
		t.Fatalf("ingestion metadata = %#v", info)
	}
	if info.PopulationContext.TrackedScans != 1 || info.PopulationContext.PopulationEligibleScans != 0 ||
		info.PopulationContext.ScanStates["receiving"] != 1 || info.PopulationContext.Warning == "" {
		t.Fatalf("population context = %#v", info.PopulationContext)
	}
}

func TestListTagsSendsTheLimitAndReadsTheMostUsedTags(t *testing.T) {
	var arguments map[string]interface{}
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		if req.Params.Name != "list_tags" {
			t.Fatalf("tool name = %q, want list_tags", req.Params.Name)
		}
		arguments = req.Params.Arguments
		return `{"tags":[{"tag":"cobalt-strike","count":140},{"tag":"compromised-host","count":9}],"total_tags":61,"count":2,"total":61,"has_more":true,"next_offset":2}`
	})
	defer server.Close()

	list, err := NewClient(server.URL).ListTags(context.Background(), 2)
	if err != nil {
		t.Fatalf("ListTags() error = %v", err)
	}
	if fmt.Sprint(arguments) != "map[limit:2]" {
		t.Fatalf("arguments = %v, want the limit only", arguments)
	}
	if list.Total != 61 || len(list.Tags) != 2 || list.Tags[0] != (TagCount{Tag: "cobalt-strike", Count: 140}) {
		t.Fatalf("ListTags() = %+v, want the two most used of 61 tags", list)
	}
}

func TestFindRelatedEventsParsesNestedMatches(t *testing.T) {
	var receivedArgs map[string]interface{}

	server := newMCPTestServer(t, func(req toolCallRequest) string {
		if req.Params.Name != "find_related_events" {
			t.Fatalf("tool name = %q, want find_related_events", req.Params.Name)
		}
		receivedArgs = req.Params.Arguments
		return `{
			"reference_matches": {
				"events": [
					{"event_id":"event-r","title":"Reference only","score":60,"match_types":["reverse_reference"],"direct":true},
					{"event_id":"event-b","title":"B reference","score":70,"match_types":["shared_object_id"],"direct":false}
				]
			},
			"entity_matches": {
				"events": [
					{"event_id":"event-b","title":"B duplicate","score":70},
					{"event_id":"event-a","title":"A","score":80}
				]
			},
			"temporal_matches": {
				"events": [
					{"event_id":"event-b","title":"B duplicate","score":70},
					{"event_id":"event-c","title":"C","score":60}
				]
			},
			"total_related": 3
		}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	events, err := client.FindRelatedEvents(context.Background(), "source-event", "time", 10)
	if err != nil {
		t.Fatalf("FindRelatedEvents() error = %v", err)
	}

	if receivedArgs["event_id"] != "source-event" {
		t.Fatalf("event_id arg = %#v, want source-event", receivedArgs["event_id"])
	}
	if _, ok := receivedArgs["method"]; ok {
		t.Fatal("FindRelatedEvents() sent unsupported method argument")
	}
	if receivedArgs["time_window_minutes"] != float64(60) {
		t.Fatalf("time_window_minutes arg = %#v, want 60", receivedArgs["time_window_minutes"])
	}
	if len(events) != 4 {
		t.Fatalf("FindRelatedEvents() returned %d events, want 4", len(events))
	}
	for i, want := range []string{"event-r", "event-b", "event-a", "event-c"} {
		if events[i].EventID != want {
			t.Fatalf("event %d ID = %q, want %q", i, events[i].EventID, want)
		}
	}
	if !events[0].Direct || len(events[0].MatchTypes) != 1 || events[0].MatchTypes[0] != "reverse_reference" {
		t.Fatalf("reference metadata = %#v, want direct reverse-reference match", events[0])
	}
}

func TestFindRelatedEventsWithWindowPreservesRequestedWindow(t *testing.T) {
	var receivedArgs map[string]interface{}
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		receivedArgs = req.Params.Arguments
		return `{"reference_matches":{"events":[]},"entity_matches":{"events":[]},"temporal_matches":{"events":[]}}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	if _, err := client.FindRelatedEventsWithWindow(context.Background(), "source-event", 5, 20); err != nil {
		t.Fatalf("FindRelatedEventsWithWindow() error = %v", err)
	}
	if receivedArgs["time_window_minutes"] != float64(5) {
		t.Fatalf("time_window_minutes arg = %#v, want 5", receivedArgs["time_window_minutes"])
	}
}

// A find_related_events result that lists its events flat is taken as it is,
// and an event that a group repeats is listed once.
func TestFindRelatedEventsPrefersAFlatListAndListsEachEventOnce(t *testing.T) {
	tests := []struct {
		name   string
		result string
		want   []string
	}{
		{
			name:   "flat list beside the groups",
			result: `{"events":[{"event_id":"flat"}],"reference_matches":{"events":[{"event_id":"grouped"}]}}`,
			want:   []string{"flat"},
		},
		{
			name:   "event repeated within a group",
			result: `{"reference_matches":{"events":[{"event_id":"r"},{"event_id":"r"},{"event_id":"s"}]},"entity_matches":{"events":[{"event_id":"s"}]}}`,
			want:   []string{"r", "s"},
		},
		{
			name:   "no matches",
			result: `{"reference_matches":{"events":[]},"entity_matches":{"events":[]},"temporal_matches":{"events":[]}}`,
			want:   []string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newMCPTestServer(t, func(toolCallRequest) string { return tt.result })
			defer server.Close()

			events, err := NewClient(server.URL).FindRelatedEventsWithWindow(context.Background(), "pivot", 5, 10)
			if err != nil {
				t.Fatalf("FindRelatedEventsWithWindow() error = %v", err)
			}
			if got := eventIDs(events); fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Fatalf("events = %v, want %v", got, tt.want)
			}
		})
	}
}

// get_events_around_time answers with one flat list of events and its count,
// total and has_more.
func TestGetEventsAroundTimeSendsWindowAndLimitAndReadsTheEventList(t *testing.T) {
	var calls []toolCallRequest
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		calls = append(calls, req)
		return `{"events":[{"event_id":"pivot"},{"event_id":"before","score":70}],"count":2,"total":120,"has_more":true,` +
			`"center":"2026-01-08T14:05:07Z","window_minutes":5,"from":"2026-01-08T14:00:07Z","to":"2026-01-08T14:10:07Z","exclusions_applied":false}`
	})
	defer server.Close()
	client := NewClient(server.URL)
	ctx := context.Background()

	withLimit, err := client.GetEventsAroundTimeWithLimit(ctx, "pivot", 5, 2)
	if err != nil {
		t.Fatalf("GetEventsAroundTimeWithLimit() error = %v", err)
	}
	withDefault, err := client.GetEventsAroundTime(ctx, "pivot", 30)
	if err != nil {
		t.Fatalf("GetEventsAroundTime() error = %v", err)
	}
	for _, events := range [][]Event{withLimit, withDefault} {
		if got := eventIDs(events); fmt.Sprint(got) != "[pivot before]" || events[1].Score != 70 {
			t.Fatalf("events = %v (%#v), want [pivot before]", got, events)
		}
	}

	want := []map[string]interface{}{
		{"event_id": "pivot", "window_minutes": 5.0, "limit": 2.0},
		{"event_id": "pivot", "window_minutes": 30.0},
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %d, want %d", len(calls), len(want))
	}
	for index, call := range calls {
		if call.Params.Name != "get_events_around_time" || fmt.Sprint(call.Params.Arguments) != fmt.Sprint(want[index]) {
			t.Errorf("call %d = %s %v, want get_events_around_time %v", index, call.Params.Name, call.Params.Arguments, want[index])
		}
	}
}

func TestGetEventsByIDsAsksForCompleteRawFieldsAndReadsTheEvents(t *testing.T) {
	var calls []toolCallRequest
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		calls = append(calls, req)
		return `{"events":[{"event_id":"b","raw_object":"{\"path\":\"/b\"}","tags":[{"name":"seen","category":"human"}]},` +
			`{"event_id":"a","score":12.5}],"count":2,"not_found":["missing"]}`
	})
	defer server.Close()

	events, err := NewClient(server.URL).GetEventsByIDs(context.Background(), []string{"b", "missing", "a"})
	if err != nil {
		t.Fatalf("GetEventsByIDs() error = %v", err)
	}
	if got := eventIDs(events); fmt.Sprint(got) != "[b a]" || events[0].RawObject != `{"path":"/b"}` ||
		len(events[0].Tags) != 1 || events[1].Score != 12.5 {
		t.Fatalf("events = %#v, want b with its raw object and tag, then a", events)
	}
	want := map[string]interface{}{"event_ids": []interface{}{"b", "missing", "a"}, "max_raw_bytes": 0.0}
	if len(calls) != 1 || calls[0].Params.Name != "get_events_by_ids" || fmt.Sprint(calls[0].Params.Arguments) != fmt.Sprint(want) {
		t.Fatalf("calls = %#v, want one get_events_by_ids call with %v", calls, want)
	}
}

func TestGetEventsByIDsReturnsTheToolError(t *testing.T) {
	server := newMCPResultTestServer(t, func(toolCallRequest) ToolCallResult {
		return ToolCallResult{IsError: true, Content: []ContentItem{{Type: "text", Text: `{"error":"Tool result exceeds the safe MCP response bound"}`}}}
	})
	defer server.Close()

	events, err := NewClient(server.URL).GetEventsByIDs(context.Background(), []string{"a", "b"})
	if err == nil || !strings.Contains(err.Error(), "exceeds the safe MCP response bound") || events != nil {
		t.Fatalf("GetEventsByIDs() = %v, %v; want the tool error", events, err)
	}
}

// A neighborhood cut at the limit must not look complete: the result keeps
// the window's total and has_more.
func TestGetEventsAroundTimeResultReportsATruncatedWindow(t *testing.T) {
	tests := []struct {
		name        string
		result      string
		wantEvents  int
		wantTotal   int
		wantHasMore bool
	}{
		{name: "cut at the limit", result: `{"events":[{"event_id":"a"}],"count":1,"total":120,"has_more":true}`, wantEvents: 1, wantTotal: 120, wantHasMore: true},
		{name: "complete", result: `{"events":[{"event_id":"a"},{"event_id":"b"}],"count":2,"total":2,"has_more":false}`, wantEvents: 2, wantTotal: 2},
		{name: "bare array of an older server", result: `[{"event_id":"a"}]`, wantEvents: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newMCPTestServer(t, func(toolCallRequest) string { return tt.result })
			defer server.Close()

			result, err := NewClient(server.URL).GetEventsAroundTimeResult(context.Background(), "a", 30, 1)
			if err != nil {
				t.Fatalf("GetEventsAroundTimeResult() error = %v", err)
			}
			if len(result.Events) != tt.wantEvents || result.Total != tt.wantTotal || result.HasMore != tt.wantHasMore {
				t.Fatalf("result = %d events, total %d, has_more %t; want %d events, total %d, has_more %t",
					len(result.Events), result.Total, result.HasMore, tt.wantEvents, tt.wantTotal, tt.wantHasMore)
			}
		})
	}
}

// find_related_events reports per group whether it left matches out and why,
// and where it searched; the merged event list alone hides all of it.
func TestFindRelatedEventsResultReportsGroupsAndScope(t *testing.T) {
	server := newMCPTestServer(t, func(toolCallRequest) string {
		return `{
			"source_event":{"event_id":"pivot"},
			"scope":{"mode":"source_scan","hostname":"HOST-A","scan_id":"scan-a",
				"reference_matches":"case_for_explicit_references; source_scan_for_shared_characteristics",
				"entity_matches":"source_scan","temporal_matches":"source_scan","note":"restricted to the pivot source scan"},
			"reference_matches":{"events":[{"event_id":"r1"},{"event_id":"r2"}],"count":2,"has_more":true,
				"warning":"searched the first 64 of 70 reference targets"},
			"entity_matches":{"events":[],"count":0,"has_more":true,"reason":"result limit reached by reference matches"},
			"temporal_matches":{"events":[],"count":0,"has_more":true,"window_minutes":60,"available":true,
				"reason":"result limit reached by reference matches"},
			"total_related":2,"exclusions_applied":false
		}`
	})
	defer server.Close()

	result, err := NewClient(server.URL).FindRelatedEventsResult(context.Background(), "pivot", 60, 2, 0)
	if err != nil {
		t.Fatalf("FindRelatedEventsResult() error = %v", err)
	}
	if got := eventIDs(result.Events); fmt.Sprint(got) != "[r1 r2]" {
		t.Fatalf("events = %v, want [r1 r2]", got)
	}
	if !result.ReferenceMatches.HasMore || result.ReferenceMatches.Warning != "searched the first 64 of 70 reference targets" {
		t.Fatalf("reference matches = %+v, want has_more and the warning", result.ReferenceMatches)
	}
	for name, group := range map[string]RelatedEventMatches{"entity": result.EntityMatches, "temporal": result.TemporalMatches} {
		if !group.HasMore || group.Reason != "result limit reached by reference matches" {
			t.Fatalf("%s matches = %+v, want has_more and the reason", name, group)
		}
	}
	if scope := result.Scope; scope.Mode != "source_scan" || scope.Hostname != "HOST-A" || scope.ScanID != "scan-a" ||
		scope.EntityMatches != "source_scan" || scope.TemporalMatches != "source_scan" || scope.Note == "" ||
		!strings.HasPrefix(scope.ReferenceMatches, "case_for_explicit_references") {
		t.Fatalf("scope = %+v", scope)
	}
}

// Every tool that lists events also accepts the bare array of events that
// servers answered with before the result became an object.
func TestEventListToolsAcceptAnObjectOrABareArray(t *testing.T) {
	calls := []struct {
		tool string
		call func(*Client) ([]Event, error)
	}{
		{"search_events", func(c *Client) ([]Event, error) {
			return c.SearchEvents(context.Background(), SearchParams{Query: "evil"})
		}},
		{"get_high_score_events", func(c *Client) ([]Event, error) {
			return c.GetHighScoreEvents(context.Background(), 50, 10)
		}},
		{"get_events_around_time", func(c *Client) ([]Event, error) {
			return c.GetEventsAroundTimeWithLimit(context.Background(), "pivot", 5, 10)
		}},
		{"find_related_events", func(c *Client) ([]Event, error) {
			return c.FindRelatedEventsWithWindow(context.Background(), "pivot", 5, 10)
		}},
	}
	results := []struct {
		name    string
		result  string
		want    []string
		wantErr string
	}{
		{name: "object", result: `{"events":[{"event_id":"a"},{"event_id":"b"}],"has_more":false}`, want: []string{"a", "b"}},
		{name: "bare array", result: `[{"event_id":"a"},{"event_id":"b"}]`, want: []string{"a", "b"}},
		{name: "string", result: `"no events"`, wantErr: "failed to parse events: json: cannot unmarshal string"},
		{name: "events of the wrong type", result: `{"events":"a"}`, wantErr: "failed to parse events: json: cannot unmarshal string"},
	}
	for _, call := range calls {
		for _, tt := range results {
			t.Run(call.tool+"/"+tt.name, func(t *testing.T) {
				server := newMCPTestServer(t, func(req toolCallRequest) string {
					if req.Params.Name != call.tool {
						t.Errorf("tool = %q, want %q", req.Params.Name, call.tool)
					}
					return tt.result
				})
				defer server.Close()

				events, err := call.call(NewClient(server.URL))
				if tt.wantErr != "" {
					if err == nil || !strings.HasPrefix(err.Error(), tt.wantErr) {
						t.Fatalf("error = %v, want prefix %q", err, tt.wantErr)
					}
					return
				}
				if err != nil {
					t.Fatalf("error = %v", err)
				}
				if got := eventIDs(events); fmt.Sprint(got) != fmt.Sprint(tt.want) {
					t.Fatalf("events = %v, want %v", got, tt.want)
				}
			})
		}
	}
}

func eventIDs(events []Event) []string {
	ids := make([]string, 0, len(events))
	for _, event := range events {
		ids = append(ids, event.EventID)
	}
	return ids
}

func TestGetLogLineNeighborhoodUsesPivotAndParsesMatchMetadata(t *testing.T) {
	var receivedArgs map[string]interface{}
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		if req.Params.Name != "get_log_line_neighborhood" {
			t.Fatalf("tool name = %q, want get_log_line_neighborhood", req.Params.Name)
		}
		receivedArgs = req.Params.Arguments
		return `{
			"pivot":{"event_id":"pivot","line_index":721,"line":"pivot line","origin_ids":["file:c:\\logs\\access.log"]},
			"events":[{
				"event_id":"neighbor","object_type":"log line","time_kind":"UNTIMED","ts_precision":"none",
				"line_index":719,"line":"nearby line","line_offset":-2,"line_distance":2,"direction":"before",
				"raw_object":"{\"type\":\"log line\",\"line_index\":719,\"line\":\"nearby line\"}",
				"shared_origin_ids":["file:c:\\logs\\access.log"],
				"match_types":["shared_origin_reference","line_index_proximity"]
			}],
			"count":1,"total":3,"has_more":true,"radius":20,"include_pivot":false,
			"ordering":"line_distance,line_index,event_id"
		}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	result, err := client.GetLogLineNeighborhood(context.Background(), "pivot", 20, 1)
	if err != nil {
		t.Fatalf("GetLogLineNeighborhood() error = %v", err)
	}
	if receivedArgs["event_id"] != "pivot" || receivedArgs["radius"] != float64(20) || receivedArgs["limit"] != float64(1) {
		t.Fatalf("arguments = %#v", receivedArgs)
	}
	if include, ok := receivedArgs["include_pivot"].(bool); !ok || include {
		t.Fatalf("include_pivot = %#v, want false", receivedArgs["include_pivot"])
	}
	if result.Pivot.EventID != "pivot" || result.Pivot.LineIndex != 721 || len(result.Pivot.OriginIDs) != 1 {
		t.Fatalf("pivot = %#v", result.Pivot)
	}
	if result.Count != 1 || result.Total != 3 || !result.HasMore || result.Radius != 20 {
		t.Fatalf("result metadata = %#v", result)
	}
	neighbor := result.Events[0]
	if neighbor.EventID != "neighbor" || neighbor.LineIndex != 719 || neighbor.LineOffset != -2 || neighbor.LineDistance != 2 || neighbor.Direction != "before" {
		t.Fatalf("neighbor = %#v", neighbor)
	}
	if neighbor.RawObject == "" {
		t.Fatalf("neighbor raw object was not preserved: %#v", neighbor)
	}
	if len(neighbor.SharedOriginIDs) != 1 || len(neighbor.MatchTypes) != 2 {
		t.Fatalf("neighbor correlation metadata = %#v", neighbor)
	}
}

func TestCallToolReturnsProtocolToolError(t *testing.T) {
	server := newMCPResultTestServer(t, func(req toolCallRequest) ToolCallResult {
		return ToolCallResult{
			Content: []ContentItem{{Type: "text", Text: `{"error":"event not found"}`}},
			IsError: true,
		}
	})
	defer server.Close()

	client := NewClient(server.URL)
	if _, err := client.CallTool(context.Background(), "get_event", nil); err == nil {
		t.Fatal("CallTool() accepted an MCP error result")
	}
}

func TestCallToolRejectsLegacyErrorPayload(t *testing.T) {
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		return `{"error":"event not found"}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	if _, err := client.CallTool(context.Background(), "get_event", nil); err == nil {
		t.Fatal("CallTool() accepted a legacy error payload")
	}
}

// Only the replies "Event not found" of the read tools and "Event '<id>' not
// found. ..." of the tools that check the ID first say that the case has no such
// event; a failed lookup or any other tool error says nothing about the event.
func TestEventReadsReportAnUnknownEventAsErrEventNotFound(t *testing.T) {
	tests := []struct {
		name  string
		reply string
		want  bool
	}{
		{name: "event not found", reply: `{"error":"Event not found","event_id":"ffffffffffffffff"}`, want: true},
		{name: "checked event not found", reply: `{"error":"Event 'ffffffffffffffff' not found. The event_id does not match any event in this case. Use the exact event_id value returned by search_events, get_high_score_events, or other query tools.","event_id":"ffffffffffffffff"}`, want: true},
		{name: "not found names another event", reply: `{"error":"Event 'aaaaaaaaaaaaaaaa' not found. The event_id does not match any event in this case.","event_id":"ffffffffffffffff"}`},
		{name: "failed check", reply: `{"error":"Failed to verify event_id","details":"context canceled"}`},
		{name: "malformed event ID", reply: `{"error":"Invalid event_id 'ffffffffffffffff'. Event IDs are 16-character lowercase hex strings.","event_id":"ffffffffffffffff"}`},
		{name: "evidence IDs not found", reply: `{"error":"evidence_event_ids contains IDs that match no event","not_found_ids":["ffffffffffffffff"]}`},
		{name: "failed lookup", reply: `{"error":"Failed to load event","event_id":"ffffffffffffffff","details":"context canceled"}`},
		{name: "other tool error", reply: `{"error":"Event is not a log-line pivot","event_id":"ffffffffffffffff"}`},
		{name: "not found in a longer message", reply: `{"error":"Selection 7 not found"}`},
		{name: "plain text error", reply: `Event not found`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newMCPResultTestServer(t, func(toolCallRequest) ToolCallResult {
				return ToolCallResult{Content: []ContentItem{{Type: "text", Text: tt.reply}}, IsError: true}
			})
			defer server.Close()
			client := NewClient(server.URL)

			event, err := client.GetEvent(context.Background(), "ffffffffffffffff")
			if event != nil || err == nil {
				t.Fatalf("GetEvent() = %+v, %v; want an error", event, err)
			}
			if got := errors.Is(err, ErrEventNotFound); got != tt.want {
				t.Fatalf("errors.Is(%v, ErrEventNotFound) = %t, want %t", err, got, tt.want)
			}
			if !strings.Contains(err.Error(), tt.reply) {
				t.Fatalf("GetEvent() error = %q, want the tool's reply in it", err)
			}
			_, err = client.GetLogLineNeighborhood(context.Background(), "ffffffffffffffff", 10, 50)
			if got := errors.Is(fmt.Errorf("query failed: %w", err), ErrEventNotFound); got != tt.want {
				t.Fatalf("wrapped GetLogLineNeighborhood() error %v: errors.Is = %t, want %t", err, got, tt.want)
			}
		})
	}
}

func TestCallToolPinsCaseActivationAndRejectsChangedServer(t *testing.T) {
	const firstActivation = "11111111111111111111111111111111"
	const replacementActivation = "22222222222222222222222222222222"
	call := 0
	server := newMCPResultTestServer(t, func(req toolCallRequest) ToolCallResult {
		call++
		if call == 1 {
			if got := req.Header.Get(mcpprotocol.CaseActivationIDHeader); got != "" {
				t.Fatalf("initial activation header = %q, want empty", got)
			}
			return ToolCallResult{
				Content: []ContentItem{{Type: "text", Text: `{}`}},
				Meta:    map[string]any{mcpprotocol.CaseActivationIDMetaField: firstActivation},
			}
		}
		if got := req.Header.Get(mcpprotocol.CaseActivationIDHeader); got != firstActivation {
			t.Fatalf("bound activation header = %q, want %q", got, firstActivation)
		}
		activation := firstActivation
		isError := false
		if call == 3 {
			activation = replacementActivation
			isError = true
		}
		return ToolCallResult{
			Content: []ContentItem{{Type: "text", Text: `{}`}},
			IsError: isError,
			Meta:    map[string]any{mcpprotocol.CaseActivationIDMetaField: activation},
		}
	})
	defer server.Close()

	client := NewClient(server.URL)
	if _, err := client.CallTool(context.Background(), "get_case_info", nil); err != nil {
		t.Fatalf("initial CallTool() error = %v", err)
	}
	if _, err := client.CallTool(context.Background(), "get_case_info", nil); err != nil {
		t.Fatalf("bound CallTool() error = %v", err)
	}
	if _, err := client.CallTool(context.Background(), "get_case_info", nil); err == nil || !strings.Contains(err.Error(), "active case changed") {
		t.Fatalf("replacement CallTool() error = %v, want active-case change", err)
	}
}

func TestCallToolSerializesConcurrentInitialCaseBinding(t *testing.T) {
	const activationID = "11111111111111111111111111111111"
	firstArrived := make(chan struct{})
	allowFirstResponse := make(chan struct{})
	secondHeader := make(chan string, 1)
	var callMu sync.Mutex
	callCount := 0
	server := newMCPResultTestServer(t, func(req toolCallRequest) ToolCallResult {
		callMu.Lock()
		callCount++
		call := callCount
		callMu.Unlock()
		switch call {
		case 1:
			close(firstArrived)
			<-allowFirstResponse
		case 2:
			secondHeader <- req.Header.Get(mcpprotocol.CaseActivationIDHeader)
		}
		return ToolCallResult{
			Content: []ContentItem{{Type: "text", Text: `{}`}},
			Meta:    map[string]any{mcpprotocol.CaseActivationIDMetaField: activationID},
		}
	})
	defer server.Close()

	client := NewClient(server.URL)
	firstDone := make(chan error, 1)
	go func() {
		_, err := client.CallTool(context.Background(), "get_case_info", nil)
		firstDone <- err
	}()
	select {
	case <-firstArrived:
	case <-time.After(2 * time.Second):
		t.Fatal("first MCP call did not reach the server")
	}
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.CallTool(cancelledCtx, "get_case_info", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled binding wait error = %v, want context.Canceled", err)
	}

	secondDone := make(chan error, 1)
	go func() {
		_, err := client.CallTool(context.Background(), "add_tag", map[string]interface{}{"event_id": "event-1", "tag": "reviewed"})
		secondDone <- err
	}()
	prematureSecondCall := false
	select {
	case <-secondHeader:
		prematureSecondCall = true
	case <-time.After(50 * time.Millisecond):
	}
	close(allowFirstResponse)
	if err := <-firstDone; err != nil {
		t.Fatalf("first CallTool() error = %v", err)
	}
	if prematureSecondCall {
		t.Fatal("second initial MCP call reached the server before case binding completed")
	}
	select {
	case got := <-secondHeader:
		if got != activationID {
			t.Fatalf("second activation header = %q, want %q", got, activationID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second MCP call did not reach the server")
	}
	if err := <-secondDone; err != nil {
		t.Fatalf("second CallTool() error = %v", err)
	}
}

func TestGetEventRejectsEmptySuccessPayload(t *testing.T) {
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		return `{}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	if _, err := client.GetEvent(context.Background(), "missing"); err == nil {
		t.Fatal("GetEvent() accepted an empty success payload")
	}
}

func TestGetEventPreservesFractionalScore(t *testing.T) {
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		return `{"event_id":"event-1","score":80.5}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	event, err := client.GetEvent(context.Background(), "event-1")
	if err != nil {
		t.Fatalf("GetEvent() error = %v", err)
	}
	if event.Score != 80.5 {
		t.Fatalf("score = %v, want 80.5", event.Score)
	}
}

func TestAnnotationCallsIncludeConfiguredProvenance(t *testing.T) {
	var calls []toolCallRequest
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		calls = append(calls, req)
		return `{}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	client.SetAnnotationProvenance(AnnotationProvenance{
		RunID:            "run-42",
		ScenarioID:       "score-shadow",
		SeedEventID:      "seed-event",
		ParentEventID:    "parent-event",
		Relationship:     "same payload path",
		RelationType:     "same_artifact_path",
		EvidenceEventIDs: []string{"event-1", "seed-event", "parent-event"},
		CandidateFamily:  "payload",
		Severity:         "high",
		Disposition:      "suspicious",
		GateVersion:      "score-shadow-v1",
		Reason:           "Correlated with a high-score download",
	})
	ctx := context.Background()
	if err := client.AddTag(ctx, "event-1", "related_activity", "agent"); err != nil {
		t.Fatalf("AddTag() error = %v", err)
	}
	if err := client.AddComment(ctx, "event-1", "related evidence"); err != nil {
		t.Fatalf("AddComment() error = %v", err)
	}
	if err := client.SetBookmark(ctx, "event-1", true); err != nil {
		t.Fatalf("SetBookmark() error = %v", err)
	}

	if len(calls) != 3 {
		t.Fatalf("annotation calls = %d, want 3", len(calls))
	}
	for _, call := range calls {
		args := call.Params.Arguments
		for key, want := range map[string]interface{}{
			"run_id": "run-42", "scenario_id": "score-shadow", "seed_event_id": "seed-event",
			"parent_event_id": "parent-event", "relationship": "same payload path", "relation_type": "same_artifact_path",
			"candidate_family": "payload", "severity": "high", "disposition": "suspicious", "gate_version": "score-shadow-v1",
			"reason": "Correlated with a high-score download",
		} {
			if got := args[key]; got != want {
				t.Fatalf("%s %s = %#v, want %#v", call.Params.Name, key, got, want)
			}
		}
		evidence, ok := args["evidence_event_ids"].([]interface{})
		if !ok || len(evidence) != 3 || evidence[0] != "event-1" || evidence[2] != "parent-event" {
			t.Fatalf("%s evidence_event_ids = %#v", call.Params.Name, args["evidence_event_ids"])
		}
	}
}

// The server rejects arguments a tool does not declare and limits below one, so
// the client sends neither: set_bookmark has no "bookmarked" argument, and a
// non-positive limit means "use the server default".
func TestToolCallsSendOnlyDeclaredArguments(t *testing.T) {
	var calls []toolCallRequest
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		calls = append(calls, req)
		return `{"events":[]}`
	})
	defer server.Close()
	client := NewClient(server.URL)
	ctx := context.Background()

	if err := client.SetBookmark(ctx, "event-1", true); err != nil {
		t.Fatalf("SetBookmark(true) error = %v", err)
	}
	if err := client.SetBookmark(ctx, "event-1", false); err != nil {
		t.Fatalf("SetBookmark(false) error = %v", err)
	}
	if _, err := client.GetHighScoreEvents(ctx, 50, 0); err != nil {
		t.Fatalf("GetHighScoreEvents() error = %v", err)
	}
	if _, err := client.FindRelatedEventsWithWindow(ctx, "event-1", 0, 0); err != nil {
		t.Fatalf("FindRelatedEventsWithWindow() error = %v", err)
	}
	if _, err := client.GetLogLineNeighborhood(ctx, "event-1", 5, 0); err != nil {
		t.Fatalf("GetLogLineNeighborhood() error = %v", err)
	}

	want := []struct {
		tool string
		args map[string]interface{}
	}{
		{"set_bookmark", map[string]interface{}{"event_id": "event-1"}},
		{"remove_bookmark", map[string]interface{}{"event_id": "event-1"}},
		{"get_high_score_events", map[string]interface{}{"min_score": 50.0, "offset": 0.0}},
		{"find_related_events", map[string]interface{}{"event_id": "event-1"}},
		{"get_log_line_neighborhood", map[string]interface{}{"event_id": "event-1", "radius": 5.0, "include_pivot": false, "max_raw_bytes": 0.0}},
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %#v, want %d", calls, len(want))
	}
	for index, call := range calls {
		if call.Params.Name != want[index].tool || fmt.Sprint(call.Params.Arguments) != fmt.Sprint(want[index].args) {
			t.Errorf("call %d = %s %v, want %s %v", index, call.Params.Name, call.Params.Arguments, want[index].tool, want[index].args)
		}
	}
}

func TestApplyAgentAnnotationBundleUsesExplicitProvenance(t *testing.T) {
	var call toolCallRequest
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		call = req
		return `{"success":true}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	client.SetAnnotationProvenance(AnnotationProvenance{RunID: "stale-run", ScenarioID: "stale-scenario"})
	provenance := AnnotationProvenance{
		RunID:            "run-bundle",
		ScenarioID:       "score-shadow-correlation",
		SeedEventID:      "seed-event",
		ParentEventID:    "parent-event",
		Relationship:     "same source log",
		RelationType:     "same_source_log",
		EvidenceEventIDs: []string{"child-event", "seed-event", "parent-event"},
		CandidateFamily:  "apache-webshell",
		Severity:         "medium",
		Disposition:      "suspicious",
		GateVersion:      "score-shadow-v1",
		Reason:           "Verified correlated activity",
	}
	if err := client.ApplyAgentAnnotationBundle(
		context.Background(),
		"child-event",
		[]string{"correlated", "needs-review"},
		"Factual relationship comment",
		true,
		"Score shadow",
		provenance,
	); err != nil {
		t.Fatalf("ApplyAgentAnnotationBundle() error = %v", err)
	}

	if call.Params.Name != "apply_agent_annotation_bundle" {
		t.Fatalf("tool name = %q, want apply_agent_annotation_bundle", call.Params.Name)
	}
	args := call.Params.Arguments
	for key, want := range map[string]interface{}{
		"event_id": "child-event", "comment": "Factual relationship comment", "bookmark": true,
		"bookmark_label": "Score shadow", "run_id": "run-bundle", "scenario_id": "score-shadow-correlation",
		"seed_event_id": "seed-event", "parent_event_id": "parent-event", "relationship": "same source log",
		"relation_type": "same_source_log", "candidate_family": "apache-webshell", "severity": "medium",
		"disposition": "suspicious", "gate_version": "score-shadow-v1", "reason": "Verified correlated activity",
	} {
		if got := args[key]; got != want {
			t.Fatalf("%s = %#v, want %#v; args=%#v", key, got, want, args)
		}
	}
	if tags, ok := args["tags"].([]interface{}); !ok || len(tags) != 2 || tags[0] != "correlated" {
		t.Fatalf("tags = %#v", args["tags"])
	}
	if evidence, ok := args["evidence_event_ids"].([]interface{}); !ok || len(evidence) != 3 || evidence[2] != "parent-event" {
		t.Fatalf("evidence_event_ids = %#v", args["evidence_event_ids"])
	}
}

func TestAnnotationCallsOmitIncompleteProvenance(t *testing.T) {
	var receivedArgs map[string]interface{}
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		receivedArgs = req.Params.Arguments
		return `{}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	client.SetAnnotationProvenance(AnnotationProvenance{RunID: "run-without-scenario"})
	if err := client.AddComment(context.Background(), "event-1", "legacy-compatible"); err != nil {
		t.Fatalf("AddComment() error = %v", err)
	}
	if _, ok := receivedArgs["run_id"]; ok {
		t.Fatalf("incomplete provenance was sent: %#v", receivedArgs)
	}
}

// The annotation tools reject arguments they do not declare and the server
// stores what it receives, so a provenance field that is not set is left out
// rather than sent empty.
func TestAnnotationCallsSendOnlyTheProvenanceFieldsThatAreSet(t *testing.T) {
	var calls []toolCallRequest
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		calls = append(calls, req)
		return `{}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	provenance := AnnotationProvenance{RunID: "run-7", ScenarioID: "scenario-7", Severity: "high", EvidenceEventIDs: []string{}}
	client.SetAnnotationProvenance(provenance)
	ctx := context.Background()
	if err := client.AddComment(ctx, "event-1", "note"); err != nil {
		t.Fatalf("AddComment() error = %v", err)
	}
	if err := client.ApplyAgentAnnotationBundle(ctx, "event-1", []string{"tag"}, "note", false, "", provenance); err != nil {
		t.Fatalf("ApplyAgentAnnotationBundle() error = %v", err)
	}

	want := []map[string]interface{}{
		{"event_id": "event-1", "comment": "note", "run_id": "run-7", "scenario_id": "scenario-7", "severity": "high"},
		{"event_id": "event-1", "tags": []interface{}{"tag"}, "comment": "note", "bookmark": false, "run_id": "run-7", "scenario_id": "scenario-7", "severity": "high"},
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %d, want %d", len(calls), len(want))
	}
	for index, call := range calls {
		if fmt.Sprint(call.Params.Arguments) != fmt.Sprint(want[index]) {
			t.Errorf("%s arguments = %v, want %v", call.Params.Name, call.Params.Arguments, want[index])
		}
	}
}

func TestConcurrentCallToolUsesUniqueRequestIDs(t *testing.T) {
	const callCount = 32
	var mu sync.Mutex
	ids := make(map[uint64]struct{}, callCount)

	server := newMCPTestServer(t, func(req toolCallRequest) string {
		mu.Lock()
		ids[req.ID] = struct{}{}
		mu.Unlock()
		return `{}`
	})
	defer server.Close()

	client := NewClient(server.URL)
	var wg sync.WaitGroup
	errs := make(chan error, callCount)
	for range callCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := client.CallTool(context.Background(), "get_case_info", nil)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("CallTool() error = %v", err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(ids) != callCount {
		t.Fatalf("unique request IDs = %d, want %d", len(ids), callCount)
	}
}

type toolCallRequest struct {
	ID     uint64      `json:"id"`
	Method string      `json:"method"`
	Header http.Header `json:"-"`
	Params struct {
		Name      string                 `json:"name"`
		Arguments map[string]interface{} `json:"arguments"`
	} `json:"params"`
}

func newMCPTestServer(t *testing.T, handle func(req toolCallRequest) string) *httptest.Server {
	t.Helper()
	return newMCPResultTestServer(t, func(req toolCallRequest) ToolCallResult {
		return ToolCallResult{
			Content: []ContentItem{{Type: "text", Text: handle(req)}},
		}
	})
}

func newMCPResultTestServer(t *testing.T, handle func(req toolCallRequest) ToolCallResult) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req toolCallRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		req.Header = r.Header.Clone()
		switch req.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: json.RawMessage(`{}`)})
			return
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/call":
		default:
			t.Fatalf("method = %q, want tools/call", req.Method)
		}

		result, err := json.Marshal(handle(req))
		if err != nil {
			t.Fatalf("marshal tool result: %v", err)
		}

		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  result,
		}); err != nil {
			t.Fatalf("encode response: %v", err)
		}
	}))
}

// Tool responses can be hundreds of kilobytes. They are trace output only, and
// even there capped, so one call cannot flood a terminal.
func TestCallToolLogsBodiesOnlyAtTraceLevelAndCapped(t *testing.T) {
	filler := strings.Repeat("x", 5000)
	server := newMCPTestServer(t, func(req toolCallRequest) string {
		return `{"filler":"` + filler + `"}`
	})
	defer server.Close()
	client := NewClient(server.URL)

	tests := []struct {
		name       string
		level      zerolog.Level
		wantBodies bool
	}{
		{name: "debug", level: zerolog.DebugLevel},
		{name: "trace", level: zerolog.TraceLevel, wantBodies: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logged := captureLogs(t, tt.level)
			if _, err := client.CallTool(context.Background(), "get_case_info", nil); err != nil {
				t.Fatalf("CallTool() error = %v", err)
			}

			output := logged.String()
			if got := strings.Contains(output, "xxxxxxxxxx"); got != tt.wantBodies {
				t.Fatalf("response body logged = %t, want %t; log:\n%s", got, tt.wantBodies, output)
			}
			if !tt.wantBodies {
				return
			}
			if !strings.Contains(output, "bytes)") {
				t.Fatalf("truncated body has no size marker; log:\n%s", output)
			}
			for _, line := range strings.Split(output, "\n") {
				if len(line) > 2048 {
					t.Fatalf("log line of %d bytes; bodies must be capped at about 1 KiB", len(line))
				}
			}
		})
	}
}

// newLensLikeServer answers the MCP endpoint (POST /mcp) like THOR Lens and
// every other path like its web UI: a catch-all that serves the HTML shell with
// status 200. The returned function lists the request paths seen so far.
func newLensLikeServer(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()

	var mu sync.Mutex
	var paths []string
	mcp := newMCPTestServer(t, func(req toolCallRequest) string {
		return `{"case_name":"lens-case"}`
	})
	t.Cleanup(mcp.Close)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/mcp" {
			mcp.Config.Handler.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><title>THOR Lens</title></head><body><div id="root"></div></body></html>`))
	}))
	t.Cleanup(server.Close)

	return server, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), paths...)
	}
}

// The standalone CLI help used to tell users to pass .../sse, which NewClient
// trimmed to the server root, where the web UI answers 200 with index.html.
func TestNewClientReachesTheMCPEndpointFromEveryDocumentedURLForm(t *testing.T) {
	tests := []struct {
		name   string
		suffix string
	}{
		{name: "bare host", suffix: ""},
		{name: "root slash", suffix: "/"},
		{name: "legacy sse", suffix: "/sse"},
		{name: "legacy mcp sse", suffix: "/mcp/sse"},
		{name: "trailing slash", suffix: "/mcp/"},
		{name: "explicit endpoint", suffix: "/mcp"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, requestPaths := newLensLikeServer(t)

			info, err := NewClient(server.URL + tt.suffix).GetCaseInfo(context.Background())
			if err != nil {
				t.Fatalf("GetCaseInfo() error = %v", err)
			}
			if info.CaseName != "lens-case" {
				t.Fatalf("case name = %q, want lens-case", info.CaseName)
			}
			// initialize, notifications/initialized and the tool call.
			if got := requestPaths(); !slices.Equal(got, []string{"/mcp", "/mcp", "/mcp"}) {
				t.Fatalf("request paths = %v, want three requests to /mcp", got)
			}
		})
	}
}

func TestNormalizeURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "bare host", in: "http://127.0.0.1:8080", want: "http://127.0.0.1:8080/mcp"},
		{name: "bare host with slash", in: "http://127.0.0.1:8080/", want: "http://127.0.0.1:8080/mcp"},
		{name: "explicit endpoint", in: "http://127.0.0.1:8080/mcp", want: "http://127.0.0.1:8080/mcp"},
		{name: "endpoint with trailing slash", in: "http://127.0.0.1:8080/mcp/", want: "http://127.0.0.1:8080/mcp"},
		{name: "legacy sse", in: "http://127.0.0.1:8080/sse", want: "http://127.0.0.1:8080/mcp"},
		{name: "legacy sse with slash", in: "http://127.0.0.1:8080/sse/", want: "http://127.0.0.1:8080/mcp"},
		{name: "legacy mcp sse", in: "http://127.0.0.1:8080/mcp/sse", want: "http://127.0.0.1:8080/mcp"},
		{name: "legacy mcp sse with slash", in: "http://127.0.0.1:8080/mcp/sse/", want: "http://127.0.0.1:8080/mcp"},
		{name: "https without port", in: "https://lens.example.com", want: "https://lens.example.com/mcp"},
		{name: "ipv6 host", in: "http://[::1]:8080", want: "http://[::1]:8080/mcp"},
		{name: "ipv6 host with legacy sse", in: "http://[::1]:8080/sse", want: "http://[::1]:8080/mcp"},
		{name: "reverse proxy prefix is kept", in: "https://lens.example.com/tools/lens/mcp", want: "https://lens.example.com/tools/lens/mcp"},
		{name: "query is kept", in: "http://127.0.0.1:8080?token=abc", want: "http://127.0.0.1:8080/mcp?token=abc"},
		{name: "surrounding whitespace", in: " http://127.0.0.1:8080/sse\n", want: "http://127.0.0.1:8080/mcp"},
		{name: "uppercase scheme", in: "HTTP://127.0.0.1:8080", want: "http://127.0.0.1:8080/mcp"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeURL(tt.in)
			if err != nil {
				t.Fatalf("NormalizeURL(%q) error = %v", tt.in, err)
			}
			if got != tt.want {
				t.Fatalf("NormalizeURL(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestNormalizeURLRejectsEverythingButHTTP(t *testing.T) {
	for _, in := range []string{
		"",
		"   ",
		"127.0.0.1:8080",
		"localhost:8080/mcp",
		"ftp://127.0.0.1/mcp",
		"file:///etc/hosts",
		"http://",
		"http:///mcp",
		"://missing-scheme",
		"http://[::1",
	} {
		t.Run(in, func(t *testing.T) {
			got, err := NormalizeURL(in)
			if err == nil {
				t.Fatalf("NormalizeURL(%q) = %q, want an error", in, got)
			}
			for _, want := range []string{fmt.Sprintf("%q", in), "http://127.0.0.1:8080/mcp"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("NormalizeURL(%q) error = %q, want it to contain %s", in, err, want)
				}
			}
		})
	}
}

// Error text ends up in the CLI output and in run records; a wrong URL must not
// paste a whole HTML page (or any other large body) into it.
func TestCallToolErrorsTruncateEmbeddedBodies(t *testing.T) {
	page := "<!doctype html><html>" + strings.Repeat("<p>filler</p>", 2000) + "</html>"
	tests := []struct {
		name       string
		status     int
		body       string
		wantPrefix string
		wantFull   bool
	}{
		{name: "HTML page with status 200", status: http.StatusOK, body: page, wantPrefix: "failed to parse JSON-RPC response"},
		{name: "HTML page with error status", status: http.StatusBadGateway, body: page, wantPrefix: "MCP error (status 502)"},
		{name: "short error body stays whole", status: http.StatusServiceUnavailable, body: `{"error":"no case is active"}`, wantPrefix: "MCP error (status 503)", wantFull: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			_, err := NewClient(server.URL).CallTool(context.Background(), "get_case_info", nil)
			if err == nil {
				t.Fatal("CallTool() succeeded, want an error")
			}
			message := err.Error()
			if !strings.HasPrefix(message, tt.wantPrefix) {
				t.Fatalf("error = %q, want prefix %q", message, tt.wantPrefix)
			}
			if tt.wantFull {
				if !strings.Contains(message, tt.body) {
					t.Fatalf("error = %q, want the whole body %q", message, tt.body)
				}
				return
			}
			if len(message) > 512 {
				t.Fatalf("error has %d bytes, want the embedded body capped at 256", len(message))
			}
			if want := fmt.Sprintf("…(%d bytes)", len(tt.body)); !strings.Contains(message, want) {
				t.Fatalf("error = %q, want size marker %q", message, want)
			}
		})
	}
}

// The client reads at most maxResponseBytes of a response, so a misbehaving
// server or proxy cannot make it hold an unbounded body, and the error quotes
// only the start of the body.
func TestCallToolRejectsAResponseBodyOverTheLimit(t *testing.T) {
	const limit = 1 << 20
	page := "<!doctype html><html>" + strings.Repeat("<p>filler</p>", limit/13) + "</html>"
	tests := []struct {
		name    string
		status  int
		body    []byte
		wantErr string
	}{
		{name: "result at the limit", status: http.StatusOK, body: rpcResponseOfSize(t, limit)},
		{name: "result one byte over the limit", status: http.StatusOK, body: rpcResponseOfSize(t, limit+1),
			wantErr: `MCP response body (status 200) is larger than 1 MiB: {"jsonrpc":"2.0","id":1,`},
		{name: "error page over the limit", status: http.StatusBadGateway, body: []byte(page),
			wantErr: "MCP response body (status 502) is larger than 1 MiB: <!doctype html><html><p>filler</p>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write(tt.body)
			}))
			defer server.Close()
			client := NewClient(server.URL)
			client.maxResponseBytes = limit

			_, err := client.CallTool(context.Background(), "get_case_info", nil)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("CallTool() of a %d-byte response error = %v, want success", len(tt.body), err)
				}
				return
			}
			if err == nil || !strings.HasPrefix(err.Error(), tt.wantErr) {
				t.Fatalf("CallTool() of a %d-byte response error = %.400v, want prefix %q", len(tt.body), err, tt.wantErr)
			}
			if len(err.Error()) > 512 {
				t.Fatalf("error has %d bytes, want the quoted body capped at 256", len(err.Error()))
			}
		})
	}
}

// rpcResponseOfSize returns a JSON-RPC tools/call response of exactly size
// bytes: a text result that is a JSON object padded to fit.
func rpcResponseOfSize(t *testing.T, size int) []byte {
	t.Helper()
	head := `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"{\"pad\":\"`
	tail := `\"}"}]}}`
	padding := size - len(head) - len(tail)
	if padding < 0 {
		t.Fatalf("a response cannot be %d bytes", size)
	}
	return []byte(head + strings.Repeat("x", padding) + tail)
}

func TestSnippet(t *testing.T) {
	tests := []struct {
		name  string
		body  string
		limit int
		want  string
	}{
		{name: "shorter than the limit", body: "short", limit: 10, want: "short"},
		{name: "exactly the limit", body: "0123456789", limit: 10, want: "0123456789"},
		{name: "longer than the limit", body: "0123456789abc", limit: 10, want: "0123456789…(13 bytes)"},
		{name: "empty", body: "", limit: 10, want: ""},
		// "é" is two bytes: cutting at byte 3 would split the second one.
		{name: "never splits a character", body: "abéé", limit: 3, want: "ab…(6 bytes)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := snippet([]byte(tt.body), tt.limit); got != tt.want {
				t.Fatalf("snippet(%q, %d) = %q, want %q", tt.body, tt.limit, got, tt.want)
			}
		})
	}
}

// captureLogs routes zerolog's global logger into a buffer at the given level
// for the duration of the test.
func captureLogs(t *testing.T, level zerolog.Level) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	origLogger, origLevel := log.Logger, zerolog.GlobalLevel()
	t.Cleanup(func() {
		log.Logger = origLogger
		zerolog.SetGlobalLevel(origLevel)
	})
	log.Logger = zerolog.New(&buf)
	zerolog.SetGlobalLevel(level)
	return &buf
}
