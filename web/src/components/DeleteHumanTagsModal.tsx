import {
  Alert,
  Box,
  Button,
  getDefaultZIndex,
  Group,
  Loader,
  Modal,
  Stack,
  Text,
} from '@mantine/core';
import { IconAlertTriangle, IconTrash } from '@tabler/icons-react';
import type { HumanTagCount } from '../hooks/useDeleteHumanTags';
import { formatCount } from '../utils/format';

function plural(count: number, one: string, many: string): string {
  return `${formatCount(count)} ${count === 1 ? one : many}`;
}

function CountLine({ count }: { count: HumanTagCount }) {
  if (count.state === 'counting') {
    return (
      <Group gap="xs">
        <Loader size="xs" />
        <Text size="sm" c="dimmed">Counting the human tags…</Text>
      </Group>
    );
  }
  if (count.state === 'unknown') {
    return (
      <Text size="sm">
        {count.error
          ? `The human tags could not be counted (${count.error}). Deleting still deletes all of them.`
          : 'The human tags could not be counted. Deleting still deletes all of them.'}
      </Text>
    );
  }
  if (count.tags === 0) {
    return <Text size="sm">This case has no human tags to delete.</Text>;
  }
  return (
    <Text size="sm" fw={600}>
      {plural(count.tags, 'human tag', 'human tags')} on {plural(count.names, 'tag name', 'tag names')} will be deleted.
    </Text>
  );
}

/** Confirms deleting the human tags of every event in the open case. */
export function DeleteHumanTagsModal({
  opened,
  count,
  onClose,
  onConfirm,
}: {
  opened: boolean;
  count: HumanTagCount;
  onClose: () => void;
  onConfirm: () => void;
}) {
  const counted = count.state === 'counted' ? count.tags : undefined;
  const deletable = count.state === 'unknown' || (counted ?? 0) > 0;
  return (
    <Modal
      opened={opened}
      onClose={onClose}
      title="Delete all human tags?"
      centered
      // Above the Settings dialog it opens from.
      zIndex={getDefaultZIndex('modal') + 1}
    >
      <Stack gap="md">
        <Alert color="red" icon={<IconAlertTriangle size={18} />}>
          This action cannot be undone.
        </Alert>
        <Box role="status">
          <CountLine count={count} />
        </Box>
        <Text size="sm" c="dimmed">
          Tags added by AI agents and the case:not-relevant tag of dismissed events are kept.
        </Text>
        <Group justify="flex-end" mt="xs">
          <Button variant="default" onClick={onClose}>
            Cancel
          </Button>
          <Button
            color="red"
            leftSection={<IconTrash size={16} />}
            disabled={!deletable}
            onClick={onConfirm}
          >
            {counted ? `Delete ${plural(counted, 'human tag', 'human tags')}` : 'Delete human tags'}
          </Button>
        </Group>
      </Stack>
    </Modal>
  );
}
