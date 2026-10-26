import { memo, useCallback, useState, useEffect } from 'react';
import {
  Alert,
  Box,
  Card,
  Group,
  Text,
  Badge,
  Progress,
  Stack,
  ActionIcon,
  Tooltip,
  Collapse,
  ScrollArea,
  Button,
} from '@mantine/core';
import {
  IconPlayerStop,
  IconPlayerPause,
  IconPlayerPlay,
  IconChevronDown,
  IconChevronUp,
  IconCheck,
  IconX,
  IconClock,
  IconBrain,
  IconTrash,
  IconAlertTriangle,
  IconRestore,
} from '@tabler/icons-react';
import type { AgentRun, AgentStep } from '../api/types';
import { 
  stopAgentRun, 
  pauseAgentRun, 
  resumeAgentRun, 
  getAgentThinking, 
  getAgentProgress,
  deleteAgentRun,
  revertAgentRunAnnotations,
  type ThinkingEntry,
  type AgentProgress,
} from '../api/agents';
import { usePolling } from '../hooks/usePolling';

interface AgentRunCardProps {
  run: AgentRun;
  onStop?: () => void;
  onDelete?: () => void;
  onAnnotationsReverted?: () => void | Promise<void>;
}

const PERSISTED_TRACE_ENTRY_LIMIT = 200;

// The server answers 404 with "run not found: <id>" for a run it does not
// have. Other 404s, such as a server without the agent routes, are failures.
function isUnknownAgentRun(error: unknown): boolean {
  return error instanceof Error && /^API error: 404\b.*\brun not found\b/.test(error.message);
}

function formatBudgetDuration(seconds: number): string {
  const wholeMinutes = Math.floor(Math.max(0, seconds) / 60);
  return `${wholeMinutes}m`;
}

function getBudgetColor(used: number, limit: number): string | undefined {
  if (limit <= 0) return undefined;
  const ratio = used / limit;
  if (ratio >= 1) return 'forensicRed.5';
  if (ratio >= 0.8) return 'orange.5';
  return undefined;
}

function BudgetCounter({
  label,
  value,
  used,
  limit,
}: {
  label: string;
  value: string;
  used: number;
  limit: number;
}) {
  return (
    <Box>
      <Text size="sm" c="dimmed">{label}</Text>
      <Text size="sm" fw={600} c={getBudgetColor(used, limit)}>{value}</Text>
    </Box>
  );
}

// The runtime counter owns the 1 Hz clock of an active run, so a tick
// re-renders this counter and not the whole card.
function RuntimeBudgetCounter({
  startedAt,
  completedAt,
  active,
  limit,
}: {
  startedAt: string;
  completedAt?: string;
  active: boolean;
  limit: number;
}) {
  const [clockNow, setClockNow] = useState(() => Date.now());

  useEffect(() => {
    setClockNow(Date.now());
    if (!active) return;
    const interval = setInterval(() => setClockNow(Date.now()), 1000);
    return () => clearInterval(interval);
  }, [active]);

  const started = new Date(startedAt).getTime();
  const finished = completedAt ? new Date(completedAt).getTime() : clockNow;
  const elapsedSeconds = Number.isFinite(started) && Number.isFinite(finished)
    ? Math.max(0, Math.floor((finished - started) / 1000))
    : 0;

  return (
    <BudgetCounter
      label="Runtime"
      value={`${formatBudgetDuration(elapsedSeconds)} / ${formatBudgetDuration(limit)}`}
      used={elapsedSeconds}
      limit={limit}
    />
  );
}

function getStatusColor(status: AgentRun['status']): string {
  switch (status) {
    case 'running':
      return 'forensicBlue';
    case 'completed':
      return 'forensicGreen';
    case 'partial':
      return 'orange';
    case 'failed':
      return 'forensicRed';
    case 'cancelled':
      return 'gray';
    default:
      return 'gray';
  }
}

function getStatusIcon(status: AgentRun['status']) {
  switch (status) {
    case 'completed':
      return <IconCheck size={14} />;
    case 'partial':
      return <IconAlertTriangle size={14} />;
    case 'failed':
      return <IconX size={14} />;
    case 'running':
      return <IconClock size={14} />;
    default:
      return null;
  }
}

