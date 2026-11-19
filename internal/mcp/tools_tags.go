package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// registerTagTools registers tag management tools
func (h *Handler) registerTagTools() {
	// list_tags - List all tags with usage counts
	h.addAnnotationTool(mcp.NewTool("list_tags", append([]mcp.ToolOption{
		mcp.WithDescription("List the tags with their usage counts, the most used first, a page at a time. Shows how events have been categorized. Before adding a tag, reuse a listed tag for the same finding rather than a new spelling."),
	}, listPagingArguments()...)...), h.handleListTags)

	// get_event_tags - Get tags for a specific event. It checks the event
	// against the case, so it takes a query-generation lease.
	h.addTool(mcp.NewTool("get_event_tags",
		mcp.WithDescription("Get all tags assigned to a specific event. An event_id that names no event of the case is an error."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID")),
	), h.handleGetEventTags)

	// add_tag - Add a tag to an event
	addTagOptions := []mcp.ToolOption{
		mcp.WithDescription("Add a tag to an event. Tags help categorize and filter events. " + canonicalTagHint + " The reply's tag is the stored tag, and requested_tag the tag as sent when the two differ. The reply's added and status (applied or unchanged) say whether this call added the tag."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID to tag")),
		mcp.WithString("tag", mcp.Required(), mcp.Description("The tag to add (e.g., 'suspicious', 'ioc', 'reviewed')")),
		agentCategoryArgument(),
	}
	addTagOptions = append(addTagOptions, annotationProvenanceToolOptions()...)
	h.addTool(mcp.NewTool("add_tag", addTagOptions...), h.handleAddTag)

	// remove_tag - Remove a tag from an event
	h.addAnnotationTool(mcp.NewTool("remove_tag",
		mcp.WithDescription("Remove an agent tag from an event. A tag an analyst added stays. The tag is removed as sent and in its canonical form (see add_tag). The reply's removed and status (removed or unchanged) say whether anything was removed."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID")),
		mcp.WithString("tag", mcp.Required(), mcp.Description("The tag to remove")),
	), h.handleRemoveTag)

	// get_events_by_tags - Get events with specified tags
	h.addTool(mcp.NewTool("get_events_by_tags",
		mcp.WithDescription("Get events that have specified tags, in timeline order, a page at a time. Supports AND/OR logic for multiple tags. Each tag matches as sent and in its canonical form (see add_tag)."),
		mcp.WithArray("tags", mcp.Required(), mcp.Description("Array of tags to search for"), mcp.WithStringItems()),
		mcp.WithString("logic", mcp.Description("Tag matching logic: 'or' (any tag) or 'and' (all tags). Default: 'or'"), mcp.Enum("or", "and")),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 100, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		mcp.WithNumber("offset", mcp.Description("Pagination offset (default 0)"), integerArgument(), mcp.Min(0)),
		respectExclusionsArgument(),
	), h.handleGetEventsByTags)

	// bulk_add_tag - Add a tag to multiple events
	h.addTool(mcp.NewTool("bulk_add_tag",
		mcp.WithDescription("Add a tag to multiple events at once. Max 100 events per request. "+canonicalTagReference+" The reply's tag is the stored tag, and requested_tag the tag as sent when the two differ. The reply lists every distinct event ID under results with its status: applied, unchanged, failed (with the reason in error), not_found, or invalid."),
		mcp.WithArray("event_ids", mcp.Required(), mcp.Description("Array of event IDs to tag"), mcp.WithStringItems()),
		mcp.WithString("tag", mcp.Required(), mcp.Description("The tag to add")),
		agentCategoryArgument(),
	), h.handleBulkAddTag)
}

// agentCategoryArgument declares the category argument of add_tag and
// bulk_add_tag. MCP tags are always agent tags: a human tag counts as analyst
// work in the Actionable lane, passes the dismissed-event guard, stays when a
// run is rolled back and cannot be removed through MCP, and nothing tells
// whether an MCP caller is a person. The argument stays so that callers that
// send "agent" keep working.
func agentCategoryArgument() mcp.ToolOption {
	return mcp.WithString("category",
		mcp.Description("Tag category. Only 'agent', the default: MCP tags are always agent tags, and an analyst adds human tags in the web interface."),
		mcp.Enum(storage.AnnotationCategoryAgent))
}

// tagCategoryArgument returns the category of an add_tag or bulk_add_tag
// call, which must be agent. The schema already refuses other values; this
// keeps the handler from writing a human tag if a caller bypasses it.
func tagCategoryArgument(request mcp.CallToolRequest) (string, *mcp.CallToolResult) {
	category := strings.TrimSpace(mcp.ParseString(request, "category", storage.AnnotationCategoryAgent))
	if category == "" || strings.EqualFold(category, storage.AnnotationCategoryAgent) {
		return storage.AnnotationCategoryAgent, nil
	}
	return "", toolError("category must be 'agent': MCP tags are always agent tags, and an analyst adds human tags in the web interface",
		map[string]interface{}{"argument": "category", "allowed_values": []string{storage.AnnotationCategoryAgent}})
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

	page, response, errResult := pageList(request, result)
	if errResult != nil {
		return errResult, nil
	}
	response["tags"] = page
	response["total_tags"] = len(result)
	return toolResult(response), nil
}

// handleGetEventTags handles the get_event_tags tool
func (h *Handler) handleGetEventTags(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}
	if errResult := h.validateEventID(ctx, eventID); errResult != nil {
		return errResult, nil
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

	tag, requested, errResult := normalizeTagArgument("tag", mcp.ParseString(request, "tag", ""))
	if errResult != nil {
		return errResult, nil
	}

	if errResult := h.validateEventID(ctx, eventID); errResult != nil {
		return errResult, nil
	}

	category, errResult := tagCategoryArgument(request)
	if errResult != nil {
		return errResult, nil
	}

	provenance, hasProvenance, provenanceError := h.parseAnnotationProvenance(request)
	if provenanceError != nil {
		return provenanceError, nil
	}
	var added bool
	var err error
	if hasProvenance {
		added, err = h.annotations.AddTagWithProvenanceIfMissing(eventID, tag, provenance)
	} else {
		added, err = h.annotations.AddTagIfMissing(eventID, tag, category)
	}
	if err != nil {
		return toolError("Failed to add tag", map[string]interface{}{"details": err.Error()}), nil
	}
	described := "category: " + category
	if requested != tag {
		described += fmt.Sprintf(", sent as '%s'", requested)
	}
	status, message := itemApplied, fmt.Sprintf("Tag '%s' (%s) added to event %s", tag, described, eventID)
	if !added {
		status, message = itemUnchanged, fmt.Sprintf("Event %s already carries tag '%s' (%s); it was not added again", eventID, tag, described)
		if hasProvenance {
			message += fmt.Sprintf(", and its attribution to run %s was recorded", provenance.RunID)
		}
	}

	response := map[string]interface{}{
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
	}
	if requested != tag {
		response["requested_tag"] = requested
	}
	return toolResult(response), nil
}

// handleRemoveTag handles the remove_tag tool
func (h *Handler) handleRemoveTag(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}

	// The tag is trimmed as add_tag trims it, also for the reply, and goes in
	// the spelling sent and in the canonical form add_tag stores.
	spellings := tagSpellings(mcp.ParseString(request, "tag", ""))
	tag := spellings[0]
	if tag == "" {
		return toolError("tag is required"), nil
	}

	removed := false
	for _, spelling := range spellings {
		removedSpelling, err := h.annotations.DeleteTagWithCategoryIfPresent(eventID, spelling, storage.AnnotationCategoryAgent)
		if err != nil {
			return toolError("Failed to remove tag", map[string]interface{}{"details": err.Error()}), nil
		}
		removed = removed || removedSpelling
	}

	named := fmt.Sprintf("'%s'", tag)
	if len(spellings) > 1 {
		named = fmt.Sprintf("'%s' or its canonical form '%s'", tag, spellings[1])
	}
	return removeResult(removed,
		fmt.Sprintf("Tag %s removed from event %s", named, eventID),
		fmt.Sprintf("Event %s has no agent tag %s; nothing was removed. remove_tag removes only tags added by an agent; an analyst's tag stays.", eventID, named),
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
	offset := mcp.ParseInt(request, "offset", 0)
	if offset < 0 {
		return toolError("offset must be zero or greater"), nil
	}
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}

	// Get event IDs matching the tags
	eventIDs, err := h.eventIDsByTags(tags, logic)
	if err != nil {
		return toolError("Failed to get events by tags", map[string]interface{}{"details": err.Error()}), nil
	}

	// Without tagged events there is nothing to query: an empty ID list would
	// select every event.
	page := eventPage{events: []EventResponse{}}
	if len(eventIDs) > 0 {
		// Query every tagged event, so the page follows the timeline, the
		// saved exclusion filters apply before it is cut, and the total counts
		// only the events that remain.
		filter := storage.EventsFilter{EventIDs: eventIDs, ExclusionPatterns: patterns}
		var failure *mcp.CallToolResult
		if page, failure = h.pageEventsCounted(ctx, filter, limit, offset, "Failed to get events"); failure != nil {
			return failure, nil
		}
	}

	response := page.fields(offset, limit)
	response["tags"] = tags
	response["logic"] = logic
	response["total_matches"] = page.total
	response["exclusions_applied"] = len(patterns) > 0
	return toolResult(response), nil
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

	tag, requested, errResult := normalizeTagArgument("tag", mcp.ParseString(request, "tag", ""))
	if errResult != nil {
		return errResult, nil
	}

	category, errResult := tagCategoryArgument(request)
	if errResult != nil {
		return errResult, nil
	}

	outcome, err := h.writeEach(ctx, eventIDs, func(eventID string) (bool, error) {
		return h.annotations.AddTagIfMissing(eventID, tag, category)
	})
	if err != nil {
		// A failed check is not evidence that an event is missing, and nothing
		// has been written yet.
		return toolError("Failed to verify event_ids; nothing was tagged", map[string]interface{}{"details": err.Error()}), nil
	}
	fields := map[string]interface{}{"tag": tag}
	if requested != tag {
		fields["requested_tag"] = requested
	}
	return outcome.toolResult(fmt.Sprintf("Tag '%s' was not added to any of the events", tag), fields), nil
}

// eventIDsByTags returns the events that carry the tags with logic "or" (any
// tag) or "and" (every tag), each tag in the spelling sent or in its canonical
// form.
func (h *Handler) eventIDsByTags(tags []string, logic string) ([]string, error) {
	groups := make([][]string, 0, len(tags))
	respelled := false
	for _, tag := range tags {
		spellings := tagSpellings(tag)
		if spellings[0] == "" {
			continue // GetEventIDsByTags ignores a blank tag too
		}
		groups = append(groups, spellings)
		respelled = respelled || len(spellings) > 1
	}
	if !respelled {
		return h.annotations.GetEventIDsByTags(tags, logic)
	}
	if logic != "and" {
		return h.annotations.GetEventIDsByTags(slices.Concat(groups...), "or")
	}
	var eventIDs []string
	for index, spellings := range groups {
		found, err := h.annotations.GetEventIDsByTags(spellings, "or")
		if err != nil {
			return nil, err
		}
		if index > 0 {
			kept := make(map[string]bool, len(found))
			for _, eventID := range found {
				kept[eventID] = true
			}
			found = slices.DeleteFunc(eventIDs, func(eventID string) bool { return !kept[eventID] })
		}
		if eventIDs = found; len(eventIDs) == 0 {
			break
		}
	}
	return eventIDs, nil
}
