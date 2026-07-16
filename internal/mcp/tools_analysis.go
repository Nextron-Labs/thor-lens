package mcp

import (
	"context"
	"fmt"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// registerAnalysisTools registers analysis helper tools
func (h *Handler) registerAnalysisTools() {
	// get_schema - Inspect normalized event schema
	h.server.AddTool(mcp.NewTool("get_schema",
		mcp.WithDescription("Get the normalized events schema exposed by THOR Lens."),
	), h.handleGetSchema)

	// get_top_entities - Find frequent entities
	h.server.AddTool(mcp.NewTool("get_top_entities",
		mcp.WithDescription("Get the most frequent non-empty entities, optionally filtered by object type or minimum score."),
		mcp.WithString("object_type", mcp.Description("Optional object type filter (e.g., file, process, registry value)")),
		mcp.WithNumber("min_score", mcp.Description("Optional minimum score threshold")),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 25, max 200)")),
	), h.handleGetTopEntities)

	// find_related_events - Find events related to a given event
	h.server.AddTool(mcp.NewTool("find_related_events",
		mcp.WithDescription("Find events related to a given event by entity match or temporal proximity. Useful for correlation and attack chain analysis."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID to find related events for")),
		mcp.WithNumber("time_window_minutes", mcp.Description("Time window in minutes for temporal correlation (default 60)")),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 50, max 500)")),
	), h.handleFindRelatedEvents)

	// summarize_time_range - Get a summary of events in a time range
	h.server.AddTool(mcp.NewTool("summarize_time_range",
		mcp.WithDescription("Get a summary of events in a time range including counts by type, score statistics, and notable events."),
		mcp.WithString("from", mcp.Required(), mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Required(), mcp.Description("End timestamp (ISO 8601)")),
	), h.handleSummarizeTimeRange)

	h.server.AddTool(mcp.NewTool("get_file_activity",
		mcp.WithDescription("Search file events with optional text, time range, and score filters."),
		mcp.WithString("query", mcp.Description("Text search across title, entity, and raw object")),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
		mcp.WithNumber("min_score", mcp.Description("Optional minimum score threshold")),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 100, max 500)")),
	), h.handleGetFileActivity)

	h.server.AddTool(mcp.NewTool("get_process_activity",
		mcp.WithDescription("Search process and process start events with optional text, time range, and score filters."),
		mcp.WithString("query", mcp.Description("Text search across title, entity, and raw object")),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
		mcp.WithNumber("min_score", mcp.Description("Optional minimum score threshold")),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 100, max 500)")),
	), h.handleGetProcessActivity)

	h.server.AddTool(mcp.NewTool("get_registry_activity",
		mcp.WithDescription("Search registry key/value events with optional text, time range, and score filters."),
		mcp.WithString("query", mcp.Description("Text search across title, entity, and raw object")),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
		mcp.WithNumber("min_score", mcp.Description("Optional minimum score threshold")),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 100, max 500)")),
	), h.handleGetRegistryActivity)
}

func (h *Handler) handleGetSchema(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	columns, err := h.query.GetSchema()
	if err != nil {
		return toolError("Failed to get schema", map[string]interface{}{"details": err.Error()}), nil
	}
	return toolResult(map[string]interface{}{
		"columns": columns,
		"count":   len(columns),
	}), nil
}

