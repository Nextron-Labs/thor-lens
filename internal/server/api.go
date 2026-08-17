package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/config"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
)

// splitTrimmed splits a string by separator and trims whitespace from each part
func splitTrimmed(s, sep string) []string {
	parts := strings.Split(s, sep)
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

// APIHandler handles all API requests
type APIHandler struct {
	query        *storage.DuckDBEngine
	annotations  *storage.AnnotationsStore
	caseDir      string
	meta         *timeline.CaseMeta
	agentService *AgentService // May be nil if agents not available
}

// NewAPIHandler creates a new API handler
func NewAPIHandler(query *storage.DuckDBEngine, annotations *storage.AnnotationsStore, caseDir string, agentService *AgentService) *APIHandler {
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		log.Warn().Err(err).Msg("Failed to load case metadata")
	}
	return &APIHandler{
		query:        query,
		annotations:  annotations,
		caseDir:      caseDir,
		meta:         meta,
		agentService: agentService,
	}
}

// Helper to write JSON response
func writeJSON(w http.ResponseWriter, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Error().Err(err).Msg("Failed to encode JSON response")
	}
}

// Helper to write error response
func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// HandleMeta returns case metadata
func (h *APIHandler) HandleMeta(w http.ResponseWriter, r *http.Request) {
	if h.meta == nil {
		writeError(w, http.StatusInternalServerError, "Metadata not available")
		return
	}

	// Imported case metadata already contains exact immutable object counts.
	counts := h.meta.ObjectTypeCounts

	response := map[string]interface{}{
		"case_name":          h.meta.CaseName,
		"source_file":        h.meta.SourceFile,
		"import_time":        h.meta.ImportTime,
		"tool_version":       h.meta.ToolVersion,
		"input_lines":        h.meta.InputLines,
		"normalized_lines":   h.meta.NormalizedLines,
		"fallback_lines":     h.meta.FallbackLines,
		"parse_errors":       h.meta.ParseErrors,
		"timestamp_errors":   h.meta.TimestampErrors,
		"import_diagnostics": h.meta.ImportDiagnostics,
		"parse_error_report": h.meta.ParseErrorReport,
		"timeline_rows":      h.meta.TimelineRows,
		"untimed_rows":       h.meta.UntimedRows,
		"min_ts":             h.meta.MinTs,
		"max_ts":             h.meta.MaxTs,
		"object_type_counts": counts,
		"source_files":       h.meta.SourceFiles,
		"source_format":      h.meta.SourceFormat,
		"hostnames":          h.meta.Hostnames,
		"skipped_files":      h.meta.SkippedFiles,
	}

	writeJSON(w, response)
}

// HandleTimeKinds returns counts by time_kind
func (h *APIHandler) HandleTimeKinds(w http.ResponseWriter, r *http.Request) {
	counts, err := h.query.GetTimeKindCounts()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, counts)
}

// HandleHostnameCounts returns counts by hostname
func (h *APIHandler) HandleHostnameCounts(w http.ResponseWriter, r *http.Request) {
	counts, err := h.query.GetHostnameCounts()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, counts)
}

