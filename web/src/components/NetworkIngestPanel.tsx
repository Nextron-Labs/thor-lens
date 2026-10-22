import {
  ActionIcon,
  Alert,
  Badge,
  Box,
  Button,
  Checkbox,
  Collapse,
  Group,
  Loader,
  Modal,
  Paper,
  ScrollArea,
  SimpleGrid,
  Stack,
  Table,
  Tabs,
  Text,
  ThemeIcon,
  Title,
  Tooltip,
  VisuallyHidden,
} from '@mantine/core';
import {
  IconAlertCircle,
  IconAlertTriangle,
  IconCheck,
  IconChevronDown,
  IconCopy,
  IconDatabase,
  IconFolderOpen,
  IconInfoCircle,
  IconNetwork,
  IconRefresh,
  IconRobot,
  IconTrash,
} from '@tabler/icons-react';
import {
  memo,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import * as api from '../api/client';
import type {
  IngestCompletionEvidence,
  IngestCoverageStatus,
  IngestHealth,
  IngestFinalizeCleanupScan,
  IngestScanRemovalPreview,
  IngestScanSummary,
  IngestTransportState,
  MCPInfo,
  NetworkIngestResponse,
  NetworkIngestSnapshot,
} from '../api/types';
import { getHostnameColor } from '../theme';
import {
  deriveHostCoverage,
  normalizeHostname,
  scanProvidesHostCoverage,
} from '../utils/hostCoverage';
import { shareUnchangedScans } from '../utils/ingestScanSharing';

const ACTIVE_POLL_INTERVAL_MS = 2_000;
const IDLE_POLL_INTERVAL_MS = 5_000;
const DISABLED_POLL_INTERVAL_MS = 30_000;
const MAX_ERROR_POLL_INTERVAL_MS = 30_000;
const EMPTY_SCAN_LIST_HEIGHT = 220;
const MAX_SCAN_LIST_HEIGHT = 496;
const SCAN_TABLE_HEADER_HEIGHT = 56;
const ESTIMATED_SCAN_ROW_HEIGHT = 88;
const NUMBER_FORMAT = new Intl.NumberFormat();
// Constructing an Intl formatter costs far more than formatting with one, and
// the scans table formats several timestamps per row on every render.
const DATE_FORMAT = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' });
const TIME_FORMAT = new Intl.DateTimeFormat(undefined, { timeStyle: 'medium' });
const DATE_TIME_FORMAT = new Intl.DateTimeFormat(undefined, {
  dateStyle: 'medium',
  timeStyle: 'medium',
});

type SenderPlatform = 'linux' | 'windows' | 'macos';
type CopyTarget = 'address' | SenderPlatform;
type CopyFeedback = { target: CopyTarget; status: 'copied' | 'failed' } | null;

interface CleanupPreviewState {
  preview?: IngestScanRemovalPreview;
  error?: string;
}

interface HostScanReview {
  key: string;
  hostname: string;
  scans: IngestScanSummary[];
  successfulScans: IngestScanSummary[];
  attemptsNeedingReview: IngestScanSummary[];
}

const SENDER_PLATFORMS: Array<{ value: SenderPlatform; label: string }> = [
  { value: 'linux', label: 'Linux' },
  { value: 'windows', label: 'Windows' },
  { value: 'macos', label: 'macOS' },
];

interface ThorSenderInstructions {
  commands: Record<SenderPlatform, string>;
  endpoint: string;
  protocol: 'TCP' | 'TCPTLS';
  usesPlaceholder: boolean;
}

interface NetworkIngestPanelProps {
  // False while the panel's tab is hidden: the panel then stops polling and
  // follows initialState only to report new receiver data to onCasesChanged.
  active?: boolean;
  initialState?: NetworkIngestResponse;
  activeServiceCaseName?: string;
  mcpInfo?: MCPInfo;
  onCasesChanged: () => void;
  onOpenCase: (caseName: string) => Promise<void>;
}

type ReceiverDataPathState = 'checking' | 'disabled' | 'deactivated' | 'waiting' | 'mismatch' | 'ready' | 'error';

function sameCaseName(left: string | undefined, right: string | undefined): boolean {
  const normalizedLeft = left?.trim().toLowerCase();
  const normalizedRight = right?.trim().toLowerCase();
  return Boolean(normalizedLeft && normalizedRight && normalizedLeft === normalizedRight);
}

function ReceiverDataPathStatus({
  destinationCase,
  activeServiceCaseName,
  mcpInfo,
}: {
  destinationCase?: string;
  activeServiceCaseName?: string;
  mcpInfo?: MCPInfo;
}) {
  const receiverCase = destinationCase?.trim() || '';
  const serviceCase = activeServiceCaseName?.trim() || '';
  const mcpCase = mcpInfo?.active_case?.trim() || serviceCase;
  const receiverMatchesMCP = sameCaseName(receiverCase, mcpCase);
  const statusReason = mcpInfo?.status_reason;

  let state: ReceiverDataPathState;
  if (!mcpInfo) {
    state = 'checking';
  } else if (!mcpInfo.enabled) {
    state = 'disabled';
  } else if (statusReason === 'deactivated' && mcpInfo.binding_mode === 'receiver') {
    state = 'deactivated';
  } else if (statusReason === 'activation_failed') {
    state = 'error';
  } else if (
    statusReason === 'blocked_by_active_case'
    || (receiverCase !== '' && mcpCase !== '' && !receiverMatchesMCP)
  ) {
    state = 'mismatch';
  } else if (mcpInfo.available && receiverMatchesMCP) {
    state = 'ready';
  } else {
    state = 'waiting';
  }

  const presentation = {
    checking: {
      label: 'Checking',
      color: 'gray',
      message: 'Checking the receiver destination and MCP data source.',
    },
    disabled: {
      label: 'MCP disabled',
      color: 'gray',
      message: 'Incoming records are stored normally, but MCP access is disabled for this service.',
    },
    deactivated: {
      label: 'Service case deactivated',
      color: 'gray',
      message: 'Automatic receiver activation was deliberately deactivated for this service session. MCP remains unavailable until an operator activates a case.',
    },
    waiting: {
      label: 'Waiting',
      color: 'blue',
      message: statusReason === 'waiting_for_first_batch'
        ? 'Waiting for the first committed receiver batch. MCP will become ready automatically; no browser action is required.'
        : statusReason === 'blocked_by_active_import'
          ? 'Automatic receiver activation is waiting for the current import to finish.'
          : statusReason === 'blocked_by_service_operation'
            ? 'Automatic receiver activation is waiting for the current service operation to finish.'
          : receiverCase && serviceCase && sameCaseName(receiverCase, serviceCase)
            ? 'The receiver case is active, but MCP is not ready yet. Check the Connect AI tab for configuration details.'
            : 'MCP has no active data source yet. Activate the receiver case when findings become available.',
    },
    mismatch: {
      label: 'Case mismatch',
      color: 'orange',
      message: receiverCase && mcpCase
        ? `Incoming records are stored in ${receiverCase}, while MCP currently queries ${mcpCase}. Deactivate the current service case before activating the receiver case.`
        : 'The receiver case cannot become the MCP data source while another service case is active.',
    },
    ready: {
      label: 'MCP ready',
      color: 'green',
      message: 'Incoming records and MCP queries use the same active service case.',
    },
    error: {
      label: 'Activation failed',
      color: 'red',
      message: 'THOR Lens could not activate the receiver case for MCP. Review the service log before relying on AI queries.',
    },
  }[state];

  const bindingLabel = statusReason === 'deactivated' && mcpInfo?.binding_mode === 'receiver'
    ? 'Automatic receiver binding is paused for this service session'
    : mcpInfo?.binding_mode === 'receiver'
      ? 'Follows receiver automatically'
      : mcpInfo?.binding_mode === 'manual'
        ? 'Uses manually activated service case'
        : 'Uses active service case';
  const activityDetails = mcpInfo
    && (mcpInfo.active_requests !== undefined || mcpInfo.active_agent_runs !== undefined)
    ? `${formatCount(mcpInfo.active_requests ?? 0)} active MCP ${(mcpInfo.active_requests ?? 0) === 1 ? 'request' : 'requests'} · ${formatCount(mcpInfo.active_agent_runs ?? 0)} running AI ${(mcpInfo.active_agent_runs ?? 0) === 1 ? 'worker' : 'workers'}`
    : '';

  return (
    <Paper
      component="section"
      p={{ base: 'sm', sm: 'md' }}
      bg="dark.8"
      withBorder
      aria-labelledby="receiver-data-path-heading"
      style={{ borderTop: `2px solid var(--mantine-color-${presentation.color}-6)` }}
    >
      <Stack gap="md">
        <Group justify="space-between" align="flex-start" gap="md" wrap="wrap">
          <Box>
            <Text tt="uppercase" size="xs" fw={700} c="dimmed" lts="0.06em">
              Service data path
            </Text>
            <Text id="receiver-data-path-heading" size="sm" fw={700} mt={2}>
              Receiver and AI access
            </Text>
          </Box>
          <Badge color={presentation.color} variant="light" size="sm">
            {presentation.label}
          </Badge>
        </Group>

        <SimpleGrid cols={{ base: 1, sm: 3 }} spacing="sm">
          <Box>
            <Group gap={6} wrap="nowrap">
              <IconNetwork size={14} color="var(--mantine-color-cyan-4)" />
              <Text size="xs" c="dimmed">Receiver destination</Text>
            </Group>
            <Text size="sm" fw={700} mt={4} ff="monospace" style={{ overflowWrap: 'anywhere' }}>
              {receiverCase || 'Not reported'}
            </Text>
            <Text size="xs" c="dimmed" mt={3}>Incoming records are written here.</Text>
          </Box>
          <Box>
            <Group gap={6} wrap="nowrap">
              <IconDatabase size={14} color="var(--mantine-color-forensicPurple-4)" />
              <Text size="xs" c="dimmed">Active service case</Text>
            </Group>
            <Text size="sm" fw={700} mt={4} ff="monospace" style={{ overflowWrap: 'anywhere' }}>
              {serviceCase || 'No active case'}
            </Text>
            <Text size="xs" c="dimmed" mt={3}>Browser analysis and case APIs use this case.</Text>
          </Box>
          <Box>
            <Group gap={6} wrap="nowrap">
              <IconRobot size={14} color="var(--mantine-color-green-4)" />
              <Text size="xs" c="dimmed">MCP data source</Text>
            </Group>
            <Text size="sm" fw={700} mt={4} ff="monospace" style={{ overflowWrap: 'anywhere' }}>
              {mcpInfo?.enabled === false ? 'MCP disabled' : mcpCase || 'Waiting for a case'}
            </Text>
            <Text size="xs" c="dimmed" mt={3}>{bindingLabel}</Text>
            {activityDetails ? (
              <Text size="xs" c="dimmed" mt={2}>{activityDetails}</Text>
            ) : null}
          </Box>
        </SimpleGrid>

        <Alert
          color={presentation.color}
          variant="light"
          icon={state === 'ready' ? <IconCheck size={16} /> : state === 'error' || state === 'mismatch' ? <IconAlertTriangle size={16} /> : <IconInfoCircle size={16} />}
          role={state === 'error' ? 'alert' : 'status'}
          p="xs"
        >
          <Text size="xs">{presentation.message}</Text>
        </Alert>
      </Stack>
    </Paper>
  );
}

function readableError(error: unknown): string {
  return error instanceof Error ? error.message : 'An unexpected error occurred.';
}

function transportState(snapshot: NetworkIngestSnapshot): IngestTransportState | undefined {
  return snapshot.transport_state ?? snapshot.lifecycle;
}

function completionEvidence(
  snapshot: NetworkIngestSnapshot,
): IngestCompletionEvidence | undefined {
  return snapshot.completion_evidence ?? snapshot.completeness;
}

function coverageStatus(snapshot: NetworkIngestSnapshot): IngestCoverageStatus | undefined {
  return snapshot.coverage_status ?? snapshot.coverage;
}

function ingestHealth(snapshot: NetworkIngestSnapshot): IngestHealth | undefined {
  return snapshot.ingest_health ?? snapshot.health;
}

function responseSnapshot(response: NetworkIngestResponse): NetworkIngestSnapshot | undefined {
  return response.session ?? response.snapshot;
}

function withoutTransportScheme(value: string): string {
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

function isLoopbackEndpoint(value: string | undefined): boolean {
  if (!value) return false;
  const endpoint = withoutTransportScheme(value).toLowerCase();
  return endpoint.startsWith('localhost:')
    || /^127(?:\.\d{1,3}){3}:/.test(endpoint)
    || endpoint.startsWith('[::1]:');
}

function isUnrestrictedSourceNetwork(value: string): boolean {
  return value.trim().endsWith('/0');
}

function thorSenderInstructions(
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

function formatCount(value: number | undefined): string {
  return value === undefined ? '—' : NUMBER_FORMAT.format(value);
}

function formatBytes(value: number | undefined): string {
  if (value === undefined || !Number.isFinite(value) || value <= 0) return value === 0 ? '0 B' : '—';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  const exponent = Math.min(Math.floor(Math.log(value) / Math.log(1024)), units.length - 1);
  const scaled = value / (1024 ** exponent);
  return `${scaled >= 10 || exponent === 0 ? scaled.toFixed(0) : scaled.toFixed(1)} ${units[exponent]}`;
}

function formatAbsoluteTime(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return DATE_TIME_FORMAT.format(date);
}

function formatRelativeTime(value: string): string {
  const timestamp = new Date(value).getTime();
  if (!Number.isFinite(timestamp)) return value;
  const elapsedSeconds = Math.max(0, Math.round((Date.now() - timestamp) / 1000));
  if (elapsedSeconds < 5) return 'just now';
  if (elapsedSeconds < 60) return `${elapsedSeconds} seconds ago`;
  const elapsedMinutes = Math.floor(elapsedSeconds / 60);
  if (elapsedMinutes < 60) return `${elapsedMinutes} ${elapsedMinutes === 1 ? 'minute' : 'minutes'} ago`;
  const elapsedHours = Math.floor(elapsedMinutes / 60);
  if (elapsedHours < 24) return `${elapsedHours} ${elapsedHours === 1 ? 'hour' : 'hours'} ago`;
  const elapsedDays = Math.floor(elapsedHours / 24);
  return `${elapsedDays} ${elapsedDays === 1 ? 'day' : 'days'} ago`;
}

function sessionHostnames(snapshot: NetworkIngestSnapshot): string[] {
  const values = [
    ...(snapshot.hostnames ?? []),
    ...(snapshot.sources ?? []).map((source) => source.hostname ?? ''),
    ...(snapshot.scans ?? []).map((scan) => scan.hostname ?? ''),
  ];
  return [...new Set(values.map((value) => value.trim()).filter(Boolean))]
    .sort((left, right) => left.localeCompare(right));
}

function observedScanCount(snapshot: NetworkIngestSnapshot): number | undefined {
  return finiteCount(snapshot.observed_scan_count, snapshot.identified_scans, snapshot.scans?.length);
}

function reportedCompleteScanCount(snapshot: NetworkIngestSnapshot): number | undefined {
  const explicitCount = finiteCount(
    snapshot.reported_complete_scan_count,
    snapshot.reported_complete_scans,
  );
  if (explicitCount !== undefined) {
    return explicitCount;
  }
  if (!snapshot.scans) return undefined;
  return snapshot.scans.filter((scan) => (
    scan.finish_observed === true
    || scan.completion_evidence === 'reported_complete'
    || scan.source_status === 'reported_complete'
  )).length;
}

function sessionAnnouncement(snapshot: NetworkIngestSnapshot): string {
  const name = snapshot.case_name ? ` for ${snapshot.case_name}` : '';
  switch (transportState(snapshot)) {
    case 'finalizing': return `THOR Lens is sealing the received case${name}.`;
    case 'published': return `The received case${name} is sealed.`;
    case 'finalization_failed': return `THOR Lens could not seal the received case${name}.`;
    case 'open':
    default:
      return (snapshot.active_connections ?? 0) > 0
        ? `A THOR sender is connected${name}.`
        : `No THOR sender is connected${name}.`;
  }
}

function pollInterval(response: NetworkIngestResponse): number {
  if (!response.enabled) return DISABLED_POLL_INTERVAL_MS;
  const snapshot = responseSnapshot(response);
  if (!snapshot) return IDLE_POLL_INTERVAL_MS;
  return (snapshot.active_connections ?? 0) > 0 || transportState(snapshot) === 'finalizing'
    ? ACTIVE_POLL_INTERVAL_MS
    : IDLE_POLL_INTERVAL_MS;
}

function Metric({
  label,
  value,
  detail,
  detailColor = 'dimmed',
}: {
  label: string;
  value: string;
  detail?: string;
  detailColor?: string;
}) {
  return (
    <Paper p="sm" bg="dark.8" withBorder mih={82}>
      <Text size="xs" c="dimmed">{label}</Text>
      <Text size="md" fw={700} ff="monospace" mt={2} truncate title={value}>{value}</Text>
      {detail ? (
        <Text size="xs" c={detailColor} mt={3} truncate title={detail}>{detail}</Text>
      ) : null}
    </Paper>
  );
}

function scanIsConnected(scan: IngestScanSummary): boolean {
  return scan.connected === true || (scan.active_connections ?? 0) > 0;
}

function scanIsComplete(scan: IngestScanSummary): boolean {
  const state = scan.scan_state ?? scan.state;
  return state === 'complete'
    || scan.finish_observed === true
    || scan.completion_evidence === 'reported_complete'
    || scan.source_status === 'reported_complete';
}

function scanIdentity(scan: IngestScanSummary, index = 0): string {
  return scan.scan_ref
    || `${normalizeHostname(scan.hostname) || 'unknown'}\u0000${scan.scan_id || 'unknown'}\u0000${scan.first_received_at || index}`;
}

function scanStartedAt(scan: IngestScanSummary): number | undefined {
  const value = Date.parse(scan.startup_observed_at || scan.first_received_at || '');
  return Number.isFinite(value) ? value : undefined;
}

function buildHostScanReviews(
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
    const key = normalized || `unknown:${scanIdentity(scan, index)}`;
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

function scanRemovalBlockReason(scan: IngestScanSummary): string | undefined {
  if (!scan.scan_ref) {
    return 'This receiver has not provided a stable reference for this scan yet.';
  }
  if (scan.removal?.allowed === false) {
    return scan.removal.reason || 'This scan cannot be removed.';
  }
  if (scan.removal_allowed === false) {
    return scan.removal_blocked_reason || 'This scan cannot be removed.';
  }
  if (scanIsConnected(scan)) {
    return 'Wait until this scan is no longer connected before removing it.';
  }
  const annotationCount = scan.removal?.annotation_count ?? scan.annotation_count ?? 0;
  if (annotationCount > 0) {
    return `${formatCount(annotationCount)} analyst ${annotationCount === 1 ? 'annotation refers' : 'annotations refer'} to this scan.`;
  }
  return undefined;
}

function scanStatus(scan: IngestScanSummary): {
  color: string;
  label: string;
} {
  if (scanIsConnected(scan)) return { color: 'blue', label: 'Receiving' };
  if (scanIsComplete(scan)) return { color: 'green', label: 'Complete' };
  if (scan.last_error_message) return { color: 'red', label: 'Error' };
  const state = scan.scan_state ?? scan.state;
  if (state === 'partial') return { color: 'orange', label: 'Incomplete' };
  if (state === 'receiving') return { color: 'orange', label: 'Completion not observed' };
  return { color: 'gray', label: 'Completion not observed' };
}

function scanStartBasis(scan: IngestScanSummary): string {
  if (!scan.startup_observed_at) return 'First record received';
  const basis = scan.startup_time_basis ?? scan.start_time_basis;
  if (basis === 'thor_startup_record_meta_time') return 'THOR startup record';
  return basis ? `THOR startup · ${basis.replace(/_/g, ' ')}` : 'THOR startup observed';
}

function stableScanOrder(left: IngestScanSummary, right: IngestScanSummary): number {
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

function ScanTime({ value }: { value?: string }) {
  if (!value) return <Text size="xs" c="dimmed">—</Text>;
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return <Text size="xs" ff="monospace">{value}</Text>;
  }
  const dateLabel = DATE_FORMAT.format(date);
  const timeLabel = TIME_FORMAT.format(date);
  return (
    <Text
      component="time"
      dateTime={value}
      title={formatAbsoluteTime(value)}
      size="xs"
      ff="monospace"
    >
      <Text component="span" inherit style={{ whiteSpace: 'nowrap' }}>{dateLabel}</Text>
      <br />
      <Text component="span" inherit c="dimmed" style={{ whiteSpace: 'nowrap' }}>{timeLabel}</Text>
    </Text>
  );
}

const ScanRow = memo(function ScanRow({
  scan,
  removalDisabledReason,
  onRequestRemoval,
}: {
  scan: IngestScanSummary;
  removalDisabledReason?: string;
  onRequestRemoval: (scan: IngestScanSummary) => void;
}) {
  const hostname = scan.hostname?.trim() || 'Unknown host';
  const status = scanStatus(scan);
  const removalBlockReason = removalDisabledReason || scanRemovalBlockReason(scan);
  const startTime = scan.startup_observed_at || scan.first_received_at;
  const records = finiteCount(scan.received_records, scan.records);
  return (
    <Table.Tr>
      <Table.Td>
        <Group gap={7} wrap="nowrap" style={{ minWidth: 0 }}>
          <Box
            aria-hidden="true"
            style={{
              width: 8,
              height: 8,
              borderRadius: 2,
              background: getHostnameColor(hostname),
              flexShrink: 0,
            }}
          />
          <Box style={{ minWidth: 0 }}>
            <Text size="xs" fw={700} ff="monospace" truncate title={hostname}>
              {hostname}
            </Text>
            <Text
              size="xs"
              c="dimmed"
              ff="monospace"
              truncate
              title={scan.scan_id || 'Scan ID not identified'}
            >
              {scan.scan_id || 'Scan ID not identified'}
            </Text>
          </Box>
        </Group>
      </Table.Td>
      <Table.Td>
        <ScanTime value={startTime} />
        <Text size="xs" c="dimmed" mt={2}>{scanStartBasis(scan)}</Text>
      </Table.Td>
      <Table.Td><ScanTime value={scan.first_received_at} /></Table.Td>
      <Table.Td><ScanTime value={scan.last_received_at} /></Table.Td>
      <Table.Td ta="right">
        <Text size="xs" ff="monospace" fw={700}>{formatCount(records)}</Text>
      </Table.Td>
      <Table.Td>
        <Badge color={status.color} variant="light" size="sm">{status.label}</Badge>
        {scan.last_error_message ? (
          <Tooltip
            label={scan.last_error_at
              ? `${scan.last_error_message} · ${formatAbsoluteTime(scan.last_error_at)}`
              : scan.last_error_message}
            multiline
            maw={420}
            withArrow
          >
            <Text size="xs" c="red.3" mt={3} truncate>
              {scan.last_error_message}
            </Text>
          </Tooltip>
        ) : null}
      </Table.Td>
      <Table.Td>
        <Box ta="center">
          <Tooltip
            label={removalBlockReason || (scanIsComplete(scan)
              ? 'Remove this completed scan and all of its received evidence'
              : 'Remove this incomplete scan and all of its received evidence')}
          >
            <span>
              <ActionIcon
                size="sm"
                variant="subtle"
                color="red"
                disabled={Boolean(removalBlockReason)}
                onClick={() => onRequestRemoval(scan)}
                aria-label={`Remove scan ${scan.scan_id || 'with unknown ID'} from ${hostname}`}
              >
                <IconTrash size={14} />
              </ActionIcon>
            </span>
          </Tooltip>
        </Box>
      </Table.Td>
    </Table.Tr>
  );
});

// Mantine hands every Table.Tr and Table.Td a new context value whenever the
// Table renders, which re-renders all rows. Memoize the whole table so that a
// poll in which no scan changed renders no row.
const ScanRowsTable = memo(function ScanRowsTable({
  scans,
  removalDisabledReason,
  onRequestRemoval,
}: {
  scans: IngestScanSummary[];
  removalDisabledReason?: string;
  onRequestRemoval: (scan: IngestScanSummary) => void;
}) {
  return (
    <Table
      stickyHeader
      striped
      highlightOnHover
      verticalSpacing="xs"
      horizontalSpacing="sm"
      miw={820}
    >
      <Table.Thead>
        <Table.Tr>
          <Table.Th w={155}>Source host / scan ID</Table.Th>
          <Table.Th w={135}>Scan started</Table.Th>
          <Table.Th w={115}>First received</Table.Th>
          <Table.Th w={115}>Last received</Table.Th>
          <Table.Th w={70} ta="right">Records</Table.Th>
          <Table.Th w={165}>Status</Table.Th>
          <Table.Th w={64} ta="center">Action</Table.Th>
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {scans.map((scan, index) => {
          const hostname = scan.hostname?.trim() || 'Unknown host';
          const rowKey = scan.scan_ref
            || `${hostname}\u0000${scan.scan_id || 'unknown'}\u0000${scan.first_received_at || index}`;
          return (
            <ScanRow
              key={rowKey}
              scan={scan}
              removalDisabledReason={removalDisabledReason}
              onRequestRemoval={onRequestRemoval}
            />
          );
        })}
      </Table.Tbody>
    </Table>
  );
});

function ReceivedScansTable({
  scans,
  onRequestRemoval,
  removalDisabledReason,
}: {
  scans: IngestScanSummary[];
  onRequestRemoval: (scan: IngestScanSummary) => void;
  removalDisabledReason?: string;
}) {
  const orderedScans = useMemo(() => [...scans].sort(stableScanOrder), [scans]);
  const viewportRef = useRef<HTMLDivElement>(null);
  const scrollPositionRef = useRef({ x: 0, y: 0 });
  const onRequestRemovalRef = useRef(onRequestRemoval);
  const requestRemoval = useCallback(
    (scan: IngestScanSummary) => onRequestRemovalRef.current(scan),
    [],
  );
  const scanListHeight = orderedScans.length === 0
    ? EMPTY_SCAN_LIST_HEIGHT
    : Math.min(
        MAX_SCAN_LIST_HEIGHT,
        SCAN_TABLE_HEADER_HEIGHT + (orderedScans.length * ESTIMATED_SCAN_ROW_HEIGHT),
      );

  useEffect(() => {
    onRequestRemovalRef.current = onRequestRemoval;
  }, [onRequestRemoval]);

  useLayoutEffect(() => {
    const viewport = viewportRef.current;
    if (!viewport) return;
    const maxLeft = Math.max(0, viewport.scrollWidth - viewport.clientWidth);
    const maxTop = Math.max(0, viewport.scrollHeight - viewport.clientHeight);
    viewport.scrollLeft = Math.min(scrollPositionRef.current.x, maxLeft);
    viewport.scrollTop = Math.min(scrollPositionRef.current.y, maxTop);
  }, [orderedScans]);

  return (
    <Paper bg="dark.8" withBorder style={{ overflow: 'hidden' }}>
      <Box px="sm" py="xs">
        <Group justify="space-between" gap="sm" wrap="wrap">
          <Box>
            <Text size="sm" fw={700}>Received scans</Text>
            <Text size="xs" c="dimmed">
              Each row is one THOR scan. A host can contribute more than one scan.
            </Text>
          </Box>
          <Badge color="gray" variant="light">
            {formatCount(scans.length)} {scans.length === 1 ? 'scan' : 'scans'}
          </Badge>
        </Group>
      </Box>
      <ScrollArea
        h={scanListHeight}
        type="auto"
        offsetScrollbars
        viewportRef={viewportRef}
        onScrollPositionChange={(position) => { scrollPositionRef.current = position; }}
        aria-label="Received THOR scans"
      >
        {orderedScans.length > 0 ? (
          <ScanRowsTable
            scans={orderedScans}
            removalDisabledReason={removalDisabledReason}
            onRequestRemoval={requestRemoval}
          />
        ) : (
          <Box h={scanListHeight} px="sm" py="xl" ta="center">
            <Text size="sm" fw={600}>No identified scan yet</Text>
            <Text size="xs" c="dimmed" mt={4}>
              Scan rows appear as soon as THOR Lens can identify a hostname and scan ID.
            </Text>
          </Box>
        )}
      </ScrollArea>
    </Paper>
  );
}

function successfulScanRelation(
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

function SealScanReview({
  groups,
  cleanupPreviews,
  previewsPending,
  selectedRefs,
  disabled,
  onToggle,
}: {
  groups: HostScanReview[];
  cleanupPreviews: Record<string, CleanupPreviewState>;
  previewsPending: boolean;
  selectedRefs: string[];
  disabled: boolean;
  onToggle: (scanRef: string, selected: boolean) => void;
}) {
  return (
    <Stack gap="sm">
      {groups.map((group) => {
        const hostCovered = group.successfulScans.length > 0;
        return (
          <Paper key={group.key} p="sm" bg="dark.8" withBorder>
            <Stack gap="sm">
              <Group justify="space-between" align="flex-start" gap="sm" wrap="wrap">
                <Group gap={8} wrap="nowrap" style={{ minWidth: 0 }}>
                  <Box
                    aria-hidden="true"
                    style={{
                      width: 9,
                      height: 9,
                      borderRadius: 2,
                      background: getHostnameColor(group.hostname),
                      flexShrink: 0,
                    }}
                  />
                  <Box style={{ minWidth: 0 }}>
                    <Text size="sm" fw={700} ff="monospace" truncate title={group.hostname}>
                      {group.hostname}
                    </Text>
                    <Text size="xs" c="dimmed">
                      {group.scans.length} scan {group.scans.length === 1 ? 'attempt' : 'attempts'} observed
                    </Text>
                  </Box>
                </Group>
                <Badge color={hostCovered ? 'green' : 'orange'} variant="light">
                  {hostCovered ? 'Host covered' : 'No completed scan'}
                </Badge>
              </Group>

              {group.attemptsNeedingReview.map((attempt, index) => {
                const scanRef = attempt.scan_ref;
                const previewState = scanRef ? cleanupPreviews[scanRef] : undefined;
                const preview = previewState?.preview;
                const status = scanStatus(attempt);
                const relation = successfulScanRelation(attempt, group.successfulScans);
                const selectable = Boolean(
                  hostCovered
                  && scanRef
                  && preview?.removable === true
                  && preview.confirmation_token,
                );
                const removalReason = !hostCovered
                  ? 'Keep this attempt: this host has no successful completed scan.'
                  : previewState?.error
                    ? previewState.error
                    : preview?.removable === false
                      ? preview.blocking_reason || 'This attempt cannot be removed.'
                      : scanRef
                        ? undefined
                        : 'This attempt has no stable scan reference and cannot be removed.';
                const attemptKey = scanIdentity(attempt, index);
                return (
                  <Paper key={attemptKey} p="xs" bg="dark.7" withBorder>
                    <Group align="flex-start" gap="sm" wrap="nowrap">
                      {hostCovered ? (
                        <Tooltip
                          label={removalReason || 'Remove this attempt before sealing'}
                          disabled={!removalReason}
                        >
                          <span>
                            <Checkbox
                              mt={2}
                              checked={Boolean(scanRef && selectedRefs.includes(scanRef))}
                              disabled={disabled || previewsPending || !selectable}
                              onChange={(event) => {
                                if (scanRef) onToggle(scanRef, event.currentTarget.checked);
                              }}
                              aria-label={`Remove scan attempt ${attempt.scan_id || 'with unknown ID'} from ${group.hostname} before sealing`}
                            />
                          </span>
                        </Tooltip>
                      ) : (
                        <ThemeIcon color="orange" variant="light" size="sm" mt={1}>
                          <IconAlertTriangle size={13} />
                        </ThemeIcon>
                      )}
                      <Box style={{ minWidth: 0, flex: 1 }}>
                        <Group gap="xs" wrap="wrap">
                          <Text size="xs" fw={700} ff="monospace">
                            {attempt.scan_id || 'Scan ID not identified'}
                          </Text>
                          <Badge color={status.color} variant="light" size="xs">{status.label}</Badge>
                          <Text size="xs" c="dimmed">
                            {formatCount(finiteCount(attempt.received_records, attempt.records))} records
                          </Text>
                          {(attempt.startup_observed_at || attempt.first_received_at) ? (
                            <Text size="xs" c="dimmed">
                              started {formatAbsoluteTime(attempt.startup_observed_at || attempt.first_received_at || '')}
                            </Text>
                          ) : null}
                        </Group>
                        {attempt.last_error_message ? (
                          <Text size="xs" c="red.3" mt={3}>{attempt.last_error_message}</Text>
                        ) : null}
                        {hostCovered ? (
                          <Text size="xs" c="green.3" mt={4}>
                            <Text component="span" inherit fw={700}>{relation.label}:</Text>{' '}
                            {relation.scans.map((scan) => scan.scan_id || 'unknown scan').join(', ')}
                          </Text>
                        ) : (
                          <Text size="xs" c="orange.3" mt={4}>
                            Removing it would leave no completed evidence source for this host.
                          </Text>
                        )}
                        {hostCovered && previewsPending && !previewState ? (
                          <Text size="xs" c="dimmed" mt={4}>Checking removal safety…</Text>
                        ) : removalReason ? (
                          <Text size="xs" c={previewState?.error ? 'red.3' : 'orange.3'} mt={4}>
                            {removalReason}
                          </Text>
                        ) : preview ? (
                          <Text size="xs" c="dimmed" mt={4}>
                            Removal check passed · {formatCount(preview.affected_events)} events affected
                            {(preview.annotation_references ?? 0) === 0
                              ? ' · no analyst annotation references'
                              : ` · ${formatCount(preview.annotation_references)} annotation references`}
                          </Text>
                        ) : null}
                      </Box>
                    </Group>
                  </Paper>
                );
              })}
            </Stack>
          </Paper>
        );
      })}
    </Stack>
  );
}

export function NetworkIngestPanel({
  active = true,
  initialState,
  activeServiceCaseName,
  mcpInfo,
  onCasesChanged,
  onOpenCase,
}: NetworkIngestPanelProps) {
  const [ingestResponse, setIngestResponse] = useState<NetworkIngestResponse | null>(
    () => initialState ?? null,
  );
  const [lastUpdatedAt, setLastUpdatedAt] = useState<Date | null>(
    () => (initialState ? new Date() : null),
  );
  const [refreshError, setRefreshError] = useState<string | null>(null);
  const [refreshing, setRefreshing] = useState(false);
  const [refreshVersion, setRefreshVersion] = useState(0);
  const [confirmationOpen, setConfirmationOpen] = useState(false);
  const [finalizePending, setFinalizePending] = useState(false);
  const [selectedCleanupRefs, setSelectedCleanupRefs] = useState<string[]>([]);
  const [cleanupPreviews, setCleanupPreviews] = useState<Record<string, CleanupPreviewState>>({});
  const [cleanupPreviewsPending, setCleanupPreviewsPending] = useState(false);
  const [cleanupReviewError, setCleanupReviewError] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [copyFeedback, setCopyFeedback] = useState<CopyFeedback>(null);
  const [openingCase, setOpeningCase] = useState(false);
  const [removalTarget, setRemovalTarget] = useState<IngestScanSummary | null>(null);
  const [removalPreview, setRemovalPreview] = useState<IngestScanRemovalPreview | null>(null);
  const [removalPreviewPending, setRemovalPreviewPending] = useState(false);
  const [removalPending, setRemovalPending] = useState(false);
  const [removalError, setRemovalError] = useState<string | null>(null);
  const [announcement, setAnnouncement] = useState('');
  const [disabledDetailsOpen, setDisabledDetailsOpen] = useState(false);
  const [receiverSettingsOpen, setReceiverSettingsOpen] = useState(false);
  const responseRef = useRef<NetworkIngestResponse | null>(initialState ?? null);
  const followedStateRef = useRef(initialState);
  const onCasesChangedRef = useRef(onCasesChanged);
  const previousSessionStateRef = useRef('');
  const previousDataRevisionRef = useRef<number | undefined>(
    initialState ? responseSnapshot(initialState)?.data_revision : undefined,
  );
  const focusTerminalStatusRef = useRef(false);
  const terminalStatusRef = useRef<HTMLDivElement>(null);
  const copyStatusTimerRef = useRef<number | null>(null);
  const removalRequestSequenceRef = useRef(0);
  const cleanupPreviewSequenceRef = useRef(0);
  const currentSnapshot = ingestResponse ? responseSnapshot(ingestResponse) : undefined;
  const currentTransportState = currentSnapshot
    ? transportState(currentSnapshot)
    : undefined;
  const currentScans = useMemo(
    () => currentSnapshot?.scans ?? [],
    [currentSnapshot?.scans],
  );
  const currentHostnames = useMemo(
    () => (currentSnapshot ? sessionHostnames(currentSnapshot) : []),
    [currentSnapshot],
  );
  const hostCoverageSummary = useMemo(
    () => deriveHostCoverage(currentScans, currentHostnames),
    [currentHostnames, currentScans],
  );
  const hostScanReviews = useMemo(
    () => buildHostScanReviews(currentScans, currentHostnames),
    [currentHostnames, currentScans],
  );
  const scanReviewGroups = useMemo(
    () => hostScanReviews.filter((group) => group.attemptsNeedingReview.length > 0),
    [hostScanReviews],
  );
  const cleanupCandidateScans = useMemo(() => {
    const candidates = new Map<string, IngestScanSummary>();
    scanReviewGroups.forEach((group) => {
      if (group.successfulScans.length === 0) return;
      group.attemptsNeedingReview.forEach((scan) => {
        if (scan.scan_ref) candidates.set(scan.scan_ref, scan);
      });
    });
    return [...candidates.values()];
  }, [scanReviewGroups]);

  useEffect(() => {
    onCasesChangedRef.current = onCasesChanged;
  }, [onCasesChanged]);

  useEffect(() => () => {
    removalRequestSequenceRef.current += 1;
    cleanupPreviewSequenceRef.current += 1;
    if (copyStatusTimerRef.current !== null) {
      window.clearTimeout(copyStatusTimerRef.current);
    }
  }, []);

  const applyResponse = useCallback((
    fetchedResponse: NetworkIngestResponse,
    { display = true }: { display?: boolean } = {},
  ) => {
    const nextResponse = shareUnchangedScans(responseRef.current, fetchedResponse);
    const nextSnapshot = responseSnapshot(nextResponse);
    const nextState = nextSnapshot
      ? [
          transportState(nextSnapshot) ?? 'unknown',
          completionEvidence(nextSnapshot) ?? 'unknown',
          coverageStatus(nextSnapshot) ?? 'unknown',
          ingestHealth(nextSnapshot) ?? 'unknown',
        ].join('|')
      : '';
    const previousState = previousSessionStateRef.current;

    if (display) {
      responseRef.current = nextResponse;
      setIngestResponse(nextResponse);
      setLastUpdatedAt(new Date());
      setRefreshError(null);
    }

    if (display && nextSnapshot && previousState && nextState !== previousState) {
      setAnnouncement(sessionAnnouncement(nextSnapshot));
      const previousTransport = previousState.split('|')[0];
      const nextTransport = transportState(nextSnapshot);
      if (
        previousTransport !== nextTransport
        && (nextTransport === 'published' || nextTransport === 'finalization_failed')
      ) {
        focusTerminalStatusRef.current = true;
      }
    }
    if (nextSnapshot && transportState(nextSnapshot) === 'published') {
      if (!previousState || previousState.split('|')[0] !== 'published') {
        onCasesChangedRef.current();
      }
    }
    if (
      nextSnapshot
      && (nextSnapshot.materialized_records ?? 0) > 0
      && nextSnapshot.data_revision !== previousDataRevisionRef.current
    ) {
      onCasesChangedRef.current();
    }
    previousDataRevisionRef.current = nextSnapshot?.data_revision;
    previousSessionStateRef.current = nextState;
  }, []);

  // A hidden panel does not poll. The launcher keeps refreshing initialState
  // from /api/app-state, which carries the same receiver state: follow it only
  // to keep the case list current. The panel fetches again once it is shown.
  useEffect(() => {
    if (!initialState || initialState === followedStateRef.current) return;
    followedStateRef.current = initialState;
    if (!active) applyResponse(initialState, { display: false });
  }, [active, applyResponse, initialState]);

  useEffect(() => {
    if (
      focusTerminalStatusRef.current
      && (currentTransportState === 'published' || currentTransportState === 'finalization_failed')
    ) {
      focusTerminalStatusRef.current = false;
      terminalStatusRef.current?.focus();
    }
  }, [currentTransportState]);

  useEffect(() => {
    if (!active) return undefined;
    let stopped = false;
    let requestInFlight = false;
    let failureCount = 0;
    let timer: number | null = null;
    let controller: AbortController | null = null;

    const clearTimer = () => {
      if (timer !== null) {
        window.clearTimeout(timer);
        timer = null;
      }
    };

    const schedule = (delay: number) => {
      clearTimer();
      if (stopped || document.hidden) return;
      timer = window.setTimeout(() => void refresh(), delay);
    };

    const refresh = async () => {
      if (stopped || requestInFlight || document.hidden) return;
      requestInFlight = true;
      controller = new AbortController();
      if (responseRef.current === null) setRefreshing(true);
      try {
        const nextResponse = await api.getNetworkIngest(controller.signal);
        if (stopped) return;
        failureCount = 0;
        applyResponse(nextResponse);
        schedule(pollInterval(nextResponse));
      } catch (error: unknown) {
        if (stopped || (error instanceof DOMException && error.name === 'AbortError')) return;
        failureCount += 1;
        setRefreshError(readableError(error));
        const backoff = Math.min(
          MAX_ERROR_POLL_INTERVAL_MS,
          IDLE_POLL_INTERVAL_MS * (2 ** Math.min(failureCount - 1, 3)),
        );
        schedule(backoff);
      } finally {
        requestInFlight = false;
        controller = null;
        if (!stopped) setRefreshing(false);
      }
    };

    const handleVisibilityChange = () => {
      clearTimer();
      if (document.hidden) {
        controller?.abort();
        return;
      }
      schedule(0);
    };

    document.addEventListener('visibilitychange', handleVisibilityChange);
    schedule(0);
    return () => {
      stopped = true;
      clearTimer();
      controller?.abort();
      document.removeEventListener('visibilitychange', handleVisibilityChange);
    };
  }, [active, applyResponse, refreshVersion]);

  const triggerRefresh = () => {
    setRefreshing(true);
    setRefreshVersion((version) => version + 1);
  };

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
    const candidates = cleanupCandidateScans.flatMap((scan) => (
      scan.scan_ref ? [[scan.scan_ref, scan] as const] : []
    ));
    const results: Array<readonly [string, CleanupPreviewState]> = await Promise.all(
      candidates.map(async ([scanRef]) => {
      try {
        const preview = await api.previewNetworkIngestScanRemoval(scanRef);
        return [scanRef, { preview }] as const;
      } catch (error: unknown) {
        return [scanRef, { error: readableError(error) }] as const;
      }
      }),
    );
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
      setAnnouncement('Sealing requested. THOR Lens is stopping receipt and sealing the case.');
      triggerRefresh();
    } catch (error: unknown) {
      setActionError(readableError(error));
      triggerRefresh();
    } finally {
      setFinalizePending(false);
    }
  };

  if (ingestResponse && !ingestResponse.enabled) {
    return (
      <Paper component="section" p="md" withBorder shadow="xs">
        <Group justify="space-between" align="center" gap="md" wrap="wrap">
          <Group gap="sm" wrap="nowrap">
            <ThemeIcon variant="light" color="gray" size="lg">
              <IconNetwork size={18} />
            </ThemeIcon>
            <Box>
              <Text tt="uppercase" size="xs" fw={700} c="dimmed" lts="0.06em">
                Additional input method
              </Text>
              <Title order={2} size="h4" mt={2}>Network receiving</Title>
              <Text size="xs" c="dimmed" mt={2}>
                Optionally receive THOR JSON or SYSLOGJSON over TCP or TCP-TLS.
              </Text>
            </Box>
          </Group>
          <Group gap="xs" wrap="nowrap">
            <Badge color="gray" variant="light">Off</Badge>
            <Button
              type="button"
              variant="subtle"
              color="gray"
              size="compact-sm"
              rightSection={(
                <IconChevronDown
                  size={14}
                  style={{ transform: disabledDetailsOpen ? 'rotate(180deg)' : undefined }}
                />
              )}
              onClick={() => setDisabledDetailsOpen((open) => !open)}
              aria-expanded={disabledDetailsOpen}
              aria-controls="network-receiving-setup-details"
            >
              Setup details
            </Button>
          </Group>
        </Group>
        <Collapse in={disabledDetailsOpen}>
          <Stack id="network-receiving-setup-details" gap={4} mt="md">
            <Text size="sm">
              Network receiving is not configured for this THOR Lens service.
            </Text>
            <Text size="sm" c="dimmed">
              Restart the service with a listener to accept remote scans. THOR Lens creates a dated
              destination case and uses UTC unless you override those defaults. By default, any source
              that can reach the selected address and port may connect. Transmission uses TCP without
              TLS encryption unless a TLS certificate and key are configured.
            </Text>
            <Text size="xs" c="dimmed" mt={4}>
              Simplest setup:{' '}
              <Text component="code" inherit>
                --ingest-listen &lt;THOR_LENS_IP&gt;:9443
              </Text>
              . The resolved case, timezone, transport, and source policy are shown at startup.
            </Text>
          </Stack>
        </Collapse>
      </Paper>
    );
  }

  if (!ingestResponse?.enabled) return null;

  const snapshot = responseSnapshot(ingestResponse);
  const statusOutOfDate = refreshError !== null;
  const senderInstructions = thorSenderInstructions(ingestResponse, snapshot);
  const senderEndpoint = ingestResponse.sender_address
    || (ingestResponse.display_address
      ? withoutTransportScheme(ingestResponse.display_address)
      : undefined)
    || ingestResponse.listen_address
    || snapshot?.listen_address;
  const listenerAddress = ingestResponse.listen_address || snapshot?.listen_address;
  const transmissionLabel = senderInstructions?.protocol === 'TCPTLS'
    || ingestResponse.transport?.toLowerCase() === 'tls'
    ? 'TCP with TLS encryption'
    : 'TCP without TLS encryption';
  const allowedSenderCIDRs = ingestResponse.allowed_sender_cidrs ?? [];
  const allowedSenderLabel = allowedSenderCIDRs.length > 0
    ? allowedSenderCIDRs.join(', ')
    : isLoopbackEndpoint(listenerAddress)
      ? 'Local machine only'
      : 'Not reported';
  const allowedSenderSummary = allowedSenderCIDRs.length > 0
    ? `${allowedSenderCIDRs[0]}${allowedSenderCIDRs.length > 1 ? ` +${allowedSenderCIDRs.length - 1}` : ''}`
    : allowedSenderLabel;
  const unrestrictedSourceAccess = allowedSenderCIDRs.some(isUnrestrictedSourceNetwork);
  const sourceAccessSummary = unrestrictedSourceAccess
    ? 'Any reachable source'
    : allowedSenderSummary;
  const displayedEndpoint = senderInstructions
    ? `${senderInstructions.protocol === 'TCPTLS' ? 'tls' : 'tcp'}://${senderInstructions.endpoint}`
    : undefined;
  const destinationCase = ingestResponse.case_name || snapshot?.case_name;
  const state = snapshot ? transportState(snapshot) : undefined;
  const automaticSessionResumed = ingestResponse.session_resumed === true
    && ingestResponse.case_automatic !== false;
  const completion = snapshot ? completionEvidence(snapshot) : undefined;
  const coverage = snapshot ? coverageStatus(snapshot) : undefined;
  const health = snapshot ? ingestHealth(snapshot) : undefined;
  const activeConnections = snapshot?.active_connections ?? 0;
  const deniedConnections = snapshot?.denied_connections ?? 0;
  const transportErrors = snapshot?.transport_errors ?? 0;
  const connectionIssues = deniedConnections + transportErrors;
  const validRecords = snapshot
    ? finiteCount(snapshot.records_accepted, snapshot.records)
    : undefined;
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
  const rejectedRecords = snapshot
    ? finiteCount(snapshot.records_rejected, snapshot.rejected)
    : undefined;
  const diagnostics = snapshot
    ? finiteCount(snapshot.diagnostic_count, snapshot.diagnostics)
    : undefined;
  const recordsNeedingAttention = rejectedRecords === undefined && diagnostics === undefined
    ? undefined
    : Math.max(rejectedRecords ?? 0, diagnostics ?? 0);
  const receivedBytes = snapshot
    ? finiteCount(snapshot.bytes_received, snapshot.bytes)
    : undefined;
  const scansObserved = snapshot ? observedScanCount(snapshot) : undefined;
  const scansComplete = snapshot ? reportedCompleteScanCount(snapshot) : undefined;
  const scansPopulationEligible = snapshot?.population_eligible_scans;
  const hostnames = currentHostnames;
  const hostCount = snapshot ? hostnames.length : undefined;
  const scans = currentScans;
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
  const publishedCaseName = snapshot?.published_case_name || snapshot?.case_name;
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
  const requestFinalize = () => {
    if (!canFinalize) return;
    setActionError(null);
    if (safeToFinalize) {
      void performFinalize(false);
      return;
    }
    setConfirmationOpen(true);
    void loadCleanupPreviews();
  };

  const handleCopy = async (value: string, target: CopyTarget) => {
    if (copyStatusTimerRef.current !== null) window.clearTimeout(copyStatusTimerRef.current);
    try {
      await navigator.clipboard.writeText(value);
      setCopyFeedback({ target, status: 'copied' });
      setAnnouncement(target === 'address' ? 'Receiver address copied.' : 'THOR command copied.');
    } catch {
      setCopyFeedback({ target, status: 'failed' });
    }
    copyStatusTimerRef.current = window.setTimeout(() => setCopyFeedback(null), 3_000);
  };

  const openReceivedCase = async () => {
    if (!publishedCaseName || openingCase) return;
    setOpeningCase(true);
    setActionError(null);
    try {
      await onOpenCase(publishedCaseName);
      setOpeningCase(false);
    } catch (error: unknown) {
      setActionError(readableError(error));
      setOpeningCase(false);
    }
  };

  const closeRemovalDialog = () => {
    if (removalPending) return;
    removalRequestSequenceRef.current += 1;
    setRemovalTarget(null);
    setRemovalPreview(null);
    setRemovalPreviewPending(false);
    setRemovalError(null);
  };

  const requestScanRemoval = async (scan: IngestScanSummary) => {
    if (!scan.scan_ref || scanRemovalBlockReason(scan)) return;
    const sequence = removalRequestSequenceRef.current + 1;
    removalRequestSequenceRef.current = sequence;
    setRemovalTarget(scan);
    setRemovalPreview(null);
    setRemovalError(null);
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
      await api.removeNetworkIngestScan(scanRef, token);
      const removedScan = removalPreview.scan;
      setAnnouncement(
        `Removed scan ${removedScan.scan_id || scanRef} from ${removedScan.hostname || 'the receiver case'}.`,
      );
      removalRequestSequenceRef.current += 1;
      setRemovalTarget(null);
      setRemovalPreview(null);
      onCasesChangedRef.current();
      triggerRefresh();
    } catch (error: unknown) {
      setRemovalError(readableError(error));
    } finally {
      setRemovalPending(false);
    }
  };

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

  const removalScan = removalPreview?.scan ?? removalTarget;
  const removalScanComplete = removalScan ? scanIsComplete(removalScan) : false;
  const removalConfirmationAvailable = removalPreview?.removable === true
    && Boolean(removalPreview.confirmation_token);

  return (
    <Paper component="section" p="md" withBorder shadow="sm">
      <VisuallyHidden aria-live="polite">{announcement}</VisuallyHidden>
      <Stack gap="lg">
        <Group gap="sm" wrap="nowrap">
          <ThemeIcon variant="light" color="forensicBlue" size="lg">
            <IconNetwork size={18} />
          </ThemeIcon>
          <Box>
            <Text tt="uppercase" size="xs" fw={700} c="dimmed" lts="0.06em">
              Additional input method
            </Text>
            <Title order={2} size="h4" mt={2}>Network receiving</Title>
            <Text size="xs" c="dimmed" mt={2}>
              Receive additional THOR evidence directly over TCP or TCP-TLS.
            </Text>
          </Box>
        </Group>

        <ReceiverDataPathStatus
          destinationCase={destinationCase}
          activeServiceCaseName={activeServiceCaseName}
          mcpInfo={mcpInfo}
        />

        <Paper
          component="section"
          p={{ base: 'sm', sm: 'md' }}
          bg="dark.8"
          withBorder
          aria-labelledby="network-collection-setup-heading"
          style={{ borderTop: '2px solid var(--mantine-color-forensicBlue-6)' }}
        >
          <Stack gap="md">
            <Group justify="space-between" align="flex-start" gap="md" wrap="wrap">
              <Box style={{ minWidth: 0 }}>
                <Text tt="uppercase" size="xs" fw={700} c="forensicBlue.3" lts="0.06em">
                  Collection setup
                </Text>
                <Text id="network-collection-setup-heading" size="sm" fw={700} mt={2}>
                  Send THOR scans to this receiver
                </Text>
                <Text size="xs" c="dimmed" mt={3}>
                  {state === 'published'
                    ? 'This receiver is stopped. These are the collection settings used for the sealed case.'
                    : 'Use these details on each source system. Incoming scans are added to the received case below.'}
                </Text>
              </Box>
              <Badge color="gray" variant="light" size="sm">Configured at startup</Badge>
            </Group>

            {senderInstructions ? (
              <Box>
                <Text size="xs" fw={700}>THOR sender command</Text>
                <Text size="xs" c={state === 'published' ? 'orange.3' : 'dimmed'} mt={2}>
                  {state === 'published'
                    ? 'This receiver is stopped. Restart it before using one of these commands.'
                    : 'Choose the source operating system and run the command from the THOR installation directory.'}
                </Text>
                <Tabs defaultValue="linux" mt="xs" keepMounted={false}>
                  <Tabs.List>
                    {SENDER_PLATFORMS.map((platform) => (
                      <Tabs.Tab key={platform.value} value={platform.value}>
                        {platform.label}
                      </Tabs.Tab>
                    ))}
                  </Tabs.List>
                  {SENDER_PLATFORMS.map((platform) => {
                    const copied = copyFeedback?.target === platform.value
                      && copyFeedback.status === 'copied';
                    const copyFailed = copyFeedback?.target === platform.value
                      && copyFeedback.status === 'failed';
                    const command = senderInstructions.commands[platform.value];
                    return (
                      <Tabs.Panel key={platform.value} value={platform.value} pt="xs">
                        <Paper p="sm" bg="dark.9" withBorder>
                          <Group justify="space-between" align="flex-start" gap="sm" wrap="nowrap">
                            <Text
                              component="code"
                              size="sm"
                              ff="monospace"
                              style={{ overflowWrap: 'anywhere' }}
                            >
                              {command}
                            </Text>
                            <Tooltip label={senderInstructions.usesPlaceholder
                              ? 'Configure a reachable sender address to make this command copy-ready.'
                              : copied
                                ? 'Copied'
                                : `Copy ${platform.label} THOR command`}>
                              <span>
                                <ActionIcon
                                  variant="light"
                                  color={copied ? 'green' : copyFailed ? 'red' : 'forensicBlue'}
                                  disabled={senderInstructions.usesPlaceholder}
                                  onClick={() => void handleCopy(command, platform.value)}
                                  aria-label={`Copy ${platform.label} THOR sender command`}
                                >
                                  {copied ? <IconCheck size={15} /> : <IconCopy size={15} />}
                                </ActionIcon>
                              </span>
                            </Tooltip>
                          </Group>
                        </Paper>
                        <Text size="xs" c="dimmed" mt={4}>
                          {platform.value === 'windows'
                            ? 'Run from an elevated Windows terminal.'
                            : `Run with administrative privileges on ${platform.label}.`}
                        </Text>
                      </Tabs.Panel>
                    );
                  })}
                </Tabs>
                <Text size="xs" c="dimmed" mt={5}>
                  Keep any normal scan options; <Text component="code" inherit>--remote-log</Text>{' '}
                  only adds this receiver as an output target.
                </Text>
              </Box>
            ) : null}

            <SimpleGrid cols={{ base: 1, sm: 3 }} spacing="sm">
              <Box style={{ minWidth: 0 }}>
                <Text size="xs" c="dimmed">Receiver address</Text>
                <Group gap={6} wrap="nowrap">
                  <Text
                    size="sm"
                    ff="monospace"
                    truncate
                    title={displayedEndpoint || 'Not reported'}
                  >
                    {displayedEndpoint || 'Not reported'}
                  </Text>
                  {displayedEndpoint ? (
                    <Tooltip label={senderInstructions?.usesPlaceholder
                      ? 'Configure a reachable sender address to make this target copy-ready.'
                      : copyFeedback?.target === 'address' && copyFeedback.status === 'copied'
                        ? 'Copied'
                        : 'Copy receiver address'}>
                      <span>
                        <ActionIcon
                          size="sm"
                          variant="subtle"
                          color={copyFeedback?.target === 'address' && copyFeedback.status === 'copied'
                            ? 'green'
                            : copyFeedback?.target === 'address' && copyFeedback.status === 'failed'
                              ? 'red'
                              : 'gray'}
                          disabled={senderInstructions?.usesPlaceholder}
                          onClick={() => void handleCopy(displayedEndpoint, 'address')}
                          aria-label="Copy THOR sender target"
                        >
                          {copyFeedback?.target === 'address' && copyFeedback.status === 'copied'
                            ? <IconCheck size={14} />
                            : <IconCopy size={14} />}
                        </ActionIcon>
                      </span>
                    </Tooltip>
                  ) : null}
                </Group>
              </Box>
              <Box>
                <Text size="xs" c="dimmed">Transmission</Text>
                <Text size="sm">{transmissionLabel}</Text>
              </Box>
              <Box>
                <Text size="xs" c="dimmed">Source access</Text>
                <Text size="sm" c={unrestrictedSourceAccess ? 'orange.3' : undefined}>
                  {sourceAccessSummary}
                </Text>
              </Box>
            </SimpleGrid>

            {unrestrictedSourceAccess ? (
              <Alert color="orange" variant="light" icon={<IconAlertTriangle size={16} />} p="xs">
                <Text size="xs">
                  <Text component="span" inherit fw={700}>Any reachable source can connect.</Text>{' '}
                  Sender identity is not authenticated. Restrict access with{' '}
                  <Text component="code" inherit>--ingest-allow-cidr &lt;CIDR&gt;</Text>, for example{' '}
                  <Text component="code" inherit>--ingest-allow-cidr 192.168.178.0/24</Text>.
                </Text>
              </Alert>
            ) : null}

            <Box>
              <Group justify="space-between" align="center" gap="sm" wrap="wrap">
                <Text size="xs" c="dimmed">
                  Destination case:{' '}
                  <Text component="code" inherit>{destinationCase || 'Not available'}</Text>
                </Text>
                <Button
                  type="button"
                  variant="subtle"
                  color="gray"
                  size="compact-sm"
                  rightSection={(
                    <IconChevronDown
                      size={14}
                      style={{ transform: receiverSettingsOpen ? 'rotate(180deg)' : undefined }}
                    />
                  )}
                  onClick={() => setReceiverSettingsOpen((open) => !open)}
                  aria-expanded={receiverSettingsOpen}
                  aria-controls="network-receiver-settings"
                >
                  {receiverSettingsOpen ? 'Hide technical settings' : 'Show technical settings'}
                </Button>
              </Group>
              <Collapse in={receiverSettingsOpen}>
                <SimpleGrid
                  id="network-receiver-settings"
                  cols={{ base: 1, sm: 2 }}
                  spacing={{ base: 'xs', sm: 'sm' }}
                  mt="sm"
                >
                  <Box>
                    <Text size="xs" c="dimmed">Listen address</Text>
                    <Text size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>
                      {listenerAddress || 'Not reported'}
                    </Text>
                  </Box>
                  <Box>
                    <Text size="xs" c="dimmed">THOR sender target</Text>
                    <Text size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>
                      {senderInstructions?.endpoint || senderEndpoint || 'Not reported'}
                    </Text>
                  </Box>
                  <Box>
                    <Text size="xs" c="dimmed">Allowed source networks</Text>
                    <Text size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>
                      {allowedSenderLabel}
                    </Text>
                  </Box>
                  <Box>
                    <Text size="xs" c="dimmed">Zone-less log timestamp timezone</Text>
                    <Text size="sm" ff="monospace">
                      {ingestResponse.log_timezone || 'Not reported'}
                    </Text>
                  </Box>
                  <Box>
                    <Text size="xs" c="dimmed">Concurrent sender limit</Text>
                    <Text size="sm" ff="monospace">
                      {ingestResponse.max_connections === undefined
                        ? 'Not reported'
                        : formatCount(ingestResponse.max_connections)}
                    </Text>
                  </Box>
                </SimpleGrid>
                {listenerAddress && senderEndpoint && listenerAddress !== senderEndpoint ? (
                  <Text size="xs" c="dimmed" mt="sm">
                    The receiver listens on <Text component="code" inherit>{listenerAddress}</Text>{' '}
                    and advertises <Text component="code" inherit>{senderEndpoint}</Text> to source systems.
                  </Text>
                ) : null}
                <Text size="xs" c="dimmed" mt="sm">
                  These settings are read-only while the service is running. Source-network filtering
                  restricts connection addresses; it does not authenticate senders.
                </Text>
              </Collapse>
            </Box>

            {senderInstructions?.usesPlaceholder ? (
              <Alert color="orange" variant="light" icon={<IconAlertTriangle size={16} />}>
                The receiver is bound to all interfaces, which is not a reachable THOR destination.
                Restart THOR Lens with{' '}
                <Text component="code" inherit>--ingest-sender-address host:port</Text>{' '}
                to show a complete, copy-ready command.
              </Alert>
            ) : null}
            {copyFeedback?.target === 'address' && copyFeedback.status === 'failed' ? (
              <Text size="xs" c="red.4" role="alert">
                The address could not be copied automatically. Select and copy it manually.
              </Text>
            ) : null}
            {copyFeedback?.target !== 'address' && copyFeedback?.status === 'failed' ? (
              <Text size="xs" c="red.4" role="alert">
                The command could not be copied automatically. Select and copy it manually.
              </Text>
            ) : null}
          </Stack>
        </Paper>

        {automaticSessionResumed && state !== 'published' && state !== 'finalizing' ? (
          <Alert color="blue" variant="light" icon={<IconInfoCircle size={16} />}>
            <Text size="sm" fw={700}>Receive case resumed after service restart</Text>
            <Text size="xs" mt={3}>
              THOR Lens found the unfinished automatic receiver case{' '}
              <Text component="code" inherit>{destinationCase || 'shown below'}</Text>{' '}
              when this service started and continued receiving into it. To start a new dated
              receiver case, stop receiving and seal this case, then restart THOR Lens with the
              same service command.
            </Text>
            <Text size="xs" c="dimmed" mt={4}>
              Advanced: use <Text component="code" inherit>--ingest-case &lt;name&gt;</Text> when you
              deliberately want to select the destination case.
            </Text>
          </Alert>
        ) : null}

        {statusOutOfDate ? (
          <Alert color="orange" icon={<IconAlertTriangle size={16} />} role="status">
            Updates could not be refreshed. The information below is last known
            {lastUpdatedAt ? ` from ${formatAbsoluteTime(lastUpdatedAt.toISOString())}` : ''}.
            {' '}{refreshError}
          </Alert>
        ) : null}

        {!snapshot ? (
          <Box py="lg" ta="center">
            <Text fw={600}>No receive session yet</Text>
            <Text size="sm" c="dimmed" mt={4}>
              A session will appear here after the first THOR record arrives.
            </Text>
          </Box>
        ) : (
          <Paper
            component="section"
            p={{ base: 'sm', sm: 'md' }}
            bg="dark.7"
            withBorder
            aria-labelledby="network-received-case-heading"
            style={{ borderTop: '2px solid var(--mantine-color-forensicPurple-6)' }}
          >
            <Stack gap="md">
              <Group justify="space-between" align="flex-start" wrap="wrap">
                <Box
                  ref={terminalStatusRef}
                  tabIndex={state === 'published' || state === 'finalization_failed' ? -1 : undefined}
                  style={{ minWidth: 0 }}
                >
                  <Text tt="uppercase" size="xs" fw={700} c="forensicPurple.3" lts="0.06em">
                    Received case
                  </Text>
                  <Text
                    id="network-received-case-heading"
                    fw={700}
                    mt={2}
                    truncate
                    title={snapshot.case_name || 'Incoming THOR evidence'}
                  >
                    {snapshot.case_name || 'Incoming THOR evidence'}
                  </Text>
                  <Text size="xs" c="dimmed" mt={3}>
                    {state === 'published'
                      ? 'Final reception status and received scans.'
                      : 'Live status, received scans, and case controls.'}
                  </Text>
                  {snapshot.last_received_at ? (
                    <Text size="xs" c="dimmed" mt={3}>
                      Last record received{' '}
                      <Text
                        component="time"
                        dateTime={snapshot.last_received_at}
                        title={formatAbsoluteTime(snapshot.last_received_at)}
                        inherit
                      >
                        {formatRelativeTime(snapshot.last_received_at)}
                      </Text>
                    </Text>
                  ) : (
                    <Text size="xs" c="dimmed" mt={3}>No record has been received yet.</Text>
                  )}
                </Box>
                <Stack gap="xs" align="flex-end">
                  <Group gap={6} justify="flex-end" wrap="wrap">
                    {state === 'finalizing' ? (
                      <Badge color="blue" variant="light" leftSection={<Loader size={10} />}>
                        Sealing case
                      </Badge>
                    ) : state === 'published' ? (
                      <Badge color="green" variant="light" leftSection={<IconCheck size={11} />}>
                        Case sealed
                      </Badge>
                    ) : state === 'finalization_failed' ? (
                      <Badge color="red" variant="light" leftSection={<IconAlertCircle size={11} />}>
                        Sealing failed
                      </Badge>
                    ) : state === 'open' ? (
                      <Badge
                        color={activeConnections > 0 && !statusOutOfDate ? 'blue' : 'green'}
                        variant="light"
                        style={{ minWidth: 156, justifyContent: 'center' }}
                      >
                        {activeConnections > 0 ? connectionLabel : 'Receiver ready'}
                      </Badge>
                    ) : null}
                    <Badge
                      color={scansObserved !== undefined
                        && scansObserved > 0
                        && scansComplete === scansObserved
                        ? 'green'
                        : 'gray'}
                      variant="outline"
                    >
                      {formatCount(scansComplete)} / {formatCount(scansObserved)} scans complete
                    </Badge>
                    <Tooltip label="Refresh received-case status">
                      <ActionIcon
                        variant="light"
                        color="gray"
                        onClick={triggerRefresh}
                        loading={refreshing}
                        aria-label="Refresh received-case status"
                      >
                        <IconRefresh size={15} />
                      </ActionIcon>
                    </Tooltip>
                  </Group>

                  <Group gap="xs" justify="flex-end" wrap="wrap">
                    <Tooltip
                      label={anotherServiceCaseActive
                        ? `Deactivate ${activeServiceCaseName} before activating this receiver case.`
                        : 'Findings become available as soon as received records have been processed.'}
                      disabled={canOpenReceivedCase}
                    >
                      <span>
                        <Button
                          variant="light"
                          color="forensicPurple"
                          leftSection={<IconFolderOpen size={14} />}
                          loading={openingCase}
                          disabled={!canOpenReceivedCase}
                          onClick={() => void openReceivedCase()}
                          aria-label={receiverCaseActive
                            ? `Return to active analysis for ${publishedCaseName}`
                            : `${state === 'published' ? 'Open' : 'Inspect'} received case ${publishedCaseName}`}
                        >
                          {receiverCaseActive
                            ? 'Return to analysis'
                            : anotherServiceCaseActive
                              ? 'Active case differs'
                              : state === 'published'
                                ? 'Open case'
                                : 'Inspect findings'}
                        </Button>
                      </span>
                    </Tooltip>
                    {state === 'open' || state === 'finalization_failed' ? (
                      <Tooltip
                        label={activeConnections > 0
                          ? 'Wait for the active transfer to finish before sealing this receive session.'
                          : noValidRecords
                            ? 'Wait until at least one valid THOR record has been received.'
                            : finalizeLabel}
                        disabled={activeConnections === 0 && !noValidRecords}
                      >
                        <span>
                          <Button
                            variant={state === 'finalization_failed' ? 'light' : 'filled'}
                            color={safeToFinalize ? 'forensicBlue' : 'orange'}
                            disabled={!canFinalize}
                            loading={finalizePending}
                            onClick={requestFinalize}
                            aria-label={`${finalizeLabel} ${snapshot.case_name || 'from received data'}`}
                          >
                            {finalizeLabel}
                          </Button>
                        </span>
                      </Tooltip>
                    ) : null}
                  </Group>
                </Stack>
              </Group>

              <SimpleGrid
                cols={{ base: 2, sm: 3, lg: 5 }}
                spacing="xs"
                aria-label="Receiver summary"
              >
                <Metric
                  label="Records available"
                  value={formatCount(availableRecords)}
                  detail={recordsAvailabilityDetail}
                  detailColor={(recordsProcessing ?? 0) > 0 ? 'orange.3' : 'dimmed'}
                />
                <Metric label="Data received" value={formatBytes(receivedBytes)} />
                <Metric label="Hosts" value={formatCount(hostCount)} />
                <Metric label="Scans" value={formatCount(scansObserved)} />
                <Metric
                  label="Scans complete"
                  value={scansObserved !== undefined && scansComplete !== undefined
                    ? `${formatCount(scansComplete)} / ${formatCount(scansObserved)}`
                    : '—'}
                />
              </SimpleGrid>

              <Group gap="xs" wrap="wrap" mih={24} aria-label="Receiver data status">
                <Badge
                  color={coverage === 'count_consistent' && !statusOutOfDate
                    ? 'green'
                    : coverage === 'count_mismatch' && !statusOutOfDate
                      ? 'orange'
                      : 'gray'}
                  variant="outline"
                >
                  {coverageLabel}
                </Badge>
                <Badge
                  color={health === 'healthy' && !statusOutOfDate
                    ? 'green'
                    : health === 'failed' && !statusOutOfDate
                      ? 'red'
                      : health === 'degraded' && !statusOutOfDate
                        ? 'orange'
                        : 'gray'}
                  variant="outline"
                >
                  {healthLabel}
                </Badge>
              </Group>

              <ReceivedScansTable
                scans={scans}
                onRequestRemoval={(scan) => void requestScanRemoval(scan)}
                removalDisabledReason={state === 'open'
                  ? undefined
                  : 'Scans can only be removed while the receiver case is open.'}
              />

              {(recordsNeedingAttention ?? 0) > 0 || connectionIssues > 0 ? (
                <Stack gap={3}>
                  {(recordsNeedingAttention ?? 0) > 0 ? (
                    <Text size="xs" c="orange.3">
                      {formatCount(recordsNeedingAttention)} received{' '}
                      {recordsNeedingAttention === 1 ? 'record needs' : 'records need'} attention.
                    </Text>
                  ) : null}
                  {connectionIssues > 0 ? (
                    <Text size="xs" c="orange.3">
                      {formatCount(connectionIssues)} network {connectionIssues === 1 ? 'connection was' : 'connections were'} refused or ended with a transport error. Received-record coverage is reported separately.
                    </Text>
                  ) : null}
                </Stack>
              ) : null}

              {state === 'finalizing' ? (
                <Text size="sm" c="dimmed" role="status">
                  THOR Lens is stopping this receive session and sealing the case.
                </Text>
              ) : null}

              {state === 'published'
                && !(completion === 'reported_complete'
                  && coverage === 'count_consistent'
                  && health === 'healthy') ? (
                <Alert
                  color="orange"
                  icon={<IconAlertTriangle size={16} />}
                  role="status"
                >
                  Case sealed with the received data. Completeness is not confirmed; missing findings
                  are not negative evidence.
                </Alert>
              ) : null}

              {state === 'finalization_failed' ? (
                <Alert
                  color="red"
                  icon={<IconAlertCircle size={16} />}
                  role="alert"
                >
                  THOR Lens could not seal the case. The received data is still stored.
                  {snapshot.finalization_error || snapshot.error
                    ? ` ${snapshot.finalization_error || snapshot.error}`
                    : ''}
                </Alert>
              ) : null}

              {actionError ? (
                <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
                  {actionError}
                </Alert>
              ) : null}
            </Stack>
          </Paper>
        )}
      </Stack>

      <Modal
        opened={removalTarget !== null}
        onClose={closeRemovalDialog}
        title="Remove received scan?"
        centered
        closeOnClickOutside={!removalPending}
        closeOnEscape={!removalPending}
        withCloseButton={!removalPending}
        aria-describedby="network-scan-removal-description"
      >
        <Stack gap="md">
          {removalScan ? (
            <Paper p="sm" bg="dark.8" withBorder>
              <Group gap={7} wrap="nowrap">
                <Box
                  aria-hidden="true"
                  style={{
                    width: 8,
                    height: 8,
                    borderRadius: 2,
                    background: getHostnameColor(removalScan.hostname || 'Unknown host'),
                    flexShrink: 0,
                  }}
                />
                <Box style={{ minWidth: 0 }}>
                  <Text size="sm" fw={700} ff="monospace" truncate>
                    {removalScan.hostname || 'Unknown host'}
                  </Text>
                  <Text size="xs" c="dimmed" ff="monospace" truncate>
                    {removalScan.scan_id || 'Scan ID not identified'}
                  </Text>
                </Box>
              </Group>
              <SimpleGrid cols={2} spacing="xs" mt="sm">
                <Box>
                  <Text size="xs" c="dimmed">Scan started</Text>
                  <ScanTime value={removalScan.startup_observed_at || removalScan.first_received_at} />
                </Box>
                <Box>
                  <Text size="xs" c="dimmed">Events to remove</Text>
                  <Text size="xs" ff="monospace" fw={700}>
                    {formatCount(removalPreview?.affected_events
                      ?? finiteCount(removalScan.received_records, removalScan.records))}
                  </Text>
                </Box>
              </SimpleGrid>
            </Paper>
          ) : null}

          {removalPreviewPending ? (
            <Group justify="center" py="md" role="status">
              <Loader size="sm" />
              <Text size="sm" c="dimmed">Checking whether this scan can be removed…</Text>
            </Group>
          ) : removalPreview?.removable === false ? (
            <Alert color="orange" icon={<IconAlertTriangle size={17} />} role="status">
              {removalPreview.blocking_reason || 'This scan cannot be removed.'}
              {(removalPreview.annotation_references ?? 0) > 0 ? (
                <Text size="xs" mt={5}>
                  {formatCount(removalPreview.annotation_references)} analyst{' '}
                  {removalPreview.annotation_references === 1 ? 'annotation refers' : 'annotations refer'}{' '}
                  to events from this scan.
                </Text>
              ) : null}
            </Alert>
          ) : removalPreview?.removable === true ? (
            <>
              <Alert color="red" variant="light" icon={<IconAlertTriangle size={17} />}>
                {removalScanComplete
                  ? 'THOR reported this scan complete. Continuing permanently removes a complete evidence source and all of its received events from this network case. This action cannot be undone.'
                  : 'This permanently removes the scan and all of its received events from this network case. This action cannot be undone.'}
              </Alert>
              <Text id="network-scan-removal-description" size="sm">
                Use this only for an abandoned or accidental scan. Other scans can continue
                receiving data while THOR Lens rebuilds the case without this scan.
              </Text>
              {!removalPreview.confirmation_token ? (
                <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
                  The server did not provide a removal confirmation token. Refresh the preview and try again.
                </Alert>
              ) : null}
            </>
          ) : null}

          {removalError ? (
            <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
              {removalError}
            </Alert>
          ) : null}

          <Group justify="flex-end">
            <Button variant="default" onClick={closeRemovalDialog} disabled={removalPending}>
              Cancel
            </Button>
            <Button
              color="red"
              leftSection={<IconTrash size={14} />}
              disabled={!removalConfirmationAvailable || removalPreviewPending}
              loading={removalPending}
              onClick={() => void confirmScanRemoval()}
            >
              {removalScanComplete ? 'Remove complete scan' : 'Remove scan'}
            </Button>
          </Group>
        </Stack>
      </Modal>

      <Modal
        opened={confirmationOpen}
        onClose={closeFinalizeReview}
        title="Review scan attempts before sealing"
        size="xl"
        centered
        closeOnClickOutside={!finalizePending}
        closeOnEscape={!finalizePending}
        withCloseButton={!finalizePending}
        aria-describedby="network-finalize-description"
      >
        <Stack gap="md">
          <Text id="network-finalize-description" size="sm">
            Sealing stops this receive session from accepting more data. Findings already received
            remain valid and available. A scan attempt without a completion marker only means that
            more evidence might have arrived from that attempt.
          </Text>

          {hostCoverageSummary.state === 'complete' ? (
            <Alert color="green" icon={<IconCheck size={17} />}>
              <Text size="sm" fw={700}>Every observed host has a successful completed scan.</Text>
              {hostCoverageSummary.retainedIncompleteAttemptCount > 0 ? (
                <Text size="xs" mt={4}>
                  {formatCount(hostCoverageSummary.retainedIncompleteAttemptCount)} earlier or failed scan{' '}
                  {hostCoverageSummary.retainedIncompleteAttemptCount === 1 ? 'attempt remains' : 'attempts remain'}.
                  Keep them as context, or remove the safe cleanup candidates below.
                </Text>
              ) : null}
            </Alert>
          ) : hostCoverageSummary.state === 'partial' ? (
            <Alert color="orange" icon={<IconAlertTriangle size={17} />}>
              <Text size="sm" fw={700}>Partial host coverage</Text>
              <Text size="xs" mt={4}>
                {formatCount(hostCoverageSummary.uncoveredHostCount)} of{' '}
                {formatCount(hostCoverageSummary.observedHostCount)} observed{' '}
                {hostCoverageSummary.observedHostCount === 1 ? 'host has' : 'hosts have'} no successful completed scan:{' '}
                {hostCoverageSummary.uncoveredHostnames.join(', ')}.
              </Text>
            </Alert>
          ) : (
            <Alert color="orange" icon={<IconAlertTriangle size={17} />}>
              Host coverage cannot be confirmed from the received scan metadata.
            </Alert>
          )}

          <SimpleGrid cols={{ base: 1, sm: 3 }} spacing="xs">
            <Metric
              label="Observed hosts covered"
              value={hostCoverageSummary.observedHostCount > 0
                ? `${formatCount(hostCoverageSummary.coveredHostCount)} / ${formatCount(hostCoverageSummary.observedHostCount)}`
                : '—'}
            />
            <Metric
              label="Successful scan attempts"
              value={formatCount(hostCoverageSummary.completeAttemptCount)}
            />
            <Metric
              label="Attempts needing review"
              value={formatCount(hostCoverageSummary.retainedIncompleteAttemptCount)}
            />
          </SimpleGrid>

          {scanReviewGroups.length > 0 ? (
            <Stack gap="xs">
              <Group justify="space-between" align="center" gap="sm" wrap="wrap">
                <Box>
                  <Text size="sm" fw={700}>Scan attempts needing review</Text>
                  <Text size="xs" c="dimmed">
                    Cleanup is offered only when the same host already has a successful scan.
                  </Text>
                </Box>
                {removableCleanupRefs.length > 0 ? (
                  <Button
                    type="button"
                    variant="subtle"
                    color="gray"
                    size="compact-sm"
                    disabled={finalizePending || cleanupPreviewsPending}
                    onClick={toggleAllCleanupCandidates}
                  >
                    {allCleanupCandidatesSelected ? 'Clear cleanup selection' : 'Select cleanup candidates'}
                  </Button>
                ) : null}
              </Group>
              <ScrollArea.Autosize mah={430} type="auto" offsetScrollbars>
                <SealScanReview
                  groups={scanReviewGroups}
                  cleanupPreviews={cleanupPreviews}
                  previewsPending={cleanupPreviewsPending}
                  selectedRefs={selectedCleanupRefs}
                  disabled={finalizePending}
                  onToggle={toggleCleanupSelection}
                />
              </ScrollArea.Autosize>
            </Stack>
          ) : null}

          {cleanupReviewError ? (
            <Alert color="orange" icon={<IconAlertTriangle size={16} />} role="status">
              {cleanupReviewError}
            </Alert>
          ) : null}

          {partialReasons.length > 0 ? (
            <Alert color="orange" icon={<IconInfoCircle size={16} />}>
              <Text size="sm" fw={700}>Additional completeness notes</Text>
              <Box component="ul" pl="lg" mt={5} style={{ fontSize: 'var(--mantine-font-size-xs)' }}>
                {partialReasons.map((reason) => <li key={reason}>{reason}</li>)}
              </Box>
            </Alert>
          ) : null}

          {selectedCleanupRequests.length > 0 ? (
            <Alert color="red" variant="light" icon={<IconTrash size={16} />}>
              {formatCount(selectedCleanupRequests.length)} selected scan{' '}
              {selectedCleanupRequests.length === 1 ? 'attempt' : 'attempts'} and{' '}
              {formatCount(selectedCleanupEventCount)} received events will be permanently removed
              before the case is sealed. If any safety check has changed, THOR Lens will not perform
              the cleanup or seal the case.
            </Alert>
          ) : null}

          {actionError ? (
            <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
              {actionError}
            </Alert>
          ) : null}
          <Group justify="flex-end">
            <Button
              variant="default"
              onClick={closeFinalizeReview}
              disabled={finalizePending}
            >
              Keep receiving
            </Button>
            <Button
              color={partialReasons.length > 0 ? 'orange' : 'forensicBlue'}
              loading={finalizePending}
              disabled={!canFinalize}
              aria-describedby="network-finalize-description"
              onClick={() => void performFinalize(true)}
            >
              Keep attempts and seal
            </Button>
            {scanReviewGroups.length > 0 ? (
              <Button
                color="red"
                leftSection={<IconTrash size={14} />}
                loading={finalizePending}
                disabled={!canFinalize
                  || selectedCleanupRequests.length === 0
                  || selectedCleanupRequests.length !== selectedCleanupRefs.length}
                aria-describedby="network-finalize-description"
                onClick={() => void performFinalize(
                  cleanupFinalizeAllowsPartial,
                  selectedCleanupRequests,
                )}
              >
                Remove {formatCount(selectedCleanupRequests.length)} and seal
              </Button>
            ) : null}
          </Group>
        </Stack>
      </Modal>
    </Paper>
  );
}
