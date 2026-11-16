import { useCallback, useState, useEffect, type FormEvent } from 'react';
import {
  ActionIcon,
  Alert,
  Box,
  Group,
  Text,
  Badge,
  Stack,
  Collapse,
  Drawer,
  NativeSelect,
  ScrollArea,
  Button,
  TextInput,
} from '@mantine/core';
import {
  IconArrowsMaximize,
  IconBrain,
  IconChevronDown,
  IconChevronsDown,
  IconChevronsUp,
  IconChevronUp,
  IconDownload,
  IconSearch,
} from '@tabler/icons-react';
import type { AgentRun } from '../api/types';
import {
  AGENT_TRACE_END,
  getAgentThinking,
  getAgentTracePage,
  type ThinkingEntry,
  type ThinkingLogResponse,
} from '../api/agents';
import { saveBlobAs } from '../api/client';
import { usePolling } from '../hooks/usePolling';
import { formatCount } from '../utils/agentBudget';
import { fetchWholeTrace, traceAsJSON, traceAsText } from '../utils/agentTraceExport';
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
  const [drawerOpen, setDrawerOpen] = useState(false);
  const trimmedEntries = run.trace_entries_trimmed ?? 0;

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
            <Group justify="space-between" gap="xs" mt="xs" wrap="nowrap">
              <Text size="xs" c="dimmed">
                {trimmedEntries > 0 ? `Retention removed ${formatCount(trimmedEntries)} older entries.` : ''}
              </Text>
              <Button
                size="compact-xs"
                variant="light"
                color="gray"
                leftSection={<IconArrowsMaximize size={12} />}
                onClick={() => setDrawerOpen(true)}
                style={{ flexShrink: 0 }}
              >
                Open full trace
              </Button>
            </Group>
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
      {drawerOpen ? (
        <AgentRunTraceDrawer run={run} onClose={() => setDrawerOpen(false)} />
      ) : null}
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

// The entries one page of the drawer shows.
const TRACE_DRAWER_PAGE = 100;

const TRACE_PHASES = [
  'planning', 'querying', 'analyzing', 'deciding', 'acting', 'checking',
  'skipping', 'paused', 'resumed', 'error', 'complete',
];

const TRACE_KINDS = [
  'plan', 'query', 'retrieval', 'tool_result', 'analysis', 'decision',
  'action', 'lifecycle', 'error', 'trace_entries_dropped',
];

// Where a page of the drawer starts: after a sequence number, reading
// forward, or before one, reading back.
type TraceCursor = { after: number } | { before: number };

const NEWEST_PAGE: TraceCursor = { before: AGENT_TRACE_END };

