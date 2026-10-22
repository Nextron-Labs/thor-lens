package mcp

import (
	"context"
	"fmt"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// registerCommentTools registers comment management tools
func (h *Handler) registerCommentTools() {
	// get_event_comments - Get comments for an event
	h.addAnnotationTool(mcp.NewTool("get_event_comments",
		mcp.WithDescription("Get all comments for a specific event. Comments are analyst notes and observations."),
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

	comment := mcp.ParseString(request, "comment", "")
	if comment == "" {
		return toolError("comment is required"), nil
	}

	if errResult := h.validateEventID(ctx, eventID); errResult != nil {
		return errResult, nil
	}

	provenance, hasProvenance, provenanceError := parseAnnotationProvenance(request)
	if provenanceError != "" {
		return toolError(provenanceError), nil
	}
	var err error
	if hasProvenance {
		err = h.annotations.AddCommentWithProvenance(eventID, comment, provenance)
	} else {
		err = h.annotations.AddCommentWithCategory(eventID, comment, storage.AnnotationCategoryAgent)
	}
	if err != nil {
		return toolError("Failed to add comment", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(map[string]interface{}{
		"success":  true,
		"event_id": eventID,
		"provenance": func() interface{} {
			if hasProvenance {
				return provenance
			}
			return nil
		}(),
		"message": fmt.Sprintf("Comment added to event %s", eventID),
	}), nil
}
