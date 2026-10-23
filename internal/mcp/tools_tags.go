package mcp

import (
	"context"
	"fmt"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// registerTagTools registers tag management tools
func (h *Handler) registerTagTools() {
	// list_tags - List all tags with usage counts
	h.addAnnotationTool(mcp.NewTool("list_tags",
		mcp.WithDescription("List all tags with their usage counts. Shows how events have been categorized."),
	), h.handleListTags)

	// get_event_tags - Get tags for a specific event
	h.addAnnotationTool(mcp.NewTool("get_event_tags",
		mcp.WithDescription("Get all tags assigned to a specific event."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID")),
	), h.handleGetEventTags)

	// add_tag - Add a tag to an event
	addTagOptions := []mcp.ToolOption{
		mcp.WithDescription("Add a tag to an event. Tags help categorize and filter events."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID to tag")),
		mcp.WithString("tag", mcp.Required(), mcp.Description("The tag to add (e.g., 'suspicious', 'ioc', 'reviewed')")),
		mcp.WithString("category", mcp.Description("Tag category: 'agent' (default) or 'human'"), mcp.Enum(storage.AnnotationCategoryAgent, storage.AnnotationCategoryHuman)),
	}
	addTagOptions = append(addTagOptions, annotationProvenanceToolOptions()...)
	h.addTool(mcp.NewTool("add_tag", addTagOptions...), h.handleAddTag)

	// remove_tag - Remove a tag from an event
	h.addAnnotationTool(mcp.NewTool("remove_tag",
		mcp.WithDescription("Remove a tag from an event."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID")),
		mcp.WithString("tag", mcp.Required(), mcp.Description("The tag to remove")),
	), h.handleRemoveTag)

	// get_events_by_tags - Get events with specified tags
	h.addTool(mcp.NewTool("get_events_by_tags",
		mcp.WithDescription("Get events that have specified tags. Supports AND/OR logic for multiple tags."),
		mcp.WithArray("tags", mcp.Required(), mcp.Description("Array of tags to search for"), mcp.WithStringItems()),
		mcp.WithString("logic", mcp.Description("Tag matching logic: 'or' (any tag) or 'and' (all tags). Default: 'or'"), mcp.Enum("or", "and")),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 100, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		respectExclusionsArgument(),
	), h.handleGetEventsByTags)

	// bulk_add_tag - Add a tag to multiple events
	h.addTool(mcp.NewTool("bulk_add_tag",
		mcp.WithDescription("Add a tag to multiple events at once. Max 100 events per request."),
		mcp.WithArray("event_ids", mcp.Required(), mcp.Description("Array of event IDs to tag"), mcp.WithStringItems()),
		mcp.WithString("tag", mcp.Required(), mcp.Description("The tag to add")),
		mcp.WithString("category", mcp.Description("Tag category: 'agent' (default) or 'human'"), mcp.Enum(storage.AnnotationCategoryAgent, storage.AnnotationCategoryHuman)),
	), h.handleBulkAddTag)
}

// handleListTags handles the list_tags tool
func (h *Handler) handleListTags(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	counts, err := h.annotations.GetAllTagsWithCounts()
	if err != nil {
		return toolError("Failed to list tags", map[string]interface{}{"details": err.Error()}), nil
	}

	// Convert to sorted list
	type tagCount struct {
		Tag   string `json:"tag"`
		Count int64  `json:"count"`
	}

	result := make([]tagCount, 0, len(counts))
	for tag, count := range counts {
		result = append(result, tagCount{Tag: tag, Count: count})
	}

	// Sort by count descending
	for i := 0; i < len(result)-1; i++ {
		for j := i + 1; j < len(result); j++ {
			if result[i].Count < result[j].Count {
				result[i], result[j] = result[j], result[i]
			}
		}
	}

	return toolResult(map[string]interface{}{
		"tags":       result,
		"total_tags": len(result),
	}), nil
}

// handleGetEventTags handles the get_event_tags tool
func (h *Handler) handleGetEventTags(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}

	tags, err := h.annotations.GetTags(eventID)
	if err != nil {
		return toolError("Failed to get tags", map[string]interface{}{"details": err.Error()}), nil
	}

	if tags == nil {
		tags = []storage.Tag{}
	}

	return toolResult(map[string]interface{}{
		"event_id": eventID,
		"tags":     tags,
	}), nil
}

// handleAddTag handles the add_tag tool
func (h *Handler) handleAddTag(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}

	tag := mcp.ParseString(request, "tag", "")
	if tag == "" {
		return toolError("tag is required"), nil
	}

	if errResult := h.validateEventID(ctx, eventID); errResult != nil {
		return errResult, nil
	}

	category := mcp.ParseString(request, "category", storage.AnnotationCategoryAgent)
	if category == "" {
		category = storage.AnnotationCategoryAgent
	}

	provenance, hasProvenance, provenanceError := parseAnnotationProvenance(request)
	if provenanceError != "" {
		return toolError(provenanceError), nil
	}
	var err error
	if hasProvenance {
		err = h.annotations.AddTagWithProvenance(eventID, tag, provenance)
		category = storage.AnnotationCategoryAgent
	} else {
		err = h.annotations.AddTag(eventID, tag, category)
	}
	if err != nil {
		return toolError("Failed to add tag", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(map[string]interface{}{
		"success":  true,
		"event_id": eventID,
		"tag":      tag,
		"category": category,
		"provenance": func() interface{} {
			if hasProvenance {
				return provenance
			}
			return nil
		}(),
		"message": fmt.Sprintf("Tag '%s' (category: %s) added to event %s", tag, category, eventID),
	}), nil
}

// handleRemoveTag handles the remove_tag tool
func (h *Handler) handleRemoveTag(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}

	tag := mcp.ParseString(request, "tag", "")
	if tag == "" {
		return toolError("tag is required"), nil
	}

	err := h.annotations.DeleteTagWithCategory(eventID, tag, storage.AnnotationCategoryAgent)
	if err != nil {
		return toolError("Failed to remove tag", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(map[string]interface{}{
		"success":  true,
		"event_id": eventID,
		"tag":      tag,
		"message":  fmt.Sprintf("Tag '%s' removed from event %s", tag, eventID),
	}), nil
}

// handleGetEventsByTags handles the get_events_by_tags tool
func (h *Handler) handleGetEventsByTags(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	tags := parseStringArray(request, "tags")
	if len(tags) == 0 {
		return toolError("tags is required"), nil
	}

	logic := mcp.ParseString(request, "logic", "or")
	if logic != "and" && logic != "or" {
		logic = "or"
	}

	limit := clampLimit(mcp.ParseInt(request, "limit", DefaultLimit), MaxLimit)
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}

	// Get event IDs matching the tags
	eventIDs, err := h.annotations.GetEventIDsByTags(tags, logic)
	if err != nil {
		return toolError("Failed to get events by tags", map[string]interface{}{"details": err.Error()}), nil
	}

	if len(eventIDs) == 0 {
		return toolResult(map[string]interface{}{
			"events":             []interface{}{},
			"count":              0,
			"tags":               tags,
			"logic":              logic,
			"total_matches":      0,
			"exclusions_applied": len(patterns) > 0,
		}), nil
	}

	// Query every tagged event, so the saved exclusion filters apply before
	// the limit and the total counts only the events that remain.
	filter := storage.EventsFilter{
		EventIDs:          eventIDs,
		ExclusionPatterns: patterns,
		Limit:             limit,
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
		"events":             events,
		"count":              len(events),
		"tags":               tags,
		"logic":              logic,
		"total_matches":      result.Total,
		"has_more":           result.HasMore,
		"exclusions_applied": len(patterns) > 0,
	}), nil
}

// handleBulkAddTag handles the bulk_add_tag tool
func (h *Handler) handleBulkAddTag(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventIDs := parseStringArray(request, "event_ids")
	if len(eventIDs) == 0 {
		return toolError("event_ids is required"), nil
	}
	if len(eventIDs) > MaxBulkItems {
		return toolError(fmt.Sprintf("Maximum %d event IDs allowed per request", MaxBulkItems)), nil
	}

	tag := mcp.ParseString(request, "tag", "")
	if tag == "" {
		return toolError("tag is required"), nil
	}

	category := mcp.ParseString(request, "category", storage.AnnotationCategoryAgent)
	if category == "" {
		category = storage.AnnotationCategoryAgent
	}

	// Validate all event IDs first
	var invalidIDs []string
	var notFoundIDs []string
	var validIDs []string

	for _, eventID := range eventIDs {
		if !validEventIDPattern.MatchString(eventID) {
			invalidIDs = append(invalidIDs, eventID)
			continue
		}
		exists, err := h.query.EventExistsContext(ctx, eventID)
		if err != nil {
			// A failed check is not evidence that the event is missing, and
			// nothing has been written yet.
			return toolError("Failed to verify event_id", map[string]interface{}{"event_id": eventID, "details": err.Error()}), nil
		}
		if !exists {
			notFoundIDs = append(notFoundIDs, eventID)
			continue
		}
		validIDs = append(validIDs, eventID)
	}

	if len(invalidIDs) > 0 || len(notFoundIDs) > 0 {
		details := map[string]interface{}{
			"hint": "Event IDs are 16-character lowercase hex strings. Use the exact event_id values returned by search_events, get_high_score_events, or other query tools.",
		}
		if len(invalidIDs) > 0 {
			details["invalid_ids"] = invalidIDs
		}
		if len(notFoundIDs) > 0 {
			details["not_found_ids"] = notFoundIDs
		}
		if len(validIDs) == 0 {
			return toolError(fmt.Sprintf("None of the %d event IDs are valid", len(eventIDs)), details), nil
		}
		// Partial success: continue with valid IDs but report problems
		details["warning"] = fmt.Sprintf("%d of %d event IDs were invalid or not found and were skipped", len(invalidIDs)+len(notFoundIDs), len(eventIDs))
	}

	successCount := 0
	failedIDs := make([]string, 0)

	for _, eventID := range validIDs {
		err := h.annotations.AddTag(eventID, tag, category)
		if err != nil {
			failedIDs = append(failedIDs, eventID)
		} else {
			successCount++
		}
	}

	response := map[string]interface{}{
		"tag":           tag,
		"success_count": successCount,
		"total":         len(eventIDs),
	}

	if len(failedIDs) > 0 {
		response["failed_ids"] = failedIDs
	}
	if len(invalidIDs) > 0 {
		response["invalid_ids"] = invalidIDs
	}
	if len(notFoundIDs) > 0 {
		response["not_found_ids"] = notFoundIDs
	}
	if len(invalidIDs) > 0 || len(notFoundIDs) > 0 {
		response["hint"] = "Event IDs are 16-character lowercase hex strings. Use the exact event_id values returned by search_events, get_high_score_events, or other query tools."
	}

	return toolResult(response), nil
}
