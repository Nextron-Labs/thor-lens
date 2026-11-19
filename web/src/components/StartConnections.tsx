import { Button, Group, SimpleGrid, Text } from '@mantine/core';
import { IconNetwork, IconPlugConnected, IconRobot, IconSend } from '@tabler/icons-react';
import type { MCPInfo, NetworkIngestResponse } from '../api/types';
import { formatCount, formatRelativeTime } from '../utils/format';
import { receiverAccess, receiverPresentation } from '../utils/ingestView';
import { displayTransport, mcpConnection } from '../utils/mcpEndpoint';
import { mcpStatus } from '../utils/mcpStatus';
import { ConnectionCard } from './ConnectionCard';

// What a service's start page shows first: the two places where something
// connects to it. THOR sends scans to the receiver, and AI clients connect to
// MCP. Each card has the address, whether it answers and one line of what
// matters; the commands and settings are in the tabs below, which the cards'
// buttons open. The Operations overview of an open case shows the same two.
export function StartConnections({
  ingestion,
  mcpInfo,
  activeCaseName,
  onShowReceiver,
  onShowConnectAI,
}: {
  ingestion?: NetworkIngestResponse;
  mcpInfo?: MCPInfo;
  activeCaseName?: string;
  onShowReceiver: () => void;
  onShowConnectAI: () => void;
}) {
  const snapshot = ingestion?.session;
  const access = ingestion?.enabled ? receiverAccess(ingestion) : undefined;
  const receiverStopped = snapshot?.lifecycle === 'published';
  const receiverAddress = receiverStopped ? undefined : access?.address;
  const destinationCase = (ingestion?.case_name || snapshot?.case_name || '').trim();
  const records = snapshot?.records ?? 0;
  const arrivesIn = destinationCase ? ` in case ${destinationCase}` : '';
  const receiverActivity = !receiverAddress
    ? ''
    : records > 0
      ? `${formatCount(records)} records received${arrivesIn}`
        + (snapshot?.last_received_at ? ` · last input ${formatRelativeTime(snapshot.last_received_at)}` : '')
      : `No scans received yet. They arrive${arrivesIn || ' here'}.`;
  const mcp = mcpConnection(mcpInfo);
  const mcpEnabled = mcpInfo?.enabled !== false;
  const servedCase = (mcpInfo?.active_case || '').trim();

  return (
    <SimpleGrid cols={{ base: 1, lg: 2 }} spacing="md" aria-label="Where to connect">
      <ConnectionCard
        icon={<IconNetwork size={18} />}
        title="Network receiver"
        headingId="start-receiver-heading"
        status={receiverPresentation(ingestion ?? null, snapshot)}
        addressLabel="THOR sends scans to"
        address={receiverAddress}
        copyLabel="receiver address"
        copyDisabledReason={access?.instructions?.usesPlaceholder
          ? 'Put the name or IP address under which the source systems reach this system in place of <THOR_LENS_HOST>.'
          : undefined}
        unavailable={!ingestion
          ? 'The receiver status is not available.'
          : !ingestion.enabled
            ? (
              <>
                The network receiver is off. Start THOR Lens with{' '}
                <Text component="code" inherit>--ingest-listen &lt;address&gt;:9443</Text> to receive scans.
              </>
            )
            : receiverStopped
              ? 'The receiver is stopped and its case is sealed. Restart THOR Lens to receive scans again.'
              : 'The receiver reports no address.'}
        facts={receiverAddress && access ? [access.transmission, access.sourceAccess] : []}
        notes={[receiverActivity]}
        warning={snapshot?.error}
        actions={ingestion?.enabled ? (
          <Group>
            <Button
              size="xs"
              variant="light"
              leftSection={<IconSend size={14} />}
              onClick={onShowReceiver}
            >
              {receiverStopped ? 'Received scans' : 'THOR sender command'}
            </Button>
          </Group>
        ) : undefined}
      />

      <ConnectionCard
        icon={<IconRobot size={18} />}
        color="forensicPurple"
        title="MCP for AI clients"
        headingId="start-mcp-heading"
        status={mcpStatus(mcpInfo, activeCaseName)}
        addressLabel="AI clients connect to"
        address={mcpEnabled ? mcp.endpoint : undefined}
        copyLabel="MCP endpoint"
        unavailable="MCP access is disabled for this THOR Lens service."
        facts={mcpEnabled
          ? [
            displayTransport(mcpInfo?.transport),
            mcp.needsToken ? 'Access token required' : 'No access token',
          ]
          : []}
        notes={mcpEnabled
          ? [
            mcpInfo?.available && servedCase
              ? `Serves case ${servedCase}.`
              : mcpInfo?.status_reason === 'waiting_for_first_batch'
                ? 'Answers once the first scan has arrived.'
                : !mcpInfo?.available
                  ? 'Answers once a case is open.'
                  : '',
            mcp.localOnly
              ? 'Reached from this system only. From another system, connect through an SSH tunnel.'
              : mcp.loopbackForRemote
                ? 'From another system, put this system’s name or IP address in place of the host.'
                : '',
          ]
          : []}
        actions={(
          <Group>
            <Button
              size="xs"
              variant="light"
              color="forensicPurple"
              leftSection={<IconPlugConnected size={14} />}
              onClick={onShowConnectAI}
            >
              Connect an AI client
            </Button>
          </Group>
        )}
      />
    </SimpleGrid>
  );
}
