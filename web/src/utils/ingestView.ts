import type {
  IngestScanSummary,
  NetworkIngestResponse,
  NetworkIngestSnapshot,
} from '../api/types';
import { normalizeHostname, scanProvidesHostCoverage } from './hostCoverage';
import {
  scanIsComplete,
  scanIsConnected,
  scanRowKey,
  stableScanOrder,
} from './ingestScan';

// Pure derivations of the Receiver panel from GET /api/ingest: the THOR
// sender commands, session counts and announcements, and the per-host review
// of scan attempts before sealing.

export type SenderPlatform = 'linux' | 'windows' | 'macos';

export interface HostScanReview {
  key: string;
  hostname: string;
  scans: IngestScanSummary[];
  successfulScans: IngestScanSummary[];
  attemptsNeedingReview: IngestScanSummary[];
}

export interface ThorSenderInstructions {
  commands: Record<SenderPlatform, string>;
  endpoint: string;
  protocol: 'TCP' | 'TCPTLS';
  usesPlaceholder: boolean;
}

export function sameCaseName(left: string | undefined, right: string | undefined): boolean {
  const normalizedLeft = left?.trim().toLowerCase();
  const normalizedRight = right?.trim().toLowerCase();
  return Boolean(normalizedLeft && normalizedRight && normalizedLeft === normalizedRight);
}

export function readableError(error: unknown): string {
  return error instanceof Error ? error.message : 'An unexpected error occurred.';
}

