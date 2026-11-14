import { Stack, Text } from '@mantine/core';
import { IconAlertTriangle, IconPlayerPause } from '@tabler/icons-react';
import type { IngestReceiverLimits } from '../api/types';
import { formatBytes, formatCount } from '../utils/format';
import { RoleAlert } from './RoleAlert';

// What the receiver's limits are doing to the session: receipt paused for
// space, records of scans past a scan limit refused, rejected frames past the
// diagnostics limit counted but not kept. Nothing while none of that applies.
export function ReceiverLimitsNotice({ limits }: { limits?: IngestReceiverLimits }) {
  if (!limits) return null;
  const refused = limits.refused_records ?? 0;
  const unstored = limits.unstored_diagnostics ?? 0;
  if (!limits.paused && refused === 0 && unstored === 0) return null;
  return (
    <Stack gap="xs">
      {limits.paused ? (
        <RoleAlert color="orange" icon={<IconPlayerPause size={16} />} role="status" title="Receiving paused">
          <Text size="sm">
            {capitalize(limits.pause_reason || 'there is no room for more records')}. Senders stay connected
            and wait; receiving resumes by itself once there is room again.
          </Text>
          <Text size="xs" c="dimmed" mt={4}>
            Free disk space, or remove received scans the case does not need. The limits are
            set with <Text component="code" inherit>--ingest-max-session-mib</Text> and{' '}
            <Text component="code" inherit>--ingest-min-free-mib</Text>.
          </Text>
        </RoleAlert>
      ) : null}
      {refused > 0 ? (
        <RoleAlert color="yellow" icon={<IconAlertTriangle size={16} />} role="status" title="Records refused by the scan limits">
          <Text size="sm">
            {formatCount(refused)} {refused === 1 ? 'record' : 'records'} of scans beyond a scan limit{' '}
            {refused === 1 ? 'was' : 'were'} kept as receiver diagnostics, not as events.
          </Text>
          <Text size="xs" c="dimmed" mt={4}>
            The limits are now {formatCount(limits.max_scans)} scans per session and{' '}
            {formatCount(limits.max_scans_per_connection)} per connection.
          </Text>
        </RoleAlert>
      ) : null}
      {unstored > 0 ? (
        <RoleAlert color="yellow" icon={<IconAlertTriangle size={16} />} role="status" title="Rejected frames not kept">
          <Text size="sm">
            {formatCount(unstored)} rejected {unstored === 1 ? 'frame was' : 'frames were'} counted but not
            kept: the diagnostics reached their limit of {formatBytes(limits.max_diagnostic_bytes)}, or the
            disk was full.
          </Text>
        </RoleAlert>
      ) : null}
    </Stack>
  );
}

function capitalize(text: string): string {
  return text.charAt(0).toUpperCase() + text.slice(1);
}
