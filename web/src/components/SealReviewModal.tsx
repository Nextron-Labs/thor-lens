import {
  Alert,
  Badge,
  Box,
  Button,
  Checkbox,
  Group,
  Modal,
  Paper,
  ScrollArea,
  SimpleGrid,
  Stack,
  Text,
  ThemeIcon,
  Tooltip,
} from '@mantine/core';
import {
  IconAlertCircle,
  IconAlertTriangle,
  IconCheck,
  IconInfoCircle,
  IconTrash,
} from '@tabler/icons-react';
import {
  MAX_SEAL_CLEANUP_SCANS,
  type CleanupPreviewState,
  type SealReview,
} from '../hooks/useSealReview';
import { getHostnameColor } from '../theme';
import { formatAbsoluteTime, formatCount } from '../utils/format';
import type { HostCoverageSummary } from '../utils/hostCoverage';
import { scanRowKey, scanStatus } from '../utils/ingestScan';
import {
  successfulScanRelation,
  type HostScanReview,
  type ReceivedHost,
} from '../utils/ingestView';
import { Metric } from './Metric';
import { RoleAlert } from './RoleAlert';

// The Receiver panel's seal dialog: it confirms the seal of a complete
// session, or reviews the scan attempts of one sealed as partial.

// What a seal stops beyond this case, and the hosts the session received from.
function SealEffects({ identifiedHosts, hosts }: { identifiedHosts: number; hosts: ReceivedHost[] }) {
  return (
    <Alert color="blue" variant="light" icon={<IconInfoCircle size={16} />}>
      <Stack gap="xs">
        <Text id="network-finalize-effects" size="sm">
          <Text span inherit fw={700}>Receiving stops for every sender.</Text>{' '}
          Sealing closes the network receiver of this THOR Lens service, and this case accepts
          no more data. To receive again, restart THOR Lens; it then receives into a new case.
        </Text>
        <Box>
          <Text size="sm" fw={700}>
            {identifiedHosts === 0
              ? 'Received from no identified host'
              : `Received from ${formatCount(identifiedHosts)} ${identifiedHosts === 1 ? 'host' : 'hosts'}`}
          </Text>
          {hosts.length > 0 ? (
            <ScrollArea.Autosize mah={150} type="auto" offsetScrollbars>
              <Box
                component="ul"
                aria-label="Hosts received"
                m={0}
                mt={4}
                pl="lg"
                style={{ fontSize: 'var(--mantine-font-size-xs)' }}
              >
                {hosts.map((host, index) => (
                  <li key={`${index}:${host.hostname}`}>
                    {host.identified ? <Text span inherit ff="monospace">{host.hostname}</Text> : host.hostname}
                    {' · '}
                    {host.scans === 0
                      ? 'no identified scan'
                      : `${formatCount(host.scans)} ${host.scans === 1 ? 'scan' : 'scans'}`}
                  </li>
                ))}
              </Box>
            </ScrollArea.Autosize>
          ) : null}
        </Box>
      </Stack>
    </Alert>
  );
}

