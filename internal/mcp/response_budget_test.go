package mcp

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// budgetReply is what the budget tests read from a reply.
type budgetReply struct {
	Events []struct {
		EventID string `json:"event_id"`
	} `json:"events"`
	Count          *int                `json:"count"`
	Offset         int                 `json:"offset"`
	HasMore        bool                `json:"has_more"`
	NextOffset     *int                `json:"next_offset"`
	NotReturned    []string            `json:"not_returned"`
	ResponseBudget *responseBudgetNote `json:"response_budget"`
}

func decodeBudgetReply(t *testing.T, result rpcResult) budgetReply {
	t.Helper()
	if result.IsError || result.RPCError != "" {
		t.Fatalf("tool call failed: %.400q %s", result.Text, result.RPCError)
	}
	var reply budgetReply
	if err := json.Unmarshal([]byte(result.Text), &reply); err != nil {
		t.Fatalf("decode reply: %v", err)
	}
	return reply
}

// Every read tool takes max_bytes, so a caller can pass it without knowing
// the tool; on_overflow and detail exist only where they change the reply. A
// write tool takes none of them: its reply says what was written and is never
// cut or refused after the write.
func TestBudgetArgumentsAreDeclaredByToolClassAndPlan(t *testing.T) {
	handler := newContractHandler(t)
	for name := range budgetPlans {
		if toolClassByName[name] != readClass {
			t.Errorf("budgetPlans names %s, which is not a read tool", name)
		}
	}
	for name, class := range toolClassByName {
		registered := handler.server.GetTool(name)
		if registered == nil {
			t.Errorf("%s is not registered", name)
			continue
		}
		properties := registered.Tool.InputSchema.Properties
		plan := budgetPlans[name]
		for argument, want := range map[string]bool{
			"max_bytes":   class == readClass,
			"on_overflow": class == readClass && plan.partial(),
			"detail":      class == readClass && plan.detail,
		} {
			if _, declared := properties[argument]; declared != want {
				t.Errorf("%s declares %s = %t, want %t", name, argument, declared, want)
			}
		}
		if class != readClass {
			continue
		}
		schema, _ := properties["max_bytes"].(map[string]any)
		// mcp-go stores a bound with the type it was given.
		minimum, _ := numericValue(schema["minimum"])
		maximum, _ := numericValue(schema["maximum"])
		if schema["type"] != "integer" || minimum != float64(minResponseBudgetBytes) || maximum != float64(maxResponseBudgetBytes) {
			t.Errorf("%s max_bytes schema = %v", name, schema)
		}
	}

	refused := dispatchTool(t, handler, "create_selection", map[string]any{"name": "budget", "max_bytes": 8192})
	if !refused.IsError || !strings.Contains(refused.Text, "unknown argument max_bytes") {
		t.Errorf("a write tool with max_bytes answered %.200q, want an unknown-argument error", refused.Text)
	}
	below := dispatchTool(t, handler, "get_case_info", map[string]any{"max_bytes": 100})
	if !below.IsError || !strings.Contains(below.Text, "max_bytes must be between 4096 and 262144") {
		t.Errorf("max_bytes 100 answered %.200q, want the range error", below.Text)
	}
}

