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

// textSearchDescription describes the query argument of the tools that run
// search_events' text search.
const textSearchDescription = "Text search on object IDs, titles, entities, raw object data, detection reasons (rule and indicator names, matched strings), and source/reference paths (case-insensitive); a whole event ID or scan ID also matches"

// registerQueryTools registers event query tools
func (h *Handler) registerQueryTools() {
	// search_events - Main search tool with comprehensive filtering
	h.addTool(mcp.NewTool("search_events",
		mcp.WithDescription("Search timeline events with filters. Returns paginated results with annotations."),
		mcp.WithString("query", mcp.Description(textSearchDescription)),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601 format, e.g., 2024-01-15T00:00:00Z)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601 format)")),
		mcp.WithString("object_type", mcp.Description("Filter by THOR object type, ignoring case (e.g., file, process, registry value, log line); get_object_type_counts lists the types of the case")),
		mcp.WithString("time_kinds", mcp.Description("Comma-separated time_kind filter (e.g., CREATED,MODIFIED)")),
		mcp.WithNumber("min_score", mcp.Description("Minimum detection score (0-100)"), mcp.Min(0), mcp.Max(100)),
		mcp.WithNumber("max_score", mcp.Description("Optional inclusive maximum detection score (0-100); use 0 to retrieve unscored evidence"), mcp.Min(0), mcp.Max(100)),
		mcp.WithBoolean("include_untimed", mcp.Description("Include untimed evidence even when from/to filters are present (default false)")),
		mcp.WithString("hostname", mcp.Description("Filter by hostname (for multi-host cases). Matches the stored hostname exactly, case-sensitive and with any blanks, as get_hostname_counts lists hostnames; '(unknown)' matches events without one. get_host and list_scans compare hostnames case-insensitively instead")),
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
		mcp.WithDescription("Get events within a time window around a specific timestamp or event ID. Useful for temporal correlation. Saved exclusion filters hide neighbors, never the event_id pivot. The reply lists the events nearest the center, taken in turn before and after it; total counts the events in the window, and has_more says that some were left out. The window has no pages: narrow window_minutes or raise limit to see the rest, or list the window with search_events (from, to, offset)."),
		mcp.WithString("timestamp", mcp.Description("Center timestamp (ISO 8601 format)")),
		mcp.WithString("event_id", mcp.Description("Event ID to use as the center timestamp")),
		mcp.WithNumber("window_minutes", mcp.Description("Time window in minutes in each direction (default 30, max 5256000 = ten years)"), integerArgument(), mcp.Min(1), mcp.Max(maxWindowMinutes)),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 50, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		respectExclusionsArgument(),
	), h.handleGetEventsAroundTime)

	// get_hostname_counts - Get event counts by hostname
	h.addTool(mcp.NewTool("get_hostname_counts",
		mcp.WithDescription("Get timeline-row counts grouped by hostname as stored, the spelling the hostname filter of search_events matches, with population_context warning that incomplete scans are not negative evidence."),
		respectExclusionsArgument(),
		countWindowArgument(),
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

	from, to, errResult := timeBoundArguments(request)
	if errResult != nil {
		return errResult, nil
	}

	// Build filter
	includeUntimed := mcp.ParseBoolean(request, "include_untimed", false)
	sortBy := strings.ToLower(strings.TrimSpace(mcp.ParseString(request, "sort_by", "timestamp")))
	if sortBy != "timestamp" && sortBy != "score" && sortBy != "observation" && sortBy != "discovery" {
		return toolError("sort_by must be timestamp, score, observation, or discovery"), nil
	}
	filter := storage.EventsFilter{
		From:                  from,
		To:                    to,
		ObjectType:            mcp.ParseString(request, "object_type", ""),
		Search:                mcp.ParseString(request, "query", ""),
		MinScore:              minScore,
		MaxScore:              maxScore,
		IncludeUntimed:        includeUntimed,
		IncludeUntimedInRange: includeUntimed,
		Hostname:              mcp.ParseString(request, "hostname", ""),
		SortBy:                sortBy,
		SortDescending:        mcp.ParseBoolean(request, "sort_descending", false),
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

	page, failure := h.pageEvents(ctx, filter, requestedLimit, offset, "Failed to search events")
	if failure != nil {
		return failure, nil
	}
	response := page.fields(offset, requestedLimit)
	response["data_version"] = snapshot.generation
	response["exclusion_version"] = exclusionVersion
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

	maxRaw := maxRawBytes(request)
	reply := eventDetailReply{EventDetailResponse: toEventDetailResponse(event, maxRaw)}
	rows := []*storage.EventRow{event}
	fitResponseBudget(ctx, &reply, func(size, maxBytes int) bool {
		details := []EventDetailResponse{reply.EventDetailResponse}
		next, lowered := lowerEventRawCap(details, size, maxBytes)
		if !lowered {
			return false
		}
		reply.EventDetailResponse = toEventDetailResponse(event, next)
		reply.ResponseBudget = &responseBudgetNote{
			MaxBytes: maxBytes,
			Cut:      rawBudgetCuts(rows, []EventDetailResponse{reply.EventDetailResponse}, maxRaw),
			Hint:     "Raw fields were cut to fit max_bytes; each ends with its complete length and SHA-256. Raise max_bytes for more.",
		}
		return true
	})
	return toolResult(reply), nil
}

// eventDetailReply is the reply of get_event: the event and, when its raw
// fields were cut to fit max_bytes, the note that says so.
type eventDetailReply struct {
	EventDetailResponse
	ResponseBudget *responseBudgetNote `json:"response_budget,omitempty"`
}

// eventRawFields returns the raw_* fields of a detail in a fixed order.
func eventRawFields(detail EventDetailResponse) [4]string {
	return [4]string{detail.RawObject, detail.RawReasons, detail.RawReferences, detail.RawRecord}
}

var eventRawFieldNames = [4]string{"raw_object", "raw_reasons", "raw_references", "raw_record"}

// lowerEventRawCap returns the next max_raw_bytes for details whose reply
// takes size bytes and must take maxBytes (lowerRawBudgetCap).
func lowerEventRawCap(details []EventDetailResponse, size, maxBytes int) (int, bool) {
	longest, rawBytes := 0, 0
	for _, detail := range details {
		for _, field := range eventRawFields(detail) {
			longest = max(longest, len(field))
			rawBytes += jsonStringBytes(field)
		}
	}
	return lowerRawBudgetCap(longest, rawBytes, size, maxBytes)
}

// rawBudgetCuts lists the raw fields of details that the budget cut shorter
// than max_raw_bytes left them. rows holds the complete fields in the same
// order. With several events a field is named events[<index>].<field>.
func rawBudgetCuts(rows []*storage.EventRow, details []EventDetailResponse, maxRaw int) []responseBudgetCut {
	cuts := []responseBudgetCut{}
	for index, row := range rows {
		complete := [4]string{row.RawObject, row.RawReasons, row.RawReferences, row.RawRecord}
		for field, returned := range eventRawFields(details[index]) {
			if len(returned) >= len(boundRawField(complete[field], maxRaw)) {
				continue
			}
			name := eventRawFieldNames[field]
			if len(rows) > 1 {
				name = fmt.Sprintf("events[%d].%s", index, name)
			}
			cuts = append(cuts, responseBudgetCut{Field: name, Unit: budgetUnitBytes, Returned: len(returned), Available: len(complete[field])})
		}
	}
	return cuts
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
	rows := make([]*storage.EventRow, 0, len(details))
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
		rows = append(rows, event)
		events = append(events, toEventDetailResponse(event, maxRaw))
	}

	response := map[string]interface{}{
		"events": events,
		"count":  len(events),
	}
	if len(notFound) > 0 {
		response["not_found"] = notFound
	}

	// Within a budget the reply first holds fewer events, named under
	// not_returned so the caller can ask for them again, and then shorter raw
	// fields.
	requested, dropped := len(events), false
	fitResponseBudget(ctx, response, func(size, maxBytes int) bool {
		note := &responseBudgetNote{MaxBytes: maxBytes, Cut: []responseBudgetCut{}}
		if !dropped {
			dropped = true
			if kept := eventDetailsWithin(events, size, maxBytes); kept < len(events) {
				events, rows = events[:kept], rows[:kept]
			}
		} else {
			next, lowered := lowerEventRawCap(events, size, maxBytes)
			if !lowered {
				return false
			}
			for index, row := range rows {
				events[index] = toEventDetailResponse(row, next)
			}
		}
		response["events"], response["count"] = events, len(events)
		if len(events) < requested {
			notReturned := make([]string, 0, requested-len(events))
			returned := make(map[string]bool, len(events))
			for _, event := range events {
				returned[event.EventID] = true
			}
			for _, id := range eventIDs {
				if _, found := details[id]; found && !returned[id] {
					returned[id] = true
					notReturned = append(notReturned, id)
				}
			}
			response["not_returned"] = notReturned
			note.Cut = append(note.Cut, responseBudgetCut{Field: "events", Unit: budgetUnitEntries, Returned: len(events), Available: requested})
			note.Hint = "Ask for the event IDs under not_returned in another call."
		}
		if cuts := rawBudgetCuts(rows, events, maxRaw); len(cuts) > 0 {
			note.Cut = append(note.Cut, cuts...)
			note.Hint = strings.TrimSpace(note.Hint + " Raw fields were cut to fit max_bytes; each ends with its complete length and SHA-256.")
		}
		response["response_budget"] = note
		return true
	})

	return toolResult(response), nil
}

// eventDetailsWithin returns how many of the first events fit a reply that now
// takes size bytes and must take maxBytes, at least one.
func eventDetailsWithin(events []EventDetailResponse, size, maxBytes int) int {
	sizes, listed := make([]int, len(events)), 0
	for index, event := range events {
		sizes[index] = len(toJSON(event)) + 1
		listed += sizes[index]
	}
	// An event that is not returned costs its ID under not_returned instead.
	const notReturnedBytes = 20
	room := maxBytes - (size - listed) - responseBudgetNoteBytes - notReturnedBytes*len(events)
	kept := 0
	for kept < len(events) && sizes[kept]-notReturnedBytes <= room {
		room -= sizes[kept] - notReturnedBytes
		kept++
	}
	return max(kept, 1)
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
	if errResult := timeBoundArgument("timestamp", timestamp); errResult != nil {
		return errResult, nil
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

	events, err := h.eventResponses(ctx, result.Events)
	if err != nil {
		return annotationLoadError(err), nil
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
	}

	page, failure := h.pageEvents(ctx, filter, limit, offset, "Failed to get high score events")
	if failure != nil {
		return failure, nil
	}
	response := page.fields(offset, limit)
	response["min_score"] = minScore
	response["exclusions_applied"] = len(patterns) > 0
	return toolResult(response), nil
}

// handleGetHostnameCounts handles the get_hostname_counts tool
func (h *Handler) handleGetHostnameCounts(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}
	minDate, maxDate, errResult := h.countWindow(request)
	if errResult != nil {
		return errResult, nil
	}
	counts, err := h.query.GetHostnameCountsInWindowContext(ctx, minDate, maxDate, patterns)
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
