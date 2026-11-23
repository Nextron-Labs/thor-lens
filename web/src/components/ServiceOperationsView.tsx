import {
  ActionIcon,
  Alert,
  Badge,
  Box,
  Button,
  Divider,
  Group,
  Loader,
  Progress,
  SimpleGrid,
  Stack,
  Tabs,
  Text,
  Title,
  Tooltip,
  VisuallyHidden,
} from '@mantine/core';
import {
  IconAlertTriangle,
  IconDatabase,
  IconLayoutDashboard,
  IconListDetails,
  IconNetwork,
  IconPlugConnected,
  IconRefresh,
  IconRobot,
  IconSend,
  IconServer,
  IconTopologyStar3,
} from '@tabler/icons-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import * as api from '../api/client';
import { usePolling } from '../hooks/usePolling';
import type {
  CaseMeta,
  MCPInfo,
  NetworkIngestResponse,
  NetworkIngestSnapshot,
  OperationsResponse,
} from '../api/types';
import { timelinePointCount } from '../utils/caseCoverage';
import {
  formatAbsoluteTime,
  formatBytes,
  formatCount,
  formatRelativeTime,
} from '../utils/format';
import { shareUnchangedScans } from '../utils/ingestScanSharing';
import { receiverAccess, receiverPresentation } from '../utils/ingestView';
import { displayTransport, mcpConnection } from '../utils/mcpEndpoint';
import { mcpBindingLabel, mcpStatus } from '../utils/mcpStatus';
import { DEFAULT_OPERATIONS_TAB, type OperationsTab } from '../utils/operationsTabs';
import { useOperatingMode } from '../utils/operatingModeContext';
import { ConnectAIPanel } from './ConnectAIPanel';
import { ConnectionCard } from './ConnectionCard';
import { Disclosure } from './Disclosure';
import { Metric } from './Metric';
import { StateDot } from './WindowFrame';
import { NetworkIngestPanel } from './NetworkIngestPanel';
import { useReceivedLogs } from '../hooks/useReceivedLogs';
import { ReceivedScansTable } from './ReceivedScansTable';
import { ReceiverLiveView } from './ReceiverLiveView';
import { tourAnchor } from '../tour/tours';

const POLL_INTERVAL_MS = 5_000;
// The live view measures rates between two readings, so it reads more often.
const LIVE_POLL_INTERVAL_MS = 2_500;
// The scans of a case that no receiver writes to any more: when each ran,
// what it sent, its completion and health, and its log.
const CASE_SCAN_COLUMNS = [
  { kind: 'expand', width: 36 },
  { kind: 'host' },
  { kind: 'scanId' },
  { kind: 'scanStarted' },
  { kind: 'lastReceivedAgo' },
  { kind: 'runtime' },
  { kind: 'module' },
  { kind: 'records' },
  { kind: 'size' },
  { kind: 'completionHealth' },
  { kind: 'download', width: 48 },
] as const;
// The overview's scans: which hosts send, when each scan started and last
// sent, how long it ran, where a running scan is and how much it sent.
const OVERVIEW_SCAN_COLUMNS = [
  { kind: 'expand', width: 36 },
  { kind: 'hostAndScanId' },
  { kind: 'scanStarted' },
  { kind: 'lastReceivedAgo' },
  { kind: 'runtime' },
  { kind: 'module' },
  { kind: 'records' },
  { kind: 'size' },
  { kind: 'status' },
  { kind: 'download', width: 48 },
] as const;

export interface ServiceOperationsViewProps {
  meta: CaseMeta | null;
  mcpInfo?: MCPInfo;
  observedHostCount?: number;
  onRefreshServiceState?: () => Promise<void>;
  // Shows the Timeline: the receiver controls' Return to analysis.
  onShowTimeline?: () => void;
  // The open section and what opens another. The address keeps it; without
  // both the view keeps the section itself.
  tab?: OperationsTab;
  onTabChange?: (tab: OperationsTab) => void;
}

// The open case's figures follow from the case's own refresh and this view's
// poll, so the receiver controls have no case list to refresh.
function ignoreCasesChanged() {}

