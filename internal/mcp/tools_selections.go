package mcp

import (
	"context"
	"fmt"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// registerSelectionTools registers selection management tools
func (h *Handler) registerSelectionTools() {
	// list_selections - List all named selections
	h.addAnnotationTool(mcp.NewTool("list_selections",
		mcp.WithDescription("List all named event selections. Selections group related events together."),
	), h.handleListSelections)

	// create_selection - Create a new selection
	h.addAnnotationTool(mcp.NewTool("create_selection",
		mcp.WithDescription("Create a new named selection for grouping events."),
		mcp.WithString("name", mcp.Required(), mcp.Description("Name for the selection (must be unique)")),
	), h.handleCreateSelection)

	// get_selection_events - Get event IDs in a selection
	h.addAnnotationTool(mcp.NewTool("get_selection_events",
		mcp.WithDescription("Get all event IDs in a named selection."),
		mcp.WithNumber("selection_id", mcp.Required(), mcp.Description("The selection ID"), integerArgument(), mcp.Min(1)),
	), h.handleGetSelectionEvents)

	// add_to_selection - Add an event to a selection
	h.addTool(mcp.NewTool("add_to_selection",
		mcp.WithDescription("Add an event to a selection."),
		mcp.WithNumber("selection_id", mcp.Required(), mcp.Description("The selection ID"), integerArgument(), mcp.Min(1)),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID to add")),
	), h.handleAddToSelection)

	// remove_from_selection - Remove an event from a selection
	h.addAnnotationTool(mcp.NewTool("remove_from_selection",
		mcp.WithDescription("Remove an event from a selection."),
		mcp.WithNumber("selection_id", mcp.Required(), mcp.Description("The selection ID"), integerArgument(), mcp.Min(1)),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID to remove")),
	), h.handleRemoveFromSelection)

	// bulk_add_to_selection - Add multiple events to a selection
	h.addTool(mcp.NewTool("bulk_add_to_selection",
		mcp.WithDescription("Add multiple events to a selection. Max 100 events per request."),
		mcp.WithNumber("selection_id", mcp.Required(), mcp.Description("The selection ID"), integerArgument(), mcp.Min(1)),
		mcp.WithArray("event_ids", mcp.Required(), mcp.Description("Array of event IDs to add"), mcp.WithStringItems()),
	), h.handleBulkAddToSelection)
}

// handleListSelections handles the list_selections tool
func (h *Handler) handleListSelections(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	selections, err := h.annotations.ListSelections()
	if err != nil {
		return toolError("Failed to list selections", map[string]interface{}{"details": err.Error()}), nil
	}

	if selections == nil {
		selections = []Selection{}
	}

	return toolResult(map[string]interface{}{
		"selections": selections,
		"count":      len(selections),
	}), nil
}

// Selection is re-exported from storage for convenience
type Selection = storage.Selection

// handleCreateSelection handles the create_selection tool
func (h *Handler) handleCreateSelection(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	name := mcp.ParseString(request, "name", "")
	if name == "" {
		return toolError("name is required"), nil
	}

	id, err := h.annotations.CreateSelection(name)
	if err != nil {
		return toolError("Failed to create selection", map[string]interface{}{
			"details": err.Error(),
			"hint":    "Selection names must be unique",
		}), nil
	}

	return toolResult(map[string]interface{}{
		"success":      true,
		"selection_id": id,
		"name":         name,
		"message":      fmt.Sprintf("Selection '%s' created with ID %d", name, id),
	}), nil
}

// handleGetSelectionEvents handles the get_selection_events tool
func (h *Handler) handleGetSelectionEvents(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	selectionID := mcp.ParseInt64(request, "selection_id", 0)
	if selectionID == 0 {
		return toolError("selection_id is required"), nil
	}

	eventIDs, err := h.annotations.GetSelectionEvents(selectionID)
	if err != nil {
		return toolError("Failed to get selection events", map[string]interface{}{"details": err.Error()}), nil
	}

	if eventIDs == nil {
		eventIDs = []string{}
	}

	return toolResult(map[string]interface{}{
		"selection_id": selectionID,
		"event_ids":    eventIDs,
		"count":        len(eventIDs),
	}), nil
}

// handleAddToSelection handles the add_to_selection tool
func (h *Handler) handleAddToSelection(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	selectionID := mcp.ParseInt64(request, "selection_id", 0)
	if selectionID == 0 {
		return toolError("selection_id is required"), nil
	}

	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}

	err := h.annotations.AddToSelection(selectionID, eventID)
	if err != nil {
		return toolError("Failed to add to selection", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(map[string]interface{}{
		"success":      true,
		"selection_id": selectionID,
		"event_id":     eventID,
		"message":      fmt.Sprintf("Event %s added to selection %d", eventID, selectionID),
	}), nil
}

// handleRemoveFromSelection handles the remove_from_selection tool
func (h *Handler) handleRemoveFromSelection(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	selectionID := mcp.ParseInt64(request, "selection_id", 0)
	if selectionID == 0 {
		return toolError("selection_id is required"), nil
	}

	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}

	err := h.annotations.RemoveFromSelection(selectionID, eventID)
	if err != nil {
		return toolError("Failed to remove from selection", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(map[string]interface{}{
		"success":      true,
		"selection_id": selectionID,
		"event_id":     eventID,
		"message":      fmt.Sprintf("Event %s removed from selection %d", eventID, selectionID),
	}), nil
}

// handleBulkAddToSelection handles the bulk_add_to_selection tool
func (h *Handler) handleBulkAddToSelection(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	selectionID := mcp.ParseInt64(request, "selection_id", 0)
	if selectionID == 0 {
		return toolError("selection_id is required"), nil
	}

	eventIDs := parseStringArray(request, "event_ids")
	if len(eventIDs) == 0 {
		return toolError("event_ids is required"), nil
	}
	if len(eventIDs) > MaxBulkItems {
		return toolError(fmt.Sprintf("Maximum %d event IDs allowed per request", MaxBulkItems)), nil
	}

	successCount := 0
	failedIDs := make([]string, 0)

	for _, eventID := range eventIDs {
		err := h.annotations.AddToSelection(selectionID, eventID)
		if err != nil {
			failedIDs = append(failedIDs, eventID)
		} else {
			successCount++
		}
	}

	response := map[string]interface{}{
		"selection_id":  selectionID,
		"success_count": successCount,
		"total":         len(eventIDs),
	}

	if len(failedIDs) > 0 {
		response["failed_ids"] = failedIDs
	}

	return toolResult(response), nil
}
