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
  return scan.finish_observed === true;
}

/**
 * The scan state counted by case-level summaries. A scan without a completion
 * marker is still receiving in an open case and partial in a sealed one.
 */
export function scanState(scan: IngestScanSummary, lifecycle?: string): ScanState {
  if (scan.finish_observed) return 'complete';
  if (lifecycle === 'open') return 'receiving';
  if (lifecycle === 'finalizing' || lifecycle === 'published') return 'partial';
  return 'unknown';
}

/** The completion badge of a scan row. */
export function scanCompletion(scan: IngestScanSummary): ScanStatusPresentation {
  if (scanIsConnected(scan)) return { color: 'blue', label: 'Receiving' };
  if (scanIsComplete(scan)) return { color: 'green', label: 'Complete' };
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

/** The health badge for a table that shows it beside the completion badge. */
export function scanHealth(scan: IngestScanSummary): ScanStatusPresentation {
  const coverage = scan.coverage;
  if (scan.last_error_message) return { color: 'red', label: 'Error' };
  if (coverage === 'count_mismatch'
    || scan.conflicting_finish === true
    || (scan.post_finish_records ?? 0) > 0
    || (scan.rejected_frames ?? 0) > 0
    || scan.several_peers === true) {
    return { color: 'orange', label: 'Needs review' };
  }
  if (scanIsComplete(scan) && coverage === 'count_consistent') {
    return { color: 'green', label: 'Healthy' };
  }
  return { color: 'gray', label: 'Not reported' };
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

// Connected scans first, then the most recently received, so a status view
// leads with current activity.
export function recentScanOrder(left: IngestScanSummary, right: IngestScanSummary): number {
  if (scanIsConnected(left) !== scanIsConnected(right)) return scanIsConnected(left) ? -1 : 1;
  const leftTime = Date.parse(left.last_received_at || left.first_received_at || '');
  const rightTime = Date.parse(right.last_received_at || right.first_received_at || '');
  const safeLeft = Number.isFinite(leftTime) ? leftTime : 0;
  const safeRight = Number.isFinite(rightTime) ? rightTime : 0;
  if (safeLeft !== safeRight) return safeRight - safeLeft;
  return scanRowKey(left, 0).localeCompare(scanRowKey(right, 0));
}
