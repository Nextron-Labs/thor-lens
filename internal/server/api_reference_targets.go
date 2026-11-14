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

	events, err := h.query.GetEventsMatchingReferenceIDsForCorrelationContext(r.Context(), []string{targetID}, limit+1)
	if err != nil {
		if requestCancelled(w, r) {
			return
		}
		log.Error().Err(err).Str("target_id", targetID).Msg("Reference target lookup failed")
		writeError(w, http.StatusInternalServerError, "Reference target lookup failed")
		return
	}

	hasMore := len(events) > limit
	if hasMore {
		events = events[:limit]
	}
	if err := h.decorateEvents(r.Context(), events); err != nil {
		log.Error().Err(err).Str("target_id", targetID).Msg("Failed to load reference target annotations")
		writeError(w, http.StatusInternalServerError, "Failed to load event annotations")
		return
	}

	writeJSON(w, &referenceTargetResponse{
		TargetID: targetID,
		Events:   events,
		HasMore:  hasMore,
	})
}