// Long text keeps its line breaks and wraps anywhere, never clamped.
const FULL_TEXT = { whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' } as const;

// A run's whole stored trace in a drawer: pages of entries in full, oldest
// first, filters, and an export of every entry.
function AgentRunTraceDrawer({ run, onClose }: { run: AgentRun; onClose: () => void }) {
  const [cursor, setCursor] = useState<TraceCursor>(NEWEST_PAGE);
  const [phase, setPhase] = useState('');
  const [kind, setKind] = useState('');
  const [searchInput, setSearchInput] = useState('');
  const [search, setSearch] = useState('');
  // The last answer, with the request it answers: the drawer keeps showing it
  // until the answer of a new request arrives.
  const [loaded, setLoaded] = useState<{ request: string; page?: ThinkingLogResponse; error?: string } | null>(null);
  const [exporting, setExporting] = useState<'json' | 'text' | null>(null);
  const [exportError, setExportError] = useState<string | null>(null);
  const request = JSON.stringify([run.run_id, cursor, phase, kind, search]);

  useEffect(() => {
    const controller = new AbortController();
    getAgentTracePage(run.run_id, { ...cursor, phase, kind, q: search, limit: TRACE_DRAWER_PAGE }, controller.signal)
      .then((answer) => setLoaded({ request, page: answer }))
      .catch((err: unknown) => {
        if (!controller.signal.aborted) {
          setLoaded((previous) => ({
            request,
            page: previous?.page,
            error: err instanceof Error ? err.message : 'Failed to load the trace',
          }));
        }
      });
    return () => controller.abort();
  }, [request, run.run_id, cursor, phase, kind, search]);
  const loading = loaded?.request !== request;
  const page = loaded?.page ?? null;
  const error = loading ? null : loaded?.error ?? null;

  // A new filter shows its newest entries.
  const filterBy = (apply: () => void) => {
    apply();
    setCursor(NEWEST_PAGE);
  };
  const submitSearch = (event: FormEvent) => {
    event.preventDefault();
    filterBy(() => setSearch(searchInput.trim()));
  };

  const exportTrace = async (format: 'json' | 'text') => {
    setExporting(format);
    setExportError(null);
    try {
      const trace = await fetchWholeTrace(run.run_id);
      const exportedAt = new Date();
      const blob = format === 'json'
        ? new Blob([traceAsJSON(run, trace, exportedAt)], { type: 'application/json' })
        : new Blob([traceAsText(run, trace, exportedAt)], { type: 'text/plain' });
      saveBlobAs(blob, `${run.run_id}-trace.${format === 'json' ? 'json' : 'txt'}`);
    } catch (err) {
      setExportError(`The trace could not be exported: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setExporting(null);
    }
  };

  const entries = page?.entries ?? [];
  const first = entries[0]?.sequence;
  const last = entries[entries.length - 1]?.sequence;
  const filtered = phase !== '' || kind !== '' || search !== '';
  const trimmed = page?.trimmed_entries ?? run.trace_entries_trimmed ?? 0;
  const moreBefore = !loading && !error && page?.more_before === true && first !== undefined;
  const moreAfter = !loading && !error && page?.more_after === true && last !== undefined;
  let summary = '';
  if (page && !error) {
    const total = page.total ?? entries.length;
    summary = `${formatCount(total)} ${filtered ? 'entries match' : 'entries'}`;
    if (first !== undefined && last !== undefined) summary += ` · showing #${first} to #${last}`;
  }

  return (
    <Drawer
      opened
      onClose={onClose}
      position="right"
      size="min(760px, 100vw)"
      title="Investigation trace"
      closeButtonProps={{ 'aria-label': 'Close the trace' }}
    >
      <Stack gap="sm">
        <Box>
          <Text size="sm" fw={600}>{run.scenario_name}</Text>
          <Text size="xs" c="dimmed" ff="monospace">{run.run_id}</Text>
        </Box>
        {trimmed > 0 ? (
          <Alert color="orange" variant="light" p="xs">
            <Text size="xs">
              {`Retention removed ${formatCount(trimmed)} older entries from this trace, retrieval steps first. The first entries and the newest ones are kept.`}
            </Text>
          </Alert>
        ) : null}
        <Group gap="xs" align="flex-end" wrap="wrap">
          <NativeSelect
            label="Phase"
            size="xs"
            value={phase}
            onChange={(event) => {
              const value = event.currentTarget.value;
              filterBy(() => setPhase(value));
            }}
            data={[{ value: '', label: 'All phases' }, ...TRACE_PHASES]}
          />
          <NativeSelect
            label="Kind"
            size="xs"
            value={kind}
            onChange={(event) => {
              const value = event.currentTarget.value;
              filterBy(() => setKind(value));
            }}
            data={[{ value: '', label: 'All kinds' }, ...TRACE_KINDS]}
          />
          <Box component="form" onSubmit={submitSearch} style={{ flex: 1, minWidth: 180 }}>
            <TextInput
              label="Search the trace"
              size="xs"
              value={searchInput}
              onChange={(event) => setSearchInput(event.currentTarget.value)}
              rightSection={(
                <ActionIcon type="submit" size="sm" variant="subtle" color="gray" aria-label="Search">
                  <IconSearch size={14} />
                </ActionIcon>
              )}
            />
          </Box>
        </Group>
        <Group justify="space-between" gap="xs" wrap="wrap">
          <Text size="xs" c="dimmed" aria-live="polite">{loading ? 'Loading entries…' : summary}</Text>
          <Group gap={4}>
            <Button
              size="compact-xs"
              variant="light"
              color="gray"
              leftSection={<IconDownload size={12} />}
              loading={exporting === 'json'}
              disabled={exporting !== null}
              onClick={() => void exportTrace('json')}
            >
              Export JSON
            </Button>
            <Button
              size="compact-xs"
              variant="light"
              color="gray"
              leftSection={<IconDownload size={12} />}
              loading={exporting === 'text'}
              disabled={exporting !== null}
              onClick={() => void exportTrace('text')}
            >
              Export text
            </Button>
          </Group>
        </Group>
        {exportError ? <Text size="xs" c="red.5">{exportError}</Text> : null}
        <Group gap={4} wrap="wrap">
          <Button
            size="compact-xs"
            variant="default"
            leftSection={<IconChevronsUp size={12} />}
            aria-label="First entries"
            disabled={!moreBefore}
            onClick={() => setCursor({ after: 0 })}
          >
            First
          </Button>
          <Button
            size="compact-xs"
            variant="default"
            leftSection={<IconChevronUp size={12} />}
            aria-label="Earlier entries"
            disabled={!moreBefore}
            onClick={() => first !== undefined && setCursor({ before: first })}
          >
            Earlier
          </Button>
          <Button
            size="compact-xs"
            variant="default"
            leftSection={<IconChevronDown size={12} />}
            aria-label="Later entries"
            disabled={!moreAfter}
            onClick={() => last !== undefined && setCursor({ after: last })}
          >
            Later
          </Button>
          <Button
            size="compact-xs"
            variant="default"
            leftSection={<IconChevronsDown size={12} />}
            aria-label="Latest entries"
            disabled={!moreAfter}
            onClick={() => setCursor(NEWEST_PAGE)}
          >
            Latest
          </Button>
        </Group>
        {error ? (
          <Text size="xs" c="red.5">{`The trace could not be loaded: ${error}`}</Text>
        ) : page && entries.length === 0 ? (
          <Text size="xs" c="dimmed">{filtered ? 'No entries match.' : 'No stored trace entries.'}</Text>
        ) : (
          <Stack gap={6}>
            {entries.map((entry, index) => (
              <TraceEntryFull key={entry.sequence ?? `entry-${index}`} entry={entry} />
            ))}
          </Stack>
        )}
      </Stack>
    </Drawer>
  );
}

// One trace entry in full: every field, without clamping.
function TraceEntryFull({ entry }: { entry: ThinkingEntry }) {
  const phaseColor = getPhaseColor(entry.phase);
  const fields: Array<[string, string | undefined, boolean]> = [
    ['Details', entry.details, false],
    ['Query', entry.query, true],
    ['Decision', entry.decision, false],
  ];
  const metadata = entry.metadata && Object.keys(entry.metadata).length > 0 ? JSON.stringify(entry.metadata) : '';
  return (
    <Box
      component="article"
      p="xs"
      style={{
        background: 'var(--mantine-color-dark-6)',
        borderLeft: `3px solid var(--mantine-color-${phaseColor}-6)`,
        borderRadius: 'var(--mantine-radius-sm)',
      }}
    >
      <Group gap="xs" mb={4} wrap="wrap">
        <Text size="xs" c="dimmed" ff="monospace">#{entry.sequence ?? '?'}</Text>
        <Badge size="xs" color={phaseColor} variant="light">{entry.phase}</Badge>
        {entry.kind ? <Badge size="xs" color="gray" variant="outline">{entry.kind}</Badge> : null}
        <Text size="xs" c="dimmed">{formatUtcDateTime(entry.timestamp)}</Text>
        {entry.tool_name ? <Badge size="xs" color="cyan" variant="outline">{entry.tool_name}</Badge> : null}
        {entry.result_count !== undefined ? <Text size="xs" c="dimmed">{entry.result_count} results</Text> : null}
      </Group>
      <Text size="sm" fw={500} style={FULL_TEXT}>{entry.summary}</Text>
      {fields.map(([label, value, monospace]) => (value ? (
        <Box key={label} mt={4}>
          <Text size="xs" c="dimmed">{label}</Text>
          <Text size="xs" ff={monospace ? 'monospace' : undefined} style={FULL_TEXT}>{value}</Text>
        </Box>
      ) : null))}
      {entry.event_id || entry.todo_id ? (
        <Text size="xs" c="dimmed" ff="monospace" mt={4} style={FULL_TEXT}>
          {[entry.event_id ? `event ${entry.event_id}` : '', entry.todo_id ? `todo ${entry.todo_id}` : '']
            .filter(Boolean).join(' · ')}
        </Text>
      ) : null}
      {metadata ? <Text size="xs" c="dimmed" ff="monospace" mt={4} style={FULL_TEXT}>{metadata}</Text> : null}
    </Box>
  );
}
