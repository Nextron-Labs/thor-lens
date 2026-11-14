package mcp

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// registerSelectionTools registers selection management tools
func (h *Handler) registerSelectionTools() {
	// list_selections - List all named selections
	h.addAnnotationTool(mcp.NewTool("list_selections", append([]mcp.ToolOption{
		mcp.WithDescription("List the named event selections, newest first, a page at a time. Selections group related events together."),
	}, listPagingArguments()...)...), h.handleListSelections)

	// create_selection - Create a new selection
	h.addAnnotationTool(mcp.NewTool("create_selection",
		mcp.WithDescription("Create a new named selection for grouping events. A name that is already taken is refused, and the error gives the selection_id of the selection that has it."),
		mcp.WithString("name", mcp.Required(), mcp.Description("Name for the selection (must be unique)")),
	), h.handleCreateSelection)

	// get_selection_events - Get event IDs in a selection
	h.addAnnotationTool(mcp.NewTool("get_selection_events", append([]mcp.ToolOption{
		mcp.WithDescription("Get the event IDs in a named selection, in event ID order, a page at a time."),
		mcp.WithNumber("selection_id", mcp.Required(), mcp.Description("The selection ID"), integerArgument(), mcp.Min(1)),
	}, listPagingArguments()...)...), h.handleGetSelectionEvents)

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
		mcp.WithDescription("Add multiple events to a selection. Max 100 events per request. The reply lists every distinct event ID under results with its status: applied, unchanged, failed (with the reason in error), not_found, or invalid."),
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

	// Newest first, as stored; equal creation times by ID.
	slices.SortStableFunc(selections, func(a, b Selection) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(b.ID, a.ID))
	})
	page, response, errResult := pageList(request, selections)
	if errResult != nil {
		return errResult, nil
	}
	response["selections"] = page
	return toolResult(response), nil
}

// Selection is re-exported from storage for convenience
type Selection = storage.Selection

// handleCreateSelection handles the create_selection tool
func (h *Handler) handleCreateSelection(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	name, errResult := normalizeTextArgument("name", mcp.ParseString(request, "name", ""), storage.NormalizeSelectionName)
	if errResult != nil {
		return errResult, nil
	}

	id, created, err := h.annotations.CreateSelectionIfMissing(name)
	if err != nil {
		return toolError("Failed to create selection", map[string]interface{}{"details": err.Error()}), nil
	}
	if !created {
		return toolError("Failed to create selection", map[string]interface{}{
			"details":      fmt.Sprintf("A selection named '%s' already exists with ID %d; add events to it with that selection_id, or choose another name.", name, id),
			"selection_id": id,
			"name":         name,
			"hint":         "Selection names must be unique",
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
	if errResult := checkSelection(h.annotations, selectionID); errResult != nil {
		return errResult, nil
	}

	eventIDs, err := h.annotations.GetSelectionEvents(selectionID)
	if err != nil {
		return toolError("Failed to get selection events", map[string]interface{}{"details": err.Error()}), nil
	}

	slices.Sort(eventIDs)
	page, response, errResult := pageList(request, eventIDs)
	if errResult != nil {
		return errResult, nil
	}
	response["selection_id"] = selectionID
	response["event_ids"] = page
	return toolResult(response), nil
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
	if errResult := checkSelection(h.annotations, selectionID); errResult != nil {
		return errResult, nil
	}
	if errResult := h.validateEventID(ctx, eventID); errResult != nil {
		return errResult, nil
	}

	added, err := h.annotations.AddToSelectionIfMissing(selectionID, eventID)
	if err != nil {
		return toolError("Failed to add to selection", map[string]interface{}{"details": err.Error()}), nil
	}
	status, message := itemApplied, fmt.Sprintf("Event %s added to selection %d", eventID, selectionID)
	if !added {
		status, message = itemUnchanged, fmt.Sprintf("Event %s is already in selection %d; nothing changed", eventID, selectionID)
	}

	return toolResult(map[string]interface{}{
		"success":      true,
		"selection_id": selectionID,
		"event_id":     eventID,
		"added":        added,
		"status":       status,
		"message":      message,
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
	if errResult := checkSelection(h.annotations, selectionID); errResult != nil {
		return errResult, nil
	}

	removed, err := h.annotations.RemoveFromSelectionIfPresent(selectionID, eventID)
	if err != nil {
		return toolError("Failed to remove from selection", map[string]interface{}{"details": err.Error()}), nil
	}

	return removeResult(removed,
		fmt.Sprintf("Event %s removed from selection %d", eventID, selectionID),
		fmt.Sprintf("Event %s is not in selection %d; nothing was removed", eventID, selectionID),
		map[string]interface{}{"selection_id": selectionID, "event_id": eventID},
	), nil
}

// handleBulkAddToSelection handles the bulk_add_to_selection tool
func (h *Handler) handleBulkAddToSelection(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	selectionID := mcp.ParseInt64(request, "selection_id", 0)
	if selectionID == 0 {
		return toolError("selection_id is required"), nil
	}

	eventIDs, errResult := parseStrictStringArray(request, "event_ids")
	if errResult != nil {
		return errResult, nil
	}
	if len(eventIDs) == 0 {
		return toolError("event_ids is required"), nil
	}
	if len(eventIDs) > MaxBulkItems {
		return toolError(fmt.Sprintf("Maximum %d event IDs allowed per request", MaxBulkItems)), nil
	}

	if errResult := checkSelection(h.annotations, selectionID); errResult != nil {
		return errResult, nil
	}

	outcome, err := h.writeEach(ctx, eventIDs, func(eventID string) (bool, error) {
		return h.annotations.AddToSelectionIfMissing(selectionID, eventID)
	})
	if err != nil {
		return toolError("Failed to verify event_ids; nothing was added", map[string]interface{}{"details": err.Error()}), nil
	}
	return outcome.toolResult(fmt.Sprintf("None of the events was added to selection %d", selectionID), map[string]interface{}{"selection_id": selectionID}), nil
}

// checkSelection returns the tool error for a selection_id that names no
// selection, or for a failed check, as the HTTP API does, and nil for a stored
// selection. It reads only the annotation store, so annotation-only tools can
// use it.
func checkSelection(annotations *storage.AnnotationsStore, selectionID int64) *mcp.CallToolResult {
	exists, err := annotations.SelectionExists(selectionID)
	if err != nil {
		return toolError("Failed to verify selection_id", map[string]interface{}{"selection_id": selectionID, "details": err.Error()})
	}
	if !exists {
		return toolError(fmt.Sprintf("Selection %d not found", selectionID), map[string]interface{}{
			"selection_id": selectionID,
			"hint":         "Use a selection_id returned by list_selections or create_selection.",
		})
	}
	return nil
}