// A page over the budget ends early and says so; its paging fields are those
// of the shorter page, so following next_offset reads every event once.
func TestPagedReplyIsCutToMaxBytesAndContinuesAtNextOffset(t *testing.T) {
	handler := newEventGoldenHandler(t)
	complete := decodeBudgetReply(t, dispatchTool(t, handler, "search_events", map[string]any{"include_untimed": true}))
	if len(complete.Events) < 10 || complete.ResponseBudget != nil {
		t.Fatalf("fixture: %d events, response_budget %v", len(complete.Events), complete.ResponseBudget)
	}
	wantIDs := make([]string, len(complete.Events))
	for index, event := range complete.Events {
		wantIDs[index] = event.EventID
	}

	var gotIDs []string
	offset, pages := 0, 0
	for {
		result := dispatchTool(t, handler, "search_events", map[string]any{"include_untimed": true, "max_bytes": 4096, "offset": offset})
		if len(result.Text) > 4096 {
			t.Fatalf("page at offset %d is %d bytes, want at most 4096", offset, len(result.Text))
		}
		page := decodeBudgetReply(t, result)
		for _, event := range page.Events {
			gotIDs = append(gotIDs, event.EventID)
		}
		if page.Count == nil || *page.Count != len(page.Events) {
			t.Fatalf("page at offset %d: count %v for %d events", offset, page.Count, len(page.Events))
		}
		pages++
		if !page.HasMore {
			break
		}
		note := page.ResponseBudget
		if note == nil || len(note.Cut) != 1 {
			t.Fatalf("page at offset %d has more but response_budget = %+v", offset, note)
		}
		cut := note.Cut[0]
		if note.MaxBytes != 4096 || cut.Field != "events" || cut.Unit != budgetUnitEntries || cut.Returned != len(page.Events) || cut.Available <= cut.Returned {
			t.Fatalf("page at offset %d: response_budget = %+v for %d events", offset, note, len(page.Events))
		}
		if page.NextOffset == nil || *page.NextOffset != offset+len(page.Events) {
			t.Fatalf("page at offset %d with %d events: next_offset = %v", offset, len(page.Events), page.NextOffset)
		}
		offset = *page.NextOffset
		if pages > len(wantIDs) {
			t.Fatal("paging does not end")
		}
	}
	if pages < 2 {
		t.Fatalf("the fixture fits one page of 4096 bytes; the test needs a cut page")
	}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Errorf("events read through cut pages = %v, want %v", gotIDs, wantIDs)
	}
}

// on_overflow: reject answers a small error that names the arguments that make
// the reply smaller, instead of a partial reply.
func TestOnOverflowRejectAnswersASmallErrorWithAHint(t *testing.T) {
	handler := newEventGoldenHandler(t)
	result := dispatchTool(t, handler, "search_events", map[string]any{"max_bytes": 4096, "on_overflow": "reject"})
	if !result.IsError {
		t.Fatalf("reject answered a result: %.200q", result.Text)
	}
	if len(result.Text) > 1024 {
		t.Errorf("the refusal is %d bytes, want a small error", len(result.Text))
	}
	var refusal struct {
		Error         string `json:"error"`
		Tool          string `json:"tool"`
		ResponseBytes int    `json:"response_bytes"`
		MaxBytes      int    `json:"max_bytes"`
		Hint          string `json:"hint"`
	}
	if err := json.Unmarshal([]byte(result.Text), &refusal); err != nil {
		t.Fatal(err)
	}
	if refusal.Error != "Reply exceeds max_bytes" || refusal.Tool != "search_events" || refusal.MaxBytes != 4096 || refusal.ResponseBytes <= 4096 {
		t.Errorf("refusal = %+v", refusal)
	}
	for _, argument := range []string{"limit", "detail", "query"} {
		if !strings.Contains(refusal.Hint, argument) {
			t.Errorf("hint %q does not name %s", refusal.Hint, argument)
		}
	}
}

// A reply that fits its budget is the reply without one: no note, no change.
func TestReplyWithinMaxBytesIsUnchanged(t *testing.T) {
	handler := newEventGoldenHandler(t)
	for _, call := range []struct {
		tool      string
		arguments map[string]any
	}{
		{"search_events", map[string]any{"limit": 2}},
		{"get_events_around_time", map[string]any{"event_id": eventGoldenEventID(0), "limit": 2}},
		{"get_event", map[string]any{"event_id": eventGoldenEventID(0)}},
		{"get_case_info", map[string]any{}},
	} {
		plain := dispatchTool(t, handler, call.tool, call.arguments)
		budgeted := dispatchTool(t, handler, call.tool, withArguments(call.arguments, map[string]any{"max_bytes": maxResponseBudgetBytes}))
		if plain.IsError || plain.Text != budgeted.Text {
			t.Errorf("%s within its budget differs from the reply without one:\n%.300s\n%.300s", call.tool, budgeted.Text, plain.Text)
		}
	}
}

