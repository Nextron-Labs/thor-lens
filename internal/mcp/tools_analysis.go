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
		mcp.WithDescription("Find events related to a given event by direct references, same-source-scan object/entity matches, and same-source-scan temporal proximity. Explicit forensic references may cross scan boundaries. Reference correlation also works for untimed evidence. Entity and temporal matches are the events nearest the pivot in time; each branch reports has_more when it leaves matches out."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("The event ID to find related events for")),
		mcp.WithNumber("time_window_minutes", mcp.Description("Time window in minutes for temporal correlation (default 60, max 5256000 = ten years)"), integerArgument(), mcp.Min(1), mcp.Max(maxWindowMinutes)),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 50, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		mcp.WithNumber("reference_limit", mcp.Description("Maximum reference matches (default and at most: limit). Entity and temporal matches share the rest of limit, so a smaller value keeps room for them when the event has many reference matches."), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		mcp.WithBoolean("respect_exclusions", mcp.Description("Leave out entity and temporal matches that the case's saved exclusion filters hide (default true). Reference matches are never filtered, and entity matches ignore a filter that hides the pivot itself.")),
	), h.handleFindRelatedEvents)

	// get_log_line_neighborhood - Correlate lines from one source file
	h.addTool(mcp.NewTool("get_log_line_neighborhood",
		mcp.WithDescription("Get nearby timed and untimed log-line events from the same origin file, ordered by absolute object.line_index distance. Use this to reconstruct source-file context independently of timestamp availability."),
		mcp.WithString("event_id", mcp.Required(), mcp.Description("Timed or untimed log-line event ID to use as the pivot")),
		mcp.WithNumber("radius", mcp.Description("Maximum line-index distance on either side of the pivot (default 20, max 10000)"), integerArgument(), mcp.Min(0), mcp.Max(maxLogLineRadius)),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 50, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		mcp.WithBoolean("include_pivot", mcp.Description("Include the pivot event in the returned events (default false)")),
		withMaxRawBytes(),
	), h.handleGetLogLineNeighborhood)

	h.registerProcessTreeTool()

	// summarize_time_range - Get a summary of events in a time range
	h.addTool(mcp.NewTool("summarize_time_range",
		mcp.WithDescription("Get a summary of timeline events in a time range, with population_context warning about incomplete scans."),
		mcp.WithString("from", mcp.Required(), mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Required(), mcp.Description("End timestamp (ISO 8601)")),
		respectExclusionsArgument(),
	), h.handleSummarizeTimeRange)

	h.addTool(mcp.NewTool("get_file_activity",
		mcp.WithDescription("Search file events with optional text, time range, and score filters."),
		mcp.WithString("query", mcp.Description(textSearchDescription)),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
		mcp.WithNumber("min_score", mcp.Description("Optional minimum score threshold"), mcp.Min(0), mcp.Max(100)),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 100, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		mcp.WithNumber("offset", mcp.Description("Pagination offset (default 0)"), integerArgument(), mcp.Min(0)),
		respectExclusionsArgument(),
	), h.handleGetFileActivity)

	h.addTool(mcp.NewTool("get_process_activity",
		mcp.WithDescription("Search process and process start events with optional text, time range, and score filters."),
		mcp.WithString("query", mcp.Description(textSearchDescription)),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
		mcp.WithNumber("min_score", mcp.Description("Optional minimum score threshold"), mcp.Min(0), mcp.Max(100)),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 100, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		mcp.WithNumber("offset", mcp.Description("Pagination offset (default 0)"), integerArgument(), mcp.Min(0)),
		respectExclusionsArgument(),
	), h.handleGetProcessActivity)

	h.addTool(mcp.NewTool("get_registry_activity",
		mcp.WithDescription("Search registry key/value events with optional text, time range, and score filters."),
		mcp.WithString("query", mcp.Description(textSearchDescription)),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
		mcp.WithNumber("min_score", mcp.Description("Optional minimum score threshold"), mcp.Min(0), mcp.Max(100)),
		mcp.WithNumber("limit", mcp.Description("Maximum results (default 100, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		mcp.WithNumber("offset", mcp.Description("Pagination offset (default 0)"), integerArgument(), mcp.Min(0)),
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
	limit, errResult := parsePositiveBoundedArgument(request, "limit", 50, MaxLimit)
	if errResult != nil {
		return errResult, nil
	}
	includePivot := mcp.ParseBoolean(request, "include_pivot", false)
	maxRaw := maxRawBytes(request)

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
	pivotResponse, err := h.eventResponse(ctx, &pivot)
	if err != nil {
		return annotationLoadError(err), nil
	}
	events := make([]logLineNeighborhoodEventResponse, 0, len(result.Neighbors))
	for _, neighbor := range result.Neighbors {
		event := neighbor.Event
		response, err := h.eventResponse(ctx, &event)
		if err != nil {
			return annotationLoadError(err), nil
		}
		events = append(events, logLineNeighborhoodEventResponse{
			EventResponse:   response,
			LineIndex:       neighbor.LineIndex,
			Line:            neighbor.Line,
			LineOffset:      neighbor.LineOffset,
			LineDistance:    neighbor.LineDistance,
			Direction:       logLineDirection(neighbor.Event.EventID == eventID, neighbor.LineOffset),
			SharedOriginIDs: neighbor.SharedOriginIDs,
			MatchTypes:      logLineMatchTypes(neighbor.Event.EventID == eventID),
			RawObject:       boundRawField(neighbor.Event.RawObject, maxRaw),
			RawReasons:      boundRawField(neighbor.Event.RawReasons, maxRaw),
			RawReferences:   boundRawField(neighbor.Event.RawReferences, maxRaw),
		})
	}

	return toolResult(map[string]interface{}{
		"pivot": logLineNeighborhoodPivotResponse{
			EventResponse: pivotResponse,
			LineIndex:     result.PivotLineIndex,
			Line:          result.PivotLine,
			OriginIDs:     result.OriginIDs,
			RawObject:     boundRawField(result.Pivot.RawObject, maxRaw),
			RawReasons:    boundRawField(result.Pivot.RawReasons, maxRaw),
			RawReferences: boundRawField(result.Pivot.RawReferences, maxRaw),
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
	defaultDistributionFields, furtherDistributionFields := storage.PopulationDistributionFields()
	return toolResult(map[string]interface{}{
		"columns": columns,
		"count":   len(columns),
		"population_analysis": map[string]interface{}{
			"selector_modes":              []string{"pivot_exact", "explicit_filter"},
			"pivot_default_match_fields":  defaultPopulationPivotFields,
			"supported_exact_fields":      storage.PopulationExactFields(),
			"scalar_object_field_syntax":  storage.PopulationObjectFieldSyntax,
			"default_distribution_fields": defaultDistributionFields,
			"further_distribution_fields": furtherDistributionFields,
			"condition_predicate_groups":  []string{"exact", "contains", "starts_with", "ends_with"},
			"condition_exclude":           "condition.exclude takes query and the same predicate groups; an event that matches any part of it is left out",
			"statistics_include_parts":    populationIncludeParts,
			"identity_units":              []string{"source_records", "hosts", "composite_hostname_scan_id"},
			"relationship_note":           "Shared characteristics and prevalence are population observations, not forensic evidence relationships.",
		},
	}), nil
}

func (h *Handler) handleGetTopEntities(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	objectType := mcp.ParseString(request, "object_type", "")
	minScore := mcp.ParseFloat64(request, "min_score", 0)
	limit, errResult := parsePositiveBoundedArgument(request, "limit", 25, maxTopEntitiesLimit)
	if errResult != nil {
		return errResult, nil
	}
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
	limit, errResult := parsePositiveBoundedArgument(request, "limit", DefaultLimit, MaxLimit)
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
	from, to, errResult := timeBoundArguments(request)
	if errResult != nil {
		return errResult, nil
	}
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}
	filter := storage.EventsFilter{
		From:              from,
		To:                to,
		ObjectTypes:       objectTypes,
		ObjectTypeMode:    "include",
		Search:            mcp.ParseString(request, "query", ""),
		MinScore:          minScore,
		ExclusionPatterns: patterns,
	}

	page, failure := h.pageEvents(ctx, filter, limit, offset, "Failed to get activity")
	if failure != nil {
		return failure, nil
	}
	response := page.fields(offset, limit)
	response["object_types"] = objectTypes
	response["exclusions_applied"] = len(patterns) > 0
	return toolResult(response), nil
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

// Match bases of entity matches: an event of the pivot's entity, or an event
// that only mentions the entity text.
const (
	entityMatchExact = "exact_entity"
	entityMatchText  = "text"
)

type entityRelatedResponse struct {
	EventResponse
	MatchBasis string `json:"match_basis"`
}

// relatedCandidates are the candidates of one inferred branch, in the order
// the branch offers them. more reports matching events that are not among
// them.
type relatedCandidates struct {
	events []storage.EventRow
	basis  map[string]string
	more   bool
}

// hasMore reports whether the branch leaves matching events out: events its
// queries did not return, or candidates that no branch of the result lists.
func (c relatedCandidates) hasMore(listed map[string]struct{}) bool {
	if c.more {
		return true
	}
	for _, event := range c.events {
		if _, ok := listed[event.EventID]; !ok {
			return true
		}
	}
	return false
}

// relatedExclusions are the saved exclusion filters for the inferred branches:
// temporal matches apply all of them, entity matches all but those that hide
// the pivot itself.
type relatedExclusions struct {
	temporal    []string
	entity      []string
	hidingPivot []string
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
	limit, errResult := parsePositiveBoundedArgument(request, "limit", 50, MaxLimit)
	if errResult != nil {
		return errResult, nil
	}
	referenceLimit, errResult := parsePositiveBoundedArgument(request, "reference_limit", limit, limit)
	if errResult != nil {
		return errResult, nil
	}

	// Get the source event
	sourceEvent, err := h.query.GetEventDetailContext(ctx, eventID)
	if err != nil {
		return eventLookupError(eventID, err), nil
	}
	scanFilter, scope := relatedEventScope(sourceEvent)
	exclusions, failure := h.relatedEventExclusions(ctx, sourceEvent, mcp.ParseBoolean(request, "respect_exclusions", true))
	if failure != nil {
		return failure, nil
	}

	seen := map[string]struct{}{eventID: {}}

	// Reference matches are the strongest correlations. Fetch each reference
	// direction independently so a noisy shared target cannot hide a direct
	// source or reverse reference. A reference_limit below limit keeps room
	// for the entity and temporal matches of an event whose reference target
	// many events share.
	referenceCandidates, referenceWarning, referenceHasMore, err := h.findReferenceRelatedEvents(ctx, sourceEvent, referenceLimit)
	if err != nil {
		return toolError("Failed to find reference-related events", map[string]interface{}{"details": err.Error()}), nil
	}
	if len(referenceCandidates) > referenceLimit {
		referenceCandidates = referenceCandidates[:referenceLimit]
		referenceHasMore = true
	}
	for _, candidate := range referenceCandidates {
		seen[candidate.event.EventID] = struct{}{}
	}

	// Entity and temporal matches are inferred: they stay in the pivot's scan
	// and leave out the events that the saved exclusion filters hide.
	remaining := limit - len(referenceCandidates)
	inferredFilter := storage.EventsFilter{Scan: scanFilter, ExclusionPatterns: exclusions.temporal}
	sourceHasEntity := strings.TrimSpace(sourceEvent.Entity) != ""
	entityCandidates := relatedCandidates{}
	if remaining > 0 && sourceHasEntity {
		entityFilter := inferredFilter
		entityFilter.ExclusionPatterns = exclusions.entity
		entityCandidates, err = h.findEntityRelatedEvents(ctx, sourceEvent, entityFilter, seen, remaining)
		if err != nil {
			return toolError("Failed to find entity-related events", map[string]interface{}{"details": err.Error()}), nil
		}
	}

	sourceIsTimed := isTimedRelatedEvent(sourceEvent)
	from := sourceEvent.Ts.Add(-time.Duration(timeWindowMinutes) * time.Minute)
	to := sourceEvent.Ts.Add(time.Duration(timeWindowMinutes) * time.Minute)
	temporalCandidates := relatedCandidates{}
	if remaining > 0 && sourceIsTimed {
		temporalCandidates, err = h.findTemporalRelatedEvents(ctx, sourceEvent, inferredFilter, from, to, seen, remaining)
		if err != nil {
			return toolError("Failed to find temporally related events", map[string]interface{}{"details": err.Error()}), nil
		}
	}

	// Alternate between entity and temporal candidates. Each branch gets an
	// independent candidate budget and neither can consume all remaining slots
	// before the other is considered. Duplicate events are assigned to the
	// branch that selects them first and backfilled from the other branch.
	selected := selectBalancedRelatedEvents(entityCandidates.events, temporalCandidates.events, seen, remaining)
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
		response, err := h.eventResponse(ctx, &event)
		if err != nil {
			return annotationLoadError(err), nil
		}
		matchTypes := orderedReferenceMatchTypes(candidate.matchTypes)
		referenceMatches = append(referenceMatches, referenceRelatedResponse{
			EventResponse: response,
			MatchTypes:    matchTypes,
			Direct:        referenceMatchRank(candidate.matchTypes) < referenceMatchRank(map[string]struct{}{referenceSharedTarget: {}}),
			RawReferences: event.RawReferences,
		})
	}

	entityMatches := make([]entityRelatedResponse, 0, len(entityRows))
	for i := range entityRows {
		response, err := h.eventResponse(ctx, &entityRows[i])
		if err != nil {
			return annotationLoadError(err), nil
		}
		entityMatches = append(entityMatches, entityRelatedResponse{
			EventResponse: response,
			MatchBasis:    entityCandidates.basis[entityRows[i].EventID],
		})
	}
	timeMatches, err := h.eventResponses(ctx, timeRows)
	if err != nil {
		return annotationLoadError(err), nil
	}

	// has_more: the branch found, or may have found, more matching events than
	// it lists. A branch that was not searched because the reference matches
	// filled the limit may hold any number.
	referenceSummary := map[string]interface{}{
		"events":   referenceMatches,
		"count":    len(referenceMatches),
		"has_more": referenceHasMore,
	}
	if referenceWarning != "" {
		referenceSummary["warning"] = referenceWarning
	}

	entitySummary := map[string]interface{}{
		"events":   entityMatches,
		"count":    len(entityMatches),
		"has_more": sourceHasEntity && (remaining == 0 || entityCandidates.hasMore(seen)),
	}
	if !sourceHasEntity {
		entitySummary["reason"] = "source event has no entity"
	} else if remaining == 0 {
		entitySummary["reason"] = "result limit reached by reference matches"
	}

	temporalSummary := map[string]interface{}{
		"events":         timeMatches,
		"count":          len(timeMatches),
		"has_more":       sourceIsTimed && (remaining == 0 || temporalCandidates.hasMore(seen)),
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

	result := map[string]interface{}{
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
		"scope":              scope,
		"reference_matches":  referenceSummary,
		"entity_matches":     entitySummary,
		"temporal_matches":   temporalSummary,
		"total_related":      len(referenceMatches) + len(entityMatches) + len(timeMatches),
		"exclusions_applied": len(exclusions.temporal) > 0,
	}
	if len(exclusions.hidingPivot) > 0 {
		result["exclusions_hiding_pivot"] = exclusions.hidingPivot
	}
	return toolResult(result), nil
}

// relatedEventExclusions returns the saved exclusion filters for the inferred
// branches. A filter that hides the pivot also hides most of the pivot's
// entity matches: the other events of its entity, and the events that mention
// it. The caller asked about this event, so entity matches ignore such a
// filter, and the result names it. Temporal matches only share the pivot's
// time, so they apply every filter.
func (h *Handler) relatedEventExclusions(ctx context.Context, source *storage.EventRow, respect bool) (relatedExclusions, *mcp.CallToolResult) {
	if !respect {
		return relatedExclusions{}, nil
	}
	patterns, err := h.annotations.GetExclusionPatterns()
	if err != nil {
		return relatedExclusions{}, toolError("Failed to load exclusion filters", map[string]interface{}{"details": err.Error()})
	}
	hiding, err := h.query.ExclusionPatternsHidingEventContext(ctx, source.EventID, patterns)
	if err != nil {
		return relatedExclusions{}, toolError("Failed to check exclusion filters against the event", map[string]interface{}{"details": err.Error()})
	}
	hidingSet := make(map[string]struct{}, len(hiding))
	for _, pattern := range hiding {
		hidingSet[pattern] = struct{}{}
	}
	exclusions := relatedExclusions{temporal: patterns, hidingPivot: hiding}
	for _, pattern := range patterns {
		if _, hidesPivot := hidingSet[pattern]; !hidesPivot {
			exclusions.entity = append(exclusions.entity, pattern)
		}
	}
	return exclusions, nil
}

// findEntityRelatedEvents returns the events of the pivot's entity, nearest
// to the pivot in time first. When those leave room in budget, it adds the
// events that only mention the entity text (in the object ID, title, entity,
// raw object or references), ranked by entityMatchRank and then by distance.
func (h *Handler) findEntityRelatedEvents(ctx context.Context, source *storage.EventRow, filter storage.EventsFilter, seen map[string]struct{}, budget int) (relatedCandidates, error) {
	center := relatedEventCenter(source)
	exactFilter := filter
	exactFilter.Entities = relatedEntityValues(source)
	// One more per group: the pivot is one of its entity's events.
	exact, err := h.query.GetNearestEventsContext(ctx, exactFilter, center, budget+1)
	if err != nil {
		return relatedCandidates{}, err
	}
	candidates := relatedCandidates{
		events: nearestRelatedEvents(source, exact),
		basis:  make(map[string]string),
		more:   exact.HasMore,
	}
	unlisted := 0
	for _, event := range candidates.events {
		candidates.basis[event.EventID] = entityMatchExact
		if _, ok := seen[event.EventID]; !ok {
			unlisted++
		}
	}
	// Text matches rank after every exact match. Search for them only when all
	// exact matches are known and fit, so that has_more stays exact.
	if exact.HasMore || unlisted > budget {
		return candidates, nil
	}
	textFilter := filter
	textFilter.Search = source.Entity
	// The text search finds the exact matches again; fetch enough to pass them.
	text, err := h.query.GetNearestEventsContext(ctx, textFilter, center, budget+len(candidates.events)+1)
	if err != nil {
		return relatedCandidates{}, err
	}
	textEvents := make([]storage.EventRow, 0)
	for _, event := range nearestRelatedEvents(source, text) {
		if _, exactMatch := candidates.basis[event.EventID]; exactMatch {
			continue
		}
		candidates.basis[event.EventID] = entityMatchText
		textEvents = append(textEvents, event)
	}
	sortEntityCandidates(source, textEvents)
	candidates.events = append(candidates.events, textEvents...)
	candidates.more = text.HasMore
	return candidates, nil
}

// findTemporalRelatedEvents returns the events within [from, to] nearest the
// pivot. It takes them in turn before, after and at the pivot's time, the
// balanced choice get_events_around_time makes, so that a dense burst on one
// side cannot crowd out the other, and ranks the choice by distance.
func (h *Handler) findTemporalRelatedEvents(ctx context.Context, source *storage.EventRow, filter storage.EventsFilter, from, to time.Time, seen map[string]struct{}, budget int) (relatedCandidates, error) {
	filter.From = from.UTC().Format(time.RFC3339Nano)
	filter.To = to.UTC().Format(time.RFC3339Nano)
	// One more per group: the pivot is one of the events at its own time.
	nearest, err := h.query.GetNearestEventsContext(ctx, filter, source.Ts, budget+1)
	if err != nil {
		return relatedCandidates{}, err
	}
	candidates := relatedCandidates{more: nearest.HasMore}
	groups := [][]storage.EventRow{nearest.Before, nearest.After, nearest.At}
	next := make([]int, len(groups))
	for taken := true; taken && len(candidates.events) < budget; {
		taken = false
		for g := range groups {
			for next[g] < len(groups[g]) && len(candidates.events) < budget {
				event := groups[g][next[g]]
				next[g]++
				if _, ok := seen[event.EventID]; !ok {
					candidates.events = append(candidates.events, event)
					taken = true
					break
				}
			}
		}
	}
	// Fetched events the turns did not reach are matches this branch leaves out.
	for g := range groups {
		for _, event := range groups[g][next[g]:] {
			if _, ok := seen[event.EventID]; !ok {
				candidates.more = true
			}
		}
	}
	sortTemporalCandidates(source, candidates.events)
	return candidates, nil
}

// relatedEventCenter is the time entity matches are ranked against: the
// pivot's time, or none for untimed evidence.
func relatedEventCenter(source *storage.EventRow) time.Time {
	if !isTimedRelatedEvent(source) {
		return time.Time{}
	}
	return source.Ts
}

// relatedEntityValues returns the pivot's entity as shown and as stored. The
// two differ in cases imported before the entity was derived from the raw
// object; other events of such a case carry the stored form.
func relatedEntityValues(source *storage.EventRow) []string {
	values := make([]string, 0, 2)
	for _, value := range []string{source.Entity, source.StoredEntity} {
		value = strings.TrimSpace(value)
		if value != "" && (len(values) == 0 || !strings.EqualFold(values[0], value)) {
			values = append(values, value)
		}
	}
	return values
}

// nearestRelatedEvents returns the events of nearest except the pivot, ranked
// by distance from it.
func nearestRelatedEvents(source *storage.EventRow, nearest *storage.NearestEvents) []storage.EventRow {
	events := make([]storage.EventRow, 0, len(nearest.Before)+len(nearest.At)+len(nearest.After))
	for _, group := range [][]storage.EventRow{nearest.Before, nearest.At, nearest.After} {
		for _, event := range group {
			if event.EventID != source.EventID {
				events = append(events, event)
			}
		}
	}
	sortTemporalCandidates(source, events)
	return events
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
// (in sorted order) were searched. hasMore reports that matches may have been
// left out: targets were not searched, or a lookup was cut at its limit.
func (h *Handler) findReferenceRelatedEvents(ctx context.Context, source *storage.EventRow, limit int) (_ []referenceRelatedCandidate, warning string, hasMore bool, _ error) {
	targetIDs := parseReferenceTargetIDs(source.RawReferences)
	if len(targetIDs) > maxReferenceTargetIDs {
		hasMore = true
		warning = fmt.Sprintf("The source event references %d distinct target IDs; only the first %d in sorted order were searched for %s and %s matches.",
			len(targetIDs), maxReferenceTargetIDs, referenceSourceTarget, referenceSharedTarget)
		targetIDs = targetIDs[:maxReferenceTargetIDs]
	}
	targetSet := makeStringSet(targetIDs)
	candidates := make(map[string]*referenceRelatedCandidate)
	add := func(events []storage.EventRow, matchType string, include func(storage.EventRow) bool) {
		// Every lookup asks for limit+1 rows, so a full answer may continue.
		if len(events) > limit {
			hasMore = true
		}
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
			return nil, "", false, err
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
			return nil, "", false, err
		}
		add(sharedObject, referenceSharedObject, func(event storage.EventRow) bool {
			return normalizeRelatedID(event.ObjectID) == sourceObjectID
		})
	}

	reverseIDs := []string{source.ObjectID, source.EventID}
	reverse, err := h.query.GetEventsReferencingIDsForCorrelationContext(ctx, reverseIDs, limit+1)
	if err != nil {
		return nil, "", false, err
	}
	add(reverse, referenceReverse, func(storage.EventRow) bool { return true })

	if len(targetIDs) > 0 {
		sharedTarget, err := h.query.GetEventsReferencingIDsForCorrelationContext(ctx, targetIDs, limit+1)
		if err != nil {
			return nil, "", false, err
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
	return result, warning, hasMore, nil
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
	from, to, errResult := timeBoundArguments(request)
	if errResult != nil {
		return errResult, nil
	}
	if from == "" {
		return toolError("from is required"), nil
	}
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
