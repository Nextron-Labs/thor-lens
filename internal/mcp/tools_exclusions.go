package mcp

import (
	"context"
	"fmt"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// registerExclusionTools registers exclusion filter management tools
func (h *Handler) registerExclusionTools() {
	// list_exclusion_filters - List all exclusion patterns
	h.addAnnotationTool(mcp.NewTool("list_exclusion_filters",
		mcp.WithDescription("List all exclusion filter patterns. These patterns hide matching events from search results."),
	), h.handleListExclusionFilters)

	// add_exclusion_filter - Add an exclusion pattern
	h.addAnnotationTool(mcp.NewTool("add_exclusion_filter",
		mcp.WithDescription("Add an exclusion filter pattern. Events matching this pattern will be hidden from search results."),
		mcp.WithString("pattern", mcp.Required(), mcp.Description("The pattern to exclude (e.g., '*.tmp', 'System32')")),
		mcp.WithString("filter_type", mcp.Description("Filter type: 'entity' (default) or 'path'"), mcp.Enum("entity", "path")),
	), h.handleAddExclusionFilter)

	// remove_exclusion_filter - Remove an exclusion filter
	h.addAnnotationTool(mcp.NewTool("remove_exclusion_filter",
		mcp.WithDescription("Remove an exclusion filter by ID."),
		mcp.WithNumber("id", mcp.Required(), mcp.Description("The exclusion filter ID to remove"), integerArgument(), mcp.Min(1)),
	), h.handleRemoveExclusionFilter)
}

// ExclusionFilter is re-exported from storage for convenience
type ExclusionFilter = storage.ExclusionFilter

// handleListExclusionFilters handles the list_exclusion_filters tool
func (h *Handler) handleListExclusionFilters(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	filters, err := h.annotations.GetExclusionFilters()
	if err != nil {
		return toolError("Failed to list exclusion filters", map[string]interface{}{"details": err.Error()}), nil
	}

	if filters == nil {
		filters = []ExclusionFilter{}
	}

	return toolResult(map[string]interface{}{
		"filters": filters,
		"count":   len(filters),
	}), nil
}

// handleAddExclusionFilter handles the add_exclusion_filter tool
func (h *Handler) handleAddExclusionFilter(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	pattern := mcp.ParseString(request, "pattern", "")
	if pattern == "" {
		return toolError("pattern is required"), nil
	}

	filterType := mcp.ParseString(request, "filter_type", "entity")
	if filterType != "entity" && filterType != "path" {
		filterType = "entity"
	}

	id, created, err := h.annotations.AddExclusionFilter(pattern, filterType)
	if err != nil {
		return toolError("Failed to add exclusion filter", map[string]interface{}{
			"details": err.Error(),
			"hint":    "Pattern may already exist",
		}), nil
	}
	message := fmt.Sprintf("Exclusion filter '%s' added with ID %d", pattern, id)
	if !created {
		message = fmt.Sprintf("Exclusion filter '%s' already exists with ID %d and was left unchanged", pattern, id)
	}

	return toolResult(map[string]interface{}{
		"success":     true,
		"id":          id,
		"created":     created,
		"pattern":     pattern,
		"filter_type": filterType,
		"message":     message,
	}), nil
}

// handleRemoveExclusionFilter handles the remove_exclusion_filter tool
func (h *Handler) handleRemoveExclusionFilter(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id := mcp.ParseInt64(request, "id", 0)
	if id == 0 {
		return toolError("id is required"), nil
	}

	err := h.annotations.RemoveExclusionFilter(id)
	if err != nil {
		return toolError("Failed to remove exclusion filter", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(map[string]interface{}{
		"success": true,
		"id":      id,
		"message": fmt.Sprintf("Exclusion filter %d removed", id),
	}), nil
}
