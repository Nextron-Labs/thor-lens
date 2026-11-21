import {
  ActionIcon,
  Alert,
  Badge,
  Box,
  Button,
  Group,
  Loader,
  SimpleGrid,
  Stack,
  Text,
  Tooltip,
} from '@mantine/core';
import {
  IconAlertCircle,
  IconAlertTriangle,
  IconCheck,
  IconFolderOpen,
  IconRefresh,
} from '@tabler/icons-react';
import type { ReactNode, RefObject } from 'react';
import type { IngestScanSummary, NetworkIngestSnapshot } from '../api/types';
import {
  formatAbsoluteTime,
  formatBytes,
  formatCount,
  formatRelativeTime,
} from '../utils/format';
import type { ReceiverView } from '../utils/ingestView';
import { Metric } from './Metric';
import { useReceivedLogs } from '../hooks/useReceivedLogs';
import { ReceivedScansTable } from './ReceivedScansTable';
import { RoleAlert } from './RoleAlert';

// Each received scan with its times, status and removal action.
const RECEIVED_SCAN_COLUMNS = [
  { kind: 'expand', width: 36 },
  { kind: 'hostAndScanId', width: 170 },
  { kind: 'scanStarted', width: 140 },
  { kind: 'lastReceivedAgo', width: 115 },
  { kind: 'runtime', width: 100 },
  { kind: 'module', width: 110 },
  { kind: 'records', width: 75 },
  { kind: 'size', width: 80 },
  { kind: 'status', width: 150 },
  { kind: 'download', width: 48 },
  { kind: 'removal', width: 60 },
] as const;

// The Receiver panel's received case: its live or final status, figures,
// received scans and case controls. Its actions are one group: opening the
// case, the seal, and the receiver actions the panel passes in `actions`.
export function ReceivedCaseCard({
  view,
  snapshot,
  scans,
  activeServiceCaseName,
  actionError,
  finalizePending,
  openingCase,
  refreshing,
  terminalStatusRef,
  openReceivedCase,
  requestFinalize,
  requestScanRemoval,
  triggerRefresh,
  actions,
}: {
  view: ReceiverView;
  snapshot: NetworkIngestSnapshot;
  scans: IngestScanSummary[];
  activeServiceCaseName?: string;
  actionError: string | null;
  finalizePending: boolean;
  openingCase: boolean;
  refreshing: boolean;
  // Takes the focus when sealing ends.
  terminalStatusRef: RefObject<HTMLDivElement>;
  openReceivedCase: () => Promise<void>;
  requestFinalize: () => void;
  requestScanRemoval: (scan: IngestScanSummary) => Promise<void>;
  triggerRefresh: () => void;
  // Further receiver actions, shown after the seal.
  actions?: ReactNode;
}) {
  const {
    statusOutOfDate,
    state,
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
  } = view;
  const receivedLogs = useReceivedLogs(snapshot.case_name, scans.length);

  return (
    <Box component="section" aria-labelledby="network-received-case-heading">
      <Stack gap="md">
        <Group justify="space-between" align="flex-start" wrap="wrap">
          <Box
            ref={terminalStatusRef}
            tabIndex={state === 'published' || state === 'finalization_failed' ? -1 : undefined}
            style={{ minWidth: 0 }}
          >
            <Text size="xs" c="dimmed">
              Received case
            </Text>
            <Text
              id="network-received-case-heading"
              size="md"
              fw={600}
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
                  ? `Close ${activeServiceCaseName} before opening this receiver case.`
                  : 'Findings become available as soon as received records have been processed.'}
                disabled={canOpenReceivedCase}
              >
                <span>
                  <Button
                    variant="default"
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
                        ? 'Another case is open'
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
              {actions}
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
          <RoleAlert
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
          </RoleAlert>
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
          columns={RECEIVED_SCAN_COLUMNS}
          order="stable"
          layout="card"
          title="Received scans"
          description="Each row is one THOR scan. A host can contribute more than one scan."
          scrollLabel="Received THOR scans"
          minWidth={1110}
          sources={snapshot.sources}
          logs={receivedLogs}
          onRequestRemoval={(scan) => void requestScanRemoval(scan)}
          removalDisabledReason={state === 'open'
            ? undefined
            : 'Scans can only be deleted while the receiver case is open.'}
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
          <RoleAlert
            color="orange"
            icon={<IconAlertTriangle size={16} />}
            role="status"
          >
            Case sealed with the received data. Completeness is not confirmed; missing findings
            are not negative evidence.
          </RoleAlert>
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
    </Box>
  );
}
