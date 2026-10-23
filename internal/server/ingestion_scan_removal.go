package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/rs/zerolog/log"
)

const (
	scanRemovalTokenTTL  = 10 * time.Minute
	maxScanRemovalTokens = 256
	scanRemovalTimeout   = 30 * time.Minute
)

type scanRemovalToken struct {
	ScanRef              string
	SessionID            string
	Records              int64
	Bytes                int64
	LastReceivedAt       string
	AffectedEvents       int64
	AnnotationReferences int64
	CreatedAt            time.Time
	ExpiresAt            time.Time
}

type scanRemovalPreviewDTO struct {
	Scan                 ingest.ScanSummary `json:"scan"`
	Removable            bool               `json:"removable"`
	BlockingReason       string             `json:"blocking_reason,omitempty"`
	AnnotationReferences int64              `json:"annotation_references,omitempty"`
	AffectedEvents       int64              `json:"affected_events,omitempty"`
	ConfirmationToken    string             `json:"confirmation_token,omitempty"`
	ExpiresAt            *time.Time         `json:"expires_at,omitempty"`
}

type scanRemovalResponseDTO struct {
	RemovedScan ingest.ScanSummary  `json:"removed_scan"`
	Ingestion   ingestionServiceDTO `json:"ingestion"`
	Warning     string              `json:"warning,omitempty"`
}

func (h *caseHost) handlePreviewIngestionScanRemoval(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequest(w, r) {
		return
	}
	if h.ingestion == nil {
		writeError(w, http.StatusNotFound, "network ingestion is not enabled")
		return
	}
	preview, err := h.ingestion.previewScanRemoval(r.Context(), r.PathValue("scanRef"), true)
	if err != nil {
		h.writeScanRemovalError(w, err)
		return
	}
	writeJSON(w, preview)
}

func (h *caseHost) handleRemoveIngestionScan(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequest(w, r) {
		return
	}
	if h.ingestion == nil {
		writeError(w, http.StatusNotFound, "network ingestion is not enabled")
		return
	}
	token, ok := parseCaseRemovalPrecondition(r.Header.Get("If-Match"))
	if !ok {
		writeError(w, http.StatusPreconditionRequired, "received scan removal requires a current confirmation token; preview the removal and try again")
		return
	}

	// Once the protected mutation starts, finish or roll it back even if the
	// browser tab disconnects. The bounded context still prevents an unbounded
	// rebuild during shutdown or storage failure.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), scanRemovalTimeout)
	defer cancel()
	removed, warning, err := h.ingestion.removeScan(ctx, r.PathValue("scanRef"), token)
	if err != nil {
		h.writeScanRemovalError(w, err)
		return
	}
	writeJSON(w, scanRemovalResponseDTO{
		RemovedScan: removed,
		Ingestion:   h.ingestionState(),
		Warning:     warning,
	})
}

func (h *caseHost) writeScanRemovalError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ingest.ErrScanNotFound), errors.Is(err, ingest.ErrScanRemoved):
		writeError(w, http.StatusNotFound, "received scan was not found; refresh the receiver state")
	case errors.Is(err, ingest.ErrScanConnected):
		writeError(w, http.StatusConflict, "this scan still has an active sender connection; stop or disconnect that sender before removing it")
	case errors.Is(err, ingest.ErrAlreadyFinalized), errors.Is(err, ingest.ErrFinalizing), errors.Is(err, ingest.ErrClosed):
		writeError(w, http.StatusConflict, "received scans can only be removed while the receiver case is open")
	case errors.Is(err, errScanRemovalBlocked):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, errScanRemovalTokenRequired):
		writeError(w, http.StatusPreconditionRequired, err.Error())
	case errors.Is(err, errScanRemovalTokenChanged):
		writeError(w, http.StatusPreconditionFailed, err.Error())
	default:
		log.Error().Err(err).Msg("Received scan removal failed")
		writeError(w, http.StatusInternalServerError, "received scan could not be removed safely")
	}
}

var (
	errScanRemovalBlocked       = errors.New("received scan removal is blocked")
	errScanRemovalTokenRequired = errors.New("received scan removal confirmation is missing")
	errScanRemovalTokenChanged  = errors.New("received scan changed after removal was confirmed")
)

