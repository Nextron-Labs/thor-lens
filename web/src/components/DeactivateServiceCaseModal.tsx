import { Alert, Badge, Box, Button, Group, Loader, Modal, Stack, Text } from '@mantine/core';
import { IconAlertCircle, IconAlertTriangle, IconFolderOff } from '@tabler/icons-react';
import type { MCPInfo } from '../api/types';
import { formatCount } from '../utils/format';
import { RoleAlert } from './RoleAlert';

export interface ServiceCaseCloseTarget {
  name: string;
  activationID: string;
}

interface DeactivateServiceCaseModalProps {
  opened: boolean;
  // The service case the dialog was opened for.
  closeActiveCaseTarget: ServiceCaseCloseTarget | null;
  // False once another case or activation replaced the target.
  closeTargetStillCurrent: boolean;
  mcpInfo?: MCPInfo;
  closingActiveCase: boolean;
  closeActiveCaseError: string | null;
  refreshingCloseImpact: boolean;
  closeImpactRefreshError: string | null;
  onCancel: () => void;
  onConfirm: () => void;
}

/** Confirms deactivating the active service case for the whole service. */
export function DeactivateServiceCaseModal({
  opened,
  closeActiveCaseTarget,
  closeTargetStillCurrent,
  mcpInfo,
  closingActiveCase,
  closeActiveCaseError,
  refreshingCloseImpact,
  closeImpactRefreshError,
  onCancel,
  onConfirm,
}: DeactivateServiceCaseModalProps) {
  return (
    <Modal
      opened={opened}
      onClose={() => {
        if (!closingActiveCase) {
          onCancel();
        }
      }}
      title="Deactivate the active service case?"
      centered
      closeOnClickOutside={!closingActiveCase}
      closeOnEscape={!closingActiveCase}
      withCloseButton={!closingActiveCase}
    >
      <Stack gap="md">
        <Alert color="red" variant="light" icon={<IconAlertTriangle size={18} />}>
          This changes the shared THOR Lens service, not just this Operations page.
        </Alert>

        <Box>
          <Text size="sm" c="dimmed">Active service case</Text>
          <Text fw={700} mt={4} style={{ overflowWrap: 'anywhere' }}>
            {closeActiveCaseTarget?.name}
          </Text>
        </Box>

        <Text size="sm">
          MCP will become unavailable for this case, current MCP requests will be interrupted,
          and running AI workers for this case will be stopped. Other browser tabs will also
          leave the active analysis.
        </Text>
        <Text size="sm" c="dimmed">
          Case data, AI assessments, tags, comments, bookmarks, and other annotations are
          preserved. A configured network receiver continues collecting into its fixed
          destination case. No import will start automatically.
        </Text>

        {!closeTargetStillCurrent ? (
          <Alert color="orange" variant="light" icon={<IconAlertTriangle size={16} />} role="alert">
            The active service case changed after this confirmation opened. Close this dialog,
            review the current service state, and confirm again.
          </Alert>
        ) : null}

        {closeTargetStillCurrent && mcpInfo && (mcpInfo.active_requests !== undefined
          || mcpInfo.active_agent_runs !== undefined) ? (
            <Group gap="xs" wrap="wrap" aria-label="Active work that may be interrupted">
              <Badge color={(mcpInfo.active_requests ?? 0) > 0 ? 'red' : 'gray'} variant="light">
                {formatCount(mcpInfo.active_requests ?? 0)} active MCP{' '}
                {(mcpInfo.active_requests ?? 0) === 1 ? 'request' : 'requests'}
              </Badge>
              <Badge color={(mcpInfo.active_agent_runs ?? 0) > 0 ? 'red' : 'gray'} variant="light">
                {formatCount(mcpInfo.active_agent_runs ?? 0)} running AI{' '}
                {(mcpInfo.active_agent_runs ?? 0) === 1 ? 'worker' : 'workers'}
              </Badge>
            </Group>
          ) : null}

        {refreshingCloseImpact ? (
          <Group gap="xs" role="status" aria-live="polite">
            <Loader size={14} />
            <Text size="xs" c="dimmed">Refreshing active MCP requests and AI workers…</Text>
          </Group>
        ) : null}
        {closeImpactRefreshError ? (
          <RoleAlert color="orange" variant="light" role="status">
            Current activity counts could not be refreshed. The service impact described above
            still applies. {closeImpactRefreshError}
          </RoleAlert>
        ) : null}

        {closeActiveCaseError ? (
          <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
            The active case could not be closed: {closeActiveCaseError}
          </Alert>
        ) : null}

        <Group justify="flex-end">
          <Button
            variant="default"
            onClick={onCancel}
            disabled={closingActiveCase}
          >
            Keep service case active
          </Button>
          <Button
            color="red"
            leftSection={<IconFolderOff size={16} />}
            loading={closingActiveCase}
            disabled={!closeTargetStillCurrent || !closeActiveCaseTarget?.activationID || closingActiveCase}
            onClick={onConfirm}
          >
            Deactivate service case
          </Button>
        </Group>
      </Stack>
    </Modal>
  );
}