// detail: compact keeps what identifies and assesses an event and the
// analyst's work on it, and leaves out the scan and source metadata.
func TestCompactEventsLeaveOutScanAndSourceMetadata(t *testing.T) {
	handler := newEventGoldenHandler(t)
	arguments := map[string]any{"include_untimed": true}
	full := dispatchTool(t, handler, "search_events", arguments)
	compact := dispatchTool(t, handler, "search_events", withArguments(arguments, map[string]any{"detail": "compact"}))
	if compact.IsError || len(compact.Text)*2 > len(full.Text) {
		t.Fatalf("compact reply is %d bytes, the full one %d; want at most half", len(compact.Text), len(full.Text))
	}
	decode := func(text string) []map[string]any {
		var reply struct {
			Events []map[string]any `json:"events"`
		}
		if err := json.Unmarshal([]byte(text), &reply); err != nil {
			t.Fatal(err)
		}
		return reply.Events
	}
	fullEvents, compactEvents := decode(full.Text), decode(compact.Text)
	if len(fullEvents) != len(compactEvents) {
		t.Fatalf("compact lists %d events, full %d", len(compactEvents), len(fullEvents))
	}
	kept := []string{"event_id", "object_id", "ts", "ts_precision", "time_kind", "object_type", "title", "entity", "score", "hostname", "level", "module", "bookmarked", "comment_count", "case_disposition"}
	for index, event := range compactEvents {
		for key := range event {
			if key == "tags" {
				continue
			}
			if !slices.Contains(kept, key) {
				t.Errorf("compact event %d carries %s", index, key)
			} else if !reflect.DeepEqual(event[key], fullEvents[index][key]) {
				t.Errorf("compact event %d: %s = %v, full %v", index, key, event[key], fullEvents[index][key])
			}
		}
		fullTags, _ := fullEvents[index]["tags"].([]any)
		compactTags, _ := event["tags"].([]any)
		if len(fullTags) != len(compactTags) {
			t.Errorf("compact event %d has %d tags, full %d", index, len(compactTags), len(fullTags))
		}
		for _, tag := range compactTags {
			fields, _ := tag.(map[string]any)
			if fields["name"] == nil || fields["category"] == nil || fields["provenance"] != nil {
				t.Errorf("compact event %d tag = %v, want name and category only", index, fields)
			}
		}
	}

	long := compactEventResponse(EventResponse{Title: strings.Repeat("T", 2000), Entity: strings.Repeat("E", 2000)})
	if len(long.Title) != maxPopulationDisplayStringBytes || len(long.Entity) != maxPopulationDisplayStringBytes || !strings.Contains(long.Title, "bytes=2000]") {
		t.Errorf("compact title is %d bytes and entity %d, want %d with the truncation marker", len(long.Title), len(long.Entity), maxPopulationDisplayStringBytes)
	}
}