interface StatusPresentation {
  label: string;
  color: string;
}

function finiteNumber(...values: Array<number | undefined>): number | undefined {
  return values.find((value) => value !== undefined && Number.isFinite(value));
}

function normalizeCaseName(value: string | undefined): string {
  return value?.trim().toLocaleLowerCase() ?? '';
}

function snapshotCaseName(
  response: NetworkIngestResponse | null,
  snapshot: NetworkIngestSnapshot | undefined,
): string | undefined {
  return snapshot?.case_name ?? response?.case_name;
}

function readableError(error: unknown): string {
  if (error instanceof DOMException && error.name === 'AbortError') return '';
  return error instanceof Error ? error.message : 'Unexpected response';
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
      <Box>
        <Group gap={8} wrap="nowrap">
          <Box c="dark.2" style={{ display: 'flex' }} aria-hidden="true">{icon}</Box>
          <Text id={headingId} fw={600}>{title}</Text>
        </Group>
        <Text size="xs" c="dimmed" mt={2}>{description}</Text>
      </Box>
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
    <Box component="section" aria-labelledby="storage-volume-heading">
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
            {usedPercent !== undefined ? (
              <Box>
                <Group justify="space-between" gap="sm" mb={5}>
                  <Text size="sm">
                    <Text span inherit fw={650}>{formatBytes(available)}</Text> available of {formatBytes(total)}
                  </Text>
                  <Text size="xs" fw={700} c="dimmed">{usedPercent.toFixed(1)}% used</Text>
                </Group>
                <Progress
                  value={usedPercent}
                  color={progressColor}
                  size="sm"
                  aria-label={`${usedPercent.toFixed(1)} percent of the case storage volume is used`}
                />
              </Box>
            ) : null}
            <Disclosure label="Details">
              <SimpleGrid cols={{ base: 2, sm: 3 }} spacing="sm">
                <Metric framed={false} size="sm" label="Available to THOR Lens" value={formatBytes(available)} />
                <Metric framed={false} size="sm" label="Volume size" value={formatBytes(total)} />
                <Metric
                  framed={false}
                  size="sm"
                  label="Filesystem free"
                  value={formatBytes(volume.free_bytes)}
                  detail={volume.free_bytes !== available ? 'Includes space reserved by the filesystem' : undefined}
                />
              </SimpleGrid>
            </Disclosure>
          </>
        )}
      </Stack>
    </Box>
  );
}

