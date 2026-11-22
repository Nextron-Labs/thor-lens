import { useState, useEffect, useCallback, useRef } from 'react';
import {
  Alert,
  Box,
  Group,
  Button,
  Text,
  SimpleGrid,
  Badge,
  Tabs,
  ScrollArea,
  Stack,
  Title,
} from '@mantine/core';
import {
  IconAlertCircle,
  IconChecks,
  IconHistory,
  IconListDetails,
  IconPlayerPlay,
  IconRefresh,
  IconRobot,
  IconSettings,
} from '@tabler/icons-react';
import { AgentRunCard } from './AgentRunCard';
import { AnnotationOnlyRuns } from './AnnotationOnlyRuns';
import { AgentConfigModal } from './AgentConfigModal';
import { AgentTaskModal } from './AgentTaskModal';
import { ScenarioManager } from './ScenarioManager';
import './WindowFrame.css';
import { AGENT_RUN_OUTCOMES_MAX, listAgentRuns, getAgentRun, getAgentRunOutcomes } from '../api/agents';
import type { AgentRun, AgentRunOutcome } from '../api/types';
import { useAgentsViewMemory } from '../hooks/useAgentsViewMemory';
import { usePolling } from '../hooks/usePolling';
import { tourAnchor } from '../tour/tours';

function EmptyRuns({
  title,
  description,
  loading,
  unavailable,
  onStart,
}: {
  title: string;
  description: string;
  loading: boolean;
  unavailable: boolean;
  onStart: () => void;
}) {
  // The load-error alert explains an empty list that never loaded; claiming
  // "no runs" here would read as an empty history.
  if (unavailable && !loading) return null;
  return (
    <Stack p="xl" gap="sm" align="center" style={{ textAlign: 'center' }}>
      <IconRobot size={30} color="var(--mantine-color-dimmed)" />
      <Box>
        <Text size="sm" fw={600}>{loading ? 'Checking agent runs…' : title}</Text>
        {!loading ? <Text size="xs" c="dimmed" mt={4}>{description}</Text> : null}
      </Box>
      {!loading ? (
        <Button
          size="xs"
          color="forensicBlue"
          leftSection={<IconPlayerPlay size={14} />}
          onClick={onStart}
        >
          Choose a scenario
        </Button>
      ) : null}
    </Stack>
  );
}

// Keeps the previous object of every run whose data did not change, and the
// previous list when no run changed. AgentRunCard is memoized, so a poll then
// re-renders only the cards of changed runs, and an unchanged poll renders
// nothing. Runs are plain JSON from the API: equal encodings are equal runs.
function reuseUnchangedRuns(previous: AgentRun[], next: AgentRun[]): AgentRun[] {
  const previousById = new Map(previous.map((run) => [run.run_id, run]));
  const merged = next.map((run) => {
    const previousRun = previousById.get(run.run_id);
    return previousRun && JSON.stringify(previousRun) === JSON.stringify(run) ? previousRun : run;
  });
  const unchanged = merged.length === previous.length
    && merged.every((run, index) => run === previous[index]);
  return unchanged ? previous : merged;
}

// What an outcome depends on: a run that changed may have changed the case.
// A pending run and a dry run leave nothing in the case to load.
function outcomeKey(run: AgentRun): string | null {
  if (run.status === 'pending' || run.dry_run) return null;
  return JSON.stringify([run.status, run.annotation_revert_status ?? '', run.stats ?? null]);
}

interface RunOutcomes {
  outcomes: Map<string, AgentRunOutcome>;
  // The runs whose outcome is loading.
  loading: Set<string>;
  // Why a run's last outcome load failed.
  errors: Map<string, string>;
  // Loads the outcomes of runs again, also of runs that did not change.
  reload: (runs: AgentRun[]) => Promise<void>;
  // Loads one run's outcome again.
  retry: (runId: string) => void;
}

