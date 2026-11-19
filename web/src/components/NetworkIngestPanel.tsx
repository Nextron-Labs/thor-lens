import {
  Alert,
  Badge,
  Box,
  Button,
  Collapse,
  Group,
  Loader,
  Paper,
  Stack,
  Text,
  ThemeIcon,
  Title,
  VisuallyHidden,
} from '@mantine/core';
import {
  IconAlertTriangle,
  IconChevronDown,
  IconInfoCircle,
  IconNetwork,
} from '@tabler/icons-react';
import { useMemo, useState } from 'react';
import type {
  MCPInfo,
  NetworkIngestResponse,
} from '../api/types';
import { useNetworkIngest } from '../hooks/useNetworkIngest';
import { useScanRemoval } from '../hooks/useScanRemoval';
import { useSealReview } from '../hooks/useSealReview';
import { formatAbsoluteTime } from '../utils/format';
import { deriveHostCoverage } from '../utils/hostCoverage';
import {
  deriveReceiverView,
  readableError,
  sessionHostnames,
} from '../utils/ingestView';
import { CollectionSetupCard } from './CollectionSetupCard';
import { Disclosure } from './Disclosure';
import { ReceivedCaseCard } from './ReceivedCaseCard';
import { ReceiverDataPathStatus } from './ReceiverDataPathStatus';
import { ReceiverHealthAcknowledgement } from './ReceiverHealthAcknowledgement';
import { ReceiverLimitsNotice } from './ReceiverLimitsNotice';
import { RoleAlert } from './RoleAlert';
import { ScanRemovalModal } from './ScanRemovalModal';
import { SealReviewModal } from './SealReviewModal';
import { StopReceivingControl } from './StopReceivingControl';

// Whether the analyst last opened or closed the setup details of a receiver
// that is not configured. Without a stored choice they are open.
const SETUP_DETAILS_STORAGE_KEY = 'thor-lens:receiver-setup-details:v1';

function storedSetupDetailsOpen(): boolean {
  try {
    return window.localStorage.getItem(SETUP_DETAILS_STORAGE_KEY) !== 'closed';
  } catch {
    return true;
  }
}

function storeSetupDetailsOpen(open: boolean) {
  try {
    window.localStorage.setItem(SETUP_DETAILS_STORAGE_KEY, open ? 'open' : 'closed');
  } catch {
    // The choice then lasts until the page is left.
  }
}

// What the panel shows. The start page shows all of it; Operations shows the
// received case and the sender setup in sections of their own, without the
// heading and the data path, which its overview holds.
export type NetworkIngestSection = 'all' | 'scans' | 'setup';

interface NetworkIngestPanelProps {
  section?: NetworkIngestSection;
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
  section = 'all',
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
  const [disabledDetailsOpen, setDisabledDetailsOpen] = useState(storedSetupDetailsOpen);
  const toggleDisabledDetails = () => {
    const open = !disabledDetailsOpen;
    setDisabledDetailsOpen(open);
    storeSetupDetailsOpen(open);
  };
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
  const { finalizePending, openFinalizeReview, openSealConfirmation } = sealReview;

  // Not configured: the service answers enabled: false when it was started
  // without --ingest-listen, so nothing listens until it restarts with one.
  // The instructions for that are the only content here, so they start open.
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
                Optional input method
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
              onClick={toggleDisabledDetails}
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