func (s *ingestionService) previewScanRemoval(ctx context.Context, scanRef string, issueToken bool) (scanRemovalPreviewDTO, error) {
	receiver, ok := s.receiver.(mutableNetworkIngestionReceiver)
	if !ok {
		return scanRemovalPreviewDTO{}, fmt.Errorf("%w: receiver does not support scan management", errScanRemovalBlocked)
	}
	scanRef = strings.TrimSpace(scanRef)
	if scanRef == "" {
		return scanRemovalPreviewDTO{}, ingest.ErrScanNotFound
	}

	s.projectionMu.Lock()
	defer s.projectionMu.Unlock()
	removal, err := receiver.PreviewScanRemoval(scanRef)
	if err != nil {
		return scanRemovalPreviewDTO{}, err
	}
	snapshot := s.receiver.Snapshot()
	scan := scanSummaryForRemoval(snapshot, removal)
	stats, activeAgent, err := s.scanRemovalReferenceStats(ctx, removal)
	if err != nil {
		return scanRemovalPreviewDTO{}, fmt.Errorf("inspect received scan references: %w", err)
	}

	preview := scanRemovalPreviewDTO{
		Scan: scan, Removable: true,
		AnnotationReferences: stats.ReferencedEventIDs,
		AffectedEvents:       stats.Events,
	}
	preview.BlockingReason = s.scanRemovalBlockingReason(removal, activeAgent, stats)
	preview.Removable = preview.BlockingReason == ""
	if !preview.Removable || !issueToken {
		return preview, nil
	}

	token, expiresAt, err := s.issueScanRemovalToken(snapshot.SessionID, removal, stats)
	if err != nil {
		return scanRemovalPreviewDTO{}, err
	}
	preview.ConfirmationToken = token
	preview.ExpiresAt = &expiresAt
	return preview, nil
}

func (s *ingestionService) scanRemovalBlockingReason(
	removal ingest.ScanRemoval,
	activeAgent bool,
	stats storage.ScanEventReferenceStats,
) string {
	switch {
	case removal.Connected || removal.ActiveConnections > 0:
		return "A sender connection is still associated with this scan. Stop or disconnect it before removing the scan."
	case activeAgent:
		return "An AI agent is currently analyzing this case. Wait for it to finish or stop it before changing the evidence set."
	case stats.ReferencedEventIDs > 0:
		return fmt.Sprintf("%d saved analyst or agent reference(s) point to evidence from this scan. Remove those annotations or selections first.", stats.ReferencedEventIDs)
	}
	return ""
}

func scanSummaryForRemoval(snapshot ingest.Snapshot, removal ingest.ScanRemoval) ingest.ScanSummary {
	for _, scan := range snapshot.Scans {
		if scan.ScanRef == removal.ScanRef {
			return scan
		}
	}
	return ingest.ScanSummary{
		ScanRef: removal.ScanRef, Hostname: removal.Hostname, ScanID: removal.ScanID,
		Records: removal.Records, FirstReceivedAt: removal.FirstReceivedAt,
		LastReceivedAt: removal.LastReceivedAt, StartupObservedAt: removal.StartupObservedAt,
		FinishObserved: removal.FinishObserved, Connected: removal.Connected,
		ActiveConnections: removal.ActiveConnections,
	}
}

// scanRemovalReferenceStats is the read-only preview path. A lifecycle reference
// lets us release host locks before waiting for a query lease.
func (s *ingestionService) scanRemovalReferenceStats(
	ctx context.Context,
	removal ingest.ScanRemoval,
) (storage.ScanEventReferenceStats, bool, error) {
	if s.host != nil {
		s.host.runtimeMu.RLock()
		runtime := s.host.runtime
		var release func()
		var acquired bool
		if runtime != nil && sameCaseDirectory(runtime.caseDir, s.caseDir) {
			release, acquired = runtime.acquireOperation()
		}
		s.host.runtimeMu.RUnlock()
		if acquired {
			defer release()
			lease, err := runtime.query.AcquireQueryGeneration(0)
			if err != nil {
				return storage.ScanEventReferenceStats{}, false, err
			}
			defer lease.Release()
			return s.scanRemovalReferenceStatsWithLease(ctx, removal, runtime, lease)
		}
	}
	return s.scanRemovalReferenceStatsWithLease(ctx, removal, nil, nil)
}

