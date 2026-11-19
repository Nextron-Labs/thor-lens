import { Alert, Badge, Box, Group, Loader, Text } from '@mantine/core';
import { IconAlertTriangle } from '@tabler/icons-react';
import type { MCPInfo } from '../api/types';
import { useUnsentDraftCount } from '../hooks/useAnnotationDrafts';
import { RoleAlert } from './RoleAlert';

interface CaseCloseImpactProps {
  caseName: string;
  mcpInfo?: MCPInfo;
  refreshing: boolean;
  refreshError: string | null;
  // Said before what closing stops, for example that switching closes first.
  lead?: string;
}

/**
 * What closing the current case stops and keeps, with the work it would
 * interrupt: the header's Close case and Switch case dialogs say the same.
 */
export function CaseCloseImpact({
  caseName,
  mcpInfo,
  refreshing,
  refreshError,
  lead,
}: CaseCloseImpactProps) {
  const activeRequests = mcpInfo?.active_requests ?? 0;
  const activeAgentRuns = mcpInfo?.active_agent_runs ?? 0;
  // Asked here because closing discards it; another tab's close keeps it.
  const unsentEvents = useUnsentDraftCount();
  return (
    <>
      <Alert color="red" variant="light" icon={<IconAlertTriangle size={18} />}>
        This changes the shared THOR Lens service, not just this browser view.
      </Alert>

      <Box>
        <Text size="sm" c="dimmed">Current case</Text>
        <Text fw={700} mt={4} style={{ overflowWrap: 'anywhere' }}>{caseName}</Text>
      </Box>

      <Text size="sm">
        {lead ? `${lead} ` : null}
        MCP will become unavailable for this case, current MCP requests will be interrupted,
        and running AI workers for this case will be stopped. Other browser tabs will also
        leave the active analysis.
      </Text>
      <Text size="sm" c="dimmed">
        Case data and annotations are preserved. A configured network receiver continues
        collecting into its fixed destination case.
      </Text>
      {unsentEvents > 0 ? (
        <RoleAlert color="orange" variant="light" role="status">
          Unsent comment or tag text on {unsentEvents.toLocaleString()}{' '}
          {unsentEvents === 1 ? 'event' : 'events'} in this tab is discarded when the case closes.
        </RoleAlert>
      ) : null}

      {mcpInfo && (mcpInfo.active_requests !== undefined
        || mcpInfo.active_agent_runs !== undefined) ? (
          <Group gap="xs" wrap="wrap" aria-label="Active work that may be interrupted">
            <Badge color={activeRequests > 0 ? 'red' : 'gray'} variant="light">
              {activeRequests.toLocaleString()} active MCP{' '}
              {activeRequests === 1 ? 'request' : 'requests'}
            </Badge>
            <Badge color={activeAgentRuns > 0 ? 'red' : 'gray'} variant="light">
              {activeAgentRuns.toLocaleString()} running AI{' '}
              {activeAgentRuns === 1 ? 'worker' : 'workers'}
            </Badge>
          </Group>
        ) : null}

      {refreshing ? (
        <Group gap="xs" role="status" aria-live="polite">
          <Loader size={14} />
          <Text size="xs" c="dimmed">Refreshing active MCP requests and AI workers…</Text>
        </Group>
      ) : null}
      {refreshError ? (
        <RoleAlert color="orange" variant="light" role="status">
          Current activity counts could not be refreshed. The service impact described above
          still applies. {refreshError}
        </RoleAlert>
      ) : null}
    </>
  );
}
