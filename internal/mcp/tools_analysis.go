package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// registerAnalysisTools registers analysis helper tools
func (h *Handler) registerAnalysisTools() {
	// get_schema - Inspect normalized event schema
	h.addTool(mcp.NewTool("get_schema",
		mcp.WithDescription("Get the normalized events schema and the exact characteristic dimensions supported by multi-host population analysis."),
	), h.handleGetSchema)

	// get_top_entities - Find frequent entities
	h.addTool(mcp.NewTool("get_top_entities",
		mcp.WithDescription("Get the most frequent non-empty entities by timeline-row count, with population_context warning about incomplete scans."),
		mcp.WithString("object_type", mcp.Description("Optional object type filter (e.g., file, process, registry value)")),
		mcp.WithNumber("min_score", mcp.Description("Optional minimum score threshold"), mcp.Min(0), mcp.Max(100)),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 25, max 200)"), integerArgument(), mcp.Min(1), mcp.Max(maxTopEntitiesLimit)),
		respectExclusionsArgument(),
	), h.handleGetTopEntities)

	// find_related_events - Find events related to a given event
	h.addTool(mcp.NewTool("find_related_events",
		mcp.WithDescription("Find events related to a given event by direct references, same-source-scan object/entity matches, and same-source-scan temporal proximity. Explicit forensic references may cross scan boundaries. Reference correlation also works for untimed evidence."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID to find related events for")),
		mcp.WithNumber("time_window_minutes", mcp.Description("Time window in minutes for temporal correlation (default 60, max 5256000 = ten years)"), integerArgument(), mcp.Min(1), mcp.Max(maxWindowMinutes)),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 50, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
	), h.handleFindRelatedEvents)

	// get_log_line_neighborhood - Correlate lines from one source file
	h.addTool(mcp.NewTool("get_log_line_neighborhood",
		mcp.WithDescription("Get nearby timed and untimed log-line events from the same origin file, ordered by absolute object.line_index distance. Use this to reconstruct source-file context independently of timestamp availability."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("Timed or untimed log-line event ID to use as the pivot")),
		mcp.WithNumber("radius", mcp.Description("Maximum line-index distance on either side of the pivot (default 20, max 10000)"), integerArgument(), mcp.Min(0), mcp.Max(maxLogLineRadius)),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 50, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		mcp.WithBoolean("include_pivot", mcp.Description("Include the pivot event in the returned events (default false)")),
	), h.handleGetLogLineNeighborhood)

	// summarize_time_range - Get a summary of events in a time range
	h.addTool(mcp.NewTool("summarize_time_range",
		mcp.WithDescription("Get a summary of timeline events in a time range, with population_context warning about incomplete scans."),
		mcp.WithString("from", mcp.Required(), mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Required(), mcp.Description("End timestamp (ISO 8601)")),
		respectExclusionsArgument(),
	), h.handleSummarizeTimeRange)

	h.addTool(mcp.NewTool("get_file_activity",
		mcp.WithDescription("Search file events with optional text, time range, and score filters."),
		mcp.WithString("query", mcp.Description("Text search across title, entity, and raw object")),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
		mcp.WithNumber("min_score", mcp.Description("Optional minimum score threshold"), mcp.Min(0), mcp.Max(100)),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 100, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		respectExclusionsArgument(),
	), h.handleGetFileActivity)

	h.addTool(mcp.NewTool("get_process_activity",
		mcp.WithDescription("Search process and process start events with optional text, time range, and score filters."),
		mcp.WithString("query", mcp.Description("Text search across title, entity, and raw object")),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
		mcp.WithNumber("min_score", mcp.Description("Optional minimum score threshold"), mcp.Min(0), mcp.Max(100)),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 100, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		respectExclusionsArgument(),
	), h.handleGetProcessActivity)

	h.addTool(mcp.NewTool("get_registry_activity",
		mcp.WithDescription("Search registry key/value events with optional text, time range, and score filters."),
		mcp.WithString("query", mcp.Description("Text search across title, entity, and raw object")),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
		mcp.WithNumber("min_score", mcp.Description("Optional minimum score threshold"), mcp.Min(0), mcp.Max(100)),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 100, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		respectExclusionsArgument(),
	), h.handleGetRegistryActivity)
}

const (
	defaultLogLineRadius = 20
	maxLogLineRadius     = 10000
	maxTopEntitiesLimit  = 200 // GetTopEntitiesContext clamps to the same value
)

