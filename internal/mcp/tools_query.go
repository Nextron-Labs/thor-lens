package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// registerQueryTools registers event query tools
func (h *Handler) registerQueryTools() {
	// search_events - Main search tool with comprehensive filtering
	h.addTool(mcp.NewTool("search_events",
		mcp.WithDescription("Search timeline events with filters. Returns paginated results with annotations."),
		mcp.WithString("query", mcp.Description("Text search on object IDs, titles, entities, raw object data, and source/reference paths (case-insensitive)")),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601 format, e.g., 2024-01-15T00:00:00Z)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601 format)")),
		mcp.WithString("object_type", mcp.Description("Filter by object type (e.g., File, Process, WinEventLog)")),
		mcp.WithString("time_kinds", mcp.Description("Comma-separated time_kind filter (e.g., CREATED,MODIFIED)")),
		mcp.WithNumber("min_score", mcp.Description("Minimum detection score (0-100)"), mcp.Min(0), mcp.Max(100)),
		mcp.WithNumber("max_score", mcp.Description("Optional inclusive maximum detection score (0-100); use 0 to retrieve unscored evidence"), mcp.Min(0), mcp.Max(100)),
		mcp.WithBoolean("include_untimed", mcp.Description("Include untimed evidence even when from/to filters are present (default false)")),
		mcp.WithString("hostname", mcp.Description("Filter by hostname (for multi-host cases)")),
		mcp.WithString("scan_states", mcp.Description("Comma-separated scan lifecycle filter: receiving, complete, partial, unknown")),
		mcp.WithString("scan_state_mode", mcp.Description("Scan-state filter mode: include (default) or exclude"), mcp.Enum("include", "exclude")),
		mcp.WithString("sort_by", mcp.Description("Result order: timestamp (default), score, observation, or discovery (fixed host-diverse forensic relevance order)"), mcp.Enum("timestamp", "score", "observation", "discovery")),
		mcp.WithBoolean("sort_descending", mcp.Description("Sort timestamp, score, or observation highest/newest first (default false); the fixed discovery order ignores this option")),
		mcp.WithString("data_version", mcp.Description("Optional data version returned by the first page; rejects pagination across a changed live-case snapshot")),
		mcp.WithString("exclusion_version", mcp.Description("Optional exclusion-filter version returned by the first page; rejects pagination after filters change")),
		mcp.WithNumber("limit", mcp.Description("Maximum results to return (default 100, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		mcp.WithNumber("offset", mcp.Description("Pagination offset (default 0)"), integerArgument(), mcp.Min(0)),
	), h.handleSearchEvents)

	// get_event - Get full event detail by ID
	h.addTool(mcp.NewTool("get_event",
		mcp.WithDescription("Get full details of a specific event including raw JSON data and comments."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID to retrieve")),
		withMaxRawBytes(),
	), h.handleGetEvent)

	// get_events_by_ids - Get multiple events by their IDs
	h.addTool(mcp.NewTool("get_events_by_ids",
		mcp.WithDescription("Get multiple events by their IDs. Max 50 events per request."),
		mcp.WithArray("event_ids", mcp.Required(), mcp.Description("Array of event IDs to retrieve"), mcp.WithStringItems()),
		withMaxRawBytes(),
	), h.handleGetEventsByIDs)

	// get_events_around_time - Get events within a time window
	h.addTool(mcp.NewTool("get_events_around_time",
		mcp.WithDescription("Get events within a time window around a specific timestamp or event ID. Useful for temporal correlation. Saved exclusion filters hide neighbors, never the event_id pivot."),
		mcp.WithString("timestamp", mcp.Description("Center timestamp (ISO 8601 format)")),
		mcp.WithString("event_id", mcp.Description("Event ID to use as the center timestamp")),
		mcp.WithNumber("window_minutes", mcp.Description("Time window in minutes in each direction (default 30, max 5256000 = ten years)"), integerArgument(), mcp.Min(1), mcp.Max(maxWindowMinutes)),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 50, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		respectExclusionsArgument(),
	), h.handleGetEventsAroundTime)

	// get_hostname_counts - Get event counts by hostname
	h.addTool(mcp.NewTool("get_hostname_counts",
		mcp.WithDescription("Get timeline-row counts grouped by hostname, with population_context warning that incomplete scans are not negative evidence."),
		respectExclusionsArgument(),
	), h.handleGetHostnameCounts)

	// get_high_score_events - Get events with high detection scores
	h.addTool(mcp.NewTool("get_high_score_events",
		mcp.WithDescription("Get events with high detection scores. Useful for finding suspicious activity."),
		mcp.WithNumber("min_score", mcp.Description("Minimum score threshold (default 50)"), mcp.Min(0), mcp.Max(100)),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 100, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		mcp.WithNumber("offset", mcp.Description("Pagination offset (default 0)"), integerArgument(), mcp.Min(0)),
		respectExclusionsArgument(),
	), h.handleGetHighScoreEvents)
}

// handleSearchEvents handles the search_events tool
func (h *Handler) handleSearchEvents(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	snapshot, err := h.querySnapshot(ctx)
	if err != nil {
		return toolError("case metadata is unavailable"), nil
	}
	if rawVersion := strings.TrimSpace(mcp.ParseString(request, "data_version", "")); rawVersion != "" {
		expectedVersion, parseErr := strconv.ParseUint(rawVersion, 10, 64)
		if parseErr != nil || expectedVersion == 0 {
			return toolError("data_version must be a positive integer"), nil
		}
		if expectedVersion != snapshot.generation {
			return toolError("case data changed; restart pagination", map[string]interface{}{
				"data_version": snapshot.generation,
			}), nil
		}
	}
	requestedLimit, errResult := parsePositiveBoundedArgument(request, "limit", DefaultLimit, MaxLimit)
	if errResult != nil {
		return errResult, nil
	}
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
	sortBy := strings.ToLower(strings.TrimSpace(mcp.ParseString(request, "sort_by", "timestamp")))
	if sortBy != "timestamp" && sortBy != "score" && sortBy != "observation" && sortBy != "discovery" {
		return toolError("sort_by must be timestamp, score, observation, or discovery"), nil
	}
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
		SortBy:                sortBy,
		SortDescending:        mcp.ParseBoolean(request, "sort_descending", false),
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
	if rawStates := mcp.ParseString(request, "scan_states", ""); rawStates != "" {
		states := strings.Split(rawStates, ",")
		for index := range states {
			states[index] = strings.ToLower(strings.TrimSpace(states[index]))
			if !storage.ValidScanState(states[index]) {
				return toolError("scan_states must contain only receiving, complete, partial, or unknown"), nil
			}
		}
		mode := strings.TrimSpace(mcp.ParseString(request, "scan_state_mode", "include"))
		if mode != "include" && mode != "exclude" {
			return toolError("scan_state_mode must be include or exclude"), nil
		}
		filter.Scan = snapshot.scanStates.ResolveFilter(states, mode == "exclude")
	}

	// Get exclusion patterns
	patterns, err := h.annotations.GetExclusionPatterns()
	if err != nil {
		return toolError("Failed to load exclusion filters", map[string]interface{}{"details": err.Error()}), nil
	}
	exclusionVersion := exclusionPatternsVersion(patterns)
	if expected := strings.TrimSpace(mcp.ParseString(request, "exclusion_version", "")); expected != "" && expected != exclusionVersion {
		return toolError("exclusion filters changed; restart pagination", map[string]interface{}{
			"exclusion_version": exclusionVersion,
		}), nil
	}
	filter.ExclusionPatterns = patterns

	// Execute query
	result, err := h.query.GetEventsContext(ctx, filter)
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
		if err := h.enrichWithAnnotations(ctx, &result.Events[i]); err != nil {
			return annotationLoadError(err), nil
		}
		events = append(events, toEventResponse(&result.Events[i]))
	}

	response := map[string]interface{}{
		"events":            events,
		"count":             len(events),
		"offset":            offset,
		"limit":             requestedLimit,
		"has_more":          hasMore,
		"data_version":      snapshot.generation,
		"exclusion_version": exclusionVersion,
	}
	if hasMore {
		response["next_offset"] = offset + len(events)
	}

	return toolResult(response), nil
}

