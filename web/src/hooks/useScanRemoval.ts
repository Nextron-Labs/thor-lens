import { useEffect, useRef, useState } from 'react';
import * as api from '../api/client';
import type { IngestScanRemovalPreview, IngestScanSummary } from '../api/types';
import { readableError, scanRemovalBlockReason } from '../utils/ingestView';

/**
 * The removal of one received scan from the open receiver case: the server
 * checks the removal first and answers with a confirmation token, which the
 * removal then sends. A check that answers after its dialog was closed or
 * another scan was chosen is ignored.
 */
export function useScanRemoval({
  announce,
  onRemoved,
}: {
  announce: (message: string) => void;
  // Called once a scan was removed.
  onRemoved: () => void;
}) {
  const [removalTarget, setRemovalTarget] = useState<IngestScanSummary | null>(null);
  const [removalPreview, setRemovalPreview] = useState<IngestScanRemovalPreview | null>(null);
  const [removalPreviewPending, setRemovalPreviewPending] = useState(false);
  const [removalPending, setRemovalPending] = useState(false);
  const [removalError, setRemovalError] = useState<string | null>(null);
  // The server's warning about a removal that left some of the scan's raw
  // records behind; the dialog stays open to show it.
  const [removalWarning, setRemovalWarning] = useState<string | null>(null);
  const removalRequestSequenceRef = useRef(0);

  useEffect(() => () => {
    removalRequestSequenceRef.current += 1;
  }, []);

  const closeRemovalDialog = () => {
    if (removalPending) return;
    removalRequestSequenceRef.current += 1;
    setRemovalTarget(null);
    setRemovalPreview(null);
    setRemovalPreviewPending(false);
    setRemovalError(null);
    setRemovalWarning(null);
  };

  const requestScanRemoval = async (scan: IngestScanSummary) => {
    if (!scan.scan_ref || scanRemovalBlockReason(scan)) return;
    const sequence = removalRequestSequenceRef.current + 1;
    removalRequestSequenceRef.current = sequence;
    setRemovalTarget(scan);
    setRemovalPreview(null);
    setRemovalError(null);
    setRemovalWarning(null);
    setRemovalPreviewPending(true);
    try {
      const preview = await api.previewNetworkIngestScanRemoval(scan.scan_ref);
      if (removalRequestSequenceRef.current !== sequence) return;
      setRemovalPreview(preview);
    } catch (error: unknown) {
      if (removalRequestSequenceRef.current !== sequence) return;
      setRemovalError(readableError(error));
    } finally {
      if (removalRequestSequenceRef.current === sequence) {
        setRemovalPreviewPending(false);
      }
    }
  };

  const confirmScanRemoval = async () => {
    const scanRef = removalTarget?.scan_ref;
    const token = removalPreview?.confirmation_token;
    if (!scanRef || !token || removalPreview?.removable !== true || removalPending) return;
    setRemovalPending(true);
    setRemovalError(null);
    try {
      const { warning } = await api.removeNetworkIngestScan(scanRef, token);
      const removedScan = removalPreview.scan;
      announce(
        `Deleted scan ${removedScan.scan_id || scanRef} from ${removedScan.hostname || 'the receiver case'}.`,
      );
      removalRequestSequenceRef.current += 1;
      if (warning) {
        setRemovalWarning(warning);
      } else {
        setRemovalTarget(null);
      }
      setRemovalPreview(null);
      onRemoved();
    } catch (error: unknown) {
      setRemovalError(readableError(error));
    } finally {
      setRemovalPending(false);
    }
  };

  return {
    removalTarget,
    removalPreview,
    removalPreviewPending,
    removalPending,
    removalError,
    removalWarning,
    closeRemovalDialog,
    requestScanRemoval,
    confirmScanRemoval,
  };
}

export type ScanRemoval = ReturnType<typeof useScanRemoval>;