// The mutation path supplies the runtime captured before publication and its
// exclusive lease. Do not look up the host's runtime again: deactivation may
// detach it while waiting for this operation to finish.
func (s *ingestionService) scanRemovalReferenceStatsWithLease(
	ctx context.Context,
	removal ingest.ScanRemoval,
	runtime *caseRuntime,
	lease *storage.QueryGenerationLease,
) (storage.ScanEventReferenceStats, bool, error) {
	s.statusMu.RLock()
	materialized := s.liveSnapshot.Materialized
	s.statusMu.RUnlock()
	if s.host == nil || !materialized {
		return storage.ScanEventReferenceStats{}, false, nil
	}
	if runtime != nil {
		activeAgent := runtime.agentService != nil && runtime.agentService.HasActiveRuns()
		references, err := runtime.annotations.ReferencedEventIDs()
		if err != nil {
			return storage.ScanEventReferenceStats{}, activeAgent, err
		}
		if runtime.agentService != nil {
			agentReferences, err := runtime.agentService.ReferencedEventIDs()
			if err != nil {
				return storage.ScanEventReferenceStats{}, activeAgent, err
			}
			references = append(references, agentReferences...)
		}
		stats, err := runtime.query.ScanEventReferenceStatsWithLeaseContext(ctx, lease, storage.ScanIdentity{
			Hostname: removal.Hostname, ScanID: removal.ScanID,
		}, references)
		return stats, activeAgent, err
	}

	// The receiver case does not need to be open in the analysis view for scan
	// management. Open short-lived read helpers only when the materialized case
	// and annotation sidecar already exist; a preview must not create analyst
	// state as a side effect.
	query, err := storage.NewDuckDBEngine(s.caseDir)
	if err != nil {
		return storage.ScanEventReferenceStats{}, false, err
	}
	defer query.Close()
	references := []string(nil)
	annotationsPath := filepath.Join(s.caseDir, "annotations.sqlite")
	if info, statErr := os.Lstat(annotationsPath); statErr == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return storage.ScanEventReferenceStats{}, false, fmt.Errorf("annotations sidecar is not a regular file")
		}
		annotations, openErr := storage.NewAnnotationsStore(s.caseDir)
		if openErr != nil {
			return storage.ScanEventReferenceStats{}, false, openErr
		}
		references, err = annotations.ReferencedEventIDs()
		closeErr := annotations.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			return storage.ScanEventReferenceStats{}, false, err
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return storage.ScanEventReferenceStats{}, false, statErr
	}
	agentStatusPath := filepath.Join(s.caseDir, "agent_status.sqlite")
	if info, statErr := os.Lstat(agentStatusPath); statErr == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return storage.ScanEventReferenceStats{}, false, fmt.Errorf("agent status sidecar is not a regular file")
		}
		statusStore, openErr := status.NewStatusStore(s.caseDir)
		if openErr != nil {
			return storage.ScanEventReferenceStats{}, false, openErr
		}
		agentReferences, referenceErr := statusStore.ReferencedEventIDs()
		closeErr := statusStore.Close()
		if referenceErr != nil {
			return storage.ScanEventReferenceStats{}, false, referenceErr
		}
		if closeErr != nil {
			return storage.ScanEventReferenceStats{}, false, closeErr
		}
		references = append(references, agentReferences...)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return storage.ScanEventReferenceStats{}, false, statErr
	}
	stats, err := query.ScanEventReferenceStatsContext(ctx, storage.ScanIdentity{
		Hostname: removal.Hostname, ScanID: removal.ScanID,
	}, references)
	return stats, false, err
}

