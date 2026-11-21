import { Box, Button, Group, Stack, Text } from '@mantine/core';
import { IconRestore } from '@tabler/icons-react';
import { useCallback, useEffect, useState } from 'react';
import { listAnnotationOnlyAgentRuns, revertAgentRunAnnotations, type AnnotationOnlyAgentRun } from '../api/agents';
import { UndoRunModal, type UndoRunResult } from './AgentRunModals';

/**
 * Lists the runs that still have changes in the case but no run record here:
 * runs of thorlens-agents or another MCP client, and deleted runs. Their
 * changes can be undone like those of any run. The list loads again when
 * reloadKey changes.
 */
export function AnnotationOnlyRuns({
  reloadKey,
  onAnnotationsReverted,
}: {
  reloadKey: unknown;
  onAnnotationsReverted?: () => void | Promise<void>;
}) {
  const [runs, setRuns] = useState<AnnotationOnlyAgentRun[]>([]);
  const [undoing, setUndoing] = useState<AnnotationOnlyAgentRun | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [result, setResult] = useState<UndoRunResult | null>(null);

  const load = useCallback(async (signal?: AbortSignal) => {
    try {
      const loaded = await listAnnotationOnlyAgentRuns(signal);
      if (!signal?.aborted) setRuns(loaded);
    } catch (err) {
      if (!signal?.aborted) console.debug('Failed to list agent runs found in annotations:', err);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load, reloadKey]);

  const confirm = async () => {
    if (!undoing || busy) return;
    setBusy(true);
    setError(null);
    try {
      setResult(await revertAgentRunAnnotations(undoing.run_id));
      await onAnnotationsReverted?.();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to undo run changes. Please try again.');
    } finally {
      setBusy(false);
    }
  };

  const close = () => {
    if (busy && !result) return;
    const reverted = result !== null;
    setUndoing(null);
    setResult(null);
    setError(null);
    if (reverted) void load();
  };

  // The dialog stays while it is open: the list loads again after an undo,
  // and may then be empty.
  const dialog = undoing ? (
    <UndoRunModal
      run={{ run_id: undoing.run_id, scenario_name: undoing.scenario_id }}
      opened
      busy={busy && !result}
      error={error}
      result={result}
      onClose={close}
      onConfirm={() => void confirm()}
    />
  ) : null;
  if (runs.length === 0) return dialog;
  return (
    <Stack gap="xs" mt="lg">
      <Box>
        <Text size="sm" fw={600}>Runs found only in annotations</Text>
        <Text size="xs" c="dimmed">
          These runs left changes in the case but have no run record here: runs of thorlens-agents or another
          MCP client, and deleted runs. Their changes can still be undone.
        </Text>
      </Box>
      {runs.map((run) => (
        <Group
          key={run.run_id}
          justify="space-between"
          wrap="nowrap"
          p="xs"
          style={{ border: '1px solid var(--mantine-color-dark-5)', borderRadius: 'var(--mantine-radius-sm)' }}
        >
          <Box style={{ minWidth: 0 }}>
            <Text size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>{run.run_id}</Text>
            <Text size="xs" c="dimmed">
              Scenario {run.scenario_id} · {run.tags} tags · {run.comments} comments · {run.bookmarks} bookmarks
              {' · '}{run.assessments} AI assessments
            </Text>
          </Box>
          <Button
            size="xs"
            variant="light"
            color="orange"
            leftSection={<IconRestore size={14} />}
            aria-label={`Undo run changes: ${run.run_id}`}
            onClick={() => setUndoing(run)}
          >
            Undo run changes
          </Button>
        </Group>
      ))}
      {dialog}
    </Stack>
  );
}
