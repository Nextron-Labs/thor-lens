import { Button, Group, Text } from '@mantine/core';
import { IconAlertTriangle } from '@tabler/icons-react';
import { useState } from 'react';
import { acknowledgeNetworkIngestHealth } from '../api/client';
import type { NetworkIngestSnapshot } from '../api/types';
import { formatAbsoluteTime, formatCount } from '../utils/format';
import { readableError } from '../utils/ingestView';
import { RoleAlert } from './RoleAlert';

// What each session-level health cause means; the server names them.
const CAUSE_LABELS: Record<string, [one: string, many: string]> = {
  unidentified_records: ['record that names no host or scan', 'records that name no host or scan'],
  refused_records: ['record refused by a scan limit', 'records refused by a scan limit'],
  receipt_interrupted: [
    'stop of receiving after a storage failure, continued later',
    'stops of receiving after a storage failure, continued later',
  ],
  recovered_rejections: [
    'rejected frame found while recovering after a restart',
    'rejected frames found while recovering after a restart',
  ],
  rejected_frames: [
    'rejected frame of a connection whose scans are not listed',
    'rejected frames of connections whose scans are not listed',
  ],
};

function healthCauseLabel(cause: string, count: number): string {
  const labels = CAUSE_LABELS[cause];
  const label = labels ? labels[count === 1 ? 0 : 1] : cause.split('_').join(' ');
  return `${formatCount(count)} ${label}`;
}

// The causes of a degraded receiver health that no scan carries, and the
// audited action that acknowledges them. A scan's own causes, such as a
// rejected frame on its connection, make only that scan ineligible, and
// removing the scan clears them. Shows the last acknowledgement once the
// health is clean again.
export function ReceiverHealthAcknowledgement({
  snapshot,
  onAcknowledged,
}: {
  snapshot?: NetworkIngestSnapshot;
  onAcknowledged: () => void;
}) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  if (!snapshot) return null;
  const open = snapshot.lifecycle === 'open' || snapshot.lifecycle === 'finalization_failed';
  const causes = Object.entries(snapshot.health_causes ?? {}).filter(([, count]) => count > 0);
  const acknowledgements = snapshot.health_acknowledgements ?? [];
  const last = acknowledgements[acknowledgements.length - 1];

  if (snapshot.health !== 'degraded' || !open) {
    if (!last?.acknowledged_at || snapshot.health !== 'healthy') return null;
    return (
      <Text size="xs" c="dimmed" role="status">
        Receiver health causes acknowledged by {last.by || 'an analyst'}
        {last.client ? ` (${last.client})` : ''} on {formatAbsoluteTime(last.acknowledged_at)}.
      </Text>
    );
  }

  const acknowledge = async () => {
    setPending(true);
    setError(null);
    try {
      await acknowledgeNetworkIngestHealth(Object.fromEntries(causes));
      onAcknowledged();
    } catch (failure: unknown) {
      setError(readableError(failure));
    } finally {
      setPending(false);
    }
  };

  return (
    <RoleAlert color="yellow" icon={<IconAlertTriangle size={16} />} role="status" title="Receiver health needs review">
      {causes.length > 0 ? (
        <Text size="sm">
          {causes.map(([cause, count]) => healthCauseLabel(cause, count)).join('; ')}.
        </Text>
      ) : (
        <Text size="sm">An earlier THOR Lens version recorded a degraded health without its causes.</Text>
      )}
      <Text size="xs" c="dimmed" mt={4}>
        These belong to no scan, so no scan counts toward clean population statistics until you
        acknowledge them. Acknowledging records who did it and when.
      </Text>
      <Group gap="sm" mt="xs">
        <Button size="xs" variant="light" color="yellow" loading={pending} onClick={() => void acknowledge()}>
          Acknowledge
        </Button>
        {error ? <Text size="xs" c="red.4" role="alert">{error}</Text> : null}
      </Group>
    </RoleAlert>
  );
}