func (h *Handler) handleGetTopEntities(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	objectType := mcp.ParseString(request, "object_type", "")
	minScore := mcp.ParseFloat64(request, "min_score", 0)
	limit := mcp.ParseInt(request, "limit", 25)

	entities, err := h.query.GetTopEntities(objectType, minScore, limit)
	if err != nil {
		return toolError("Failed to get top entities", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(map[string]interface{}{
		"entities": entities,
		"count":    len(entities),
	}), nil
}

func (h *Handler) handleGetFileActivity(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return h.handleObjectActivity(request, []string{"file"})
}

func (h *Handler) handleGetProcessActivity(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return h.handleObjectActivity(request, []string{"process", "process start"})
}

func (h *Handler) handleGetRegistryActivity(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return h.handleObjectActivity(request, []string{"registry key", "registry value"})
}

func (h *Handler) handleObjectActivity(request mcp.CallToolRequest, objectTypes []string) (*mcp.CallToolResult, error) {
	limit := clampLimit(mcp.ParseInt(request, "limit", DefaultLimit), MaxLimit)
	minScore := mcp.ParseFloat64(request, "min_score", 0)
	if minScore < 0 || minScore > 100 {
		return toolError("min_score must be between 0 and 100"), nil
	}
	filter := storage.EventsFilter{
		From:           mcp.ParseString(request, "from", ""),
		To:             mcp.ParseString(request, "to", ""),
		ObjectTypes:    objectTypes,
		ObjectTypeMode: "include",
		Search:         mcp.ParseString(request, "query", ""),
		MinScore:       minScore,
		Limit:          limit + 1,
	}

	result, err := h.query.GetEvents(filter)
	if err != nil {
		return toolError("Failed to get activity", map[string]interface{}{"details": err.Error()}), nil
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

	return toolResult(map[string]interface{}{
		"events":       events,
		"count":        len(events),
		"object_types": objectTypes,
		"has_more":     hasMore,
	}), nil
}

// handleFindRelatedEvents handles the find_related_events tool
func (h *Handler) handleFindRelatedEvents(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}

	timeWindowMinutes := mcp.ParseInt(request, "time_window_minutes", 60)
	if timeWindowMinutes <= 0 {
		return toolError("time_window_minutes must be greater than zero"), nil
	}
	limit := clampLimit(mcp.ParseInt(request, "limit", 50), MaxLimit)

	// Get the source event
	sourceEvent, err := h.query.GetEventDetail(eventID)
	if err != nil {
		return toolError("Event not found", map[string]interface{}{"event_id": eventID}), nil
	}

	// Combine and deduplicate results
	seen := make(map[string]bool)
	seen[eventID] = true // Exclude the source event itself

	entityMatches := make([]EventResponse, 0)
	if sourceEvent.Entity != "" {
		entityResult, err := h.query.GetEvents(storage.EventsFilter{
			Search: sourceEvent.Entity,
			Limit:  limit,
		})
		if err != nil {
			return toolError("Failed to find entity-related events", map[string]interface{}{"details": err.Error()}), nil
		}
		for i := range entityResult.Events {
			if !seen[entityResult.Events[i].EventID] {
				seen[entityResult.Events[i].EventID] = true
				h.enrichWithAnnotations(&entityResult.Events[i])
				entityMatches = append(entityMatches, toEventResponse(&entityResult.Events[i]))
			}
		}
	}

	timeMatches := make([]EventResponse, 0)
	temporalSummary := map[string]interface{}{
		"events":         timeMatches,
		"count":          0,
		"window_minutes": timeWindowMinutes,
		"available":      false,
	}
	remaining := limit - len(entityMatches)
	if remaining > 0 && sourceEvent.TimeKind != "UNTIMED" && sourceEvent.TsPrecision != "none" {
		from := sourceEvent.Ts.Add(-time.Duration(timeWindowMinutes) * time.Minute)
		to := sourceEvent.Ts.Add(time.Duration(timeWindowMinutes) * time.Minute)
		timeResult, err := h.query.GetEvents(storage.EventsFilter{
			From:  from.Format(time.RFC3339),
			To:    to.Format(time.RFC3339),
			Limit: remaining,
		})
		if err != nil {
			return toolError("Failed to find temporally related events", map[string]interface{}{"details": err.Error()}), nil
		}
		for i := range timeResult.Events {
			if !seen[timeResult.Events[i].EventID] {
				seen[timeResult.Events[i].EventID] = true
				h.enrichWithAnnotations(&timeResult.Events[i])
				timeMatches = append(timeMatches, toEventResponse(&timeResult.Events[i]))
			}
		}
		temporalSummary = map[string]interface{}{
			"events":         timeMatches,
			"count":          len(timeMatches),
			"window_minutes": timeWindowMinutes,
			"available":      true,
			"from":           from.Format(time.RFC3339),
			"to":             to.Format(time.RFC3339),
		}
	} else if sourceEvent.TimeKind == "UNTIMED" || sourceEvent.TsPrecision == "none" {
		temporalSummary["reason"] = "source event is untimed"
	} else {
		temporalSummary["reason"] = "result limit reached by entity matches"
	}

	return toolResult(map[string]interface{}{
		"source_event": map[string]interface{}{
			"event_id":    sourceEvent.EventID,
			"ts":          sourceEvent.Ts,
			"object_type": sourceEvent.ObjectType,
			"title":       sourceEvent.Title,
			"entity":      sourceEvent.Entity,
		},
		"entity_matches": map[string]interface{}{
			"events": entityMatches,
			"count":  len(entityMatches),
		},
		"temporal_matches": temporalSummary,
		"total_related":    len(entityMatches) + len(timeMatches),
	}), nil
}

// handleSummarizeTimeRange handles the summarize_time_range tool
func (h *Handler) handleSummarizeTimeRange(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	from := mcp.ParseString(request, "from", "")
	if from == "" {
		return toolError("from is required"), nil
	}

	to := mcp.ParseString(request, "to", "")
	if to == "" {
		return toolError("to is required"), nil
	}
	fromTime, err := time.Parse(time.RFC3339Nano, from)
	if err != nil {
		return toolError("Invalid from timestamp", map[string]interface{}{"expected": "ISO 8601 / RFC3339"}), nil
	}
	toTime, err := time.Parse(time.RFC3339Nano, to)
	if err != nil {
		return toolError("Invalid to timestamp", map[string]interface{}{"expected": "ISO 8601 / RFC3339"}), nil
	}
	if fromTime.After(toTime) {
		return toolError("from must be before or equal to to"), nil
	}

	// Get filtered counts for the time range
	counts, err := h.query.GetFilteredCounts(from, to, "", "")
	if err != nil {
		return toolError("Failed to get summary", map[string]interface{}{"details": err.Error()}), nil
	}

	// Get high-score events in this range
	highScoreFilter := storage.EventsFilter{
		From:           from,
		To:             to,
		MinScore:       50,
		SortBy:         "score",
		SortDescending: true,
		Limit:          10,
	}
	highScoreResult, err := h.query.GetEvents(highScoreFilter)
	if err != nil {
		return toolError("Failed to get high-score events for summary", map[string]interface{}{"details": err.Error()}), nil
	}

	highScoreEvents := make([]map[string]interface{}, 0)
	for i := range highScoreResult.Events {
		highScoreEvents = append(highScoreEvents, map[string]interface{}{
			"event_id":    highScoreResult.Events[i].EventID,
			"ts":          highScoreResult.Events[i].Ts,
			"object_type": highScoreResult.Events[i].ObjectType,
			"title":       highScoreResult.Events[i].Title,
			"score":       highScoreResult.Events[i].Score,
		})
	}

	// Calculate total from object type counts
	totalEvents := int64(0)
	for _, count := range counts.ObjectTypes {
		totalEvents += count
	}

	// Get score buckets to find peak activity
	scoreBuckets, err := h.query.GetBucketsByScore(from, to, "hour", "")
	if err != nil {
		return toolError("Failed to get score buckets for summary", map[string]interface{}{"details": err.Error()}), nil
	}

	var peakBucket *storage.ScoreBucket
	for i := range scoreBuckets {
		if peakBucket == nil || scoreBuckets[i].MaxScore > peakBucket.MaxScore {
			peakBucket = &scoreBuckets[i]
		}
	}

	summary := map[string]interface{}{
		"time_range": map[string]interface{}{
			"from": from,
			"to":   to,
		},
		"total_events": totalEvents,
		"object_types": counts.ObjectTypes,
		"time_kinds":   counts.TimeKinds,
		"has_results":  totalEvents > 0,
	}

	if len(highScoreEvents) > 0 {
		summary["high_score_events"] = highScoreEvents
		summary["high_score_count"] = len(highScoreEvents)
	}

	if peakBucket != nil {
		summary["peak_activity"] = map[string]interface{}{
			"bucket":    peakBucket.Bucket,
			"max_score": peakBucket.MaxScore,
			"sum_score": peakBucket.SumScore,
			"count":     peakBucket.Count,
		}
	}

	// Generate a text summary
	textSummary := fmt.Sprintf("Time range: %s to %s\n", from, to)
	textSummary += fmt.Sprintf("Total events: %d\n", totalEvents)
	textSummary += fmt.Sprintf("Object types: %d unique\n", len(counts.ObjectTypes))
	if len(highScoreEvents) > 0 {
		textSummary += fmt.Sprintf("High-score events (>50): %d\n", len(highScoreEvents))
	}
	if peakBucket != nil {
		textSummary += fmt.Sprintf("Peak activity at: %s (max score: %.1f)\n", peakBucket.Bucket, peakBucket.MaxScore)
	}

	summary["text_summary"] = textSummary

	return toolResult(summary), nil
}
