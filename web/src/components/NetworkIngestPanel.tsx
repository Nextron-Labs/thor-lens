import {
  ActionIcon,
  Alert,
  Badge,
  Box,
  Button,
  Collapse,
  Group,
  Loader,
  Paper,
  SimpleGrid,
  Stack,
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
  IconFolderOpen,
  IconInfoCircle,
  IconNetwork,
  IconRefresh,
} from '@tabler/icons-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import * as api from '../api/client';
import type {
  MCPInfo,
  NetworkIngestResponse,
} from '../api/types';
import { useScanRemoval } from '../hooks/useScanRemoval';
import { useSealReview } from '../hooks/useSealReview';
import {
  formatAbsoluteTime,
  formatBytes,
  formatCount,
  formatRelativeTime,
} from '../utils/format';
import { deriveHostCoverage } from '../utils/hostCoverage';
import { shareUnchangedScans } from '../utils/ingestScanSharing';
import {
  observedScanCount,
  readableError,
  reportedCompleteScanCount,
  sameCaseName,
  sessionAnnouncement,
  sessionHostnames,
} from '../utils/ingestView';
import { CollectionSetupCard } from './CollectionSetupCard';
import { Metric } from './Metric';
import { ReceivedScansTable } from './ReceivedScansTable';
import { ReceiverDataPathStatus } from './ReceiverDataPathStatus';
import { ScanRemovalModal } from './ScanRemovalModal';
import { SealReviewModal } from './SealReviewModal';

const ACTIVE_POLL_INTERVAL_MS = 2_000;
const IDLE_POLL_INTERVAL_MS = 5_000;
const DISABLED_POLL_INTERVAL_MS = 30_000;
const MAX_ERROR_POLL_INTERVAL_MS = 30_000;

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

function pollInterval(response: NetworkIngestResponse): number {
  if (!response.enabled) return DISABLED_POLL_INTERVAL_MS;
  const snapshot = response.session;
  if (!snapshot) return IDLE_POLL_INTERVAL_MS;
  return (snapshot.active_connections ?? 0) > 0 || snapshot.lifecycle === 'finalizing'
    ? ACTIVE_POLL_INTERVAL_MS
    : IDLE_POLL_INTERVAL_MS;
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
  const [actionError, setActionError] = useState<string | null>(null);
  const [openingCase, setOpeningCase] = useState(false);
  const [announcement, setAnnouncement] = useState('');
  const [disabledDetailsOpen, setDisabledDetailsOpen] = useState(false);
  const responseRef = useRef<NetworkIngestResponse | null>(initialState ?? null);
  const followedStateRef = useRef(initialState);
  const onCasesChangedRef = useRef(onCasesChanged);
  const previousSessionStateRef = useRef('');
  const previousDataRevisionRef = useRef<number | undefined>(
    initialState?.session?.data_revision,
  );
  const focusTerminalStatusRef = useRef(false);
  const terminalStatusRef = useRef<HTMLDivElement>(null);
  const currentSnapshot = ingestResponse?.session;
  const currentTransportState = currentSnapshot?.lifecycle;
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
  useEffect(() => {
    onCasesChangedRef.current = onCasesChanged;
  }, [onCasesChanged]);

  const applyResponse = useCallback((
    fetchedResponse: NetworkIngestResponse,
    { display = true }: { display?: boolean } = {},
  ) => {
    const nextResponse = shareUnchangedScans(responseRef.current, fetchedResponse);
    const nextSnapshot = nextResponse.session;
    const nextState = nextSnapshot
      ? [
          nextSnapshot.lifecycle ?? 'unknown',
          nextSnapshot.completeness ?? 'unknown',
          nextSnapshot.coverage ?? 'unknown',
          nextSnapshot.health ?? 'unknown',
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
      const nextTransport = nextSnapshot.lifecycle;
      if (
        previousTransport !== nextTransport
        && (nextTransport === 'published' || nextTransport === 'finalization_failed')
      ) {
        focusTerminalStatusRef.current = true;
      }
    }
    if (nextSnapshot?.lifecycle === 'published') {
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

  const scanRemoval = useScanRemoval({
    announce: setAnnouncement,
    onRemoved: () => {
      onCasesChangedRef.current();
      triggerRefresh();
    },
  });

  const sealReview = useSealReview({
    scans: currentScans,
    hostnames: currentHostnames,
    hostCoverageSummary,
    health: currentSnapshot?.health,
    setActionError,
    announce: setAnnouncement,
    triggerRefresh,
  });
  const { finalizePending, openFinalizeReview, performFinalize } = sealReview;

  if (ingestResponse && !ingestResponse.enabled) {
    return (
      <Paper component="section" p={{ base: 'md', sm: 'xl' }} withBorder shadow="md">
        <Group justify="space-between" align="center" gap="md" wrap="wrap">
          <Group gap="sm" wrap="nowrap">
            <ThemeIcon variant="light" color="gray" size="lg">
              <IconNetwork size={18} />
            </ThemeIcon>
            <Box>
              <Text tt="uppercase" size="xs" fw={700} c="dimmed" lts="0.06em">
                Additional input method
              </Text>
              <Title order={2} size="h3" mt={2}>Network receiving</Title>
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
              size="xs"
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
  const requestFinalize = () => {
    if (!canFinalize) return;
    setActionError(null);
    if (safeToFinalize) {
      void performFinalize(false);
      return;
    }
    openFinalizeReview();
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

  return (
    <Paper component="section" p={{ base: 'md', sm: 'xl' }} withBorder shadow="md">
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
            <Title order={2} size="h3" mt={2}>Network receiving</Title>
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

        <CollectionSetupCard
          ingestResponse={ingestResponse}
          destinationCase={destinationCase}
          onAnnounce={setAnnouncement}
        />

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
                    ) : state === 'receive_failed' ? (
                      <Badge color="red" variant="light" leftSection={<IconAlertCircle size={11} />}>
                        Receiving stopped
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

              {snapshot.projection_status === 'retrying' ? (
                <Alert
                  color="orange"
                  icon={<IconAlertTriangle size={16} />}
                  role="status"
                  title="Newly received records are not ready for analysis"
                >
                  {snapshot.projection_error
                    ? `${snapshot.projection_error.replace(/\.$/, '')}. `
                    : ''}
                  The received data is kept. If this persists, the THOR Lens service log
                  names the cause.
                </Alert>
              ) : null}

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
                onRequestRemoval={(scan) => void scanRemoval.requestScanRemoval(scan)}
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
                  {snapshot.error ? ` ${snapshot.error}` : ''}
                </Alert>
              ) : null}

              {state === 'receive_failed' ? (
                <Alert
                  color="red"
                  icon={<IconAlertCircle size={16} />}
                  role="alert"
                >
                  Receiving stopped for all senders because THOR Lens could not store or verify
                  received data{snapshot.error ? `: ${snapshot.error}` : ''}. The data stored up to
                  the last checkpoint is kept. Fix the cause, for example free disk space, and
                  restart THOR Lens to continue this case from that checkpoint.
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

      <ScanRemovalModal removal={scanRemoval} />

      <SealReviewModal
        review={sealReview}
        hostCoverageSummary={hostCoverageSummary}
        partialReasons={partialReasons}
        canFinalize={canFinalize}
        actionError={actionError}
      />
    </Paper>
  );
}
