import { useEffect, useMemo, useRef, useState } from 'react';
import * as api from '../api/client';
import type {
  IngestFinalizeCleanupScan,
  IngestHealth,
  IngestScanRemovalPreview,
  IngestScanSummary,
} from '../api/types';
import type { HostCoverageSummary } from '../utils/hostCoverage';
import { buildHostScanReviews, readableError, receivedHosts } from '../utils/ingestView';

// One seal removes at most this many scans (maxFinalizeCleanupScans on the
// server), so the seal review checks only that many cleanup candidates.
export const MAX_SEAL_CLEANUP_SCANS = 256;
// Removal checks the seal review keeps in flight.
const CLEANUP_PREVIEW_CONCURRENCY = 4;

export interface CleanupPreviewState {
  preview?: IngestScanRemovalPreview;
  error?: string;
}

/**
 * The dialog every seal of a receive session goes through. It confirms the
 * seal of a session that is complete ('confirm'), or reviews the scan attempts
 * of one that would be sealed as partial ('review'): which failed or
 * unfinished attempts of a host that has a successful scan may be removed, the
 * server's removal check for each of them, the analyst's selection, and the
 * seal with that selection. Either names the hosts received.
 */
export function useSealReview({
  scans,
  hostnames,
  hostCoverageSummary,
  health,
  setActionError,
  announce,
  triggerRefresh,
}: {
  scans: IngestScanSummary[];
  hostnames: string[];
  hostCoverageSummary: HostCoverageSummary;
  health?: IngestHealth;
  setActionError: (message: string | null) => void;
  announce: (message: string) => void;
  triggerRefresh: () => void;
}) {
  const [confirmationOpen, setConfirmationOpen] = useState(false);
  const [sealMode, setSealMode] = useState<'confirm' | 'review'>('review');
  const [finalizePending, setFinalizePending] = useState(false);
  const [selectedCleanupRefs, setSelectedCleanupRefs] = useState<string[]>([]);
  const [cleanupPreviews, setCleanupPreviews] = useState<Record<string, CleanupPreviewState>>({});
  const [cleanupPreviewsPending, setCleanupPreviewsPending] = useState(false);
  const [cleanupReviewError, setCleanupReviewError] = useState<string | null>(null);
  const cleanupPreviewSequenceRef = useRef(0);
  const hostScanReviews = useMemo(
    () => buildHostScanReviews(scans, hostnames),
    [hostnames, scans],
  );
  const sessionHosts = useMemo(() => receivedHosts(scans, hostnames), [hostnames, scans]);
  const scanReviewGroups = useMemo(
    () => hostScanReviews.filter((group) => group.attemptsNeedingReview.length > 0),
    [hostScanReviews],
  );
  // The review checks and offers the first candidates in the order it lists
  // them, as many as one seal removes.
  const { cleanupCandidateScans, uncheckedCleanupRefs } = useMemo(() => {
    const candidates = new Map<string, IngestScanSummary>();
    scanReviewGroups.forEach((group) => {
      if (group.successfulScans.length === 0) return;
      group.attemptsNeedingReview.forEach((scan) => {
        if (scan.scan_ref) candidates.set(scan.scan_ref, scan);
      });
    });
    return {
      cleanupCandidateScans: [...candidates.values()].slice(0, MAX_SEAL_CLEANUP_SCANS),
      uncheckedCleanupRefs: new Set([...candidates.keys()].slice(MAX_SEAL_CLEANUP_SCANS)),
    };
  }, [scanReviewGroups]);

  useEffect(() => () => {
    cleanupPreviewSequenceRef.current += 1;
  }, []);

  const resetFinalizeReview = () => {
    cleanupPreviewSequenceRef.current += 1;
    setSelectedCleanupRefs([]);
    setCleanupPreviews({});
    setCleanupPreviewsPending(false);
    setCleanupReviewError(null);
  };

  const closeFinalizeReview = () => {
    if (finalizePending) return;
    setConfirmationOpen(false);
    resetFinalizeReview();
  };

  const loadCleanupPreviews = async () => {
    const sequence = cleanupPreviewSequenceRef.current + 1;
    cleanupPreviewSequenceRef.current = sequence;
    setSelectedCleanupRefs([]);
    setCleanupPreviews({});
    setCleanupReviewError(null);
    if (cleanupCandidateScans.length === 0) {
      setCleanupPreviewsPending(false);
      return;
    }
    setCleanupPreviewsPending(true);
    const scanRefs = cleanupCandidateScans.flatMap((scan) => (scan.scan_ref ? [scan.scan_ref] : []));
    const results: Array<readonly [string, CleanupPreviewState]> = [];
    // The server checks one removal at a time. Keep a few checks in flight,
    // and start none once this review is closed or reopened.
    let nextIndex = 0;
    const checkNextScans = async () => {
      while (nextIndex < scanRefs.length && cleanupPreviewSequenceRef.current === sequence) {
        const scanRef = scanRefs[nextIndex];
        nextIndex += 1;
        try {
          const preview = await api.previewNetworkIngestScanRemoval(scanRef);
          results.push([scanRef, { preview }]);
        } catch (error: unknown) {
          results.push([scanRef, { error: readableError(error) }]);
        }
      }
    };
    await Promise.all(Array.from(
      { length: Math.min(CLEANUP_PREVIEW_CONCURRENCY, scanRefs.length) },
      checkNextScans,
    ));
    if (cleanupPreviewSequenceRef.current !== sequence) return;
    setCleanupPreviews(Object.fromEntries(results));
    if (results.length > 0 && results.every(([, result]) => result.error)) {
      setCleanupReviewError('THOR Lens could not check the cleanup candidates. You can keep them and seal, or try again.');
    }
    setCleanupPreviewsPending(false);
  };

  const performFinalize = async (
    allowPartial: boolean,
    cleanupScans: IngestFinalizeCleanupScan[] = [],
  ) => {
    setFinalizePending(true);
    setActionError(null);
    try {
      await api.finalizeNetworkIngest(allowPartial, cleanupScans);
      setConfirmationOpen(false);
      resetFinalizeReview();
      announce('Sealing requested. THOR Lens is stopping receipt and sealing the case.');
      triggerRefresh();
    } catch (error: unknown) {
      setActionError(readableError(error));
      triggerRefresh();
    } finally {
      setFinalizePending(false);
    }
  };

  const openFinalizeReview = () => {
    setSealMode('review');
    setConfirmationOpen(true);
    void loadCleanupPreviews();
  };

  // A complete session has no attempt to review: the dialog only confirms.
  const openSealConfirmation = () => {
    setSealMode('confirm');
    setConfirmationOpen(true);
  };

  const removableCleanupRefs = cleanupCandidateScans.flatMap((scan) => {
    const scanRef = scan.scan_ref;
    const preview = scanRef ? cleanupPreviews[scanRef]?.preview : undefined;
    return scanRef && preview?.removable === true && preview.confirmation_token
      ? [scanRef]
      : [];
  });
  const selectedCleanupRequests: IngestFinalizeCleanupScan[] = selectedCleanupRefs.flatMap(
    (scanRef) => {
      const preview = cleanupPreviews[scanRef]?.preview;
      return preview?.removable === true && preview.confirmation_token
        ? [{ scan_ref: scanRef, confirmation_token: preview.confirmation_token }]
        : [];
    },
  );
  const selectedCleanupEventCount = selectedCleanupRefs.reduce((total, scanRef) => (
    total + (cleanupPreviews[scanRef]?.preview?.affected_events ?? 0)
  ), 0);
  const allCleanupCandidatesSelected = removableCleanupRefs.length > 0
    && removableCleanupRefs.every((scanRef) => selectedCleanupRefs.includes(scanRef));
  const reviewAttemptRefs = scanReviewGroups.flatMap((group) => (
    group.attemptsNeedingReview.flatMap((scan) => (scan.scan_ref ? [scan.scan_ref] : []))
  ));
  const everyReviewAttemptHasReference = scanReviewGroups.every((group) => (
    group.attemptsNeedingReview.every((scan) => Boolean(scan.scan_ref))
  ));
  const allReviewAttemptsSelected = reviewAttemptRefs.length > 0
    && everyReviewAttemptHasReference
    && reviewAttemptRefs.every((scanRef) => selectedCleanupRefs.includes(scanRef));
  const cleanupFinalizeAllowsPartial = !(
    hostCoverageSummary.state === 'complete'
    && health === 'healthy'
    && allReviewAttemptsSelected
  );

  const toggleCleanupSelection = (scanRef: string, selected: boolean) => {
    setSelectedCleanupRefs((current) => (
      selected
        ? [...new Set([...current, scanRef])]
        : current.filter((currentRef) => currentRef !== scanRef)
    ));
  };

  const toggleAllCleanupCandidates = () => {
    setSelectedCleanupRefs(allCleanupCandidatesSelected ? [] : removableCleanupRefs);
  };

  return {
    confirmationOpen,
    sealMode,
    sessionHosts,
    finalizePending,
    selectedCleanupRefs,
    cleanupPreviews,
    cleanupPreviewsPending,
    cleanupReviewError,
    scanReviewGroups,
    cleanupCandidateScans,
    uncheckedCleanupRefs,
    removableCleanupRefs,
    selectedCleanupRequests,
    selectedCleanupEventCount,
    allCleanupCandidatesSelected,
    cleanupFinalizeAllowsPartial,
    closeFinalizeReview,
    openFinalizeReview,
    openSealConfirmation,
    performFinalize,
    toggleCleanupSelection,
    toggleAllCleanupCandidates,
  };
}

export type SealReview = ReturnType<typeof useSealReview>;
