package mcp

import (
	"context"
	"errors"
	"fmt"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// registerCommentTools registers comment management tools
func (h *Handler) registerCommentTools() {
	// get_event_comments - Get comments for an event
	h.addAnnotationTool(mcp.NewTool("get_event_comments",
		mcp.WithDescription("Get all comments for a specific event. Comments are analyst notes and observations. A comment the analyst deleted is left out."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID")),
	), h.handleGetEventComments)

	// add_comment - Add a comment to an event
	addCommentOptions := []mcp.ToolOption{
		mcp.WithDescription("Add a comment to an event. Use comments to record analysis notes and findings."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID to comment on")),
		mcp.WithString("comment", mcp.Required(), mcp.Description("The comment text")),
	}
	addCommentOptions = append(addCommentOptions, annotationProvenanceToolOptions()...)
	h.addTool(mcp.NewTool("add_comment", addCommentOptions...), h.handleAddComment)
}

// handleGetEventComments handles the get_event_comments tool
func (h *Handler) handleGetEventComments(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}

	comments, err := h.annotations.GetComments(eventID)
	if err != nil {
		return toolError("Failed to get comments", map[string]interface{}{"details": err.Error()}), nil
	}

	if comments == nil {
		comments = []Comment{}
	}

	return toolResult(map[string]interface{}{
		"event_id": eventID,
		"comments": comments,
		"count":    len(comments),
	}), nil
}

// Comment is re-exported from storage for convenience
type Comment = storage.Comment

// handleAddComment handles the add_comment tool
func (h *Handler) handleAddComment(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}

	comment, errResult := normalizeTextArgument("comment", mcp.ParseString(request, "comment", ""), storage.NormalizeComment)
	if errResult != nil {
		return errResult, nil
	}

	if errResult := h.validateEventID(ctx, eventID); errResult != nil {
		return errResult, nil
	}

	provenance, hasProvenance, provenanceError := h.parseAnnotationProvenance(request)
	if provenanceError != nil {
		return provenanceError, nil
	}
	created := true
	var err error
	if hasProvenance {
		created, err = h.annotations.AddCommentWithProvenanceIfMissing(eventID, comment, provenance)
	} else {
		err = h.annotations.AddCommentWithCategory(eventID, comment, storage.AnnotationCategoryAgent)
	}
	if errors.Is(err, storage.ErrAgentAnnotationConflict) {
		return sameRunCommentConflict(eventID, provenance.RunID, err), nil
	}
	if err != nil {
		return toolError("Failed to add comment", map[string]interface{}{"details": err.Error()}), nil
	}

	status, message := "applied", fmt.Sprintf("Comment added to event %s", eventID)
	if !created {
		status, message = "already_applied", fmt.Sprintf("Run %s already added this comment to event %s; nothing changed", provenance.RunID, eventID)
	}
	return toolResult(map[string]interface{}{
		"success":       true,
		"event_id":      eventID,
		"comment_added": created,
		"status":        status,
		"provenance": func() interface{} {
			if hasProvenance {
				return provenance
			}
			return nil
		}(),
		"message": message,
	}), nil
}

// sameRunCommentConflict is the tool error for a comment or annotation bundle
// that a run sent for an event it had already commented on with something
// else. The run's earlier comment stands and nothing was written.
func sameRunCommentConflict(eventID, runID string, err error) *mcp.CallToolResult {
	return toolError("This run already commented on the event; nothing was written", map[string]interface{}{
		"status":        "conflict",
		"event_id":      eventID,
		"run_id":        runID,
		"comment_added": false,
		"details":       err.Error(),
		"hint":          "A run adds at most one comment or annotation bundle per event. Its earlier comment was kept and nothing was written; repeating that earlier call unchanged is safe.",
	})
}
