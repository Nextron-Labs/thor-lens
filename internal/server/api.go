package server

import (
	"encoding/json"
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

	// Get object type counts from DuckDB for accuracy
	counts, err := h.query.GetObjectTypeCounts()
	if err != nil {
		log.Warn().Err(err).Msg("Failed to get object type counts from DuckDB")
		counts = h.meta.ObjectTypeCounts
	}

	response := map[string]interface{}{
		"case_name":          h.meta.CaseName,
		"source_file":        h.meta.SourceFile,
		"import_time":        h.meta.ImportTime,
		"tool_version":       h.meta.ToolVersion,
		"input_lines":        h.meta.InputLines,
		"timeline_rows":      h.meta.TimelineRows,
		"min_ts":             h.meta.MinTs,
		"max_ts":             h.meta.MaxTs,
		"object_type_counts": counts,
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

// HandleFilteredCounts returns object type and time kind counts filtered by time range
func (h *APIHandler) HandleFilteredCounts(w http.ResponseWriter, r *http.Request) {
	from := r.URL.Query().Get("from")
	to := r.URL.Query().Get("to")
	minDate := r.URL.Query().Get("min_date")
	maxDate := r.URL.Query().Get("max_date")

	result, err := h.query.GetFilteredCounts(from, to, minDate, maxDate)
	if err != nil {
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

	buckets, err := h.query.GetBucketsByType(from, to, bucket, minDate)
	if err != nil {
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

	buckets, err := h.query.GetBucketsByScore(from, to, bucket, minDate)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, buckets)
}

// HandleEvents returns paged events
func (h *APIHandler) HandleEvents(w http.ResponseWriter, r *http.Request) {
	from := r.URL.Query().Get("from")
	to := r.URL.Query().Get("to")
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
	bookmarkedOnly := r.URL.Query().Get("bookmarked") == "true"
	taggedOnly := r.URL.Query().Get("tagged") == "true"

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

	var objectTypes []string
	if objectTypesStr != "" {
		for _, ot := range splitTrimmed(objectTypesStr, ",") {
			if ot != "" {
				objectTypes = append(objectTypes, ot)
			}
		}
	}
	if objectTypeMode == "" {
		objectTypeMode = "include"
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

	limit := 100
	if l := r.URL.Query().Get("limit"); l != "" {
		if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if limit > 2000 {
		limit = 2000 // Hard cap
	}

	offset := 0
	if o := r.URL.Query().Get("offset"); o != "" {
		if parsed, err := strconv.Atoi(o); err == nil && parsed >= 0 {
			offset = parsed
		}
	}

	// Parse min_score filter
	var minScore float64
	if ms := r.URL.Query().Get("min_score"); ms != "" {
		if parsed, err := strconv.ParseFloat(ms, 64); err == nil && parsed >= 0 {
			minScore = parsed
		}
	}

	// Build list of event IDs to filter by (from tags/bookmarks)
	var eventIDFilter []string
	needsEventIDFilter := false

	// Filter by tags
	if len(tags) > 0 {
		taggedIDs, err := h.annotations.GetEventIDsByTags(tags, tagLogic)
		if err != nil {
			log.Warn().Err(err).Msg("Failed to get event IDs by tags")
		} else {
			eventIDFilter = taggedIDs
			needsEventIDFilter = true
		}
	}

	// Filter by bookmarked
	if bookmarkedOnly {
		bookmarkedIDs, err := h.annotations.GetBookmarkedEventIDs()
		if err != nil {
			log.Warn().Err(err).Msg("Failed to get bookmarked event IDs")
		} else {
			if needsEventIDFilter {
				// Intersect with existing filter
				eventIDFilter = intersectSlices(eventIDFilter, bookmarkedIDs)
			} else {
				eventIDFilter = bookmarkedIDs
				needsEventIDFilter = true
			}
		}
	}

	// Filter by tagged (any tag)
	if taggedOnly && len(tags) == 0 {
		taggedIDs, err := h.annotations.GetTaggedEventIDs()
		if err != nil {
			log.Warn().Err(err).Msg("Failed to get tagged event IDs")
		} else {
			if needsEventIDFilter {
				// Intersect with existing filter
				eventIDFilter = intersectSlices(eventIDFilter, taggedIDs)
			} else {
				eventIDFilter = taggedIDs
				needsEventIDFilter = true
			}
		}
	}

	// If we need to filter by event IDs but have none, return empty result
	if needsEventIDFilter && len(eventIDFilter) == 0 {
		writeJSON(w, &storage.EventsResult{
			Events:            []storage.EventRow{},
			HiddenByTimeRange: 0,
		})
		return
	}

	// Get exclusion patterns from annotations
	exclusionPatterns, err := h.annotations.GetExclusionPatterns()
	if err != nil {
		log.Warn().Err(err).Msg("Failed to get exclusion patterns")
		exclusionPatterns = nil
	}

	result, err := h.query.GetEvents(storage.EventsFilter{
		From:              from,
		To:                to,
		MinDate:           minDate,
		MaxDate:           maxDate,
		ObjectType:        objectType,
		ObjectTypes:       objectTypes,
		ObjectTypeMode:    objectTypeMode,
		TimeKinds:         timeKinds,
		TimeKindMode:      timeKindMode,
		Search:            query,
		EventIDs:          eventIDFilter,
		MinScore:          minScore,
		ExclusionPatterns: exclusionPatterns,
		Limit:             limit,
		Offset:            offset,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Merge with annotations
	for i := range result.Events {
		annotations, _ := h.annotations.GetEventAnnotations(result.Events[i].EventID)
		// Convert []Tag to []string for backward compatibility
		tagNames := make([]string, len(annotations.Tags))
		for j, tag := range annotations.Tags {
			tagNames[j] = tag.Name
		}
		result.Events[i].Tags = tagNames
		result.Events[i].Bookmarked = annotations.Bookmarked
		result.Events[i].CommentCount = annotations.CommentCount
	}

	writeJSON(w, result)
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
	annotations, _ := h.annotations.GetEventAnnotations(eventID)
	// Convert []Tag to []string for backward compatibility
	tagNames := make([]string, len(annotations.Tags))
	for i, tag := range annotations.Tags {
		tagNames[i] = tag.Name
	}
	event.Tags = tagNames
	event.Bookmarked = annotations.Bookmarked
	event.Comments, _ = h.annotations.GetComments(eventID)

	writeJSON(w, event)
}

// Tag handlers
func (h *APIHandler) HandleGetTags(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	exists, err := h.query.EventExists(eventID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to verify event ID")
		return
	}
	if !exists {
		writeError(w, http.StatusNotFound, "Event not found: "+eventID)
		return
	}
	category := req.Category
	if category == "" {
		category = "human"
	}
	if err := h.annotations.AddTag(eventID, req.Tag, category); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

func (h *APIHandler) HandleDeleteTag(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	tag := r.PathValue("tag")
	if err := h.annotations.DeleteTag(eventID, tag); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// Comment handlers
func (h *APIHandler) HandleGetComments(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	exists, err := h.query.EventExists(eventID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to verify event ID")
		return
	}
	if !exists {
		writeError(w, http.StatusNotFound, "Event not found: "+eventID)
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
	exists, err := h.query.EventExists(eventID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to verify event ID")
		return
	}
	if !exists {
		writeError(w, http.StatusNotFound, "Event not found: "+eventID)
		return
	}
	var req struct {
		Label string `json:"label"`
	}
	json.NewDecoder(r.Body).Decode(&req) // Label is optional
	if err := h.annotations.SetBookmark(eventID, req.Label); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

func (h *APIHandler) HandleDeleteBookmark(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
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
	selectionID, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	eventIDs, err := h.annotations.GetSelectionEvents(selectionID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, eventIDs)
}

func (h *APIHandler) HandleAddToSelection(w http.ResponseWriter, r *http.Request) {
	selectionID, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var req struct {
		EventID string `json:"event_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if err := h.annotations.AddToSelection(selectionID, req.EventID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

func (h *APIHandler) HandleRemoveFromSelection(w http.ResponseWriter, r *http.Request) {
	selectionID, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	eventID := r.PathValue("eventId")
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
	if err := h.annotations.DeleteAllTags(); err != nil {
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
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if req.Pattern == "" {
		writeError(w, http.StatusBadRequest, "Pattern is required")
		return
	}
	if req.FilterType == "" {
		req.FilterType = "entity"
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