// set with items added (add) or removed; set itself when that changes nothing.
function withAll<T>(set: Set<T>, items: T[], add: boolean): Set<T> {
  if (items.every((item) => set.has(item) === add)) return set;
  const next = new Set(set);
  for (const item of items) {
    if (add) next.add(item);
    else next.delete(item);
  }
  return next;
}

// Loads the outcome of each run once, and again when the run changes, with
// one request for all the runs that need it. An equal answer keeps the
// previous object, so the memoized card of a run whose outcome did not change
// does not render again. A failure stays on the run's card until a load
// succeeds.
function useRunOutcomes(runs: AgentRun[]): RunOutcomes {
  const [outcomes, setOutcomes] = useState<Map<string, AgentRunOutcome>>(() => new Map());
  const [loading, setLoading] = useState<Set<string>>(() => new Set());
  const [errors, setErrors] = useState<Map<string, string>>(() => new Map());
  // The key of the outcome each run has, or is loading.
  const loadedKeys = useRef(new Map<string, string>());
  const runsRef = useRef(runs);
  useEffect(() => {
    runsRef.current = runs;
  }, [runs]);

  const load = useCallback(async (targets: AgentRun[], force: boolean) => {
    const wanted: Array<[string, string]> = [];
    for (const run of targets) {
      const key = outcomeKey(run);
      if (key === null || (!force && loadedKeys.current.get(run.run_id) === key)) continue;
      loadedKeys.current.set(run.run_id, key);
      wanted.push([run.run_id, key]);
    }
    const chunks: Array<Array<[string, string]>> = [];
    for (let start = 0; start < wanted.length; start += AGENT_RUN_OUTCOMES_MAX) {
      chunks.push(wanted.slice(start, start + AGENT_RUN_OUTCOMES_MAX));
    }
    await Promise.all(chunks.map(async (chunk) => {
      const runIds = chunk.map(([runId]) => runId);
      // The runs of the chunk whose outcome no later load replaced.
      const current = () => chunk
        .filter(([runId, key]) => loadedKeys.current.get(runId) === key)
        .map(([runId]) => runId);
      setLoading((set) => withAll(set, runIds, true));
      try {
        const answer = await getAgentRunOutcomes(runIds);
        const answered = new Set(current());
        setOutcomes((map) => {
          let next = map;
          for (const outcome of answer.outcomes) {
            if (!answered.has(outcome.run_id)) continue;
            const previous = map.get(outcome.run_id);
            if (previous && JSON.stringify(previous) === JSON.stringify(outcome)) continue;
            if (next === map) next = new Map(map);
            next.set(outcome.run_id, outcome);
          }
          return next;
        });
        setErrors((map) => {
          if (![...answered].some((runId) => map.has(runId))) return map;
          const next = new Map(map);
          for (const runId of answered) next.delete(runId);
          return next;
        });
        setLoading((set) => withAll(set, [...answered], false));
      } catch (err) {
        const failed = current();
        const message = err instanceof Error ? err.message : String(err);
        console.debug('Failed to load agent run outcomes:', err);
        // The next change of the run, Refresh or Retry loads it again.
        for (const runId of failed) loadedKeys.current.delete(runId);
        setErrors((map) => {
          const next = new Map(map);
          for (const runId of failed) next.set(runId, message);
          return next;
        });
        setLoading((set) => withAll(set, failed, false));
      }
    }));
  }, []);

  useEffect(() => {
    void load(runs, false);
  }, [runs, load]);

  const reload = useCallback((targets: AgentRun[]) => load(targets, true), [load]);
  const retry = useCallback((runId: string) => {
    void load(runsRef.current.filter((run) => run.run_id === runId), true);
  }, [load]);

  return { outcomes, loading, errors, reload, retry };
}

// The runs the list shows at first; Load more adds as many.
const RUN_PAGE_SIZE = 50;

