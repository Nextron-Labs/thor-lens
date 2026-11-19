import type {
  IngestScanSummary,
  NetworkIngestResponse,
  NetworkIngestSnapshot,
} from '../api/types';
import { formatCount } from './format';
import {
  normalizeHostname,
  scanProvidesHostCoverage,
  type HostCoverageSummary,
} from './hostCoverage';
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

// The bind hosts that stand for every interface: 0.0.0.0, [::] and the empty
// host of Go's ":9514", which the server reports when the receiver has no
// bound socket (a sealed case after a restart).
const wildcardHostPrefixes = ['0.0.0.0:', '[::]:', ':'];

function replaceWildcardHost(value: string): { endpoint: string; usesPlaceholder: boolean } {
  const endpoint = withoutTransportScheme(value);
  const prefix = wildcardHostPrefixes.find((candidate) => endpoint.startsWith(candidate));
  if (prefix) {
    return {
      endpoint: `<THOR_LENS_HOST>:${endpoint.slice(prefix.length)}`,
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

// What a sender needs to know about the receiver, as the collection setup
// and the Operations overview show it.
export interface ReceiverAccess {
  instructions: ThorSenderInstructions | null;
  // "tcp://host:9443", or undefined when the receiver reports no address.
  address?: string;
  port?: string;
  listenAddress?: string;
  transmission: string;
  // Who may connect, in a few words; `sourceAccessFull` lists every network.
  sourceAccess: string;
  sourceAccessFull: string;
  unrestricted: boolean;
}

export function receiverAccess(response: NetworkIngestResponse): ReceiverAccess {
  const snapshot = response.session;
  const instructions = thorSenderInstructions(response, snapshot);
  const listenAddress = response.listen_address || snapshot?.listen_address;
  const tls = instructions?.protocol === 'TCPTLS' || response.transport?.toLowerCase() === 'tls';
  const networks = response.allowed_sender_cidrs ?? [];
  const sourceAccessFull = networks.length > 0
    ? networks.join(', ')
    : isLoopbackEndpoint(listenAddress)
      ? 'Local machine only'
      : 'Not reported';
  const unrestricted = networks.some(isUnrestrictedSourceNetwork);
  const sourceAccess = unrestricted
    ? 'Any reachable source'
    : networks.length > 0
      ? `${networks[0]}${networks.length > 1 ? ` +${networks.length - 1}` : ''}`
      : sourceAccessFull;
  return {
    instructions,
    address: instructions ? `${tls ? 'tls' : 'tcp'}://${instructions.endpoint}` : undefined,
    port: instructions?.endpoint.match(/:(\d+)$/)?.[1],
    listenAddress,
    transmission: tls ? 'TCP with TLS encryption' : 'TCP without TLS encryption',
    sourceAccess,
    sourceAccessFull,
    unrestricted,
  };
}

// The receiver's status badge, as the start page and the Operations overview
// show it on its connection card.
export function receiverPresentation(
  response: NetworkIngestResponse | null,
  snapshot: NetworkIngestSnapshot | undefined,
): { color: string; label: string } {
  if (!response) return { color: 'gray', label: 'Unavailable' };
  if (!response.enabled) return { color: 'gray', label: 'Off' };
  const lifecycle = snapshot?.lifecycle;
  if (lifecycle === 'finalizing') return { color: 'blue', label: 'Finalizing' };
  if (lifecycle === 'published') return { color: 'green', label: 'Sealed' };
  if (lifecycle === 'finalization_failed') return { color: 'red', label: 'Error' };
  if (lifecycle === 'receive_failed') return { color: 'red', label: 'Receiving stopped' };
  if ((snapshot?.active_connections ?? 0) > 0) return { color: 'blue', label: 'Receiving' };
  if (response.accepting === false) return { color: 'orange', label: 'Not accepting' };
  return { color: 'green', label: 'Listening' };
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

function observedScanCount(snapshot: NetworkIngestSnapshot): number | undefined {
  return finiteCount(snapshot.identified_scans, snapshot.scans?.length);
}

function reportedCompleteScanCount(snapshot: NetworkIngestSnapshot): number | undefined {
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

export interface ReceivedHost {
  hostname: string;
  scans: number;
  // False for the scans without a host name, named "Unknown host".
  identified: boolean;
}

/**
 * The hosts a session received from, by name, each with its number of scans,
 * as the seal dialog names them. A host known only from a connection has no
 * scan. Scans without a host name are counted together as "Unknown host",
 * listed last and not counted in identifiedHosts.
 */
export function receivedHosts(
  scans: IngestScanSummary[],
  hostnames: string[],
): { identifiedHosts: number; hosts: ReceivedHost[] } {
  const hosts = new Map<string, ReceivedHost>();
  hostnames.forEach((hostname) => {
    const key = normalizeHostname(hostname);
    if (key && !hosts.has(key)) hosts.set(key, { hostname: hostname.trim(), scans: 0, identified: true });
  });
  let unknownHostScans = 0;
  scans.forEach((scan) => {
    const key = normalizeHostname(scan.hostname);
    if (!key) {
      unknownHostScans += 1;
      return;
    }
    const host = hosts.get(key) ?? { hostname: scan.hostname?.trim() ?? key, scans: 0, identified: true };
    host.scans += 1;
    hosts.set(key, host);
  });
  const identified = [...hosts.values()]
    .sort((left, right) => left.hostname.localeCompare(right.hostname));
  return {
    identifiedHosts: identified.length,
    hosts: unknownHostScans > 0
      ? [...identified, { hostname: 'Unknown host', scans: unknownHostScans, identified: false }]
      : identified,
  };
}

export function scanRemovalBlockReason(scan: IngestScanSummary): string | undefined {
  if (!scan.scan_ref) {
    return 'This receiver has not provided a stable reference for this scan yet.';
  }
  if (scanIsConnected(scan)) {
    return 'Wait until this scan is no longer connected before deleting it.';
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

/**
 * What the Receiver panel shows for one GET /api/ingest answer: the session's
 * record, connection and scan figures and their labels, whether the case can
 * be sealed without a review or opened, and the notes the seal review lists
 * when the received data may be incomplete.
 */
export function deriveReceiverView(
  ingestResponse: NetworkIngestResponse,
  {
    activeServiceCaseName,
    finalizePending,
    hostCoverageSummary,
    hostnames,
    refreshError,
  }: {
    activeServiceCaseName?: string;
    // A seal is under way.
    finalizePending: boolean;
    hostCoverageSummary: HostCoverageSummary;
    // The hostnames of the session, from sessionHostnames.
    hostnames: string[];
    // Why the last refresh failed; the figures are then the last known ones.
    refreshError: string | null;
  },
) {
  const snapshot = ingestResponse.session;
  const statusOutOfDate = refreshError !== null;
  const destinationCase = ingestResponse.case_name || snapshot?.case_name;
  const state = snapshot?.lifecycle;
  const automaticSessionResumed = ingestResponse.session_resumed === true
    && ingestResponse.case_automatic !== false;
  const completion = snapshot?.completeness;
  const coverage = snapshot?.coverage;
  const health = snapshot?.health;
  const activeConnections = snapshot?.active_connections ?? 0;
  const deniedConnections = snapshot?.denied_connections ?? 0;
  const transportErrors = snapshot?.transport_errors ?? 0;
  const connectionIssues = deniedConnections + transportErrors;
  const validRecords = snapshot?.records;
  const materializedRecords = snapshot?.materialized_records;
  const availableRecords = materializedRecords ?? validRecords;
  const recordsProcessing = validRecords !== undefined && materializedRecords !== undefined
    ? Math.max(0, validRecords - materializedRecords)
    : undefined;
  const recordsAvailabilityDetail = validRecords === undefined
    ? 'Received: —'
    : recordsProcessing !== undefined && recordsProcessing > 0
      ? `${formatCount(validRecords)} received · ${formatCount(recordsProcessing)} processing`
      : `${formatCount(validRecords)} received · all available`;
  const rejectedRecords = snapshot?.rejected;
  const diagnostics = snapshot?.diagnostics;
  const recordsNeedingAttention = rejectedRecords === undefined && diagnostics === undefined
    ? undefined
    : Math.max(rejectedRecords ?? 0, diagnostics ?? 0);
  const receivedBytes = snapshot?.bytes;
  const scansObserved = snapshot ? observedScanCount(snapshot) : undefined;
  const scansComplete = snapshot ? reportedCompleteScanCount(snapshot) : undefined;
  const scansPopulationEligible = snapshot?.population_eligible_scans;
  const hostCount = snapshot ? hostnames.length : undefined;
  const safeToFinalize = completion === 'reported_complete'
    && coverage === 'count_consistent'
    && health === 'healthy'
    && (scansPopulationEligible === undefined
      || scansObserved === undefined
      || scansPopulationEligible === scansObserved);
  const noValidRecords = validRecords === 0;
  const canFinalize = Boolean(snapshot)
    && (state === 'open' || state === 'finalization_failed')
    && activeConnections === 0
    && !noValidRecords
    && !finalizePending;
  const publishedCaseName = snapshot?.case_name;
  const receivedCaseAvailable = Boolean(
    publishedCaseName
    && ((materializedRecords ?? 0) > 0 || state === 'published'),
  );
  const receiverCaseActive = sameCaseName(publishedCaseName, activeServiceCaseName);
  const anotherServiceCaseActive = Boolean(
    activeServiceCaseName && publishedCaseName && !receiverCaseActive,
  );
  const canOpenReceivedCase = receiverCaseActive
    || (receivedCaseAvailable && !anotherServiceCaseActive);
  const finalizeLabel = state === 'finalization_failed'
    ? 'Try sealing again'
    : 'Stop receiving and seal case';

  const lastKnownPrefix = statusOutOfDate ? 'Last known: ' : '';
  const connectionLabel = activeConnections > 0
    ? `${formatCount(activeConnections)} ${activeConnections === 1 ? 'sender connected' : 'senders connected'}`
    : 'No sender connected';
  const coverageLabel = coverage === 'count_consistent'
    ? `${lastKnownPrefix}Reported totals match received records`
    : coverage === 'count_mismatch'
      ? `${lastKnownPrefix}Reported totals do not match`
      : `${lastKnownPrefix}Coverage could not be verified`;
  const healthLabel = health === 'healthy'
    ? `${lastKnownPrefix}No receiver errors`
    : health === 'degraded'
      ? `${lastKnownPrefix}Some records need attention`
      : health === 'failed'
        ? `${lastKnownPrefix}THOR Lens receiver error`
        : `${lastKnownPrefix}Receiver health unavailable`;

  const partialReasons = [
    hostCoverageSummary.state === 'partial'
      ? `${formatCount(hostCoverageSummary.uncoveredHostCount)} observed ${hostCoverageSummary.uncoveredHostCount === 1 ? 'host has' : 'hosts have'} no successfully completed scan.`
      : hostCoverageSummary.state === 'unknown' && completion !== 'reported_complete'
        ? 'Host coverage cannot be confirmed from the received scan metadata.'
      : null,
    coverage !== 'count_consistent'
      ? coverage === 'count_mismatch'
        ? 'THOR-reported totals do not match the records received by THOR Lens.'
        : 'Record coverage could not be verified against THOR-reported totals.'
      : null,
    health !== 'healthy'
      ? health === 'failed'
        ? 'THOR Lens recorded a receiver error.'
        : 'Some received records need attention.'
      : null,
    hostCoverageSummary.state !== 'complete'
      && scansPopulationEligible !== undefined
      && scansObserved !== undefined
      && scansPopulationEligible !== scansObserved
      ? `${formatCount(scansObserved - scansPopulationEligible)} identified scan ${scansObserved - scansPopulationEligible === 1 ? 'is' : 'are'} not eligible for clean population statistics.`
      : null,
  ].filter((reason): reason is string => reason !== null);

  return {
    snapshot,
    statusOutOfDate,
    destinationCase,
    state,
    automaticSessionResumed,
    completion,
    coverage,
    health,
    activeConnections,
    connectionIssues,
    availableRecords,
    recordsProcessing,
    recordsAvailabilityDetail,
    recordsNeedingAttention,
    receivedBytes,
    scansObserved,
    scansComplete,
    hostCount,
    safeToFinalize,
    noValidRecords,
    canFinalize,
    publishedCaseName,
    receiverCaseActive,
    anotherServiceCaseActive,
    canOpenReceivedCase,
    finalizeLabel,
    connectionLabel,
    coverageLabel,
    healthLabel,
    partialReasons,
  };
}

export type ReceiverView = ReturnType<typeof deriveReceiverView>;
