package server

import (
	"errors"
	"maps"
	"net/http"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/rs/zerolog/log"
)

// cloneHealthCauses copies a summary's health causes into case metadata,
// which shares no memory with the summary.
func cloneHealthCauses(causes map[string]int64) map[string]int64 {
	return maps.Clone(causes)
}

// healthAcknowledgingReceiver is a receiver whose session-level health
// causes the analyst can acknowledge: *ingest.Receiver.
type healthAcknowledgingReceiver interface {
	AcknowledgeHealth(by, client string, seen map[string]int64) error
}

// acknowledgeIngestionHealthRequest names the session-level health causes
// the analyst saw, as GET /api/ingest gave them in session.health_causes.
type acknowledgeIngestionHealthRequest struct {
	Causes map[string]int64 `json:"causes"`
}

// handleAcknowledgeIngestionHealth answers POST /api/ingest/health/acknowledge:
// the analyst (origin analyst, client web) acknowledges the causes of a
// degraded receiver session health that no scan carries. The receiver
// records who acknowledged which causes and when, and keeps any cause that
// arrived after the analyst looked.
func (h *caseHost) handleAcknowledgeIngestionHealth(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequest(w, r) {
		return
	}
	var receiver healthAcknowledgingReceiver
	if h.ingestion != nil {
		receiver, _ = h.ingestion.receiver.(healthAcknowledgingReceiver)
	}
	if receiver == nil {
		writeError(w, http.StatusNotFound, "network ingestion is not enabled")
		return
	}
	var request acknowledgeIngestionHealthRequest
	if err := decodeJSONBody(w, r, &request); err != nil {
		writeBodyError(w, err, "request body must be a JSON object containing causes, a map of cause names to counts")
		return
	}
	switch err := receiver.AcknowledgeHealth("analyst", "web", request.Causes); {
	case err == nil:
	case errors.Is(err, ingest.ErrNothingToAcknowledge):
		writeError(w, http.StatusConflict, "the receiver health has no cause to acknowledge, or its causes changed; review them and try again")
		return
	case errors.Is(err, ingest.ErrAlreadyFinalized), errors.Is(err, ingest.ErrFinalizing),
		errors.Is(err, ingest.ErrReceiveFailed), errors.Is(err, ingest.ErrClosed):
		writeError(w, http.StatusConflict, "the receiver health can only be acknowledged while the receiver case is open")
		return
	default:
		log.Error().Err(err).Str("case", h.ingestion.caseName).Msg("Network ingestion health acknowledgement failed")
		writeError(w, http.StatusInternalServerError, "the receiver health acknowledgement could not be stored")
		return
	}
	writeJSON(w, h.ingestionState())
}