// The running and pending runs carry their steps from the run's own route.
async function withRunDetails(runs: AgentRun[], signal?: AbortSignal): Promise<AgentRun[]> {
  return Promise.all(
    runs.map(async (run) => {
      if (run.status === 'running' || run.status === 'pending') {
        try {
          return await getAgentRun(run.run_id, signal);
        } catch {
          return run;
        }
      }
      return run;
    })
  );
}

// What the case's annotations depend on: a change means an agent annotated.
function annotationSnapshotOf(runs: AgentRun[]): string {
  return [...runs]
    .sort((left, right) => left.run_id.localeCompare(right.run_id))
    .map((run) => [
      run.run_id,
      run.status,
      run.stats?.tags_applied || 0,
      run.stats?.comments_added || 0,
      run.stats?.bookmarks_set || 0,
      run.annotation_revert_status || '',
    ].join(':'))
    .join('|');
}

function LoadMoreRuns({
  hasMore,
  loading,
  error,
  onLoadMore,
}: {
  hasMore: boolean;
  loading: boolean;
  error: string | null;
  onLoadMore: () => void;
}) {
  if (!hasMore) return null;
  return (
    <Stack align="center" gap={4} mt="md">
      <Button size="xs" variant="default" loading={loading} onClick={onLoadMore}>
        Load more runs
      </Button>
      {error ? <Text size="xs" c="forensicRed.4">{`Older runs could not be loaded: ${error}`}</Text> : null}
    </Stack>
  );
}

interface AgentManagementPageProps {
  onAnnotationsChanged?: () => void | Promise<void>;
  // Opens the Case view on the items of one run.
  onViewRunInCase?: (run: AgentRun) => void;
}

