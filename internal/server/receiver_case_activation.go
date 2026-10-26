package server

import (
	"strings"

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
// would deadlock with a concurrent seal operation.
func (h *caseHost) maybeActivateReceiverCase() {
	if h == nil || !receiverCaseAutoActivationEnabled(h.cfg) || h.ingestion == nil {
		return
	}
	if h.receiverBindingIsSuppressed() {
		h.setReceiverBindingStatus(mcpStatusDeactivated)
		return
	}
	if !h.ingestion.caseAvailable() {
		h.setReceiverBindingStatus(mcpStatusWaitingForFirstBatch)
		return
	}

	// Match browser import and activation admission order. Recheck every
	// mutable predicate after acquiring the lock so a manual action that won
	// admission is never silently displaced.
	// Automatic binding is retried by the projection loop, so it must not make
	// receiver shutdown wait behind a long-running setup request. TryLock also
	// keeps this best-effort path from joining another operation's lock chain.
	if !h.importAdmission.TryLock() {
		h.setReceiverBindingStatus(mcpStatusBlockedByOperation)
		return
	}
	defer h.importAdmission.Unlock()
	if h.receiverBindingIsSuppressed() {
		h.setReceiverBindingStatus(mcpStatusDeactivated)
		return
	}
	if h.hasActiveImport() {
		h.setReceiverBindingStatus(mcpStatusBlockedByActiveImport)
		return
	}

	h.runtimeMu.RLock()
	runtime := h.runtime
	h.runtimeMu.RUnlock()
	if runtime != nil {
		if sameCaseDirectory(runtime.caseDir, h.ingestion.caseDir) {
			h.setReceiverBindingStatus(mcpStatusReady)
		} else {
			h.setReceiverBindingStatus(mcpStatusBlockedByActiveCase)
		}
		return
	}

	if err := h.activateCase(h.ingestion.caseDir); err != nil {
		if h.setReceiverBindingStatus(mcpStatusActivationFailed) {
			log.Warn().Err(err).Str("case", h.ingestion.caseName).Msg("Queryable receiver case could not be activated automatically")
		}
		return
	}
	h.setReceiverBindingStatus(mcpStatusReady)
}