type logLineNeighborhoodEventResponse struct {
	EventResponse
	LineIndex       int64    `json:"line_index"`
	Line            string   `json:"line"`
	LineOffset      int64    `json:"line_offset"`
	LineDistance    int64    `json:"line_distance"`
	Direction       string   `json:"direction"`
	SharedOriginIDs []string `json:"shared_origin_ids"`
	MatchTypes      []string `json:"match_types"`
	RawObject       string   `json:"raw_object,omitempty"`
	RawReasons      string   `json:"raw_reasons,omitempty"`
	RawReferences   string   `json:"raw_references,omitempty"`
}

type logLineNeighborhoodPivotResponse struct {
	EventResponse
	LineIndex     int64    `json:"line_index"`
	Line          string   `json:"line"`
	OriginIDs     []string `json:"origin_ids"`
	RawObject     string   `json:"raw_object,omitempty"`
	RawReasons    string   `json:"raw_reasons,omitempty"`
	RawReferences string   `json:"raw_references,omitempty"`
}

// handleGetLogLineNeighborhood handles the get_log_line_neighborhood tool.
func (h *Handler) handleGetLogLineNeighborhood(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	eventID := strings.TrimSpace(mcp.ParseString(request, "event_id", ""))
	if eventID == "" {
		return toolError("event_id is required"), nil
	}
	radius := mcp.ParseInt(request, "radius", defaultLogLineRadius)
	if radius < 0 {
		return toolError("radius must be zero or greater"), nil
	}
	if radius > maxLogLineRadius {
		radius = maxLogLineRadius
	}
	limit := clampLimit(mcp.ParseInt(request, "limit", 50), MaxLimit)
	includePivot := mcp.ParseBoolean(request, "include_pivot", false)

	result, err := h.query.GetLogLineNeighborhoodContext(ctx, eventID, radius, limit, includePivot)
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return toolError("Event not found", map[string]interface{}{"event_id": eventID}), nil
		case errors.Is(err, storage.ErrLogLinePivotNotLogLine):
			return toolError("Event is not a log-line pivot", map[string]interface{}{"event_id": eventID}), nil
		case errors.Is(err, storage.ErrLogLinePivotMissingLineIndex):
			return toolError("Event has no valid object.line_index", map[string]interface{}{"event_id": eventID}), nil
		case errors.Is(err, storage.ErrLogLinePivotMissingOrigin):
			return toolError("Event has no origin reference", map[string]interface{}{"event_id": eventID}), nil
		default:
			return toolError("Failed to get log-line neighborhood", map[string]interface{}{"event_id": eventID, "details": err.Error()}), nil
		}
	}

	pivot := result.Pivot
	if err := h.enrichWithAnnotations(ctx, &pivot); err != nil {
		return annotationLoadError(err), nil
	}
	events := make([]logLineNeighborhoodEventResponse, 0, len(result.Neighbors))
	for _, neighbor := range result.Neighbors {
		event := neighbor.Event
		if err := h.enrichWithAnnotations(ctx, &event); err != nil {
			return annotationLoadError(err), nil
		}
		events = append(events, logLineNeighborhoodEventResponse{
			EventResponse:   toEventResponse(&event),
			LineIndex:       neighbor.LineIndex,
			Line:            neighbor.Line,
			LineOffset:      neighbor.LineOffset,
			LineDistance:    neighbor.LineDistance,
			Direction:       logLineDirection(neighbor.Event.EventID == eventID, neighbor.LineOffset),
			SharedOriginIDs: neighbor.SharedOriginIDs,
			MatchTypes:      logLineMatchTypes(neighbor.Event.EventID == eventID),
			RawObject:       neighbor.Event.RawObject,
			RawReasons:      neighbor.Event.RawReasons,
			RawReferences:   neighbor.Event.RawReferences,
		})
	}

	return toolResult(map[string]interface{}{
		"pivot": logLineNeighborhoodPivotResponse{
			EventResponse: toEventResponse(&pivot),
			LineIndex:     result.PivotLineIndex,
			Line:          result.PivotLine,
			OriginIDs:     result.OriginIDs,
			RawObject:     result.Pivot.RawObject,
			RawReasons:    result.Pivot.RawReasons,
			RawReferences: result.Pivot.RawReferences,
		},
		"events":        events,
		"count":         len(events),
		"total":         result.Total,
		"has_more":      result.HasMore,
		"radius":        result.Radius,
		"include_pivot": result.IncludesPivot,
		"ordering":      "line_distance,line_index,event_id",
	}), nil
}