export function AgentManagementPage({ onAnnotationsChanged, onViewRunInCase }: AgentManagementPageProps) {
  const [runs, setRuns] = useState<AgentRun[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [configModalOpen, setConfigModalOpen] = useState(false);
  const [taskModalOpen, setTaskModalOpen] = useState(false);
  const viewMemory = useAgentsViewMemory();
  const [tab, setTab] = useState(() => viewMemory.tab);
  const annotationSnapshotRef = useRef<string | null>(null);

  // How many runs the list shows: Load more adds a page.
  const runLimitRef = useRef(RUN_PAGE_SIZE);
  const [hasMoreRuns, setHasMoreRuns] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [loadMoreError, setLoadMoreError] = useState<string | null>(null);
  const [refreshing, setRefreshing] = useState(false);
  // The runs of the last load, before React renders them.
  const latestRunsRef = useRef<AgentRun[]>([]);

  // Loads the newest runs, as many as the list shows. The poll passes its
  // signal: an aborted load changes nothing. A failed load resolves to false,
  // so that the poll backs off.
  const loadRuns = useCallback(async (signal?: AbortSignal) => {
    const limit = runLimitRef.current;
    try {
      // One more run than the list shows says whether Load more has any.
      const data = await listAgentRuns(undefined, signal, { limit: limit + 1 });
      const enriched = await withRunDetails(data.slice(0, limit), signal);
      // A load that started before Load more would drop the runs it added.
      if (signal?.aborted || limit !== runLimitRef.current) return;
      const annotationSnapshot = annotationSnapshotOf(enriched);
      const annotationsChanged = annotationSnapshotRef.current !== null
        && annotationSnapshotRef.current !== annotationSnapshot;
      annotationSnapshotRef.current = annotationSnapshot;
      latestRunsRef.current = enriched;
      setRuns((previous) => reuseUnchangedRuns(previous, enriched));
      setHasMoreRuns(data.length > limit);
      setLoadError(null);
      if (annotationsChanged) {
        void Promise.resolve(onAnnotationsChanged?.()).catch((notificationError: unknown) => {
          console.error('Failed to refresh annotations after agent update:', notificationError);
        });
      }
    } catch (err) {
      if (signal?.aborted) return;
      console.error('Failed to load agent runs:', err);
      // Keep the last loaded list; polling continues and clears the error.
      setLoadError(err instanceof Error ? err.message : 'Failed to load agent runs');
      return false;
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  }, [onAnnotationsChanged]);

  // Adds the next page of older runs to the list.
  const loadMoreRuns = async () => {
    const shown = latestRunsRef.current;
    const lastRun = shown[shown.length - 1];
    if (loadingMore || !lastRun) return;
    setLoadingMore(true);
    setLoadMoreError(null);
    try {
      const data = await listAgentRuns(undefined, undefined, { afterRun: lastRun.run_id, limit: RUN_PAGE_SIZE + 1 });
      const older = await withRunDetails(data.slice(0, RUN_PAGE_SIZE));
      const known = new Set(shown.map((run) => run.run_id));
      const merged = [...shown, ...older.filter((run) => !known.has(run.run_id))];
      runLimitRef.current = merged.length;
      annotationSnapshotRef.current = annotationSnapshotOf(merged);
      latestRunsRef.current = merged;
      setRuns((previous) => reuseUnchangedRuns(previous, merged));
      setHasMoreRuns(data.length > RUN_PAGE_SIZE);
    } catch (err) {
      console.error('Failed to load older agent runs:', err);
      setLoadMoreError(err instanceof Error ? err.message : 'Failed to load older agent runs');
    } finally {
      setLoadingMore(false);
    }
  };

  const retryLoadRuns = () => {
    setLoading(true);
    void loadRuns();
  };

  const handleAnnotationsReverted = useCallback(async () => {
    await Promise.all([
      loadRuns(),
      onAnnotationsChanged?.(),
    ]);
  }, [loadRuns, onAnnotationsChanged]);

  useEffect(() => {
    loadRuns();
  }, [loadRuns]);

  // Poll every 3 seconds while a run is active. The page has just loaded the
  // list when one becomes active, so the first poll waits.
  const hasActiveRuns = runs.some((r) => r.status === 'running' || r.status === 'pending');
  usePolling(loadRuns, { baseMs: 3000, enabled: hasActiveRuns, immediate: false });
  const {
    outcomes,
    loading: outcomesLoading,
    errors: outcomeErrors,
    reload: reloadOutcomes,
    retry: retryOutcome,
  } = useRunOutcomes(runs);
  // The outcome props of a run's card. A card that has an outcome keeps it
  // while it loads again, and renders again only if it changed.
  const outcomeProps = (runId: string) => ({
    outcome: outcomes.get(runId),
    outcomeLoading: outcomesLoading.has(runId) && !outcomes.has(runId),
    outcomeError: outcomeErrors.get(runId),
    onRetryOutcome: retryOutcome,
  });

  // Refresh loads the runs and every outcome again: an analyst's decisions on
  // a run's items change its outcome, not the run.
  const refresh = async () => {
    if (refreshing) return;
    setRefreshing(true);
    try {
      await loadRuns();
      await reloadOutcomes(latestRunsRef.current);
    } finally {
      setRefreshing(false);
    }
  };

  const historyUnavailable = loadError !== null && runs.length === 0;
  const activeRuns = runs.filter((r) => r.status === 'running' || r.status === 'pending');
  const finishedRuns = runs.filter((r) =>
    r.status === 'completed' || r.status === 'partial' || r.status === 'failed' || r.status === 'cancelled'
  );

  const stats = {
    active: activeRuns.length,
    completed: finishedRuns.filter((r) => r.status === 'completed').length,
    partial: finishedRuns.filter((r) => r.status === 'partial').length,
    failed: finishedRuns.filter((r) => r.status === 'failed').length,
    totalTags: runs.reduce((sum, r) => sum + (r.stats?.tags_applied || 0), 0),
    totalComments: runs.reduce((sum, r) => sum + (r.stats?.comments_added || 0), 0),
  };

  // The run lists and the scenarios are the rows of the view's sidebar.
  const section = (value: string, icon: React.ReactNode, label: string, count?: number) => (
    <Tabs.Tab value={value} leftSection={<span className="lens-source-icon">{icon}</span>}>
      <span className="lens-source-label">
        <span>{label}</span>
        {count !== undefined ? <span className="lens-source-trail">{count}</span> : null}
      </span>
    </Tabs.Tab>
  );

  return (
    // Only the open run list is mounted, so each run has one card and one
    // poll. The scenario editor stays mounted to keep unsaved YAML. The open
    // tab is kept in the view's memory across view switches.
    <Tabs
      className="lens-body"
      classNames={{ list: 'lens-source-list', tab: 'lens-source-item' }}
      styles={{
        tab: { fontWeight: 'inherit' },
        panel: { flex: 1, minHeight: 0, overflow: 'hidden' },
      }}
      orientation="vertical"
      unstyled
      value={tab}
      onChange={(value) => {
        const next = value ?? 'active';
        setTab(next);
        viewMemory.tab = next;
      }}
      keepMounted={false}
    >
      <nav className="lens-sidebar" aria-label="Agents">
        <Tabs.List aria-label="Agent runs and scenarios" {...tourAnchor('agents-sections')}>
          {section('active', <IconPlayerPlay size={15} />, 'Active', activeRuns.length)}
          {section('completed', <IconChecks size={15} />, 'Finished', finishedRuns.length)}
          {section('all', <IconHistory size={15} />, 'All')}
          {section('scenarios', <IconListDetails size={15} />, 'Scenarios')}
        </Tabs.List>
      </nav>

      <Box style={{ flex: 1, minWidth: 0, minHeight: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
        {/* Header */}
        <Box
          px="lg"
          py="sm"
          style={{ borderBottom: '1px solid var(--mantine-color-dark-5)' }}
        >
          <Group justify="space-between" align="center" wrap="wrap">
            <Box>
              <Title order={2} size="h3">
                Agent Management
              </Title>
              <Group gap="md" mt={4}>
                <Group gap="md">
                  <Badge color="forensicBlue" variant="light">
                    {stats.active} Active
                  </Badge>
                  <Badge color="forensicGreen" variant="light">
                    {stats.completed} Completed
                  </Badge>
                  {stats.partial > 0 && (
                    <Badge color="orange" variant="light">
                      {stats.partial} Partial
                    </Badge>
                  )}
                  {stats.failed > 0 && (
                    <Badge color="forensicRed" variant="light">
                      {stats.failed} Failed
                    </Badge>
                  )}
                </Group>
                <Text size="xs" c="dimmed">
                  {stats.totalTags} tags, {stats.totalComments} comments applied
                </Text>
              </Group>
            </Box>
            <Group gap="xs">
              <Button
                leftSection={<IconRefresh size={14} />}
                variant="default"
                size="xs"
                onClick={() => void refresh()}
                loading={loading || refreshing}
              >
                Refresh
              </Button>
              <Button
                leftSection={<IconSettings size={14} />}
                variant="default"
                size="xs"
                onClick={() => setConfigModalOpen(true)}
                {...tourAnchor('agents-configure')}
              >
                Configure LLM
              </Button>
              <Button
                leftSection={<IconPlayerPlay size={14} />}
                color="forensicBlue"
                size="xs"
                onClick={() => setTaskModalOpen(true)}
                {...tourAnchor('agents-start')}
              >
                Start Agent
              </Button>
            </Group>
          </Group>
        </Box>

        {loadError && (
          <Alert
            mx="lg"
            mt="md"
            color="forensicRed"
            variant="light"
            icon={<IconAlertCircle size={16} />}
            title="Agent runs could not be loaded"
          >
            <Group justify="space-between" gap="sm">
              <Text size="xs">
                {loadError}
                {runs.length > 0 ? ' The list shows the runs from the last successful load.' : ''}
              </Text>
              <Button size="compact-xs" color="forensicRed" onClick={retryLoadRuns} loading={loading}>
                Retry
              </Button>
            </Group>
          </Alert>
        )}

        <Tabs.Panel value="active">
          <ScrollArea h="100%" p="lg">
            {activeRuns.length === 0 ? (
              <EmptyRuns
                title="No agents are running"
                description="Choose a scenario to start a bounded investigation and annotate the case."
                loading={loading}
                unavailable={historyUnavailable}
                onStart={() => setTaskModalOpen(true)}
              />
            ) : (
              <SimpleGrid cols={{ base: 1, sm: 2, lg: 3 }} spacing="md">
                {activeRuns.map((run) => (
                  <AgentRunCard
                    key={run.run_id}
                    run={run}
                    {...outcomeProps(run.run_id)}
                    onStop={loadRuns}
                    onDelete={loadRuns}
                    onAnnotationsReverted={handleAnnotationsReverted}
                    onViewInCase={onViewRunInCase}
                  />
                ))}
              </SimpleGrid>
            )}
          </ScrollArea>
        </Tabs.Panel>

        <Tabs.Panel value="completed">
          <ScrollArea h="100%" p="lg">
            {finishedRuns.length === 0 ? (
              <EmptyRuns
                title="No finished runs yet"
                description="Completed, partial, cancelled, and failed investigations will appear here."
                loading={loading}
                unavailable={historyUnavailable}
                onStart={() => setTaskModalOpen(true)}
              />
            ) : (
              <SimpleGrid cols={{ base: 1, sm: 2, lg: 3 }} spacing="md">
                {finishedRuns.map((run) => (
                  <AgentRunCard
                    key={run.run_id}
                    run={run}
                    {...outcomeProps(run.run_id)}
                    onDelete={loadRuns}
                    onAnnotationsReverted={handleAnnotationsReverted}
                    onViewInCase={onViewRunInCase}
                  />
                ))}
              </SimpleGrid>
            )}
            <LoadMoreRuns hasMore={hasMoreRuns} loading={loadingMore} error={loadMoreError} onLoadMore={() => void loadMoreRuns()} />
          </ScrollArea>
        </Tabs.Panel>

        <Tabs.Panel value="all">
          <ScrollArea h="100%" p="lg">
            {runs.length === 0 ? (
              <EmptyRuns
                title="No agent history"
                description="Start an agent to investigate and annotate case evidence."
                loading={loading}
                unavailable={historyUnavailable}
                onStart={() => setTaskModalOpen(true)}
              />
            ) : (
              <SimpleGrid cols={{ base: 1, sm: 2, lg: 3 }} spacing="md">
                {runs.map((run) => (
                  <AgentRunCard
                    key={run.run_id}
                    run={run}
                    {...outcomeProps(run.run_id)}
                    onStop={loadRuns}
                    onDelete={loadRuns}
                    onAnnotationsReverted={handleAnnotationsReverted}
                    onViewInCase={onViewRunInCase}
                  />
                ))}
              </SimpleGrid>
            )}
            <LoadMoreRuns hasMore={hasMoreRuns} loading={loadingMore} error={loadMoreError} onLoadMore={() => void loadMoreRuns()} />
            <AnnotationOnlyRuns reloadKey={runs} onAnnotationsReverted={handleAnnotationsReverted} />
          </ScrollArea>
        </Tabs.Panel>

        <Tabs.Panel value="scenarios" keepMounted>
          <ScenarioManager />
        </Tabs.Panel>
      </Box>

      {/* Modals */}
      <AgentConfigModal
        opened={configModalOpen}
        onClose={() => setConfigModalOpen(false)}
        onSave={loadRuns}
      />
      <AgentTaskModal
        opened={taskModalOpen}
        onClose={() => setTaskModalOpen(false)}
        onStart={loadRuns}
        runs={runs}
      />
    </Tabs>
  );
}