// HandleFilteredCounts returns object type and time kind counts for the active filter context.
func (h *APIHandler) HandleFilteredCounts(w http.ResponseWriter, r *http.Request) {
	from := r.URL.Query().Get("from")
	to := r.URL.Query().Get("to")
	minDate := r.URL.Query().Get("min_date")
	maxDate := r.URL.Query().Get("max_date")
	includeUntimed, err := parseBoolQuery(r, "include_untimed")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := validateRangeQuery("from", from, "to", to); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateRangeQuery("min_date", minDate, "max_date", maxDate); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	bookmarkedBy, err := parseAnnotationCategoriesQuery(r, "bookmarked_by")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	taggedBy, err := parseAnnotationCategoriesQuery(r, "tagged_by")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	commentedBy, err := parseAnnotationCategoriesQuery(r, "commented_by")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	timeKindsStr := r.URL.Query().Get("time_kinds")
	timeKindMode := r.URL.Query().Get("time_kind_mode")
	var timeKinds []string
	if timeKindsStr != "" {
		timeKinds = splitTrimmed(timeKindsStr, ",")
	}
	if timeKindMode == "" {
		timeKindMode = "include"
	}
	if err := validateEnum(timeKindMode, "time_kind_mode", "include", "exclude"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var eventIDs []string
	hasAnnotationFilter := false
	for _, filter := range []struct {
		categories []string
		load       func([]string) ([]string, error)
	}{
		{bookmarkedBy, h.annotations.GetBookmarkedEventIDsByCategories},
		{taggedBy, h.annotations.GetTaggedEventIDsByCategories},
		{commentedBy, h.annotations.GetCommentedEventIDsByCategories},
	} {
		if len(filter.categories) == 0 {
			continue
		}
		filteredIDs, err := filter.load(filter.categories)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Failed to apply annotation filter")
			return
		}
		if hasAnnotationFilter {
			eventIDs = intersectSlices(eventIDs, filteredIDs)
		} else {
			eventIDs = filteredIDs
			hasAnnotationFilter = true
		}
	}
	if hasAnnotationFilter && len(eventIDs) == 0 {
		writeJSON(w, &storage.FilteredCountsResult{
			ObjectTypes: map[string]int64{},
			TimeKinds:   map[string]int64{},
		})
		return
	}

	result, err := h.query.GetFilteredCountsWithFilterContext(r.Context(), storage.EventsFilter{
		From:           from,
		To:             to,
		MinDate:        minDate,
		MaxDate:        maxDate,
		IncludeUntimed: includeUntimed,
		EventIDs:       eventIDs,
		TimeKinds:      timeKinds,
		TimeKindMode:   timeKindMode,
	})
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, result)
}

// HandleBuckets returns time-bucketed event counts
func (h *APIHandler) HandleBuckets(w http.ResponseWriter, r *http.Request) {
	from := r.URL.Query().Get("from")
	to := r.URL.Query().Get("to")
	bucket := r.URL.Query().Get("bucket")
	objectType := r.URL.Query().Get("object_type")
	minDate := r.URL.Query().Get("min_date")

	if bucket == "" {
		bucket = "hour"
	}

	buckets, err := h.query.GetBuckets(from, to, bucket, objectType, minDate)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, buckets)
}

// HandleBucketsByType returns time-bucketed event counts grouped by object type (for stacked histogram)
func (h *APIHandler) HandleBucketsByType(w http.ResponseWriter, r *http.Request) {
	from := r.URL.Query().Get("from")
	to := r.URL.Query().Get("to")
	bucket := r.URL.Query().Get("bucket")
	minDate := r.URL.Query().Get("min_date")

	if bucket == "" {
		bucket = "hour"
	}

	buckets, err := h.query.GetBucketsByTypeContext(r.Context(), from, to, bucket, minDate)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, buckets)
}

// HandleBucketsByScore returns time-bucketed score aggregations for score-based histogram
func (h *APIHandler) HandleBucketsByScore(w http.ResponseWriter, r *http.Request) {
	from := r.URL.Query().Get("from")
	to := r.URL.Query().Get("to")
	bucket := r.URL.Query().Get("bucket")
	minDate := r.URL.Query().Get("min_date")

	if bucket == "" {
		bucket = "hour"
	}

	buckets, err := h.query.GetBucketsByScoreContext(r.Context(), from, to, bucket, minDate)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, buckets)
}

