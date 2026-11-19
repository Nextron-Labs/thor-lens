import { Alert, Box, Button, Group, Modal, Stack, Text } from '@mantine/core';
import { IconAlertCircle, IconPlayerStop, IconRestore, IconTrash } from '@tabler/icons-react';
import { useEffect, useState, type ReactNode } from 'react';
import { getAgentRunRevertPreview, type AgentAnnotationRevertResult, type AgentRunRevertPreview } from '../api/agents';
import type { AgentRun } from '../api/types';
import { formatCount, formatTokenCount } from '../utils/agentBudget';

export interface UndoRunResult {
  status: 'completed' | 'partial';
  result: AgentAnnotationRevertResult;
}

interface RunModalProps<Run = AgentRun> {
  run: Run;
  opened: boolean;
  // The request is in flight: the dialog cannot be closed.
  busy: boolean;
  error: string | null;
  onClose: () => void;
  onConfirm: () => void;
}

// The run an undo names. A run found only in annotations has no record, so
// its scenario is the ID its provenance names.
export type UndoRunTarget = Pick<AgentRun, 'run_id' | 'scenario_name'>;

function RunIdentity({ run }: { run: UndoRunTarget }) {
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

// 750 → "12 min 30 s", 3725 → "1 h 2 min 5 s".
function formatElapsed(totalSeconds: number): string {
  const seconds = Math.max(0, Math.floor(totalSeconds));
  const parts: string[] = [];
  if (seconds >= 3600) parts.push(`${Math.floor(seconds / 3600)} h`);
  if (seconds >= 60) parts.push(`${Math.floor((seconds % 3600) / 60)} min`);
  parts.push(`${seconds % 60} s`);
  return parts.join(' ');
}

/**
 * Confirms a stop. A stopped run cannot be resumed, so the dialog names what
 * the run has used and points to Pause.
 */
export function StopRunModal({ run, opened, busy, error, onClose, onConfirm }: RunModalProps) {
  const started = new Date(run.started_at).getTime();
  const elapsed = Number.isFinite(started) ? (Date.now() - started) / 1000 : 0;
  const tokens = run.stats?.total_tokens || 0;
  const calls = run.stats?.llm_calls || 0;
  return (
    <RunModal
      opened={opened}
      busy={busy}
      error={error}
      title="Stop this agent run?"
      onClose={onClose}
      actions={(
        <>
          <Button variant="default" onClick={onClose} disabled={busy} data-autofocus>Keep running</Button>
          <Button color="red" leftSection={<IconPlayerStop size={16} />} loading={busy} onClick={onConfirm}>
            Stop run
          </Button>
        </>
      )}
    >
      <RunIdentity run={run} />
      <Text size="sm">
        {`Runtime so far: ${formatElapsed(elapsed)} · ${formatTokenCount(tokens)} tokens · ${formatCount(calls)} LLM call${calls === 1 ? '' : 's'}`}
      </Text>
      <Text size="sm" c="dimmed">
        What the run has added to the case stays there; Undo run changes withdraws it once the run has ended.
      </Text>
      <Text size="sm" fw={600}>A stopped run cannot be resumed. To continue it later, pause it instead.</Text>
    </RunModal>
  );
}

// kindLine names what an undo does to one kind of change, e.g. "Tags: 2
// removed, 1 kept (shared or older)", or "none".
function kindLine(kind: string, parts: Array<[number, string]>): string {
  const named = parts.filter(([count]) => count > 0).map(([count, what]) => `${count} ${what}`);
  return `${kind}: ${named.length > 0 ? named.join(', ') : 'none'}`;
}

/** What an undo withdraws, or withdrew, kind by kind. */
function RevertCounts({ counts }: { counts: AgentAnnotationRevertResult }) {
  return (
    <Box component="ul" m={0} pl="lg" style={{ fontSize: 'var(--mantine-font-size-sm)' }}>
      <li>{kindLine('Tags', [[counts.tags_removed, 'removed'], [counts.tags_preserved, 'kept (shared or older)']])}</li>
      <li>{kindLine('Comments', [[counts.comments_removed, 'removed']])}</li>
      <li>{kindLine('Bookmarks', [
        [counts.bookmarks_removed, 'removed'],
        [counts.bookmarks_restored, 'restored to an earlier label'],
        [counts.bookmarks_preserved, 'kept (shared or newer)'],
      ])}</li>
      <li>{kindLine('AI assessments', [[counts.assessments_reverted, 'withdrawn']])}</li>
      {/* Few runs save exclusion filters; the line shows only for one that did. */}
      {(counts.exclusion_filters_removed ?? 0) > 0 ? (
        <li>{kindLine('Exclusion filters', [[counts.exclusion_filters_removed ?? 0, 'removed']])}</li>
      ) : null}
    </Box>
  );
}

const caseLaneNames: Array<[string, string]> = [
  ['ai_cleared', 'AI-cleared'],
  ['actionable', 'Actionable'],
  ['needs_review', 'Needs review'],
  ['dismissed', 'Dismissed'],
];

// laneExitText names the Case lanes the run's events would leave.
function laneExitText(exits: Record<string, number>): string {
  const parts = caseLaneNames
    .filter(([lane]) => (exits[lane] ?? 0) > 0)
    .map(([lane, name]) => {
      const count = exits[lane];
      return count === 1 ? `1 event leaves ${name}` : `${count} events leave ${name}`;
    });
  return parts.length > 0 ? `Case view: ${parts.join(', ')}.` : 'Case view: no event changes its lane.';
}

function legacySkipText(skipped: number, done: boolean): string {
  const changes = `${skipped} legacy annotation change${skipped === 1 ? '' : 's'}`;
  return done
    ? `${changes} could not be matched safely and may need manual review.`
    : `${changes} cannot be matched safely and will stay in the case.`;
}

/**
 * Confirms that a run's changes are undone, showing first what the undo would
 * withdraw, then shows what the server withdrew until the analyst closes it.
 */
export function UndoRunModal({
  run,
  opened,
  busy,
  error,
  result,
  onClose,
  onConfirm,
}: RunModalProps<UndoRunTarget> & { result: UndoRunResult | null }) {
  const [preview, setPreview] = useState<AgentRunRevertPreview | null>(null);
  const [previewError, setPreviewError] = useState<string | null>(null);
  const runId = run.run_id;
  const wantPreview = opened && !result;
  useEffect(() => {
    if (!wantPreview) return undefined;
    const controller = new AbortController();
    setPreview(null);
    setPreviewError(null);
    getAgentRunRevertPreview(runId, controller.signal).then(setPreview).catch((err: unknown) => {
      if (controller.signal.aborted) return;
      setPreviewError(err instanceof Error ? err.message : 'Failed to count the run’s changes');
    });
    return () => controller.abort();
  }, [runId, wantPreview]);

  if (result) {
    const counts = result.result;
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
        <RevertCounts counts={counts} />
        {result.status === 'partial' ? (
          <Text size="sm" c="orange.4">{legacySkipText(counts.skipped, true)}</Text>
        ) : null}
      </RunModal>
    );
  }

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
      {preview ? (
        <>
          <Text size="sm">Undoing withdraws from the case:</Text>
          <RevertCounts counts={preview.result} />
          <Text size="sm">{laneExitText(preview.lane_exits)}</Text>
          {preview.result.skipped > 0 ? (
            <Text size="sm" c="orange.4">{legacySkipText(preview.result.skipped, false)}</Text>
          ) : null}
        </>
      ) : (
        <Text size="sm" c={previewError ? 'orange.4' : 'dimmed'}>
          {previewError ? `The run’s changes could not be counted: ${previewError}` : 'Counting the run’s changes…'}
        </Text>
      )}
      <Text size="sm" c="dimmed">
        Human annotations and annotations still used by other agent runs will be preserved.
        The provenance records, and the run with its investigation trace, remain for audit.
      </Text>
      <Text size="sm" fw={600}>Undoing is final: what it withdraws cannot be restored.</Text>
    </RunModal>
  );
}
