package mcp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// registerQueryTools registers event query tools
func (h *Handler) registerQueryTools() {
	// search_events - Main search tool with comprehensive filtering
	h.server.AddTool(mcp.NewTool("search_events",
		mcp.WithDescription("Search timeline events with filters. Returns paginated results with annotations."),
		mcp.WithString("query", mcp.Description("Text search on object IDs, titles, entities, raw object data, and source/reference paths (case-insensitive)")),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601 format, e.g., 2024-01-15T00:00:00Z)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601 format)")),
		mcp.WithString("object_type", mcp.Description("Filter by object type (e.g., File, Process, WinEventLog)")),
		mcp.WithString("time_kinds", mcp.Description("Comma-separated time_kind filter (e.g., CREATED,MODIFIED)")),
		mcp.WithNumber("min_score", mcp.Description("Minimum detection score (0-100)")),
		mcp.WithNumber("max_score", mcp.Description("Optional inclusive maximum detection score (0-100); use 0 to retrieve unscored evidence")),
		mcp.WithBoolean("include_untimed", mcp.Description("Include untimed evidence even when from/to filters are present (default false)")),
		mcp.WithString("hostname", mcp.Description("Filter by hostname (for multi-host cases)")),
		mcp.WithNumber("limit", mcp.Description("Maximum results to return (default 100, max 500)")),
		mcp.WithNumber("offset", mcp.Description("Pagination offset (default 0)")),
	), h.handleSearchEvents)

	// get_event - Get full event detail by ID
	h.server.AddTool(mcp.NewTool("get_event",
		mcp.WithDescription("Get full details of a specific event including raw JSON data and comments."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID to retrieve")),
	), h.handleGetEvent)

	// get_events_by_ids - Get multiple events by their IDs
	h.server.AddTool(mcp.NewTool("get_events_by_ids",
		mcp.WithDescription("Get multiple events by their IDs. Max 50 events per request."),
		mcp.WithArray("event_ids", mcp.Required(), mcp.Description("Array of event IDs to retrieve")),
	), h.handleGetEventsByIDs)

	// get_events_around_time - Get events within a time window
	h.server.AddTool(mcp.NewTool("get_events_around_time",
		mcp.WithDescription("Get events within a time window around a specific timestamp or event ID. Useful for temporal correlation."),
		mcp.WithString("timestamp", mcp.Description("Center timestamp (ISO 8601 format)")),
		mcp.WithString("event_id", mcp.Description("Event ID to use as the center timestamp")),
		mcp.WithNumber("window_minutes", mcp.Description("Time window in minutes (default 30, each direction)")),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 50, max 500)")),
	), h.handleGetEventsAroundTime)

	// get_hostname_counts - Get event counts by hostname
	h.server.AddTool(mcp.NewTool("get_hostname_counts",
		mcp.WithDescription("Get event counts grouped by hostname. Useful for multi-host cases to see which hosts have data."),
	), h.handleGetHostnameCounts)

	// get_high_score_events - Get events with high detection scores
	h.server.AddTool(mcp.NewTool("get_high_score_events",
		mcp.WithDescription("Get events with high detection scores. Useful for finding suspicious activity."),
		mcp.WithNumber("min_score", mcp.Description("Minimum score threshold (default 50)")),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 100, max 500)")),
		mcp.WithNumber("offset", mcp.Description("Pagination offset (default 0)")),
	), h.handleGetHighScoreEvents)
}