// HandleEvents returns paged events
func (h *APIHandler) HandleEvents(w http.ResponseWriter, r *http.Request) {
	from := r.URL.Query().Get("from")
	to := r.URL.Query().Get("to")
	selectedEventID := r.URL.Query().Get("selected_event_id")
	selectedEventTs := r.URL.Query().Get("selected_event_ts")
	objectType := r.URL.Query().Get("object_type")
	objectTypesStr := r.URL.Query().Get("object_types")
	objectTypeMode := r.URL.Query().Get("object_type_mode")
	query := r.URL.Query().Get("q")
	minDate := r.URL.Query().Get("min_date")
	maxDate := r.URL.Query().Get("max_date")
	timeKindsStr := r.URL.Query().Get("time_kinds")
	timeKindMode := r.URL.Query().Get("time_kind_mode")
	tagsStr := r.URL.Query().Get("tags")
	tagLogic := r.URL.Query().Get("tag_logic")
	hostname := r.URL.Query().Get("hostname")
	hostnamesStr := r.URL.Query().Get("hostnames")
	sortBy := r.URL.Query().Get("sort_by")
	sortDirection := r.URL.Query().Get("sort_direction")
	includeUntimed, err := parseBoolQuery(r, "include_untimed")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if objectType != "" && objectTypesStr != "" {
		writeError(w, http.StatusBadRequest, "object_type and object_types cannot be combined")
		return
	}
	if hostname != "" && hostnamesStr != "" {
		writeError(w, http.StatusBadRequest, "hostname and hostnames cannot be combined")
		return
	}
	if selectedEventID != "" && !apiEventIDPattern.MatchString(selectedEventID) {
		writeError(w, http.StatusBadRequest, "invalid selected event ID")
		return
	}
	if selectedEventTs != "" {
		if selectedEventID == "" {
			writeError(w, http.StatusBadRequest, "selected_event_ts requires selected_event_id")
			return
		}
		if _, err := validateTimestampQuery("selected_event_ts", selectedEventTs); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if err := validateRangeQuery("from", from, "to", to); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateRangeQuery("min_date", minDate, "max_date", maxDate); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if sortBy == "" {
		sortBy = "timestamp"
	}
	if err := validateEnum(sortBy, "sort_by", "timestamp", "score"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if sortDirection == "" {
		sortDirection = "asc"
	}
	if err := validateEnum(sortDirection, "sort_direction", "asc", "desc"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var timeKinds []string
	if timeKindsStr != "" {
		for _, tk := range splitTrimmed(timeKindsStr, ",") {
			if tk != "" {
				timeKinds = append(timeKinds, tk)
			}
		}
	}

	if timeKindMode == "" {
		timeKindMode = "include"
	}
	if err := validateEnum(timeKindMode, "time_kind_mode", "include", "exclude"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var objectTypes []string
	if objectTypesStr != "" {
		for _, ot := range splitTrimmed(objectTypesStr, ",") {
			if ot != "" {
				objectTypes = append(objectTypes, ot)
			}
		}
	}
	var hostnames []string
	if hostnamesStr != "" {
		for _, h := range splitTrimmed(hostnamesStr, ",") {
			if h != "" {
				hostnames = append(hostnames, h)
			}
		}
	}

	if objectTypeMode == "" {
		objectTypeMode = "include"
	}
	if err := validateEnum(objectTypeMode, "object_type_mode", "include", "exclude"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Parse tags filter
	var tags []string
	if tagsStr != "" {
		for _, tag := range splitTrimmed(tagsStr, ",") {
			if tag != "" {
				tags = append(tags, tag)
			}
		}
	}
	if tagLogic == "" {
		tagLogic = "or"
	}
	if err := validateEnum(tagLogic, "tag_logic", "and", "or"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	limit, err := parseIntQuery(r, "limit", 100, 1, 2000)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	offset, err := parseIntQuery(r, "offset", 0, 0, 10_000_000)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	minScore, err := parseScoreQuery(r, "min_score", 0)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	bookmarkedOnly, err := parseBoolQuery(r, "bookmarked")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	taggedOnly, err := parseBoolQuery(r, "tagged")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	commentedOnly, err := parseBoolQuery(r, "commented")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	bookmarkedBy, err := parseAnnotationCategoriesQuery(r, "bookmarked_by")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	taggedBy, err := parseAnnotationCategoriesQuery(r, "tagged_by")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	commentedBy, err := parseAnnotationCategoriesQuery(r, "commented_by")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Build list of event IDs to filter by (from tags/bookmarks)
	var eventIDFilter []string
	needsEventIDFilter := false

	// Filter by tags
	if len(tags) > 0 {
		taggedIDs, err := h.annotations.GetEventIDsByTags(tags, tagLogic)
		if err != nil {
			log.Error().Err(err).Msg("Failed to get event IDs by tags")
			writeError(w, http.StatusInternalServerError, "Failed to apply tag filter")
			return
		}
		eventIDFilter = taggedIDs
		needsEventIDFilter = true
	}

	// Filter by bookmarked
	if bookmarkedOnly || len(bookmarkedBy) > 0 {
		var bookmarkedIDs []string
		if len(bookmarkedBy) > 0 {
			bookmarkedIDs, err = h.annotations.GetBookmarkedEventIDsByCategories(bookmarkedBy)
		} else {
			bookmarkedIDs, err = h.annotations.GetBookmarkedEventIDs()
		}
		if err != nil {
			log.Error().Err(err).Msg("Failed to get bookmarked event IDs")
			writeError(w, http.StatusInternalServerError, "Failed to apply bookmark filter")
			return
		}
		if needsEventIDFilter {
			eventIDFilter = intersectSlices(eventIDFilter, bookmarkedIDs)
		} else {
			eventIDFilter = bookmarkedIDs
			needsEventIDFilter = true
		}
	}

	// Filter by tagged (any tag)
	if (taggedOnly && len(tags) == 0) || len(taggedBy) > 0 {
		var taggedIDs []string
		if len(taggedBy) > 0 {
			taggedIDs, err = h.annotations.GetTaggedEventIDsByCategories(taggedBy)
		} else {
			taggedIDs, err = h.annotations.GetTaggedEventIDs()
		}
		if err != nil {
			log.Error().Err(err).Msg("Failed to get tagged event IDs")
			writeError(w, http.StatusInternalServerError, "Failed to apply tagged filter")
			return
		}
		if needsEventIDFilter {
			eventIDFilter = intersectSlices(eventIDFilter, taggedIDs)
		} else {
			eventIDFilter = taggedIDs
			needsEventIDFilter = true
		}
	}

	// Filter by commented
	if commentedOnly || len(commentedBy) > 0 {
		var commentedIDs []string
		if len(commentedBy) > 0 {
			commentedIDs, err = h.annotations.GetCommentedEventIDsByCategories(commentedBy)
		} else {
			commentedIDs, err = h.annotations.GetCommentedEventIDs()
		}
		if err != nil {
			log.Error().Err(err).Msg("Failed to get commented event IDs")
			writeError(w, http.StatusInternalServerError, "Failed to apply commented filter")
			return
		}
		if needsEventIDFilter {
			eventIDFilter = intersectSlices(eventIDFilter, commentedIDs)
		} else {
			eventIDFilter = commentedIDs
			needsEventIDFilter = true
		}
	}

	// If we need to filter by event IDs but have none, return empty result
	if needsEventIDFilter && len(eventIDFilter) == 0 {
		result := &storage.EventsResult{
			Events:            []storage.EventRow{},
			HiddenByTimeRange: 0,
		}
		writeEventsResponse(w, result, selectedEventID, false)
		return
	}

	// Get exclusion patterns from annotations
	exclusionPatterns, err := h.annotations.GetExclusionPatterns()
	if err != nil {
		log.Error().Err(err).Msg("Failed to get exclusion patterns")
		writeError(w, http.StatusInternalServerError, "Failed to apply exclusion filters")
		return
	}

	eventsFilter := storage.EventsFilter{
		From:              from,
		To:                to,
		MinDate:           minDate,
		MaxDate:           maxDate,
		IncludeUntimed:    includeUntimed,
		ObjectType:        objectType,
		ObjectTypes:       objectTypes,
		ObjectTypeMode:    objectTypeMode,
		TimeKinds:         timeKinds,
		TimeKindMode:      timeKindMode,
		Search:            query,
		EventIDs:          eventIDFilter,
		MinScore:          minScore,
		ExclusionPatterns: exclusionPatterns,
		Hostname:          hostname,
		Hostnames:         hostnames,
		SortBy:            sortBy,
		SortDescending:    sortDirection == "desc",
		Limit:             limit,
		Offset:            offset,
	}

	selectedEventMatches := false
	if selectedEventID != "" {
		selectedFilter := eventsFilter
		selectedFilter.EventIDs = []string{selectedEventID}
		if needsEventIDFilter {
			selectedFilter.EventIDs = intersectSlices(eventIDFilter, selectedFilter.EventIDs)
		}
		selectedFilter.Limit = 1
		selectedFilter.Offset = 0
		selectedFilter.PartitionMonth = selectedEventTs

		if len(selectedFilter.EventIDs) > 0 {
			selectedResult, err := h.query.GetEventsContext(r.Context(), selectedFilter)
			if err != nil {
				if r.Context().Err() != nil {
					return
				}
				log.Error().Err(err).Msg("Selected event filter check failed")
				writeError(w, http.StatusInternalServerError, "Selected event filter check failed")
				return
			}
			if len(selectedResult.Events) == 1 {
				selectedEventMatches = true
				selectedEvent := selectedResult.Events[0]
				eventsFilter.AnchorEventID = selectedEvent.EventID
				eventsFilter.AnchorTimestamp = selectedEvent.Ts
				eventsFilter.AnchorUntimed =
					selectedEvent.TimeKind == timeline.UntimedTimeKind ||
						selectedEvent.TsPrecision == timeline.UntimedTsPrecision
			}
		}
	}

	result, err := h.query.GetEventsContext(r.Context(), eventsFilter)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		log.Error().Err(err).Msg("Event search failed")
		writeError(w, http.StatusInternalServerError, "Event search failed")
		return
	}

	eventIDs := make([]string, len(result.Events))
	for i := range result.Events {
		eventIDs[i] = result.Events[i].EventID
	}
	annotationsByEvent, err := h.annotations.GetEventAnnotationsBatch(eventIDs)
	if err != nil {
		log.Error().Err(err).Msg("Failed to load event annotations")
		writeError(w, http.StatusInternalServerError, "Failed to load event annotations")
		return
	}
	for i := range result.Events {
		annotations := annotationsByEvent[result.Events[i].EventID]
		// Convert []Tag to []string for backward compatibility
		tagNames := make([]string, len(annotations.Tags))
		for j, tag := range annotations.Tags {
			tagNames[j] = tag.Name
		}
		result.Events[i].Tags = tagNames
		result.Events[i].Bookmarked = annotations.Bookmarked
		result.Events[i].BookmarkCategories = annotations.BookmarkCategories
		result.Events[i].CommentCount = annotations.CommentCount
	}

	writeEventsResponse(w, result, selectedEventID, selectedEventMatches)
}

// HandleCaseEvents returns the annotated evidence used by the case narrative.
// Annotation types are combined with OR semantics so an event appears once
// even when it has comments, tags, and bookmarks from multiple authors.
func (h *APIHandler) HandleCaseEvents(w http.ResponseWriter, r *http.Request) {
	selection, err := h.parseCaseEventsSelection(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit, err := parseIntQuery(r, "limit", 50, 1, 200)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	offset, err := parseIntQuery(r, "offset", 0, 0, 10_000_000)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	membership, err := h.selectCaseEvents(selection)
	if err != nil {
		log.Error().Err(err).Msg("Failed to load case event IDs")
		writeError(w, http.StatusInternalServerError, "Failed to load case events")
		return
	}
	dismissedCount, err := h.countExistingCaseEvents(r.Context(), membership.DismissedCandidateIDs)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		log.Error().Err(err).Msg("Failed to count dismissed case events")
		writeError(w, http.StatusInternalServerError, "Failed to load case events")
		return
	}
	result, err := h.loadCaseEvents(
		r.Context(),
		membership.EventIDs,
		membership.Dispositions,
		selection.sortDescending(),
		limit,
		offset,
	)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		log.Error().Err(err).Msg("Case event search failed")
		writeError(w, http.StatusInternalServerError, "Failed to load case events")
		return
	}

	writeJSON(w, struct {
		*storage.EventsResult
		DismissedTotal int `json:"dismissed_total"`
	}{
		EventsResult:   result,
		DismissedTotal: dismissedCount,
	})
}

func writeEventsResponse(
	w http.ResponseWriter,
	result *storage.EventsResult,
	selectedEventID string,
	selectedEventMatches bool,
) {
	response := struct {
		*storage.EventsResult
		SelectedEventMatches *bool `json:"selected_event_matches,omitempty"`
	}{
		EventsResult: result,
	}
	if selectedEventID != "" {
		response.SelectedEventMatches = &selectedEventMatches
	}
	writeJSON(w, &response)
}

// intersectSlices returns elements that exist in both slices
func intersectSlices(a, b []string) []string {
	set := make(map[string]bool)
	for _, v := range a {
		set[v] = true
	}
	var result []string
	for _, v := range b {
		if set[v] {
			result = append(result, v)
		}
	}
	return result
}

// HandleEventDetail returns full event detail
func (h *APIHandler) HandleEventDetail(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	if eventID == "" {
		writeError(w, http.StatusBadRequest, "Event ID required")
		return
	}

	event, err := h.query.GetEventDetail(eventID)
	if err != nil {
		writeError(w, http.StatusNotFound, "Event not found")
		return
	}

	// Merge with annotations
	annotations, err := h.annotations.GetEventAnnotations(eventID)
	if err != nil {
		log.Error().Err(err).Str("event_id", eventID).Msg("Failed to load event annotations")
		writeError(w, http.StatusInternalServerError, "Failed to load event annotations")
		return
	}
	// Convert []Tag to []string for backward compatibility
	tagNames := make([]string, len(annotations.Tags))
	for i, tag := range annotations.Tags {
		tagNames[i] = tag.Name
	}
	event.Tags = tagNames
	event.TagDetails = annotations.Tags
	event.Bookmarked = annotations.Bookmarked
	event.BookmarkCategories = annotations.BookmarkCategories
	event.Bookmarks = annotations.Bookmarks
	event.Comments, err = h.annotations.GetComments(eventID)
	if err != nil {
		log.Error().Err(err).Str("event_id", eventID).Msg("Failed to load event comments")
		writeError(w, http.StatusInternalServerError, "Failed to load event comments")
		return
	}

	writeJSON(w, event)
}

// Tag handlers
func (h *APIHandler) HandleGetTags(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	if !h.requireEvent(w, eventID) {
		return
	}
	tags, err := h.annotations.GetTags(eventID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Return tags with categories
	writeJSON(w, tags)
}

func (h *APIHandler) HandleAddTag(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	var req struct {
		Tag      string `json:"tag"`
		Category string `json:"category,omitempty"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if !h.requireEvent(w, eventID) {
		return
	}
	req.Tag = strings.TrimSpace(req.Tag)
	req.Category = strings.TrimSpace(req.Category)
	if req.Tag == "" || len(req.Tag) > 64 {
		writeError(w, http.StatusBadRequest, "Tag must be between 1 and 64 characters")
		return
	}
	category := req.Category
	if category == "" {
		category = "human"
	}
	if category != "human" && category != "agent" {
		writeError(w, http.StatusBadRequest, "Category must be human or agent")
		return
	}
	if err := h.annotations.AddTag(eventID, req.Tag, category); err != nil {
		if errors.Is(err, storage.ErrReservedCaseDispositionTag) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

func (h *APIHandler) HandleDeleteTag(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	tag := r.PathValue("tag")
	if !h.requireEvent(w, eventID) {
		return
	}
	if strings.TrimSpace(tag) == "" {
		writeError(w, http.StatusBadRequest, "Tag is required")
		return
	}
	if err := h.annotations.DeleteTag(eventID, tag); err != nil {
		if errors.Is(err, storage.ErrReservedCaseDispositionTag) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// HandleDismissCaseEvent records a human-only decision that excludes an event
// from the active Case View and default exports while preserving its evidence.
func (h *APIHandler) HandleDismissCaseEvent(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	var req struct {
		Disposition string `json:"disposition"`
		Reason      string `json:"reason"`
		Note        string `json:"note,omitempty"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if !h.requireEvent(w, eventID) {
		return
	}
	if strings.TrimSpace(req.Disposition) != storage.CaseDispositionDismissed {
		writeError(w, http.StatusBadRequest, "Disposition must be dismissed")
		return
	}
	disposition, err := h.annotations.DismissCaseEvent(eventID, req.Reason, req.Note)
	if err != nil {
		if errors.Is(err, storage.ErrInvalidCaseDispositionReason) || strings.Contains(err.Error(), "note must not exceed") {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, disposition)
}

// HandleRestoreCaseEvent reverses the current human dismissal without deleting
// any audit history, comments, or AI annotations.
func (h *APIHandler) HandleRestoreCaseEvent(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	if !h.requireEvent(w, eventID) {
		return
	}
	disposition, err := h.annotations.RestoreCaseEvent(eventID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, disposition)
}

// Comment handlers
func (h *APIHandler) HandleGetComments(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	if !h.requireEvent(w, eventID) {
		return
	}
	comments, err := h.annotations.GetComments(eventID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, comments)
}

func (h *APIHandler) HandleAddComment(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	var req struct {
		Comment string `json:"comment"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if !h.requireEvent(w, eventID) {
		return
	}
	req.Comment = strings.TrimSpace(req.Comment)
	if req.Comment == "" || len(req.Comment) > 10_000 {
		writeError(w, http.StatusBadRequest, "Comment must be between 1 and 10000 characters")
		return
	}
	if err := h.annotations.AddComment(eventID, req.Comment); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// Bookmark handlers
func (h *APIHandler) HandleSetBookmark(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	if !h.requireEvent(w, eventID) {
		return
	}
	var req struct {
		Label string `json:"label"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "Invalid request body")
			return
		}
	}
	req.Label = strings.TrimSpace(req.Label)
	if len(req.Label) > 256 {
		writeError(w, http.StatusBadRequest, "Bookmark label must not exceed 256 characters")
		return
	}
	if err := h.annotations.SetBookmark(eventID, req.Label); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

func (h *APIHandler) HandleDeleteBookmark(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	if !h.requireEvent(w, eventID) {
		return
	}
	if err := h.annotations.DeleteBookmark(eventID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// Selection handlers
func (h *APIHandler) HandleListSelections(w http.ResponseWriter, r *http.Request) {
	selections, err := h.annotations.ListSelections()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, selections)
}

func (h *APIHandler) HandleCreateSelection(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 128 {
		writeError(w, http.StatusBadRequest, "Selection name must be between 1 and 128 characters")
		return
	}
	id, err := h.annotations.CreateSelection(req.Name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]int64{"id": id})
}

func (h *APIHandler) HandleGetSelectionEvents(w http.ResponseWriter, r *http.Request) {
	selectionID, err := parseSelectionID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !h.requireSelection(w, selectionID) {
		return
	}
	eventIDs, err := h.annotations.GetSelectionEvents(selectionID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, eventIDs)
}

func (h *APIHandler) HandleAddToSelection(w http.ResponseWriter, r *http.Request) {
	selectionID, err := parseSelectionID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !h.requireSelection(w, selectionID) {
		return
	}
	var req struct {
		EventID string `json:"event_id"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if !h.requireEvent(w, req.EventID) {
		return
	}
	if err := h.annotations.AddToSelection(selectionID, req.EventID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

func (h *APIHandler) HandleRemoveFromSelection(w http.ResponseWriter, r *http.Request) {
	selectionID, err := parseSelectionID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !h.requireSelection(w, selectionID) {
		return
	}
	eventID := r.PathValue("eventId")
	if !h.requireEvent(w, eventID) {
		return
	}
	if err := h.annotations.RemoveFromSelection(selectionID, eventID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// Export handlers (TODO: implement actual export logic)
func (h *APIHandler) HandleExportSelection(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotImplemented, "Export not yet implemented")
}

func (h *APIHandler) HandleExportQuery(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotImplemented, "Export not yet implemented")
}

// HandleListAllTags returns all unique tags with counts
func (h *APIHandler) HandleListAllTags(w http.ResponseWriter, r *http.Request) {
	tags, err := h.annotations.GetAllTagsWithCounts()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, tags)
}

// HandleClearAllTags deletes all tags for all events
func (h *APIHandler) HandleClearAllTags(w http.ResponseWriter, r *http.Request) {
	if err := h.annotations.DeleteAllTagsWithCategory(storage.AnnotationCategoryHuman); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// HandleGetConfig returns the current UI configuration
func (h *APIHandler) HandleGetConfig(w http.ResponseWriter, r *http.Request) {
	cfg := config.LoadUIConfig(h.caseDir)
	writeJSON(w, cfg)
}

// HandleSetConfig updates the UI configuration
func (h *APIHandler) HandleSetConfig(w http.ResponseWriter, r *http.Request) {
	var cfg config.UIConfig
	if err := decodeJSONBody(w, r, &cfg); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if err := config.SaveUIConfig(h.caseDir, cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// Exclusion filter handlers

// HandleGetExclusionFilters returns all exclusion filters
func (h *APIHandler) HandleGetExclusionFilters(w http.ResponseWriter, r *http.Request) {
	filters, err := h.annotations.GetExclusionFilters()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if filters == nil {
		filters = []storage.ExclusionFilter{}
	}
	writeJSON(w, filters)
}

// HandleAddExclusionFilter adds a new exclusion filter
func (h *APIHandler) HandleAddExclusionFilter(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pattern    string `json:"pattern"`
		FilterType string `json:"filter_type"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	req.Pattern = strings.TrimSpace(req.Pattern)
	req.FilterType = strings.TrimSpace(req.FilterType)
	if req.Pattern == "" || len(req.Pattern) > 1000 {
		writeError(w, http.StatusBadRequest, "Pattern is required")
		return
	}
	if req.FilterType == "" {
		req.FilterType = "entity"
	}
	if req.FilterType != "entity" && req.FilterType != "path" {
		writeError(w, http.StatusBadRequest, "Filter type must be entity or path")
		return
	}
	id, err := h.annotations.AddExclusionFilter(req.Pattern, req.FilterType)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]int64{"id": id})
}

// HandleRemoveExclusionFilter removes an exclusion filter
func (h *APIHandler) HandleRemoveExclusionFilter(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid ID")
		return
	}
	if err := h.annotations.RemoveExclusionFilter(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}
