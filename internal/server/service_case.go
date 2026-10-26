package server

import (
	"fmt"
	"path/filepath"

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

// deactivateCase makes the active runtime unavailable before releasing its
// resources. activationMu prevents a replacement runtime from being installed
// until the old one has finished closing.
func (h *caseHost) deactivateCase() bool {
	h.activationMu.Lock()
	defer h.activationMu.Unlock()

	h.runtimeMu.Lock()
	runtime := h.runtime
	h.runtime = nil
	h.runtimeMu.Unlock()
	if runtime == nil {
		return false
	}

	runtime.Close()
	log.Info().Str("case", runtime.meta.CaseName).Str("case_dir", runtime.caseDir).Msg("Case closed")
	return true
}

func (h *caseHost) activateCase(caseDir string) error {
	h.activationMu.Lock()
	defer h.activationMu.Unlock()

	h.runtimeMu.RLock()
	alreadyActive := h.runtime != nil
	h.runtimeMu.RUnlock()
	if alreadyActive {
		return fmt.Errorf("a case is already active")
	}

	absCaseDir, err := filepath.Abs(caseDir)
	if err != nil {
		return fmt.Errorf("resolve case directory: %w", err)
	}
	// One process per case. newCaseRuntime reconciles the case's pending and
	// running agent runs as interrupted by a previous process, so the lock comes
	// first and stays with the runtime until it is closed. The lock is nil when
	// it could not be taken (see lockCase) and the case opens without it.
	lock, err := lockCase(absCaseDir)
	if err != nil {
		return err
	}
	runtime, err := newCaseRuntime(h.cfg, absCaseDir)
	if err != nil {
		_ = lock.Close()
		return fmt.Errorf("open case %s: %w", filepath.Base(absCaseDir), err)
	}
	runtime.lock = lock

	h.runtimeMu.Lock()
	h.runtime = runtime
	h.runtimeMu.Unlock()
	h.clearServiceCaseDeactivated()
	log.Info().Str("case", runtime.meta.CaseName).Str("case_dir", absCaseDir).Msg("Case activated")
	return nil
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
