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
		mcp.WithDescription("Add a tag to an event. Tags help categorize and filter events. The reply's added and status (applied or unchanged) say whether this call added the tag."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID to tag")),
		mcp.WithString("tag", mcp.Required(), mcp.Description("The tag to add (e.g., 'suspicious', 'ioc', 'reviewed')")),
		mcp.WithString("category", mcp.Description("Tag category: 'agent' (default) or 'human'"), mcp.Enum(storage.AnnotationCategoryAgent, storage.AnnotationCategoryHuman)),
	}
	addTagOptions = append(addTagOptions, annotationProvenanceToolOptions()...)
	h.addTool(mcp.NewTool("add_tag", addTagOptions...), h.handleAddTag)

	// remove_tag - Remove a tag from an event
	h.addAnnotationTool(mcp.NewTool("remove_tag",
		mcp.WithDescription("Remove an agent tag from an event. A tag an analyst added stays. The reply's removed and status (removed or unchanged) say whether anything was removed."),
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
		mcp.WithDescription("Add a tag to multiple events at once. Max 100 events per request. The reply lists every distinct event ID under results with its status: applied, unchanged, failed (with the reason in error), not_found, or invalid."),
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
	for _, tag := range sortedCountNames(counts) {
		result = append(result, tagCount{Tag: tag, Count: counts[tag]})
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

	tag, errResult := normalizeTextArgument("tag", mcp.ParseString(request, "tag", ""), storage.NormalizeTag)
	if errResult != nil {
		return errResult, nil
	}

	if errResult := h.validateEventID(ctx, eventID); errResult != nil {
		return errResult, nil
	}

	category := mcp.ParseString(request, "category", storage.AnnotationCategoryAgent)
	if category == "" {
		category = storage.AnnotationCategoryAgent
	}

	provenance, hasProvenance, provenanceError := parseAnnotationProvenance(request)
	if provenanceError != nil {
		return provenanceError, nil
	}
	var added bool
	var err error
	if hasProvenance {
		added, err = h.annotations.AddTagWithProvenanceIfMissing(eventID, tag, provenance)
		category = storage.AnnotationCategoryAgent
	} else {
		added, err = h.annotations.AddTagIfMissing(eventID, tag, category)
	}
	if err != nil {
		return toolError("Failed to add tag", map[string]interface{}{"details": err.Error()}), nil
	}
	status, message := itemApplied, fmt.Sprintf("Tag '%s' (category: %s) added to event %s", tag, category, eventID)
	if !added {
		status, message = itemUnchanged, fmt.Sprintf("Event %s already carries tag '%s' (category: %s); it was not added again", eventID, tag, category)
		if hasProvenance {
			message += fmt.Sprintf(", and its attribution to run %s was recorded", provenance.RunID)
		}
	}

	return toolResult(map[string]interface{}{
		"success":  true,
		"event_id": eventID,
		"tag":      tag,
		"category": category,
		"added":    added,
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

// handleRemoveTag handles the remove_tag tool
func (h *Handler) handleRemoveTag(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}

	// The tag is trimmed as add_tag trims it, also for the reply.
	tag := storage.TrimTag(mcp.ParseString(request, "tag", ""))
	if tag == "" {
		return toolError("tag is required"), nil
	}

	removed, err := h.annotations.DeleteTagWithCategoryIfPresent(eventID, tag, storage.AnnotationCategoryAgent)
	if err != nil {
		return toolError("Failed to remove tag", map[string]interface{}{"details": err.Error()}), nil
	}

	return removeResult(removed,
		fmt.Sprintf("Tag '%s' removed from event %s", tag, eventID),
		fmt.Sprintf("Event %s has no agent tag '%s'; nothing was removed. remove_tag removes only tags added by an agent; an analyst's tag stays.", eventID, tag),
		map[string]interface{}{"event_id": eventID, "tag": tag},
	), nil
}

// handleGetEventsByTags handles the get_events_by_tags tool
func (h *Handler) handleGetEventsByTags(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	tags, errResult := parseStrictStringArray(request, "tags")
	if errResult != nil {
		return errResult, nil
	}
	if len(tags) == 0 {
		return toolError("tags is required"), nil
	}

	logic := mcp.ParseString(request, "logic", "or")
	if logic != "and" && logic != "or" {
		logic = "or"
	}

	limit, errResult := parsePositiveBoundedArgument(request, "limit", DefaultLimit, MaxLimit)
	if errResult != nil {
		return errResult, nil
	}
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

	events, err := h.eventResponses(ctx, result.Events)
	if err != nil {
		return annotationLoadError(err), nil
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

	tag, errResult := normalizeTextArgument("tag", mcp.ParseString(request, "tag", ""), storage.NormalizeTag)
	if errResult != nil {
		return errResult, nil
	}

	category := mcp.ParseString(request, "category", storage.AnnotationCategoryAgent)
	if category == "" {
		category = storage.AnnotationCategoryAgent
	}

	outcome, err := h.writeEach(ctx, eventIDs, func(eventID string) (bool, error) {
		return h.annotations.AddTagIfMissing(eventID, tag, category)
	})
	if err != nil {
		// A failed check is not evidence that an event is missing, and nothing
		// has been written yet.
		return toolError("Failed to verify event_ids; nothing was tagged", map[string]interface{}{"details": err.Error()}), nil
	}
	return outcome.toolResult(fmt.Sprintf("Tag '%s' was not added to any of the events", tag), map[string]interface{}{"tag": tag}), nil
}