export function withoutTransportScheme(value: string): string {
  return value.trim().replace(/^(?:tcp|tls):\/\//i, '');
}

function replaceWildcardHost(value: string): { endpoint: string; usesPlaceholder: boolean } {
  const endpoint = withoutTransportScheme(value);
  if (endpoint.startsWith('0.0.0.0:')) {
    return {
      endpoint: `<THOR_LENS_HOST>:${endpoint.slice('0.0.0.0:'.length)}`,
      usesPlaceholder: true,
    };
  }
  if (endpoint.startsWith('[::]:')) {
    return {
      endpoint: `<THOR_LENS_HOST>:${endpoint.slice('[::]:'.length)}`,
      usesPlaceholder: true,
    };
  }
  return { endpoint, usesPlaceholder: false };
}

export function isLoopbackEndpoint(value: string | undefined): boolean {
  if (!value) return false;
  const endpoint = withoutTransportScheme(value).toLowerCase();
  return endpoint.startsWith('localhost:')
    || /^127(?:\.\d{1,3}){3}:/.test(endpoint)
    || endpoint.startsWith('[::1]:');
}

export function isUnrestrictedSourceNetwork(value: string): boolean {
  return value.trim().endsWith('/0');
}

export function thorSenderInstructions(
  response: NetworkIngestResponse,
  snapshot: NetworkIngestSnapshot | undefined,
): ThorSenderInstructions | null {
  const configuredEndpoint = response.sender_address
    || response.display_address
    || response.listen_address
    || snapshot?.listen_address;
  if (!configuredEndpoint) return null;
  const { endpoint, usesPlaceholder } = replaceWildcardHost(configuredEndpoint);
  if (!endpoint) return null;
  const protocol = response.transport?.toLowerCase() === 'tls'
    || response.display_address?.toLowerCase().startsWith('tls://')
    ? 'TCPTLS'
    : 'TCP';
  return {
    endpoint,
    protocol,
    usesPlaceholder,
    commands: {
      linux: `sudo ./thor-linux-64 --remote-log ${endpoint}:JSON:${protocol}`,
      windows: `.\\thor64.exe --remote-log ${endpoint}:JSON:${protocol}`,
      macos: `sudo ./thor-macosx --remote-log ${endpoint}:JSON:${protocol}`,
    },
  };
}

function finiteCount(...values: Array<number | undefined>): number | undefined {
  return values.find((value) => value !== undefined && Number.isFinite(value));
}

export function sessionHostnames(snapshot: NetworkIngestSnapshot): string[] {
  const values = [
    ...(snapshot.sources ?? []).map((source) => source.hostname ?? ''),
    ...(snapshot.scans ?? []).map((scan) => scan.hostname ?? ''),
  ];
  return [...new Set(values.map((value) => value.trim()).filter(Boolean))]
    .sort((left, right) => left.localeCompare(right));
}

export function observedScanCount(snapshot: NetworkIngestSnapshot): number | undefined {
  return finiteCount(snapshot.identified_scans, snapshot.scans?.length);
}

export function reportedCompleteScanCount(snapshot: NetworkIngestSnapshot): number | undefined {
  if (snapshot.reported_complete_scans !== undefined) {
    return snapshot.reported_complete_scans;
  }
  if (!snapshot.scans) return undefined;
  return snapshot.scans.filter(scanIsComplete).length;
}

export function sessionAnnouncement(snapshot: NetworkIngestSnapshot): string {
  const name = snapshot.case_name ? ` for ${snapshot.case_name}` : '';
  switch (snapshot.lifecycle) {
    case 'finalizing': return `THOR Lens is sealing the received case${name}.`;
    case 'published': return `The received case${name} is sealed.`;
    case 'finalization_failed': return `THOR Lens could not seal the received case${name}.`;
    case 'receive_failed': return `THOR Lens stopped receiving${name}.`;
    case 'open':
    default:
      return (snapshot.active_connections ?? 0) > 0
        ? `A THOR sender is connected${name}.`
        : `No THOR sender is connected${name}.`;
  }
}

function scanStartedAt(scan: IngestScanSummary): number | undefined {
  const value = Date.parse(scan.startup_observed_at || scan.first_received_at || '');
  return Number.isFinite(value) ? value : undefined;
}

export function buildHostScanReviews(
  scans: IngestScanSummary[],
  additionalHostnames: string[],
): HostScanReview[] {
  const groups = new Map<string, { hostname: string; scans: IngestScanSummary[] }>();
  additionalHostnames.forEach((hostname) => {
    const trimmed = hostname.trim();
    if (!trimmed) return;
    groups.set(normalizeHostname(trimmed), { hostname: trimmed, scans: [] });
  });
  scans.forEach((scan, index) => {
    const hostname = scan.hostname?.trim() || 'Unknown host';
    const normalized = normalizeHostname(scan.hostname);
    const key = normalized || `unknown:${scanRowKey(scan, index)}`;
    const group = groups.get(key) ?? { hostname, scans: [] };
    group.scans.push(scan);
    groups.set(key, group);
  });
  return [...groups.entries()]
    .map(([key, group]) => ({
      key,
      hostname: group.hostname,
      scans: [...group.scans].sort(stableScanOrder),
      successfulScans: group.scans.filter(scanProvidesHostCoverage).sort(stableScanOrder),
      attemptsNeedingReview: group.scans.filter((scan) => !scanProvidesHostCoverage(scan)).sort(stableScanOrder),
    }))
    .sort((left, right) => left.hostname.localeCompare(right.hostname));
}

export function scanRemovalBlockReason(scan: IngestScanSummary): string | undefined {
  if (!scan.scan_ref) {
    return 'This receiver has not provided a stable reference for this scan yet.';
  }
  if (scanIsConnected(scan)) {
    return 'Wait until this scan is no longer connected before removing it.';
  }
  return undefined;
}

export function scanStartBasis(scan: IngestScanSummary): string {
  if (!scan.startup_observed_at) return 'First record received';
  const basis = scan.startup_time_basis;
  if (basis === 'thor_startup_record_meta_time') return 'THOR startup record';
  return basis ? `THOR startup · ${basis.replace(/_/g, ' ')}` : 'THOR startup observed';
}

export function successfulScanRelation(
  attempt: IngestScanSummary,
  successfulScans: IngestScanSummary[],
): { label: string; scans: IngestScanSummary[] } {
  const attemptStart = scanStartedAt(attempt);
  const laterScans = attemptStart === undefined
    ? []
    : successfulScans.filter((scan) => {
        const completedStart = scanStartedAt(scan);
        return completedStart !== undefined && completedStart > attemptStart;
      });
  return laterScans.length > 0
    ? { label: laterScans.length === 1 ? 'Later successful scan' : 'Later successful scans', scans: laterScans }
    : {
        label: successfulScans.length === 1
          ? 'Successful scan on the same host'
          : 'Successful scans on the same host',
        scans: successfulScans,
      };
}