function getPhaseColor(phase: string): string {
  switch (phase) {
    case 'planning':
      return 'blue';
    case 'querying':
      return 'cyan';
    case 'analyzing':
      return 'violet';
    case 'deciding':
      return 'yellow';
    case 'acting':
      return 'green';
    case 'checking':
      return 'purple';
    case 'skipping':
      return 'orange';
    case 'paused':
      return 'gray';
    case 'error':
      return 'red';
    case 'complete':
      return 'teal';
    default:
      return 'gray';
  }
}

// Memoized: the page polls the run list every few seconds and keeps the
// object of a run that did not change, so only changed runs re-render.
export const AgentRunCard = memo(function AgentRunCard({ run, onStop, onDelete, onAnnotationsReverted }: AgentRunCardProps) {
  const [expanded, setExpanded] = useState(false);
  const [thinkingExpanded, setThinkingExpanded] = useState(false);
  const [stopping, setStopping] = useState(false);
  const [pausing, setPausing] = useState(false);
  const [resuming, setResuming] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [reverting, setReverting] = useState(false);
  const [thinkingLog, setThinkingLog] = useState<ThinkingEntry[]>([]);
  const [thinkingLoaded, setThinkingLoaded] = useState(false);
  const [thinkingError, setThinkingError] = useState<string | null>(null);
  const [thinkingTruncated, setThinkingTruncated] = useState(false);
  const [progress, setProgress] = useState<AgentProgress | null>(null);
  const [isPaused, setIsPaused] = useState(false);
  const [controlError, setControlError] = useState<string | null>(null);

  const statusColor = getStatusColor(run.status);
  const isRunning = run.status === 'running';
  const isActive = isRunning || run.status === 'pending';
  const totalSteps = run.steps?.length || 0;
  const completedSteps = run.steps?.filter((s) => s.status === 'completed').length || 0;
  const currentStep = run.steps?.find((s) => s.status === 'running');
  const stepProgress = totalSteps > 0 ? (completedSteps / totalSteps) * 100 : 0;

  // Poll for thinking log and progress every 2 s when running. A hidden page
  // skips the poll and fetches once when it is shown again. When the run
  // ends, the poll stops and aborts its request: a late live answer must not
  // stand in for the durable trace.
  const loadLiveData = useCallback(async (signal: AbortSignal) => {
    try {
      const [thinkingData, progressData] = await Promise.all([
        getAgentThinking(run.run_id, 20, signal),
        getAgentProgress(run.run_id, signal),
      ]);
      if (signal.aborted) return;
      setThinkingLog(thinkingData.entries || []);
      setThinkingLoaded(true);
      setThinkingError(null);
      setThinkingTruncated(false);
      setProgress(progressData);
      setIsPaused(progressData.control_state === 'paused');
    } catch (err) {
      if (signal.aborted) return;
      // Run might have completed
      console.debug('Failed to fetch agent data:', err);
      return false;
    }
  }, [run.run_id]);
  usePolling(loadLiveData, { baseMs: 2000, enabled: isRunning });

  useEffect(() => {
    if (!isRunning) return;
    // Force one durable-trace refresh if this active run becomes terminal.
    return () => setThinkingLoaded(false);
  }, [run.run_id, isRunning]);

  // Completed workers are removed from memory, but their operational trace is
  // durable. Load it lazily when the analyst opens the trace panel.
  useEffect(() => {
    if (isRunning || !thinkingExpanded || thinkingLoaded) return;

    let cancelled = false;
    const fetchPersistedThinking = async () => {
      try {
        // Request one extra row so the UI can distinguish a complete trace
        // from a bounded latest-N view without requiring a separate count API.
        const thinkingData = await getAgentThinking(run.run_id, PERSISTED_TRACE_ENTRY_LIMIT + 1);
        if (!cancelled) {
          const entries = thinkingData.entries || [];
          const truncated = entries.length > PERSISTED_TRACE_ENTRY_LIMIT;
          setThinkingLog(truncated ? entries.slice(-PERSISTED_TRACE_ENTRY_LIMIT) : entries);
          setThinkingTruncated(truncated);
          setThinkingError(null);
        }
      } catch (err) {
        if (!cancelled) {
          setThinkingError(err instanceof Error ? err.message : 'Failed to load investigation trace');
        }
      } finally {
        if (!cancelled) setThinkingLoaded(true);
      }
    };

    fetchPersistedThinking();
    return () => {
      cancelled = true;
    };
  }, [run.run_id, isRunning, thinkingExpanded, thinkingLoaded]);

  useEffect(() => {
    setThinkingLog([]);
    setThinkingLoaded(false);
    setThinkingError(null);
    setThinkingTruncated(false);
    setThinkingExpanded(false);
  }, [run.run_id]);

  // A failed stop, pause or resume leaves the run as it was; show the failure
  // on the card instead of only logging it.
  const reportControlError = (action: 'stop' | 'pause' | 'resume', err: unknown) => {
    console.error(`Failed to ${action} agent:`, err);
    setControlError(`Could not ${action} the agent: ${err instanceof Error ? err.message : String(err)}`);
  };

  const handleStop = async () => {
    if (stopping) return;
    setStopping(true);
    setControlError(null);
    try {
      await stopAgentRun(run.run_id);
      onStop?.();
    } catch (err) {
      reportControlError('stop', err);
    } finally {
      setStopping(false);
    }
  };

  const handlePause = async () => {
    if (pausing || !isRunning) return;
    setPausing(true);
    setControlError(null);
    try {
      await pauseAgentRun(run.run_id);
      setIsPaused(true);
    } catch (err) {
      reportControlError('pause', err);
    } finally {
      setPausing(false);
    }
  };

  const handleResume = async () => {
    if (resuming) return;
    setResuming(true);
    setControlError(null);
    try {
      await resumeAgentRun(run.run_id);
      setIsPaused(false);
    } catch (err) {
      reportControlError('resume', err);
    } finally {
      setResuming(false);
    }
  };

  const handleDelete = async () => {
    if (deleting) return;
    const annotationWarning = !run.dry_run && run.annotation_revert_status !== 'completed'
      ? run.annotation_revert_status === 'partial'
        ? '\n\nSome legacy annotations could not be restored safely and remain in the case.'
        : '\n\nThis deletes only the run history. Its case annotations will remain. Use “Undo run changes” first if you also want to clean up the case.'
      : '';
    if (!confirm(`Are you sure you want to delete this agent run?\n\nScenario: ${run.scenario_name}\nRun ID: ${run.run_id}${annotationWarning}\n\nThis action cannot be undone.`)) {
      return;
    }
    setDeleting(true);
    try {
      await deleteAgentRun(run.run_id);
      onDelete?.();
    } catch (err) {
      if (isUnknownAgentRun(err)) {
        // Deleted elsewhere first, for example in another tab: it is gone.
        onDelete?.();
        return;
      }
      console.error('Failed to delete agent run:', err);
      alert('Failed to delete agent run. Please try again.');
    } finally {
      setDeleting(false);
    }
  };

  const handleRevertAnnotations = async () => {
    if (reverting || run.dry_run || run.annotation_revert_status) return;
    const stats = run.stats;
    const expected = stats
      ? `\n\nRecorded by this run: ${stats.tags_applied} tags, ${stats.comments_added} comments, ${stats.bookmarks_set} bookmarks.`
      : '';
    if (!confirm(
      `Undo this run’s changes to the case?\n\nScenario: ${run.scenario_name}\nRun ID: ${run.run_id}${expected}\n\nHuman annotations and annotations still used by other agent runs will be preserved. The run and its investigation trace will remain for audit.`
    )) {
      return;
    }

    setReverting(true);
    try {
      const response = await revertAgentRunAnnotations(run.run_id);
      const result = response.result;
      const removed = result.tags_removed + result.comments_removed + result.bookmarks_removed;
      const restored = result.bookmarks_restored;
      const preserved = result.tags_preserved + result.bookmarks_preserved;
      const warning = response.status === 'partial'
        ? `\n\n${result.skipped} legacy annotation change${result.skipped === 1 ? '' : 's'} could not be matched safely and may need manual review.`
        : '';
      alert(
        `Run changes undone.\n\nRemoved: ${removed}\nRestored previous bookmarks: ${restored}\nPreserved shared or newer annotations: ${preserved}${warning}`
      );
      await onAnnotationsReverted?.();
    } catch (err) {
      console.error('Failed to undo agent run annotations:', err);
      alert(err instanceof Error ? err.message : 'Failed to undo run changes. Please try again.');
    } finally {
      setReverting(false);
    }
  };

  // Calculate todo progress
  const todoProgress = progress ? {
    total: progress.total_discovered,
    processed: progress.processed,
    pending: progress.pending,
    skipped: progress.skipped,
    failed: progress.failed || 0,
    current: progress.current_todo,
    percent: progress.total_discovered > 0
      ? ((progress.processed + progress.skipped + (progress.failed || 0)) / progress.total_discovered) * 100
      : 0,
  } : null;

  const actionCount = (run.stats?.tags_applied || 0)
    + (run.stats?.comments_added || 0)
    + (run.stats?.bookmarks_set || 0);

  return (
    <Card
      p="md"
      style={{
        background: 'var(--mantine-color-dark-7)',
        border: `1px solid var(--mantine-color-dark-5)`,
        borderRadius: 'var(--mantine-radius-md)',
      }}
    >
      <Stack gap="sm">
        {/* Header */}
        <Group justify="space-between" align="flex-start">
          <Box style={{ flex: 1 }}>
            <Group gap="xs" mb={4}>
              <Badge color={statusColor} variant="filled" size="sm" leftSection={getStatusIcon(run.status)}>
                {isPaused ? 'paused' : run.status}
              </Badge>
              {run.dry_run && (
                <Badge color="gray" variant="outline" size="xs">
                  Dry Run
                </Badge>
              )}
              {run.annotation_revert_status && (
                <Badge
                  color={run.annotation_revert_status === 'completed' ? 'forensicGreen' : 'orange'}
                  variant="outline"
                  size="xs"
                >
                  {run.annotation_revert_status === 'completed' ? 'Changes undone' : 'Undo incomplete'}
                </Badge>
              )}
              {run.llm_provider && (
                <Tooltip label={run.llm_model || run.llm_provider}>
                  <Badge color="violet" variant="outline" size="xs">
                    {run.llm_provider}{run.llm_model ? ` · ${run.llm_model}` : ''}
                  </Badge>
                </Tooltip>
              )}
            </Group>
            <Text size="sm" fw={600} lineClamp={1}>
              {run.scenario_name}
            </Text>
            <Text size="xs" c="dimmed" ff="monospace">
              {run.run_id}
            </Text>
          </Box>
          <Group gap="xs">
            {isRunning && !isPaused && (
              <Tooltip label="Pause agent">
                <ActionIcon
                  variant="subtle"
                  color="yellow"
                  size="sm"
                  onClick={handlePause}
                  loading={pausing}
                >
                  <IconPlayerPause size={16} />
                </ActionIcon>
              </Tooltip>
            )}
            {isPaused && (
              <Tooltip label="Resume agent">
                <ActionIcon
                  variant="subtle"
                  color="green"
                  size="sm"
                  onClick={handleResume}
                  loading={resuming}
                >
                  <IconPlayerPlay size={16} />
                </ActionIcon>
              </Tooltip>
            )}
            {(isRunning || isPaused) && (
              <Tooltip label="Stop agent">
                <ActionIcon
                  variant="subtle"
                  color="red"
                  size="sm"
                  onClick={handleStop}
                  loading={stopping}
                >
                  <IconPlayerStop size={16} />
                </ActionIcon>
              </Tooltip>
            )}
            {!isRunning && !isPaused && (
              <>
                {!run.dry_run && !run.annotation_revert_status && (
                  <Tooltip label="Undo run changes">
                    <ActionIcon
                      variant="subtle"
                      color="orange"
                      size="sm"
                      onClick={handleRevertAnnotations}
                      loading={reverting}
                      aria-label="Undo run changes"
                    >
                      <IconRestore size={16} />
                    </ActionIcon>
                  </Tooltip>
                )}
                <Tooltip label="Delete run">
                  <ActionIcon
                    variant="subtle"
                    color="red"
                    size="sm"
                    onClick={handleDelete}
                    loading={deleting}
                    aria-label="Delete run"
                  >
                    <IconTrash size={16} />
                  </ActionIcon>
                </Tooltip>
              </>
            )}
            <ActionIcon
              variant="subtle"
              color="gray"
              size="sm"
              onClick={() => setExpanded(!expanded)}
            >
              {expanded ? <IconChevronUp size={16} /> : <IconChevronDown size={16} />}
            </ActionIcon>
          </Group>
        </Group>

        {controlError && (
          <Alert
            color="forensicRed"
            variant="light"
            p="xs"
            withCloseButton
            closeButtonLabel="Dismiss error"
            onClose={() => setControlError(null)}
          >
            <Text size="xs">{controlError}</Text>
          </Alert>
        )}

        {/* Effective per-run budgets captured when the worker started. */}
        {run.limits && (
          <Box
            px="xs"
            py={6}
            style={{
              background: 'var(--mantine-color-dark-6)',
              borderRadius: 'var(--mantine-radius-sm)',
            }}
          >
            <Group gap="lg" wrap="wrap">
              <RuntimeBudgetCounter
                startedAt={run.started_at}
                completedAt={run.completed_at}
                active={isActive}
                limit={run.limits.max_runtime_seconds}
              />
              <BudgetCounter
                label="LLM calls"
                value={`${run.stats?.llm_calls || 0} / ${run.limits.max_llm_calls}`}
                used={run.stats?.llm_calls || 0}
                limit={run.limits.max_llm_calls}
              />
              <BudgetCounter
                label="Actions"
                value={`${actionCount} / ${run.limits.max_actions}`}
                used={actionCount}
                limit={run.limits.max_actions}
              />
              <BudgetCounter
                label="Steps"
                value={`${run.stats?.steps_taken || 0} / ${run.limits.max_steps}`}
                used={run.stats?.steps_taken || 0}
                limit={run.limits.max_steps}
              />
              <BudgetCounter
                label="Depth"
                value={`${run.stats?.max_depth_reached || 0} / ${run.limits.max_depth}`}
                used={run.stats?.max_depth_reached || 0}
                limit={run.limits.max_depth}
              />
            </Group>
          </Box>
        )}

        {/* Todo Progress (for running agents with engine) */}
        {isRunning && todoProgress && todoProgress.total > 0 && (
          <Box>
            <Group justify="space-between" mb={4}>
              <Text size="sm" c="dimmed">
                {todoProgress.current ? `Current: ${todoProgress.current.slice(0, 50)}...` : 'Processing...'}
              </Text>
              <Text size="sm" c="dimmed">
                {todoProgress.processed}/{todoProgress.total} todos
                {todoProgress.skipped > 0 && ` (${todoProgress.skipped} skipped)`}
                {todoProgress.failed > 0 && ` (${todoProgress.failed} failed)`}
              </Text>
            </Group>
            <Progress.Root size="xl">
              <Progress.Section value={(todoProgress.processed / todoProgress.total) * 100} color="forensicBlue">
                <Progress.Label>Processed</Progress.Label>
              </Progress.Section>
              <Progress.Section value={(todoProgress.skipped / todoProgress.total) * 100} color="orange">
                <Progress.Label>Skipped</Progress.Label>
              </Progress.Section>
              <Progress.Section value={(todoProgress.failed / todoProgress.total) * 100} color="red">
                <Progress.Label>Failed</Progress.Label>
              </Progress.Section>
            </Progress.Root>
          </Box>
        )}

        {/* Step Progress (fallback) */}
        {isRunning && !todoProgress && totalSteps > 0 && (
          <Box>
            <Group justify="space-between" mb={4}>
              <Text size="sm" c="dimmed">
                {currentStep ? `Step ${currentStep.step_index + 1}: ${currentStep.step_name}` : 'Starting...'}
              </Text>
              <Text size="sm" c="dimmed">
                {completedSteps} / {totalSteps}
              </Text>
            </Group>
            <Progress value={stepProgress} size="xl" color={statusColor} />
          </Box>
        )}

        {/* Live thinking for active workers; durable operational trace afterward. */}
        {(isRunning ? thinkingLog.length > 0 : run.status !== 'pending') && (
          <Box>
            <Button
              variant="subtle"
              color="gray"
              size="sm"
              leftSection={<IconBrain size={16} />}
              rightSection={thinkingExpanded ? <IconChevronUp size={16} /> : <IconChevronDown size={16} />}
              onClick={() => setThinkingExpanded(!thinkingExpanded)}
              fullWidth
              justify="space-between"
            >
              {isRunning ? 'Thinking Log' : 'Investigation Trace'}
              {thinkingLoaded || thinkingLog.length > 0
                ? thinkingTruncated
                  ? ` (latest ${thinkingLog.length} entries)`
                  : ` (${thinkingLog.length} entries)`
                : ''}
            </Button>
            <Collapse in={thinkingExpanded}>
              <ScrollArea h={150} mt="xs">
                {thinkingError ? (
                  <Text size="xs" c="red.5">{thinkingError}</Text>
                ) : thinkingLoaded && thinkingLog.length === 0 ? (
                  <Text size="xs" c="dimmed">No persisted trace entries.</Text>
                ) : (
                  <Stack gap={4}>
                    {thinkingTruncated && (
                      <Text size="xs" c="dimmed">
                        Showing the latest {thinkingLog.length} trace entries.
                      </Text>
                    )}
                    {thinkingLog.slice().reverse().map((entry, idx) => (
                      <ThinkingEntryItem key={idx} entry={entry} />
                    ))}
                  </Stack>
                )}
              </ScrollArea>
            </Collapse>
          </Box>
        )}

        {/* Statistics */}
        {run.stats && (
          <Group gap="md">
            <Box>
              <Text size="sm" c="dimmed">Events</Text>
              <Text size="sm" fw={600}>{run.stats.events_analyzed}</Text>
            </Box>
            <Box>
              <Text size="sm" c="dimmed">Tags</Text>
              <Text size="sm" fw={600}>{run.stats.tags_applied}</Text>
            </Box>
            <Box>
              <Text size="sm" c="dimmed">Comments</Text>
              <Text size="sm" fw={600}>{run.stats.comments_added}</Text>
            </Box>
            <Box>
              <Text size="sm" c="dimmed">Bookmarks</Text>
              <Text size="sm" fw={600}>{run.stats.bookmarks_set}</Text>
            </Box>
            {run.stats.llm_calls > 0 && (
              <Box>
                <Text size="sm" c="dimmed">LLM Calls</Text>
                <Text size="sm" fw={600}>{run.stats.llm_calls}</Text>
              </Box>
            )}
            {run.stats.http_requests !== undefined && run.stats.http_requests > 0 && (
              <Box>
                <Text size="sm" c="dimmed">HTTP Requests</Text>
                <Text size="sm" fw={600}>{run.stats.http_requests}</Text>
              </Box>
            )}
            {run.stats.total_tokens !== undefined && run.stats.total_tokens > 0 && (
              <Tooltip
                label={`${(run.stats.input_tokens || 0).toLocaleString()} input · ${(run.stats.output_tokens || 0).toLocaleString()} output`}
              >
                <Box>
                  <Text size="sm" c="dimmed">Tokens</Text>
                  <Text size="sm" fw={600}>{run.stats.total_tokens.toLocaleString()}</Text>
                </Box>
              </Tooltip>
            )}
            {run.stats.mcp_calls !== undefined && run.stats.mcp_calls > 0 && (
              <Box>
                <Text size="sm" c="dimmed">MCP Calls</Text>
                <Text size="sm" fw={600}>{run.stats.mcp_calls}</Text>
              </Box>
            )}
            {((run.stats.todos_processed || 0) > 0 ||
              (run.stats.todos_skipped || 0) > 0 ||
              (run.stats.todos_failed || 0) > 0) && (
              <Box>
                <Text size="sm" c="dimmed">Todos</Text>
                <Text size="sm" fw={600}>
                  {run.stats.todos_processed || 0} processed
                  {run.stats.todos_skipped !== undefined && run.stats.todos_skipped > 0 && (
                    <Text component="span" size="sm" c="dimmed" ml={4}>
                      ({run.stats.todos_skipped} skipped)
                    </Text>
                  )}
                  {run.stats.todos_failed !== undefined && run.stats.todos_failed > 0 && (
                    <Text component="span" size="sm" c="red.5" ml={4}>
                      ({run.stats.todos_failed} failed)
                    </Text>
                  )}
                </Text>
              </Box>
            )}
          </Group>
        )}

        {/* Error message */}
        {run.error_message && (
          <Box
            p="xs"
            style={{
              background: 'var(--mantine-color-dark-6)',
              borderRadius: 'var(--mantine-radius-sm)',
              borderLeft: run.status === 'partial'
                ? '3px solid var(--mantine-color-orange-6)'
                : '3px solid var(--mantine-color-forensicRed-5)',
            }}
          >
            <Text size="xs" c={run.status === 'partial' ? 'orange.5' : 'forensicRed.5'}>
              {run.error_message}
            </Text>
          </Box>
        )}

        {/* Expanded details */}
        <Collapse in={expanded}>
          <Stack gap="xs" mt="sm">
            <Text size="xs" fw={600}>Steps:</Text>
            {run.steps && run.steps.length > 0 ? (
              <Stack gap={4}>
                {run.steps.map((step) => (
                  <StepItem key={step.step_index} step={step} />
                ))}
              </Stack>
            ) : (
              <Text size="xs" c="dimmed">No steps yet</Text>
            )}
            <Text size="xs" c="dimmed" mt="xs">
              Started: {new Date(run.started_at).toLocaleString()}
            </Text>
            {run.completed_at && (
              <Text size="xs" c="dimmed">
                Finished: {new Date(run.completed_at).toLocaleString()}
              </Text>
            )}
          </Stack>
        </Collapse>
      </Stack>
    </Card>
  );
});

