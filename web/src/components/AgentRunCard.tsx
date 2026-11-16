import { memo, useCallback, useId, useState, useEffect } from 'react';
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
  IconListDetails,
} from '@tabler/icons-react';
import type { AgentRun, AgentRunOutcome } from '../api/types';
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
import { formatCount, formatTokenCount } from '../utils/agentBudget';
import { formatUtcDateTime, formatUtcTime } from '../utils/eventTime';
import { getThorScoreColor } from '../utils/thorScore';
import { DeleteRunModal, StopRunModal, UndoRunModal, type UndoRunResult } from './AgentRunModals';

interface AgentRunCardProps {
  run: AgentRun;
  // What the run left in the case; absent until it is loaded.
  outcome?: AgentRunOutcome;
  onStop?: () => void;
  onDelete?: () => void;
  onAnnotationsReverted?: () => void | Promise<void>;
  // Opens the Case view on the run's items.
  onViewInCase?: (run: AgentRun) => void;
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
      value={limit > 0
        ? `${formatBudgetDuration(elapsedSeconds)} / ${formatBudgetDuration(limit)}`
        : formatBudgetDuration(elapsedSeconds)}
      used={elapsedSeconds}
      limit={limit}
    />
  );
}

// "used / limit", or the count alone for a run recorded without limits.
function budgetValue(used: number, limit: number | undefined): string {
  return limit ? `${formatCount(used)} / ${formatCount(limit)}` : formatCount(used);
}

const OUTCOME_VERDICT_COLORS: Record<string, string> = {
  malicious: 'forensicRed',
  suspicious: 'forensicYellow',
  unknown: 'gray',
};

// The outcome's heading says how complete the run's results are.
function outcomeHeading(run: AgentRun): string {
  switch (run.status) {
    case 'running':
      return 'Outcome so far';
    case 'partial':
      return 'Outcome (incomplete)';
    case 'cancelled':
    case 'failed':
      return 'Outcome before the stop';
    default:
      return 'Outcome';
  }
}

// What the run left in the case: the AI verdicts, how far an analyst has
// reviewed its items, and its most severe items. Telemetry follows it.
function RunOutcome({
  run,
  outcome,
  onViewInCase,
}: {
  run: AgentRun;
  outcome?: AgentRunOutcome;
  onViewInCase?: (run: AgentRun) => void;
}) {
  const headingId = useId();
  let summary: string | null = null;
  if (run.status === 'pending') {
    summary = 'Waiting to start.';
  } else if (run.dry_run) {
    summary = 'Dry run: nothing was added to the case.';
  } else if (outcome) {
    const { malicious, suspicious, benign, unknown } = outcome.verdicts;
    if (malicious + suspicious + benign + unknown > 0) {
      summary = [
        `${formatCount(malicious)} malicious`,
        `${formatCount(suspicious)} suspicious`,
        `${formatCount(benign)} benign`,
        ...(unknown > 0 ? [`${formatCount(unknown)} unknown`] : []),
      ].join(' · ');
    } else if (outcome.annotated_events > 0) {
      const events = outcome.annotated_events;
      summary = `No AI verdicts · ${formatCount(events)} event${events === 1 ? '' : 's'} annotated`;
    } else if (run.annotation_revert_status) {
      summary = 'Changes undone: nothing of this run remains in the case.';
    } else {
      summary = 'No findings: the run left no assessments or annotations in the case.';
    }
  }
  if (summary === null) return null;
  const caseItems = !run.dry_run && run.status !== 'pending' && outcome ? outcome.case_events : 0;
  const top = caseItems > 0 && outcome ? outcome.top : [];

  return (
    <Box component="section" aria-labelledby={headingId}>
      <Group justify="space-between" gap="xs" wrap="nowrap" mb={2}>
        <Text id={headingId} size="xs" fw={600} c="dimmed" tt="uppercase">
          {outcomeHeading(run)}
        </Text>
        {onViewInCase && caseItems > 0 ? (
          <Button
            size="compact-xs"
            variant="light"
            color="forensicBlue"
            leftSection={<IconListDetails size={12} />}
            onClick={() => onViewInCase(run)}
          >
            View in Case
          </Button>
        ) : null}
      </Group>
      <Text size="sm" fw={600}>{summary}</Text>
      {caseItems > 0 && outcome ? (
        <Text size="xs" c="dimmed">
          {`Review: ${formatCount(outcome.decisions.open)} open · ${formatCount(outcome.decisions.confirmed)} confirmed · ${formatCount(outcome.decisions.dismissed)} dismissed`}
        </Text>
      ) : null}
      {top.length > 0 ? (
        <Stack component="ul" gap={2} mt={4} p={0} m={0} style={{ listStyle: 'none' }}>
          {top.map((item) => (
            <Group component="li" key={item.event_id} gap={6} wrap="nowrap">
              <Badge
                size="xs"
                variant="light"
                color={item.verdict ? OUTCOME_VERDICT_COLORS[item.verdict] : 'forensicBlue'}
                style={{ flexShrink: 0 }}
              >
                {item.verdict || 'annotated'}
              </Badge>
              <Text size="xs" fw={600} ff="monospace" c={getThorScoreColor(item.score, 'token')} style={{ flexShrink: 0 }}>
                {Math.round(item.score)}
              </Text>
              <Text size="xs" lineClamp={1} title={item.title} style={{ minWidth: 0 }}>
                {item.title}
              </Text>
              {item.confirmed ? (
                <Badge size="xs" variant="outline" color="forensicRed" style={{ flexShrink: 0 }}>
                  Confirmed
                </Badge>
              ) : null}
            </Group>
          ))}
        </Stack>
      ) : null}
    </Box>
  );
}

