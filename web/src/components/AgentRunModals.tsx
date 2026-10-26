import { Alert, Box, Button, Group, Modal, Stack, Text } from '@mantine/core';
import { IconAlertCircle, IconRestore, IconTrash } from '@tabler/icons-react';
import type { ReactNode } from 'react';
import type { AgentAnnotationRevertResult } from '../api/agents';
import type { AgentRun } from '../api/types';

export interface UndoRunResult {
  status: 'completed' | 'partial';
  result: AgentAnnotationRevertResult;
}

interface RunModalProps {
  run: AgentRun;
  opened: boolean;
  // The request is in flight: the dialog cannot be closed.
  busy: boolean;
  error: string | null;
  onClose: () => void;
  onConfirm: () => void;
}

function RunIdentity({ run }: { run: AgentRun }) {
  return (
    <Box>
      <Text size="xs" c="dimmed">Scenario</Text>
      <Text size="sm" fw={600} style={{ overflowWrap: 'anywhere' }}>{run.scenario_name}</Text>
      <Text size="xs" c="dimmed" mt={6}>Run ID</Text>
      <Text size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>{run.run_id}</Text>
    </Box>
  );
}

function RunModal({
  opened,
  busy,
  error,
  title,
  onClose,
  children,
  actions,
}: Pick<RunModalProps, 'opened' | 'busy' | 'error' | 'onClose'> & {
  title: string;
  children: ReactNode;
  actions: ReactNode;
}) {
  return (
    <Modal
      opened={opened}
      onClose={onClose}
      title={title}
      centered
      closeOnClickOutside={!busy}
      closeOnEscape={!busy}
      withCloseButton={!busy}
    >
      <Stack gap="md">
        {children}
        {error ? (
          <Alert color="red" icon={<IconAlertCircle size={16} />}>
            {error}
          </Alert>
        ) : null}
        <Group justify="flex-end" mt="xs">{actions}</Group>
      </Stack>
    </Modal>
  );
}

/** Confirms that a run's history is deleted; shows a failed delete. */
export function DeleteRunModal({ run, opened, busy, error, onClose, onConfirm }: RunModalProps) {
  const annotationWarning = !run.dry_run && run.annotation_revert_status !== 'completed'
    ? run.annotation_revert_status === 'partial'
      ? 'Some legacy annotations could not be restored safely and remain in the case.'
      : 'This deletes only the run history. Its case annotations will remain. Use “Undo run changes” first if you also want to clean up the case.'
    : null;
  return (
    <RunModal
      opened={opened}
      busy={busy}
      error={error}
      title="Delete this agent run?"
      onClose={onClose}
      actions={(
        <>
          <Button variant="default" onClick={onClose} disabled={busy}>Cancel</Button>
          <Button color="red" leftSection={<IconTrash size={16} />} loading={busy} onClick={onConfirm}>
            Delete run
          </Button>
        </>
      )}
    >
      <RunIdentity run={run} />
      {annotationWarning ? <Text size="sm" c="orange.4">{annotationWarning}</Text> : null}
      <Text size="sm" fw={600}>This action cannot be undone.</Text>
    </RunModal>
  );
}

/**
 * Confirms that a run's annotation changes are undone, then shows what the
 * server removed, restored and preserved until the analyst closes it.
 */
export function UndoRunModal({
  run,
  opened,
  busy,
  error,
  result,
  onClose,
  onConfirm,
}: RunModalProps & { result: UndoRunResult | null }) {
  if (result) {
    const counts = result.result;
    const skipped = counts.skipped;
    return (
      <RunModal
        opened={opened}
        busy={false}
        error={error}
        title={result.status === 'partial' ? 'Undo incomplete' : 'Run changes undone'}
        onClose={onClose}
        actions={<Button onClick={onClose} data-autofocus>Done</Button>}
      >
        <RunIdentity run={run} />
        <Box component="ul" m={0} pl="lg" style={{ fontSize: 'var(--mantine-font-size-sm)' }}>
          <li>Removed: {counts.tags_removed + counts.comments_removed + counts.bookmarks_removed}</li>
          <li>Restored previous bookmarks: {counts.bookmarks_restored}</li>
          <li>Preserved shared or newer annotations: {counts.tags_preserved + counts.bookmarks_preserved}</li>
        </Box>
        {result.status === 'partial' ? (
          <Text size="sm" c="orange.4">
            {skipped} legacy annotation change{skipped === 1 ? '' : 's'} could not be matched safely
            and may need manual review.
          </Text>
        ) : null}
      </RunModal>
    );
  }

  const stats = run.stats;
  return (
    <RunModal
      opened={opened}
      busy={busy}
      error={error}
      title="Undo this run’s changes to the case?"
      onClose={onClose}
      actions={(
        <>
          <Button variant="default" onClick={onClose} disabled={busy}>Cancel</Button>
          <Button color="orange" leftSection={<IconRestore size={16} />} loading={busy} onClick={onConfirm}>
            Undo run changes
          </Button>
        </>
      )}
    >
      <RunIdentity run={run} />
      {stats ? (
        <Text size="sm">
          Recorded by this run: {stats.tags_applied} tags, {stats.comments_added} comments, {stats.bookmarks_set} bookmarks.
        </Text>
      ) : null}
      <Text size="sm" c="dimmed">
        Human annotations and annotations still used by other agent runs will be preserved.
        The run and its investigation trace will remain for audit.
      </Text>
    </RunModal>
  );
}
