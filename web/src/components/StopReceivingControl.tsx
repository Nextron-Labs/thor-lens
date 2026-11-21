import {
  Alert,
  Badge,
  Button,
  Group,
  Modal,
  Stack,
  Text,
  Tooltip,
} from '@mantine/core';
import { IconAlertCircle, IconAlertTriangle, IconPlayerStop } from '@tabler/icons-react';
import { useState } from 'react';
import { stopNetworkIngest } from '../api/client';
import type { NetworkIngestResponse } from '../api/types';
import { formatCount } from '../utils/format';
import { readableError } from '../utils/ingestView';

interface StopReceivingControlProps {
  ingestResponse: NetworkIngestResponse;
  // Called once receiving has stopped, to refresh the receiver status.
  onStopped: () => void;
  announce?: (message: string) => void;
}

// What the dialog says about the sender connections that stopping closes.
function connectionsText(active: number, idle: number): string {
  if (active === 0) return 'No THOR sender is connected now.';
  const open = active === 1
    ? '1 THOR sender connection is open'
    : `${formatCount(active)} THOR sender connections are open`;
  if (idle === 0) return `${open}.`;
  if (idle === active) {
    return `${open}, and ${active === 1 ? 'it has' : 'they have'} sent nothing for a minute or longer.`;
  }
  return `${open}, ${formatCount(idle)} of them without sending anything for a minute or longer.`;
}

// Stop receiving: closes the receiver's listener and every sender connection
// without sealing, so that a case whose senders keep their connections open
// can be sealed. It asks for confirmation first. Receiving resumes only when
// THOR Lens restarts, so once stopped the control only says so.
export function StopReceivingControl({ ingestResponse, onStopped, announce }: StopReceivingControlProps) {
  const [confirming, setConfirming] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const session = ingestResponse.session;
  if (!ingestResponse.enabled || !session || session.lifecycle !== 'open') return null;

  if (session.receipt_stopped) {
    return (
      <Tooltip label="No THOR sender can connect until THOR Lens restarts. The case can be sealed.">
        <Badge color="gray" variant="light" tabIndex={0} style={{ alignSelf: 'flex-start' }}>Receiving stopped</Badge>
      </Tooltip>
    );
  }
  if (!ingestResponse.accepting) return null;

  const close = () => {
    if (pending) return;
    setConfirming(false);
    setError(null);
  };
  const stop = async () => {
    setPending(true);
    setError(null);
    try {
      await stopNetworkIngest();
      setConfirming(false);
      announce?.('Receiving stopped. The received case can be sealed.');
      onStopped();
    } catch (stopError: unknown) {
      setError(readableError(stopError));
    } finally {
      setPending(false);
    }
  };

  return (
    <>
      <Button
        variant="light"
        color="red"
        leftSection={<IconPlayerStop size={16} />}
        onClick={() => setConfirming(true)}
        style={{ alignSelf: 'flex-start' }}
      >
        Stop receiving…
      </Button>
      <Modal
        opened={confirming}
        onClose={close}
        title="Stop receiving?"
        centered
        closeOnClickOutside={!pending}
        closeOnEscape={!pending}
        withCloseButton={!pending}
      >
        <Stack gap="md">
          <Text size="sm">
            THOR Lens stops listening for THOR senders and closes every sender connection, without
            sealing the case. You can seal the case next.
          </Text>
          <Text size="sm">
            {connectionsText(session.active_connections ?? 0, session.idle_connections ?? 0)}
          </Text>
          <Alert color="orange" variant="light" icon={<IconAlertTriangle size={16} />}>
            A record that a sender is still sending is lost, and nothing a sender sends afterwards is
            received; THOR does not send it again. Receiving resumes only when THOR Lens restarts.
          </Alert>
          {error ? (
            <Alert color="red" variant="light" icon={<IconAlertCircle size={16} />} role="alert">
              Receiving could not be stopped: {error}
            </Alert>
          ) : null}
          <Group justify="flex-end" gap="sm">
            <Button variant="default" onClick={close} disabled={pending}>Keep receiving</Button>
            <Button color="red" onClick={() => void stop()} loading={pending}>Stop receiving</Button>
          </Group>
        </Stack>
      </Modal>
    </>
  );
}
