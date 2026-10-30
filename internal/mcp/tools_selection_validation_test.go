package mcp

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// TestBulkAddToSelectionRejectsUnknownSelectionAndIDs pins that the selection
// tools check what they are given, as the HTTP API does: a selection_id that
// names no selection fails every selection tool, an event ID that matches no
// event is never stored, and bulk_add_to_selection reports the outcome of
// every ID.
func TestBulkAddToSelectionRejectsUnknownSelectionAndIDs(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	otherID := otherFixtureEvent(t, handler, fileID)
	selectionID, err := handler.annotations.CreateSelection("focus")
	if err != nil {
		t.Fatal(err)
	}
	const unknownSelection = 999
	const missingID = "0000000000000000" // well-formed, matches no event

	for _, call := range []toolCall{
		{"bulk_add_to_selection", map[string]any{"selection_id": unknownSelection, "event_ids": []any{fileID}}},
		{"add_to_selection", map[string]any{"selection_id": unknownSelection, "event_id": fileID}},
		{"get_selection_events", map[string]any{"selection_id": unknownSelection}},
		{"remove_from_selection", map[string]any{"selection_id": unknownSelection, "event_id": fileID}},
	} {
		if result := dispatchTool(t, handler, call.tool, call.args); !result.IsError || !strings.Contains(result.Text, "not found") {
			t.Errorf("%s with an unknown selection_id = %#v, want a not-found error", call.tool, result)
		}
	}

	for _, eventID := range []string{"totally-bogus-id", missingID} {
		if result := dispatchTool(t, handler, "add_to_selection", map[string]any{"selection_id": selectionID, "event_id": eventID}); !result.IsError {
			t.Errorf("add_to_selection of event %q succeeded: %s", eventID, result.Text)
		}
	}

	result := dispatchTool(t, handler, "bulk_add_to_selection", map[string]any{
		"selection_id": selectionID, "event_ids": []any{fileID, "totally-bogus-id", missingID, fileID},
	})
	if result.IsError || result.RPCError != "" {
		t.Fatalf("bulk_add_to_selection that added one event failed: %#v", result)
	}
	assertJSONSubset(t, "bulk_add_to_selection", decodeJSONObject(t, result.Text), map[string]any{
		"selection_id": float64(selectionID), "total": 3.0, "success_count": 1.0, "applied_count": 1.0,
		"results": []any{
			map[string]any{"event_id": fileID, "status": "applied"},
			map[string]any{"event_id": "totally-bogus-id", "status": "invalid"},
			map[string]any{"event_id": missingID, "status": "not_found"},
		},
		"invalid_ids": []any{"totally-bogus-id"}, "not_found_ids": []any{missingID}, "duplicate_ids": []any{fileID},
	})
	if result := dispatchTool(t, handler, "bulk_add_to_selection", map[string]any{
		"selection_id": selectionID, "event_ids": []any{missingID},
	}); !result.IsError {
		t.Errorf("bulk_add_to_selection that added no event succeeded: %s", result.Text)
	}

	for _, call := range []struct {
		eventID string
		want    map[string]any
	}{
		{fileID, map[string]any{"success": true, "added": false, "status": "unchanged"}},
		{otherID, map[string]any{"success": true, "added": true, "status": "applied"}},
	} {
		result := dispatchTool(t, handler, "add_to_selection", map[string]any{"selection_id": selectionID, "event_id": call.eventID})
		if result.IsError || result.RPCError != "" {
			t.Fatalf("add_to_selection of %s failed: %#v", call.eventID, result)
		}
		assertJSONSubset(t, "add_to_selection "+call.eventID, decodeJSONObject(t, result.Text), call.want)
	}

	stored, err := handler.annotations.GetSelectionEvents(selectionID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{fileID, otherID}
	sort.Strings(stored)
	sort.Strings(want)
	if !reflect.DeepEqual(stored, want) {
		t.Fatalf("selection events = %v, want %v", stored, want)
	}
}

// TestCreateSelectionNamesTheTakenSelection pins what create_selection answers
// for a name that is taken: a tool error that names the existing selection and
// its ID, which add_to_selection takes, not the store's constraint message.
func TestCreateSelectionNamesTheTakenSelection(t *testing.T) {
	handler := newContractHandler(t)
	existingID, err := handler.annotations.CreateSelection("focus")
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"focus", " focus "} {
		result := dispatchTool(t, handler, "create_selection", map[string]any{"name": name})
		if problem := jsonToolErrorProblem(handler, result); problem != "" {
			t.Fatalf("create_selection %q: %s", name, problem)
		}
		reply := decodeJSONObject(t, result.Text)
		assertJSONSubset(t, "create_selection "+name, reply, map[string]any{
			"error": "Failed to create selection", "selection_id": float64(existingID), "name": "focus",
		})
		details, _ := reply["details"].(string)
		if strings.Contains(strings.ToLower(result.Text), "constraint") || !strings.Contains(details, "focus") || !strings.Contains(details, "already exists") {
			t.Errorf("create_selection %q: details %q, want them to say that selection 'focus' already exists, without the store's constraint message", name, details)
		}
	}

	// A name that differs in case is another name.
	result := dispatchTool(t, handler, "create_selection", map[string]any{"name": "Focus"})
	if result.IsError || result.RPCError != "" {
		t.Fatalf("create_selection Focus failed: %#v", result)
	}
	selections, err := handler.annotations.ListSelections()
	if err != nil {
		t.Fatal(err)
	}
	if len(selections) != 2 {
		t.Fatalf("selections = %#v, want focus and Focus", selections)
	}
}
