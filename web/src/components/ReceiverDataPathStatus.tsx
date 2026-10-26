import {
  Badge,
  Box,
  Group,
  Paper,
  SimpleGrid,
  Stack,
  Text,
} from '@mantine/core';
import {
  IconAlertTriangle,
  IconCheck,
  IconDatabase,
  IconInfoCircle,
  IconNetwork,
  IconRobot,
} from '@tabler/icons-react';
import type { MCPInfo } from '../api/types';
import { formatCount } from '../utils/format';
import { sameCaseName } from '../utils/ingestView';
import { RoleAlert } from './RoleAlert';

// Where the Receiver panel's incoming records go and whether MCP queries the
// same case.

type ReceiverDataPathState = 'checking' | 'disabled' | 'deactivated' | 'waiting' | 'mismatch' | 'ready' | 'error';

export function ReceiverDataPathStatus({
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

        <RoleAlert
          color={presentation.color}
          variant="light"
          icon={state === 'ready' ? <IconCheck size={16} /> : state === 'error' || state === 'mismatch' ? <IconAlertTriangle size={16} /> : <IconInfoCircle size={16} />}
          role={state === 'error' ? 'alert' : 'status'}
          p="xs"
        >
          <Text size="xs">{presentation.message}</Text>
        </RoleAlert>
      </Stack>
    </Paper>
  );
}