func (s *ingestionService) issueScanRemovalToken(
	sessionID string,
	removal ingest.ScanRemoval,
	stats storage.ScanEventReferenceStats,
) (string, time.Time, error) {
	token, err := newImportJobID()
	if err != nil {
		return "", time.Time{}, err
	}
	now := time.Now().UTC()
	expiresAt := now.Add(scanRemovalTokenTTL)
	entry := scanRemovalToken{
		ScanRef: removal.ScanRef, SessionID: sessionID,
		Records: removal.Records, Bytes: removal.Bytes,
		LastReceivedAt: timeIdentity(removal.LastReceivedAt),
		AffectedEvents: stats.Events, AnnotationReferences: stats.ReferencedEventIDs,
		CreatedAt: now, ExpiresAt: expiresAt,
	}

	s.scanRemovalTokensMu.Lock()
	defer s.scanRemovalTokensMu.Unlock()
	if s.scanRemovalTokens == nil {
		s.scanRemovalTokens = make(map[string]scanRemovalToken)
	}
	for candidate, existing := range s.scanRemovalTokens {
		if !existing.ExpiresAt.After(now) {
			delete(s.scanRemovalTokens, candidate)
		}
	}
	for len(s.scanRemovalTokens) >= maxScanRemovalTokens {
		var oldest string
		var oldestAt time.Time
		for candidate, existing := range s.scanRemovalTokens {
			if oldest == "" || existing.CreatedAt.Before(oldestAt) {
				oldest, oldestAt = candidate, existing.CreatedAt
			}
		}
		delete(s.scanRemovalTokens, oldest)
	}
	s.scanRemovalTokens[token] = entry
	return token, expiresAt, nil
}

func (s *ingestionService) validateScanRemovalToken(
	token, sessionID string,
	removal ingest.ScanRemoval,
	stats storage.ScanEventReferenceStats,
) bool {
	s.scanRemovalTokensMu.Lock()
	defer s.scanRemovalTokensMu.Unlock()
	entry, ok := s.scanRemovalTokens[token]
	if !ok || !entry.ExpiresAt.After(time.Now()) {
		delete(s.scanRemovalTokens, token)
		return false
	}
	return entry.ScanRef == removal.ScanRef && entry.SessionID == sessionID &&
		entry.Records == removal.Records && entry.Bytes == removal.Bytes &&
		entry.LastReceivedAt == timeIdentity(removal.LastReceivedAt) &&
		entry.AffectedEvents == stats.Events && entry.AnnotationReferences == stats.ReferencedEventIDs
}

func (s *ingestionService) invalidateScanRemovalTokens(scanRef string) {
	s.scanRemovalTokensMu.Lock()
	defer s.scanRemovalTokensMu.Unlock()
	for token, entry := range s.scanRemovalTokens {
		if entry.ScanRef == scanRef {
			delete(s.scanRemovalTokens, token)
		}
	}
}