func logLineDirection(isPivot bool, lineOffset int64) string {
	if isPivot {
		return "pivot"
	}
	switch {
	case lineOffset < 0:
		return "before"
	case lineOffset > 0:
		return "after"
	default:
		return "same_line"
	}
}

func logLineMatchTypes(isPivot bool) []string {
	if isPivot {
		return []string{"pivot", "shared_origin_reference", "line_index_proximity"}
	}
	return []string{"shared_origin_reference", "line_index_proximity"}
}

func (h *Handler) handleGetSchema(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	columns, err := h.query.GetSchemaContext(ctx)
	if err != nil {
		return toolError("Failed to get schema", map[string]interface{}{"details": err.Error()}), nil
	}
	return toolResult(map[string]interface{}{
		"columns": columns,
		"count":   len(columns),
		"population_analysis": map[string]interface{}{
			"selector_modes":              []string{"pivot_exact", "explicit_filter"},
			"pivot_default_match_fields":  []string{"object_type", "entity"},
			"supported_exact_fields":      []string{"object_type", "title", "entity", "module", "level", "record_kind", "object_id"},
			"scalar_object_field_syntax":  "object.<key>[.<key>...] (one to four simple, case-sensitive JSON keys)",
			"default_distribution_fields": []string{"object_type", "module", "entity", "title", "score_band", "path", "sha256", "sha1", "md5"},
			"identity_units":              []string{"source_records", "hosts", "composite_hostname_scan_id"},
			"relationship_note":           "Shared characteristics and prevalence are population observations, not forensic evidence relationships.",
		},
	}), nil
}

