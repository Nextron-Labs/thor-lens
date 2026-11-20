package server

import (
	"fmt"
	"path/filepath"
	"sync"
	"time"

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

// serviceCase is the service's single case slot: the runtime that the case
// API, MCP and the built-in AI workers use, and what app-state reports about
// how MCP is bound to it. caseHost embeds it.
//
// The binding policy follows from the configuration
// (receiverCaseAutoActivationEnabled). In the manual policy only an operator,
// a browser import or --case fills the slot. In the receiver policy the
// projection loop also fills the empty slot with the receiver's case once it
// is queryable (maybeActivateReceiverCase); it never replaces an active case.
//
// The slot empties only by an operator's close, deactivateCase(true), or at
// shutdown, deactivateCase(false). An operator's close sets deactivated, which
// nothing clears: it pauses receiver binding until the process restarts, and
// an operator can still activate a case. lastAttempt is why the receiver's
// last automatic attempt left the slot empty. mcpBindingState reports:
//
//	policy    slot                     deactivated  binding_mode  status_reason
//	manual    empty                    no           manual        waiting_for_service_case
//	manual    empty                    yes          manual        deactivated
//	manual    active                   -            manual        ready
//	receiver  empty                    no           receiver      lastAttempt (waiting_for_first_batch before one)
//	receiver  empty                    yes          receiver      deactivated
//	receiver  active, receiver's case  no           receiver      ready
//	receiver  active, another case     no           manual        blocked_by_active_case
//	receiver  active                   yes          manual        ready
//	either    closing                  -            the policy's  deactivated
//
// lastAttempt is waiting_for_first_batch, blocked_by_service_operation,
// blocked_by_active_import or activation_failed. It is read only while the
// slot is empty and binding is not paused, so an attempt that stops because
// of either records nothing. A failed activation is logged only when it
// changes the reason.
//
// Lock order: while holding one of these locks, take only those to its right.
//
//	ingestionService.mutationMu -> caseHost.importAdmission ->
//	ingestionService.projectionMu -> activationMu -> runtimeMu -> caseRuntime.lifecycleMu
//
// importAdmission serializes the launcher's mutations: activation, close,
// removal, upload admission, import publication and sealing. Automatic
// binding only TryLocks it, outside projectionMu, so it never waits behind
// them. activationMu serializes filling and emptying the slot, and
// commitCaseDataWithLease holds it so that no runtime is built from a
// half-published case. Readers hold runtimeMu only to take a lifecycle
// reference (acquireRequest, acquireOperation) and release it before they
// wait, so that deactivateCase can cancel them. bindingMu and caseHost.jobsMu
// are leaves.
type serviceCase struct {
	activationMu sync.Mutex
	runtimeMu    sync.RWMutex
	runtime      *caseRuntime // guarded by runtimeMu

	bindingMu   sync.Mutex // guards the fields below
	deactivated bool
	lastAttempt string
	// activationFailures counts the automatic activations that failed in a
	// row, and activationRetryAt is when the next may run (liveRetryDelay).
	activationFailures int
	activationRetryAt  time.Time
}

// wasDeactivated reports whether an operator has closed the service case
// since the process started.
func (s *serviceCase) wasDeactivated() bool {
	s.bindingMu.Lock()
	defer s.bindingMu.Unlock()
	return s.deactivated
}

// recordAttempt records why an automatic activation attempt left the slot
// empty and reports whether the reason changed.
func (s *serviceCase) recordAttempt(reason string) bool {
	s.bindingMu.Lock()
	defer s.bindingMu.Unlock()
	changed := s.lastAttempt != reason
	s.lastAttempt = reason
	return changed
}

// activationDue reports whether an automatic activation may run at now: at
// once, unless the last one failed and its retry is not due yet.
func (s *serviceCase) activationDue(now time.Time) bool {
	s.bindingMu.Lock()
	defer s.bindingMu.Unlock()
	return s.activationFailures == 0 || !now.Before(s.activationRetryAt)
}

// recordActivation schedules the retry of an automatic activation that
// failed at now, and resets the delay after one that succeeded.
func (s *serviceCase) recordActivation(now time.Time, err error) {
	s.bindingMu.Lock()
	defer s.bindingMu.Unlock()
	if err == nil {
		s.activationFailures, s.activationRetryAt = 0, time.Time{}
		return
	}
	s.activationFailures++
	s.activationRetryAt = now.Add(liveRetryDelay(s.activationFailures))
}

func (s *serviceCase) binding() (deactivated bool, lastAttempt string) {
	s.bindingMu.Lock()
	defer s.bindingMu.Unlock()
	return s.deactivated, s.lastAttempt
}

// deactivateCase makes the active runtime unavailable before releasing its
// resources. An explicit deactivation is an operator's close: it marks the
// service case deactivated before it detaches the runtime, so the projection
// loop cannot refill the slot as soon as the close releases importAdmission.
// activationMu prevents a replacement runtime from being installed until the
// old one has finished closing.
func (h *caseHost) deactivateCase(explicit bool) bool {
	if explicit {
		h.bindingMu.Lock()
		h.deactivated = true
		h.bindingMu.Unlock()
	}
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
	// The line a person without the web interface waits for: from here on an
	// MCP client can connect, at the address the start output named.
	opened := log.Info().Str("case", runtime.meta.CaseName).Str("case_dir", absCaseDir)
	if endpoint := h.cfg.Connection().MCPEndpoint; endpoint != "" {
		opened.Str("mcp", endpoint).Msg("Case is open, MCP clients can connect")
	} else {
		opened.Msg("Case is open")
	}
	return nil
}

// serviceCaseView is one reading of the service case: what mcpBindingState
// reports on.
type serviceCaseView struct {
	receiverPolicy bool // receiverCaseAutoActivationEnabled
	deactivated    bool
	lastAttempt    string
	// runtime is the runtime app-state can use: nil while the slot is empty
	// and while closing is set.
	runtime *caseRuntime
	closing bool
	// ingestionCaseDir is the receiver's case, "" without a receiver.
	ingestionCaseDir string
}

// serviceCaseView reads the service case for app-state, which found runtime
// in the slot, or a runtime that is closing.
func (h *caseHost) serviceCaseView(runtime *caseRuntime, closing bool) serviceCaseView {
	view := serviceCaseView{
		receiverPolicy: receiverCaseAutoActivationEnabled(h.cfg),
		runtime:        runtime,
		closing:        closing,
	}
	view.deactivated, view.lastAttempt = h.binding()
	if h.ingestion != nil {
		view.ingestionCaseDir = h.ingestion.caseDir
	}
	return view
}

// mcpBindingState reports both the selected policy and the actual case route,
// as the table on serviceCase shows. A manually activated case is never
// mislabeled as the receiver binding when it won the single service-case slot
// first.
func mcpBindingState(view serviceCaseView) (string, string) {
	policy := mcpBindingModeManual
	if view.receiverPolicy {
		policy = mcpBindingModeReceiver
	}
	if view.closing {
		// App-state no longer advertises a runtime that is closing.
		return policy, mcpStatusDeactivated
	}
	if !view.receiverPolicy {
		if view.runtime == nil {
			if view.deactivated {
				return mcpBindingModeManual, mcpStatusDeactivated
			}
			return mcpBindingModeManual, mcpStatusWaitingForServiceCase
		}
		return mcpBindingModeManual, mcpStatusReady
	}

	if runtime := view.runtime; runtime != nil {
		if !view.deactivated && view.ingestionCaseDir != "" && sameCaseDirectory(runtime.caseDir, view.ingestionCaseDir) {
			return mcpBindingModeReceiver, mcpStatusReady
		}
		if !view.deactivated {
			return mcpBindingModeManual, mcpStatusBlockedByActiveCase
		}
		return mcpBindingModeManual, mcpStatusReady
	}
	// The pause is the authoritative policy state. A best-effort activation
	// attempt can lose TryLock just as a close request pauses binding and
	// leave an older transient reason in lastAttempt.
	if view.deactivated {
		return mcpBindingModeReceiver, mcpStatusDeactivated
	}
	if view.lastAttempt == "" {
		return mcpBindingModeReceiver, mcpStatusWaitingForFirstBatch
	}
	return mcpBindingModeReceiver, view.lastAttempt
}
