package mcp

import (
	"testing"
)

// A comment the analyst deleted is left out of what the MCP tools read, as it
// is in the web UI and the exports.
func TestCommentReadsLeaveOutDeletedComments(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	for _, text := range []string{"kept note", "pasted by mistake"} {
		if err := handler.annotations.AddComment(fileID, text); err != nil {
			t.Fatal(err)
		}
	}
	comments, err := handler.annotations.GetComments(fileID)
	if err != nil || len(comments) != 2 {
		t.Fatalf("GetComments() = %#v, %v", comments, err)
	}
	if deleted, err := handler.annotations.DeleteComment(fileID, comments[1].ID); err != nil || !deleted {
		t.Fatalf("DeleteComment() = %v, %v", deleted, err)
	}

	var listed struct {
		Count    int       `json:"count"`
		Comments []Comment `json:"comments"`
	}
	result, err := callTool(handler, "get_event_comments", map[string]any{"event_id": fileID})
	decodeToolResult(t, mustCall(t, result, err), &listed)
	if listed.Count != 1 || len(listed.Comments) != 1 || listed.Comments[0].Comment != "kept note" {
		t.Fatalf("get_event_comments = %+v, want only the kept note", listed)
	}
	var event struct {
		Comments []Comment `json:"comments"`
	}
	result, err = callTool(handler, "get_event", map[string]any{"event_id": fileID})
	decodeToolResult(t, mustCall(t, result, err), &event)
	if len(event.Comments) != 1 || event.Comments[0].Comment != "kept note" {
		t.Fatalf("get_event comments = %+v, want only the kept note", event.Comments)
	}
}
