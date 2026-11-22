import { useId } from 'react';
import { Badge, Box, Group, Stack, Text } from '@mantine/core';
import { IconCloud, IconShield } from '@tabler/icons-react';
import type { RunDestination } from '../utils/agentDestination';

// Where the run sends the case's evidence: the provider and model, the
// endpoint's host, whether it is local or cloud, and what is redacted.
export function EvidenceDestination({ destination }: { destination: Extract<RunDestination, { ready: true }> }) {
  const { provider, model, host, local, redacted, sentAsIs } = destination;
  const headingId = useId();
  return (
    <Box
      role="group"
      aria-labelledby={headingId}
      p="sm"
      style={{
        background: local ? 'var(--mantine-color-forensicBlue-light)' : 'var(--mantine-color-orange-light)',
        borderRadius: 'var(--mantine-radius-sm)',
      }}
    >
      <Group gap={6} mb={6} wrap="nowrap">
        {local ? <IconShield size={16} /> : <IconCloud size={16} />}
        <Text id={headingId} size="sm" fw={600}>Where evidence goes</Text>
      </Group>
      <Stack gap={4}>
        <Text size="sm" fw={500}>{`Provider: ${provider}${model ? ` · ${model}` : ''}`}</Text>
        <Group gap="xs">
          <Text size="sm">{`Endpoint: ${host}`}</Text>
          <Badge variant="light" color={local ? 'forensicGreen' : 'orange'} tt="none">
            {local ? 'Local endpoint' : 'Cloud endpoint'}
          </Badge>
        </Group>
        <Text size="sm">
          {local
            ? `Evidence from this case goes to ${host}, on this machine or its private network.`
            : `Evidence from this case leaves this machine for ${host}.`}
        </Text>
        <Text size="sm">
          {`Redacted: ${redacted.length > 0 ? redacted.join(', ') : 'nothing'}.`
            + (sentAsIs.length > 0 ? ` Sent as they are: ${sentAsIs.join(', ')}.` : '')}
        </Text>
        <Text size="xs" c="dimmed">
          Local means localhost or a loopback, private or link-local address (127.0.0.0/8, ::1, 10.0.0.0/8,
          172.16.0.0/12, 192.168.0.0/16, fc00::/7); any other host counts as cloud. Change the provider and
          redaction in Configure LLM.
        </Text>
      </Stack>
    </Box>
  );
}