export function ServiceOperationsView({
  meta,
  mcpInfo,
  observedHostCount,
  onRefreshServiceState,
  onShowTimeline,
  tab,
  onTabChange,
}: ServiceOperationsViewProps) {
  const mode = useOperatingMode();
  const [ownTab, setOwnTab] = useState<OperationsTab>(DEFAULT_OPERATIONS_TAB);
  const requestedTab = tab ?? ownTab;
  const selectTab = useCallback((next: OperationsTab) => {
    setOwnTab(next);
    onTabChange?.(next);
  }, [onTabChange]);
  const [operations, setOperations] = useState<OperationsResponse | null>(null);
  const [ingestResponse, setIngestResponse] = useState<NetworkIngestResponse | null>(null);
  const [initialLoading, setInitialLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [refreshError, setRefreshError] = useState<string | null>(null);
  const [lastRefreshAt, setLastRefreshAt] = useState<Date | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const requestIDRef = useRef(0);

  // Loads the dashboard. The poll passes its signal, so that stopping the
  // poll aborts the load. Resolves to false when neither the case capacity
  // nor the receiver status loaded, so that the poll backs off.
  const loadDashboard = useCallback(async (
    initial = false,
    refreshServiceState = false,
    signal?: AbortSignal,
  ) => {
    const requestID = requestIDRef.current + 1;
    requestIDRef.current = requestID;
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;
    signal?.addEventListener('abort', () => controller.abort(), { once: true });
    if (initial) setInitialLoading(true);
    else setRefreshing(true);

    const [operationsResult, ingestResult, serviceStateResult] = await Promise.allSettled([
      api.getOperations(controller.signal),
      api.getNetworkIngest(controller.signal),
      refreshServiceState && onRefreshServiceState
        ? onRefreshServiceState()
        : Promise.resolve(),
    ]);

    // An aborted or replaced load did not fail.
    if (controller.signal.aborted || requestID !== requestIDRef.current) return true;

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
    return operationsResult.status === 'fulfilled' || ingestResult.status === 'fulfilled';
  }, [onRefreshServiceState]);

  // The first poll for a case, again once its metadata arrives, is its
  // initial load.
  const caseName = meta?.case_name ?? '';
  const polledCaseRef = useRef<string | null>(null);
  const pollDashboard = useCallback((signal: AbortSignal) => {
    const initial = polledCaseRef.current !== caseName;
    polledCaseRef.current = caseName;
    return loadDashboard(initial, false, signal);
  }, [caseName, loadDashboard]);
  usePolling(pollDashboard, { baseMs: requestedTab === 'live' ? LIVE_POLL_INTERVAL_MS : POLL_INTERVAL_MS });

  // Leaving the view aborts a manual refresh that is still loading.
  useEffect(() => () => abortRef.current?.abort(), []);

  const showTimeline = useCallback(async () => onShowTimeline?.(), [onShowTimeline]);

  const operationCaseMatches = operations
    && normalizeCaseName(operations.case_name) === normalizeCaseName(meta?.case_name);
  const currentOperations = operationCaseMatches ? operations : null;
  const snapshot = ingestResponse?.session;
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
  const caseSources = caseReceiverSnapshot?.sources ?? historicalIngestion?.sources;
  const receivedLogs = useReceivedLogs(receiverHasCaseData ? meta?.case_name : undefined, caseScans.length);
  const caseHostnames = new Set([
    ...(meta?.hostnames ?? []),
    ...(caseReceiverSnapshot?.sources ?? []).map((source) => source.hostname ?? ''),
    ...caseScans.map((scan) => scan.hostname ?? ''),
  ]
    .map((hostname) => hostname.trim().toLowerCase())
    .filter((hostname) => hostname && hostname !== '(unknown)'));
  const scanCount = finiteNumber(
    caseReceiverSnapshot?.identified_scans,
    historicalIngestion?.identified_scans,
    receiverHasCaseData ? caseScans.length : undefined,
  );
  const sourceRecords = finiteNumber(meta?.source_records, meta?.input_lines);
  const timelinePoints = meta ? timelinePointCount(meta) : undefined;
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
  const mcpPresentation = mcpStatus(mcpInfo, meta?.case_name);
  const historicalReceiverMetrics = snapshot ? undefined : historicalIngestion;
  const receiverRecords = finiteNumber(snapshot?.records, historicalReceiverMetrics?.records);
  const receiverBytes = finiteNumber(snapshot?.bytes, historicalReceiverMetrics?.bytes);
  const activeConnections = snapshot?.active_connections
    ?? (historicalIngestion || ingestResponse ? 0 : undefined);
  const transportErrors = snapshot?.transport_errors ?? historicalReceiverMetrics?.transport_errors ?? 0;
  const deniedConnections = snapshot?.denied_connections ?? historicalReceiverMetrics?.denied_connections ?? 0;
  const rejectedRecords = finiteNumber(snapshot?.rejected, historicalReceiverMetrics?.rejected) ?? 0;
  const receiverErrors = transportErrors + deniedConnections + rejectedRecords;
  const receiverErrorDetail = [
    transportErrors > 0 ? `${formatCount(transportErrors)} transport` : '',
    deniedConnections > 0 ? `${formatCount(deniedConnections)} denied` : '',
    rejectedRecords > 0 ? `${formatCount(rejectedRecords)} rejected records` : '',
  ].filter(Boolean).join(' · ');
  const lastReceivedAt = snapshot?.last_received_at ?? historicalReceiverMetrics?.last_received_at;
  // The address is one to send to only while the receiver takes scans.
  const access = ingestResponse?.enabled ? receiverAccess(ingestResponse) : undefined;
  const receiverStopped = snapshot?.lifecycle === 'published';
  const receiverAddress = receiverStopped ? undefined : access?.address;
  const receiverUnavailable = !ingestResponse
    ? 'The receiver status is not available.'
    : !ingestResponse.enabled
      ? (
        <>
          The network receiver is off. Start THOR Lens with{' '}
          <Text component="code" inherit>--ingest-listen &lt;address&gt;:9443</Text> to receive scans.
        </>
      )
      : receiverStopped
        ? 'The receiver is stopped and its case is sealed. Restart THOR Lens to receive scans again.'
        : 'The receiver reports no address.';
  const receiverDescription = receiverMatchesActiveCase
    ? 'Scans sent to this service are added to this case.'
    : receiverCase
      ? `Service receiver destination · ${receiverCase} (not this case)`
      : historicalIngestion
        ? 'Historical receiver data for this case; no receiver destination is currently configured.'
        : 'No receiver destination is currently reported.';
  const receiverActivity = receiverRecords !== undefined && receiverRecords > 0
    ? `${formatCount(receiverRecords)} records received${lastReceivedAt ? ` · last input ${formatRelativeTime(lastReceivedAt)}` : ''}`
    : receiverAddress && receiverMatchesActiveCase
      ? 'Nothing received yet.'
      : '';
  const receiverNotes = [
    receiverMatchesActiveCase ? receiverActivity : receiverDescription,
    !receiverMatchesActiveCase && receiverCase && !receiverStopped
      ? `The receiver's controls (seal, scan deletion, sender instructions) are in Operations while ${receiverCase} is open, and on the start page's Network receiver tab while no case is open.`
      : '',
  ];
  const mcp = mcpConnection(mcpInfo);
  // A workstation works on imported files: it has no receiver to connect to.
  // A case that was received earlier still shows what the receiver recorded.
  const showReceiverCard = mode === 'service' || ingestResponse?.enabled === true || receiverHasCaseData;
  const storageGrowth = currentOperations && currentOperations.input_bytes > 0
    ? currentOperations.case_storage_bytes / currentOperations.input_bytes
    : undefined;
  const measuredAt = currentOperations?.measured_at;
  // A case without receiver data has no scans to list, and only the case the
  // receiver writes to has senders to set up. An address that names such a
  // section shows the overview.
  const showScansTab = receiverMatchesActiveCase || receiverHasCaseData;
  const shownTab: OperationsTab = ((requestedTab === 'scans' || requestedTab === 'live') && !showScansTab)
    || (requestedTab === 'senders' && !receiverMatchesActiveCase)
    ? DEFAULT_OPERATIONS_TAB
    : requestedTab;
  const refreshTime = measuredAt
    ? formatAbsoluteTime(measuredAt)
    : lastRefreshAt
      ? formatAbsoluteTime(lastRefreshAt.toISOString())
      : undefined;

  // The sections of the view are the rows of its sidebar, as the tasks of
  // the start page are. A row names its section and, where the section has
  // a state or a count, shows it behind the name.
  const section = (
    value: OperationsTab,
    icon: React.ReactNode,
    label: string,
    trail?: React.ReactNode,
  ) => (
    <Tabs.Tab value={value} leftSection={<span className="lens-source-icon">{icon}</span>}>
      <span className="lens-source-label">
        <span>{label}</span>
        {trail !== undefined ? <span className="lens-source-trail">{trail}</span> : null}
      </span>
    </Tabs.Tab>
  );

  return (
    <Tabs
      className="lens-body"
      classNames={{ list: 'lens-source-list', tab: 'lens-source-item' }}
      styles={{ tab: { fontWeight: 'inherit' } }}
      orientation="vertical"
      unstyled
      value={shownTab}
      onChange={(value) => { if (value) selectTab(value as OperationsTab); }}
      keepMounted={false}
    >
      {meta ? (
        <nav className="lens-sidebar" aria-label="Operations">
          <Tabs.List aria-label="Operations sections" {...tourAnchor('operations-sections')}>
            {section('overview', <IconLayoutDashboard size={15} />, 'Overview')}
            {showScansTab
              ? section('live', <IconTopologyStar3 size={15} />, 'Live view')
              : null}
            {showScansTab
              ? section(
                'scans',
                <IconListDetails size={15} />,
                'Received scans',
                scanCount !== undefined ? formatCount(scanCount) : undefined,
              )
              : null}
            {receiverMatchesActiveCase
              ? section('senders', <IconSend size={15} />, 'Send scans')
              : null}
            {section(
              'connect',
              <IconRobot size={15} />,
              'Connect AI',
              <><VisuallyHidden>{mcpPresentation.label}</VisuallyHidden><StateDot color={mcpPresentation.color} /></>,
            )}
          </Tabs.List>
        </nav>
      ) : null}

      <div className="lens-content">
        <Stack gap="lg" className="lens-pane lens-pane--wide">
          <Group justify="space-between" align="flex-start" gap="md" wrap="wrap">
            <Box style={{ minWidth: 0 }}>
              <Group gap="sm" wrap="wrap">
                <Title id="service-operations-title" order={2} size="h3">Operations</Title>
                <Badge color={meta ? 'green' : 'gray'} variant="light">
                  {meta ? 'Open' : 'No case open'}
                </Badge>
              </Group>
              <Text size="xs" c="dimmed" mt={2}>
                {meta
                  ? <>Operational health and capacity for <Text component="span" inherit fw={600}>{meta.case_name}</Text>.</>
                  : 'Operational status is available after a case is opened.'}
              </Text>
            </Box>
            <Group gap="xs" wrap="nowrap">
              {refreshTime ? <Text size="xs" c="dimmed">Storage measured {refreshTime}</Text> : null}
              <Tooltip label="Refresh operations status" withArrow>
                <ActionIcon
                  variant="light"
                  color="gray"
                  size={26}
                  loading={refreshing}
                  disabled={initialLoading}
                  onClick={() => void loadDashboard(false, true)}
                  aria-label="Refresh operations status"
                >
                  <IconRefresh size={15} />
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
              {initialLoading ? 'Loading case status…' : 'No case metadata is available.'}
            </Alert>
          ) : (
            <>
              <Tabs.Panel value="overview">
                <Stack gap="lg">
                  <div className="lens-columns" data-columns={showReceiverCard ? 2 : 1} aria-label="Where to connect" role="group" {...tourAnchor('operations-connect')}>
                    {showReceiverCard ? (
                      <ConnectionCard
                        icon={<IconNetwork size={18} />}
                        title="Network receiver"
                        headingId="receiver-operations-heading"
                        status={receiverStatus}
                        addressLabel="THOR sends scans to"
                        address={receiverAddress}
                        copyLabel="receiver address"
                        copyDisabledReason={access?.instructions?.usesPlaceholder
                          ? 'Put the name or IP address under which the source systems reach this system in place of <THOR_LENS_HOST>.'
                          : undefined}
                        unavailable={receiverUnavailable}
                        facts={receiverAddress && access
                          ? [
                            access.port ? `Port ${access.port}` : '',
                            access.transmission,
                            access.sourceAccess,
                          ].filter(Boolean)
                          : []}
                        notes={receiverNotes}
                        warning={receiverErrors > 0
                          ? `${formatCount(receiverErrors)} receiver ${receiverErrors === 1 ? 'error' : 'errors'}: ${receiverErrorDetail}`
                          : snapshot?.error}
                        actions={showScansTab || receiverMatchesActiveCase ? (
                          <Group gap="xs" wrap="wrap">
                            {receiverMatchesActiveCase ? (
                              <Button
                                size="xs"
                                variant="light"
                                color="forensicBlue"
                                leftSection={<IconSend size={14} />}
                                onClick={() => selectTab('senders')}
                              >
                                THOR sender command
                              </Button>
                          ) : null}
                          {showScansTab ? (
                            <Button
                              size="xs"
                              variant="subtle"
                              color="gray"
                              leftSection={<IconListDetails size={14} />}
                              onClick={() => selectTab('scans')}
                            >
                              Received scans
                            </Button>
                          ) : null}
                        </Group>
                      ) : undefined}
                      details={(
                        <Stack gap="sm">
                          {receiverMatchesActiveCase ? (
                            <Text size="xs" c="dimmed">{receiverDescription}</Text>
                          ) : null}
                          <SimpleGrid cols={{ base: 2, sm: 3 }} spacing="sm">
                            <Metric framed={false} size="sm" label="Active connections" value={formatCount(activeConnections)} />
                            <Metric framed={false} size="sm" label="Records received" value={formatCount(receiverRecords)} />
                            <Metric framed={false} size="sm" label="Data received" value={formatBytes(receiverBytes)} />
                            <Metric
                              framed={false}
                              size="sm"
                              label="Last input"
                              value={formatRelativeTime(lastReceivedAt, { short: true })}
                              detail={lastReceivedAt ? formatAbsoluteTime(lastReceivedAt) : undefined}
                            />
                            <Metric
                              framed={false}
                              size="sm"
                              label="Errors"
                              value={ingestResponse || historicalReceiverMetrics ? formatCount(receiverErrors) : '—'}
                              detail={receiverErrorDetail || snapshot?.error}
                            />
                          </SimpleGrid>
                        </Stack>
                      )}
                    />
                    ) : null}

                    <ConnectionCard
                      icon={<IconRobot size={18} />}
                      title="MCP for AI clients"
                      headingId="mcp-operations-heading"
                      status={mcpPresentation}
                      addressLabel="AI clients connect to"
                      address={mcpInfo?.enabled === false ? undefined : mcp.endpoint}
                      copyLabel="MCP endpoint"
                      unavailable="MCP access is disabled for this THOR Lens service."
                      facts={mcpInfo?.enabled === false
                        ? []
                        : [
                          displayTransport(mcpInfo?.transport),
                          mcp.needsToken ? 'Access token required' : 'No access token',
                          Number.isFinite(mcpInfo?.tool_count) ? `${formatCount(mcpInfo?.tool_count)} tools` : '',
                        ].filter(Boolean)}
                      notes={mcpInfo?.enabled === false
                        ? []
                        : [
                          mcp.localOnly
                            ? 'Answers AI clients on this system only. From another system, connect through an SSH tunnel.'
                            : mcp.loopbackForRemote
                              ? 'From another system, put this system\u2019s name or IP address in place of the host.'
                              : '',
                        ]}
                      actions={(
                        <Button
                          size="xs"
                          variant="light"
                          leftSection={<IconPlugConnected size={14} />}
                          onClick={() => selectTab('connect')}
                        >
                          Connect an AI client
                        </Button>
                      )}
                      details={(
                        <Stack gap="sm">
                          <Text size="xs" c="dimmed">
                            {mcp.needsToken ? 'The access token and the' : 'The'} setup command for Codex,
                            Claude Code and other MCP clients are under Connect AI. The AI workers that
                            run inside THOR Lens (Agents) need no setup.
                          </Text>
                          <SimpleGrid cols={{ base: 2, sm: 3 }} spacing="sm">
                            <Metric
                              framed={false}
                              size="sm"
                              label="Case binding"
                              value={mcpBindingLabel(mcpInfo)}
                              detail={mcpInfo?.active_case || 'No MCP data source'}
                            />
                            <Metric
                              framed={false}
                              size="sm"
                              label="Active MCP requests"
                              value={formatCount(mcpInfo?.active_requests)}
                            />
                            <Metric
                              framed={false}
                              size="sm"
                              label="Running AI workers"
                              value={formatCount(mcpInfo?.active_agent_runs)}
                            />
                          </SimpleGrid>
                        </Stack>
                      )}
                    />
                  </div>

                  <Divider />

                  <SimpleGrid cols={{ base: 2, sm: 4 }} spacing="sm" aria-label="Case summary" {...tourAnchor('operations-summary')}>
                    <Metric
                      size="lg"
                      label="Case storage"
                      value={formatBytes(currentOperations?.case_storage_bytes)}
                      detail={currentOperations
                        ? `Source input ${formatBytes(currentOperations.input_bytes)}${storageGrowth !== undefined ? ` · ${storageGrowth.toFixed(1)}× on disk` : ''}`
                        : initialLoading ? 'Measuring case files…' : 'Capacity unavailable'}
                    />
                    <Metric size="lg" label="Source records" value={formatCount(sourceRecords)} />
                    <Metric size="lg" label="Timeline points" value={formatCount(timelinePoints)} />
                    <Metric
                      size="lg"
                      label={isNetworkCase ? 'Hosts / scans' : 'Hosts'}
                      value={isNetworkCase
                        ? `${formatCount(displayedHostCount)} / ${formatCount(scanCount)}`
                        : formatCount(displayedHostCount)}
                      detail={isNetworkCase ? 'Observed hosts / receiver scans' : fileHostDetail}
                    />
                  </SimpleGrid>

                  {showScansTab ? (
                    <>
                      <Divider />
                      <ReceivedScansTable
                        scans={caseScans}
                        columns={OVERVIEW_SCAN_COLUMNS}
                        order="recent"
                        layout="section"
                        title="Scans by host"
                        description="Each row is one THOR scan: when it ran, where a running scan is, and what it sent."
                        scrollLabel="Scans of this case by host"
                        minWidth={1020}
                        sources={caseSources}
                        logs={receivedLogs}
                      />
                    </>
                  ) : null}

                  <Divider />

                  <StorageVolumeCard operations={currentOperations} />
                </Stack>
              </Tabs.Panel>

              {showScansTab ? (
                <Tabs.Panel value="live">
                  <ReceiverLiveView
                    caseName={meta.case_name}
                    scans={caseScans}
                    sources={caseSources}
                    logs={receivedLogs}
                    receiver={{
                      status: receiverMatchesActiveCase
                        ? receiverStatus
                        : { label: 'Not receiving', color: 'gray' },
                      address: receiverMatchesActiveCase ? receiverAddress : undefined,
                      records: finiteNumber(caseReceiverSnapshot?.records, historicalIngestion?.records),
                      bytes: finiteNumber(caseReceiverSnapshot?.bytes, historicalIngestion?.bytes),
                    }}
                    mcp={{
                      status: mcpPresentation,
                      activeRequests: mcpInfo?.active_requests,
                      agentRuns: mcpInfo?.active_agent_runs,
                    }}
                    readAt={lastRefreshAt}
                    onShowScans={() => selectTab('scans')}
                    onShowSenders={receiverMatchesActiveCase ? () => selectTab('senders') : undefined}
                  />
                </Tabs.Panel>
              ) : null}

              {showScansTab ? (
                <Tabs.Panel value="scans">
                  {receiverMatchesActiveCase ? (
                    // The receiver writes to this case: the received case with
                    // its scans and the controls to seal it or to stop receiving.
                    <NetworkIngestPanel
                      section="scans"
                      initialState={ingestResponse ?? undefined}
                      activeServiceCaseName={meta.case_name}
                      mcpInfo={mcpInfo}
                      onCasesChanged={ignoreCasesChanged}
                      onOpenCase={showTimeline}
                    />
                  ) : (
                    <ReceivedScansTable
                      scans={caseScans}
                      columns={CASE_SCAN_COLUMNS}
                      order="recent"
                      layout="section"
                      title="Scans in this case"
                      description="Receiver progress by source host and THOR scan."
                      scrollLabel="Received scans in this case"
                      minWidth={1240}
                      sources={caseSources}
                      logs={receivedLogs}
                    />
                  )}
                </Tabs.Panel>
              ) : null}

              {receiverMatchesActiveCase ? (
                <Tabs.Panel value="senders">
                  <NetworkIngestPanel
                    section="setup"
                    initialState={ingestResponse ?? undefined}
                    activeServiceCaseName={meta.case_name}
                    mcpInfo={mcpInfo}
                    onCasesChanged={ignoreCasesChanged}
                    onOpenCase={showTimeline}
                  />
                </Tabs.Panel>
              ) : null}

              <Tabs.Panel value="connect">
                <ConnectAIPanel info={mcpInfo} activeCaseName={meta.case_name} />
              </Tabs.Panel>
            </>
          )}
        </Stack>
      </div>
    </Tabs>
  );
}
