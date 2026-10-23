import {
  ActionIcon,
  Alert,
  Badge,
  Box,
  Button,
  Collapse,
  CopyButton,
  Group,
  Paper,
  SegmentedControl,
  SimpleGrid,
  Stack,
  Text,
  TextInput,
  ThemeIcon,
  Title,
  Tooltip,
} from '@mantine/core';
import {
  IconAlertTriangle,
  IconBinaryTree,
  IconBook,
  IconChartBar,
  IconCheck,
  IconChevronDown,
  IconCopy,
  IconDatabaseSearch,
  IconPlugConnected,
  IconRobot,
  IconTags,
  IconTerminal2,
} from '@tabler/icons-react';
import { useState } from 'react';
import type { MCPInfo } from '../api/types';

type MCPClient = 'codex' | 'claude' | 'generic';
type RemoteGuide = 'command' | 'config';

export interface ConnectAIPanelProps {
  info?: MCPInfo;
  activeCaseName?: string;
}

interface CapabilityGroupProps {
  icon: React.ReactNode;
  title: string;
  description: string;
}

const LOOPBACK_HOSTS = new Set(['127.0.0.1', '::1', 'localhost']);

function isLoopbackHost(hostname: string): boolean {
  return LOOPBACK_HOSTS.has(hostname.trim().replace(/^\[|\]$/g, '').toLowerCase());
}

function endpointURL(endpoint: string | undefined): string {
  const fallback = `${window.location.origin}/mcp`;
  if (!endpoint?.trim()) return fallback;
  try {
    return new URL(endpoint, window.location.origin).toString().replace(/\/$/, '');
  } catch {
    return fallback;
  }
}

function initialSSHHost(): string {
  const hostname = window.location.hostname.trim();
  return hostname && !isLoopbackHost(hostname) ? hostname : '';
}

function tunnelEndpointDetails(endpoint: string): {
  path: string;
  port: string;
  protocol: string;
} {
  try {
    const url = new URL(endpoint);
    const port = url.port || (url.protocol === 'https:' ? '443' : '80');
    return {
      path: url.pathname,
      port,
      protocol: url.protocol,
    };
  } catch {
    return {
      path: '/mcp',
      port: '8080',
      protocol: 'http:',
    };
  }
}

function displayTransport(value: string | undefined): string {
  if (!value) return 'Streamable HTTP';
  const label = value
    .replace(/[-_]/g, ' ')
    .replace(/\b\w/g, (character) => character.toUpperCase());
  return label.replace(/\bHttp\b/g, 'HTTP');
}

function displayAuthentication(value: string | undefined): string {
  if (!value) return 'Not reported';
  if (value.toLowerCase() === 'none') return 'None';
  return value.replace(/[-_]/g, ' ');
}

function clientSnippet(client: MCPClient, endpoint: string): string {
  switch (client) {
    case 'codex':
      return `codex mcp add thor-lens --url ${endpoint}`;
    case 'claude':
      return `claude mcp add --transport http --scope project thor-lens ${endpoint}`;
    case 'generic':
      return JSON.stringify({
        mcpServers: {
          'thor-lens': {
            type: 'http',
            url: endpoint,
          },
        },
      }, null, 2);
  }
}

function CapabilityGroup({ icon, title, description }: CapabilityGroupProps) {
  return (
    <Paper p="sm" bg="dark.8" withBorder>
      <Group gap="sm" wrap="nowrap" align="flex-start">
        <ThemeIcon size="md" variant="light" color="forensicPurple" mt={1}>
          {icon}
        </ThemeIcon>
        <Box>
          <Text size="sm" fw={700}>{title}</Text>
          <Text size="xs" c="dimmed" mt={3}>{description}</Text>
        </Box>
      </Group>
    </Paper>
  );
}

