package mcp

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// These tests pin the output of tools that had no coverage before their
// storage access and lease scope were reworked, so that rework can be reviewed
// as behavior-preserving. They dispatch through HandleMessage like every
// transport does.

func TestReadToolOutputs(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	const hour = "2026-01-08T14:00:00Z"

	tests := []struct {
		tool string
		args map[string]any
		want map[string]any
	}{
		{"get_object_type_counts", nil, map[string]any{"total_types": 2.0, "count_basis": "timeline_rows"}},
		{"get_time_kind_counts", nil, map[string]any{"total_kinds": 2.0, "count_basis": "timeline_rows"}},
		{"get_hostname_counts", nil, map[string]any{
			"total_hostnames": 2.0,
			"hostname_counts": map[string]any{"(unknown)": 1.0, "HOST1": 1.0},
		}},
		{"get_time_buckets", map[string]any{"bucket": "hour"}, map[string]any{
			"bucket_size": "hour", "total_buckets": 1.0,
			"buckets": []any{map[string]any{"bucket": hour, "count": 2.0, "max_score": 80.0}},
		}},
		{"get_time_buckets", map[string]any{"bucket": "hour", "object_type": "file"}, map[string]any{
			"total_buckets": 1.0,
			"buckets":       []any{map[string]any{"bucket": hour, "count": 1.0, "max_score": 80.0}},
		}},
		{"get_buckets_by_type", map[string]any{"bucket": "hour"}, map[string]any{
			"total_buckets": 1.0,
			"buckets": []any{map[string]any{
				"bucket": hour, "total": 2.0, "max_score": 80.0,
				"type_counts": map[string]any{"file": 1.0, "FileCheck": 1.0},
			}},
		}},
		{"get_buckets_by_score", map[string]any{"bucket": "hour"}, map[string]any{
			"total_buckets": 1.0,
			"buckets":       []any{map[string]any{"bucket": hour, "count": 2.0, "max_score": 80.0, "sum_score": 122.0}},
		}},
		{"get_filtered_counts", map[string]any{"from": "2026-01-08T14:05:30Z", "to": "2026-01-08T15:00:00Z"}, map[string]any{
			"count_basis":  "timeline_rows",
			"object_types": map[string]any{"FileCheck": 1.0},
			"time_kinds":   map[string]any{"LOGGED": 1.0},
		}},
		{"summarize_time_range", map[string]any{"from": "2026-01-08T00:00:00Z", "to": "2026-01-09T00:00:00Z"}, map[string]any{
			"total_events": 2.0, "high_score_count": 1.0,
			"object_types":       map[string]any{"file": 1.0, "FileCheck": 1.0},
			"time_kinds":         map[string]any{"MODIFIED": 1.0, "LOGGED": 1.0},
			"high_score_events":  []any{map[string]any{"event_id": fileID, "score": 80.0}},
			"peak_activity":      map[string]any{"bucket": hour, "count": 2.0},
			"population_context": map[string]any{"data_version": 1.0},
		}},
		{"get_events_by_ids", map[string]any{"event_ids": []any{fileID, "ffffffffffffffff"}}, map[string]any{
			"count":     1.0,
			"events":    []any{map[string]any{"event_id": fileID, "title": "evil.exe", "score": 80.0}},
			"not_found": []any{"ffffffffffffffff"},
		}},
		{"get_file_activity", map[string]any{"query": "evil"}, map[string]any{
			"count": 1.0, "object_types": []any{"file"},
			"events": []any{map[string]any{"event_id": fileID}},
		}},
		{"get_process_activity", nil, map[string]any{"count": 0.0, "has_more": false}},
	}
	for _, test := range tests {
		t.Run(fmt.Sprintf("%s_%v", test.tool, test.args), func(t *testing.T) {
			result := dispatchTool(t, handler, test.tool, test.args)
			if result.IsError || result.RPCError != "" {
				t.Fatalf("%s failed: %#v", test.tool, result)
			}
			assertJSONSubset(t, test.tool, decodeJSONObject(t, result.Text), test.want)
		})
	}

	// Compare the two count lists by name; TestCountToolsListTiesInNameOrder
	// checks their order.
	for tool, want := range map[string]map[string]float64{
		"get_object_type_counts": {"file": 1, "FileCheck": 1},
		"get_time_kind_counts":   {"MODIFIED": 1, "LOGGED": 1},
	} {
		decoded := decodeJSONObject(t, dispatchTool(t, handler, tool, nil).Text)
		got := map[string]float64{}
		for _, row := range decoded["counts"].([]any) {
			fields := row.(map[string]any)
			for key, value := range fields {
				if key != "count" {
					got[value.(string)] = fields["count"].(float64)
				}
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s counts = %v, want %v", tool, got, want)
		}
	}
}

func TestAnnotationToolWorkflow(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	events, err := handler.query.GetEvents(storage.EventsFilter{IncludeUntimed: true, Limit: 10})
	if err != nil || len(events.Events) != 2 {
		t.Fatalf("fixture events = %#v, err = %v; want two", events, err)
	}
	otherID := events.Events[0].EventID
	if otherID == fileID {
		otherID = events.Events[1].EventID
	}

	call := func(tool string, arguments map[string]any, want map[string]any) map[string]any {
		t.Helper()
		result := dispatchTool(t, handler, tool, arguments)
		if result.IsError || result.RPCError != "" {
			t.Fatalf("%s %v failed: %#v", tool, arguments, result)
		}
		decoded := decodeJSONObject(t, result.Text)
		assertJSONSubset(t, tool, decoded, want)
		return decoded
	}

	// Tags.
	call("add_tag", map[string]any{"event_id": fileID, "tag": "suspicious"}, map[string]any{"success": true, "category": "agent"})
	call("add_tag", map[string]any{"event_id": fileID, "tag": "ioc"}, map[string]any{"success": true})
	call("list_tags", nil, map[string]any{"total_tags": 2.0})
	if tags := call("get_event_tags", map[string]any{"event_id": fileID}, nil)["tags"].([]any); len(tags) != 2 {
		t.Fatalf("get_event_tags = %#v, want two tags", tags)
	}
	call("get_events_by_tags", map[string]any{"tags": []any{"suspicious"}}, map[string]any{
		"count": 1.0, "total_matches": 1.0, "events": []any{map[string]any{"event_id": fileID}},
	})
	call("remove_tag", map[string]any{"event_id": fileID, "tag": "ioc"}, map[string]any{"success": true})
	call("list_tags", nil, map[string]any{"total_tags": 1.0})
	call("bulk_add_tag", map[string]any{"event_ids": []any{fileID, otherID}, "tag": "batch"}, map[string]any{"success_count": 2.0, "total": 2.0})
	call("list_tags", nil, map[string]any{"total_tags": 2.0})

	// Comments.
	call("add_comment", map[string]any{"event_id": fileID, "comment": "checked by the agent"}, map[string]any{"success": true})
	call("get_event_comments", map[string]any{"event_id": fileID}, map[string]any{
		"count": 1.0, "comments": []any{map[string]any{"comment": "checked by the agent", "category": "agent"}},
	})

	// Bookmarks.
	call("set_bookmark", map[string]any{"event_id": fileID, "label": "watch"}, map[string]any{"success": true})
	call("list_bookmarks", nil, map[string]any{"count": 1.0, "event_ids": []any{fileID}})
	call("get_bookmarked_events", nil, map[string]any{
		"count": 1.0, "total_bookmarks": 1.0, "events": []any{map[string]any{"event_id": fileID}},
	})
	call("remove_bookmark", map[string]any{"event_id": fileID}, map[string]any{"success": true})
	call("list_bookmarks", nil, map[string]any{"count": 0.0})

	// Selections.
	selection := call("create_selection", map[string]any{"name": "focus"}, map[string]any{"success": true})["selection_id"]
	call("list_selections", nil, map[string]any{"count": 1.0})
	call("add_to_selection", map[string]any{"selection_id": selection, "event_id": fileID}, map[string]any{"success": true})
	call("bulk_add_to_selection", map[string]any{"selection_id": selection, "event_ids": []any{otherID}}, map[string]any{"success_count": 1.0, "total": 1.0})
	call("get_selection_events", map[string]any{"selection_id": selection}, map[string]any{"count": 2.0})
	call("remove_from_selection", map[string]any{"selection_id": selection, "event_id": fileID}, map[string]any{"success": true})
	call("get_selection_events", map[string]any{"selection_id": selection}, map[string]any{"count": 1.0, "event_ids": []any{otherID}})

	// Exclusion filters.
	filter := call("add_exclusion_filter", map[string]any{"pattern": "*.tmp"}, map[string]any{"success": true, "filter_type": "entity"})["id"]
	call("list_exclusion_filters", nil, map[string]any{"count": 1.0, "filters": []any{map[string]any{"pattern": "*.tmp"}}})
	call("remove_exclusion_filter", map[string]any{"id": filter}, map[string]any{"success": true})
	call("list_exclusion_filters", nil, map[string]any{"count": 0.0})
}

func TestToolResultsCarryCaseActivationAndDataVersion(t *testing.T) {
	handler := newContractHandler(t)
	activation := map[string]any{"thor_lens_case_activation_id": handler.caseActivationID}

	// A tool that reads evidence is pinned to one data generation and reports it.
	leased := dispatchTool(t, handler, "get_hostname_counts", nil)
	if leased.IsError || leased.RPCError != "" {
		t.Fatalf("get_hostname_counts failed: %#v", leased)
	}
	assertJSONSubset(t, "get_hostname_counts _meta", leased.Meta, map[string]any{
		"thor_lens_case_activation_id": handler.caseActivationID,
		"thor_lens_data_version":       1.0,
	})

	// An annotation-only tool reads no evidence, so it has no generation to
	// report, but it is still bound to the case activation.
	annotation := dispatchTool(t, handler, "list_tags", nil)
	if annotation.IsError || annotation.RPCError != "" {
		t.Fatalf("list_tags failed: %#v", annotation)
	}
	assertJSONSubset(t, "list_tags _meta", annotation.Meta, activation)
	if version, present := annotation.Meta["thor_lens_data_version"]; present {
		t.Fatalf("list_tags reported data version %v although it is not pinned to evidence", version)
	}
}

func decodeJSONObject(t *testing.T, text string) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		t.Fatalf("decode tool text %q: %v", text, err)
	}
	return decoded
}

// assertJSONSubset checks that every key in want exists in got with an equal
// value. Objects are compared as subsets and arrays element by element.
func assertJSONSubset(t *testing.T, path string, got, want any) {
	t.Helper()
	switch wanted := want.(type) {
	case nil:
	case map[string]any:
		gotObject, ok := got.(map[string]any)
		if !ok {
			t.Errorf("%s = %#v, want an object", path, got)
			return
		}
		for key, wantedChild := range wanted {
			gotChild, present := gotObject[key]
			if !present {
				t.Errorf("%s.%s is missing", path, key)
				continue
			}
			assertJSONSubset(t, path+"."+key, gotChild, wantedChild)
		}
	case []any:
		gotArray, ok := got.([]any)
		if !ok || len(gotArray) != len(wanted) {
			t.Errorf("%s = %#v, want %d elements", path, got, len(wanted))
			return
		}
		for index, wantedChild := range wanted {
			assertJSONSubset(t, fmt.Sprintf("%s[%d]", path, index), gotArray[index], wantedChild)
		}
	default:
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %#v, want %#v", path, got, want)
		}
	}
}
