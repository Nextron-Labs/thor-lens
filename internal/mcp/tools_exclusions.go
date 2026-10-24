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
		mcp.WithDescription("List the saved exclusion filters and their IDs. A filter hides every event whose entity, title, or raw object contains its pattern (case-insensitive substring, no wildcards). search_events, the web UI timeline, and the read tools that list or count timeline rows (unless respect_exclusions is false) apply saved filters, including find_related_events for its entity and temporal matches; exact lookups by event ID, find_related_events' reference matches, get_log_line_neighborhood and get_bookmarked_events do not."),
	), h.handleListExclusionFilters)

	// add_exclusion_filter - Add an exclusion pattern. It counts the rows the
	// pattern hides, which reads DuckDB, so it takes a generation lease.
	h.addTool(mcp.NewTool("add_exclusion_filter",
		mcp.WithDescription("Save an exclusion filter for the case. It hides every event whose entity, title, or raw object contains the pattern as a case-insensitive substring. There are no wildcards, and a short fragment such as a folder name also hides high-score findings that mention it, so use the most specific text that covers only the noise. search_events, the analyst's web UI timeline, and the read tools that list or count timeline rows (unless respect_exclusions is false) apply saved filters, including find_related_events for its entity and temporal matches, so the built-in agents do not find the hidden events through them either; exact lookups by event ID, find_related_events' reference matches, get_log_line_neighborhood and get_bookmarked_events still return them. The reply reports hidden_events (timeline rows the pattern hides, regardless of other filters), total_events and hidden_max_score; if that is more than intended, remove the filter with remove_exclusion_filter and the returned id. A pattern that is already saved is left unchanged and reported with created: false."),
		mcp.WithString("pattern", mcp.Required(), mcp.Description("Text to hide, matched as a case-insensitive substring of the event's entity, title, and raw object. '*' and '?' match only themselves.")),
		mcp.WithString("filter_type", mcp.Description("Label stored with the filter: 'entity' (default) or 'path'. It does not change what the pattern matches."), mcp.Enum("entity", "path")),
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
	pattern, errResult := normalizeTextArgument("pattern", mcp.ParseString(request, "pattern", ""), storage.NormalizeExclusionPattern)
	if errResult != nil {
		return errResult, nil
	}

	filterType := mcp.ParseString(request, "filter_type", "entity")
	if filterType != "entity" && filterType != "path" {
		filterType = "entity"
	}

	// Count before saving, so a failed count leaves the case unchanged.
	matches, err := h.query.CountExclusionMatchesContext(ctx, pattern)
	if err != nil {
		return toolError("Failed to count the events the pattern hides; the filter was not saved", map[string]interface{}{"details": err.Error()}), nil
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
	message += fmt.Sprintf("; it hides %d of %d timeline rows", matches.HiddenRows, matches.TotalRows)
	if matches.MaxHiddenScore != nil {
		message += fmt.Sprintf(" (highest score %g)", *matches.MaxHiddenScore)
	}

	return toolResult(map[string]interface{}{
		"success":          true,
		"id":               id,
		"created":          created,
		"pattern":          pattern,
		"filter_type":      filterType,
		"hidden_events":    matches.HiddenRows,
		"total_events":     matches.TotalRows,
		"hidden_max_score": matches.MaxHiddenScore,
		"count_basis":      "timeline_rows",
		"message":          message,
	}), nil
}

// handleRemoveExclusionFilter handles the remove_exclusion_filter tool
func (h *Handler) handleRemoveExclusionFilter(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id := mcp.ParseInt64(request, "id", 0)
	if id == 0 {
		return toolError("id is required"), nil
	}

	removed, err := h.annotations.RemoveExclusionFilterIfPresent(id)
	if err != nil {
		return toolError("Failed to remove exclusion filter", map[string]interface{}{"details": err.Error()}), nil
	}

	return removeResult(removed,
		fmt.Sprintf("Exclusion filter %d removed", id),
		fmt.Sprintf("No exclusion filter has ID %d; nothing was removed. list_exclusion_filters returns the saved filters and their IDs.", id),
		map[string]interface{}{"id": id},
	), nil
}