func (h *Handler) handleGetTopEntities(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	objectType := mcp.ParseString(request, "object_type", "")
	minScore := mcp.ParseFloat64(request, "min_score", 0)
	limit := mcp.ParseInt(request, "limit", 25)
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}

	entities, err := h.query.GetTopEntitiesContext(ctx, objectType, minScore, limit, patterns)
	if err != nil {
		return toolError("Failed to get top entities", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(map[string]interface{}{
		"entities":           entities,
		"count":              len(entities),
		"count_basis":        "timeline_rows",
		"exclusions_applied": len(patterns) > 0,
		"population_context": h.populationContext(ctx),
	}), nil
}

func (h *Handler) handleGetFileActivity(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return h.handleObjectActivity(ctx, request, []string{"file"})
}

func (h *Handler) handleGetProcessActivity(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return h.handleObjectActivity(ctx, request, []string{"process", "process start"})
}

func (h *Handler) handleGetRegistryActivity(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return h.handleObjectActivity(ctx, request, []string{"registry key", "registry value"})
}

func (h *Handler) handleObjectActivity(ctx context.Context, request mcp.CallToolRequest, objectTypes []string) (*mcp.CallToolResult, error) {
	limit := clampLimit(mcp.ParseInt(request, "limit", DefaultLimit), MaxLimit)
	minScore := mcp.ParseFloat64(request, "min_score", 0)
	if minScore < 0 || minScore > 100 {
		return toolError("min_score must be between 0 and 100"), nil
	}
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}
	filter := storage.EventsFilter{
		From:              mcp.ParseString(request, "from", ""),
		To:                mcp.ParseString(request, "to", ""),
		ObjectTypes:       objectTypes,
		ObjectTypeMode:    "include",
		Search:            mcp.ParseString(request, "query", ""),
		MinScore:          minScore,
		ExclusionPatterns: patterns,
		Limit:             limit + 1,
	}

	result, err := h.query.GetEventsContext(ctx, filter)
	if err != nil {
		return toolError("Failed to get activity", map[string]interface{}{"details": err.Error()}), nil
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

	return toolResult(map[string]interface{}{
		"events":             events,
		"count":              len(events),
		"object_types":       objectTypes,
		"has_more":           hasMore,
		"exclusions_applied": len(patterns) > 0,
	}), nil
}

const (
	referenceSourceTarget = "source_reference_target"
	referenceReverse      = "reverse_reference"
	referenceSharedObject = "shared_object_id"
	referenceSharedTarget = "shared_reference_target"
)

var referenceMatchTypeOrder = []string{
	referenceSourceTarget,
	referenceReverse,
	referenceSharedObject,
	referenceSharedTarget,
}

type referenceRelatedCandidate struct {
	event      storage.EventRow
	matchTypes map[string]struct{}
}

type referenceRelatedResponse struct {
	EventResponse
	MatchTypes    []string `json:"match_types"`
	Direct        bool     `json:"direct"`
	RawReferences string   `json:"raw_references,omitempty"`
}

type categorizedRelatedEvent struct {
	event    storage.EventRow
	category string
}

type relatedEventScopeResponse struct {
	Mode             string `json:"mode"`
	Hostname         string `json:"hostname,omitempty"`
	ScanID           string `json:"scan_id,omitempty"`
	ReferenceMatches string `json:"reference_matches"`
	EntityMatches    string `json:"entity_matches"`
	TemporalMatches  string `json:"temporal_matches"`
	Note             string `json:"note"`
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
	sourceEvent, err := h.query.GetEventDetailContext(ctx, eventID)
	if err != nil {
		return eventLookupError(eventID, err), nil
	}
	scanFilter, scope := relatedEventScope(sourceEvent)

	seen := map[string]struct{}{eventID: {}}

	// Reference matches are the strongest correlations. Fetch each reference
	// direction independently so a noisy shared target cannot hide a direct
	// source or reverse reference.
	referenceCandidates, referenceWarning, err := h.findReferenceRelatedEvents(ctx, sourceEvent, limit)
	if err != nil {
		return toolError("Failed to find reference-related events", map[string]interface{}{"details": err.Error()}), nil
	}
	if len(referenceCandidates) > limit {
		referenceCandidates = referenceCandidates[:limit]
	}
	for _, candidate := range referenceCandidates {
		seen[candidate.event.EventID] = struct{}{}
	}

	remaining := limit - len(referenceCandidates)
	candidateLimit := limit
	entityCandidates := make([]storage.EventRow, 0)
	if remaining > 0 && strings.TrimSpace(sourceEvent.Entity) != "" {
		entityFilter := storage.EventsFilter{
			Search: sourceEvent.Entity,
			Limit:  candidateLimit + 1,
		}
		if scanFilter != nil {
			entityFilter.Scan = scanFilter
		}
		entityResult, err := h.query.GetEventsContext(ctx, entityFilter)
		if err != nil {
			return toolError("Failed to find entity-related events", map[string]interface{}{"details": err.Error()}), nil
		}
		entityCandidates = entityResult.Events
		sortEntityCandidates(sourceEvent, entityCandidates)
	}

	sourceIsTimed := isTimedRelatedEvent(sourceEvent)
	from := sourceEvent.Ts.Add(-time.Duration(timeWindowMinutes) * time.Minute)
	to := sourceEvent.Ts.Add(time.Duration(timeWindowMinutes) * time.Minute)
	temporalCandidates := make([]storage.EventRow, 0)
	if remaining > 0 && sourceIsTimed {
		// The storage query chooses a balanced nearest-before/nearest-after set.
		// Sort that candidate set strictly by distance for deterministic
		// correlation ranking.
		var timeResult *storage.EventsAroundTimeResult
		var err error
		if scanFilter != nil {
			timeResult, err = h.query.GetEventsAroundTimeInScan(
				ctx,
				sourceEvent.Ts,
				from,
				to,
				sourceEvent.EventID,
				candidateLimit+1,
				storage.ScanIdentity{Hostname: sourceEvent.Hostname, ScanID: sourceEvent.ScanID},
			)
		} else {
			timeResult, err = h.query.GetEventsAroundTimeContext(
				ctx,
				sourceEvent.Ts,
				from,
				to,
				sourceEvent.EventID,
				candidateLimit+1,
			)
		}
		if err != nil {
			return toolError("Failed to find temporally related events", map[string]interface{}{"details": err.Error()}), nil
		}
		temporalCandidates = timeResult.Events
		sortTemporalCandidates(sourceEvent, temporalCandidates)
	}

	// Alternate between entity and temporal candidates. Each branch gets an
	// independent candidate budget and neither can consume all remaining slots
	// before the other is considered. Duplicate events are assigned to the
	// branch that selects them first and backfilled from the other branch.
	selected := selectBalancedRelatedEvents(entityCandidates, temporalCandidates, seen, remaining)
	entityRows := make([]storage.EventRow, 0)
	timeRows := make([]storage.EventRow, 0)
	for _, candidate := range selected {
		switch candidate.category {
		case "entity":
			entityRows = append(entityRows, candidate.event)
		case "temporal":
			timeRows = append(timeRows, candidate.event)
		}
	}

	referenceMatches := make([]referenceRelatedResponse, 0, len(referenceCandidates))
	for _, candidate := range referenceCandidates {
		event := candidate.event
		if err := h.enrichWithAnnotations(ctx, &event); err != nil {
			return annotationLoadError(err), nil
		}
		matchTypes := orderedReferenceMatchTypes(candidate.matchTypes)
		referenceMatches = append(referenceMatches, referenceRelatedResponse{
			EventResponse: toEventResponse(&event),
			MatchTypes:    matchTypes,
			Direct:        referenceMatchRank(candidate.matchTypes) < referenceMatchRank(map[string]struct{}{referenceSharedTarget: {}}),
			RawReferences: event.RawReferences,
		})
	}

	entityMatches := make([]EventResponse, 0, len(entityRows))
	for i := range entityRows {
		if err := h.enrichWithAnnotations(ctx, &entityRows[i]); err != nil {
			return annotationLoadError(err), nil
		}
		entityMatches = append(entityMatches, toEventResponse(&entityRows[i]))
	}
	timeMatches := make([]EventResponse, 0, len(timeRows))
	for i := range timeRows {
		if err := h.enrichWithAnnotations(ctx, &timeRows[i]); err != nil {
			return annotationLoadError(err), nil
		}
		timeMatches = append(timeMatches, toEventResponse(&timeRows[i]))
	}

	referenceSummary := map[string]interface{}{
		"events": referenceMatches,
		"count":  len(referenceMatches),
	}
	if referenceWarning != "" {
		referenceSummary["warning"] = referenceWarning
	}

	temporalSummary := map[string]interface{}{
		"events":         timeMatches,
		"count":          len(timeMatches),
		"window_minutes": timeWindowMinutes,
		"available":      sourceIsTimed,
	}
	if sourceIsTimed {
		temporalSummary["from"] = from.Format(time.RFC3339)
		temporalSummary["to"] = to.Format(time.RFC3339)
		if remaining == 0 {
			temporalSummary["reason"] = "result limit reached by reference matches"
		}
	} else {
		temporalSummary["reason"] = "source event is untimed"
	}

	return toolResult(map[string]interface{}{
		"source_event": map[string]interface{}{
			"event_id":     sourceEvent.EventID,
			"object_id":    sourceEvent.ObjectID,
			"ts":           sourceEvent.Ts,
			"ts_precision": sourceEvent.TsPrecision,
			"time_kind":    sourceEvent.TimeKind,
			"object_type":  sourceEvent.ObjectType,
			"title":        sourceEvent.Title,
			"entity":       sourceEvent.Entity,
			"hostname":     sourceEvent.Hostname,
			"scan_id":      sourceEvent.ScanID,
		},
		"scope":             scope,
		"reference_matches": referenceSummary,
		"entity_matches": map[string]interface{}{
			"events": entityMatches,
			"count":  len(entityMatches),
		},
		"temporal_matches": temporalSummary,
		"total_related":    len(referenceMatches) + len(entityMatches) + len(timeMatches),
	}), nil
}

func relatedEventScope(source *storage.EventRow) (*storage.ScanFilter, relatedEventScopeResponse) {
	legacy := relatedEventScopeResponse{
		Mode:             "case_legacy",
		ReferenceMatches: "case",
		EntityMatches:    "case",
		TemporalMatches:  "case",
		Note:             "The pivot has no complete host/scan identity, so legacy case-wide relationship discovery is preserved.",
	}
	if source == nil {
		return nil, legacy
	}
	hostname := strings.TrimSpace(source.Hostname)
	scanID := strings.TrimSpace(source.ScanID)
	if hostname == "" || scanID == "" {
		return nil, legacy
	}
	identity := storage.ScanIdentity{Hostname: hostname, ScanID: scanID}
	return &storage.ScanFilter{Included: []storage.ScanIdentity{identity}, Active: true}, relatedEventScopeResponse{
		Mode:             "source_scan",
		Hostname:         hostname,
		ScanID:           scanID,
		ReferenceMatches: "case_for_explicit_references; source_scan_for_shared_characteristics",
		EntityMatches:    "source_scan",
		TemporalMatches:  "source_scan",
		Note:             "Entity, temporal, shared-object, and shared-target matches are restricted to the pivot source scan. Only explicit source or reverse forensic references may cross scan boundaries.",
	}
}

// maxReferenceTargetIDs bounds how many of a source event's reference targets
// find_related_events searches. THOR audit trails reference at most about a
// dozen targets per record; the bound keeps one unusual event from turning
// every lookup into a list of thousands of IDs.
const maxReferenceTargetIDs = 64

// findReferenceRelatedEvents also returns a warning when the source event has
// more reference targets than maxReferenceTargetIDs and only the first of them
// (in sorted order) were searched.
func (h *Handler) findReferenceRelatedEvents(ctx context.Context, source *storage.EventRow, limit int) ([]referenceRelatedCandidate, string, error) {
	targetIDs := parseReferenceTargetIDs(source.RawReferences)
	warning := ""
	if len(targetIDs) > maxReferenceTargetIDs {
		warning = fmt.Sprintf("The source event references %d distinct target IDs; only the first %d in sorted order were searched for %s and %s matches.",
			len(targetIDs), maxReferenceTargetIDs, referenceSourceTarget, referenceSharedTarget)
		targetIDs = targetIDs[:maxReferenceTargetIDs]
	}
	targetSet := makeStringSet(targetIDs)
	candidates := make(map[string]*referenceRelatedCandidate)
	add := func(events []storage.EventRow, matchType string, include func(storage.EventRow) bool) {
		for _, event := range events {
			if event.EventID == source.EventID || !include(event) {
				continue
			}
			if !referenceMatchMayCrossScan(matchType) && !sameRelatedEventScope(source, &event) {
				continue
			}
			candidate, ok := candidates[event.EventID]
			if !ok {
				candidate = &referenceRelatedCandidate{
					event:      event,
					matchTypes: make(map[string]struct{}),
				}
				candidates[event.EventID] = candidate
			}
			candidate.matchTypes[matchType] = struct{}{}
		}
	}

	if len(targetIDs) > 0 {
		outgoing, err := h.query.GetEventsMatchingReferenceIDsForCorrelationContext(ctx, targetIDs, limit+1)
		if err != nil {
			return nil, "", err
		}
		add(outgoing, referenceSourceTarget, func(event storage.EventRow) bool {
			_, objectMatch := targetSet[normalizeRelatedID(event.ObjectID)]
			_, eventMatch := targetSet[normalizeRelatedID(event.EventID)]
			return objectMatch || eventMatch
		})
	}

	sourceObjectID := normalizeRelatedID(source.ObjectID)
	if sourceObjectID != "" {
		sharedObject, err := h.query.GetEventsMatchingReferenceIDsForCorrelationContext(ctx, []string{source.ObjectID}, limit+1)
		if err != nil {
			return nil, "", err
		}
		add(sharedObject, referenceSharedObject, func(event storage.EventRow) bool {
			return normalizeRelatedID(event.ObjectID) == sourceObjectID
		})
	}

	reverseIDs := []string{source.ObjectID, source.EventID}
	reverse, err := h.query.GetEventsReferencingIDsForCorrelationContext(ctx, reverseIDs, limit+1)
	if err != nil {
		return nil, "", err
	}
	add(reverse, referenceReverse, func(storage.EventRow) bool { return true })

	if len(targetIDs) > 0 {
		sharedTarget, err := h.query.GetEventsReferencingIDsForCorrelationContext(ctx, targetIDs, limit+1)
		if err != nil {
			return nil, "", err
		}
		add(sharedTarget, referenceSharedTarget, func(storage.EventRow) bool { return true })
	}

	result := make([]referenceRelatedCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		result = append(result, *candidate)
	}
	sort.Slice(result, func(i, j int) bool {
		iRank := referenceMatchRank(result[i].matchTypes)
		jRank := referenceMatchRank(result[j].matchTypes)
		if iRank != jRank {
			return iRank < jRank
		}
		return relatedEventLess(source, result[i].event, result[j].event)
	})
	return result, warning, nil
}

func referenceMatchMayCrossScan(matchType string) bool {
	switch matchType {
	case referenceSourceTarget, referenceReverse:
		return true
	default:
		return false
	}
}

func sameRelatedEventScope(left, right *storage.EventRow) bool {
	if left == nil || right == nil {
		return true
	}
	leftHost := strings.ToLower(strings.TrimSpace(left.Hostname))
	rightHost := strings.ToLower(strings.TrimSpace(right.Hostname))
	leftScan := strings.TrimSpace(left.ScanID)
	rightScan := strings.TrimSpace(right.ScanID)
	if leftHost == "" || rightHost == "" || leftScan == "" || rightScan == "" {
		return true
	}
	return leftHost == rightHost && leftScan == rightScan
}

func parseReferenceTargetIDs(raw string) []string {
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(raw) == "null" {
		return []string{}
	}

	var value interface{}
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return []string{}
	}

	ids := make(map[string]struct{})
	var collect func(interface{}, bool)
	collect = func(current interface{}, acceptBareString bool) {
		switch typed := current.(type) {
		case []interface{}:
			for _, child := range typed {
				collect(child, acceptBareString)
			}
		case map[string]interface{}:
			for key, child := range typed {
				if strings.EqualFold(key, "target_id") {
					if target, ok := child.(string); ok {
						target = normalizeRelatedID(target)
						if target != "" {
							ids[target] = struct{}{}
						}
					}
					continue
				}
				if nested, ok := child.([]interface{}); ok {
					collect(nested, false)
				}
			}
		case string:
			if acceptBareString {
				target := normalizeRelatedID(typed)
				if target != "" {
					ids[target] = struct{}{}
				}
			}
		}
	}
	collect(value, true)

	result := make([]string, 0, len(ids))
	for id := range ids {
		result = append(result, id)
	}
	sort.Strings(result)
	return result
}

