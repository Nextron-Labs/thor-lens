package mcp

import (
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

var (
	removedReply   = map[string]any{"success": true, "removed": true, "status": "removed"}
	unchangedReply = map[string]any{"success": false, "removed": false, "status": "unchanged"}
)

// removeTool calls a remove tool that must not fail and checks its reply.
func removeTool(t *testing.T, handler *Handler, tool string, args map[string]any, want map[string]any) {
	t.Helper()
	result := dispatchTool(t, handler, tool, args)
	if result.IsError || result.RPCError != "" {
		t.Fatalf("%s %v failed: %#v", tool, args, result)
	}
	assertJSONSubset(t, tool, decodeJSONObject(t, result.Text), want)
}

// TestRemoveTagReportsNoOp pins that remove_tag says whether it removed
// anything. It removes only the agent copy of a tag, so for a tag only an
// analyst added it must not claim "Tag removed" while the tag stays.
func TestRemoveTagReportsNoOp(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	if err := handler.annotations.AddTag(fileID, "analyst-only", storage.AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.AddTag(fileID, "agent-tag", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}

	removeTool(t, handler, "remove_tag", map[string]any{"event_id": fileID, "tag": "analyst-only"}, unchangedReply)
	removeTool(t, handler, "remove_tag", map[string]any{"event_id": fileID, "tag": "agent-tag"}, removedReply)
	removeTool(t, handler, "remove_tag", map[string]any{"event_id": fileID, "tag": "agent-tag"}, unchangedReply)
	removeTool(t, handler, "remove_tag", map[string]any{"event_id": "0000000000000000", "tag": "agent-tag"}, unchangedReply)
	removeTool(t, handler, "remove_tag", map[string]any{"event_id": "totally-bogus", "tag": "agent-tag"}, unchangedReply)

	tags, err := handler.annotations.GetTags(fileID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 1 || tags[0].Name != "analyst-only" || tags[0].Category != storage.AnnotationCategoryHuman {
		t.Fatalf("tags of %s = %#v, want only the analyst's tag", fileID, tags)
	}
}

// TestRemoveToolsReportNoOp pins the same for the other remove tools: removing
// a bookmark, selection member, or exclusion filter that is not there reports
// that nothing changed.
func TestRemoveToolsReportNoOp(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	otherID := otherFixtureEvent(t, handler, fileID)

	// Bookmarks: an analyst's bookmark is not the agent's to remove.
	if err := handler.annotations.SetBookmarkWithCategory(otherID, "", storage.AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.SetBookmarkWithCategory(fileID, "", storage.AnnotationCategoryAgent); err != nil {
		t.Fatal(err)
	}
	removeTool(t, handler, "remove_bookmark", map[string]any{"event_id": otherID}, unchangedReply)
	removeTool(t, handler, "remove_bookmark", map[string]any{"event_id": fileID}, removedReply)
	removeTool(t, handler, "remove_bookmark", map[string]any{"event_id": fileID}, unchangedReply)
	if annotations, err := handler.annotations.GetEventAnnotations(otherID); err != nil || len(annotations.Bookmarks) != 1 {
		t.Fatalf("annotations of %s = %#v, err = %v; want the analyst bookmark kept", otherID, annotations, err)
	}

	// Selections. Older versions stored any string as a member; removing such
	// a member must stay possible.
	selectionID, err := handler.annotations.CreateSelection("focus")
	if err != nil {
		t.Fatal(err)
	}
	for _, eventID := range []string{fileID, "totally-bogus-id"} {
		if err := handler.annotations.AddToSelection(selectionID, eventID); err != nil {
			t.Fatal(err)
		}
	}
	removeTool(t, handler, "remove_from_selection", map[string]any{"selection_id": selectionID, "event_id": otherID}, unchangedReply)
	removeTool(t, handler, "remove_from_selection", map[string]any{"selection_id": selectionID, "event_id": fileID}, removedReply)
	removeTool(t, handler, "remove_from_selection", map[string]any{"selection_id": selectionID, "event_id": fileID}, unchangedReply)
	removeTool(t, handler, "remove_from_selection", map[string]any{"selection_id": selectionID, "event_id": "totally-bogus-id"}, removedReply)

	// Exclusion filters.
	filterID, _, err := handler.annotations.AddExclusionFilterWithOrigin("noise", "entity", agentExclusionOrigin)
	if err != nil {
		t.Fatal(err)
	}
	removeTool(t, handler, "remove_exclusion_filter", map[string]any{"id": filterID + 1}, unchangedReply)
	removeTool(t, handler, "remove_exclusion_filter", map[string]any{"id": filterID}, removedReply)
	removeTool(t, handler, "remove_exclusion_filter", map[string]any{"id": filterID}, unchangedReply)
}
