import { useState, useEffect } from 'react';
import {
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
} from '@tabler/icons-react';
import type { AgentRun, AgentStep } from '../api/types';
import { 
  stopAgentRun, 
  pauseAgentRun, 
  resumeAgentRun, 
  getAgentThinking, 
  getAgentProgress,
  deleteAgentRun,
  type ThinkingEntry,
  type AgentProgress,
} from '../api/agents';

interface AgentRunCardProps {
  run: AgentRun;
  onStop?: () => void;
  onDelete?: () => void;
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

export function AgentRunCard({ run, onStop, onDelete }: AgentRunCardProps) {
  const [expanded, setExpanded] = useState(false);
  const [thinkingExpanded, setThinkingExpanded] = useState(false);
  const [stopping, setStopping] = useState(false);
  const [pausing, setPausing] = useState(false);
  const [resuming, setResuming] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [thinkingLog, setThinkingLog] = useState<ThinkingEntry[]>([]);
  const [progress, setProgress] = useState<AgentProgress | null>(null);
  const [isPaused, setIsPaused] = useState(false);

  const statusColor = getStatusColor(run.status);
  const isRunning = run.status === 'running';
  const totalSteps = run.steps?.length || 0;
  const completedSteps = run.steps?.filter((s) => s.status === 'completed').length || 0;
  const currentStep = run.steps?.find((s) => s.status === 'running');
  const stepProgress = totalSteps > 0 ? (completedSteps / totalSteps) * 100 : 0;

  // Poll for thinking log and progress when running
  useEffect(() => {
    if (!isRunning) return;

    const fetchData = async () => {
      try {
        const [thinkingData, progressData] = await Promise.all([
          getAgentThinking(run.run_id, 20),
          getAgentProgress(run.run_id),
        ]);
        setThinkingLog(thinkingData.entries || []);
        setProgress(progressData);
        setIsPaused(progressData.control_state === 'paused');
      } catch (err) {
        // Run might have completed
        console.debug('Failed to fetch agent data:', err);
      }
    };

    fetchData();
    const interval = setInterval(fetchData, 2000);
    return () => clearInterval(interval);
  }, [run.run_id, isRunning]);

  const handleStop = async () => {
    if (stopping) return;
    setStopping(true);
    try {
      await stopAgentRun(run.run_id);
      onStop?.();
    } catch (err) {
      console.error('Failed to stop agent:', err);
    } finally {
      setStopping(false);
    }
  };

  const handlePause = async () => {
    if (pausing || !isRunning) return;
    setPausing(true);
    try {
      await pauseAgentRun(run.run_id);
      setIsPaused(true);
    } catch (err) {
      console.error('Failed to pause agent:', err);
    } finally {
      setPausing(false);
    }
  };

  const handleResume = async () => {
    if (resuming) return;
    setResuming(true);
    try {
      await resumeAgentRun(run.run_id);
      setIsPaused(false);
    } catch (err) {
      console.error('Failed to resume agent:', err);
    } finally {
      setResuming(false);
    }
  };

  const handleDelete = async () => {
    if (deleting) return;
    if (!confirm(`Are you sure you want to delete this agent run?\n\nScenario: ${run.scenario_name}\nRun ID: ${run.run_id}\n\nThis action cannot be undone.`)) {
      return;
    }
    setDeleting(true);
    try {
      await deleteAgentRun(run.run_id);
      onDelete?.();
    } catch (err) {
      console.error('Failed to delete agent run:', err);
      alert('Failed to delete agent run. Please try again.');
    } finally {
      setDeleting(false);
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
              <Tooltip label="Delete run">
                <ActionIcon
                  variant="subtle"
                  color="red"
                  size="sm"
                  onClick={handleDelete}
                  loading={deleting}
                >
                  <IconTrash size={16} />
                </ActionIcon>
              </Tooltip>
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

        {/* Todo Progress (for running agents with engine) */}
        {isRunning && todoProgress && todoProgress.total > 0 && (
          <Box>
            <Group justify="space-between" mb={4}>
              <Text size="xs" c="dimmed">
                {todoProgress.current ? `Current: ${todoProgress.current.slice(0, 50)}...` : 'Processing...'}
              </Text>
              <Text size="xs" c="dimmed">
                {todoProgress.processed}/{todoProgress.total} todos
                {todoProgress.skipped > 0 && ` (${todoProgress.skipped} skipped)`}
                {todoProgress.failed > 0 && ` (${todoProgress.failed} failed)`}
              </Text>
            </Group>
            <Progress.Root size="sm">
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
              <Text size="xs" c="dimmed">
                {currentStep ? `Step ${currentStep.step_index + 1}: ${currentStep.step_name}` : 'Starting...'}
              </Text>
              <Text size="xs" c="dimmed">
                {completedSteps} / {totalSteps}
              </Text>
            </Group>
            <Progress value={stepProgress} size="sm" color={statusColor} />
          </Box>
        )}

        {/* Thinking Log Preview (for running agents) */}
        {isRunning && thinkingLog.length > 0 && (
          <Box>
            <Button
              variant="subtle"
              color="gray"
              size="xs"
              leftSection={<IconBrain size={14} />}
              rightSection={thinkingExpanded ? <IconChevronUp size={14} /> : <IconChevronDown size={14} />}
              onClick={() => setThinkingExpanded(!thinkingExpanded)}
              fullWidth
              justify="space-between"
            >
              Thinking Log ({thinkingLog.length} entries)
            </Button>
            <Collapse in={thinkingExpanded}>
              <ScrollArea h={150} mt="xs">
                <Stack gap={4}>
                  {thinkingLog.slice().reverse().map((entry, idx) => (
                    <ThinkingEntryItem key={idx} entry={entry} />
                  ))}
                </Stack>
              </ScrollArea>
            </Collapse>
          </Box>
        )}

        {/* Statistics */}
        {run.stats && (
          <Group gap="md">
            <Box>
              <Text size="xs" c="dimmed">Events</Text>
              <Text size="sm" fw={600}>{run.stats.events_analyzed}</Text>
            </Box>
            <Box>
              <Text size="xs" c="dimmed">Tags</Text>
              <Text size="sm" fw={600}>{run.stats.tags_applied}</Text>
            </Box>
            <Box>
              <Text size="xs" c="dimmed">Comments</Text>
              <Text size="sm" fw={600}>{run.stats.comments_added}</Text>
            </Box>
            <Box>
              <Text size="xs" c="dimmed">Bookmarks</Text>
              <Text size="sm" fw={600}>{run.stats.bookmarks_set}</Text>
            </Box>
            {run.stats.llm_calls > 0 && (
              <Box>
                <Text size="xs" c="dimmed">LLM Calls</Text>
                <Text size="sm" fw={600}>{run.stats.llm_calls}</Text>
              </Box>
            )}
            {run.stats.mcp_calls !== undefined && run.stats.mcp_calls > 0 && (
              <Box>
                <Text size="xs" c="dimmed">MCP Calls</Text>
                <Text size="sm" fw={600}>{run.stats.mcp_calls}</Text>
              </Box>
            )}
            {((run.stats.todos_processed || 0) > 0 ||
              (run.stats.todos_skipped || 0) > 0 ||
              (run.stats.todos_failed || 0) > 0) && (
              <Box>
                <Text size="xs" c="dimmed">Todos</Text>
                <Text size="sm" fw={600}>
                  {run.stats.todos_processed || 0} processed
                  {run.stats.todos_skipped !== undefined && run.stats.todos_skipped > 0 && (
                    <Text component="span" size="xs" c="dimmed" ml={4}>
                      ({run.stats.todos_skipped} skipped)
                    </Text>
                  )}
                  {run.stats.todos_failed !== undefined && run.stats.todos_failed > 0 && (
                    <Text component="span" size="xs" c="red.5" ml={4}>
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
}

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
      </Group>
      <Text size="xs" fw={500} lineClamp={2}>
        {entry.summary}
      </Text>
      {entry.details && (
        <Text size="xs" c="dimmed" lineClamp={1} mt={2}>
          {entry.details}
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
