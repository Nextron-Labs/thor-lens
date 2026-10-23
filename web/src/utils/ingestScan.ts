import type { IngestScanSummary, ScanState } from '../api/types';

// Scan facts shared by the Receiver panel, Operations view, setup case list,
// live case banner and host coverage, so the screens cannot disagree about
// one scan.

export interface ScanStatusPresentation {
  color: string;
  label: string;
}

export function scanIsConnected(scan: IngestScanSummary): boolean {
  return scan.connected === true || (scan.active_connections ?? 0) > 0;
}

export function scanIsComplete(scan: IngestScanSummary): boolean {
  return (scan.state ?? scan.scan_state) === 'complete'
    || scan.finish_observed === true
    || scan.completion_evidence === 'reported_complete'
    || scan.source_status === 'reported_complete';
}

/**
 * The scan state counted by case-level summaries. Without a reported state,
 * the receive lifecycle decides: a scan without a completion marker is still
 * receiving in an open case and partial in a sealed one.
 */
export function scanState(scan: IngestScanSummary, lifecycle?: string): ScanState {
  if (scan.state || scan.scan_state) return scan.state ?? scan.scan_state ?? 'unknown';
  if (scan.finish_observed) return 'complete';
  if (lifecycle === 'open') return 'receiving';
  if (lifecycle === 'finalizing' || lifecycle === 'published') return 'partial';
  return 'unknown';
}

/** The completion badge of a scan row. */
export function scanCompletion(scan: IngestScanSummary): ScanStatusPresentation {
  if (scanIsConnected(scan)) return { color: 'blue', label: 'Receiving' };
  if (scanIsComplete(scan)) return { color: 'green', label: 'Complete' };
  const state = scan.state ?? scan.scan_state;
  if (state === 'partial') return { color: 'orange', label: 'Incomplete' };
  if (state === 'receiving') return { color: 'orange', label: 'Completion not observed' };
  return { color: 'gray', label: 'Completion not observed' };
}

/**
 * The completion badge for a table without a separate health column: an
 * unfinished scan that reported an error reads "Error".
 */
export function scanStatus(scan: IngestScanSummary): ScanStatusPresentation {
  if (!scanIsConnected(scan) && !scanIsComplete(scan) && scan.last_error_message) {
    return { color: 'red', label: 'Error' };
  }
  return scanCompletion(scan);
}

export function scanRowKey(scan: IngestScanSummary, index: number): string {
  return scan.scan_ref
    || `${scan.hostname || 'unknown'}\u0000${scan.scan_id || 'unknown'}\u0000${scan.first_received_at || index}`;
}

// Oldest first, so rows keep their place while a receive session grows.
export function stableScanOrder(left: IngestScanSummary, right: IngestScanSummary): number {
  const leftTime = Date.parse(left.first_received_at || left.startup_observed_at || '');
  const rightTime = Date.parse(right.first_received_at || right.startup_observed_at || '');
  const normalizedLeftTime = Number.isFinite(leftTime) ? leftTime : Number.MAX_SAFE_INTEGER;
  const normalizedRightTime = Number.isFinite(rightTime) ? rightTime : Number.MAX_SAFE_INTEGER;
  if (normalizedLeftTime !== normalizedRightTime) return normalizedLeftTime - normalizedRightTime;
  const leftIdentity = left.scan_ref
    || `${left.hostname || ''}\u0000${left.scan_id || ''}`;
  const rightIdentity = right.scan_ref
    || `${right.hostname || ''}\u0000${right.scan_id || ''}`;
  return leftIdentity.localeCompare(rightIdentity);
}
