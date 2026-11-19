import { Badge, Box, Group, Paper, Stack, Text, ThemeIcon } from '@mantine/core';
import { IconAlertTriangle } from '@tabler/icons-react';
import { CopyField } from './CopyField';
import { Disclosure } from './Disclosure';

// One place where something connects to this service: the network receiver
// for THOR scans, or MCP for AI clients. It shows the address to connect to,
// whether it answers, and one line of what matters about it; figures and
// settings open under Details.
export function ConnectionCard({
  icon,
  color = 'forensicBlue',
  title,
  headingId,
  status,
  addressLabel,
  address,
  copyLabel,
  copyDisabledReason,
  unavailable,
  facts = [],
  notes = [],
  warning,
  actions,
  detailsLabel = 'Details',
  details,
}: {
  icon: React.ReactNode;
  color?: string;
  title: string;
  headingId: string;
  status?: { label: string; color: string };
  // What the address is for, such as "THOR sends scans to".
  addressLabel: string;
  address?: string;
  // Names the address on its copy control, such as "receiver address".
  copyLabel: string;
  copyDisabledReason?: string;
  // Shown in place of the address when there is none.
  unavailable?: React.ReactNode;
  // The few settings that decide how to connect, on one line.
  facts?: string[];
  // What else a reader needs before connecting, one line each.
  notes?: React.ReactNode[];
  warning?: React.ReactNode;
  actions?: React.ReactNode;
  detailsLabel?: string;
  details?: React.ReactNode;
}) {
  return (
    <Paper component="section" p="md" bg="dark.7" withBorder aria-labelledby={headingId}>
      <Stack gap="sm">
        <Group justify="space-between" align="center" gap="md" wrap="nowrap">
          <Group gap="sm" wrap="nowrap">
            <ThemeIcon variant="light" color={color} size="lg">{icon}</ThemeIcon>
            <Text id={headingId} fw={700}>{title}</Text>
          </Group>
          {status ? <Badge variant="light" color={status.color}>{status.label}</Badge> : null}
        </Group>

        {address ? (
          <Box>
            <Text size="xs" c="dimmed" mb={5}>{addressLabel}</Text>
            <CopyField value={address} label={copyLabel} p="xs" disabledReason={copyDisabledReason} />
          </Box>
        ) : unavailable ? (
          <Text size="sm" c="dimmed">{unavailable}</Text>
        ) : null}

        {facts.length > 0 ? (
          <Text size="sm">{facts.join(' · ')}</Text>
        ) : null}
        {notes.filter(Boolean).map((note, index) => (
          // The notes of a card keep their order.
          <Text key={index} size="xs" c="dimmed">{note}</Text>
        ))}
        {warning ? (
          <Group gap={6} wrap="nowrap" align="flex-start">
            <IconAlertTriangle size={14} color="var(--mantine-color-orange-4)" style={{ flexShrink: 0, marginTop: 2 }} />
            <Text size="xs" c="orange.3">{warning}</Text>
          </Group>
        ) : null}

        {details ? (
          <Disclosure label={detailsLabel} actions={actions ?? <span />}>{details}</Disclosure>
        ) : actions}
      </Stack>
    </Paper>
  );
}
