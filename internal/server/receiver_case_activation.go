package server

import (
	"strings"

	"github.com/rs/zerolog/log"
)

const (
	mcpBindingModeManual   = "manual"
	mcpBindingModeReceiver = "receiver"

	mcpStatusWaitingForFirstBatch  = "waiting_for_first_batch"
	mcpStatusWaitingForServiceCase = "waiting_for_service_case"
	mcpStatusReady                 = "ready"
	mcpStatusBlockedByActiveCase   = "blocked_by_active_case"
	mcpStatusBlockedByActiveImport = "blocked_by_active_import"
	mcpStatusBlockedByOperation    = "blocked_by_service_operation"
	mcpStatusDeactivated           = "deactivated"
	mcpStatusActivationFailed      = "activation_failed"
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
	state := h.ingestion.state()
	if state.Session == nil || !state.Session.CaseAvailable {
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

func (h *caseHost) suppressReceiverCaseAutoActivation() {
	if h == nil || !receiverCaseAutoActivationEnabled(h.cfg) {
		return
	}
	h.receiverBindingMu.Lock()
	h.receiverBindingSuppressed = true
	h.receiverBindingStatus = mcpStatusDeactivated
	h.receiverBindingMu.Unlock()
}

func (h *caseHost) markServiceCaseDeactivated() {
	h.receiverBindingMu.Lock()
	h.serviceCaseDeactivated = true
	h.receiverBindingMu.Unlock()
}

func (h *caseHost) clearServiceCaseDeactivated() {
	h.receiverBindingMu.Lock()
	h.serviceCaseDeactivated = false
	h.receiverBindingMu.Unlock()
}

func (h *caseHost) serviceCaseWasDeactivated() bool {
	h.receiverBindingMu.RLock()
	defer h.receiverBindingMu.RUnlock()
	return h.serviceCaseDeactivated
}

func (h *caseHost) receiverBindingIsSuppressed() bool {
	h.receiverBindingMu.RLock()
	defer h.receiverBindingMu.RUnlock()
	return h.receiverBindingSuppressed
}

func (h *caseHost) setReceiverBindingStatus(status string) bool {
	h.receiverBindingMu.Lock()
	defer h.receiverBindingMu.Unlock()
	changed := h.receiverBindingStatus != status
	h.receiverBindingStatus = status
	return changed
}

func (h *caseHost) receiverBindingSnapshot() (suppressed bool, status string) {
	h.receiverBindingMu.RLock()
	defer h.receiverBindingMu.RUnlock()
	return h.receiverBindingSuppressed, h.receiverBindingStatus
}

// mcpBindingState reports both the selected policy and the actual case route.
// A manually activated case is never mislabeled as the receiver binding when
// it won the single service-case slot first.
func (h *caseHost) mcpBindingState(runtime *caseRuntime) (string, string) {
	if !receiverCaseAutoActivationEnabled(h.cfg) {
		if runtime == nil {
			if h.serviceCaseWasDeactivated() {
				return mcpBindingModeManual, mcpStatusDeactivated
			}
			return mcpBindingModeManual, mcpStatusWaitingForServiceCase
		}
		return mcpBindingModeManual, mcpStatusReady
	}

	suppressed, status := h.receiverBindingSnapshot()
	if runtime != nil {
		if !suppressed && h.ingestion != nil && sameCaseDirectory(runtime.caseDir, h.ingestion.caseDir) {
			return mcpBindingModeReceiver, mcpStatusReady
		}
		if !suppressed {
			return mcpBindingModeManual, mcpStatusBlockedByActiveCase
		}
		return mcpBindingModeManual, mcpStatusReady
	}
	// Suppression is the authoritative policy state. A best-effort activation
	// attempt can lose TryLock just as a close request enables suppression and
	// leave an older transient reason in receiverBindingStatus.
	if suppressed {
		return mcpBindingModeReceiver, mcpStatusDeactivated
	}
	if status == "" {
		status = mcpStatusWaitingForFirstBatch
	}
	return mcpBindingModeReceiver, status
}