function SealScanReview({
  groups,
  cleanupPreviews,
  previewsPending,
  uncheckedRefs,
  selectedRefs,
  disabled,
  onToggle,
}: {
  groups: HostScanReview[];
  cleanupPreviews: Record<string, CleanupPreviewState>;
  previewsPending: boolean;
  // Cleanup candidates beyond the most one seal removes: not checked.
  uncheckedRefs: ReadonlySet<string>;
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
                const unchecked = Boolean(scanRef && uncheckedRefs.has(scanRef));
                const removalReason = !hostCovered
                  ? 'Keep this attempt: this host has no successful completed scan.'
                  : previewState?.error
                    ? previewState.error
                    : preview?.removable === false
                      ? preview.blocking_reason || 'This attempt cannot be deleted.'
                      : !scanRef
                        ? 'This attempt has no stable scan reference and cannot be deleted.'
                        : unchecked
                          ? `Not checked: one seal deletes at most ${formatCount(MAX_SEAL_CLEANUP_SCANS)} scan attempts.`
                          : undefined;
                const attemptKey = scanRowKey(attempt, index);
                return (
                  <Paper key={attemptKey} p="xs" bg="dark.7" withBorder>
                    <Group align="flex-start" gap="sm" wrap="nowrap">
                      {hostCovered ? (
                        <Tooltip
                          label={removalReason || 'Delete this attempt before sealing'}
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
                              aria-label={`Delete scan attempt ${attempt.scan_id || 'with unknown ID'} from ${group.hostname} before sealing`}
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
                            {formatCount(attempt.records)} records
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
                            Deleting it would leave no completed evidence source for this host.
                          </Text>
                        )}
                        {hostCovered && previewsPending && !previewState && !unchecked ? (
                          <Text size="xs" c="dimmed" mt={4}>Checking whether it can be deleted…</Text>
                        ) : removalReason ? (
                          <Text size="xs" c={previewState?.error ? 'red.3' : 'orange.3'} mt={4}>
                            {removalReason}
                          </Text>
                        ) : preview ? (
                          <Text size="xs" c="dimmed" mt={4}>
                            Deletion check passed · {formatCount(preview.affected_events)} events affected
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

export function SealReviewModal({
  review,
  hostCoverageSummary,
  partialReasons,
  canFinalize,
  actionError,
}: {
  review: SealReview;
  hostCoverageSummary: HostCoverageSummary;
  // Why the received data may be incomplete, one sentence each.
  partialReasons: string[];
  canFinalize: boolean;
  actionError: string | null;
}) {
  const {
    confirmationOpen,
    sealMode,
    sessionHosts,
    finalizePending,
    selectedCleanupRefs,
    cleanupPreviews,
    cleanupPreviewsPending,
    cleanupReviewError,
    scanReviewGroups,
    cleanupCandidateScans,
    uncheckedCleanupRefs,
    removableCleanupRefs,
    selectedCleanupRequests,
    selectedCleanupEventCount,
    allCleanupCandidatesSelected,
    cleanupFinalizeAllowsPartial,
    closeFinalizeReview,
    performFinalize,
    toggleCleanupSelection,
    toggleAllCleanupCandidates,
  } = review;
  const confirming = sealMode === 'confirm';

  return (
    <Modal
      opened={confirmationOpen}
      onClose={closeFinalizeReview}
      title={confirming ? 'Stop receiving and seal this case?' : 'Review scan attempts before sealing'}
      size={confirming ? 'lg' : 'xl'}
      centered
      closeOnClickOutside={!finalizePending}
      closeOnEscape={!finalizePending}
      withCloseButton={!finalizePending}
      aria-describedby="network-finalize-description"
    >
      <Stack gap="md">
        <Text id="network-finalize-description" size="sm">
          {confirming ? (
            <>
              Every scan reported that it finished, the reported totals match the records
              received, and the receiver recorded no errors.
            </>
          ) : (
            <>
              Sealing stops this receive session from accepting more data. Findings already received
              remain valid and available. A scan attempt without a completion marker only means that
              more evidence might have arrived from that attempt.
            </>
          )}
        </Text>

        <SealEffects identifiedHosts={sessionHosts.identifiedHosts} hosts={sessionHosts.hosts} />

        {hostCoverageSummary.state === 'complete' ? (
          <Alert color="green" icon={<IconCheck size={17} />}>
            <Text size="sm" fw={700}>Every observed host has a successful completed scan.</Text>
            {hostCoverageSummary.retainedIncompleteAttemptCount > 0 ? (
              <Text size="xs" mt={4}>
                {formatCount(hostCoverageSummary.retainedIncompleteAttemptCount)} earlier or failed scan{' '}
                {hostCoverageSummary.retainedIncompleteAttemptCount === 1 ? 'attempt remains' : 'attempts remain'}.
                Keep them as context, or delete the safe cleanup candidates below.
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

        {!confirming && scanReviewGroups.length > 0 ? (
          <Stack gap="xs">
            <Group justify="space-between" align="center" gap="sm" wrap="wrap">
              <Box>
                <Text size="sm" fw={700}>Scan attempts needing review</Text>
                <Text size="xs" c="dimmed">
                  Cleanup is offered only when the same host already has a successful scan.
                </Text>
                {uncheckedCleanupRefs.size > 0 ? (
                  <Text size="xs" c="orange.3" mt={4}>
                    Deletion is checked for the first {formatCount(cleanupCandidateScans.length)} of{' '}
                    {formatCount(cleanupCandidateScans.length + uncheckedCleanupRefs.size)} cleanup
                    candidates: one seal deletes at most {formatCount(MAX_SEAL_CLEANUP_SCANS)} scan
                    attempts. Delete others under Received scans before sealing, or keep them.
                  </Text>
                ) : null}
              </Box>
              {removableCleanupRefs.length > 0 ? (
                <Button
                  type="button"
                  variant="subtle"
                  color="gray"
                  size="xs"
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
                uncheckedRefs={uncheckedCleanupRefs}
                selectedRefs={selectedCleanupRefs}
                disabled={finalizePending}
                onToggle={toggleCleanupSelection}
              />
            </ScrollArea.Autosize>
          </Stack>
        ) : null}

        {cleanupReviewError ? (
          <RoleAlert color="orange" icon={<IconAlertTriangle size={16} />} role="status">
            {cleanupReviewError}
          </RoleAlert>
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
            {formatCount(selectedCleanupEventCount)} received events will be permanently deleted
            before the case is sealed, with the logs stored for them on disk. This cannot be undone. If any safety check has changed,
            THOR Lens will not perform the cleanup or seal the case.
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
          {confirming ? (
            <Button
              color="forensicBlue"
              loading={finalizePending}
              disabled={!canFinalize}
              aria-describedby="network-finalize-effects"
              onClick={() => void performFinalize(false)}
            >
              Stop receiving and seal
            </Button>
          ) : (
            <Button
              color={partialReasons.length > 0 ? 'orange' : 'forensicBlue'}
              loading={finalizePending}
              disabled={!canFinalize}
              aria-describedby="network-finalize-description"
              onClick={() => void performFinalize(true)}
            >
              Keep attempts and seal
            </Button>
          )}
          {!confirming && scanReviewGroups.length > 0 ? (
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
              Delete {formatCount(selectedCleanupRequests.length)} and seal
            </Button>
          ) : null}
        </Group>
      </Stack>
    </Modal>
  );
}
