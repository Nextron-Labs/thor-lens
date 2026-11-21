import {
  Alert,
  Box,
  Button,
  Group,
  Loader,
  Modal,
  Paper,
  SimpleGrid,
  Stack,
  Text,
} from '@mantine/core';
import { IconAlertCircle, IconAlertTriangle, IconTrash } from '@tabler/icons-react';
import type { ScanRemoval } from '../hooks/useScanRemoval';
import { getHostnameColor } from '../theme';
import { formatCount } from '../utils/format';
import { scanIsComplete } from '../utils/ingestScan';
import { ScanTime } from './ReceivedScansTable';
import { RoleAlert } from './RoleAlert';

// The Receiver panel's dialog that permanently deletes one received scan.
export function ScanRemovalModal({ removal }: { removal: ScanRemoval }) {
  const {
    removalTarget,
    removalPreview,
    removalPreviewPending,
    removalPending,
    removalError,
    removalWarning,
    closeRemovalDialog,
    confirmScanRemoval,
  } = removal;
  const removalScan = removalPreview?.scan ?? removalTarget;
  const removalScanComplete = removalScan ? scanIsComplete(removalScan) : false;
  const removalConfirmationAvailable = removalPreview?.removable === true
    && Boolean(removalPreview.confirmation_token);

  return (
    <Modal
      opened={removalTarget !== null}
      onClose={closeRemovalDialog}
      title={removalWarning ? 'Received scan deleted' : 'Delete received scan?'}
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
                <Text size="xs" c="dimmed">Events to delete</Text>
                <Text size="xs" ff="monospace" fw={700}>
                  {formatCount(removalPreview?.affected_events ?? removalScan.records)}
                </Text>
              </Box>
            </SimpleGrid>
          </Paper>
        ) : null}

        {removalPreviewPending ? (
          <Group justify="center" py="md" role="status">
            <Loader size="sm" />
            <Text size="sm" c="dimmed">Checking whether this scan can be deleted…</Text>
          </Group>
        ) : removalPreview?.removable === false ? (
          <RoleAlert color="orange" icon={<IconAlertTriangle size={17} />} role="status">
            {/* A refusal for saved work names each kind, its count and how
                to release it. */}
            {removalPreview.blocking_reason || 'This scan cannot be deleted.'}
          </RoleAlert>
        ) : removalPreview?.removable === true ? (
          <>
            <Alert color="red" variant="light" icon={<IconAlertTriangle size={17} />}>
              {removalScanComplete
                ? 'THOR reported this scan complete. Continuing permanently deletes a complete evidence source and all of its received events from this network case. This action cannot be undone.'
                : 'This permanently deletes the scan and all of its received events from this network case. This action cannot be undone.'}
            </Alert>
            <Text size="sm">
              The log that THOR Lens stored for this scan on disk is deleted too, so it can no
              longer be downloaded or exported. To keep it, cancel and download the log from the
              scan&rsquo;s row first.
            </Text>
            <Text id="network-scan-removal-description" size="sm">
              Use this only for an abandoned or accidental scan. Other scans can continue
              receiving data while THOR Lens rebuilds the case without this scan.
            </Text>
            {!removalPreview.confirmation_token ? (
              <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
                The server did not provide a confirmation token for this deletion. Refresh the preview and try again.
              </Alert>
            ) : null}
          </>
        ) : null}

        {removalError ? (
          <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
            {removalError}
          </Alert>
        ) : null}

        {removalWarning ? (
          // The scan is gone from the case; some of its raw records are not.
          <Alert color="orange" icon={<IconAlertTriangle size={16} />} role="alert">
            {removalWarning}
          </Alert>
        ) : null}

        <Group justify="flex-end">
          {removalWarning ? (
            <Button variant="default" onClick={closeRemovalDialog}>
              Close
            </Button>
          ) : (
            <>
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
                {removalScanComplete ? 'Delete complete scan' : 'Delete scan'}
              </Button>
            </>
          )}
        </Group>
      </Stack>
    </Modal>
  );
}