function ThinkingEntryItem({ entry }: { entry: ThinkingEntry }) {
  const phaseColor = getPhaseColor(entry.phase);
  const time = new Date(entry.timestamp).toLocaleTimeString();
  
  return (
    <Box
      p="xs"
      style={{
        background: 'var(--mantine-color-dark-6)',
        borderLeft: `3px solid var(--mantine-color-${phaseColor}-6)`,
        borderRadius: 'var(--mantine-radius-sm)',
      }}
    >
      <Group gap="xs" mb={2}>
        <Badge size="xs" color={phaseColor} variant="light">
          {entry.phase}
        </Badge>
        <Text size="xs" c="dimmed">{time}</Text>
        {entry.tool_name && (
          <Badge size="xs" color="cyan" variant="outline">
            {entry.tool_name}
          </Badge>
        )}
        {entry.result_count !== undefined && (
          <Text size="xs" c="dimmed">{entry.result_count} results</Text>
        )}
      </Group>
      <Text size="xs" fw={500} lineClamp={2}>
        {entry.summary}
      </Text>
      {entry.details && (
        <Text size="xs" c="dimmed" lineClamp={1} mt={2}>
          {entry.details}
        </Text>
      )}
      {entry.query && (
        <Text size="xs" c="cyan.2" lineClamp={2} mt={2} ff="monospace">
          {entry.query}
        </Text>
      )}
    </Box>
  );
}

function StepItem({ step }: { step: AgentStep }) {
  const statusColor = step.status === 'completed' ? 'forensicGreen' : 
                     step.status === 'partial' ? 'orange' :
                     step.status === 'failed' ? 'forensicRed' :
                     step.status === 'running' ? 'forensicBlue' : 'gray';
  
  return (
    <Group gap="xs" p="xs" style={{ background: 'var(--mantine-color-dark-6)', borderRadius: 'var(--mantine-radius-sm)' }}>
      <Badge size="xs" color={statusColor} variant="light">
        {step.step_type}
      </Badge>
      <Text size="xs" style={{ flex: 1 }}>
        {step.step_name}
      </Text>
      <Badge size="xs" variant="outline" color={statusColor}>
        {step.status}
      </Badge>
    </Group>
  );
}
