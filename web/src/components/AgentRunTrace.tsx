import { useCallback, useState, useEffect } from 'react';
import {
  Box,
  Group,
  Text,
  Badge,
  Stack,
  Collapse,
  ScrollArea,
  Button,
} from '@mantine/core';
import { IconBrain, IconChevronDown, IconChevronUp } from '@tabler/icons-react';
import type { AgentRun } from '../api/types';
import { getAgentThinking, type ThinkingEntry } from '../api/agents';
import { usePolling } from '../hooks/usePolling';
import { formatUtcDateTime, formatUtcTime } from '../utils/eventTime';

const PERSISTED_TRACE_ENTRY_LIMIT = 200;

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

// A run's investigation trace on its card: the live thinking log while the
// run is active, the durable trace afterward.
export function AgentRunTrace({ run, isRunning }: { run: AgentRun; isRunning: boolean }) {
  const [thinkingExpanded, setThinkingExpanded] = useState(false);
  const [thinkingLog, setThinkingLog] = useState<ThinkingEntry[]>([]);
  const [thinkingLoaded, setThinkingLoaded] = useState(false);
  const [thinkingError, setThinkingError] = useState<string | null>(null);
  const [thinkingTruncated, setThinkingTruncated] = useState(false);

  // Poll for thinking log every 2 s when running. A hidden page
  // skips the poll and fetches once when it is shown again. When the run
  // ends, the poll stops and aborts its request: a late live answer must not
  // stand in for the durable trace.
  const loadLiveTrace = useCallback(async (signal: AbortSignal) => {
    try {
      const thinkingData = await getAgentThinking(run.run_id, 20, signal);
      if (signal.aborted) return;
      setThinkingLog(thinkingData.entries || []);
      setThinkingLoaded(true);
      setThinkingError(null);
      setThinkingTruncated(false);
    } catch (err) {
      if (signal.aborted) return;
      // Run might have completed
      console.debug('Failed to fetch agent data:', err);
      return false;
    }
  }, [run.run_id]);
  usePolling(loadLiveTrace, { baseMs: 2000, enabled: isRunning });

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

  return (
    <>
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
    </>
  );
}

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
