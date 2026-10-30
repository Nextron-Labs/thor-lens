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

	// get_bookmarked_events - Page through the bookmarked events
	h.addTool(mcp.NewTool("get_bookmarked_events",
		mcp.WithDescription("Get the bookmarked events in timeline order, a page at a time. total_bookmarks counts the bookmarked events that the saved exclusion filters leave visible."),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 100, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		mcp.WithNumber("offset", mcp.Description("Pagination offset (default 0)"), integerArgument(), mcp.Min(0)),
		respectExclusionsArgument(),
	), h.handleGetBookmarkedEvents)

	// set_bookmark - Bookmark an event
	setBookmarkOptions := []mcp.ToolOption{
		mcp.WithDescription("Bookmark an event for quick reference. Optionally add a label. The reply's status says whether this call added the bookmark (applied, with added true), replaced its label (relabeled), or changed nothing (unchanged)."),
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
	offset := mcp.ParseInt(request, "offset", 0)
	if offset < 0 {
		return toolError("offset must be zero or greater"), nil
	}
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}

	// Get bookmarked event IDs
	eventIDs, err := h.annotations.GetBookmarkedEventIDs()
	if err != nil {
		return toolError("Failed to list bookmarks", map[string]interface{}{"details": err.Error()}), nil
	}

	// Without bookmarks there is nothing to query: an empty ID list would
	// select every event.
	page := eventPage{events: []EventResponse{}}
	if len(eventIDs) > 0 {
		// Query every bookmarked event, so the page follows the timeline, the
		// saved exclusion filters apply before it is cut, and the total counts
		// only the bookmarked events that remain.
		filter := storage.EventsFilter{EventIDs: eventIDs, ExclusionPatterns: patterns}
		var failure *mcp.CallToolResult
		if page, failure = h.pageEvents(ctx, filter, limit, offset, "Failed to get events"); failure != nil {
			return failure, nil
		}
		if len(page.events) == 0 && offset > 0 {
			// A page past the end has no row to carry the total.
			filter.Limit = 1
			first, err := h.query.GetEventsContext(ctx, filter)
			if err != nil {
				return toolError("Failed to get events", map[string]interface{}{"details": err.Error()}), nil
			}
			page.total = first.Total
		}
	}

	response := page.fields(offset, limit)
	response["total_bookmarks"] = page.total
	response["exclusions_applied"] = len(patterns) > 0
	return toolResult(response), nil
}

// bookmarkRelabeled is the status of a set_bookmark call that replaced the
// label of the agent's bookmark.
const bookmarkRelabeled = "relabeled"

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
	if provenanceError != nil {
		return provenanceError, nil
	}
	var change storage.BookmarkChange
	var err error
	if hasProvenance {
		change, err = h.annotations.SetBookmarkWithProvenanceChange(eventID, label, provenance)
	} else {
		change, err = h.annotations.SetBookmarkWithCategoryChange(eventID, label, storage.AnnotationCategoryAgent)
	}
	if err != nil {
		return toolError("Failed to set bookmark", map[string]interface{}{"details": err.Error()}), nil
	}
	status, message := itemApplied, fmt.Sprintf("Event %s bookmarked", eventID)
	switch change {
	case storage.BookmarkRelabeled:
		status, message = bookmarkRelabeled, fmt.Sprintf("The label of the agent bookmark on event %s was replaced", eventID)
	case storage.BookmarkUnchanged:
		status, message = itemUnchanged, fmt.Sprintf("Event %s already has the agent bookmark with this label; the bookmark is unchanged", eventID)
		if hasProvenance {
			message += fmt.Sprintf(", and its attribution to run %s was recorded", provenance.RunID)
		}
	}

	return toolResult(map[string]interface{}{
		"success":  true,
		"event_id": eventID,
		"added":    change == storage.BookmarkAdded,
		"status":   status,
		"provenance": func() interface{} {
			if hasProvenance {
				return provenance
			}
			return nil
		}(),
		"message": message,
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