export function ConnectAIPanel({ info, activeCaseName }: ConnectAIPanelProps) {
  const [client, setClient] = useState<MCPClient>('codex');
  const [toolsOpen, setToolsOpen] = useState(false);
  const [remoteOpen, setRemoteOpen] = useState(false);
  const [remoteGuide, setRemoteGuide] = useState<RemoteGuide>('command');
  const [sshUser, setSSHUser] = useState('');
  const [sshHost, setSSHHost] = useState(initialSSHHost);
  const [localTunnelPort, setLocalTunnelPort] = useState('');
  const endpoint = endpointURL(info?.endpoint);
  const activeCase = info?.active_case?.trim() || activeCaseName?.trim() || '';
  const inferredLocalOnly = (() => {
    try {
      return isLoopbackHost(new URL(endpoint).hostname);
    } catch {
      return true;
    }
  })();
  const localOnly = info?.local_only ?? inferredLocalOnly;
  const explicitlyDisabled = info?.enabled === false;
  const isAvailable = info?.available === true;
  const waitingForReceiverData = info?.status_reason === 'waiting_for_first_batch';
  const activationFailed = info?.status_reason === 'activation_failed';
  const deliberatelyDeactivated = info?.status_reason === 'deactivated';
  const availability = !info
    ? { label: 'Status unavailable', color: 'gray' }
    : explicitlyDisabled
      ? { label: 'Disabled', color: 'gray' }
      : activationFailed
        ? { label: 'Activation failed', color: 'red' }
        : deliberatelyDeactivated
          ? { label: 'Deactivated', color: 'orange' }
          : isAvailable
            ? { label: 'Available', color: 'green' }
            : activeCase
              ? { label: 'Check connection', color: 'orange' }
              : waitingForReceiverData
                ? { label: 'Waiting for receiver data', color: 'blue' }
                : { label: 'Waiting for service case', color: 'gray' };
  const bindingLabel = deliberatelyDeactivated && info?.binding_mode === 'receiver'
    ? 'Receiver following paused'
    : info?.binding_mode === 'receiver'
      ? 'Follows receiver'
    : info?.binding_mode === 'manual'
      ? 'Manual service case'
      : 'Active service case';
  const snippet = clientSnippet(client, endpoint);
  const tunnel = tunnelEndpointDetails(endpoint);
  const requestedLocalPort = localTunnelPort.trim() || tunnel.port;
  const parsedLocalPort = Number(requestedLocalPort);
  const localTunnelPortValid = /^\d+$/.test(requestedLocalPort)
    && parsedLocalPort >= 1
    && parsedLocalPort <= 65535;
  const sshUserValue = sshUser.trim() || '<SSH_USER>';
  const sshHostValue = sshHost.trim() || '<THOR_LENS_HOST>';
  const sshUserValid = !sshUser.trim() || /^[A-Za-z0-9._-]+$/.test(sshUser.trim());
  const sshHostValid = !sshHost.trim() || /^[A-Za-z0-9._:%[\]-]+$/.test(sshHost.trim());
  const sshValuesValid = localTunnelPortValid && sshUserValid && sshHostValid;
  const tunnelLocalEndpoint = `${tunnel.protocol}//127.0.0.1:${requestedLocalPort}${tunnel.path}`;
  const sshCommand = `ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:${requestedLocalPort}:127.0.0.1:${tunnel.port} ${sshUserValue}@${sshHostValue}`;
  const sshConfig = `Host thor-lens
  HostName ${sshHostValue}
  User ${sshUserValue}
  LocalForward 127.0.0.1:${requestedLocalPort} 127.0.0.1:${tunnel.port}
  ExitOnForwardFailure yes
  ServerAliveInterval 30`;
  const toolCount = Number.isFinite(info?.tool_count) ? info!.tool_count : undefined;
  const resourceCount = Number.isFinite(info?.resource_count) ? info!.resource_count : undefined;
  const reportedCapabilities = [
    toolCount !== undefined ? `${toolCount} ${toolCount === 1 ? 'tool' : 'tools'}` : null,
    resourceCount !== undefined
      ? `${resourceCount} ${resourceCount === 1 ? 'resource' : 'resources'}`
      : null,
  ].filter(Boolean).join(' · ');
  const panelHeader = (
    <Group justify="space-between" align="flex-start" gap="md" wrap="wrap">
      <Group gap="sm" wrap="nowrap" align="flex-start">
        <ThemeIcon variant="light" color="forensicPurple" size="lg">
          <IconRobot size={18} />
        </ThemeIcon>
        <Box>
          <Title order={2} size="h3">Connect an AI assistant</Title>
          <Text size="sm" c="dimmed" mt={4} maw={720}>
            Connect Codex, Claude Code, or another MCP client to investigate the active service case
            with THOR Lens tools. The client discovers the available tools automatically.
          </Text>
        </Box>
      </Group>
      <Group gap="xs">
        {reportedCapabilities ? (
          <Badge variant="outline" color="gray">{reportedCapabilities}</Badge>
        ) : null}
        <Badge variant="light" color={availability.color}>
          {availability.label}
        </Badge>
      </Group>
    </Group>
  );

  if (explicitlyDisabled) {
    return (
      <Paper component="section" p={{ base: 'md', sm: 'xl' }} withBorder shadow="md">
        <Stack gap="xl">
          {panelHeader}
          <Alert color="orange" variant="light" icon={<IconPlugConnected size={17} />}>
            MCP access is disabled for this THOR Lens service. Restart the service with MCP
            enabled before adding the endpoint to an AI client.
          </Alert>
        </Stack>
      </Paper>
    );
  }

  return (
    <Paper component="section" p={{ base: 'md', sm: 'xl' }} withBorder shadow="md">
      <Stack gap="xl">
        {panelHeader}

        {!activeCase ? (
          <Alert
            color={activationFailed ? 'red' : deliberatelyDeactivated ? 'orange' : 'blue'}
            variant="light"
            icon={activationFailed || deliberatelyDeactivated
              ? <IconAlertTriangle size={17} />
              : <IconBook size={17} />}
            role={activationFailed ? 'alert' : 'status'}
          >
            {activationFailed
              ? 'THOR Lens could not activate the receiver case automatically. Review the service log before relying on AI queries.'
              : deliberatelyDeactivated
                ? 'The active service case was deliberately deactivated for this service session. MCP has no data source; activate a case to restore access. Automatic receiver following remains paused for this session.'
                : waitingForReceiverData
                  ? 'The receiver is waiting for its first committed batch. THOR Lens will activate that case for MCP automatically; no browser action is required.'
                  : info?.status_reason === 'blocked_by_active_import'
                    ? 'Automatic receiver activation is waiting for the current import to finish.'
                    : info?.status_reason === 'blocked_by_service_operation'
                      ? 'Automatic receiver activation is waiting for the current service operation to finish.'
                    : 'Activate or import a service case first. Connection details are available now, but evidence tools need an active MCP data source.'}
          </Alert>
        ) : null}

        {!info ? (
          <Alert color="gray" variant="light" icon={<IconPlugConnected size={17} />}>
            This THOR Lens server did not report MCP status metadata. The endpoint below uses the
            current browser address as a local fallback; verify it if the service is behind a proxy.
          </Alert>
        ) : null}

        <SimpleGrid
          type="container"
          cols={{ base: 1, '360px': 2, '560px': 3, '820px': 5 }}
          spacing="sm"
        >
          <Paper p="sm" bg="dark.8" withBorder>
            <Text size="xs" c="dimmed">MCP data source</Text>
            <Text size="sm" fw={700} mt={4} truncate title={activeCase || 'No active case'}>
              {activeCase || 'No active case'}
            </Text>
            {info && (info.active_requests !== undefined || info.active_agent_runs !== undefined) ? (
              <Text size="xs" c="dimmed" mt={3}>
                {(info.active_requests ?? 0).toLocaleString()} active MCP{' '}
                {(info.active_requests ?? 0) === 1 ? 'request' : 'requests'} ·{' '}
                {(info.active_agent_runs ?? 0).toLocaleString()} running AI{' '}
                {(info.active_agent_runs ?? 0) === 1 ? 'worker' : 'workers'}
              </Text>
            ) : null}
          </Paper>
          <Paper p="sm" bg="dark.8" withBorder>
            <Text size="xs" c="dimmed">Case binding</Text>
            <Text size="sm" fw={700} mt={4}>{bindingLabel}</Text>
          </Paper>
          <Paper p="sm" bg="dark.8" withBorder>
            <Text size="xs" c="dimmed">Transport</Text>
            <Text size="sm" fw={700} mt={4}>{displayTransport(info?.transport)}</Text>
          </Paper>
          <Paper p="sm" bg="dark.8" withBorder>
            <Text size="xs" c="dimmed">Authentication</Text>
            <Text size="sm" fw={700} mt={4}>{displayAuthentication(info?.authentication)}</Text>
          </Paper>
          <Paper p="sm" bg="dark.8" withBorder>
            <Text size="xs" c="dimmed">Reachability</Text>
            <Text size="sm" fw={700} mt={4}>{localOnly ? 'This system only' : 'Network reachable'}</Text>
          </Paper>
        </SimpleGrid>

        <Box>
          <Text size="sm" fw={700} mb={6}>MCP endpoint</Text>
          <Paper p="sm" bg="dark.9" withBorder>
            <Group justify="space-between" wrap="nowrap" gap="sm">
              <Text component="code" size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>
                {endpoint}
              </Text>
              <CopyButton value={endpoint} timeout={1800}>
                {({ copied, copy }) => (
                  <Tooltip label={copied ? 'Copied' : 'Copy endpoint'} withArrow>
                    <ActionIcon
                      type="button"
                      variant="light"
                      color={copied ? 'green' : 'forensicBlue'}
                      onClick={copy}
                      aria-label={copied ? 'MCP endpoint copied' : 'Copy MCP endpoint'}
                    >
                      {copied ? <IconCheck size={16} /> : <IconCopy size={16} />}
                    </ActionIcon>
                  </Tooltip>
                )}
              </CopyButton>
            </Group>
          </Paper>
          {localOnly ? (
            <Text size="xs" c="dimmed" mt={6}>
              This address is intended for an AI client running on the same system as THOR Lens.
            </Text>
          ) : null}
        </Box>

        <Box>
          <Group justify="space-between" align="flex-end" gap="sm" mb="xs" wrap="wrap">
            <Box>
              <Text size="sm" fw={700}>Add THOR Lens to your client</Text>
              <Text size="xs" c="dimmed" mt={2}>Choose a client, then copy its setup command or configuration.</Text>
            </Box>
            <SegmentedControl
              size="xs"
              value={client}
              onChange={(value) => setClient(value as MCPClient)}
              data={[
                { label: 'Codex', value: 'codex' },
                { label: 'Claude Code', value: 'claude' },
                { label: 'Generic', value: 'generic' },
              ]}
              aria-label="AI client"
            />
          </Group>
          <Paper p="sm" bg="dark.9" withBorder>
            <Group justify="space-between" wrap="nowrap" gap="sm" align="flex-start">
              <Text
                component="pre"
                size="sm"
                ff="monospace"
                style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere', flex: 1 }}
              >
                {snippet}
              </Text>
              <CopyButton value={snippet} timeout={1800}>
                {({ copied, copy }) => (
                  <Button
                    type="button"
                    size="compact-xs"
                    variant="light"
                    color={copied ? 'green' : 'forensicBlue'}
                    leftSection={copied ? <IconCheck size={14} /> : <IconCopy size={14} />}
                    onClick={copy}
                  >
                    {copied ? 'Copied' : 'Copy'}
                  </Button>
                )}
              </CopyButton>
            </Group>
          </Paper>
        </Box>

        <Box>
          <Button
            type="button"
            variant="subtle"
            color="forensicBlue"
            leftSection={<IconTerminal2 size={16} />}
            rightSection={(
              <IconChevronDown
                size={14}
                style={{ transform: remoteOpen ? 'rotate(180deg)' : undefined }}
              />
            )}
            onClick={() => setRemoteOpen((open) => !open)}
            aria-expanded={remoteOpen}
            aria-controls="mcp-remote-connection-guide"
          >
            Connect from another system
          </Button>
          <Collapse in={remoteOpen}>
            <Paper id="mcp-remote-connection-guide" p="md" mt="xs" bg="dark.8" withBorder>
              <Stack gap="md">
                <Box>
                  <Group gap="xs" mb={4}>
                    <Text size="sm" fw={700}>Open an SSH tunnel</Text>
                    <Badge size="xs" variant="light" color="forensicBlue">
                      {localOnly ? 'Recommended for remote access' : 'Encrypted option'}
                    </Badge>
                  </Group>
                  <Text size="xs" c="dimmed">
                    Run the command on the system where Codex, Claude Code, or another MCP client
                    will run. The tunnel makes the local-only MCP endpoint available there without
                    exposing THOR Lens to the network.
                  </Text>
                </Box>

                <SimpleGrid cols={{ base: 1, sm: 3 }} spacing="sm">
                  <TextInput
                    label="SSH user"
                    description="Account used to log in to the THOR Lens system"
                    placeholder="analyst"
                    value={sshUser}
                    onChange={(event) => setSSHUser(event.currentTarget.value)}
                    error={sshUserValid ? undefined : 'Use letters, numbers, dot, underscore, or hyphen'}
                  />
                  <TextInput
                    label="THOR Lens host or IP"
                    description="Use the SSH-accessible system, not an internal container address"
                    placeholder="192.168.1.20 or thorlens-host"
                    value={sshHost}
                    onChange={(event) => setSSHHost(event.currentTarget.value)}
                    error={sshHostValid ? undefined : 'Enter a hostname or IP address without spaces'}
                  />
                  <TextInput
                    label="Local tunnel port"
                    description="Change this if the suggested port is already in use"
                    placeholder={tunnel.port}
                    value={localTunnelPort}
                    onChange={(event) => setLocalTunnelPort(event.currentTarget.value)}
                    error={localTunnelPortValid ? undefined : 'Enter a port from 1 to 65535'}
                  />
                </SimpleGrid>

                <Group justify="space-between" align="center" gap="sm" wrap="wrap">
                  <Text size="xs" c="dimmed">
                    Choose a one-time command or a reusable entry for <Text span ff="monospace">~/.ssh/config</Text>.
                  </Text>
                  <SegmentedControl
                    size="xs"
                    value={remoteGuide}
                    onChange={(value) => setRemoteGuide(value as RemoteGuide)}
                    data={[
                      { label: 'One-time command', value: 'command' },
                      { label: 'SSH config', value: 'config' },
                    ]}
                    aria-label="Remote connection instructions"
                  />
                </Group>

                <Paper p="sm" bg="dark.9" withBorder>
                  <Group justify="space-between" wrap="nowrap" gap="sm" align="flex-start">
                    <Text
                      component="pre"
                      size="sm"
                      ff="monospace"
                      style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere', flex: 1 }}
                    >
                      {remoteGuide === 'command' ? sshCommand : sshConfig}
                    </Text>
                    <CopyButton value={remoteGuide === 'command' ? sshCommand : sshConfig} timeout={1800}>
                      {({ copied, copy }) => (
                        <Button
                          type="button"
                          size="compact-xs"
                          variant="light"
                          color={copied ? 'green' : 'forensicBlue'}
                          leftSection={copied ? <IconCheck size={14} /> : <IconCopy size={14} />}
                          onClick={copy}
                          disabled={!sshValuesValid}
                        >
                          {copied ? 'Copied' : 'Copy'}
                        </Button>
                      )}
                    </CopyButton>
                  </Group>
                </Paper>

                {remoteGuide === 'config' ? (
                  <Text size="xs" c="dimmed">
                    Save this entry, then open the tunnel with <Text span ff="monospace">ssh -N thor-lens</Text>.
                  </Text>
                ) : null}

                <Box>
                  <Text size="xs" fw={700} mb={5}>MCP endpoint after the tunnel is open</Text>
                  <Paper p="xs" bg="dark.9" withBorder>
                    <Group justify="space-between" wrap="nowrap" gap="sm">
                      <Text component="code" size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>
                        {tunnelLocalEndpoint}
                      </Text>
                      <CopyButton value={tunnelLocalEndpoint} timeout={1800}>
                        {({ copied, copy }) => (
                          <Tooltip label={copied ? 'Copied' : 'Copy tunnel endpoint'} withArrow>
                            <ActionIcon
                              type="button"
                              variant="light"
                              color={copied ? 'green' : 'forensicBlue'}
                              onClick={copy}
                              disabled={!localTunnelPortValid}
                              aria-label={copied ? 'Tunnel endpoint copied' : 'Copy tunnel endpoint'}
                            >
                              {copied ? <IconCheck size={16} /> : <IconCopy size={16} />}
                            </ActionIcon>
                          </Tooltip>
                        )}
                      </CopyButton>
                    </Group>
                  </Paper>
                </Box>
              </Stack>
            </Paper>
          </Collapse>
        </Box>

        <Box>
          <Text size="sm" fw={700} mb="xs">What an AI assistant can do</Text>
          <SimpleGrid cols={{ base: 1, sm: 2 }} spacing="sm">
            <CapabilityGroup
              icon={<IconDatabaseSearch size={16} />}
              title="Case and evidence context"
              description="Understand the active case, scans, hosts, important findings, and surrounding timeline evidence."
            />
            <CapabilityGroup
              icon={<IconChartBar size={16} />}
              title="Multi-host population analysis"
              description="Measure prevalence and distributions while keeping receiving and completed scans distinct."
            />
            <CapabilityGroup
              icon={<IconBinaryTree size={16} />}
              title="Forensic relationships"
              description="Pivot between related processes, files, registry activity, entities, and nearby events."
            />
            <CapabilityGroup
              icon={<IconTags size={16} />}
              title="Analyst workflow"
              description="Work with tags, comments, bookmarks, selections, and other investigation annotations."
            />
          </SimpleGrid>
        </Box>

        <Box>
          <Button
            type="button"
            variant="subtle"
            color="gray"
            leftSection={<IconPlugConnected size={15} />}
            rightSection={(
              <IconChevronDown
                size={14}
                style={{ transform: toolsOpen ? 'rotate(180deg)' : undefined }}
              />
            )}
            onClick={() => setToolsOpen((open) => !open)}
            aria-expanded={toolsOpen}
            aria-controls="mcp-tool-discovery-summary"
          >
            How tool discovery works
          </Button>
          <Collapse in={toolsOpen}>
            <Paper id="mcp-tool-discovery-summary" p="sm" mt="xs" bg="dark.8" withBorder>
              <Group gap="sm" wrap="nowrap" align="flex-start">
                <IconTerminal2 size={17} style={{ flexShrink: 0, marginTop: 2 }} />
                <Box>
                  <Text size="sm">
                    After connecting, the MCP client asks THOR Lens for its current tool and resource
                    definitions. You do not need to paste a tool list into the agent prompt.
                  </Text>
                  <Text size="xs" c="dimmed" mt={5}>
                    {reportedCapabilities
                      ? `This server currently reports ${reportedCapabilities}. The exact set can change with the THOR Lens version and active case.`
                      : 'The server reports the exact tool set during connection. Counts are unavailable until this THOR Lens version exposes MCP status metadata.'}
                  </Text>
                </Box>
              </Group>
            </Paper>
          </Collapse>
        </Box>

        {info?.server_name || info?.version ? (
          <Text size="xs" c="dimmed">
            {info.server_name || 'THOR Lens MCP'}{info.version ? ` · version ${info.version}` : ''}
          </Text>
        ) : null}
      </Stack>
    </Paper>
  );
}