// handleSearchEvents handles the search_events tool
func (h *Handler) handleSearchEvents(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	requestedLimit := clampLimit(mcp.ParseInt(request, "limit", DefaultLimit), MaxLimit)
	offset := mcp.ParseInt(request, "offset", 0)
	if offset < 0 {
		return toolError("offset must be zero or greater"), nil
	}
	minScore := mcp.ParseFloat64(request, "min_score", 0)
	if minScore < 0 || minScore > 100 {
		return toolError("min_score must be between 0 and 100"), nil
	}
	var maxScore *float64
	if mcp.ParseArgument(request, "max_score", nil) != nil {
		parsed := mcp.ParseFloat64(request, "max_score", -1)
		if parsed < 0 || parsed > 100 {
			return toolError("max_score must be between 0 and 100"), nil
		}
		if minScore > parsed {
			return toolError("min_score must be less than or equal to max_score"), nil
		}
		maxScore = &parsed
	}

	// Build filter
	includeUntimed := mcp.ParseBoolean(request, "include_untimed", false)
	filter := storage.EventsFilter{
		From:                  mcp.ParseString(request, "from", ""),
		To:                    mcp.ParseString(request, "to", ""),
		ObjectType:            mcp.ParseString(request, "object_type", ""),
		Search:                mcp.ParseString(request, "query", ""),
		MinScore:              minScore,
		MaxScore:              maxScore,
		IncludeUntimed:        includeUntimed,
		IncludeUntimedInRange: includeUntimed,
		Hostname:              mcp.ParseString(request, "hostname", ""),
		Limit:                 requestedLimit + 1,
		Offset:                offset,
	}

	// Parse time_kinds
	if timeKinds := mcp.ParseString(request, "time_kinds", ""); timeKinds != "" {
		filter.TimeKinds = strings.Split(timeKinds, ",")
		for i := range filter.TimeKinds {
			filter.TimeKinds[i] = strings.TrimSpace(filter.TimeKinds[i])
		}
	}

	// Get exclusion patterns
	patterns, err := h.annotations.GetExclusionPatterns()
	if err == nil {
		filter.ExclusionPatterns = patterns
	}

	// Execute query
	result, err := h.query.GetEvents(filter)
	if err != nil {
		return toolError("Failed to search events", map[string]interface{}{"details": err.Error()}), nil
	}

	hasMore := len(result.Events) > requestedLimit
	if hasMore {
		result.Events = result.Events[:requestedLimit]
	}

	// Enrich with annotations
	events := make([]EventResponse, 0, len(result.Events))
	for i := range result.Events {
		h.enrichWithAnnotations(&result.Events[i])
		events = append(events, toEventResponse(&result.Events[i]))
	}

	response := map[string]interface{}{
		"events":   events,
		"count":    len(events),
		"offset":   offset,
		"limit":    requestedLimit,
		"has_more": hasMore,
	}
	if hasMore {
		response["next_offset"] = offset + len(events)
	}

	return toolResult(response), nil
}