func exclusionPatternsVersion(patterns []string) string {
	stable := append([]string(nil), patterns...)
	sort.Strings(stable)
	encoded, _ := json.Marshal(stable)
	sum := sha256.Sum256(encoded)
	return fmt.Sprintf("%x", sum)
}

// handleGetEvent handles the get_event tool
func (h *Handler) handleGetEvent(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}

	event, err := h.query.GetEventDetailContext(ctx, eventID)
	if err != nil {
		return eventLookupError(eventID, err), nil
	}

	// Detail reads include complete comments, attribution, and the current
	// human case disposition. Do not silently analyze without that context.
	if err := h.enrichEventDetail(ctx, event); err != nil {
		return toolError("Failed to load event annotations", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(toEventDetailResponse(event, maxRawBytes(request))), nil
}

// handleGetEventsByIDs handles the get_events_by_ids tool
func (h *Handler) handleGetEventsByIDs(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventIDs, errResult := parseStrictStringArray(request, "event_ids")
	if errResult != nil {
		return errResult, nil
	}
	if len(eventIDs) == 0 {
		return toolError("event_ids is required"), nil
	}
	if len(eventIDs) > MaxEventIDs {
		return toolError(fmt.Sprintf("Maximum %d event IDs allowed per request", MaxEventIDs)), nil
	}
	maxRaw := maxRawBytes(request)

	// One statement reads every requested event. A failed read is not
	// evidence that the events are missing.
	details, err := h.query.GetEventDetailsContext(ctx, eventIDs)
	if err != nil {
		return toolError("Failed to load events", map[string]interface{}{"details": err.Error()}), nil
	}

	// Answer in request order, each event and each missing ID once.
	events := make([]EventDetailResponse, 0, len(details))
	notFound := make([]string, 0)
	listed := make(map[string]bool, len(eventIDs))
	for _, id := range eventIDs {
		if listed[id] {
			continue
		}
		listed[id] = true
		event, ok := details[id]
		if !ok {
			notFound = append(notFound, id)
			continue
		}
		if err := h.enrichEventDetail(ctx, event); err != nil {
			return toolError("Failed to load event annotations", map[string]interface{}{
				"event_id": id,
				"details":  err.Error(),
			}), nil
		}
		events = append(events, toEventDetailResponse(event, maxRaw))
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
		event, err := h.query.GetEventDetailContext(ctx, eventID)
		if err != nil {
			return eventLookupError(eventID, err), nil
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
	limit, errResult := parsePositiveBoundedArgument(request, "limit", 50, MaxLimit)
	if errResult != nil {
		return errResult, nil
	}
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}

	// Calculate time range
	from := ts.Add(-time.Duration(windowMinutes) * time.Minute)
	to := ts.Add(time.Duration(windowMinutes) * time.Minute)

	result, err := h.query.GetEventsAroundTimeExcludingContext(ctx, ts, from, to, eventID, limit, patterns)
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
		"total":              result.Total,
		"has_more":           result.HasMore,
		"center":             timestamp,
		"window_minutes":     windowMinutes,
		"from":               from.Format(time.RFC3339Nano),
		"to":                 to.Format(time.RFC3339Nano),
		"exclusions_applied": len(patterns) > 0,
	}), nil
}

