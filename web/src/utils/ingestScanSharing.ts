import type { IngestScanSummary, NetworkIngestResponse } from '../api/types';

// Receiver polls return the whole scan list every few seconds, although most
// scans have not changed. Keeping the previous object for every unchanged scan
// (and the previous array when nothing changed) lets memoized scan rows skip
// rendering.

function sameJSONValue(left: unknown, right: unknown): boolean {
  if (left === right) return true;
  if (typeof left !== 'object' || typeof right !== 'object' || left === null || right === null) {
    return false;
  }
  if (Array.isArray(left) || Array.isArray(right)) {
    return Array.isArray(left)
      && Array.isArray(right)
      && left.length === right.length
      && left.every((value, index) => sameJSONValue(value, right[index]));
  }
  const leftRecord = left as Record<string, unknown>;
  const rightRecord = right as Record<string, unknown>;
  const keys = Object.keys(leftRecord);
  return keys.length === Object.keys(rightRecord).length
    && keys.every((key) => (
      Object.prototype.hasOwnProperty.call(rightRecord, key)
      && sameJSONValue(leftRecord[key], rightRecord[key])
    ));
}

function scanSharingKey(scan: IngestScanSummary): string {
  return scan.scan_ref
    || `${scan.hostname ?? ''}\u0000${scan.scan_id ?? ''}\u0000${scan.first_received_at ?? ''}`;
}

function reuseUnchangedScans(
  previous: IngestScanSummary[] | undefined,
  next: IngestScanSummary[],
): IngestScanSummary[] {
  if (!previous || previous.length === 0) return next;
  const previousByKey = new Map<string, IngestScanSummary>();
  previous.forEach((scan) => previousByKey.set(scanSharingKey(scan), scan));
  let unchanged = previous.length === next.length;
  const shared = next.map((scan, index) => {
    const key = scanSharingKey(scan);
    const candidate = previousByKey.get(key);
    if (candidate && sameJSONValue(candidate, scan)) {
      previousByKey.delete(key);
      if (previous[index] !== candidate) unchanged = false;
      return candidate;
    }
    unchanged = false;
    return scan;
  });
  return unchanged ? previous : shared;
}

export function shareUnchangedScans(
  previous: NetworkIngestResponse | null | undefined,
  next: NetworkIngestResponse,
): NetworkIngestResponse {
  const previousScans = (previous?.session ?? previous?.snapshot)?.scans;
  const nextSnapshot = next.session ?? next.snapshot;
  if (!previousScans || !nextSnapshot?.scans) return next;
  const scans = reuseUnchangedScans(previousScans, nextSnapshot.scans);
  if (scans === nextSnapshot.scans) return next;
  const snapshot = { ...nextSnapshot, scans };
  return next.session ? { ...next, session: snapshot } : { ...next, snapshot };
}
