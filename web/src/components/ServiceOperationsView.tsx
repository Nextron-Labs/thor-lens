import {
  ActionIcon,
  Alert,
  Badge,
  Box,
  Group,
  Loader,
  Paper,
  Progress,
  ScrollArea,
  SimpleGrid,
  Stack,
  Table,
  Text,
  ThemeIcon,
  Title,
  Tooltip,
} from '@mantine/core';
import {
  IconActivity,
  IconAlertTriangle,
  IconCheck,
  IconDatabase,
  IconNetwork,
  IconRefresh,
  IconRobot,
  IconServer,
} from '@tabler/icons-react';
import { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import * as api from '../api/client';
import type {
  CaseMeta,
  IngestScanSummary,
  MCPInfo,
  NetworkIngestResponse,
  NetworkIngestSnapshot,
  OperationsResponse,
} from '../api/types';
import { getHostnameColor } from '../theme';
import { shareUnchangedScans } from '../utils/ingestScanSharing';

const POLL_INTERVAL_MS = 5_000;
const NUMBER_FORMAT = new Intl.NumberFormat();
// Constructing an Intl formatter costs far more than formatting with one, and
// the scans table formats a timestamp per row on every render.
const DATE_TIME_FORMAT = new Intl.DateTimeFormat(undefined, {
  dateStyle: 'medium',
  timeStyle: 'medium',
});
const TIME_FORMAT = new Intl.DateTimeFormat(undefined, { timeStyle: 'medium' });

export interface ServiceOperationsViewProps {
  meta: CaseMeta | null;
  mcpInfo?: MCPInfo;
  observedHostCount?: number;
  onRefreshServiceState?: () => Promise<void>;
}

interface StatusPresentation {
  label: string;
  color: string;
}

function finiteNumber(...values: Array<number | undefined>): number | undefined {
  return values.find((value) => value !== undefined && Number.isFinite(value));
}

function formatCount(value: number | undefined): string {
  return value === undefined ? '—' : NUMBER_FORMAT.format(value);
}

function formatBytes(value: number | undefined): string {
  if (value === undefined || !Number.isFinite(value) || value < 0) return '—';
  if (value === 0) return '0 B';
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
  const exponent = Math.min(Math.floor(Math.log(value) / Math.log(1024)), units.length - 1);
  const scaled = value / (1024 ** exponent);
  return `${scaled >= 10 || exponent === 0 ? scaled.toFixed(0) : scaled.toFixed(1)} ${units[exponent]}`;
}

function formatAbsoluteTime(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return DATE_TIME_FORMAT.format(date);
}

function formatRelativeTime(value: string | undefined): string {
  if (!value) return '—';
  const timestamp = Date.parse(value);
  if (!Number.isFinite(timestamp)) return value;
  const elapsedSeconds = Math.max(0, Math.round((Date.now() - timestamp) / 1_000));
  if (elapsedSeconds < 5) return 'just now';
  if (elapsedSeconds < 60) return `${elapsedSeconds}s ago`;
  const elapsedMinutes = Math.floor(elapsedSeconds / 60);
  if (elapsedMinutes < 60) return `${elapsedMinutes}m ago`;
  const elapsedHours = Math.floor(elapsedMinutes / 60);
  if (elapsedHours < 24) return `${elapsedHours}h ago`;
  return `${Math.floor(elapsedHours / 24)}d ago`;
}

function normalizeCaseName(value: string | undefined): string {
  return value?.trim().toLocaleLowerCase() ?? '';
}

function responseSnapshot(response: NetworkIngestResponse | null): NetworkIngestSnapshot | undefined {
  return response?.session ?? response?.snapshot;
}

function snapshotCaseName(
  response: NetworkIngestResponse | null,
  snapshot: NetworkIngestSnapshot | undefined,
): string | undefined {
  return snapshot?.case_name ?? response?.case_name;
}

function scanIsConnected(scan: IngestScanSummary): boolean {
  return scan.connected === true || (scan.active_connections ?? 0) > 0;
}

function scanIsComplete(scan: IngestScanSummary): boolean {
  return scan.state === 'complete'
    || scan.scan_state === 'complete'
    || scan.finish_observed === true
    || scan.completion_evidence === 'reported_complete'
    || scan.source_status === 'reported_complete';
}

function scanCompletion(scan: IngestScanSummary): StatusPresentation {
  if (scanIsConnected(scan)) return { color: 'blue', label: 'Receiving' };
  if (scanIsComplete(scan)) return { color: 'green', label: 'Complete' };
  if (scan.state === 'partial' || scan.scan_state === 'partial') {
    return { color: 'orange', label: 'Incomplete' };
  }
  return { color: 'gray', label: 'Not confirmed' };
}

function scanHealth(scan: IngestScanSummary): StatusPresentation {
  const coverage = scan.coverage_status ?? scan.coverage;
  if (scan.last_error_message) return { color: 'red', label: 'Error' };
  if (coverage === 'count_mismatch'
    || scan.conflicting_finish === true
    || (scan.post_completion_records ?? scan.post_finish_records ?? 0) > 0) {
    return { color: 'orange', label: 'Needs review' };
  }
  if (scanIsComplete(scan) && coverage === 'count_consistent') {
    return { color: 'green', label: 'Healthy' };
  }
  return { color: 'gray', label: 'Not reported' };
}

function scanRecords(scan: IngestScanSummary): number | undefined {
  return finiteNumber(scan.received_records, scan.records);
}

function scanRowKey(scan: IngestScanSummary, index: number): string {
  return scan.scan_ref
    || `${scan.hostname || 'unknown'}\u0000${scan.scan_id || 'unknown'}\u0000${scan.first_received_at || index}`;
}

function sortedScans(scans: IngestScanSummary[]): IngestScanSummary[] {
  return [...scans].sort((left, right) => {
    if (scanIsConnected(left) !== scanIsConnected(right)) return scanIsConnected(left) ? -1 : 1;
    const leftTime = Date.parse(left.last_received_at || left.first_received_at || '');
    const rightTime = Date.parse(right.last_received_at || right.first_received_at || '');
    const safeLeft = Number.isFinite(leftTime) ? leftTime : 0;
    const safeRight = Number.isFinite(rightTime) ? rightTime : 0;
    if (safeLeft !== safeRight) return safeRight - safeLeft;
    return scanRowKey(left, 0).localeCompare(scanRowKey(right, 0));
  });
}

function receiverPresentation(
  response: NetworkIngestResponse | null,
  snapshot: NetworkIngestSnapshot | undefined,
): StatusPresentation {
  if (!response) return { color: 'gray', label: 'Unavailable' };
  if (!response.enabled) return { color: 'gray', label: 'Off' };
  const lifecycle = snapshot?.transport_state ?? snapshot?.lifecycle;
  if (lifecycle === 'finalizing') return { color: 'blue', label: 'Finalizing' };
  if (lifecycle === 'published') return { color: 'green', label: 'Sealed' };
  if (lifecycle === 'finalization_failed') return { color: 'red', label: 'Error' };
  if ((snapshot?.active_connections ?? 0) > 0) return { color: 'blue', label: 'Receiving' };
  if (response.accepting === false) return { color: 'orange', label: 'Not accepting' };
  return { color: 'green', label: 'Listening' };
}

function mcpPresentation(info: MCPInfo | undefined): StatusPresentation {
  if (!info) return { color: 'gray', label: 'Unavailable' };
  if (!info.enabled) return { color: 'gray', label: 'Disabled' };
  if (info.available) return { color: 'green', label: 'Ready' };
  if (info.status_reason === 'activation_failed') return { color: 'red', label: 'Activation failed' };
  return { color: 'orange', label: 'Waiting' };
}

function bindingLabel(info: MCPInfo | undefined): string {
  if (info?.binding_mode === 'receiver') return 'Automatic receiver case';
  if (info?.binding_mode === 'manual') return 'Manually activated case';
  return 'Not reported';
}

function readableError(error: unknown): string {
  if (error instanceof DOMException && error.name === 'AbortError') return '';
  return error instanceof Error ? error.message : 'Unexpected response';
}

function MetricCard({
  label,
  value,
  detail,
  valueTitle,
}: {
  label: string;
  value: string;
  detail?: string;
  valueTitle?: string;
}) {
  return (
    <Paper p="sm" bg="dark.8" withBorder mih={88}>
      <Text size="xs" c="dimmed">{label}</Text>
      <Text
        size="lg"
        fw={700}
        ff="monospace"
        mt={3}
        truncate
        title={valueTitle ?? value}
      >
        {value}
      </Text>
      {detail ? <Text size="xs" c="dimmed" mt={3} lineClamp={1} title={detail}>{detail}</Text> : null}
    </Paper>
  );
}

function InlineMetric({ label, value, detail }: { label: string; value: string; detail?: string }) {
  return (
    <Box>
      <Text size="xs" c="dimmed">{label}</Text>
      <Text size="sm" fw={700} ff="monospace" mt={2}>{value}</Text>
      {detail ? <Text size="xs" c="dimmed" mt={2}>{detail}</Text> : null}
    </Box>
  );
}

function ServiceSectionHeader({
  icon,
  title,
  description,
  status,
  headingId,
}: {
  icon: React.ReactNode;
  title: string;
  description: string;
  status?: StatusPresentation;
  headingId?: string;
}) {
  return (
    <Group justify="space-between" align="flex-start" gap="md" wrap="wrap">
      <Group align="flex-start" gap="sm" wrap="nowrap">
        <ThemeIcon variant="light" color="forensicBlue" size="lg">{icon}</ThemeIcon>
        <Box>
          <Text id={headingId} fw={700}>{title}</Text>
          <Text size="xs" c="dimmed" mt={2}>{description}</Text>
        </Box>
      </Group>
      {status ? <Badge variant="light" color={status.color}>{status.label}</Badge> : null}
    </Group>
  );
}

function StorageVolumeCard({ operations }: { operations: OperationsResponse | null }) {
  const volume = operations?.storage_volume;
  const available = volume
    ? finiteNumber(volume.available_bytes, volume.free_bytes)
    : undefined;
  const total = volume?.total_bytes;
  const usedPercent = total && available !== undefined
    ? Math.max(0, Math.min(100, ((total - available) / total) * 100))
    : undefined;
  const progressColor = usedPercent === undefined
    ? 'gray'
    : usedPercent >= 90
      ? 'red'
      : usedPercent >= 75
        ? 'orange'
        : 'forensicBlue';

  return (
    <Paper component="section" p="md" bg="dark.7" withBorder aria-labelledby="storage-volume-heading">
      <Stack gap="md">
        <ServiceSectionHeader
          icon={<IconServer size={18} />}
          title="Storage volume"
          description="Capacity of the volume that contains this case."
          headingId="storage-volume-heading"
        />
        {!volume || total === undefined || available === undefined ? (
          <Text size="sm" c="dimmed">
            Volume capacity is not reported by this host.
          </Text>
        ) : (
          <>
            <SimpleGrid cols={{ base: 2, sm: 3 }} spacing="sm">
              <InlineMetric label="Available to THOR Lens" value={formatBytes(available)} />
              <InlineMetric label="Volume size" value={formatBytes(total)} />
              <InlineMetric
                label="Filesystem free"
                value={formatBytes(volume.free_bytes)}
                detail={volume.free_bytes !== available ? 'Includes space reserved by the filesystem' : undefined}
              />
            </SimpleGrid>
            {usedPercent !== undefined ? (
              <Box>
                <Group justify="space-between" gap="sm" mb={5}>
                  <Text size="xs" c="dimmed">Volume used</Text>
                  <Text size="xs" fw={700} ff="monospace">{usedPercent.toFixed(1)}%</Text>
                </Group>
                <Progress
                  value={usedPercent}
                  color={progressColor}
                  size="sm"
                  aria-label={`${usedPercent.toFixed(1)} percent of the case storage volume is used`}
                />
              </Box>
            ) : null}
          </>
        )}
      </Stack>
    </Paper>
  );
}

const ScanRow = memo(function ScanRow({
  scan,
  lastReceivedLabel,
}: {
  scan: IngestScanSummary;
  lastReceivedLabel: string;
}) {
  const hostname = scan.hostname?.trim() || 'Unknown host';
  const completion = scanCompletion(scan);
  const health = scanHealth(scan);
  const healthDetail = scan.last_error_message || scan.coverage_reason;
  return (
    <Table.Tr>
      <Table.Td>
        <Group gap={7} wrap="nowrap">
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
          <Text size="xs" fw={700} ff="monospace" truncate title={hostname}>{hostname}</Text>
        </Group>
      </Table.Td>
      <Table.Td>
        <Text size="xs" ff="monospace" truncate title={scan.scan_id || 'Not identified'}>
          {scan.scan_id || 'Not identified'}
        </Text>
      </Table.Td>
      <Table.Td ta="right">
        <Text size="xs" fw={700} ff="monospace">{formatCount(scanRecords(scan))}</Text>
      </Table.Td>
      <Table.Td>
        <Group gap={5} wrap="wrap">
          <Badge size="xs" variant="light" color={completion.color}>{completion.label}</Badge>
          <Tooltip
            label={healthDetail || health.label}
            disabled={!healthDetail}
            multiline
            maw={380}
            withArrow
          >
            <Badge
              size="xs"
              variant="outline"
              color={health.color}
              aria-label={healthDetail ? `${health.label}: ${healthDetail}` : health.label}
            >
              {health.label}
            </Badge>
          </Tooltip>
        </Group>
      </Table.Td>
      <Table.Td>
        {scan.last_received_at ? (
          <Tooltip label={formatAbsoluteTime(scan.last_received_at)} withArrow>
            <Text
              component="time"
              dateTime={scan.last_received_at}
              size="xs"
              ff="monospace"
              style={{ whiteSpace: 'nowrap' }}
            >
              {lastReceivedLabel}
            </Text>
          </Tooltip>
        ) : <Text size="xs" c="dimmed">—</Text>}
      </Table.Td>
    </Table.Tr>
  );
});

function sameLabels(left: string[], right: string[]): boolean {
  return left.length === right.length && left.every((label, index) => label === right[index]);
}

// Mantine hands every Table.Tr and Table.Td a new context value whenever the
// Table renders, which re-renders all rows. Render the table only when a scan
// or a displayed relative time changed.
const ScanRowsTable = memo(function ScanRowsTable({
  scans,
  lastReceivedLabels,
}: {
  scans: IngestScanSummary[];
  lastReceivedLabels: string[];
}) {
  return (
    <Table striped highlightOnHover verticalSpacing="sm" horizontalSpacing="md" miw={760}>
      <Table.Thead>
        <Table.Tr>
          <Table.Th>Host</Table.Th>
          <Table.Th>Scan ID</Table.Th>
          <Table.Th ta="right">Records</Table.Th>
          <Table.Th>Completion / health</Table.Th>
          <Table.Th>Last received</Table.Th>
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {scans.map((scan, index) => (
          <ScanRow
            key={scanRowKey(scan, index)}
            scan={scan}
            lastReceivedLabel={lastReceivedLabels[index]}
          />
        ))}
      </Table.Tbody>
    </Table>
  );
}, (previous, next) => previous.scans === next.scans
  && sameLabels(previous.lastReceivedLabels, next.lastReceivedLabels));

function ReceivedScansTable({ scans }: { scans: IngestScanSummary[] }) {
  const orderedScans = useMemo(() => sortedScans(scans), [scans]);
  // Relative times move with the clock rather than with the data, so they are
  // recomputed on every render and passed down as plain strings.
  const lastReceivedLabels = orderedScans.map((scan) => formatRelativeTime(scan.last_received_at));

  return (
    <Paper component="section" bg="dark.7" withBorder style={{ overflow: 'hidden' }} aria-labelledby="operations-scans-heading">
      <Group justify="space-between" gap="sm" px="md" py="sm" wrap="wrap">
        <Box>
          <Text id="operations-scans-heading" fw={700}>Scans in this case</Text>
          <Text size="xs" c="dimmed">Receiver progress by source host and THOR scan.</Text>
        </Box>
        <Badge color="gray" variant="light">
          {formatCount(scans.length)} {scans.length === 1 ? 'scan' : 'scans'}
        </Badge>
      </Group>
      {orderedScans.length === 0 ? (
        <Box px="md" py="xl" ta="center" style={{ borderTop: '1px solid var(--mantine-color-dark-5)' }}>
          <Text size="sm" fw={600}>No identified scan yet</Text>
          <Text size="xs" c="dimmed" mt={3}>Rows appear after hostname and scan metadata arrive.</Text>
        </Box>
      ) : (
        <ScrollArea.Autosize mah={440} type="auto" offsetScrollbars aria-label="Received scans in the active case">
          <ScanRowsTable scans={orderedScans} lastReceivedLabels={lastReceivedLabels} />
        </ScrollArea.Autosize>
      )}
    </Paper>
  );
}

export function ServiceOperationsView({
  meta,
  mcpInfo,
  observedHostCount,
  onRefreshServiceState,
}: ServiceOperationsViewProps) {
  const [operations, setOperations] = useState<OperationsResponse | null>(null);
  const [ingestResponse, setIngestResponse] = useState<NetworkIngestResponse | null>(null);
  const [initialLoading, setInitialLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [refreshError, setRefreshError] = useState<string | null>(null);
  const [lastRefreshAt, setLastRefreshAt] = useState<Date | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const requestIDRef = useRef(0);

  const loadDashboard = useCallback(async (
    initial = false,
    refreshServiceState = false,
  ) => {
    const requestID = requestIDRef.current + 1;
    requestIDRef.current = requestID;
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;
    if (initial) setInitialLoading(true);
    else setRefreshing(true);

    const [operationsResult, ingestResult, serviceStateResult] = await Promise.allSettled([
      api.getOperations(controller.signal),
      api.getNetworkIngest(controller.signal),
      refreshServiceState && onRefreshServiceState
        ? onRefreshServiceState()
        : Promise.resolve(),
    ]);

    if (controller.signal.aborted || requestID !== requestIDRef.current) return;

    const errors: string[] = [];
    if (operationsResult.status === 'fulfilled') {
      setOperations(operationsResult.value);
    } else {
      const detail = readableError(operationsResult.reason);
      if (detail) errors.push(`Case capacity: ${detail}`);
    }
    if (ingestResult.status === 'fulfilled') {
      const fetchedResponse = ingestResult.value;
      setIngestResponse((previous) => shareUnchangedScans(previous, fetchedResponse));
    } else {
      const detail = readableError(ingestResult.reason);
      if (detail) errors.push(`Receiver status: ${detail}`);
    }
    if (serviceStateResult.status === 'rejected') {
      const detail = readableError(serviceStateResult.reason);
      if (detail) errors.push(`MCP and worker status: ${detail}`);
    }

    setRefreshError(errors.length > 0 ? errors.join(' · ') : null);
    setLastRefreshAt(new Date());
    setInitialLoading(false);
    setRefreshing(false);
  }, [onRefreshServiceState]);

  useEffect(() => {
    let stopped = false;
    let timer: number | undefined;

    const schedule = () => {
      if (stopped || document.visibilityState !== 'visible') return;
      timer = window.setTimeout(() => void poll(false), POLL_INTERVAL_MS);
    };
    const poll = async (initial: boolean) => {
      if (stopped || document.visibilityState !== 'visible') return;
      await loadDashboard(initial, false);
      schedule();
    };
    const handleVisibilityChange = () => {
      if (timer !== undefined) window.clearTimeout(timer);
      if (document.visibilityState === 'visible') {
        void poll(false);
      } else {
        abortRef.current?.abort();
      }
    };

    void poll(true);
    document.addEventListener('visibilitychange', handleVisibilityChange);
    return () => {
      stopped = true;
      if (timer !== undefined) window.clearTimeout(timer);
      document.removeEventListener('visibilitychange', handleVisibilityChange);
      abortRef.current?.abort();
    };
  }, [loadDashboard, meta?.case_name]);

  const operationCaseMatches = operations
    && normalizeCaseName(operations.case_name) === normalizeCaseName(meta?.case_name);
  const currentOperations = operationCaseMatches ? operations : null;
  const snapshot = responseSnapshot(ingestResponse);
  const receiverCase = snapshotCaseName(ingestResponse, snapshot);
  const receiverMatchesActiveCase = Boolean(
    receiverCase
    && normalizeCaseName(receiverCase) === normalizeCaseName(meta?.case_name),
  );
  const historicalIngestion = meta?.ingestion?.network_received ? meta.ingestion : undefined;
  const caseReceiverSnapshot = receiverMatchesActiveCase ? snapshot : undefined;
  const receiverHasCaseData = Boolean(caseReceiverSnapshot || historicalIngestion);
  const caseScans = useMemo(
    () => caseReceiverSnapshot?.scans ?? historicalIngestion?.scans ?? [],
    [caseReceiverSnapshot?.scans, historicalIngestion?.scans],
  );
  const caseHostnames = new Set([
    ...(meta?.hostnames ?? []),
    ...(caseReceiverSnapshot?.hostnames ?? []),
    ...(caseReceiverSnapshot?.sources ?? []).map((source) => source.hostname ?? ''),
    ...caseScans.map((scan) => scan.hostname ?? ''),
  ]
    .map((hostname) => hostname.trim().toLowerCase())
    .filter((hostname) => hostname && hostname !== '(unknown)'));
  const scanCount = finiteNumber(
    caseReceiverSnapshot?.observed_scan_count,
    caseReceiverSnapshot?.identified_scans,
    historicalIngestion?.identified_scans,
    receiverHasCaseData ? caseScans.length : undefined,
  );
  const sourceRecords = finiteNumber(meta?.source_records, meta?.input_lines);
  const timelinePoints = meta
    ? finiteNumber(
      meta.timeline_timed_rows,
      Math.max(0, meta.timeline_rows - (meta.untimed_rows ?? 0)),
    )
    : undefined;
  const fallbackHostCount = Math.max(caseHostnames.size, observedHostCount ?? 0);
  const isNetworkCase = receiverHasCaseData;
  const hostCount = isNetworkCase
    ? Math.max(currentOperations?.observed_host_count ?? 0, fallbackHostCount)
    : currentOperations?.observed_host_count ?? (fallbackHostCount > 0 ? fallbackHostCount : undefined);
  const displayedHostCount = isNetworkCase || (hostCount ?? 0) > 0 ? hostCount : undefined;
  const fileHostDetail = currentOperations?.host_count_basis === 'audit_environment'
    ? 'Inferred from imported system evidence'
    : displayedHostCount !== undefined
      ? 'Reported in imported log metadata'
      : initialLoading
        ? 'Determining host identity…'
        : currentOperations
          ? 'No reliable host identity found in the imported data'
          : 'Host identity unavailable';
  const receiverStatus = receiverPresentation(ingestResponse, snapshot);
  const mcpStatus = mcpPresentation(mcpInfo);
  const historicalReceiverMetrics = snapshot ? undefined : historicalIngestion;
  const receiverRecords = finiteNumber(
    snapshot?.records_accepted,
    snapshot?.records_received,
    snapshot?.records,
    historicalReceiverMetrics?.accepted_records,
    historicalReceiverMetrics?.received_records,
    historicalReceiverMetrics?.records,
  );
  const receiverBytes = finiteNumber(
    snapshot?.bytes_received,
    snapshot?.bytes,
    historicalReceiverMetrics?.bytes,
  );
  const activeConnections = snapshot?.active_connections
    ?? (historicalIngestion || ingestResponse ? 0 : undefined);
  const transportErrors = snapshot?.transport_errors ?? historicalReceiverMetrics?.transport_errors ?? 0;
  const deniedConnections = snapshot?.denied_connections ?? historicalReceiverMetrics?.denied_connections ?? 0;
  const rejectedRecords = finiteNumber(
    snapshot?.records_rejected,
    snapshot?.rejected,
    historicalReceiverMetrics?.rejected_records,
    historicalReceiverMetrics?.rejected,
  ) ?? 0;
  const receiverErrors = transportErrors + deniedConnections + rejectedRecords;
  const receiverErrorDetail = [
    transportErrors > 0 ? `${formatCount(transportErrors)} transport` : '',
    deniedConnections > 0 ? `${formatCount(deniedConnections)} denied` : '',
    rejectedRecords > 0 ? `${formatCount(rejectedRecords)} rejected records` : '',
  ].filter(Boolean).join(' · ');
  const lastReceivedAt = snapshot?.last_received_at ?? historicalReceiverMetrics?.last_received_at;
  const storageGrowth = currentOperations && currentOperations.input_bytes > 0
    ? currentOperations.case_storage_bytes / currentOperations.input_bytes
    : undefined;
  const measuredAt = currentOperations?.measured_at;
  const refreshTime = measuredAt
    ? formatAbsoluteTime(measuredAt)
    : lastRefreshAt
      ? TIME_FORMAT.format(lastRefreshAt)
      : undefined;

  return (
    <Box
      component="main"
      style={{ flex: 1, minHeight: 0, overflow: 'auto' }}
      aria-labelledby="service-operations-title"
    >
      <Stack gap="md" p={{ base: 'sm', md: 'lg' }} maw={1480} mx="auto">
        <Group justify="space-between" align="flex-start" gap="md" wrap="wrap">
          <Group align="flex-start" gap="sm" wrap="nowrap">
            <ThemeIcon color="forensicBlue" variant="light" size={42}>
              <IconActivity size={23} />
            </ThemeIcon>
            <Box style={{ minWidth: 0 }}>
              <Group gap="xs" wrap="wrap">
                <Title id="service-operations-title" order={2}>Operations</Title>
                <Badge color={meta ? 'green' : 'gray'} variant="light" leftSection={meta ? <IconCheck size={11} /> : undefined}>
                  {meta ? 'Active' : 'No active case'}
                </Badge>
              </Group>
              <Text size="sm" c="dimmed" mt={3}>
                {meta
                  ? <>Operational health and capacity for <Text component="span" inherit fw={700}>{meta.case_name}</Text>.</>
                  : 'Operational status is available after a service case is activated.'}
              </Text>
            </Box>
          </Group>
          <Group gap="xs" wrap="nowrap">
            {refreshTime ? <Text size="xs" c="dimmed">Storage measured {refreshTime}</Text> : null}
            <Tooltip label="Refresh operations status" withArrow>
              <ActionIcon
                variant="light"
                color="gray"
                loading={refreshing}
                disabled={initialLoading}
                onClick={() => void loadDashboard(false, true)}
                aria-label="Refresh operations status"
              >
                <IconRefresh size={16} />
              </ActionIcon>
            </Tooltip>
          </Group>
        </Group>

        {refreshError ? (
          <Group gap="xs" role="alert" wrap="wrap">
            <IconAlertTriangle size={15} color="var(--mantine-color-orange-4)" />
            <Text size="xs" c="orange.3">Some live metrics could not be refreshed: {refreshError}</Text>
            <ActionIcon
              size="sm"
              variant="subtle"
              color="orange"
              loading={refreshing}
              onClick={() => void loadDashboard(false, true)}
              aria-label="Retry loading operations metrics"
            >
              <IconRefresh size={14} />
            </ActionIcon>
          </Group>
        ) : null}

        {!meta ? (
          <Alert color="gray" variant="light" icon={initialLoading ? <Loader size={16} /> : <IconDatabase size={17} />}>
            {initialLoading ? 'Loading active case status…' : 'No active case metadata is available.'}
          </Alert>
        ) : (
          <>
            <SimpleGrid cols={{ base: 2, sm: 4 }} spacing="sm" aria-label="Active case summary">
              <MetricCard
                label="Case storage"
                value={formatBytes(currentOperations?.case_storage_bytes)}
                detail={currentOperations
                  ? `Source input ${formatBytes(currentOperations.input_bytes)}${storageGrowth !== undefined ? ` · ${storageGrowth.toFixed(1)}× on disk` : ''}`
                  : initialLoading ? 'Measuring case files…' : 'Capacity unavailable'}
              />
              <MetricCard label="Source records" value={formatCount(sourceRecords)} />
              <MetricCard label="Timeline points" value={formatCount(timelinePoints)} />
              <MetricCard
                label={isNetworkCase ? 'Hosts / scans' : 'Hosts'}
                value={isNetworkCase
                  ? `${formatCount(displayedHostCount)} / ${formatCount(scanCount)}`
                  : formatCount(displayedHostCount)}
                detail={isNetworkCase ? 'Observed hosts / receiver scans' : fileHostDetail}
              />
            </SimpleGrid>

            <SimpleGrid cols={{ base: 1, lg: 2 }} spacing="md">
              <StorageVolumeCard operations={currentOperations} />

              <Paper component="section" p="md" bg="dark.7" withBorder aria-labelledby="mcp-operations-heading">
                <Stack gap="md">
                  <ServiceSectionHeader
                    icon={<IconRobot size={18} />}
                    title="MCP & AI workers"
                    description="Access to the active service case from connected AI clients."
                    status={mcpStatus}
                    headingId="mcp-operations-heading"
                  />
                  <SimpleGrid cols={{ base: 2, sm: 3 }} spacing="sm">
                    <InlineMetric
                      label="Binding"
                      value={bindingLabel(mcpInfo)}
                      detail={mcpInfo?.active_case || 'No MCP data source'}
                    />
                    <InlineMetric label="Active MCP requests" value={formatCount(mcpInfo?.active_requests)} />
                    <InlineMetric label="Running AI workers" value={formatCount(mcpInfo?.active_agent_runs)} />
                  </SimpleGrid>
                </Stack>
              </Paper>
            </SimpleGrid>

            <Paper component="section" p="md" bg="dark.7" withBorder aria-labelledby="receiver-operations-heading">
              <Stack gap="md">
                <ServiceSectionHeader
                  icon={<IconNetwork size={18} />}
                  title="Network receiver"
                  description={receiverCase
                    ? receiverMatchesActiveCase
                      ? `This case is the receiver destination · ${receiverCase}`
                      : `Service receiver destination · ${receiverCase} (not this active case)`
                    : historicalIngestion
                      ? 'Historical receiver data for this case; no receiver destination is currently configured.'
                      : 'No receiver destination is currently reported.'}
                  status={receiverStatus}
                  headingId="receiver-operations-heading"
                />
                <SimpleGrid cols={{ base: 2, sm: 3, lg: 5 }} spacing="sm">
                  <InlineMetric label="Active connections" value={formatCount(activeConnections)} />
                  <InlineMetric label="Records received" value={formatCount(receiverRecords)} />
                  <InlineMetric label="Data received" value={formatBytes(receiverBytes)} />
                  <InlineMetric
                    label="Last input"
                    value={formatRelativeTime(lastReceivedAt)}
                    detail={lastReceivedAt ? formatAbsoluteTime(lastReceivedAt) : undefined}
                  />
                  <InlineMetric
                    label="Errors"
                    value={ingestResponse || historicalReceiverMetrics ? formatCount(receiverErrors) : '—'}
                    detail={receiverErrorDetail || snapshot?.finalization_error || snapshot?.error}
                  />
                </SimpleGrid>
              </Stack>
            </Paper>

            {receiverHasCaseData ? <ReceivedScansTable scans={caseScans} /> : null}
          </>
        )}
      </Stack>
    </Box>
  );
}
