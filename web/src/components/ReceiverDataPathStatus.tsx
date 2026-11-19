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
  IconDatabase,
  IconInfoCircle,
  IconNetwork,
  IconRobot,
} from '@tabler/icons-react';
import type { MCPInfo } from '../api/types';
import { mcpActivity } from '../utils/mcpStatus';
import { sameCaseName } from '../utils/ingestView';
import { Disclosure } from './Disclosure';
import { RoleAlert } from './RoleAlert';

// Where the Receiver panel's incoming records go and whether MCP queries the
// same case. It is shown when the two differ or something waits or failed.
// While MCP serves the receiver's case, or waits for the first scan, the
// start page's connection cards say so and this stays out of the way.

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
      label: 'Case closed',
      color: 'gray',
      message: 'The case was closed, so the receiver case does not open automatically until THOR Lens restarts. MCP stays unavailable until someone opens a case.',
    },
    waiting: {
      label: 'Waiting',
      color: 'blue',
      message: statusReason === 'waiting_for_first_batch'
        ? 'Waiting for the first scan. MCP becomes ready by itself once it has arrived.'
        : statusReason === 'blocked_by_active_import'
          ? 'Opening the receiver case automatically waits for the current import to finish.'
          : statusReason === 'blocked_by_service_operation'
            ? 'Opening the receiver case automatically waits for the current service operation to finish.'
          : receiverCase && serviceCase && sameCaseName(receiverCase, serviceCase)
            ? 'The receiver case is open, but MCP is not ready yet. Check the Connect AI tab for configuration details.'
            : 'MCP has no data source yet. Open the receiver case when findings become available.',
    },
    mismatch: {
      label: 'Case mismatch',
      color: 'orange',
      message: receiverCase && mcpCase
        ? `Incoming records are stored in ${receiverCase}, while MCP currently queries ${mcpCase}. Close the current case before opening the receiver case.`
        : 'The receiver case cannot become the MCP data source while another case is open.',
    },
    ready: {
      label: 'MCP ready',
      color: 'green',
      message: 'Incoming records and MCP queries use the same case.',
    },
    error: {
      label: 'Opening failed',
      color: 'red',
      message: 'THOR Lens could not open the receiver case for MCP. Review the service log before relying on AI queries.',
    },
  }[state];

  if (state === 'checking' || state === 'ready'
    || (state === 'waiting' && statusReason === 'waiting_for_first_batch')) {
    return null;
  }

  const bindingLabel = statusReason === 'deactivated' && mcpInfo?.binding_mode === 'receiver'
    ? 'Automatic receiver binding is paused until THOR Lens restarts'
    : mcpInfo?.binding_mode === 'receiver'
      ? 'Follows receiver automatically'
      : mcpInfo?.binding_mode === 'manual'
        ? 'Uses a manually opened case'
        : 'Uses the current case';
  const activityDetails = mcpActivity(mcpInfo);

  return (
    <Paper
      component="section"
      p={{ base: 'sm', sm: 'md' }}
      bg="dark.8"
      withBorder
      aria-labelledby="receiver-data-path-heading"
      style={{ borderTop: `2px solid var(--mantine-color-${presentation.color}-6)` }}
    >
      <Stack gap="sm">
        <Group justify="space-between" align="flex-start" gap="md" wrap="wrap">
          <Text id="receiver-data-path-heading" size="sm" fw={700}>
            Receiver and AI access
          </Text>
          <Badge color={presentation.color} variant="light" size="sm">
            {presentation.label}
          </Badge>
        </Group>

        <RoleAlert
          color={presentation.color}
          variant="light"
          icon={state === 'error' || state === 'mismatch' ? <IconAlertTriangle size={16} /> : <IconInfoCircle size={16} />}
          role={state === 'error' ? 'alert' : 'status'}
          p="xs"
        >
          <Text size="xs">{presentation.message}</Text>
        </RoleAlert>

        <Disclosure label="Which case receives and which case MCP serves">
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
                <Text size="xs" c="dimmed">Current case</Text>
              </Group>
              <Text size="sm" fw={700} mt={4} ff="monospace" style={{ overflowWrap: 'anywhere' }}>
                {serviceCase || 'No case open'}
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
        </Disclosure>
      </Stack>
    </Paper>
  );
}