// The run's full counters, behind Run details.
function RunTelemetry({ run }: { run: AgentRun }) {
  const stats = run.stats;
  if (!stats) {
    return <Text size="xs" c="dimmed">No statistics recorded yet.</Text>;
  }
  const items: Array<[string, string]> = [
    ['Steps', budgetValue(stats.steps_taken || 0, run.limits?.max_steps)],
    ['Depth', budgetValue(stats.max_depth_reached || 0, run.limits?.max_depth)],
    ['Events analyzed', formatCount(stats.events_analyzed)],
    ['Tags', formatCount(stats.tags_applied)],
    ['Comments', formatCount(stats.comments_added)],
    ['Bookmarks', formatCount(stats.bookmarks_set)],
    ['HTTP requests', formatCount(stats.http_requests || 0)],
    ['MCP calls', formatCount(stats.mcp_calls || 0)],
    ['Input tokens', formatCount(stats.input_tokens || 0)],
    ['Output tokens', formatCount(stats.output_tokens || 0)],
  ];
  const todos = [
    `${formatCount(stats.todos_processed || 0)} processed`,
    ...((stats.todos_skipped || 0) > 0 ? [`${formatCount(stats.todos_skipped || 0)} skipped`] : []),
    ...((stats.todos_failed || 0) > 0 ? [`${formatCount(stats.todos_failed || 0)} failed`] : []),
  ].join(', ');
  return (
    <Group role="group" aria-label="Run telemetry" gap="md" wrap="wrap">
      {items.map(([label, value]) => (
        <Box key={label}>
          <Text size="xs" c="dimmed">{label}</Text>
          <Text size="sm" fw={600}>{value}</Text>
        </Box>
      ))}
      <Box>
        <Text size="xs" c="dimmed">Todos</Text>
        <Text size="sm" fw={600} c={(stats.todos_failed || 0) > 0 ? 'red.5' : undefined}>{todos}</Text>
      </Box>
    </Group>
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
export const AgentRunCard = memo(function AgentRunCard({
  run,
  outcome,
  onStop,
  onDelete,
  onAnnotationsReverted,
  onViewInCase,
}: AgentRunCardProps) {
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
  const [confirming, setConfirming] = useState<'stop' | 'delete' | 'undo' | null>(null);
  const [confirmError, setConfirmError] = useState<string | null>(null);
  const [undoResult, setUndoResult] = useState<UndoRunResult | null>(null);

  const statusColor = getStatusColor(run.status);
  const isRunning = run.status === 'running';
  const isActive = isRunning || run.status === 'pending';
  // The last poll's control state holds only while the run runs: a paused
  // run that was stopped, here or elsewhere, is no longer paused.
  const paused = isRunning && isPaused;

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
  const reportControlError = (action: 'pause' | 'resume', err: unknown) => {
    console.error(`Failed to ${action} agent:`, err);
    setControlError(`Could not ${action} the agent: ${err instanceof Error ? err.message : String(err)}`);
  };

  // Stop asks first in a dialog, which shows a failure: a stopped run
  // cannot be resumed.
  const handleStop = async () => {
    if (stopping) return;
    setStopping(true);
    setConfirmError(null);
    try {
      await stopAgentRun(run.run_id);
      setConfirming(null);
      onStop?.();
    } catch (err) {
      console.error('Failed to stop agent:', err);
      setConfirmError(`Could not stop the agent: ${err instanceof Error ? err.message : String(err)}`);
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

  // Stop, delete and undo ask in a dialog, which also shows a failure and,
  // for undo, the result.
  const openConfirmation = (action: 'stop' | 'delete' | 'undo') => {
    setConfirmError(null);
    setUndoResult(null);
    setConfirming(action);
  };

  // A request in flight keeps the dialog open; the undo result can be closed
  // while the run list refreshes.
  const closeConfirmation = () => {
    if (stopping || deleting || (reverting && !undoResult)) return;
    setConfirming(null);
  };

  const handleDelete = async () => {
    if (deleting) return;
    setDeleting(true);
    setConfirmError(null);
    try {
      await deleteAgentRun(run.run_id);
      setConfirming(null);
      onDelete?.();
    } catch (err) {
      if (isUnknownAgentRun(err)) {
        // Deleted elsewhere first, for example in another tab: it is gone.
        setConfirming(null);
        onDelete?.();
        return;
      }
      console.error('Failed to delete agent run:', err);
      setConfirmError('Failed to delete agent run. Please try again.');
    } finally {
      setDeleting(false);
    }
  };

  const handleRevertAnnotations = async () => {
    if (reverting || run.dry_run || run.annotation_revert_status) return;
    setReverting(true);
    setConfirmError(null);
    try {
      setUndoResult(await revertAgentRunAnnotations(run.run_id));
      await onAnnotationsReverted?.();
    } catch (err) {
      console.error('Failed to undo agent run annotations:', err);
      setConfirmError(err instanceof Error ? err.message : 'Failed to undo run changes. Please try again.');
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
                {paused ? 'paused' : run.status}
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
            {isRunning && !paused && (
              <Tooltip label="Pause agent">
                <ActionIcon
                  variant="subtle"
                  color="yellow"
                  size="sm"
                  onClick={handlePause}
                  loading={pausing}
                  aria-label="Pause agent"
                >
                  <IconPlayerPause size={16} />
                </ActionIcon>
              </Tooltip>
            )}
            {paused && (
              <Tooltip label="Resume agent">
                <ActionIcon
                  variant="subtle"
                  color="green"
                  size="sm"
                  onClick={handleResume}
                  loading={resuming}
                  aria-label="Resume agent"
                >
                  <IconPlayerPlay size={16} />
                </ActionIcon>
              </Tooltip>
            )}
            {isRunning && (
              <Tooltip label="Stop agent">
                <ActionIcon
                  variant="subtle"
                  color="red"
                  size="sm"
                  onClick={() => openConfirmation('stop')}
                  loading={stopping}
                  aria-label="Stop agent"
                >
                  <IconPlayerStop size={16} />
                </ActionIcon>
              </Tooltip>
            )}
            {!isRunning && (
              <>
                {!run.dry_run && !run.annotation_revert_status && (
                  <Tooltip label="Undo run changes">
                    <ActionIcon
                      variant="subtle"
                      color="orange"
                      size="sm"
                      onClick={() => openConfirmation('undo')}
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
                    onClick={() => openConfirmation('delete')}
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
              aria-label="Run details"
              aria-expanded={expanded}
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

        <StopRunModal
          run={run}
          opened={confirming === 'stop'}
          busy={stopping}
          error={confirmError}
          onClose={closeConfirmation}
          onConfirm={() => void handleStop()}
        />
        <DeleteRunModal
          run={run}
          opened={confirming === 'delete'}
          busy={deleting}
          error={confirmError}
          onClose={closeConfirmation}
          onConfirm={() => void handleDelete()}
        />
        <UndoRunModal
          run={run}
          opened={confirming === 'undo'}
          busy={reverting && !undoResult}
          error={confirmError}
          result={undoResult}
          onClose={closeConfirmation}
          onConfirm={() => void handleRevertAnnotations()}
        />

        <RunOutcome run={run} outcome={outcome} onViewInCase={onViewInCase} />

        {/* The budgets an analyst watches, against the limits captured when
            the worker started. Run details holds the other counters. */}
        <Box
          px="xs"
          py={6}
          style={{
            background: 'var(--mantine-color-dark-6)',
            borderRadius: 'var(--mantine-radius-sm)',
          }}
        >
          <Group role="group" aria-label="Run budget" gap="lg" wrap="wrap">
            <RuntimeBudgetCounter
              startedAt={run.started_at}
              completedAt={run.completed_at}
              active={isActive}
              limit={run.limits?.max_runtime_seconds || 0}
            />
            <BudgetCounter
              label="LLM calls"
              value={budgetValue(run.stats?.llm_calls || 0, run.limits?.max_llm_calls)}
              used={run.stats?.llm_calls || 0}
              limit={run.limits?.max_llm_calls || 0}
            />
            <Tooltip
              label={`${formatCount(run.stats?.input_tokens || 0)} input · ${formatCount(run.stats?.output_tokens || 0)} output`}
            >
              <Box>
                <Text size="sm" c="dimmed">Tokens</Text>
                <Text size="sm" fw={600}>{formatTokenCount(run.stats?.total_tokens || 0)}</Text>
              </Box>
            </Tooltip>
            <BudgetCounter
              label="Actions"
              value={budgetValue(actionCount, run.limits?.max_actions)}
              used={actionCount}
              limit={run.limits?.max_actions || 0}
            />
          </Group>
        </Box>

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

        {/* Expanded details: the full telemetry and the run's times. */}
        <Collapse in={expanded}>
          <Stack gap="xs" mt="sm">
            {expanded ? <RunTelemetry run={run} /> : null}
            <Text size="xs" c="dimmed">
              Started: {formatUtcDateTime(run.started_at)}
            </Text>
            {run.completed_at && (
              <Text size="xs" c="dimmed">
                Finished: {formatUtcDateTime(run.completed_at)}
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
  const time = formatUtcTime(entry.timestamp);
  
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
        <Text size="xs" c="dimmed" title={formatUtcDateTime(entry.timestamp)}>{time}</Text>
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