func makeStringSet(values []string) map[string]struct{} {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = normalizeRelatedID(value)
		if value != "" {
			set[value] = struct{}{}
		}
	}
	return set
}

func normalizeRelatedID(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func orderedReferenceMatchTypes(matchTypes map[string]struct{}) []string {
	result := make([]string, 0, len(matchTypes))
	for _, matchType := range referenceMatchTypeOrder {
		if _, ok := matchTypes[matchType]; ok {
			result = append(result, matchType)
		}
	}
	return result
}

func referenceMatchRank(matchTypes map[string]struct{}) int {
	for rank, matchType := range referenceMatchTypeOrder {
		if _, ok := matchTypes[matchType]; ok {
			return rank
		}
	}
	return len(referenceMatchTypeOrder)
}

func sortEntityCandidates(source *storage.EventRow, events []storage.EventRow) {
	sort.SliceStable(events, func(i, j int) bool {
		iRank := entityMatchRank(source.Entity, events[i])
		jRank := entityMatchRank(source.Entity, events[j])
		if iRank != jRank {
			return iRank < jRank
		}
		return relatedEventLess(source, events[i], events[j])
	})
}

func entityMatchRank(sourceEntity string, event storage.EventRow) int {
	sourceEntity = strings.TrimSpace(sourceEntity)
	if strings.EqualFold(strings.TrimSpace(event.Entity), sourceEntity) {
		return 0
	}
	if strings.EqualFold(strings.TrimSpace(event.Title), sourceEntity) {
		return 1
	}
	return 2
}

func sortTemporalCandidates(source *storage.EventRow, events []storage.EventRow) {
	sort.SliceStable(events, func(i, j int) bool {
		return relatedEventLess(source, events[i], events[j])
	})
}

func relatedEventLess(source *storage.EventRow, left, right storage.EventRow) bool {
	leftDistance, leftHasDistance := relatedEventDistance(source, &left)
	rightDistance, rightHasDistance := relatedEventDistance(source, &right)
	if leftHasDistance != rightHasDistance {
		return leftHasDistance
	}
	if leftHasDistance && leftDistance != rightDistance {
		return leftDistance < rightDistance
	}
	if !left.Ts.Equal(right.Ts) {
		return left.Ts.Before(right.Ts)
	}
	if left.ObjectID != right.ObjectID {
		return left.ObjectID < right.ObjectID
	}
	return left.EventID < right.EventID
}

func relatedEventDistance(source, event *storage.EventRow) (time.Duration, bool) {
	if !isTimedRelatedEvent(source) || !isTimedRelatedEvent(event) {
		return 0, false
	}
	distance := event.Ts.Sub(source.Ts)
	if distance < 0 {
		distance = -distance
	}
	return distance, true
}

func isTimedRelatedEvent(event *storage.EventRow) bool {
	return event != nil && event.TimeKind != "UNTIMED" && event.TsPrecision != "none"
}

func selectBalancedRelatedEvents(entity, temporal []storage.EventRow, seen map[string]struct{}, limit int) []categorizedRelatedEvent {
	if limit <= 0 {
		return []categorizedRelatedEvent{}
	}

	selected := make([]categorizedRelatedEvent, 0, limit)
	entityIndex, temporalIndex := 0, 0
	entityTurn := true
	takeNext := func(events []storage.EventRow, index *int) (storage.EventRow, bool) {
		for *index < len(events) {
			event := events[*index]
			*index++
			if _, exists := seen[event.EventID]; exists {
				continue
			}
			return event, true
		}
		return storage.EventRow{}, false
	}

	for len(selected) < limit {
		var event storage.EventRow
		var ok bool
		category := "entity"
		if entityTurn {
			event, ok = takeNext(entity, &entityIndex)
			if !ok {
				category = "temporal"
				event, ok = takeNext(temporal, &temporalIndex)
			}
		} else {
			category = "temporal"
			event, ok = takeNext(temporal, &temporalIndex)
			if !ok {
				category = "entity"
				event, ok = takeNext(entity, &entityIndex)
			}
		}
		if !ok {
			break
		}

		seen[event.EventID] = struct{}{}
		selected = append(selected, categorizedRelatedEvent{event: event, category: category})
		entityTurn = !entityTurn
	}

	return selected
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
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}

	// Get filtered counts for the time range
	counts, err := h.query.GetFilteredCountsWithFilterContext(ctx, storage.EventsFilter{From: from, To: to, ExclusionPatterns: patterns})
	if err != nil {
		return toolError("Failed to get summary", map[string]interface{}{"details": err.Error()}), nil
	}

	// Get the highest-scoring events in this range. The page lists ten; its
	// Total counts every row at or above the threshold.
	const highScoreMinimum = 50
	highScoreFilter := storage.EventsFilter{
		From:              from,
		To:                to,
		MinScore:          highScoreMinimum,
		ExclusionPatterns: patterns,
		SortBy:            "score",
		SortDescending:    true,
		Limit:             10,
	}
	highScoreResult, err := h.query.GetEventsContext(ctx, highScoreFilter)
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
	scoreBuckets, err := h.query.GetBucketsByScoreWithFilterContext(ctx, "hour", storage.EventsFilter{From: from, To: to, ExclusionPatterns: patterns})
	if err != nil {
		return toolError("Failed to get score buckets for summary", map[string]interface{}{"details": err.Error()}), nil
	}

	// The peak is the hour with the most rows. Ties go to the higher score,
	// then to the earlier hour.
	var peakBucket *storage.ScoreBucket
	for i := range scoreBuckets {
		bucket := &scoreBuckets[i]
		if peakBucket == nil || bucket.Count > peakBucket.Count ||
			(bucket.Count == peakBucket.Count && bucket.MaxScore > peakBucket.MaxScore) {
			peakBucket = bucket
		}
	}

	summary := map[string]interface{}{
		"time_range": map[string]interface{}{
			"from": from,
			"to":   to,
		},
		"total_events":       totalEvents,
		"object_types":       counts.ObjectTypes,
		"time_kinds":         counts.TimeKinds,
		"has_results":        totalEvents > 0,
		"count_basis":        "timeline_rows",
		"exclusions_applied": len(patterns) > 0,
		"population_context": h.populationContext(ctx),
	}

	if len(highScoreEvents) > 0 {
		summary["high_score_events"] = highScoreEvents
		summary["high_score_count"] = highScoreResult.Total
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
		textSummary += fmt.Sprintf("High-score events (score >= %d): %d", highScoreMinimum, highScoreResult.Total)
		if int64(len(highScoreEvents)) < highScoreResult.Total {
			textSummary += fmt.Sprintf(", top %d listed", len(highScoreEvents))
		}
		textSummary += "\n"
	}
	if peakBucket != nil {
		textSummary += fmt.Sprintf("Peak activity at: %s (%d events, max score %.1f)\n", peakBucket.Bucket, peakBucket.Count, peakBucket.MaxScore)
	}

	summary["text_summary"] = textSummary

	return toolResult(summary), nil
}