// A neighborhood is selected for its limit, so a reply over the budget is the
// tool's own reply to a lower limit, not a list with its end cut off.
func TestNeighborhoodOverMaxBytesIsTheReplyToALowerLimit(t *testing.T) {
	handler := newEventGoldenHandler(t)
	for _, test := range []struct {
		tool      string
		arguments map[string]any
		countKey  string
	}{
		{"get_events_around_time", map[string]any{"event_id": eventGoldenEventID(0), "window_minutes": 600}, "count"},
		{"find_related_events", map[string]any{"event_id": eventGoldenEventID(0), "time_window_minutes": 600}, "total_related"},
		{"get_log_line_neighborhood", map[string]any{"event_id": eventGoldenEventID(19), "radius": 10}, "count"},
	} {
		t.Run(test.tool, func(t *testing.T) {
			complete := dispatchTool(t, handler, test.tool, test.arguments)
			if complete.IsError || len(complete.Text) <= 4096 {
				t.Fatalf("fixture: the complete reply is %d bytes (%.200q); the test needs one over 4096", len(complete.Text), complete.Text)
			}
			result := dispatchTool(t, handler, test.tool, withArguments(test.arguments, map[string]any{"max_bytes": 4096}))
			if result.IsError || len(result.Text) > 4096 {
				t.Fatalf("budgeted reply: error %t, %d bytes: %.300q", result.IsError, len(result.Text), result.Text)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(result.Text), &fields); err != nil {
				t.Fatal(err)
			}
			var note responseBudgetNote
			if err := json.Unmarshal(fields["response_budget"], &note); err != nil || len(note.Cut) != 1 {
				t.Fatalf("response_budget = %s (%v)", fields["response_budget"], err)
			}
			cut := note.Cut[0]
			if cut.Field != "limit" || cut.Returned < 1 || cut.Returned >= cut.Available {
				t.Fatalf("cut = %+v", cut)
			}
			lower := dispatchTool(t, handler, test.tool, withArguments(test.arguments, map[string]any{"limit": cut.Returned}))
			var want map[string]json.RawMessage
			if err := json.Unmarshal([]byte(lower.Text), &want); err != nil {
				t.Fatal(err)
			}
			delete(fields, "response_budget")
			if !reflect.DeepEqual(fields, want) {
				t.Errorf("the budgeted reply is not the reply to limit %d:\n%.400s\n%.400s", cut.Returned, result.Text, lower.Text)
			}
		})
	}
}

