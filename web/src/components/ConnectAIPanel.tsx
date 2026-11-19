import {
  Alert,
  Badge,
  Box,
  Button,
  Collapse,
  Group,
  Paper,
  SegmentedControl,
  SimpleGrid,
  Stack,
  Text,
  TextInput,
  ThemeIcon,
  Title,
} from '@mantine/core';
import {
  IconAlertTriangle,
  IconBinaryTree,
  IconBook,
  IconChartBar,
  IconChevronDown,
  IconDatabaseSearch,
  IconPlugConnected,
  IconRobot,
  IconTags,
  IconTerminal2,
} from '@tabler/icons-react';
import { useState } from 'react';
import type { MCPInfo } from '../api/types';
import { displayTransport, isLoopbackHost, mcpConnection } from '../utils/mcpEndpoint';
import { mcpActivity, mcpBindingLabel, mcpStatus } from '../utils/mcpStatus';
import { AccessTokenField } from './AccessTokenField';
import { CopyField } from './CopyField';
import { Disclosure } from './Disclosure';
import { RoleAlert } from './RoleAlert';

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

// ssh takes an IPv6 address without the brackets of a URL host: it keeps
// them in `ssh 'user@[2001:db8::1]'` and in a HostName, and then the name
// does not resolve.
function sshHostName(value: string): string {
  const host = value.trim();
  const bracketed = /^\[(.*)\]$/.exec(host);
  return bracketed ? bracketed[1] : host;
}

