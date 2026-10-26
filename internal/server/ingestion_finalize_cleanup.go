package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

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
// requested scan confirmations are revalidated, and the seal is checked
// against the host and against the receiver without the requested scans,
// before the receiver manifest or live projection is changed. Finalize is
// never called when cleanup validation or publication fails.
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

	// The host publishes the case only after Finalize has stopped receipt,
	// and after the cleanup has removed its scans. Refuse what the host
	// would refuse then now, and keep browser imports and case activation
	// out until the seal has ended.
	if s.host != nil {
		s.host.importAdmission.Lock()
		defer s.host.importAdmission.Unlock()
		if _, err := s.host.checkSealTarget(s.caseName, s.liveConfig.SessionID); err != nil {
			return err
		}
	}
	if len(cleanup) > 0 {
		// The cleanup checks the seal before it removes anything. A sender
		// that connected after that check would make Finalize refuse after
		// the removal, so no sender is taken until Finalize has run.
		resume := s.receiver.PauseReceipt()
		defer resume()
		if err := s.cleanupScansForFinalize(ctx, allowPartial, cleanup); err != nil {
			return err
		}
	}
	return s.receiver.Finalize(ctx, allowPartial)
}

func (s *ingestionService) cleanupScansForFinalize(
	ctx context.Context,
	allowPartial bool,
	cleanup []finalizeScanCleanupRequest,
) error {
	s.projectionMu.Lock()
	defer s.projectionMu.Unlock()

	update := func(runtime *caseRuntime, lease *storage.QueryGenerationLease) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return s.cleanupScansForFinalizeWithLease(ctx, allowPartial, cleanup, runtime, lease)
	}
	if s.host == nil {
		return update(nil, nil)
	}
	return s.host.commitCaseDataWithLease(s.caseDir, update)
}

func (s *ingestionService) cleanupScansForFinalizeWithLease(
	ctx context.Context, allowPartial bool, cleanup []finalizeScanCleanupRequest,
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

		removal, err := s.receiver.PreviewScanRemoval(scanRef)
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

	// A removed scan's spool is discarded, so a seal refused after the
	// removal could not bring the scan back. Refuse such a seal first.
	if err := s.receiver.CheckFinalize(allowPartial, expected); err != nil {
		return fmt.Errorf("check finalization without the cleanup scans: %w", err)
	}
	removed, err := s.receiver.RemoveScansIfUnchanged(expected)
	if err != nil {
		return fmt.Errorf("remove confirmed scans before finalization: %w", err)
	}
	if _, err := s.applyScanRemovalsLocked(ctx, removed); err != nil {
		return err
	}
	for _, removal := range removed {
		log.Info().Str("scan_ref", removal.ScanRef).Str("hostname", removal.Hostname).
			Str("scan_id", removal.ScanID).Int64("records", removal.Records).
			Msg("Received scan removed during pre-seal cleanup")
	}
	return nil
}
