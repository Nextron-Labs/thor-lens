package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/rs/zerolog/log"
)

var errFinalizeCleanupInvalid = errors.New("invalid finalize cleanup selection")

type scanCleanupTargetError struct {
	ScanRef string
	Err     error
}

func (e *scanCleanupTargetError) Error() string {
	if e == nil {
		return "scan cleanup failed"
	}
	if strings.TrimSpace(e.ScanRef) == "" {
		return e.Err.Error()
	}
	return fmt.Sprintf("cleanup scan %s: %v", e.ScanRef, e.Err)
}

func (e *scanCleanupTargetError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func scanCleanupConflictMessage(err error, fallback string) string {
	var target *scanCleanupTargetError
	if errors.As(err, &target) && strings.TrimSpace(target.ScanRef) != "" {
		return fmt.Sprintf("Scan %s: %s", target.ScanRef, fallback)
	}
	return fallback
}

// cleanupAndFinalize serializes evidence-set mutations with finalization. All
// requested scan confirmations are revalidated before the receiver manifest or
// live projection is changed. Finalize is never called when cleanup validation
// or publication fails.
func (s *ingestionService) cleanupAndFinalize(
	ctx context.Context,
	allowPartial bool,
	cleanup []finalizeScanCleanupRequest,
) error {
	if s == nil || s.receiver == nil {
		return ingest.ErrClosed
	}
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()

	if len(cleanup) > 0 {
		if err := s.cleanupScansForFinalize(ctx, cleanup); err != nil {
			return err
		}
	}
	return s.receiver.Finalize(ctx, allowPartial)
}

func (s *ingestionService) cleanupScansForFinalize(
	ctx context.Context,
	cleanup []finalizeScanCleanupRequest,
) error {
	receiver, ok := s.receiver.(batchMutableNetworkIngestionReceiver)
	if !ok {
		return fmt.Errorf("%w: receiver does not support atomic scan cleanup", errScanRemovalBlocked)
	}

	s.projectionMu.Lock()
	defer s.projectionMu.Unlock()

	update := func(runtime *caseRuntime, lease *storage.QueryGenerationLease) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return s.cleanupScansForFinalizeWithLease(ctx, receiver, cleanup, runtime, lease)
	}
	if s.host == nil {
		return update(nil, nil)
	}
	return s.host.commitCaseDataWithLease(s.caseDir, update)
}

func (s *ingestionService) cleanupScansForFinalizeWithLease(
	ctx context.Context, receiver batchMutableNetworkIngestionReceiver, cleanup []finalizeScanCleanupRequest,
	runtime *caseRuntime, lease *storage.QueryGenerationLease,
) error {

	before := s.receiver.Snapshot()
	seen := make(map[string]struct{}, len(cleanup))
	expected := make([]ingest.ScanRemoval, 0, len(cleanup))
	for _, entry := range cleanup {
		scanRef := strings.TrimSpace(entry.ScanRef)
		token := strings.TrimSpace(entry.ConfirmationToken)
		if scanRef == "" {
			return fmt.Errorf("%w: cleanup_scans contains an empty scan_ref", errFinalizeCleanupInvalid)
		}
		if _, duplicate := seen[scanRef]; duplicate {
			return fmt.Errorf("%w: cleanup_scans contains duplicate scan_ref %s", errFinalizeCleanupInvalid, scanRef)
		}
		seen[scanRef] = struct{}{}
		if token == "" {
			return &scanCleanupTargetError{
				ScanRef: scanRef,
				Err:     fmt.Errorf("%w: preview the removal and confirm it again", errScanRemovalTokenRequired),
			}
		}

		removal, err := receiver.PreviewScanRemoval(scanRef)
		if err != nil {
			return &scanCleanupTargetError{ScanRef: scanRef, Err: err}
		}
		stats, activeAgent, err := s.scanRemovalReferenceStatsWithLease(ctx, removal, runtime, lease)
		if err != nil {
			return &scanCleanupTargetError{ScanRef: scanRef, Err: fmt.Errorf("inspect received scan references: %w", err)}
		}
		if reason := s.scanRemovalBlockingReason(removal, activeAgent, stats); reason != "" {
			return &scanCleanupTargetError{
				ScanRef: scanRef,
				Err:     fmt.Errorf("%w: %s", errScanRemovalBlocked, reason),
			}
		}
		if !s.validateScanRemovalToken(token, before.SessionID, removal, stats) {
			return &scanCleanupTargetError{
				ScanRef: scanRef,
				Err:     fmt.Errorf("%w: refresh the scan list and confirm cleanup again", errScanRemovalTokenChanged),
			}
		}
		expected = append(expected, removal)
	}

	removed, err := receiver.RemoveScansIfUnchanged(expected)
	if err != nil {
		return fmt.Errorf("remove confirmed scans before finalization: %w", err)
	}
	restore := func(mutationErr error) error {
		if restoreErr := receiver.RestoreScans(removed); restoreErr != nil {
			return errors.Join(mutationErr, fmt.Errorf("restore cleanup selection: %w", restoreErr))
		}
		return mutationErr
	}

	checkpoint, err := s.receiver.(checkpointNetworkIngestionReceiver).CommittedCheckpoint()
	if err != nil {
		return restore(err)
	}
	for _, removal := range removed {
		if checkpointContainsSource(checkpoint, removal.Source.Name) {
			return restore(fmt.Errorf("removed scan remained in committed checkpoint"))
		}
	}
	if err := s.ensureLiveProjectionLocked(); err != nil {
		return restore(err)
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
			// generation is authoritative and cleanup succeeded.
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
			return restore(errors.Join(recoveryErr, rebuildErr))
		}
		checkpointID, identityErr := liveCheckpointIdentity(checkpoint)
		if identityErr != nil {
			return restore(identityErr)
		}
		s.statusMu.Lock()
		s.liveSnapshot = next
		s.checkpointID = checkpointID
		s.projectionStatus = "current"
		s.projectionError = ""
		s.statusMu.Unlock()
	}

	for _, removal := range removed {
		s.invalidateScanRemovalTokens(removal.ScanRef)
		if discardErr := receiver.DiscardRemovedScanSource(removal.ScanRef); discardErr != nil {
			// The tombstone and filtered projection are already durable. Retaining
			// the protected spool consumes space but cannot restore queryable data.
			log.Warn().Err(discardErr).Str("scan_ref", removal.ScanRef).
				Msg("Finalization cleanup spool could not be discarded automatically")
		}
		log.Info().Str("scan_ref", removal.ScanRef).Str("hostname", removal.Hostname).
			Str("scan_id", removal.ScanID).Int64("records", removal.Records).
			Msg("Received scan removed during pre-seal cleanup")
	}
	return nil
}