function initialSSHHost(): string {
  const hostname = window.location.hostname.trim();
  return hostname && !isLoopbackHost(hostname) ? sshHostName(hostname) : '';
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

function displayAuthentication(value: string | undefined): string {
  if (!value) return 'Not reported';
  if (value.toLowerCase() === 'none') return 'None';
  if (value.toLowerCase() === 'token') return 'Access token';
  return value.replace(/[-_]/g, ' ');
}

// The client reads the access token from this variable, so that neither this
// page nor a copied command holds the token itself.
const ACCESS_TOKEN_VARIABLE = 'THORLENS_AUTH_TOKEN';

function clientSnippet(client: MCPClient, endpoint: string, needsToken: boolean): string {
  switch (client) {
    case 'codex':
      return needsToken
        ? `codex mcp add thor-lens --url ${endpoint} --bearer-token-env-var ${ACCESS_TOKEN_VARIABLE}`
        : `codex mcp add thor-lens --url ${endpoint}`;
    case 'claude':
      // Single quotes keep the reference, which Claude Code resolves when it
      // connects, out of the shell's hands and the token out of .mcp.json.
      return needsToken
        ? `claude mcp add --transport http --scope project thor-lens ${endpoint} --header 'Authorization: Bearer \${${ACCESS_TOKEN_VARIABLE}}'`
        : `claude mcp add --transport http --scope project thor-lens ${endpoint}`;
    case 'generic':
      return JSON.stringify({
        mcpServers: {
          'thor-lens': {
            type: 'http',
            url: endpoint,
            ...(needsToken ? { headers: { Authorization: `Bearer \${${ACCESS_TOKEN_VARIABLE}}` } } : {}),
          },
        },
      }, null, 2);
  }
}

interface SetupStepProps {
  number: number;
  title: string;
  description: React.ReactNode;
  // A control that belongs to the step's heading, such as a choice.
  aside?: React.ReactNode;
  children?: React.ReactNode;
}

// One numbered step of connecting a client.
function SetupStep({ number, title, description, aside, children }: SetupStepProps) {
  return (
    <Group component="section" gap="md" wrap="nowrap" align="flex-start" aria-label={`Step ${number}: ${title}`}>
      <ThemeIcon size={28} radius="xl" variant="light" color="forensicPurple" style={{ flexShrink: 0 }}>
        <Text size="sm" fw={700} aria-hidden="true">{number}</Text>
      </ThemeIcon>
      <Box style={{ flex: 1, minWidth: 0 }}>
        <Group justify="space-between" align="flex-end" gap="sm" mb={children ? 'xs' : 0} wrap="wrap">
          <Box>
            <Text size="sm" fw={700}>{title}</Text>
            <Text size="xs" c="dimmed" mt={2}>{description}</Text>
          </Box>
          {aside}
        </Group>
        {children}
      </Box>
    </Group>
  );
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
  const [remoteOpen, setRemoteOpen] = useState(false);
  const [remoteGuide, setRemoteGuide] = useState<RemoteGuide>('command');
  const [sshUser, setSSHUser] = useState('');
  const [sshHost, setSSHHost] = useState(initialSSHHost);
  const [localTunnelPort, setLocalTunnelPort] = useState('');
  const { endpoint, localOnly, needsToken, loopbackForRemote } = mcpConnection(info);
  const activeCase = info?.active_case?.trim() || activeCaseName?.trim() || '';
  const explicitlyDisabled = info?.enabled === false;
  const waitingForReceiverData = info?.status_reason === 'waiting_for_first_batch';
  const activationFailed = info?.status_reason === 'activation_failed';
  const deliberatelyDeactivated = info?.status_reason === 'deactivated';
  const availability = mcpStatus(info, activeCaseName);
  const bindingLabel = mcpBindingLabel(info);
  const activity = mcpActivity(info);
  const snippet = clientSnippet(client, endpoint, needsToken);
  const tunnel = tunnelEndpointDetails(endpoint);
  const requestedLocalPort = localTunnelPort.trim() || tunnel.port;
  const parsedLocalPort = Number(requestedLocalPort);
  const localTunnelPortValid = /^\d+$/.test(requestedLocalPort)
    && parsedLocalPort >= 1
    && parsedLocalPort <= 65535;
  const sshUserName = sshUser.trim();
  const sshHostAddress = sshHostName(sshHost);
  const sshUserValue = sshUserName || '<SSH_USER>';
  const sshHostValue = sshHostAddress || '<THOR_LENS_HOST>';
  const sshUserValid = !sshUserName || /^[A-Za-z0-9._-]+$/.test(sshUserName);
  const sshHostValid = !sshHostAddress || /^[A-Za-z0-9._:%-]+$/.test(sshHostAddress);
  const sshValuesValid = localTunnelPortValid && sshUserValid && sshHostValid;
  // A command with a placeholder would be pasted as a valid but wrong entry.
  const missingSSHFields = [
    sshUserName ? null : 'SSH user',
    sshHostAddress ? null : 'THOR Lens host',
  ].filter(Boolean).join(' and ');
  const sshGuideNoun = remoteGuide === 'command' ? 'command' : 'entry';
  const sshCopyBlocked = missingSSHFields
    ? `Enter the ${missingSSHFields} to make this ${sshGuideNoun} copy-ready.`
    : sshValuesValid
      ? undefined
      : `Correct the connection details above to make this ${sshGuideNoun} copy-ready.`;
  const tunnelLocalEndpoint = `${tunnel.protocol}//127.0.0.1:${requestedLocalPort}${tunnel.path}`;
  const tunnelSnippet = clientSnippet(client, tunnelLocalEndpoint, needsToken);
  const tunnelCopyBlocked = localTunnelPortValid
    ? undefined
    : 'Enter a valid local tunnel port to make this copy-ready.';
  const snippetLabel = client === 'generic' ? 'client configuration' : 'client setup command';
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
            Codex, Claude Code, or another MCP client investigates the current case with
            THOR Lens tools.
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
          <RoleAlert
            color={activationFailed ? 'red' : deliberatelyDeactivated ? 'orange' : 'blue'}
            variant="light"
            icon={activationFailed || deliberatelyDeactivated
              ? <IconAlertTriangle size={17} />
              : <IconBook size={17} />}
            role={activationFailed ? 'alert' : 'status'}
          >
            {activationFailed
              ? 'THOR Lens could not open the receiver case automatically. Review the service log before relying on AI queries.'
              : deliberatelyDeactivated
                ? 'The case was closed, so MCP has no data source. Open a case to restore access. Automatic receiver following stays paused until THOR Lens restarts.'
                : waitingForReceiverData
                  ? 'The receiver is waiting for its first committed batch. THOR Lens will open that case for MCP automatically; no browser action is required.'
                  : info?.status_reason === 'blocked_by_active_import'
                    ? 'Opening the receiver case automatically waits for the current import to finish.'
                    : info?.status_reason === 'blocked_by_service_operation'
                      ? 'Opening the receiver case automatically waits for the current service operation to finish.'
                    : 'Open or import a case first. Connection details are available now, but evidence tools need an open case.'}
          </RoleAlert>
        ) : null}

        {!info ? (
          <Alert color="gray" variant="light" icon={<IconPlugConnected size={17} />}>
            This THOR Lens server did not report MCP status metadata. The endpoint below uses the
            current browser address as a local fallback; verify it if the service is behind a proxy.
          </Alert>
        ) : null}

        <Box component="section" aria-label="MCP endpoint">
          <Text size="xs" c="dimmed" mb={5}>AI clients connect to</Text>
          <CopyField value={endpoint} label="MCP endpoint" p="xs" />
          <Text size="sm" mt={8}>
            {[
              displayTransport(info?.transport),
              needsToken ? 'Access token required' : 'No access token',
              localOnly ? 'This system only' : 'Reachable from the network',
            ].join(' · ')}
          </Text>
          {localOnly ? (
            <Text size="xs" c="dimmed" mt={4}>
              This address is intended for an AI client running on the same system as THOR Lens.
              From another system, open an SSH tunnel (below).
            </Text>
          ) : loopbackForRemote ? (
            <Text size="xs" c="dimmed" mt={4}>
              From another system, put this system&rsquo;s name or IP address in place of the host.
            </Text>
          ) : null}
        </Box>

        {needsToken ? (
          <SetupStep
            number={1}
            title="Put the access token into your terminal"
            description={(
              <>
                The setup command of the next step names only the environment variable{' '}
                <Text span ff="monospace">{ACCESS_TOKEN_VARIABLE}</Text>; the client reads the token from
                it each time it starts. This command sets the variable.
              </>
            )}
          >
            <AccessTokenField variable={ACCESS_TOKEN_VARIABLE} />
          </SetupStep>
        ) : null}

        <SetupStep
          number={needsToken ? 2 : 1}
          title="Add THOR Lens to your client"
          description="Choose a client, then run its setup command or add the configuration."
          aside={(
            <SegmentedControl
              size="xs"
              value={client}
              onChange={(value) => setClient(value as MCPClient)}
              data={[
                { label: 'Codex', value: 'codex' },
                { label: 'Claude Code', value: 'claude' },
                { label: 'Other client', value: 'generic' },
              ]}
              aria-label="AI client"
            />
          )}
        >
          <CopyField value={snippet} label={snippetLabel} block />
          {client === 'generic' ? (
            <Text size="xs" c="dimmed" mt={6}>
              Any MCP client that speaks Streamable HTTP can connect. It needs the endpoint above
              {needsToken ? (
                <>
                  {' '}and the request header{' '}
                  <Text span ff="monospace">Authorization: Bearer &lt;access token&gt;</Text>
                </>
              ) : null}
              ; where a client does not expand <Text span ff="monospace">{'${…}'}</Text> in its
              configuration, write the value in its place.
            </Text>
          ) : null}
        </SetupStep>

        <SetupStep
          number={needsToken ? 3 : 2}
          title="Check the connection"
          description={(
            <>
              Start the client{needsToken ? ' in the same terminal' : ''} and ask it, for example:{' '}
              <Text span fs="italic">“Use the THOR Lens tools and tell me which case is open.”</Text>{' '}
              The client discovers the tools itself.
              {needsToken ? (
                <>
                  {' '}If it reports that <Text span ff="monospace">{ACCESS_TOKEN_VARIABLE}</Text> is not
                  set, or that THOR Lens refused the request (401), the variable is missing in that
                  terminal: run the command of step 1 there and start the client again.
                </>
              ) : null}
            </>
          )}
        />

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
            {/* Closed, its fields are out of reach of the Tab key and screen readers. */}
            <Paper
              id="mcp-remote-connection-guide"
              p="md"
              mt="xs"
              bg="dark.8"
              withBorder
              aria-hidden={remoteOpen ? undefined : true}
              style={remoteOpen ? undefined : { visibility: 'hidden' }}
            >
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

                <CopyField
                  value={remoteGuide === 'command' ? sshCommand : sshConfig}
                  label={remoteGuide === 'command' ? 'SSH command' : 'SSH config entry'}
                  block
                  disabledReason={sshCopyBlocked}
                />

                {remoteGuide === 'config' ? (
                  <Text size="xs" c="dimmed">
                    Save this entry, then open the tunnel with <Text span ff="monospace">ssh -N thor-lens</Text>.
                  </Text>
                ) : null}

                <Box>
                  <Text size="xs" fw={700} mb={5}>MCP endpoint after the tunnel is open</Text>
                  <CopyField
                    value={tunnelLocalEndpoint}
                    label="tunnel endpoint"
                    p="xs"
                    disabledReason={tunnelCopyBlocked}
                  />
                </Box>

                <Box>
                  <Text size="xs" fw={700}>Add the tunnel endpoint to your client</Text>
                  <Text size="xs" c="dimmed" mt={2} mb={5}>
                    Use this on the system where the AI client runs. It follows the client chosen above.
                  </Text>
                  <CopyField
                    value={tunnelSnippet}
                    label={`tunnel ${snippetLabel}`}
                    block
                    disabledReason={tunnelCopyBlocked}
                  />
                </Box>
              </Stack>
            </Paper>
          </Collapse>
        </Box>

        <Disclosure label="Connection details and what a client can do">
          <Stack gap="lg">
            <Box>
              <Text size="sm" fw={700} mb="xs">Connection details</Text>
              <SimpleGrid
                type="container"
                cols={{ base: 1, '360px': 2, '560px': 3, '820px': 5 }}
                spacing="sm"
              >
                <Paper p="sm" bg="dark.8" withBorder>
                  <Text size="xs" c="dimmed">MCP data source</Text>
                  <Text size="sm" fw={700} mt={4} truncate title={activeCase || 'No case open'}>
                    {activeCase || 'No case open'}
                  </Text>
                  {activity ? <Text size="xs" c="dimmed" mt={3}>{activity}</Text> : null}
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
            </Box>

            <Box>
              <Text size="sm" fw={700} mb="xs">What an AI assistant can do</Text>
              <SimpleGrid cols={{ base: 1, sm: 2 }} spacing="sm">
                <CapabilityGroup
                  icon={<IconDatabaseSearch size={16} />}
                  title="Case and evidence context"
                  description="Understand the current case, scans, hosts, important findings, and surrounding timeline evidence."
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
              <Text size="sm" fw={700} mb={4}>How tool discovery works</Text>
              <Text size="sm">
                After connecting, the MCP client asks THOR Lens for its current tool and resource
                definitions. You do not need to paste a tool list into the agent prompt.
              </Text>
              <Text size="xs" c="dimmed" mt={5}>
                {reportedCapabilities
                  ? `This server currently reports ${reportedCapabilities}. The exact set can change with the THOR Lens version and the current case.`
                  : 'The server reports the exact tool set during connection. Counts are unavailable until this THOR Lens version exposes MCP status metadata.'}
              </Text>
            </Box>

            <Text size="xs" c="dimmed">
              {needsToken ? (
                <>
                  The access token is also in the start output of the service and in{' '}
                  <Text span ff="monospace">config/auth-token</Text> of its data directory. The AI workers
                  that run inside THOR Lens (Agents) need no setup: the service hands them the token.{' '}
                </>
              ) : null}
              {info?.server_name || info?.version
                ? `${info.server_name || 'THOR Lens MCP'}${info.version ? ` · version ${info.version}` : ''}`
                : null}
            </Text>
          </Stack>
        </Disclosure>
      </Stack>
    </Paper>
  );
}
