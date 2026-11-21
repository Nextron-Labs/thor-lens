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

/**
 * What a Thunderstorm service sent instead of the scan of a host: its own
 * records, or the findings of the files one host submitted to it.
 */
export function scanKindLabel(scan: IngestScanSummary): string | undefined {
  if (scan.kind === 'thunderstorm_service') return 'Thunderstorm service';
  if (scan.kind === 'thunderstorm_collection') return 'Thunderstorm collection';
  return undefined;
}

/** What the kind badge of a scan row explains on hover. */
export function scanKindDescription(scan: IngestScanSummary): string | undefined {
  if (scan.kind === 'thunderstorm_service') {
    return 'The records of the Thunderstorm service itself. It scanned no host.';
  }
  if (scan.kind === 'thunderstorm_collection') {
    const service = scan.service_hostname ? ` ${scan.service_hostname}` : '';
    return `Findings of the files this host submitted to the Thunderstorm service${service}. `
      + 'Only submitted files were scanned, a file without a finding leaves no record, '
      + 'and the service does not report when a collection ends.';
  }
  return undefined;
}

export function scanIsThunderstormService(scan: IngestScanSummary): boolean {
  return scan.kind === 'thunderstorm_service';
}

/** The completion badge of a scan row. */
export function scanCompletion(scan: IngestScanSummary): ScanStatusPresentation {
  if (scanIsConnected(scan)) return { color: 'blue', label: 'Receiving' };
  if (scanIsComplete(scan)) return { color: 'green', label: 'Complete' };
  // A Thunderstorm stream names no end, so "not observed" would promise one.
  if (scanKindLabel(scan)) return { color: 'gray', label: 'End not observable' };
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

/**
 * The key that joins a scan with its source and its received log: all three
 * name the host and the scan ID as the receiver identified them.
 */
export function scanIdentityKey(hostname: string | undefined, scanId: string | undefined): string {
  return `${hostname ?? ''}\u0000${scanId ?? ''}`;
}

/** When the scan started: THOR's startup record, else its first record here. */
export function scanStartedAt(scan: IngestScanSummary): string | undefined {
  return scan.startup_observed_at || scan.first_received_at;
}

/** When the scan ended, as THOR's completion record says; none while it runs. */
export function scanEndedAt(scan: IngestScanSummary): string | undefined {
  if (!scanIsComplete(scan)) return undefined;
  return scan.finish_end_time || scan.finish_observed_at;
}

/**
 * How long the scan ran, in milliseconds: from its start to its end, or to
 * its last record where THOR named no end. `running` is set until the scan
 * finished.
 */
export function scanRuntime(scan: IngestScanSummary): { milliseconds: number; running: boolean } | undefined {
  const started = Date.parse(scanStartedAt(scan) ?? '');
  const ended = scanEndedAt(scan);
  const until = Date.parse(ended ?? scan.last_received_at ?? '');
  if (!Number.isFinite(started) || !Number.isFinite(until) || until < started) return undefined;
  return { milliseconds: until - started, running: !scanIsComplete(scan) };
}

/** A scan's runtime: "45s", "14m 03s", "2h 14m". */
export function formatScanRuntime(milliseconds: number): string {
  const totalSeconds = Math.round(milliseconds / 1000);
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const seconds = totalSeconds % 60;
  const pad = (value: number) => String(value).padStart(2, '0');
  if (hours > 0) return `${hours}h ${pad(minutes)}m`;
  if (minutes > 0) return `${minutes}m ${pad(seconds)}s`;
  return `${seconds}s`;
}

function moduleNames(value: unknown): string[] {
  if (!Array.isArray(value)) return [];
  const names: string[] = [];
  for (const entry of value) {
    const name = typeof entry === 'string' ? entry.trim() : '';
    if (name && !names.includes(name)) names.push(name);
  }
  return names;
}

export type ScanModuleState = 'finished' | 'running' | 'pending';

/** How far a scan is, by the modules THOR said it runs. */
export interface ScanModuleProgress {
  // Every module of the scan in THOR's order, each with what it does. A
  // module that started without being announced follows the announced ones.
  modules: Array<{ name: string; state: ScanModuleState }>;
  finished: number;
  // The modules that run now: one, as THOR runs them one after another.
  running: string[];
  // How many modules the scan runs, when THOR announced them.
  total?: number;
}

/**
 * How far a scan is: THOR announces the modules it runs in its "Scan
 * Information" record and writes "Starting module" and "Finished module" for
 * each. A scan that sent none of these (a file import, a scan received by an
 * earlier version) has no progress. The count says how many modules are done,
 * not how long the others take.
 */
export function scanModuleProgress(scan: IngestScanSummary): ScanModuleProgress | undefined {
  const active = moduleNames(scan.active_modules);
  const finished = moduleNames(scan.finished_modules);
  const running = moduleNames(scan.running_modules).filter((name) => !finished.includes(name));
  if (active.length === 0 && finished.length === 0 && running.length === 0) return undefined;
  const names = [...active];
  for (const name of [...finished, ...running]) {
    if (!names.includes(name)) names.push(name);
  }
  return {
    modules: names.map((name) => ({
      name,
      state: finished.includes(name) ? 'finished' : running.includes(name) ? 'running' : 'pending',
    })),
    finished: finished.length,
    running,
    total: active.length > 0 ? names.length : undefined,
  };
}

/** "6 of 10", or "6 finished" when THOR announced no modules. */
export function formatModuleProgress(progress: ScanModuleProgress): string {
  return progress.total !== undefined
    ? `${progress.finished} of ${progress.total}`
    : `${progress.finished} finished`;
}

/**
 * The module a scan is in: the one that runs, else the module of its last
 * record; none once the scan finished.
 */
export function scanCurrentModule(scan: IngestScanSummary): string | undefined {
  if (scanIsComplete(scan)) return undefined;
  const running = scanModuleProgress(scan)?.running ?? [];
  return running[running.length - 1] || scan.last_module?.trim() || undefined;
}
