package mcp

import (
	"reflect"
	"testing"
)

// eventListPage calls a tool that lists events and returns its result with
// the event IDs in place of the events.
func eventListPage(t *testing.T, handler *Handler, tool string, args map[string]any) map[string]any {
	t.Helper()
	result := dispatchTool(t, handler, tool, args)
	if result.IsError || result.RPCError != "" {
		t.Fatalf("%s %v failed: %s%s", tool, args, result.Text, result.RPCError)
	}
	decoded := decodeJSONObject(t, result.Text)
	listed, _ := decoded["events"].([]any)
	ids := make([]string, 0, len(listed))
	for _, event := range listed {
		ids = append(ids, event.(map[string]any)["event_id"].(string))
	}
	decoded["events"] = ids
	return decoded
}

// TestEventListsWithHasMorePageByOffset pins that the list tools whose reply
// says has_more also take the offset that reads the rest: following
// next_offset until has_more is false lists every event of the unpaged call,
// once and in the same order.
func TestEventListsWithHasMorePageByOffset(t *testing.T) {
	handler := newEventGoldenHandler(t)
	for _, test := range []struct {
		name string
		tool string
		args map[string]any
	}{
		{"tags", "get_events_by_tags", map[string]any{"tags": []any{"ioc", "reviewed"}}},
		{"tags without exclusions", "get_events_by_tags", map[string]any{"tags": []any{"ioc", "reviewed"}, "respect_exclusions": false}},
		{"file activity", "get_file_activity", map[string]any{}},
		{"process activity", "get_process_activity", map[string]any{"min_score": 1}},
		{"registry activity", "get_registry_activity", map[string]any{"query": "Run"}},
	} {
		t.Run(test.name, func(t *testing.T) { checkOffsetPaging(t, handler, test.tool, test.args) })
	}

	// A tag no event carries is an empty page, with has_more like any other.
	empty := eventListPage(t, handler, "get_events_by_tags", map[string]any{"tags": []any{"no-such-tag"}})
	assertJSONSubset(t, "get_events_by_tags no-such-tag", empty, map[string]any{
		"count": 0.0, "total_matches": 0.0, "has_more": false, "offset": 0.0, "limit": 100.0,
	})
}

// checkOffsetPaging lists the events of tool with args on one page, then
// pages through them two at a time by offset and past their end, and checks
// that the pages list the same events and, where the tool counts them, the
// same total.
func checkOffsetPaging(t *testing.T, handler *Handler, tool string, args map[string]any) {
	t.Helper()
	page := func(limit int, offset any) map[string]any {
		paged := map[string]any{"limit": limit, "offset": offset}
		for name, value := range args {
			paged[name] = value
		}
		return eventListPage(t, handler, tool, paged)
	}
	all := page(MaxLimit, nil) // offset: null is the default
	want, _ := all["events"].([]string)
	if all["has_more"] != false || len(want) < 3 {
		t.Fatalf("%s %v = %v, want at least three events on one page", tool, args, all)
	}
	total, counted := all["total_matches"]

	var got []string
	for offset, pages := 0, 0; ; pages++ {
		if pages > len(want) {
			t.Fatalf("%s %v: paging does not end; listed %v", tool, args, got)
		}
		reply := page(2, offset)
		assertJSONSubset(t, tool, reply, map[string]any{"offset": float64(offset), "limit": 2.0})
		if counted && reply["total_matches"] != total {
			t.Errorf("%s %v offset %d: total_matches = %v, want %v", tool, args, offset, reply["total_matches"], total)
		}
		events := reply["events"].([]string)
		got = append(got, events...)
		if reply["has_more"] != true {
			if next, present := reply["next_offset"]; present {
				t.Errorf("%s %v offset %d: next_offset %v without has_more", tool, args, offset, next)
			}
			break
		}
		if reply["next_offset"] != float64(offset+len(events)) {
			t.Fatalf("%s %v offset %d: next_offset = %v, want %d", tool, args, offset, reply["next_offset"], offset+len(events))
		}
		offset += len(events)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s %v paged by 2 = %v, want %v", tool, args, got, want)
	}

	past := page(2, len(want)+5)
	if events := past["events"].([]string); len(events) != 0 || past["has_more"] != false {
		t.Errorf("%s %v past the end = %v, want no events and has_more false", tool, args, past)
	}
	if counted && past["total_matches"] != total {
		t.Errorf("%s %v past the end: total_matches = %v, want %v", tool, args, past["total_matches"], total)
	}
}
