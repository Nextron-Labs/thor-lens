import type { IngestScanSummary } from '../api/types';
import { scanIsComplete, scanIsThunderstormService } from './ingestScan';

export type HostCoverageState = 'complete' | 'partial' | 'unknown';

export interface HostCoverageHostSummary {
  hostname: string;
  scans: number;
  completeScans: number;
  incompleteScans: number;
  covered: boolean;
}

export interface HostCoverageSummary {
  state: HostCoverageState;
  observedHostCount: number;
  coveredHostCount: number;
  uncoveredHostCount: number;
  coveredHostnames: string[];
  uncoveredHostnames: string[];
  hosts: HostCoverageHostSummary[];
  completeAttemptCount: number;
  retainedIncompleteAttemptCount: number;
  failedAttemptCount: number;
}

export interface HostCoverageOptions {
  identifiedScans?: number;
  unidentifiedRecords?: number;
}

export function normalizeHostname(value: string | undefined): string {
  return value?.trim().toLocaleLowerCase() ?? '';
}

/**
 * A scan can provide completed host coverage only when the receiver explicitly
 * marked it population eligible. Older case metadata did not expose that flag,
 * so a reliable completion marker remains the compatibility fallback.
 */
export function scanProvidesHostCoverage(scan: IngestScanSummary): boolean {
  if (scan.population_eligible !== undefined) return scan.population_eligible;
  return scanIsComplete(scan);
}

/**
 * Derive host coverage independently from the number of scan attempts. A host
 * remains covered when one attempt completed successfully even if another
 * attempt from that host failed or stopped early.
 */
export function deriveHostCoverage(
  scans: IngestScanSummary[],
  additionalHostnames: string[] = [],
  options: HostCoverageOptions = {},
): HostCoverageSummary {
  const observedHosts = new Map<string, string>();
  const coveredHostKeys = new Set<string>();
  const scanCountsByHost = new Map<string, { total: number; complete: number }>();
  let completeAttemptCount = 0;
  let failedAttemptCount = 0;
  let hasUnidentifiedAttempt = false;

  // A Thunderstorm service scanned the files others submitted, not its own
  // host: a host that shows nothing but a service is not a host to cover.
  const serviceOnlyHostKeys = new Set<string>();
  scans.forEach((scan) => {
    const key = normalizeHostname(scan.hostname);
    if (key && scanIsThunderstormService(scan)) serviceOnlyHostKeys.add(key);
  });
  scans.forEach((scan) => {
    if (!scanIsThunderstormService(scan)) serviceOnlyHostKeys.delete(normalizeHostname(scan.hostname));
  });

  scans.forEach((scan) => {
    const hostname = scan.hostname?.trim() ?? '';
    const key = normalizeHostname(hostname);
    if (serviceOnlyHostKeys.has(key)) return;
    const providesCoverage = scanProvidesHostCoverage(scan);
    if (key) {
      if (!observedHosts.has(key)) observedHosts.set(key, hostname);
    } else {
      hasUnidentifiedAttempt = true;
    }

    if (providesCoverage) {
      completeAttemptCount += 1;
      if (key) coveredHostKeys.add(key);
    }
    if (key) {
      const counts = scanCountsByHost.get(key) ?? { total: 0, complete: 0 };
      counts.total += 1;
      if (providesCoverage) counts.complete += 1;
      scanCountsByHost.set(key, counts);
    }
    if (scan.last_error_message?.trim()) failedAttemptCount += 1;
  });

  // Case-level hostnames can expose a host whose received records could not be
  // associated with a successful scan. Do not use them alone for old/no-scan
  // cases, where host coverage is genuinely unknown.
  if (observedHosts.size > 0) {
    additionalHostnames.forEach((hostname) => {
      const trimmed = hostname.trim();
      const key = normalizeHostname(trimmed);
      if (key && !observedHosts.has(key) && !serviceOnlyHostKeys.has(key)) observedHosts.set(key, trimmed);
    });
  }

  const coveredHostnames: string[] = [];
  const uncoveredHostnames: string[] = [];
  observedHosts.forEach((hostname, key) => {
    if (coveredHostKeys.has(key)) coveredHostnames.push(hostname);
    else uncoveredHostnames.push(hostname);
  });
  coveredHostnames.sort((left, right) => left.localeCompare(right));
  uncoveredHostnames.sort((left, right) => left.localeCompare(right));
  const hosts = Array.from(observedHosts.entries())
    .map(([key, hostname]) => {
      const counts = scanCountsByHost.get(key) ?? { total: 0, complete: 0 };
      return {
        hostname,
        scans: counts.total,
        completeScans: counts.complete,
        incompleteScans: Math.max(0, counts.total - counts.complete),
        covered: coveredHostKeys.has(key),
      };
    })
    .sort((left, right) => left.hostname.localeCompare(right.hostname));

  const observedHostCount = observedHosts.size;
  const coveredHostCount = coveredHostnames.length;
  const scanInventoryIncomplete = (options.unidentifiedRecords ?? 0) > 0
    || (options.identifiedScans !== undefined && options.identifiedScans > scans.length);
  const state: HostCoverageState = scans.length === 0
    || observedHostCount === 0
    || hasUnidentifiedAttempt
    || scanInventoryIncomplete
    ? 'unknown'
    : uncoveredHostnames.length === 0
      ? 'complete'
      : 'partial';

  return {
    state,
    observedHostCount,
    coveredHostCount,
    uncoveredHostCount: uncoveredHostnames.length,
    coveredHostnames,
    uncoveredHostnames,
    hosts,
    completeAttemptCount,
    retainedIncompleteAttemptCount: Math.max(0, scans.length - completeAttemptCount),
    failedAttemptCount,
  };
}
