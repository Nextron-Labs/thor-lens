package server

import (
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// receiverCaseAutoActivationEnabled describes the dedicated receiver-service
// shorthand. An explicit --case always retains ownership of the service case;
// network ingestion can continue into its independently configured case.
func receiverCaseAutoActivationEnabled(cfg Config) bool {
	return strings.TrimSpace(cfg.IngestListen) != "" && strings.TrimSpace(cfg.CaseDir) == ""
}

// installIngestionService publishes the receiver service to setup APIs and
// immediately adopts a recovered queryable case. A new receiver case remains
// unbound until its first complete live batch has been materialized.
func (h *caseHost) installIngestionService(service *ingestionService) {
	h.ingestion = service
	h.maybeActivateReceiverCase()
}

// maybeActivateReceiverCase claims an empty service-case slot for a queryable
// receiver case. It must only be called without projectionMu: finalization
// takes importAdmission before projectionMu, so reversing that order here
// would deadlock with a concurrent seal operation. serviceCase documents the
// lock order and the reasons it records.
func (h *caseHost) maybeActivateReceiverCase() {
	if h == nil || !receiverCaseAutoActivationEnabled(h.cfg) || h.ingestion == nil {
		return
	}
	if h.wasDeactivated() {
		return
	}
	if !h.ingestion.caseAvailable() {
		h.recordAttempt(mcpStatusWaitingForFirstBatch)
		return
	}

	// Match browser import and activation admission order. Recheck every
	// mutable predicate after acquiring the lock so a manual action that won
	// admission is never silently displaced.
	// Automatic binding is retried by the projection loop, so it must not make
	// receiver shutdown wait behind a long-running setup request. TryLock also
	// keeps this best-effort path from joining another operation's lock chain.
	if !h.importAdmission.TryLock() {
		h.recordAttempt(mcpStatusBlockedByOperation)
		return
	}
	defer h.importAdmission.Unlock()
	if h.wasDeactivated() {
		return
	}
	if h.hasActiveImport() {
		h.recordAttempt(mcpStatusBlockedByActiveImport)
		return
	}

	h.runtimeMu.RLock()
	occupied := h.runtime != nil
	h.runtimeMu.RUnlock()
	if occupied {
		return
	}
	// An activation opens the whole case. One that failed is retried after a
	// delay that grows with every failure (liveRetryDelay), not at every
	// projection tick; the checks above still report why the slot is empty.
	now := time.Now()
	if !h.activationDue(now) {
		return
	}

	err := h.activateCase(h.ingestion.caseDir)
	h.recordActivation(now, err)
	if err != nil {
		if h.recordAttempt(mcpStatusActivationFailed) {
			log.Warn().Err(err).Str("case", h.ingestion.caseName).Msg("Queryable receiver case could not be activated automatically")
		}
	}
}