// handleGetEvent handles the get_event tool
func (h *Handler) handleGetEvent(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}

	event, err := h.query.GetEventDetail(eventID)
	if err != nil {
		return toolError("Event not found", map[string]interface{}{"event_id": eventID}), nil
	}

	// Detail reads include complete comments, attribution, and the current
	// human case disposition. Do not silently analyze without that context.
	if err := h.enrichEventDetail(event); err != nil {
		return toolError("Failed to load event annotations", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(toEventDetailResponse(event)), nil
}

// handleGetEventsByIDs handles the get_events_by_ids tool
func (h *Handler) handleGetEventsByIDs(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventIDs := parseStringArray(request, "event_ids")
	if len(eventIDs) == 0 {
		return toolError("event_ids is required"), nil
	}
	if len(eventIDs) > MaxEventIDs {
		return toolError(fmt.Sprintf("Maximum %d event IDs allowed per request", MaxEventIDs)), nil
	}

	events := make([]EventDetailResponse, 0, len(eventIDs))
	notFound := make([]string, 0)

	for _, id := range eventIDs {
		event, err := h.query.GetEventDetail(id)
		if err != nil {
			notFound = append(notFound, id)
			continue
		}
		if err := h.enrichEventDetail(event); err != nil {
			return toolError("Failed to load event annotations", map[string]interface{}{
				"event_id": id,
				"details":  err.Error(),
			}), nil
		}
		events = append(events, toEventDetailResponse(event))
	}

	response := map[string]interface{}{
		"events": events,
		"count":  len(events),
	}
	if len(notFound) > 0 {
		response["not_found"] = notFound
	}

	return toolResult(response), nil
}

// handleGetEventsAroundTime handles the get_events_around_time tool
func (h *Handler) handleGetEventsAroundTime(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	timestamp := mcp.ParseString(request, "timestamp", "")
	eventID := mcp.ParseString(request, "event_id", "")
	if timestamp == "" && eventID == "" {
		return toolError("timestamp or event_id is required"), nil
	}

	var pivotTimestamp time.Time
	if eventID != "" {
		event, err := h.query.GetEventDetail(eventID)
		if err != nil {
			return toolError("Event not found", map[string]interface{}{"event_id": eventID}), nil
		}
		if event.TimeKind == "UNTIMED" || event.TsPrecision == "none" {
			return toolError("Event is untimed; temporal correlation requires a timestamp", map[string]interface{}{"event_id": eventID}), nil
		}
		pivotTimestamp = event.Ts
		if timestamp == "" {
			timestamp = pivotTimestamp.Format(time.RFC3339Nano)
		}
	}

	// Parse timestamp
	ts, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		return toolError("Invalid timestamp format", map[string]interface{}{"expected": "ISO 8601 / RFC3339"}), nil
	}
	if eventID != "" && !pivotTimestamp.Equal(ts) {
		return toolError("timestamp does not match event timestamp", map[string]interface{}{
			"event_id":        eventID,
			"event_timestamp": pivotTimestamp.Format(time.RFC3339Nano),
			"timestamp":       timestamp,
		}), nil
	}

	windowMinutes := mcp.ParseInt(request, "window_minutes", 30)
	if windowMinutes <= 0 {
		return toolError("window_minutes must be greater than zero"), nil
	}
	limit := clampLimit(mcp.ParseInt(request, "limit", 50), MaxLimit)

	// Calculate time range
	from := ts.Add(-time.Duration(windowMinutes) * time.Minute)
	to := ts.Add(time.Duration(windowMinutes) * time.Minute)

	result, err := h.query.GetEventsAroundTime(ts, from, to, eventID, limit)
	if err != nil {
		return toolError("Failed to get events", map[string]interface{}{"details": err.Error()}), nil
	}

	events := make([]EventResponse, 0, len(result.Events))
	for i := range result.Events {
		h.enrichWithAnnotations(&result.Events[i])
		events = append(events, toEventResponse(&result.Events[i]))
	}

	return toolResult(map[string]interface{}{
		"events":         events,
		"count":          len(events),
		"total":          result.Total,
		"has_more":       result.HasMore,
		"center":         timestamp,
		"window_minutes": windowMinutes,
		"from":           from.Format(time.RFC3339Nano),
		"to":             to.Format(time.RFC3339Nano),
	}), nil
}

// handleGetHighScoreEvents handles the get_high_score_events tool
func (h *Handler) handleGetHighScoreEvents(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	minScore := mcp.ParseFloat64(request, "min_score", 50)
	if minScore < 0 || minScore > 100 {
		return toolError("min_score must be between 0 and 100"), nil
	}
	limit := clampLimit(mcp.ParseInt(request, "limit", DefaultLimit), MaxLimit)
	offset := mcp.ParseInt(request, "offset", 0)
	if offset < 0 {
		return toolError("offset must be zero or greater"), nil
	}

	filter := storage.EventsFilter{
		MinScore:       minScore,
		SortBy:         "score",
		SortDescending: true,
		Limit:          limit + 1,
		Offset:         offset,
	}

	result, err := h.query.GetEvents(filter)
	if err != nil {
		return toolError("Failed to get high score events", map[string]interface{}{"details": err.Error()}), nil
	}

	hasMore := len(result.Events) > limit
	if hasMore {
		result.Events = result.Events[:limit]
	}

	events := make([]EventResponse, 0, len(result.Events))
	for i := range result.Events {
		h.enrichWithAnnotations(&result.Events[i])
		events = append(events, toEventResponse(&result.Events[i]))
	}

	response := map[string]interface{}{
		"events":    events,
		"count":     len(events),
		"min_score": minScore,
		"offset":    offset,
		"limit":     limit,
		"has_more":  hasMore,
	}
	if hasMore {
		response["next_offset"] = offset + len(events)
	}

	return toolResult(response), nil
}

// handleGetHostnameCounts handles the get_hostname_counts tool
func (h *Handler) handleGetHostnameCounts(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	counts, err := h.query.GetHostnameCounts()
	if err != nil {
		return toolError("Failed to get hostname counts", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(map[string]interface{}{
		"hostname_counts": counts,
		"total_hostnames": len(counts),
	}), nil
}
