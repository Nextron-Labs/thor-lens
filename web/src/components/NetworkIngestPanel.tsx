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
import { useMemo, useState } from 'react';
import type {
  MCPInfo,
  NetworkIngestResponse,
} from '../api/types';
import { useNetworkIngest } from '../hooks/useNetworkIngest';
import { useScanRemoval } from '../hooks/useScanRemoval';
import { useSealReview } from '../hooks/useSealReview';
import {
  formatAbsoluteTime,
  formatBytes,
  formatCount,
  formatRelativeTime,
} from '../utils/format';
import { deriveHostCoverage } from '../utils/hostCoverage';
import {
  readableError,
  deriveReceiverView,
  sessionHostnames,
} from '../utils/ingestView';
import { CollectionSetupCard } from './CollectionSetupCard';
import { Metric } from './Metric';
import { ReceivedScansTable } from './ReceivedScansTable';
import { ReceiverDataPathStatus } from './ReceiverDataPathStatus';
import { ScanRemovalModal } from './ScanRemovalModal';
import { SealReviewModal } from './SealReviewModal';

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

export function NetworkIngestPanel({
  active = true,
  initialState,
  activeServiceCaseName,
  mcpInfo,
  onCasesChanged,
  onOpenCase,
}: NetworkIngestPanelProps) {
  const [actionError, setActionError] = useState<string | null>(null);
  const [openingCase, setOpeningCase] = useState(false);
  const [announcement, setAnnouncement] = useState('');
  const {
    ingestResponse,
    lastUpdatedAt,
    refreshError,
    refreshing,
    terminalStatusRef,
    triggerRefresh,
    notifyCasesChanged,
  } = useNetworkIngest({
    active,
    initialState,
    onCasesChanged,
    announce: setAnnouncement,
  });
  const [disabledDetailsOpen, setDisabledDetailsOpen] = useState(false);
  const currentSnapshot = ingestResponse?.session;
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

  const scanRemoval = useScanRemoval({
    announce: setAnnouncement,
    onRemoved: () => {
      notifyCasesChanged();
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

  const {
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
  } = deriveReceiverView(ingestResponse, {
    activeServiceCaseName,
    finalizePending,
    hostCoverageSummary,
    hostnames: currentHostnames,
    refreshError,
  });
  const scans = currentScans;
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
