import {
  ActionIcon,
  Alert,
  Badge,
  Box,
  Button,
  Collapse,
  Group,
  Paper,
  SimpleGrid,
  Stack,
  Tabs,
  Text,
  Tooltip,
} from '@mantine/core';
import {
  IconAlertTriangle,
  IconCheck,
  IconChevronDown,
  IconCopy,
} from '@tabler/icons-react';
import { useEffect, useRef, useState } from 'react';
import type { NetworkIngestResponse } from '../api/types';
import { formatCount } from '../utils/format';
import {
  isLoopbackEndpoint,
  isUnrestrictedSourceNetwork,
  thorSenderInstructions,
  withoutTransportScheme,
  type SenderPlatform,
} from '../utils/ingestView';

// The Receiver panel's collection setup: the THOR sender command for each
// source platform, the receiver address to copy, and the receiver's
// read-only settings.


type CopyTarget = 'address' | SenderPlatform;
type CopyFeedback = { target: CopyTarget; status: 'copied' | 'failed' } | null;

const SENDER_PLATFORMS: Array<{ value: SenderPlatform; label: string }> = [
  { value: 'linux', label: 'Linux' },
  { value: 'windows', label: 'Windows' },
  { value: 'macos', label: 'macOS' },
];

export function CollectionSetupCard({
  ingestResponse,
  destinationCase,
  onAnnounce,
  showAddress = true,
}: {
  ingestResponse: NetworkIngestResponse;
  destinationCase?: string;
  onAnnounce: (message: string) => void;
  // The receiver's address, transmission and source access above the
  // command. The start page shows them on its connection card instead.
  showAddress?: boolean;
}) {
  const [copyFeedback, setCopyFeedback] = useState<CopyFeedback>(null);
  const [receiverSettingsOpen, setReceiverSettingsOpen] = useState(false);
  const copyStatusTimerRef = useRef<number | null>(null);
  const snapshot = ingestResponse.session;
  const state = snapshot?.lifecycle;
  const senderInstructions = thorSenderInstructions(ingestResponse, snapshot);
  const senderEndpoint = ingestResponse.sender_address
    || (ingestResponse.display_address
      ? withoutTransportScheme(ingestResponse.display_address)
      : undefined)
    || ingestResponse.listen_address
    || snapshot?.listen_address;
  const listenerAddress = ingestResponse.listen_address || snapshot?.listen_address;
  const transmissionLabel = senderInstructions?.protocol === 'TCPTLS'
    || ingestResponse.transport?.toLowerCase() === 'tls'
    ? 'TCP with TLS encryption'
    : 'TCP without TLS encryption';
  const allowedSenderCIDRs = ingestResponse.allowed_sender_cidrs ?? [];
  const allowedSenderLabel = allowedSenderCIDRs.length > 0
    ? allowedSenderCIDRs.join(', ')
    : isLoopbackEndpoint(listenerAddress)
      ? 'Local machine only'
      : 'Not reported';
  const allowedSenderSummary = allowedSenderCIDRs.length > 0
    ? `${allowedSenderCIDRs[0]}${allowedSenderCIDRs.length > 1 ? ` +${allowedSenderCIDRs.length - 1}` : ''}`
    : allowedSenderLabel;
  const unrestrictedSourceAccess = allowedSenderCIDRs.some(isUnrestrictedSourceNetwork);
  const sourceAccessSummary = unrestrictedSourceAccess
    ? 'Any reachable source'
    : allowedSenderSummary;
  const displayedEndpoint = senderInstructions
    ? `${senderInstructions.protocol === 'TCPTLS' ? 'tls' : 'tcp'}://${senderInstructions.endpoint}`
    : undefined;

  useEffect(() => () => {
    if (copyStatusTimerRef.current !== null) {
      window.clearTimeout(copyStatusTimerRef.current);
    }
  }, []);

  const handleCopy = async (value: string, target: CopyTarget) => {
    if (copyStatusTimerRef.current !== null) window.clearTimeout(copyStatusTimerRef.current);
    try {
      await navigator.clipboard.writeText(value);
      setCopyFeedback({ target, status: 'copied' });
      onAnnounce(target === 'address' ? 'Receiver address copied.' : 'THOR command copied.');
    } catch {
      setCopyFeedback({ target, status: 'failed' });
    }
    copyStatusTimerRef.current = window.setTimeout(() => setCopyFeedback(null), 3_000);
  };

  return (
    <Paper
      component="section"
      p={{ base: 'sm', sm: 'md' }}
      bg="dark.8"
      withBorder
      aria-labelledby="network-collection-setup-heading"
      style={{ borderTop: '2px solid var(--mantine-color-forensicBlue-6)' }}
    >
      <Stack gap="md">
        <Group justify="space-between" align="flex-start" gap="md" wrap="wrap">
          <Box style={{ minWidth: 0 }}>
            <Text id="network-collection-setup-heading" size="sm" fw={700}>
              Send THOR scans to this receiver
            </Text>
            {state === 'published' ? (
              <Text size="xs" c="dimmed" mt={3}>
                This receiver is stopped. These are the collection settings used for the sealed case.
              </Text>
            ) : null}
          </Box>
          <Badge color="gray" variant="light" size="sm">Configured at startup</Badge>
        </Group>

        {showAddress ? (
        <SimpleGrid cols={{ base: 1, sm: 3 }} spacing="sm">
          <Box style={{ minWidth: 0 }}>
            <Text size="xs" c="dimmed">Receiver address</Text>
            <Group gap={6} wrap="nowrap">
              <Text
                size="md"
                fw={600}
                ff="monospace"
                truncate
                title={displayedEndpoint || 'Not reported'}
              >
                {displayedEndpoint || 'Not reported'}
              </Text>
              {displayedEndpoint ? (
                <Tooltip label={senderInstructions?.usesPlaceholder
                  ? 'Configure a reachable sender address to make this target copy-ready.'
                  : copyFeedback?.target === 'address' && copyFeedback.status === 'copied'
                    ? 'Copied'
                    : 'Copy receiver address'}>
                  <span>
                    <ActionIcon
                      size="sm"
                      variant="subtle"
                      color={copyFeedback?.target === 'address' && copyFeedback.status === 'copied'
                        ? 'green'
                        : copyFeedback?.target === 'address' && copyFeedback.status === 'failed'
                          ? 'red'
                          : 'gray'}
                      disabled={senderInstructions?.usesPlaceholder}
                      onClick={() => void handleCopy(displayedEndpoint, 'address')}
                      aria-label="Copy THOR sender target"
                    >
                      {copyFeedback?.target === 'address' && copyFeedback.status === 'copied'
                        ? <IconCheck size={14} />
                        : <IconCopy size={14} />}
                    </ActionIcon>
                  </span>
                </Tooltip>
              ) : null}
            </Group>
          </Box>
          <Box>
            <Text size="xs" c="dimmed">Transmission</Text>
            <Text size="sm">{transmissionLabel}</Text>
          </Box>
          <Box>
            <Text size="xs" c="dimmed">Source access</Text>
            <Text size="sm" c={unrestrictedSourceAccess ? 'orange.3' : undefined}>
              {sourceAccessSummary}
            </Text>
          </Box>
        </SimpleGrid>
        ) : null}

        {senderInstructions?.usesPlaceholder ? (
          <Group gap={6} wrap="nowrap" align="flex-start" mt={-8}>
            <IconAlertTriangle size={14} color="var(--mantine-color-orange-4)" style={{ flexShrink: 0, marginTop: 2 }} />
            <Text size="xs" c="orange.3">
              Put the name or IP address under which the source systems reach this system in place of{' '}
              <Text component="code" inherit>&lt;THOR_LENS_HOST&gt;</Text>. The receiver listens on every
              interface of its system, so THOR Lens cannot name the address; start it with{' '}
              <Text component="code" inherit>--public-host name</Text> or{' '}
              <Text component="code" inherit>--ingest-sender-address host:port</Text>{' '}
              to show a complete, copy-ready command.
            </Text>
          </Group>
        ) : null}
        {senderInstructions ? (
          <Box>
            {/* With the address above, the command has a heading of its
                own; without it the card's heading is the command's. */}
            {showAddress ? <Text size="xs" fw={700}>THOR sender command</Text> : null}
            <Text size="xs" c={state === 'published' ? 'orange.3' : 'dimmed'} mt={showAddress ? 2 : 0}>
              {state === 'published'
                ? 'This receiver is stopped. Restart it before using one of these commands.'
                : 'Choose the source operating system and run the command from the THOR installation directory.'}
            </Text>
            <Tabs defaultValue="linux" mt="xs" keepMounted={false}>
              <Tabs.List>
                {SENDER_PLATFORMS.map((platform) => (
                  <Tabs.Tab key={platform.value} value={platform.value}>
                    {platform.label}
                  </Tabs.Tab>
                ))}
              </Tabs.List>
              {SENDER_PLATFORMS.map((platform) => {
                const copied = copyFeedback?.target === platform.value
                  && copyFeedback.status === 'copied';
                const copyFailed = copyFeedback?.target === platform.value
                  && copyFeedback.status === 'failed';
                const command = senderInstructions.commands[platform.value];
                return (
                  <Tabs.Panel key={platform.value} value={platform.value} pt="xs">
                    <Paper p="sm" bg="dark.9" withBorder>
                      <Group justify="space-between" align="flex-start" gap="sm" wrap="nowrap">
                        <Text
                          component="code"
                          size="sm"
                          ff="monospace"
                          style={{ overflowWrap: 'anywhere' }}
                        >
                          {command}
                        </Text>
                        <Tooltip label={senderInstructions.usesPlaceholder
                          ? 'Configure a reachable sender address to make this command copy-ready.'
                          : copied
                            ? 'Copied'
                            : `Copy ${platform.label} THOR command`}>
                          <span>
                            <ActionIcon
                              variant="light"
                              color={copied ? 'green' : copyFailed ? 'red' : 'forensicBlue'}
                              disabled={senderInstructions.usesPlaceholder}
                              onClick={() => void handleCopy(command, platform.value)}
                              aria-label={`Copy ${platform.label} THOR sender command`}
                            >
                              {copied ? <IconCheck size={15} /> : <IconCopy size={15} />}
                            </ActionIcon>
                          </span>
                        </Tooltip>
                      </Group>
                    </Paper>
                    <Text size="xs" c="dimmed" mt={4}>
                      {platform.value === 'windows'
                        ? 'Run from an elevated Windows terminal.'
                        : `Run with administrative privileges on ${platform.label}.`}
                    </Text>
                  </Tabs.Panel>
                );
              })}
            </Tabs>
            <Text size="xs" c="dimmed" mt={5}>
              Keep any normal scan options; <Text component="code" inherit>--remote-log</Text>{' '}
              only adds this receiver as an output target.
            </Text>
          </Box>
        ) : null}

        <Box>
          <Group justify="space-between" align="center" gap="sm" wrap="wrap">
            <Text size="xs" c="dimmed">
              Destination case:{' '}
              <Text component="code" inherit>{destinationCase || 'Not available'}</Text>
            </Text>
            <Button
              type="button"
              variant="subtle"
              color="gray"
              size="xs"
              rightSection={(
                <IconChevronDown
                  size={14}
                  style={{ transform: receiverSettingsOpen ? 'rotate(180deg)' : undefined }}
                />
              )}
              onClick={() => setReceiverSettingsOpen((open) => !open)}
              aria-expanded={receiverSettingsOpen}
              aria-controls="network-receiver-settings"
            >
              {receiverSettingsOpen ? 'Hide technical settings' : 'Show technical settings'}
            </Button>
          </Group>
          <Collapse in={receiverSettingsOpen}>
            <Box id="network-receiver-settings" mt="sm">
              {unrestrictedSourceAccess ? (
                <Alert color="orange" variant="light" icon={<IconAlertTriangle size={16} />} p="xs" mb="sm">
                  <Text size="xs">
                    <Text component="span" inherit fw={700}>Any reachable source can connect.</Text>{' '}
                    Sender identity is not authenticated. Restrict access with{' '}
                    <Text component="code" inherit>--ingest-allow-cidr &lt;CIDR&gt;</Text>, for example{' '}
                    <Text component="code" inherit>--ingest-allow-cidr 192.168.178.0/24</Text>.
                  </Text>
                </Alert>
              ) : null}
              <SimpleGrid
                cols={{ base: 1, sm: 2 }}
                spacing={{ base: 'xs', sm: 'sm' }}
              >
                <Box>
                  <Text size="xs" c="dimmed">Listen address</Text>
                  <Text size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>
                    {listenerAddress || 'Not reported'}
                  </Text>
                </Box>
                <Box>
                  <Text size="xs" c="dimmed">THOR sender target</Text>
                  <Text size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>
                    {senderInstructions?.endpoint || senderEndpoint || 'Not reported'}
                  </Text>
                </Box>
                <Box>
                  <Text size="xs" c="dimmed">Allowed source networks</Text>
                  <Text size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>
                    {allowedSenderLabel}
                  </Text>
                </Box>
                <Box>
                  <Text size="xs" c="dimmed">Zone-less log timestamp timezone</Text>
                  <Text size="sm" ff="monospace">
                    {ingestResponse.log_timezone || 'Not reported'}
                  </Text>
                </Box>
                <Box>
                  <Text size="xs" c="dimmed">Concurrent sender limit</Text>
                  <Text size="sm" ff="monospace">
                    {ingestResponse.max_connections === undefined
                      ? 'Not reported'
                      : formatCount(ingestResponse.max_connections)}
                  </Text>
                </Box>
              </SimpleGrid>
              {listenerAddress && senderEndpoint && listenerAddress !== senderEndpoint ? (
                <Text size="xs" c="dimmed" mt="sm">
                  The receiver listens on <Text component="code" inherit>{listenerAddress}</Text>{' '}
                  and advertises <Text component="code" inherit>{senderEndpoint}</Text> to source systems.
                </Text>
              ) : null}
              <Text size="xs" c="dimmed" mt="sm">
                These settings are read-only while the service is running. Source-network filtering
                restricts connection addresses; it does not authenticate senders.
              </Text>
            </Box>
          </Collapse>
        </Box>

        {copyFeedback?.target === 'address' && copyFeedback.status === 'failed' ? (
          <Text size="xs" c="red.4" role="alert">
            The address could not be copied automatically. Select and copy it manually.
          </Text>
        ) : null}
        {copyFeedback?.target !== 'address' && copyFeedback?.status === 'failed' ? (
          <Text size="xs" c="red.4" role="alert">
            The command could not be copied automatically. Select and copy it manually.
          </Text>
        ) : null}
      </Stack>
    </Paper>
  );
}
