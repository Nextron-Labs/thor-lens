package mcp

import (
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// callAddTool calls a write tool that must not fail, checks its reply, and
// returns the reply's message.
func callAddTool(t *testing.T, handler *Handler, call string, tool string, args map[string]any, want map[string]any) string {
	t.Helper()
	result := dispatchTool(t, handler, tool, args)
	if result.IsError || result.RPCError != "" {
		t.Fatalf("%s: %s %v failed: %#v", call, tool, args, result)
	}
	reply := decodeJSONObject(t, result.Text)
	assertJSONSubset(t, call, reply, want)
	message, _ := reply["message"].(string)
	return message
}

// TestAddTagReportsWhetherItAdded pins that add_tag says whether the call
// added the tag, as add_to_selection does: a repeat, also by a run that
// records its claim on the tag again, leaves the tag as it was and must not
// answer "added".
func TestAddTagReportsWhetherItAdded(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	otherID := otherFixtureEvent(t, handler, fileID)
	if err := handler.annotations.AddTag(otherID, "reviewed", storage.AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}
	added := map[string]any{"success": true, "added": true, "status": "applied"}
	unchanged := map[string]any{"success": true, "added": false, "status": "unchanged"}

	for _, step := range []struct {
		call string
		args map[string]any
		want map[string]any
	}{
		{"first", map[string]any{"event_id": fileID, "tag": "reviewed"}, added},
		{"repeat", map[string]any{"event_id": fileID, "tag": "reviewed"}, unchanged},
		{"repeat with blanks", map[string]any{"event_id": fileID, "tag": " reviewed "}, unchanged},
		{"human category", map[string]any{"event_id": fileID, "tag": "reviewed", "category": "human"}, added},
		{"human category repeat", map[string]any{"event_id": fileID, "tag": "reviewed", "category": "human"}, unchanged},
		// An analyst's tag of the same name is not the agent's.
		{"beside an analyst's tag", map[string]any{"event_id": otherID, "tag": "reviewed"}, added},
		{"with provenance", map[string]any{"event_id": fileID, "tag": "linked", "run_id": "run-1", "scenario_id": "case-review"}, added},
		{"with provenance repeat", map[string]any{"event_id": fileID, "tag": "linked", "run_id": "run-1", "scenario_id": "case-review"}, unchanged},
		{"with provenance of another run", map[string]any{"event_id": fileID, "tag": "linked", "run_id": "run-2", "scenario_id": "case-review"}, unchanged},
	} {
		message := callAddTool(t, handler, "add_tag "+step.call, "add_tag", step.args, step.want)
		if step.want["added"] == false && strings.Contains(message, " added to event") {
			t.Errorf("add_tag %s: message %q claims the tag was added", step.call, message)
		}
	}

	tags, err := handler.annotations.GetTags(fileID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 3 {
		t.Fatalf("tags of %s = %#v, want reviewed (agent and human) and linked once each", fileID, tags)
	}
}

// TestSetBookmarkReportsWhatChanged pins that set_bookmark says whether the
// call added the bookmark, replaced its label, or changed nothing.
func TestSetBookmarkReportsWhatChanged(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	otherID := otherFixtureEvent(t, handler, fileID)
	if err := handler.annotations.SetBookmarkWithCategory(otherID, "analyst", storage.AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}
	added := map[string]any{"success": true, "added": true, "status": "applied"}
	relabeled := map[string]any{"success": true, "added": false, "status": "relabeled"}
	unchanged := map[string]any{"success": true, "added": false, "status": "unchanged"}

	for _, step := range []struct {
		call string
		args map[string]any
		want map[string]any
	}{
		{"first", map[string]any{"event_id": fileID, "label": "watch"}, added},
		{"repeat", map[string]any{"event_id": fileID, "label": "watch"}, unchanged},
		{"repeat with blanks", map[string]any{"event_id": fileID, "label": " watch "}, unchanged},
		{"new label", map[string]any{"event_id": fileID, "label": "lateral movement"}, relabeled},
		{"no label", map[string]any{"event_id": fileID}, relabeled},
		{"no label repeat", map[string]any{"event_id": fileID}, unchanged},
		// An analyst's bookmark is not the agent's.
		{"beside an analyst's bookmark", map[string]any{"event_id": otherID, "label": "analyst"}, added},
		{"with provenance", map[string]any{"event_id": otherID, "label": "analyst", "run_id": "run-1", "scenario_id": "case-review"}, unchanged},
		{"with provenance and a new label", map[string]any{"event_id": otherID, "label": "seed", "run_id": "run-1", "scenario_id": "case-review"}, relabeled},
		{"with provenance repeat", map[string]any{"event_id": otherID, "label": "seed", "run_id": "run-1", "scenario_id": "case-review"}, unchanged},
	} {
		message := callAddTool(t, handler, "set_bookmark "+step.call, "set_bookmark", step.args, step.want)
		if step.want["added"] == false && strings.HasSuffix(message, " bookmarked") {
			t.Errorf("set_bookmark %s: message %q claims the event was bookmarked", step.call, message)
		}
	}

	for eventID, want := range map[string]map[string]string{
		fileID:  {storage.AnnotationCategoryAgent: ""},
		otherID: {storage.AnnotationCategoryAgent: "seed", storage.AnnotationCategoryHuman: "analyst"},
	} {
		annotations, err := handler.annotations.GetEventAnnotations(eventID)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, bookmark := range annotations.Bookmarks {
			got[bookmark.Category] = bookmark.Label
		}
		if len(got) != len(want) || got[storage.AnnotationCategoryAgent] != want[storage.AnnotationCategoryAgent] || got[storage.AnnotationCategoryHuman] != want[storage.AnnotationCategoryHuman] {
			t.Errorf("bookmarks of %s = %v, want %v", eventID, got, want)
		}
	}
}