  const view = deriveReceiverView(ingestResponse, {
    activeServiceCaseName,
    finalizePending,
    hostCoverageSummary,
    hostnames: currentHostnames,
    refreshError,
  });
  const {
    snapshot,
    statusOutOfDate,
    destinationCase,
    state,
    automaticSessionResumed,
    safeToFinalize,
    canFinalize,
    publishedCaseName,
    partialReasons,
  } = view;
  // An open receiver that has received nothing and rejected nothing.
  // Counts the receiver does not report are not zero.
  const receiverIdle = state === 'open' && snapshot !== undefined
    && snapshot.records === 0 && snapshot.scans?.length === 0
    && (snapshot.rejected ?? 0) === 0 && (snapshot.diagnostics ?? 0) === 0
    && !snapshot.error && !actionError;
  // Every seal asks first. A session that would be sealed as partial is
  // reviewed; a complete one is only confirmed.
  const requestFinalize = () => {
    if (!canFinalize) return;
    setActionError(null);
    if (safeToFinalize) {
      openSealConfirmation();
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
        {/* The start page (section "all") names the receiver on its tab and
            shows its address on the connection card above the tabs. */}
        {section !== 'scans' ? (
          <CollectionSetupCard
            ingestResponse={ingestResponse}
            destinationCase={destinationCase}
            onAnnounce={setAnnouncement}
            showAddress={section !== 'all'}
          />
        ) : null}

        {section === 'all' ? (
          <ReceiverDataPathStatus
            destinationCase={destinationCase}
            activeServiceCaseName={activeServiceCaseName}
            mcpInfo={mcpInfo}
          />
        ) : null}

        {section === 'setup' ? null : (
          <>
            {automaticSessionResumed && !receiverIdle && state !== 'published' && state !== 'finalizing' ? (
              <Alert color="blue" variant="light" icon={<IconInfoCircle size={16} />} p="xs">
                <Text size="sm">
                  <Text span inherit fw={700}>Receive case resumed after service restart.</Text>{' '}
                  Scans continue to arrive in{' '}
                  <Text component="code" inherit>{destinationCase || 'the case shown below'}</Text>.
                </Text>
                <Disclosure label="How to start a new receiver case">
                  <Text size="xs">
                    THOR Lens found this unfinished automatic receiver case when the service
                    started and continued receiving into it. To start a new dated receiver case,
                    stop receiving and seal this case, then restart THOR Lens with the same
                    service command.
                  </Text>
                  <Text size="xs" c="dimmed" mt={4}>
                    Advanced: use <Text component="code" inherit>--ingest-case &lt;name&gt;</Text> when you
                    deliberately want to select the destination case.
                  </Text>
                </Disclosure>
              </Alert>
            ) : null}

            {statusOutOfDate ? (
              <RoleAlert color="orange" icon={<IconAlertTriangle size={16} />} role="status">
                Updates could not be refreshed. The information below is last known
                {lastUpdatedAt ? ` from ${formatAbsoluteTime(lastUpdatedAt.toISOString())}` : ''}.
                {' '}{refreshError}
              </RoleAlert>
            ) : null}

            <ReceiverLimitsNotice limits={snapshot?.limits} />
            <ReceiverHealthAcknowledgement snapshot={snapshot} onAcknowledged={triggerRefresh} />

            {!snapshot ? (
              <Box py="lg" ta="center">
                <Text fw={600}>No receive session yet</Text>
                <Text size="sm" c="dimmed" mt={4}>
                  A session will appear here after the first THOR record arrives.
                </Text>
              </Box>
            ) : !snapshot.scans ? (
              // The launcher's status from /api/app-state leaves out the scan
              // list. The case is shown once the panel's own poll brings it.
              <Group justify="center" py="lg" gap="xs" role="status">
                {refreshError ? (
                  <Text size="sm" c="dimmed">The received case appears once THOR Lens can load its scans.</Text>
                ) : (
                  <>
                    <Loader size="sm" />
                    <Text size="sm" c="dimmed">Loading the received case…</Text>
                  </>
                )}
              </Group>
            ) : receiverIdle ? (
              // Nothing has arrived: one line says so. The case with its
              // figures, checks and scan list appears with the first record.
              <Box py="md" ta="center" role="status">
                <Text fw={600}>No scans received yet</Text>
                <Text size="sm" c="dimmed" mt={4}>
                  {destinationCase
                    ? <>Scans arrive in case <Text component="code" inherit>{destinationCase}</Text> and appear here.</>
                    : 'Received scans appear here.'}
                </Text>
              </Box>
            ) : (
              <ReceivedCaseCard
                view={view}
                snapshot={snapshot}
                scans={currentScans}
                activeServiceCaseName={activeServiceCaseName}
                actionError={actionError}
                finalizePending={finalizePending}
                openingCase={openingCase}
                refreshing={refreshing}
                terminalStatusRef={terminalStatusRef}
                openReceivedCase={openReceivedCase}
                requestFinalize={requestFinalize}
                requestScanRemoval={scanRemoval.requestScanRemoval}
                triggerRefresh={triggerRefresh}
              />
            )}
            <StopReceivingControl ingestResponse={ingestResponse} onStopped={triggerRefresh} announce={setAnnouncement} />
          </>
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
