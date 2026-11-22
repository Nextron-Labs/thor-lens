package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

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

// splitVerbatim splits a string by separator and drops the empty parts. Unlike
// splitTrimmed it keeps the blanks around a part: they belong to a value that
// is compared with the stored one as it is.
func splitVerbatim(s, sep string) []string {
	parts := strings.Split(s, sep)
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			result = append(result, p)
		}
	}
	return result
}

func splitQueryList(r *http.Request, names ...string) []string {
	for _, name := range names {
		if value := r.URL.Query().Get(name); value != "" {
			return splitTrimmed(value, ",")
		}
	}
	return nil
}

// queryList returns every value of a repeatable parameter, trimmed, without
// blank values. Unlike splitTrimmed it never splits: a value may contain a
// comma.
func queryList(r *http.Request, name string) []string {
	var result []string
	for _, value := range r.URL.Query()[name] {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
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
	agentService *AgentService // May be nil if agents not available

	operationsMu     sync.Mutex
	operationsCache  operationsMeasurement
	operationsUntil  time.Time
	operationsVolume func(string) (*operationsStorageVolume, error)

	operationsHostMu     sync.Mutex
	operationsHostCached bool
	operationsHostCount  *int
	operationsHostBasis  string

	// metaCache decodes meta.json for WithQuerySnapshot and the app state.
	metaCache caseMetaCache

	// mutedReasonsMu makes a change of the muted reasons and its publication
	// to the query engine one step.
	mutedReasonsMu sync.Mutex
}

// NewAPIHandler creates a new API handler
func NewAPIHandler(query *storage.DuckDBEngine, annotations *storage.AnnotationsStore, caseDir string, agentService *AgentService) *APIHandler {
	return &APIHandler{
		query:            query,
		annotations:      annotations,
		caseDir:          caseDir,
		agentService:     agentService,
		operationsVolume: storageVolumeForPath,
	}
}

// writeJSON answers 200 with data as JSON. It encodes the whole body before it
// writes any of it, so a value that JSON cannot encode (a NaN, a time after
// the year 9999) answers 500 with a JSON error instead of 200 with an empty
// body.
func writeJSON(w http.ResponseWriter, data interface{}) {
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(data); err != nil {
		log.Error().Err(err).Msg("Failed to encode JSON response")
		writeError(w, http.StatusInternalServerError, "Failed to encode response")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if _, err := w.Write(body.Bytes()); err != nil {
		log.Error().Err(err).Msg("Failed to write JSON response")
	}
}

// Helper to write error response
func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// requestCancelled reports whether the request's context has ended, so that
// the handler stops. When the case was closed during the request it answers
// 503: the client is still waiting and learns why. When the client went away
// it writes nothing, since no one reads the answer.
func requestCancelled(w http.ResponseWriter, r *http.Request) bool {
	if r.Context().Err() == nil {
		return false
	}
	if errors.Is(context.Cause(r.Context()), errCaseClosed) {
		writeError(w, http.StatusServiceUnavailable, errCaseClosed.Error())
	}
	return true
}

// apiError is a failed request as the client sees it: a status and the message
// written into the error body. Request parsing returns it instead of writing
// the response itself, so the caller decides when to stop.
type apiError struct {
	status int
	msg    string
}

func badRequest(msg string) *apiError {
	return &apiError{status: http.StatusBadRequest, msg: msg}
}

func internalError(msg string) *apiError {
	return &apiError{status: http.StatusInternalServerError, msg: msg}
}

func (e *apiError) write(w http.ResponseWriter) {
	writeError(w, e.status, e.msg)
}

// HandleMeta returns case metadata
func (h *APIHandler) HandleMeta(w http.ResponseWriter, r *http.Request) {
	lists, err := requestedIngestionLists(r, caseMetaIngestionLists)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	snapshot, err := h.querySnapshot(r.Context())
	if err != nil || snapshot.meta == nil {
		writeInternalError(w, r, "Metadata not available", err)
		return
	}
	meta := snapshot.meta

	counts := meta.ObjectTypeCounts
	normalized := meta.NormalizedSourceCounts()
	sourceObjectTypeCounts := meta.SourceObjectTypeCounts

	response := map[string]interface{}{
		"case_name":                        meta.CaseName,
		"source_file":                      meta.SourceFile,
		"import_time":                      meta.ImportTime,
		"tool_version":                     meta.ToolVersion,
		"input_lines":                      meta.InputLines,
		"normalized_lines":                 meta.NormalizedLines,
		"fallback_lines":                   meta.FallbackLines,
		"parse_errors":                     meta.ParseErrors,
		"timestamp_errors":                 meta.TimestampErrors,
		"import_diagnostics":               meta.ImportDiagnostics,
		"parse_error_report":               meta.ParseErrorReport,
		"timeline_rows":                    meta.TimelineRows,
		"expanded_event_rows":              meta.TimelineRows,
		"untimed_rows":                     meta.UntimedRows,
		"source_records":                   normalized.SourceRecords,
		"timeline_timed_rows":              normalized.TimelineTimedRows,
		"observation_only_rows":            meta.ObservationOnlyRows,
		"fully_untimed_rows":               normalized.FullyUntimedRows,
		"assessment_source_records":        meta.AssessmentSourceRecords,
		"timed_assessment_records":         meta.TimedAssessmentRecords,
		"detection_bearing_source_records": meta.DetectionBearingSourceRecords,
		"min_ts":                           meta.MinTs,
		"max_ts":                           meta.MaxTs,
		"object_type_counts":               counts,
		"source_object_type_counts":        sourceObjectTypeCounts,
		"time_basis_counts":                meta.TimeBasisCounts,
		"record_kind_counts":               meta.RecordKindCounts,
		"source_files":                     meta.SourceFiles,
		"source_format":                    meta.SourceFormat,
		"hostnames":                        meta.Hostnames,
		"skipped_files":                    meta.SkippedFiles,
		"ingestion":                        lists.apply(meta.Ingestion),
		"data_version":                     snapshot.generation,
	}

	writeJSON(w, response)
}

// HandleTimeKinds returns counts by time_kind
func (h *APIHandler) HandleTimeKinds(w http.ResponseWriter, r *http.Request) {
	counts, err := h.query.GetTimeKindCountsContext(r.Context(), nil)
	if err != nil {
		if requestCancelled(w, r) {
			return
		}
		writeInternalError(w, r, "Failed to count events by time kind", err)
		return
	}
	writeJSON(w, counts)
}

// HandleHostnameCounts returns counts by hostname
func (h *APIHandler) HandleHostnameCounts(w http.ResponseWriter, r *http.Request) {
	counts, err := h.query.GetHostnameCountsContext(r.Context(), nil)
	if err != nil {
		if requestCancelled(w, r) {
			return
		}
		writeInternalError(w, r, "Failed to count events by host", err)
		return
	}
	writeJSON(w, counts)
}

// HandleFilteredCounts returns object type and time kind counts for the active filter context.
func (h *APIHandler) HandleFilteredCounts(w http.ResponseWriter, r *http.Request) {
	if apiErr := rejectUnknownParameters(r, filteredCountsParameters); apiErr != nil {
		apiErr.write(w)
		return
	}
	includeUntimed, err := parseBoolQuery(r, "include_untimed")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	filter, empty, apiErr := h.parseEventFilter(r)
	if apiErr != nil {
		apiErr.write(w)
		return
	}
	if empty {
		writeJSON(w, &storage.FilteredCountsResult{
			ObjectTypes: map[string]int64{},
			TimeKinds:   map[string]int64{},
			TimeBases:   map[string]int64{},
			RecordKinds: map[string]int64{},
			Hostnames:   map[string]int64{},
			ScanStates:  map[string]int64{},
		})
		return
	}
	filter.IncludeUntimed = includeUntimed
	result, err := h.query.GetFilteredCountsWithFilterContext(r.Context(), filter)
	if err != nil {
		if requestCancelled(w, r) {
			return
		}
		writeInternalError(w, r, "Failed to count the filtered events", err)
		return
	}
	writeJSON(w, result)
}

// HandleBuckets returns time-bucketed event counts
func (h *APIHandler) HandleBuckets(w http.ResponseWriter, r *http.Request) {
	serveHistogram(h, w, r, h.query.GetBucketsWithFilterContext)
}

// HandleBucketsByType returns time-bucketed event counts grouped by object type (for stacked histogram)
func (h *APIHandler) HandleBucketsByType(w http.ResponseWriter, r *http.Request) {
	serveHistogram(h, w, r, h.query.GetBucketsByTypeWithFilterContext)
}

// HandleBucketsByScore returns time-bucketed score aggregations for score-based histogram
func (h *APIHandler) HandleBucketsByScore(w http.ResponseWriter, r *http.Request) {
	serveHistogram(h, w, r, h.query.GetBucketsByScoreWithFilterContext)
}

// serveHistogram answers one of the histogram endpoints: it validates the
// bucket size, applies the shared event filter and writes what query returns
// for the filtered events.
func serveHistogram[T any](
	h *APIHandler,
	w http.ResponseWriter,
	r *http.Request,
	query func(ctx context.Context, bucket string, filter storage.EventsFilter) ([]T, error),
) {
	if apiErr := rejectUnknownParameters(r, histogramParameters); apiErr != nil {
		apiErr.write(w)
		return
	}
	bucket, err := parseBucketQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	filter, empty, apiErr := h.parseEventFilter(r)
	if apiErr != nil {
		apiErr.write(w)
		return
	}
	if empty {
		writeJSON(w, []T{})
		return
	}
	// Without a min_date the histogram leaves out the rows dated before
	// 2000-01-01, mostly epoch and other sentinel stamps, as it always did.
	if filter.MinDate == "" {
		filter.MinDate = storage.DefaultMinDate
	}

	buckets, err := query(r.Context(), bucket, filter)
	if err != nil {
		if requestCancelled(w, r) {
			return
		}
		writeInternalError(w, r, "Failed to load the timeline histogram", err)
		return
	}

	writeJSON(w, buckets)
}

// HandleEvents returns paged events
func (h *APIHandler) HandleEvents(w http.ResponseWriter, r *http.Request) {
	if apiErr := rejectUnknownParameters(r, eventListParameters); apiErr != nil {
		apiErr.write(w)
		return
	}
	includeUntimed, err := parseBoolQuery(r, "include_untimed")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, apiErr := parseEventPage(r)
	if apiErr != nil {
		apiErr.write(w)
		return
	}
	filter, empty, apiErr := h.parseEventFilter(r)
	if apiErr != nil {
		apiErr.write(w)
		return
	}
	if empty {
		writeEventsResponse(w, &storage.EventsResult{Events: []storage.EventRow{}}, page.selectedEventID, false)
		return
	}
	filter.IncludeUntimed = includeUntimed
	filter.SortBy = page.sortBy
	filter.SortDescending = page.sortDescending
	filter.Limit = page.limit
	filter.Offset = page.offset

	selectedEventMatches, err := h.anchorSelectedEvent(r.Context(), &filter, page)
	if err != nil {
		if requestCancelled(w, r) {
			return
		}
		log.Error().Err(err).Msg("Selected event filter check failed")
		writeError(w, http.StatusInternalServerError, "Selected event filter check failed")
		return
	}

	result, err := h.query.GetEventsContext(r.Context(), filter)
	if err != nil {
		if requestCancelled(w, r) {
			return
		}
		log.Error().Err(err).Msg("Event search failed")
		writeError(w, http.StatusInternalServerError, "Event search failed")
		return
	}
	if err := h.decorateEvents(r.Context(), result.Events); err != nil {
		log.Error().Err(err).Msg("Failed to load event annotations")
		writeError(w, http.StatusInternalServerError, "Failed to load event annotations")
		return
	}

	writeEventsResponse(w, result, page.selectedEventID, selectedEventMatches)
}

// anchorSelectedEvent reports whether the selected event passes the active
// filters and, when it does, anchors the result page on it.
func (h *APIHandler) anchorSelectedEvent(ctx context.Context, filter *storage.EventsFilter, page eventPage) (bool, error) {
	if page.selectedEventID == "" {
		return false, nil
	}
	selectedFilter := *filter
	selectedFilter.EventIDs = []string{page.selectedEventID}
	if len(filter.EventIDs) > 0 {
		selectedFilter.EventIDs = intersectSlices(filter.EventIDs, selectedFilter.EventIDs)
	}
	selectedFilter.Limit = 1
	selectedFilter.Offset = 0
	selectedFilter.PartitionMonth = page.selectedEventTS
	if len(selectedFilter.EventIDs) == 0 {
		return false, nil
	}

	selectedResult, err := h.query.GetEventsContext(ctx, selectedFilter)
	if err != nil {
		return false, err
	}
	if len(selectedResult.Events) != 1 {
		return false, nil
	}
	selectedEvent := selectedResult.Events[0]
	filter.AnchorEventID = selectedEvent.EventID
	filter.AnchorTimestamp = selectedEvent.Ts
	filter.AnchorUntimed =
		selectedEvent.TimeKind == timeline.UntimedTimeKind ||
			selectedEvent.TsPrecision == timeline.UntimedTsPrecision
	return true, nil
}

// decorateEvents adds what every event list response carries besides the stored
// columns: the annotation summary and the state of the source scan.
func (h *APIHandler) decorateEvents(ctx context.Context, events []storage.EventRow) error {
	eventIDs := make([]string, len(events))
	for i := range events {
		eventIDs[i] = events[i].EventID
	}
	annotationsByEvent, err := h.annotations.GetEventAnnotationsBatch(eventIDs)
	if err != nil {
		return err
	}
	for i := range events {
		annotations := annotationsByEvent[events[i].EventID]
		if annotations == nil {
			continue
		}
		tagNames := make([]string, len(annotations.Tags))
		for j, tag := range annotations.Tags {
			tagNames[j] = tag.Name
		}
		events[i].Tags = tagNames
		events[i].Bookmarked = annotations.Bookmarked
		events[i].BookmarkCategories = annotations.BookmarkCategories
		events[i].CommentCount = annotations.CommentCount
	}
	h.enrichScanEvents(ctx, events)
	return nil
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
	laneTotals, err := h.countExistingCaseLaneTotals(r.Context(), membership)
	if err != nil {
		if requestCancelled(w, r) {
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
		selection,
		limit,
		offset,
	)
	if err != nil {
		if requestCancelled(w, r) {
			return
		}
		log.Error().Err(err).Msg("Case event search failed")
		writeError(w, http.StatusInternalServerError, "Failed to load case events")
		return
	}
	attachCaseMembershipSnapshot(result, membership)
	h.enrichScanEvents(r.Context(), result.Events)

	writeJSON(w, struct {
		*storage.EventsResult
		DismissedTotal int            `json:"dismissed_total"`
		LaneTotals     map[string]int `json:"lane_totals"`
	}{
		EventsResult:   result,
		DismissedTotal: laneTotals[caseLaneDismissed],
		LaneTotals:     laneTotals,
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

	// Only a missing row means that the event does not exist. Any other error
	// (a closed engine, an unreadable Parquet file) says nothing about the
	// event and is reported as the failure it is.
	event, err := h.query.GetEventDetailContext(r.Context(), eventID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "Event not found")
			return
		}
		if requestCancelled(w, r) {
			return
		}
		writeInternalError(w, r, "Failed to load event", err)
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
	assessmentsByEvent, err := h.annotations.GetEffectiveAIAssessmentsBatch([]string{eventID})
	if err != nil {
		log.Error().Err(err).Str("event_id", eventID).Msg("Failed to load event AI assessments")
		writeError(w, http.StatusInternalServerError, "Failed to load event AI assessments")
		return
	}
	event.AIAssessments = assessmentsByEvent[eventID]
	event.CaseDisposition, err = h.annotations.GetCaseDisposition(eventID)
	if err != nil {
		writeInternalError(w, r, "Failed to load the event's case disposition", err)
		return
	}
	h.enrichScanEvent(r.Context(), event)

	writeJSON(w, event)
}

// Tag handlers
func (h *APIHandler) HandleGetTags(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	if !h.requireEvent(w, r, eventID) {
		return
	}
	tags, err := h.annotations.GetTags(eventID)
	if err != nil {
		writeInternalError(w, r, "Failed to load event tags", err)
		return
	}
	if tags == nil {
		tags = []storage.Tag{}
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
		writeBodyError(w, err, "Invalid request body")
		return
	}
	if !h.requireEvent(w, r, eventID) {
		return
	}
	tag, err := storage.NormalizeTag(req.Tag)
	if errors.Is(err, storage.ErrDotOnlyTag) {
		writeError(w, http.StatusBadRequest, "Tag must not consist only of dots")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Tag must be between 1 and %d characters", storage.MaxTagBytes))
		return
	}
	category := strings.TrimSpace(req.Category)
	if category == "" {
		category = "human"
	}
	if category != "human" && category != "agent" {
		writeError(w, http.StatusBadRequest, "Category must be human or agent")
		return
	}
	created, err := h.annotations.AddTagIfMissing(eventID, tag, category)
	if err != nil {
		if errors.Is(err, storage.ErrReservedCaseDispositionTag) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeInternalError(w, r, "Failed to add tag", err)
		return
	}
	// created is false when the event already carried the tag: undoing this
	// request must not remove it.
	writeJSON(w, map[string]any{"status": "ok", "created": created})
}

func (h *APIHandler) HandleDeleteTag(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	tag := r.PathValue("tag")
	if !h.requireEvent(w, r, eventID) {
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
		writeInternalError(w, r, "Failed to remove tag", err)
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// HandleSetCaseDisposition records a human-only decision on every timeline
// point of the event's source record: a dismissal excludes them from the
// active Case View and default exports while preserving their evidence, and a
// confirmation (malicious or suspicious) makes them actionable. It answers the
// event's decision.
func (h *APIHandler) HandleSetCaseDisposition(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	var req struct {
		Disposition string `json:"disposition"`
		Reason      string `json:"reason"`
		Note        string `json:"note,omitempty"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeBodyError(w, err, "Invalid request body")
		return
	}
	if !h.requireEvent(w, r, eventID) {
		return
	}
	disposition := strings.TrimSpace(req.Disposition)
	failure := "Failed to dismiss event"
	switch disposition {
	case storage.CaseDispositionDismissed:
	case storage.CaseDispositionConfirmed:
		failure = "Failed to confirm event"
	default:
		writeError(w, http.StatusBadRequest, "Disposition must be dismissed or confirmed")
		return
	}
	if err := storage.ValidateCaseEventDecision(disposition, req.Reason, req.Note); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.decideCaseRecord(w, r, eventID, caseDispositionGroup{
		Disposition: disposition,
		Reason:      req.Reason,
		Note:        req.Note,
	}, failure)
}

// HandleRestoreCaseEvent ends the current human dismissal or confirmation of
// every timeline point of the event's source record without deleting any
// audit history, comments, or AI annotations. It answers the event's
// decision, active.
func (h *APIHandler) HandleRestoreCaseEvent(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	if !h.requireEvent(w, r, eventID) {
		return
	}
	h.decideCaseRecord(w, r, eventID, caseDispositionGroup{Disposition: storage.CaseDispositionActive}, "Failed to restore event")
}

// decideCaseRecord records decision on the source record of eventID and
// answers the event's decision: active when it never had one.
func (h *APIHandler) decideCaseRecord(w http.ResponseWriter, r *http.Request, eventID string, decision caseDispositionGroup, failure string) {
	decision.EventIDs = []string{eventID}
	if _, refused := h.decideCaseEvents(r.Context(), []caseDispositionGroup{decision}, true); refused != nil {
		refused.write(w, r, failure)
		return
	}
	disposition, err := h.annotations.GetCaseDisposition(eventID)
	if err != nil {
		writeInternalError(w, r, failure, err)
		return
	}
	if disposition == nil {
		disposition = &storage.CaseDisposition{
			EventID:  eventID,
			Status:   storage.CaseDispositionActive,
			Category: storage.AnnotationCategoryHuman,
		}
	}
	writeJSON(w, disposition)
}

// Comment handlers
func (h *APIHandler) HandleGetComments(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	if !h.requireEvent(w, r, eventID) {
		return
	}
	comments, err := h.annotations.GetComments(eventID)
	if err != nil {
		writeInternalError(w, r, "Failed to load event comments", err)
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
		writeBodyError(w, err, "Invalid request body")
		return
	}
	if !h.requireEvent(w, r, eventID) {
		return
	}
	comment, err := storage.NormalizeComment(req.Comment)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Comment must be between 1 and %d characters", storage.MaxCommentBytes))
		return
	}
	if err := h.annotations.AddComment(eventID, comment); err != nil {
		writeInternalError(w, r, "Failed to add comment", err)
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// HandleDeleteComment soft-deletes one comment of the event: every view and
// export leaves it out, and HandleRestoreComment, the web UI's Undo, brings
// it back. Deleting a deleted comment changes nothing. An agent comment that
// a run wrote is refused: undoing the run withdraws it.
func (h *APIHandler) HandleDeleteComment(w http.ResponseWriter, r *http.Request) {
	h.changeComment(w, r, "Failed to delete comment", h.annotations.DeleteComment)
}

// HandleRestoreComment brings back a comment of the event that
// HandleDeleteComment deleted. Restoring a live comment changes nothing.
func (h *APIHandler) HandleRestoreComment(w http.ResponseWriter, r *http.Request) {
	h.changeComment(w, r, "Failed to restore comment", h.annotations.RestoreComment)
}

// changeComment answers a deletion or restore of the comment the path names.
func (h *APIHandler) changeComment(w http.ResponseWriter, r *http.Request, failure string, change func(eventID string, id int64) (bool, error)) {
	eventID := r.PathValue("id")
	commentID, err := strconv.ParseInt(r.PathValue("commentId"), 10, 64)
	if err != nil || commentID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid comment ID")
		return
	}
	if !h.requireEvent(w, r, eventID) {
		return
	}
	_, err = change(eventID, commentID)
	var runComment *storage.AgentCommentRunError
	switch {
	case errors.As(err, &runComment):
		writeError(w, http.StatusConflict, fmt.Sprintf(
			"This AI comment was written by run %s (scenario %s). It is withdrawn by undoing that run's changes on the Agents page.",
			runComment.RunID, runComment.ScenarioID,
		))
	case errors.Is(err, storage.ErrCommentNotFound):
		writeError(w, http.StatusNotFound, "comment not found")
	case err != nil:
		writeInternalError(w, r, failure, err)
	default:
		writeJSON(w, map[string]string{"status": "ok"})
	}
}

// Bookmark handlers
func (h *APIHandler) HandleSetBookmark(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	if !h.requireEvent(w, r, eventID) {
		return
	}
	var req struct {
		Label string `json:"label"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeBodyError(w, err, "Invalid request body")
			return
		}
	}
	label, err := storage.NormalizeBookmarkLabel(req.Label)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Bookmark label must not exceed %d characters", storage.MaxBookmarkLabelBytes))
		return
	}
	if err := h.annotations.SetBookmark(eventID, label); err != nil {
		writeInternalError(w, r, "Failed to set bookmark", err)
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

func (h *APIHandler) HandleDeleteBookmark(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	if !h.requireEvent(w, r, eventID) {
		return
	}
	if err := h.annotations.DeleteBookmark(eventID); err != nil {
		writeInternalError(w, r, "Failed to remove bookmark", err)
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// Selection handlers
func (h *APIHandler) HandleListSelections(w http.ResponseWriter, r *http.Request) {
	selections, err := h.annotations.ListSelections()
	if err != nil {
		writeInternalError(w, r, "Failed to load selections", err)
		return
	}
	writeJSON(w, selections)
}

func (h *APIHandler) HandleCreateSelection(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeBodyError(w, err, "Invalid request body")
		return
	}
	name, err := storage.NormalizeSelectionName(req.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Selection name must be between 1 and %d characters", storage.MaxSelectionNameBytes))
		return
	}
	id, created, err := h.annotations.CreateSelectionIfMissing(name)
	if err != nil {
		writeInternalError(w, r, "Failed to create selection", err)
		return
	}
	if !created {
		writeError(w, http.StatusConflict, fmt.Sprintf("A selection named '%s' already exists with ID %d; add events to it or choose another name", name, id))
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
	if !h.requireSelection(w, r, selectionID) {
		return
	}
	eventIDs, err := h.annotations.GetSelectionEvents(selectionID)
	if err != nil {
		writeInternalError(w, r, "Failed to load selection events", err)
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
	if !h.requireSelection(w, r, selectionID) {
		return
	}
	var req struct {
		EventID string `json:"event_id"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeBodyError(w, err, "Invalid request body")
		return
	}
	if !h.requireEvent(w, r, req.EventID) {
		return
	}
	if err := h.annotations.AddToSelection(selectionID, req.EventID); err != nil {
		writeInternalError(w, r, "Failed to add event to selection", err)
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
	if !h.requireSelection(w, r, selectionID) {
		return
	}
	eventID := r.PathValue("eventId")
	if !h.requireEvent(w, r, eventID) {
		return
	}
	if err := h.annotations.RemoveFromSelection(selectionID, eventID); err != nil {
		writeInternalError(w, r, "Failed to remove event from selection", err)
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

// HandleListAllTags returns all unique tags with counts. With include=origin
// each tag maps to its storage.TagOriginCounts instead of its count.
func (h *APIHandler) HandleListAllTags(w http.ResponseWriter, r *http.Request) {
	withOrigin := false
	for _, raw := range r.URL.Query()["include"] {
		for _, value := range splitTrimmed(raw, ",") {
			if value != "origin" {
				writeError(w, http.StatusBadRequest, "include must contain only origin")
				return
			}
			withOrigin = true
		}
	}
	var tags any
	var err error
	if withOrigin {
		tags, err = h.annotations.GetAllTagOriginCounts()
	} else {
		tags, err = h.annotations.GetAllTagsWithCounts()
	}
	if err != nil {
		writeInternalError(w, r, "Failed to load tags", err)
		return
	}
	writeJSON(w, tags)
}

// HandleClearAllTags deletes all tags for all events
func (h *APIHandler) HandleClearAllTags(w http.ResponseWriter, r *http.Request) {
	if err := h.annotations.DeleteAllTagsWithCategory(storage.AnnotationCategoryHuman); err != nil {
		writeInternalError(w, r, "Failed to clear tags", err)
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// HandleGetConfig returns the current UI configuration
func (h *APIHandler) HandleGetConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, loadUIConfig(h.caseDir, time.Now()))
}

// HandleSetConfig updates the UI configuration
func (h *APIHandler) HandleSetConfig(w http.ResponseWriter, r *http.Request) {
	var cfg config.UIConfig
	if err := decodeJSONBody(w, r, &cfg); err != nil {
		writeBodyError(w, err, "Invalid request body")
		return
	}
	if err := config.ValidateUIConfig(cfg, time.Now()); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := saveUIConfig(h.caseDir, cfg); err != nil {
		writeInternalError(w, r, "Failed to save UI configuration", err)
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// Exclusion filter handlers

// HandleGetExclusionFilters returns all exclusion filters
func (h *APIHandler) HandleGetExclusionFilters(w http.ResponseWriter, r *http.Request) {
	filters, err := h.annotations.GetExclusionFilters()
	if err != nil {
		writeInternalError(w, r, "Failed to load exclusion filters", err)
		return
	}
	if filters == nil {
		filters = []storage.ExclusionFilter{}
	}
	writeJSON(w, filters)
}

// HandleAddExclusionFilter adds a new exclusion filter as the analyst's
// (origin analyst, client web).
func (h *APIHandler) HandleAddExclusionFilter(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pattern    string `json:"pattern"`
		FilterType string `json:"filter_type"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeBodyError(w, err, "Invalid request body")
		return
	}
	pattern, err := storage.NormalizeExclusionPattern(req.Pattern)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Pattern is required")
		return
	}
	req.FilterType = strings.TrimSpace(req.FilterType)
	if req.FilterType == "" {
		req.FilterType = "entity"
	}
	if req.FilterType != "entity" && req.FilterType != "path" {
		writeError(w, http.StatusBadRequest, "Filter type must be entity or path")
		return
	}
	id, created, err := h.annotations.AddExclusionFilter(pattern, req.FilterType)
	if err != nil {
		writeInternalError(w, r, "Failed to add exclusion filter", err)
		return
	}
	// created is false when the pattern was already saved; id is then the
	// existing filter's, which undoing this request must not remove.
	writeJSON(w, map[string]any{"id": id, "created": created})
}

// HandleRemoveExclusionFilter removes an exclusion filter
func (h *APIHandler) HandleRemoveExclusionFilter(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid ID")
		return
	}
	if err := h.annotations.RemoveExclusionFilter(id); err != nil {
		writeInternalError(w, r, "Failed to remove exclusion filter", err)
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}