func timeIdentity(value *time.Time) string {
	if value == nil {
		return ""
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func (s *ingestionService) removeScan(ctx context.Context, scanRef, token string) (ingest.ScanSummary, string, error) {
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()

	receiver, ok := s.receiver.(batchMutableNetworkIngestionReceiver)
	if !ok {
		return ingest.ScanSummary{}, "", fmt.Errorf("%w: receiver does not support scan management", errScanRemovalBlocked)
	}
	if strings.TrimSpace(token) == "" {
		return ingest.ScanSummary{}, "", fmt.Errorf("%w: preview the removal and confirm it again", errScanRemovalTokenRequired)
	}

	s.projectionMu.Lock()
	defer s.projectionMu.Unlock()

	var scan ingest.ScanSummary
	var warning string
	update := func(runtime *caseRuntime, lease *storage.QueryGenerationLease) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var err error
		scan, warning, err = s.removeScanWithLease(ctx, receiver, scanRef, token, runtime, lease)
		return err
	}
	var err error
	if s.host == nil {
		err = update(nil, nil)
	} else {
		err = s.host.commitCaseDataWithLease(s.caseDir, update)
	}
	return scan, warning, err
}

// Call only under projectionMu and the host's publication boundary. This keeps
// reference validation, receiver mutation and evidence rebuild indivisible to
// API/MCP annotations and new built-in agent runs.
func (s *ingestionService) removeScanWithLease(
	ctx context.Context, receiver batchMutableNetworkIngestionReceiver, scanRef, token string,
	runtime *caseRuntime, lease *storage.QueryGenerationLease,
) (ingest.ScanSummary, string, error) {
	removal, err := receiver.PreviewScanRemoval(scanRef)
	if err != nil {
		return ingest.ScanSummary{}, "", err
	}
	before := s.receiver.Snapshot()
	scan := scanSummaryForRemoval(before, removal)
	stats, activeAgent, err := s.scanRemovalReferenceStatsWithLease(ctx, removal, runtime, lease)
	if err != nil {
		return ingest.ScanSummary{}, "", fmt.Errorf("inspect received scan references: %w", err)
	}
	if reason := s.scanRemovalBlockingReason(removal, activeAgent, stats); reason != "" {
		return ingest.ScanSummary{}, "", fmt.Errorf("%w: %s", errScanRemovalBlocked, reason)
	}
	if !s.validateScanRemovalToken(token, before.SessionID, removal, stats) {
		return ingest.ScanSummary{}, "", fmt.Errorf("%w: refresh the scan list and confirm removal again", errScanRemovalTokenChanged)
	}

	// Remove exactly the scan version just checked against the confirmation:
	// a record received since then was in no preview the analyst confirmed.
	removedScans, err := receiver.RemoveScansIfUnchanged([]ingest.ScanRemoval{removal})
	if errors.Is(err, ingest.ErrScanRemovalConflict) {
		return ingest.ScanSummary{}, "", fmt.Errorf("%w: refresh the scan list and confirm removal again", errScanRemovalTokenChanged)
	}
	if err != nil {
		return ingest.ScanSummary{}, "", err
	}
	removed := removedScans[0]
	checkpoint, err := s.receiver.(checkpointNetworkIngestionReceiver).CommittedCheckpoint()
	if err != nil {
		if restoreErr := receiver.RestoreScan(removed); restoreErr != nil {
			return ingest.ScanSummary{}, "", errors.Join(err, restoreErr)
		}
		return ingest.ScanSummary{}, "", err
	}
	if checkpointContainsSource(checkpoint, removed.Source.Name) {
		restoreErr := receiver.RestoreScan(removed)
		return ingest.ScanSummary{}, "", errors.Join(fmt.Errorf("removed scan remained in committed checkpoint"), restoreErr)
	}

	if err := s.ensureLiveProjectionLocked(); err != nil {
		if restoreErr := receiver.RestoreScan(removed); restoreErr != nil {
			return ingest.ScanSummary{}, "", errors.Join(err, restoreErr)
		}
		return ingest.ScanSummary{}, "", err
	}
	wasProjected := liveSnapshotContainsSource(s.live.Snapshot(), removed.Source.Name)
	if wasProjected {
		liveCheckpoint := liveCheckpointFromReceiver(checkpoint, s.transport == "tls")
		var next importer.LiveSnapshot
		var rebuildErr error
		recoveryErr := func() error {
			next, rebuildErr = s.live.Rebuild(ctx, liveCheckpoint)
			if rebuildErr == nil {
				return nil
			}
			// Reopen resolves an interrupted atomic swap. If the removed source is
			// absent afterwards, publish that recovered generation instead of
			// restoring a receiver source that is no longer projected.
			recovered, recoveryErr := importer.OpenLive(s.liveConfig)
			if recoveryErr == nil {
				s.live = recovered
				next = recovered.Snapshot()
				if !liveSnapshotContainsSource(next, removed.Source.Name) {
					rebuildErr = nil
					return nil
				}
			}
			return errors.Join(rebuildErr, recoveryErr)
		}()
		if recoveryErr != nil || rebuildErr != nil {
			mutationErr := errors.Join(recoveryErr, rebuildErr)
			if restoreErr := receiver.RestoreScan(removed); restoreErr != nil {
				return ingest.ScanSummary{}, "", errors.Join(mutationErr, restoreErr)
			}
			return ingest.ScanSummary{}, "", mutationErr
		}
		checkpointID, identityErr := liveCheckpointIdentity(checkpoint)
		if identityErr != nil {
			return ingest.ScanSummary{}, "", identityErr
		}
		s.statusMu.Lock()
		s.liveSnapshot = next
		s.checkpointID = checkpointID
		s.projectionStatus = "current"
		s.projectionError = ""
		s.statusMu.Unlock()
	}

	s.invalidateScanRemovalTokens(scanRef)
	warning := ""
	if discardErr := receiver.DiscardRemovedScanSource(scanRef); discardErr != nil {
		warning = "The scan was removed from analysis, but its protected receiver spool could not be cleaned up automatically."
		log.Warn().Err(discardErr).Str("scan_ref", scanRef).Msg("Removed scan spool cleanup will require attention")
	}
	log.Info().Str("scan_ref", scanRef).Str("hostname", removed.Hostname).Str("scan_id", removed.ScanID).
		Int64("records", removed.Records).Msg("Received scan removed and live case rebuilt")
	return scan, warning, nil
}

// applyScanRemovalsLocked makes scans that RemoveScansIfUnchanged just
// removed from the receiver leave the live case: it checks that the
// committed checkpoint omits them, publishes the live case rebuilt from it
// and discards their retained spools. Any failure before the rebuilt case is
// published restores the removed scans in the receiver; nothing after it
// fails the removal. A spool that cannot be discarded is only logged, and
// the result reports whether every spool was discarded.
//
// Call only under projectionMu and the host's publication boundary.
func (s *ingestionService) applyScanRemovalsLocked(
	ctx context.Context, receiver batchMutableNetworkIngestionReceiver, removed []ingest.ScanRemoval,
) (bool, error) {
	restore := func(mutationErr error) error {
		if restoreErr := receiver.RestoreScans(removed); restoreErr != nil {
			return errors.Join(mutationErr, fmt.Errorf("restore removed scans: %w", restoreErr))
		}
		return mutationErr
	}

	checkpoint, err := s.receiver.(checkpointNetworkIngestionReceiver).CommittedCheckpoint()
	if err != nil {
		return false, restore(err)
	}
	for _, removal := range removed {
		if checkpointContainsSource(checkpoint, removal.Source.Name) {
			return false, restore(fmt.Errorf("removed scan remained in committed checkpoint"))
		}
	}
	if err := s.ensureLiveProjectionLocked(); err != nil {
		return false, restore(err)
	}

	wasProjected := false
	currentLive := s.live.Snapshot()
	for _, removal := range removed {
		if liveSnapshotContainsSource(currentLive, removal.Source.Name) {
			wasProjected = true
			break
		}
	}
	if wasProjected {
		// Encode the identity before the rebuild: once the rebuilt case is
		// published, restoring the removed scans would contradict it.
		checkpointID, err := liveCheckpointIdentity(checkpoint)
		if err != nil {
			return false, restore(err)
		}
		liveCheckpoint := liveCheckpointFromReceiver(checkpoint, s.transport == "tls")
		var next importer.LiveSnapshot
		var rebuildErr error
		recoveryErr := func() error {
			next, rebuildErr = s.live.Rebuild(ctx, liveCheckpoint)
			if rebuildErr == nil {
				return nil
			}
			// Reopen resolves a rebuild whose atomic swap committed before a later
			// state write failed. If every removed source is absent, that filtered
			// generation is authoritative and the removal succeeded.
			recovered, recoveryErr := importer.OpenLive(s.liveConfig)
			if recoveryErr == nil {
				s.live = recovered
				next = recovered.Snapshot()
				allAbsent := true
				for _, removal := range removed {
					if liveSnapshotContainsSource(next, removal.Source.Name) {
						allAbsent = false
						break
					}
				}
				if allAbsent {
					rebuildErr = nil
					return nil
				}
			}
			return errors.Join(rebuildErr, recoveryErr)
		}()
		if recoveryErr != nil || rebuildErr != nil {
			return false, restore(errors.Join(recoveryErr, rebuildErr))
		}
		s.statusMu.Lock()
		s.liveSnapshot = next
		s.checkpointID = checkpointID
		s.projectionStatus = "current"
		s.projectionError = ""
		s.statusMu.Unlock()
	}

	discarded := true
	for _, removal := range removed {
		s.invalidateScanRemovalTokens(removal.ScanRef)
		if discardErr := receiver.DiscardRemovedScanSource(removal.ScanRef); discardErr != nil {
			// The tombstone and filtered projection are already durable. Retaining
			// the protected spool consumes space but cannot restore queryable data.
			discarded = false
			log.Warn().Err(discardErr).Str("scan_ref", removal.ScanRef).
				Msg("Removed scan spool could not be discarded automatically")
		}
	}
	return discarded, nil
}

func checkpointContainsSource(checkpoint ingest.Checkpoint, name string) bool {
	for _, source := range checkpoint.Sources {
		if source.Name == name {
			return true
		}
	}
	return false
}

func liveSnapshotContainsSource(snapshot importer.LiveSnapshot, name string) bool {
	for _, source := range snapshot.Sources {
		if source.Name == name && source.Bytes > 0 {
			return true
		}
	}
	return false
}
