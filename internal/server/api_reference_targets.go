package server

import (
	"net/http"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/rs/zerolog/log"
)

const (
	defaultReferenceTargetLimit = 25
	maxReferenceTargetLimit     = 100
)

type referenceTargetResponse struct {
	TargetID string             `json:"target_id"`
	Events   []storage.EventRow `json:"events"`
	HasMore  bool               `json:"has_more"`
}

// HandleReferenceTargets resolves an exact reference target to timeline events.
// Object and event ID comparisons are case-insensitive in the storage query.
func (h *APIHandler) HandleReferenceTargets(w http.ResponseWriter, r *http.Request) {
	targetID := strings.TrimSpace(r.URL.Query().Get("target_id"))
	if targetID == "" {
		writeError(w, http.StatusBadRequest, "target_id is required")
		return
	}

	limit, err := parseIntQuery(
		r,
		"limit",
		defaultReferenceTargetLimit,
		1,
		maxReferenceTargetLimit,
	)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	events, err := h.query.GetEventsMatchingReferenceIDsForCorrelation([]string{targetID}, limit+1)
	if err != nil {
		log.Error().Err(err).Str("target_id", targetID).Msg("Reference target lookup failed")
		writeError(w, http.StatusInternalServerError, "Reference target lookup failed")
		return
	}

	hasMore := len(events) > limit
	if hasMore {
		events = events[:limit]
	}
	if err := h.mergeEventSummaryAnnotations(events); err != nil {
		log.Error().Err(err).Str("target_id", targetID).Msg("Failed to load reference target annotations")
		writeError(w, http.StatusInternalServerError, "Failed to load event annotations")
		return
	}
	h.enrichScanEvents(r.Context(), events)

	writeJSON(w, &referenceTargetResponse{
		TargetID: targetID,
		Events:   events,
		HasMore:  hasMore,
	})
}

func (h *APIHandler) mergeEventSummaryAnnotations(events []storage.EventRow) error {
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
	return nil
}