// handleGetHighScoreEvents handles the get_high_score_events tool
func (h *Handler) handleGetHighScoreEvents(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	minScore := mcp.ParseFloat64(request, "min_score", 50)
	if minScore < 0 || minScore > 100 {
		return toolError("min_score must be between 0 and 100"), nil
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

	filter := storage.EventsFilter{
		MinScore:          minScore,
		ExclusionPatterns: patterns,
		SortBy:            "score",
		SortDescending:    true,
		Limit:             limit + 1,
		Offset:            offset,
	}

	result, err := h.query.GetEventsContext(ctx, filter)
	if err != nil {
		return toolError("Failed to get high score events", map[string]interface{}{"details": err.Error()}), nil
	}

	hasMore := len(result.Events) > limit
	if hasMore {
		result.Events = result.Events[:limit]
	}

	events := make([]EventResponse, 0, len(result.Events))
	for i := range result.Events {
		if err := h.enrichWithAnnotations(ctx, &result.Events[i]); err != nil {
			return annotationLoadError(err), nil
		}
		events = append(events, toEventResponse(&result.Events[i]))
	}

	response := map[string]interface{}{
		"events":             events,
		"count":              len(events),
		"min_score":          minScore,
		"offset":             offset,
		"limit":              limit,
		"has_more":           hasMore,
		"exclusions_applied": len(patterns) > 0,
	}
	if hasMore {
		response["next_offset"] = offset + len(events)
	}

	return toolResult(response), nil
}

// handleGetHostnameCounts handles the get_hostname_counts tool
func (h *Handler) handleGetHostnameCounts(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}
	counts, err := h.query.GetHostnameCountsContext(ctx, patterns)
	if err != nil {
		return toolError("Failed to get hostname counts", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(map[string]interface{}{
		"hostname_counts":    counts,
		"total_hostnames":    len(counts),
		"count_basis":        "timeline_rows",
		"population_note":    "These are timeline-row counts, not host prevalence or completed-scan denominators.",
		"exclusions_applied": len(patterns) > 0,
		"population_context": h.populationContext(ctx),
	}), nil
}
