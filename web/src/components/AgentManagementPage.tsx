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
} from '@mantine/core';
import { IconAlertCircle, IconPlayerPlay, IconSettings, IconRefresh, IconRobot } from '@tabler/icons-react';
import { AgentRunCard } from './AgentRunCard';
import { AnnotationOnlyRuns } from './AnnotationOnlyRuns';
import { AgentConfigModal } from './AgentConfigModal';
import { AgentTaskModal } from './AgentTaskModal';
import { ScenarioManager } from './ScenarioManager';
import { listAgentRuns, getAgentRun, getAgentRunOutcome } from '../api/agents';
import type { AgentRun, AgentRunOutcome } from '../api/types';
import { useAgentsViewMemory } from '../hooks/useAgentsViewMemory';
import { usePolling } from '../hooks/usePolling';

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
    <Stack
      p="xl"
      gap="sm"
      align="center"
      style={{
        background: 'var(--mantine-color-dark-7)',
        borderRadius: 'var(--mantine-radius-md)',
        textAlign: 'center',
      }}
    >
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

// Loads the outcome of each run once, and again when the run changes. An
// equal answer keeps the previous object, so the memoized card of a run
// whose outcome did not change does not render again.
function useRunOutcomes(runs: AgentRun[]): Map<string, AgentRunOutcome> {
  const [outcomes, setOutcomes] = useState<Map<string, AgentRunOutcome>>(() => new Map());
  // The key of the outcome each run has, or is loading.
  const loadedKeys = useRef(new Map<string, string>());

  useEffect(() => {
    for (const run of runs) {
      const key = outcomeKey(run);
      if (key === null || loadedKeys.current.get(run.run_id) === key) continue;
      loadedKeys.current.set(run.run_id, key);
      getAgentRunOutcome(run.run_id).then((outcome) => {
        if (loadedKeys.current.get(run.run_id) !== key) return;
        setOutcomes((current) => {
          const previous = current.get(run.run_id);
          if (previous && JSON.stringify(previous) === JSON.stringify(outcome)) return current;
          return new Map(current).set(run.run_id, outcome);
        });
      }).catch((err: unknown) => {
        // The next change of the run loads it again.
        if (loadedKeys.current.get(run.run_id) === key) loadedKeys.current.delete(run.run_id);
        console.debug('Failed to load agent run outcome:', err);
      });
    }
  }, [runs]);

  return outcomes;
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

  // Loads the run list. The poll passes its signal: an aborted load changes
  // nothing. A failed load resolves to false, so that the poll backs off.
  const loadRuns = useCallback(async (signal?: AbortSignal) => {
    try {
      const data = await listAgentRuns(undefined, signal);
      // Enrich runs with full details
      const enriched = await Promise.all(
        data.map(async (run) => {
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
      if (signal?.aborted) return;
      const annotationSnapshot = [...enriched]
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
      const annotationsChanged = annotationSnapshotRef.current !== null
        && annotationSnapshotRef.current !== annotationSnapshot;
      annotationSnapshotRef.current = annotationSnapshot;
      setRuns((previous) => reuseUnchangedRuns(previous, enriched));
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
  const outcomes = useRunOutcomes(runs);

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

  return (
    <Box style={{ flex: 1, display: 'flex', flexDirection: 'column', background: 'var(--mantine-color-dark-8)', minHeight: 0, overflow: 'hidden' }}>
      {/* Header */}
      <Box
        p="md"
        style={{
          background: 'var(--mantine-color-dark-7)',
          borderBottom: '1px solid var(--mantine-color-dark-5)',
        }}
      >
        <Group justify="space-between" align="center" wrap="wrap">
          <Box>
            <Text size="lg" fw={600} mb={4}>
              Agent Management
            </Text>
            <Group gap="md" mt="xs">
              <Group gap="xs">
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
              variant="subtle"
              color="gray"
              size="xs"
              onClick={() => void loadRuns()}
              loading={loading}
            >
              Refresh
            </Button>
            <Button
              leftSection={<IconSettings size={14} />}
              variant="subtle"
              color="gray"
              size="xs"
              onClick={() => setConfigModalOpen(true)}
            >
              Configure LLM
            </Button>
            <Button
              leftSection={<IconPlayerPlay size={14} />}
              color="forensicBlue"
              size="xs"
              onClick={() => setTaskModalOpen(true)}
            >
              Start Agent
            </Button>
          </Group>
        </Group>
      </Box>

      {loadError && (
        <Alert
          mx="md"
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

      {/* Main content */}
      <Box style={{ flex: 1, overflow: 'hidden' }}>
        {/* Only the open run list is mounted, so each run has one card and
            one poll. The scenario editor stays mounted to keep unsaved YAML.
            The open tab is kept in the view's memory across view switches. */}
        <Tabs
          value={tab}
          onChange={(value) => {
            const next = value ?? 'active';
            setTab(next);
            viewMemory.tab = next;
          }}
          keepMounted={false}
          styles={{
            root: { height: '100%', display: 'flex', flexDirection: 'column' },
            panel: { flex: 1, overflow: 'hidden' },
          }}
        >
          <Box px="md" pt="md" style={{ borderBottom: '1px solid var(--mantine-color-dark-5)' }}>
            <Tabs.List>
              <Tabs.Tab value="active" rightSection={<Badge size="xs" variant="filled">{activeRuns.length}</Badge>}>
                Active
              </Tabs.Tab>
              <Tabs.Tab value="completed" rightSection={<Badge size="xs" variant="filled">{finishedRuns.length}</Badge>}>
                Finished
              </Tabs.Tab>
              <Tabs.Tab value="all">
                All
              </Tabs.Tab>
              <Tabs.Tab value="scenarios">
                Scenarios
              </Tabs.Tab>
            </Tabs.List>
          </Box>

          <Tabs.Panel value="active">
            <ScrollArea h="100%" p="md">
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
                      outcome={outcomes.get(run.run_id)}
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
            <ScrollArea h="100%" p="md">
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
                      outcome={outcomes.get(run.run_id)}
                      onDelete={loadRuns}
                      onAnnotationsReverted={handleAnnotationsReverted}
                      onViewInCase={onViewRunInCase}
                    />
                  ))}
                </SimpleGrid>
              )}
            </ScrollArea>
          </Tabs.Panel>

          <Tabs.Panel value="all">
            <ScrollArea h="100%" p="md">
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
                      outcome={outcomes.get(run.run_id)}
                      onStop={loadRuns}
                      onDelete={loadRuns}
                      onAnnotationsReverted={handleAnnotationsReverted}
                      onViewInCase={onViewRunInCase}
                    />
                  ))}
                </SimpleGrid>
              )}
              <AnnotationOnlyRuns reloadKey={runs} onAnnotationsReverted={handleAnnotationsReverted} />
            </ScrollArea>
          </Tabs.Panel>

          <Tabs.Panel value="scenarios" keepMounted>
            <ScenarioManager />
          </Tabs.Panel>
        </Tabs>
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
    </Box>
  );
}