// get_event within a budget keeps every field and cuts the raw ones; each cut
// field still ends with the length and SHA-256 of the complete field.
func TestGetEventCutsRawFieldsToMaxBytes(t *testing.T) {
	const contentBytes = 300 * 1024
	handler := newContractHandlerFromContent(t, largeAuditTrailLine("huge.bin", contentBytes)+"\n", "")
	eventID := eventIDForObject(t, handler, `file:C:\Temp\huge.bin`)
	complete, err := handler.query.GetEventDetail(eventID)
	if err != nil {
		t.Fatal(err)
	}

	result := dispatchTool(t, handler, "get_event", map[string]any{"event_id": eventID, "max_bytes": 8192})
	if result.IsError || len(result.Text) > 8192 {
		t.Fatalf("get_event with max_bytes 8192: error %t, %d bytes: %.300q", result.IsError, len(result.Text), result.Text)
	}
	if len(result.Text) < 4096 {
		t.Errorf("the reply uses %d of 8192 bytes; the raw fields were cut further than the budget asks", len(result.Text))
	}
	var reply struct {
		EventID        string              `json:"event_id"`
		RawObject      string              `json:"raw_object"`
		RawRecord      string              `json:"raw_record"`
		ResponseBudget *responseBudgetNote `json:"response_budget"`
	}
	if err := json.Unmarshal([]byte(result.Text), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.EventID != eventID || reply.ResponseBudget == nil {
		t.Fatalf("reply = %.300q", result.Text)
	}
	cuts := map[string]responseBudgetCut{}
	for _, cut := range reply.ResponseBudget.Cut {
		cuts[cut.Field] = cut
	}
	for name, field := range map[string][2]string{"raw_object": {reply.RawObject, complete.RawObject}, "raw_record": {reply.RawRecord, complete.RawRecord}} {
		marker := fmt.Sprintf("...[truncated sha256=%x bytes=%d]", sha256.Sum256([]byte(field[1])), len(field[1]))
		if !strings.HasSuffix(field[0], marker) || !strings.HasPrefix(field[1], strings.TrimSuffix(field[0], marker)) {
			t.Errorf("%s does not end with the marker of the complete field: %.120q", name, field[0][max(0, len(field[0])-120):])
		}
		if cut := cuts[name]; cut.Unit != budgetUnitBytes || cut.Returned != len(field[0]) || cut.Available != len(field[1]) {
			t.Errorf("cut of %s = %+v, want %d of %d bytes", name, cut, len(field[0]), len(field[1]))
		}
	}

	refused := dispatchTool(t, handler, "get_event", map[string]any{"event_id": eventID, "max_bytes": 8192, "on_overflow": "reject"})
	if !refused.IsError || !strings.Contains(refused.Text, "max_raw_bytes") {
		t.Errorf("reject answered %.300q, want an error that names max_raw_bytes", refused.Text)
	}
}

// get_events_by_ids within a budget returns the first events and names the
// rest, so asking for those again reads every event.
func TestGetEventsByIDsReturnsFewerEventsAndNamesTheRest(t *testing.T) {
	handler := newEventGoldenHandler(t)
	requested := make([]string, 0, 22)
	for index := range 22 {
		requested = append(requested, eventGoldenEventID(index))
	}
	var got []string
	remaining := requested
	for calls := 0; len(remaining) > 0; calls++ {
		if calls > len(requested) {
			t.Fatal("not_returned does not shrink")
		}
		result := dispatchTool(t, handler, "get_events_by_ids", map[string]any{"event_ids": remaining, "max_bytes": 4096})
		if len(result.Text) > 4096 {
			t.Fatalf("reply is %d bytes, want at most 4096", len(result.Text))
		}
		reply := decodeBudgetReply(t, result)
		if len(reply.Events) == 0 {
			t.Fatalf("no events returned for %d IDs: %.300q", len(remaining), result.Text)
		}
		for _, event := range reply.Events {
			got = append(got, event.EventID)
		}
		if want := remaining[len(reply.Events):]; !slices.Equal(reply.NotReturned, want) && len(want)+len(reply.NotReturned) > 0 {
			t.Fatalf("not_returned = %v, want %v", reply.NotReturned, want)
		}
		if len(reply.NotReturned) > 0 {
			note := reply.ResponseBudget
			if note == nil || len(note.Cut) == 0 || note.Cut[0].Field != "events" || note.Cut[0].Returned != len(reply.Events) || note.Cut[0].Available != len(remaining) {
				t.Fatalf("response_budget = %+v for %d of %d events", note, len(reply.Events), len(remaining))
			}
		}
		remaining = reply.NotReturned
	}
	if !slices.Equal(got, requested) {
		t.Errorf("events read = %v, want %v", got, requested)
	}
}

// get_case_info is the first call of an investigation, so it answers within
// the smallest budget too: its growing lists are cut further, the secondary
// count maps go, and the totals stay.
func TestGetCaseInfoFitsMaxBytesAndKeepsTheTotals(t *testing.T) {
	const scans = 5000
	handler := newContractHandler(t)
	writeManyScanCaseMeta(t, handler, scans)
	complete := dispatchTool(t, handler, "get_case_info", nil)
	if complete.IsError || len(complete.Text) <= 8192 {
		t.Fatalf("fixture: get_case_info is %d bytes; the test needs more than 8192", len(complete.Text))
	}
	result := dispatchTool(t, handler, "get_case_info", map[string]any{"max_bytes": 8192})
	if result.IsError || len(result.Text) > 8192 {
		t.Fatalf("get_case_info with max_bytes 8192: error %t, %d bytes: %.300q", result.IsError, len(result.Text), result.Text)
	}
	var info struct {
		caseInfoForBoundsTest
		TimelineRows   int64               `json:"timeline_rows"`
		ResponseBudget *responseBudgetNote `json:"response_budget"`
	}
	if err := json.Unmarshal([]byte(result.Text), &info); err != nil {
		t.Fatal(err)
	}
	bounds := info.ListBounds
	if bounds == nil || info.ResponseBudget == nil || info.TimelineRows == 0 {
		t.Fatalf("reply = %.400q", result.Text)
	}
	if !bounds.Truncated || bounds.Hostnames.Total != scans || bounds.IngestionScans.Total != scans || bounds.SourceFiles.Total != scans {
		t.Errorf("list_bounds = %+v, want the totals of %d scans", *bounds, scans)
	}
	// The scans and sources are cut before the files, and the hostnames last.
	if bounds.Hostnames.Returned != len(info.Hostnames) || bounds.IngestionScans.Returned != len(info.Ingestion.Scans) ||
		bounds.IngestionScans.Returned >= maxCaseInfoScans || bounds.SourceFiles.Returned > bounds.Hostnames.Returned {
		t.Errorf("%d hostnames and %d scans listed, list_bounds %+v", len(info.Hostnames), len(info.Ingestion.Scans), *bounds)
	}
	cuts := map[string]responseBudgetCut{}
	for _, cut := range info.ResponseBudget.Cut {
		cuts[cut.Field] = cut
	}
	if cut := cuts["ingestion.scans"]; cut.Available != scans || cut.Returned != bounds.IngestionScans.Returned {
		t.Errorf("cut of ingestion.scans = %+v, list_bounds %+v", cut, bounds.IngestionScans)
	}
	if !strings.Contains(info.SourceFile, " more") && !strings.Contains(info.SourceFile, "source files") {
		t.Errorf("source_file = %.120q, want a summary of the files it leaves out", info.SourceFile)
	}

	smallest := dispatchTool(t, handler, "get_case_info", map[string]any{"max_bytes": minResponseBudgetBytes})
	if smallest.IsError || len(smallest.Text) > minResponseBudgetBytes {
		t.Fatalf("get_case_info with max_bytes %d: error %t, %d bytes: %.300q", minResponseBudgetBytes, smallest.IsError, len(smallest.Text), smallest.Text)
	}
	var least struct {
		caseInfoForBoundsTest
		TimelineRows     int64            `json:"timeline_rows"`
		ObjectTypeCounts map[string]int64 `json:"object_type_counts"`
	}
	if err := json.Unmarshal([]byte(smallest.Text), &least); err != nil {
		t.Fatal(err)
	}
	if least.ListBounds == nil || least.ListBounds.Hostnames.Total != scans || least.TimelineRows == 0 || len(least.ObjectTypeCounts) == 0 {
		t.Errorf("the smallest reply lost a total or the counts: %.400q", smallest.Text)
	}
}

// The population tools publish an output schema. A reply cut to its budget
// still conforms to it, as text and as structured content, and keeps every
// count, cohort and warning.
func TestPopulationRepliesFitMaxBytesAndKeepCountsAndSchema(t *testing.T) {
	handler := newPopulationGoldenHandler(t)
	for _, test := range []struct {
		tool      string
		arguments map[string]any
		cutFields []string
		kept      []string
	}{
		{"get_event_statistics", map[string]any{"condition": map[string]any{"query": "tool"}, "distribution_limit": 20, "sample_limit": 20},
			[]string{"distributions[].dominant_values"}, []string{"matches", "cohorts", "condition", "unattributed", "population_context", "warnings", "count_bases", "selector"}},
		{"get_host", map[string]any{"hostname": "host-a", "min_score": 0},
			[]string{"important_findings"}, []string{"counts", "cohorts", "scans", "unattributed", "population_context", "warnings", "count_bases"}},
		{"list_scans", map[string]any{}, []string{"scans"}, []string{"summary", "total", "population_context", "warnings", "count_bases"}},
	} {
		t.Run(test.tool, func(t *testing.T) {
			complete := dispatchTool(t, handler, test.tool, test.arguments)
			if complete.IsError {
				t.Fatalf("fixture: %.300q", complete.Text)
			}
			maxBytes := max(minResponseBudgetBytes, len(complete.Text)*3/4)
			if len(complete.Text) <= maxBytes {
				t.Fatalf("fixture: the complete reply is %d bytes; the test needs more than %d", len(complete.Text), maxBytes)
			}
			arguments := withArguments(test.arguments, map[string]any{"max_bytes": maxBytes})
			result := dispatchTool(t, handler, test.tool, arguments)
			if result.IsError || len(result.Text) > maxBytes {
				t.Fatalf("budgeted reply: error %t, %d bytes of %d: %.300q", result.IsError, len(result.Text), maxBytes, result.Text)
			}
			var got, want map[string]json.RawMessage
			if err := json.Unmarshal([]byte(result.Text), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(complete.Text), &want); err != nil {
				t.Fatal(err)
			}
			for _, field := range test.kept {
				var gotValue, wantValue any
				_ = json.Unmarshal(got[field], &gotValue)
				_ = json.Unmarshal(want[field], &wantValue)
				if gotValue == nil || !reflect.DeepEqual(gotValue, wantValue) {
					t.Errorf("%s changed under the budget:\n%.300s\n%.300s", field, got[field], want[field])
				}
			}
			var note responseBudgetNote
			if err := json.Unmarshal(got["response_budget"], &note); err != nil {
				t.Fatalf("response_budget = %s (%v)", got["response_budget"], err)
			}
			cut := map[string]bool{}
			for _, entry := range note.Cut {
				cut[entry.Field] = entry.Returned < entry.Available
			}
			for _, field := range test.cutFields {
				if !cut[field] {
					t.Errorf("response_budget %+v does not report a cut of %s", note, field)
				}
			}

			structured := callForStructuredContent(t, handler, test.tool, arguments)
			violations := outputSchemaViolations("$", publishedOutputSchema(t, handler, test.tool), structured)
			sort.Strings(violations)
			for _, violation := range violations {
				t.Error(violation)
			}
		})
	}
}

// A tool with nothing to cut refuses a reply over the budget and names what
// makes it smaller or, where no argument does, the tool that pages through the
// same information.
func TestToolWithoutACutRefusesAReplyOverMaxBytes(t *testing.T) {
	base := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	events := make([]timeline.Event, 0, 400)
	for index := range 400 {
		events = append(events, timeline.Event{
			EventID: fmt.Sprintf("%016x", 0x9000+index), ObjectID: fmt.Sprintf("file:%d", index), Ts: base.Add(time.Duration(index) * time.Hour),
			TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file", Title: "a.exe", Entity: `C:\a.exe`,
			RawObject: `{"type":"file"}`, RawReasons: `[]`, RawReferences: `null`, RawRecord: `{}`,
			Hostname: fmt.Sprintf("WORKSTATION-%05d", index), ScanID: "scan-1", RecordKind: "assessment", SourceFile: "hosts.jsonl", SourceLine: int64(index + 1),
		})
	}
	handler := newCountOrderHandler(t, events)
	for _, test := range []struct {
		tool      string
		arguments map[string]any
		hint      string
	}{
		{"get_hostname_counts", map[string]any{}, "list_scans pages"},
		{"get_time_buckets", map[string]any{"bucket": "hour"}, "bucket"},
	} {
		complete := dispatchTool(t, handler, test.tool, test.arguments)
		if complete.IsError || len(complete.Text) <= minResponseBudgetBytes {
			t.Fatalf("fixture: %s is %d bytes, not over %d: %.200q", test.tool, len(complete.Text), minResponseBudgetBytes, complete.Text)
		}
		result := dispatchTool(t, handler, test.tool, withArguments(test.arguments, map[string]any{"max_bytes": minResponseBudgetBytes}))
		if !result.IsError || !strings.Contains(result.Text, "Reply exceeds max_bytes") || !strings.Contains(result.Text, test.hint) {
			t.Errorf("%s over its budget answered %.300q, want a refusal with the hint %q", test.tool, result.Text, test.hint)
		}
		if len(result.Text) > 1024 {
			t.Errorf("the refusal of %s is %d bytes, want a small error", test.tool, len(result.Text))
		}
	}
}
