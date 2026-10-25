package mcp

import (
	"context"
	"fmt"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// registerBookmarkTools registers bookmark management tools
func (h *Handler) registerBookmarkTools() {
	// list_bookmarks - List all bookmarked event IDs
	h.addAnnotationTool(mcp.NewTool("list_bookmarks",
		mcp.WithDescription("List all bookmarked event IDs. Bookmarks mark important events for quick access."),
	), h.handleListBookmarks)

	// get_bookmarked_events - Get full details of bookmarked events
	h.addTool(mcp.NewTool("get_bookmarked_events",
		mcp.WithDescription("Get full details of all bookmarked events."),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 100, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
	), h.handleGetBookmarkedEvents)

	// set_bookmark - Bookmark an event
	setBookmarkOptions := []mcp.ToolOption{
		mcp.WithDescription("Bookmark an event for quick reference. Optionally add a label."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID to bookmark")),
		mcp.WithString("label", mcp.Description("Optional label for the bookmark")),
	}
	setBookmarkOptions = append(setBookmarkOptions, annotationProvenanceToolOptions()...)
	h.addTool(mcp.NewTool("set_bookmark", setBookmarkOptions...), h.handleSetBookmark)

	// remove_bookmark - Remove a bookmark
	h.addAnnotationTool(mcp.NewTool("remove_bookmark",
		mcp.WithDescription("Remove the agent bookmark from an event. An analyst's bookmark stays. The reply's removed and status (removed or unchanged) say whether anything was removed."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID to unbookmark")),
	), h.handleRemoveBookmark)
}

// handleListBookmarks handles the list_bookmarks tool
func (h *Handler) handleListBookmarks(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventIDs, err := h.annotations.GetBookmarkedEventIDs()
	if err != nil {
		return toolError("Failed to list bookmarks", map[string]interface{}{"details": err.Error()}), nil
	}

	if eventIDs == nil {
		eventIDs = []string{}
	}

	return toolResult(map[string]interface{}{
		"event_ids": eventIDs,
		"count":     len(eventIDs),
	}), nil
}

// handleGetBookmarkedEvents handles the get_bookmarked_events tool
func (h *Handler) handleGetBookmarkedEvents(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	limit, errResult := parsePositiveBoundedArgument(request, "limit", DefaultLimit, MaxLimit)
	if errResult != nil {
		return errResult, nil
	}

	// Get bookmarked event IDs
	eventIDs, err := h.annotations.GetBookmarkedEventIDs()
	if err != nil {
		return toolError("Failed to list bookmarks", map[string]interface{}{"details": err.Error()}), nil
	}

	if len(eventIDs) == 0 {
		return toolResult(map[string]interface{}{
			"events": []interface{}{},
			"count":  0,
		}), nil
	}

	// Limit the IDs we query
	totalBookmarks := len(eventIDs)
	if len(eventIDs) > limit {
		eventIDs = eventIDs[:limit]
	}

	// Get full event details
	filter := storage.EventsFilter{
		EventIDs: eventIDs,
		Limit:    limit,
	}

	result, err := h.query.GetEventsContext(ctx, filter)
	if err != nil {
		return toolError("Failed to get events", map[string]interface{}{"details": err.Error()}), nil
	}

	events := make([]EventResponse, 0, len(result.Events))
	for i := range result.Events {
		if err := h.enrichWithAnnotations(ctx, &result.Events[i]); err != nil {
			return annotationLoadError(err), nil
		}
		events = append(events, toEventResponse(&result.Events[i]))
	}

	return toolResult(map[string]interface{}{
		"events":          events,
		"count":           len(events),
		"total_bookmarks": totalBookmarks,
		"has_more":        totalBookmarks > limit,
	}), nil
}

// handleSetBookmark handles the set_bookmark tool
func (h *Handler) handleSetBookmark(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}

	if errResult := h.validateEventID(ctx, eventID); errResult != nil {
		return errResult, nil
	}

	label, errResult := normalizeTextArgument("label", mcp.ParseString(request, "label", ""), storage.NormalizeBookmarkLabel)
	if errResult != nil {
		return errResult, nil
	}

	provenance, hasProvenance, provenanceError := parseAnnotationProvenance(request)
	if provenanceError != "" {
		return toolError(provenanceError), nil
	}
	var err error
	if hasProvenance {
		err = h.annotations.SetBookmarkWithProvenance(eventID, label, provenance)
	} else {
		err = h.annotations.SetBookmarkWithCategory(eventID, label, storage.AnnotationCategoryAgent)
	}
	if err != nil {
		return toolError("Failed to set bookmark", map[string]interface{}{"details": err.Error()}), nil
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
		"message": fmt.Sprintf("Event %s bookmarked", eventID),
	}), nil
}

// handleRemoveBookmark handles the remove_bookmark tool
func (h *Handler) handleRemoveBookmark(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}

	removed, err := h.annotations.DeleteBookmarkWithCategoryIfPresent(eventID, storage.AnnotationCategoryAgent)
	if err != nil {
		return toolError("Failed to remove bookmark", map[string]interface{}{"details": err.Error()}), nil
	}

	return removeResult(removed,
		fmt.Sprintf("Bookmark removed from event %s", eventID),
		fmt.Sprintf("Event %s has no agent bookmark; nothing was removed. remove_bookmark removes only bookmarks set by an agent; an analyst's bookmark stays.", eventID),
		map[string]interface{}{"event_id": eventID},
	), nil
}
