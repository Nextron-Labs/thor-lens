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
}

// handleFindRelatedEvents handles the find_related_events tool
func (h *Handler) handleFindRelatedEvents(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := mcp.ParseString(request, "event_id", "")
	if eventID == "" {
		return toolError("event_id is required"), nil
	}

	timeWindowMinutes := mcp.ParseInt(request, "time_window_minutes", 60)
	limit := clampLimit(mcp.ParseInt(request, "limit", 50), MaxLimit)

	// Get the source event
	sourceEvent, err := h.query.GetEventDetail(eventID)
	if err != nil {
		return toolError("Event not found", map[string]interface{}{"event_id": eventID}), nil
	}

	// Find events by entity match
	entityFilter := storage.EventsFilter{
		Search: sourceEvent.Entity,
		Limit:  limit / 2, // Half for entity matches
	}
	entityResult, _ := h.query.GetEvents(entityFilter)

	// Find events by time proximity
	from := sourceEvent.Ts.Add(-time.Duration(timeWindowMinutes) * time.Minute)
	to := sourceEvent.Ts.Add(time.Duration(timeWindowMinutes) * time.Minute)

	timeFilter := storage.EventsFilter{
		From:  from.Format(time.RFC3339),
		To:    to.Format(time.RFC3339),
		Limit: limit / 2, // Half for time matches
	}
	timeResult, _ := h.query.GetEvents(timeFilter)

	// Combine and deduplicate results
	seen := make(map[string]bool)
	seen[eventID] = true // Exclude the source event itself

	entityMatches := make([]EventResponse, 0)
	for i := range entityResult.Events {
		if !seen[entityResult.Events[i].EventID] {
			seen[entityResult.Events[i].EventID] = true
			h.enrichWithAnnotations(&entityResult.Events[i])
			entityMatches = append(entityMatches, toEventResponse(&entityResult.Events[i]))
		}
	}

	timeMatches := make([]EventResponse, 0)
	for i := range timeResult.Events {
		if !seen[timeResult.Events[i].EventID] {
			seen[timeResult.Events[i].EventID] = true
			h.enrichWithAnnotations(&timeResult.Events[i])
			timeMatches = append(timeMatches, toEventResponse(&timeResult.Events[i]))
		}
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
		"temporal_matches": map[string]interface{}{
			"events":         timeMatches,
			"count":          len(timeMatches),
			"window_minutes": timeWindowMinutes,
			"from":           from.Format(time.RFC3339),
			"to":             to.Format(time.RFC3339),
		},
		"total_related": len(entityMatches) + len(timeMatches),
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

	// Get filtered counts for the time range
	counts, err := h.query.GetFilteredCounts(from, to, "", "")
	if err != nil {
		return toolError("Failed to get summary", map[string]interface{}{"details": err.Error()}), nil
	}

	// Get high-score events in this range
	highScoreFilter := storage.EventsFilter{
		From:     from,
		To:       to,
		MinScore: 50,
		Limit:    10,
	}
	highScoreResult, _ := h.query.GetEvents(highScoreFilter)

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

	// Get total event count in range
	totalFilter := storage.EventsFilter{
		From:  from,
		To:    to,
		Limit: 1,
	}
	totalResult, _ := h.query.GetEvents(totalFilter)

	// Calculate total from object type counts
	totalEvents := int64(0)
	for _, count := range counts.ObjectTypes {
		totalEvents += count
	}

	// Get score buckets to find peak activity
	scoreBuckets, _ := h.query.GetBucketsByScore(from, to, "hour", "")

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
		"total_events":     totalEvents,
		"object_types":     counts.ObjectTypes,
		"time_kinds":       counts.TimeKinds,
		"has_more_results": len(totalResult.Events) > 0,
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
