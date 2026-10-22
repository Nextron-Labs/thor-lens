import { useRef, useCallback, useEffect, useLayoutEffect, useMemo, useState } from 'react';
import { Box, Alert, Group, Button, CloseButton, Drawer, Loader, Stack, Text } from '@mantine/core';
import { useMediaQuery } from '@mantine/hooks';
import { IconAlertTriangle, IconInfoCircle } from '@tabler/icons-react';
import { Header } from './components/Header';
import { TimelineHistogram } from './components/TimelineHistogram';
import { FiltersPanel } from './components/FiltersPanel';
import { EventTable } from './components/EventTable';
import { DetailPane } from './components/DetailPane';
import { SettingsModal } from './components/SettingsModal';
import { KeyboardHints } from './components/KeyboardHints';
import { ResizableLayout } from './components/ResizableLayout';
import { TextSelectionMenu } from './components/TextSelectionMenu';
import { EventContextMenu } from './components/EventContextMenu';
import { AgentManagementPage } from './components/AgentManagementPage';
import { CaseView } from './components/CaseView';
import { CompactDetailDrawer } from './components/CompactDetailDrawer';
import { EvidenceScopeBar } from './components/EvidenceScopeBar';
import { UndoToast } from './components/UndoToast';
import { LiveCaseStatus } from './components/LiveCaseStatus';
import { ServiceOperationsView } from './components/ServiceOperationsView';
import * as api from './api/client';
import type { EventDetail, EventSummary, MCPInfo, ServerAppState } from './api/types';
import { useAppState, DEFAULT_FILTERS, type Filters } from './hooks/useAppState';
import { useKeyboard, extractParentPath } from './hooks/useKeyboard';
import { shallowEqual } from './utils/shallowEqual';

export type ViewMode = 'timeline' | 'case' | 'agents' | 'operations';

type TimelineSelectionSnapshot = {
  from: string | null;
  to: string | null;
  includeOutliers: boolean;
};

type UndoNotice = {
  id: number;
  message: string;
  onUndo: () => void | Promise<void>;
};

type InspectorEntry = {
  event: EventDetail;
  referenceTarget?: string;
};

const CONFIGURED_TIMELINE_SELECTION: TimelineSelectionSnapshot = {
  from: null,
  to: null,
  includeOutliers: false,
};
const FULL_CASE_TIMELINE_SELECTION: TimelineSelectionSnapshot = {
  from: null,
  to: null,
  includeOutliers: true,
};
const MAX_TIMELINE_SELECTION_HISTORY = 50;
const MAX_INSPECTOR_DEPTH = 25;
const TAG_FACET_REFRESH_INTERVAL_MS = 5000;
const MAX_COMPARED_HOSTS = 4;
const HOST_COMPARISON_STORAGE_PREFIX = 'thor-lens:timeline-host-comparison:v1';

function PendingDetailPane({
  event,
  error,
  onRetry,
  onClose,
}: {
  event: EventSummary;
  error: string | null;
  onRetry: () => void;
  onClose: () => void;
}) {
  return (
    <Box
      h="100%"
      aria-busy={!error}
      style={{
        display: 'flex',
        flexDirection: 'column',
        background: 'var(--mantine-color-dark-7)',
      }}
    >
      <Group
        justify="space-between"
        gap="xs"
        wrap="nowrap"
        px="sm"
        py="xs"
        style={{ borderBottom: '1px solid var(--mantine-color-dark-5)' }}
      >
        <Box style={{ minWidth: 0 }}>
          <Text size="xs" c="dimmed" tt="uppercase">
            {event.object_type}{event.hostname ? ` · ${event.hostname}` : ''}
          </Text>
          <Text size="sm" fw={600} truncate>
            {event.title || event.entity || 'Selected evidence'}
          </Text>
        </Box>
        <CloseButton aria-label="Close evidence details" onClick={onClose} />
      </Group>

      <Stack flex={1} align="center" justify="center" gap="sm" px="lg" ta="center">
        {error ? (
          <Alert
            color="forensicYellow"
            variant="light"
            icon={<IconAlertTriangle size={16} />}
            title="Evidence details could not be loaded"
            role="alert"
          >
            <Stack gap="xs">
              <Text size="xs" c="dimmed">{error}</Text>
              <Button size="compact-xs" variant="light" color="forensicYellow" onClick={onRetry}>
                Retry
              </Button>
            </Stack>
          </Alert>
        ) : (
          <>
            <Loader size="sm" color="forensicBlue" />
            <Box role="status" aria-live="polite">
              <Text size="sm">Loading selected evidence…</Text>
              <Text size="xs" c="dimmed" mt={4}>
                The sidebar will follow the highlighted row.
              </Text>
            </Box>
          </>
        )}
      </Stack>
    </Box>
  );
}

function hostComparisonStorageKey(caseName: string, importTime: string): string {
  return [
    HOST_COMPARISON_STORAGE_PREFIX,
    encodeURIComponent(caseName),
    encodeURIComponent(importTime),
  ].join(':');
}

function validateComparedHostnames(
  hostnames: string[],
  availableHostnames: string[],
): string[] {
  if (availableHostnames.length <= 1) return [];
  const available = new Set(availableHostnames);
  return [...new Set(hostnames)]
    .filter((hostname) => available.has(hostname))
    .slice(0, MAX_COMPARED_HOSTS);
}

function comparedHostnamesEqual(left: string[], right: string[]): boolean {
  return left.length === right.length
    && left.every((hostname, index) => hostname === right[index]);
}

const NON_MEANINGFUL_FACET_VALUES = new Set([
  '',
  '(empty)',
  '(unknown)',
  'legacy',
  'unknown',
]);

function hasMeaningfulFacetValue(
  counts: Record<string, number> | undefined,
  additionallyIgnoredValue?: string,
): boolean {
  return Object.entries(counts || {}).some(([value, count]) => {
    const normalizedValue = value.trim().toLowerCase();
    return count > 0
      && !NON_MEANINGFUL_FACET_VALUES.has(normalizedValue)
      && normalizedValue !== additionallyIgnoredValue;
  });
}

function formatUtcFilterDateTime(d: Date): string {
  return d.toISOString().slice(0, 19);
}

interface AppProps {
  activeCaseName: string;
  caseActivationID: string;
  initialView?: Extract<ViewMode, 'timeline' | 'operations'>;
  onCloseCase: (caseActivationID: string) => Promise<void>;
  onServiceCaseChanged: (appState: ServerAppState) => void;
}

function App({
  activeCaseName,
  caseActivationID,
  initialView = 'timeline',
  onCloseCase,
  onServiceCaseChanged,
}: AppProps) {
  const [viewMode, setViewMode] = useState<ViewMode>(initialView);
  const compactLayout = useMediaQuery('(max-width: 68.75em)') ?? false;
  const [filtersDrawerOpen, setFiltersDrawerOpen] = useState(false);
  const [undoNotice, setUndoNotice] = useState<UndoNotice | null>(null);
  const [caseRefreshVersion, setCaseRefreshVersion] = useState(0);
  const [importWarningDismissed, setImportWarningDismissed] = useState(false);
  const [ingestionWarningDismissed, setIngestionWarningDismissed] = useState(false);
  const [mcpInfo, setMCPInfo] = useState<MCPInfo | undefined>();
  const serviceStateRequestIDRef = useRef(0);
  const inspectorRequestIDRef = useRef(0);
  const [comparedHostnames, setComparedHostnamesState] = useState<string[]>([]);
  const hostComparisonCaseRef = useRef<{
    key: string | null;
    hydrated: boolean;
    autoFollow: boolean;
  }>({
    key: null,
    hydrated: false,
    autoFollow: true,
  });
  const [timelineSelectionHistory, setTimelineSelectionHistory] = useState<{
    entries: TimelineSelectionSnapshot[];
    index: number;
  }>({
    entries: [CONFIGURED_TIMELINE_SELECTION],
    index: 0,
  });
  const {
    meta,
    uiConfig,
    buckets,
    scoreBuckets,
    baselineBuckets,
    baselineScoreBuckets,
    bucketSize,
    bucketSizeOverride,
    bucketSizeAvailability,
    setBucketSizeOverride,
    setHistogramMaxBuckets,
    histogramMode,
    setHistogramMode,
    events,
    totalEvents,
    selectedEvent,
    eventDetail,
    eventDetailLoadError,
    objectTypeCounts,
    objectTypeCountsReady,
    allTags,
    allTimeKinds,
    allTimeBases,
    allRecordKinds,
    hostnameCounts,
    scanStateCounts,
    hiddenEventsCount,
    eventLoadError,
    histogramLoadError,
    histogramRangeReady,
    caseRangeMinDate,
    caseRangeMaxDate,
    facetCountsLoadError,
    loading,
    histogramLoading,
    loadingMore,
    hasMore,
    showSettings,
    setShowSettings,
    showDetailPanel,
    setShowDetailPanel: setDetailPanelVisible,
    filters,
    setFilters,
    sortMode,
    setSortMode,
    observationTimeAvailable,
    brushSelection,
    setBrushSelection,
    exclusionFilters,
    addExclusionFilter,
    removeExclusionFilter,
    selectEvent: selectTimelineEvent,
    selectNext: selectNextTimelineEvent,
    selectPrev: selectPrevTimelineEvent,
    loadEvents,
    refreshTags,
    refreshData,
    retryHistogram,
    retryFacetCounts,
    loadMoreEvents,
    loadEventDetail,
    saveSettings,
    addTagToEvent,
    removeTagFromEvent,
    toggleBookmark,
    setHumanBookmark,
    forceIncludeOutliers,
    setForceIncludeOutliers,
    clearAllTags,
  } = useAppState();

  // Invalidate pending drill-downs at the start of a navigation action, even
  // before React commits the new row or panel visibility.
  const selectEvent = useCallback((event: EventSummary) => {
    inspectorRequestIDRef.current += 1;
    selectTimelineEvent(event);
  }, [selectTimelineEvent]);

  const selectNext = useCallback(() => {
    inspectorRequestIDRef.current += 1;
    selectNextTimelineEvent();
  }, [selectNextTimelineEvent]);

  const selectPrev = useCallback(() => {
    inspectorRequestIDRef.current += 1;
    selectPrevTimelineEvent();
  }, [selectPrevTimelineEvent]);

  const setShowDetailPanel = useCallback((visible: boolean) => {
    if (!visible) inspectorRequestIDRef.current += 1;
    setDetailPanelVisible(visible);
  }, [setDetailPanelVisible]);

  // Selection can also be cleared by a data refresh. Invalidate those changes
  // before asynchronous work can attach to the newly committed inspector.
  useLayoutEffect(() => {
    inspectorRequestIDRef.current += 1;
    return () => { inspectorRequestIDRef.current += 1; };
  }, [selectedEvent?.event_id, showDetailPanel, viewMode]);

  const refreshMCPInfo = useCallback(async (signal?: AbortSignal) => {
    const requestID = serviceStateRequestIDRef.current + 1;
    serviceStateRequestIDRef.current = requestID;
    const appState = await api.getAppState(signal);
    if (signal?.aborted || requestID !== serviceStateRequestIDRef.current) return;
    if (appState.mode !== 'ready'
      || appState.active_case?.name !== activeCaseName
      || appState.mcp?.case_activation_id !== caseActivationID) {
      onServiceCaseChanged(appState);
      return;
    }
    // Polled every 5 s: keep the previous object when nothing changed so an
    // idle Timeline does not re-render.
    setMCPInfo((previous) => (shallowEqual(previous, appState.mcp) ? previous : appState.mcp));
  }, [activeCaseName, caseActivationID, onServiceCaseChanged]);

  useEffect(() => {
    const controller = new AbortController();
    const refresh = () => {
      if (document.hidden) return;
      void refreshMCPInfo(controller.signal)
        .catch((error: unknown) => {
          if (error instanceof DOMException && error.name === 'AbortError') return;
          console.warn('Could not load MCP connection details:', error);
        });
    };

    refresh();
    const interval = window.setInterval(refresh, 5000);
    window.addEventListener('focus', refresh);

    return () => {
      serviceStateRequestIDRef.current += 1;
      controller.abort();
      window.clearInterval(interval);
      window.removeEventListener('focus', refresh);
    };
  }, [refreshMCPInfo, showSettings]);

  const availableHostnames = useMemo(() => (
    [...new Set([
      ...(meta?.hostnames || []),
      ...Object.keys(hostnameCounts),
    ])]
      .map((hostname) => hostname.trim())
      .filter((hostname) => hostname && hostname.toLowerCase() !== '(unknown)')
      .sort((left, right) => left.localeCompare(right))
  ), [hostnameCounts, meta?.hostnames]);
  const observedHostCount = useMemo(() => new Set(
    availableHostnames.map((hostname) => hostname.toLowerCase()),
  ).size, [availableHostnames]);
  const comparisonStorageKey = meta?.case_name
    ? hostComparisonStorageKey(meta.case_name, meta.import_time || '')
    : null;

  useEffect(() => {
    const currentCase = hostComparisonCaseRef.current;
    if (currentCase.key !== comparisonStorageKey) {
      hostComparisonCaseRef.current = {
        key: comparisonStorageKey,
        hydrated: false,
        autoFollow: true,
      };
      setComparedHostnamesState([]);
    }

    if (!comparisonStorageKey || availableHostnames.length === 0) return;

    if (!hostComparisonCaseRef.current.hydrated) {
      let storedSelection: string[] | null = null;
      try {
        const storedValue = window.localStorage.getItem(comparisonStorageKey);
        if (storedValue !== null) {
          const parsedValue: unknown = JSON.parse(storedValue);
          if (Array.isArray(parsedValue) && parsedValue.every((value) => typeof value === 'string')) {
            storedSelection = parsedValue;
          }
        }
      } catch (storageError) {
        console.warn('Could not restore the timeline host comparison:', storageError);
      }

      const initialSelection = validateComparedHostnames(
        storedSelection ?? (
          availableHostnames.length > 1 && availableHostnames.length <= MAX_COMPARED_HOSTS
            ? availableHostnames
            : []
        ),
        availableHostnames,
      );
      hostComparisonCaseRef.current = {
        key: comparisonStorageKey,
        hydrated: true,
        autoFollow: storedSelection === null,
      };
      setComparedHostnamesState(initialSelection);
      return;
    }

    // A live receiver case commonly starts with one host and discovers more
    // while it is already open. Keep the default comparison in sync up to the
    // four-host visual limit, but stop doing so as soon as the analyst makes an
    // explicit selection (which is persisted below).
    if (hostComparisonCaseRef.current.autoFollow) {
      const automaticSelection = availableHostnames.length > 1
        && availableHostnames.length <= MAX_COMPARED_HOSTS
        ? availableHostnames
        : [];
      if (!comparedHostnamesEqual(automaticSelection, comparedHostnames)) {
        setComparedHostnamesState(automaticSelection);
      }
      return;
    }

    const validatedSelection = validateComparedHostnames(comparedHostnames, availableHostnames);
    if (comparedHostnamesEqual(validatedSelection, comparedHostnames)) return;
    setComparedHostnamesState(validatedSelection);
    try {
      window.localStorage.setItem(comparisonStorageKey, JSON.stringify(validatedSelection));
    } catch (storageError) {
      console.warn('Could not save the timeline host comparison:', storageError);
    }
  }, [availableHostnames, comparedHostnames, comparisonStorageKey]);

  const setComparedHostnames = useCallback((hostnames: string[]) => {
    const validatedSelection = validateComparedHostnames(hostnames, availableHostnames);
    hostComparisonCaseRef.current.autoFollow = false;
    setComparedHostnamesState(validatedSelection);
    if (!comparisonStorageKey) return;
    try {
      window.localStorage.setItem(comparisonStorageKey, JSON.stringify(validatedSelection));
    } catch (storageError) {
      console.warn('Could not save the timeline host comparison:', storageError);
    }
  }, [availableHostnames, comparisonStorageKey]);

  const searchInputRef = useRef<HTMLInputElement>(null!);
  const tagInputRef = useRef<HTMLInputElement>(null!);
  const [contextMenuState, setContextMenuState] = useState<{
    event: EventSummary;
    x: number;
    y: number;
  } | null>(null);
  const [inspectorStack, setInspectorStack] = useState<InspectorEntry[]>([]);
  const inspectorMatchesSelection = Boolean(
    selectedEvent && inspectorStack[0]?.event.event_id === selectedEvent.event_id,
  );
  const inspectedEntry = inspectorMatchesSelection
    ? inspectorStack[inspectorStack.length - 1]
    : undefined;
  const inspectedEvent = inspectedEntry?.event;
  const inspectorParent = inspectorStack.length > 1
    ? inspectorStack[inspectorStack.length - 2].event
    : undefined;

  // A table selection starts a new inspection. Refreshes of the root event
  // update it in place without discarding any reference drill-down above it.
  useEffect(() => {
    if (!selectedEvent || !eventDetail || selectedEvent.event_id !== eventDetail.event_id) return;
    setInspectorStack((current) => {
      if (current[0]?.event.event_id !== eventDetail.event_id) {
        return [{ event: eventDetail }];
      }
      return current.map((entry, index) => index === 0 ? { ...entry, event: eventDetail } : entry);
    });
  }, [eventDetail, selectedEvent]);

  const refreshInspectedEvent = useCallback(async (eventId: string) => {
    const detail = await api.getEventDetail(eventId);
    setInspectorStack((current) => current.map((entry) => (
      entry.event.event_id === eventId ? { ...entry, event: detail } : entry
    )));
    return detail;
  }, []);

  const inspectRelatedEvent = useCallback(async (
    event: EventSummary,
    referenceTarget?: string,
  ) => {
    const requestID = ++inspectorRequestIDRef.current;
    const detail = await api.getEventDetail(event.event_id);
    if (requestID !== inspectorRequestIDRef.current) return;
    setInspectorStack((current) => {
      if (requestID !== inspectorRequestIDRef.current) return current;
      if (current[current.length - 1]?.event.event_id === detail.event_id) return current;
      const next = [...current, { event: detail, referenceTarget }];
      if (next.length <= MAX_INSPECTOR_DEPTH) return next;
      return [next[0], ...next.slice(-(MAX_INSPECTOR_DEPTH - 1))];
    });
    setShowDetailPanel(true);
  }, [setShowDetailPanel]);

  const inspectPreviousEvent = useCallback(() => {
    inspectorRequestIDRef.current += 1;
    setInspectorStack((current) => current.length > 1 ? current.slice(0, -1) : current);
  }, []);

  const openContextMenu = useCallback((event: EventSummary, x: number, y: number) => {
    setContextMenuState({ event, x, y });
  }, []);

  // Stable, so the memoized table rows do not re-render on every App render.
  const openTableContextMenu = useCallback((
    event: EventSummary,
    position: { x: number; y: number },
  ) => {
    openContextMenu(event, position.x, position.y);
  }, [openContextMenu]);

  const closeContextMenu = useCallback(() => {
    setContextMenuState(null);
  }, []);

  const closeDetailPanel = useCallback(() => {
    setShowDetailPanel(false);
  }, [setShowDetailPanel]);

  const navigateToCase = useCallback(() => {
    if (viewMode !== 'case') setShowDetailPanel(false);
    setViewMode('case');
  }, [setShowDetailPanel, viewMode]);

  const navigateToTimeline = useCallback(() => {
    setViewMode('timeline');
    void refreshData().catch((refreshError: unknown) => {
      console.error('Failed to refresh Timeline data:', refreshError);
    });
  }, [refreshData]);

  const navigateToOperations = useCallback(() => {
    setViewMode('operations');
  }, []);

  const handleAgentAnnotationsChanged = useCallback(async () => {
    setCaseRefreshVersion((version) => version + 1);
    await refreshTags();
  }, [refreshTags]);

  // Agent runs continue in the background after the user returns to Timeline.
  // Keep the lightweight tag facet current without reloading the large event
  // result set on every worker update.
  useEffect(() => {
    if (viewMode !== 'timeline') return;
    const interval = window.setInterval(() => {
      void refreshTags().catch((refreshError: unknown) => {
        console.warn('Failed to refresh Timeline tags:', refreshError);
      });
    }, TAG_FACET_REFRESH_INTERVAL_MS);
    return () => window.clearInterval(interval);
  }, [refreshTags, viewMode]);

  useEffect(() => {
    setImportWarningDismissed(false);
  }, [meta?.case_name, meta?.import_time]);

  const resetFilters = useCallback(
    (overrides: Partial<Filters> = {}) => {
      setFilters({ ...DEFAULT_FILTERS, ...overrides });
    },
    [setFilters]
  );

  const revealInspectedEvent = useCallback((
    event: EventDetail,
    referenceTarget?: string,
  ) => {
    resetFilters(referenceTarget ? { search: referenceTarget } : {});
    setBrushSelection(null);
    setForceIncludeOutliers(true);
    setTimelineSelectionHistory({
      entries: [FULL_CASE_TIMELINE_SELECTION],
      index: 0,
    });
    selectEvent(event);
    setViewMode('timeline');
  }, [resetFilters, selectEvent, setBrushSelection, setForceIncludeOutliers]);

  const showUndo = useCallback((message: string, onUndo: UndoNotice['onUndo']) => {
    setUndoNotice({
      id: Date.now(),
      message,
      onUndo,
    });
  }, []);

  const handleToggleBookmark = useCallback(async () => {
    const change = await toggleBookmark();
    if (!change) return;
    setCaseRefreshVersion((version) => version + 1);
    showUndo(
      change.nextState ? 'Analyst bookmark added' : 'Analyst bookmark removed',
      async () => {
        await setHumanBookmark(change.eventId, change.previousState);
        setCaseRefreshVersion((version) => version + 1);
      },
    );
  }, [setHumanBookmark, showUndo, toggleBookmark]);

  const handleAddInspectedTag = useCallback(async (tag: string) => {
    const eventId = inspectedEvent?.event_id;
    const normalizedTag = tag.trim();
    if (!eventId || !normalizedTag) return;
    const created = await addTagToEvent(eventId, normalizedTag);
    await refreshInspectedEvent(eventId);
    setCaseRefreshVersion((version) => version + 1);
    // Re-adding a tag the event already has changes nothing; undoing it would
    // remove the existing tag.
    if (!created) return;
    showUndo(`Tag “${normalizedTag}” added`, async () => {
      await removeTagFromEvent(eventId, normalizedTag);
      await refreshInspectedEvent(eventId);
      setCaseRefreshVersion((version) => version + 1);
    });
  }, [addTagToEvent, inspectedEvent?.event_id, refreshInspectedEvent, removeTagFromEvent, showUndo]);

  const handleRemoveInspectedTag = useCallback(async (tag: string) => {
    const eventId = inspectedEvent?.event_id;
    if (!eventId) return;
    await removeTagFromEvent(eventId, tag);
    await refreshInspectedEvent(eventId);
    setCaseRefreshVersion((version) => version + 1);
    showUndo(`Tag “${tag}” removed`, async () => {
      await addTagToEvent(eventId, tag);
      await refreshInspectedEvent(eventId);
      setCaseRefreshVersion((version) => version + 1);
    });
  }, [addTagToEvent, inspectedEvent?.event_id, refreshInspectedEvent, removeTagFromEvent, showUndo]);

  const handleAddInspectedComment = useCallback(async (comment: string) => {
    const eventId = inspectedEvent?.event_id;
    const normalizedComment = comment.trim();
    if (!eventId || !normalizedComment) return;
    await api.addComment(eventId, normalizedComment);
    await refreshInspectedEvent(eventId);
    setCaseRefreshVersion((version) => version + 1);
  }, [inspectedEvent?.event_id, refreshInspectedEvent]);

  const handleToggleInspectedBookmark = useCallback(async () => {
    if (!inspectedEvent) return;
    const eventId = inspectedEvent.event_id;
    const previousState = inspectedEvent.bookmark_categories?.includes('human') || false;
    await setHumanBookmark(eventId, !previousState);
    await refreshInspectedEvent(eventId);
    setCaseRefreshVersion((version) => version + 1);
    showUndo(
      previousState ? 'Analyst bookmark removed' : 'Analyst bookmark added',
      async () => {
        await setHumanBookmark(eventId, previousState);
        await refreshInspectedEvent(eventId);
        setCaseRefreshVersion((version) => version + 1);
      },
    );
  }, [inspectedEvent, refreshInspectedEvent, setHumanBookmark, showUndo]);

  const handleClearAllTags = useCallback(async () => {
    await clearAllTags();
    setCaseRefreshVersion((version) => version + 1);
  }, [clearAllTags]);

  const handleAddExclusion = useCallback(async (
    pattern: string,
    filterType: 'entity' | 'path' = 'entity',
  ) => {
    const created = await addExclusionFilter(pattern, filterType);
    // undefined when the pattern was already saved: there is nothing to undo.
    if (!created) return;
    showUndo(
      filterType === 'path' ? 'Path exclusion added' : 'Entity exclusion added',
      async () => {
        await removeExclusionFilter(created.id);
      },
    );
  }, [addExclusionFilter, removeExclusionFilter, showUndo]);

  const handleRemoveExclusion = useCallback(async (id: number) => {
    const removed = await removeExclusionFilter(id);
    if (!removed) return;
    showUndo(
      'Exclusion removed',
      async () => {
        await addExclusionFilter(removed.pattern, removed.filter_type);
      },
    );
  }, [addExclusionFilter, removeExclusionFilter, showUndo]);

  const selectionsEqual = useCallback(
    (a: TimelineSelectionSnapshot, b: TimelineSelectionSnapshot) =>
      a.from === b.from
      && a.to === b.to
      && a.includeOutliers === b.includeOutliers,
    []
  );

  const pushTimelineSelectionHistory = useCallback(
    (selection: TimelineSelectionSnapshot) => {
      setTimelineSelectionHistory((previous) => {
        const current = previous.entries[previous.index] || CONFIGURED_TIMELINE_SELECTION;
        if (selectionsEqual(current, selection)) {
          return previous;
        }

        const entries = [...previous.entries.slice(0, previous.index + 1), selection];
        const trimmedEntries = entries.slice(-MAX_TIMELINE_SELECTION_HISTORY);

        return {
          entries: trimmedEntries,
          index: trimmedEntries.length - 1,
        };
      });
    },
    [selectionsEqual]
  );

  const applyTimelineSelection = useCallback(
    (selection: TimelineSelectionSnapshot, options: { recordHistory?: boolean } = {}) => {
      const recordHistory = options.recordHistory ?? true;
      setFilters((f) => ({ ...f, from: selection.from, to: selection.to }));
      if (selection.from && selection.to) {
        setBrushSelection({ from: selection.from, to: selection.to });
      } else {
        setBrushSelection(null);
      }
      setForceIncludeOutliers(selection.includeOutliers);
      if (recordHistory) {
        pushTimelineSelectionHistory(selection);
      }
    },
    [setFilters, setBrushSelection, setForceIncludeOutliers, pushTimelineSelectionHistory]
  );

  const navigateTimelineSelectionHistory = useCallback(
    (direction: -1 | 1) => {
      const nextIndex = timelineSelectionHistory.index + direction;
      if (nextIndex < 0 || nextIndex >= timelineSelectionHistory.entries.length) {
        return;
      }

      const selection = timelineSelectionHistory.entries[nextIndex];
      setTimelineSelectionHistory((previous) => ({ ...previous, index: nextIndex }));
      applyTimelineSelection(selection, { recordHistory: false });
    },
    [timelineSelectionHistory, applyTimelineSelection]
  );

  const showRelatedByLocation = useCallback(
    (parentPath: string) => {
      if (!parentPath) return;
      resetFilters({ search: parentPath });
      setBrushSelection(null);
      pushTimelineSelectionHistory(CONFIGURED_TIMELINE_SELECTION);
    },
    [resetFilters, setBrushSelection, pushTimelineSelectionHistory]
  );

  const showRelatedByTime = useCallback(
    (timestamp: string) => {
      const eventTime = new Date(timestamp);
      if (Number.isNaN(eventTime.getTime())) return;
      const start = new Date(eventTime.getTime() - 30 * 60 * 1000);
      const end = new Date(eventTime.getTime() + 30 * 60 * 1000);
      const from = formatUtcFilterDateTime(start);
      const to = formatUtcFilterDateTime(end);
      resetFilters({ from, to });
      setBrushSelection({
        from,
        to,
      });
      pushTimelineSelectionHistory({ from, to, includeOutliers: true });
      setForceIncludeOutliers(true);
    },
    [resetFilters, setBrushSelection, pushTimelineSelectionHistory, setForceIncludeOutliers]
  );

  const showRelatedByElement = useCallback(
    (value: string) => {
      const searchValue = value.trim();
      if (!searchValue) return;
      resetFilters({ search: searchValue });
      setBrushSelection(null);
      pushTimelineSelectionHistory(CONFIGURED_TIMELINE_SELECTION);
    },
    [resetFilters, setBrushSelection, pushTimelineSelectionHistory]
  );

  const showFullCaseRange = useCallback(() => {
    applyTimelineSelection(FULL_CASE_TIMELINE_SELECTION);
  }, [applyTimelineSelection]);

  // Search results can reveal evidence outside the configured date window.
  // Keep that expansion local to this view instead of rewriting user settings.
  const showHiddenEvents = showFullCaseRange;

  // Add entity to exclusion filters
  const addEntityToExclusion = useCallback(() => {
    if (selectedEvent?.entity) {
      void handleAddExclusion(selectedEvent.entity, 'entity');
    }
  }, [selectedEvent, handleAddExclusion]);

  // Add parent path to exclusion filters
  const addPathToExclusion = useCallback(() => {
    if (selectedEvent?.entity) {
      const parentPath = extractParentPath(selectedEvent.entity);
      if (parentPath && parentPath !== selectedEvent.entity) {
        void handleAddExclusion(parentPath, 'path');
      }
    }
  }, [selectedEvent, handleAddExclusion]);

  // Clear search
  const clearSearch = useCallback(() => {
    setFilters((f) => ({ ...f, search: '' }));
  }, [setFilters]);

  // Keyboard handlers
  const keyboardHandlers = useMemo(
    () => ({
      onNext: selectNext,
      onPrev: selectPrev,
      onToggleBookmark: () => void (
        showDetailPanel && inspectedEvent
          ? handleToggleInspectedBookmark()
          : handleToggleBookmark()
      ),
      onFocusSearch: () => searchInputRef.current?.focus(),
      onFocusTag: () => tagInputRef.current?.focus(),
      onOpenDetail: () => setShowDetailPanel(true),
      onCloseDetail: () => setShowDetailPanel(false),
      onClearBrushSelection: () => applyTimelineSelection(
        forceIncludeOutliers
          ? FULL_CASE_TIMELINE_SELECTION
          : CONFIGURED_TIMELINE_SELECTION,
      ),
      onAddEntityToExclusion: addEntityToExclusion,
      onAddPathToExclusion: addPathToExclusion,
      onClearSearch: clearSearch,
    }),
    [
      selectNext,
      selectPrev,
      showDetailPanel,
      inspectedEvent,
      handleToggleBookmark,
      handleToggleInspectedBookmark,
      setShowDetailPanel,
      applyTimelineSelection,
      forceIncludeOutliers,
      addEntityToExclusion,
      addPathToExclusion,
      clearSearch,
    ]
  );

  useKeyboard(keyboardHandlers, viewMode === 'timeline');

  const handleDateRangeChange = useCallback(
    (from: string | null, to: string | null) => {
      applyTimelineSelection({ from, to, includeOutliers: forceIncludeOutliers });
    },
    [applyTimelineSelection, forceIncludeOutliers]
  );

  const handleBrushSelectionChange = useCallback(
    (selection: { from: string; to: string } | null) => {
      if (selection) {
        applyTimelineSelection({ ...selection, includeOutliers: forceIncludeOutliers });
      } else {
        applyTimelineSelection(
          forceIncludeOutliers
            ? FULL_CASE_TIMELINE_SELECTION
            : CONFIGURED_TIMELINE_SELECTION,
        );
      }
    },
    [applyTimelineSelection, forceIncludeOutliers]
  );

  const histogramBaselinePointCount = useMemo(() => {
    if (histogramMode === 'count') {
      const countBuckets = baselineBuckets.length > 0 ? baselineBuckets : buckets;
      return countBuckets.reduce((total, bucket) => total + (bucket.total || 0), 0);
    }
    const countBuckets = baselineScoreBuckets.length > 0
      ? baselineScoreBuckets
      : scoreBuckets;
    return countBuckets.reduce((total, bucket) => total + (bucket.count || 0), 0);
  }, [baselineBuckets, baselineScoreBuckets, buckets, histogramMode, scoreBuckets]);

  const fullCaseRange = forceIncludeOutliers && !filters.from && !filters.to;
  const configuredRangeExcludedCount = useMemo(() => {
    if (
      !meta
      // Metadata totals include excluded evidence, while histogram baselines
      // do not. Their difference cannot measure date-window omissions.
      || exclusionFilters.length > 0
      || forceIncludeOutliers
      || filters.from
      || filters.to
      || histogramLoading
      || histogramLoadError
      || !histogramRangeReady
    ) {
      return null;
    }
    const totalTimelinePoints = meta.timeline_timed_rows
      ?? Math.max(0, meta.timeline_rows - (meta.untimed_rows || 0));
    const metadataMinYear = new Date(meta.min_ts).getUTCFullYear();
    if (
      meta.timeline_timed_rows == null
      && (!Number.isFinite(metadataMinYear) || metadataMinYear <= 1677)
    ) {
      return null;
    }
    if (histogramBaselinePointCount > totalTimelinePoints) return null;
    return totalTimelinePoints - histogramBaselinePointCount;
  }, [
    exclusionFilters.length,
    filters.from,
    filters.to,
    forceIncludeOutliers,
    histogramBaselinePointCount,
    histogramLoadError,
    histogramLoading,
    histogramRangeReady,
    meta,
  ]);

  const recordRoleSemanticsAvailable = hasMeaningfulFacetValue(meta?.record_kind_counts)
    || hasMeaningfulFacetValue(allRecordKinds);
  // `none` only confirms that an event is untimed. Audit Trails already expose
  // that through Time Kind, so it must not enable an otherwise empty semantic
  // filter group or a mostly blank Time Basis column by itself.
  const timeBasisSemanticsAvailable = hasMeaningfulFacetValue(meta?.time_basis_counts, 'none')
    || hasMeaningfulFacetValue(allTimeBases, 'none');
  const standardLog = meta?.source_format === 'thor_log' || meta?.source_format === 'mixed';

  const clearAllEvidenceFilters = useCallback(() => {
    resetFilters();
    if (sortMode.startsWith('observed')) setSortMode('time-desc');
    setBrushSelection(null);
    setTimelineSelectionHistory({
      entries: [CONFIGURED_TIMELINE_SELECTION],
      index: 0,
    });
  }, [resetFilters, setBrushSelection, setSortMode, sortMode]);

  const showUntimedEvidence = useCallback(() => {
    resetFilters({
      selectedTimeKinds: ['UNTIMED'],
      timeKindMode: 'include',
      ...(recordRoleSemanticsAvailable
        ? { selectedRecordKinds: ['assessment'] }
        : {}),
    });
    setSortMode(observationTimeAvailable ? 'observed-desc' : 'score-desc');
    setBrushSelection(null);
    setTimelineSelectionHistory({
      entries: [CONFIGURED_TIMELINE_SELECTION],
      index: 0,
    });
  }, [
    observationTimeAvailable,
    recordRoleSemanticsAvailable,
    resetFilters,
    setBrushSelection,
    setSortMode,
  ]);

  const showAssessmentEvidence = useCallback(() => {
    resetFilters({ selectedRecordKinds: ['assessment'] });
    setSortMode('time-desc');
    setBrushSelection(null);
    setTimelineSelectionHistory({
      entries: [CONFIGURED_TIMELINE_SELECTION],
      index: 0,
    });
  }, [resetFilters, setBrushSelection, setSortMode]);

  const showDetectionBearingEvidence = useCallback(() => {
    resetFilters({
      selectedRecordKinds: ['assessment'],
      detectionBearing: true,
    });
    setSortMode('score-desc');
    setBrushSelection(null);
    setTimelineSelectionHistory({
      entries: [CONFIGURED_TIMELINE_SELECTION],
      index: 0,
    });
  }, [resetFilters, setBrushSelection, setSortMode]);

  const showScanActivity = useCallback(() => {
    resetFilters({
      selectedRecordKinds: ['message'],
    });
    setSortMode('observed-desc');
    setBrushSelection(null);
    setTimelineSelectionHistory({
      entries: [CONFIGURED_TIMELINE_SELECTION],
      index: 0,
    });
  }, [resetFilters, setBrushSelection, setSortMode]);

  const showUnparsedEvidence = useCallback(() => {
    resetFilters({
      selectedTypes: ['unparsed record'],
      objectTypeMode: 'include',
      selectedTimeKinds: ['UNTIMED'],
      timeKindMode: 'include',
    });
    setBrushSelection(null);
    setTimelineSelectionHistory({
      entries: [CONFIGURED_TIMELINE_SELECTION],
      index: 0,
    });
  }, [resetFilters, setBrushSelection]);

  const unparsedImportRecords = meta?.fallback_lines || 0;
  const importRecordsNeedingReview = Math.max(
    meta?.import_diagnostics || 0,
    unparsedImportRecords,
  );
  const recordsImportedWithWarnings = Math.max(
    0,
    importRecordsNeedingReview - unparsedImportRecords,
  );
  const hasCurrentImportWarnings = importRecordsNeedingReview > 0;
  const hasLegacyUnpreservedErrors = Boolean(
    meta &&
    meta.parse_errors > 0 &&
    importRecordsNeedingReview === 0,
  );
  const networkIngestion = meta?.ingestion?.network_received ? meta.ingestion : null;
  const networkIngestionHealth = networkIngestion?.ingestion_health ?? networkIngestion?.health;
  const networkRejectedRecords = networkIngestion?.rejected_records
    ?? networkIngestion?.rejected
    ?? 0;
  const networkIngestionNeedsReview = Boolean(
    networkIngestion
    && networkIngestion.lifecycle !== 'open'
    && networkIngestion.lifecycle !== 'finalizing'
    && (
      (networkIngestionHealth !== undefined && networkIngestionHealth !== 'healthy')
      || networkRejectedRecords > 0
    ),
  );

  // Left panel: Filters
  const leftPanel = (
    <FiltersPanel
      filters={filters}
      objectTypeCounts={objectTypeCounts}
      objectTypeCountsLoading={!objectTypeCountsReady}
      facetCountsLoading={!objectTypeCountsReady}
      facetCountsError={facetCountsLoadError}
      timeKindCounts={allTimeKinds}
      timeBasisCounts={allTimeBases}
      recordKindCounts={allRecordKinds}
      assessmentRoleAvailable={(meta?.record_kind_counts?.assessment || 0) > 0}
      tagCounts={allTags}
      hostnames={meta?.hostnames || []}
      hostnameCounts={hostnameCounts}
      scanStateCounts={networkIngestion ? scanStateCounts : {}}
      comparedHostnames={comparedHostnames}
      exclusionFilters={exclusionFilters}
      searchInputRef={searchInputRef}
      onFiltersChange={setFilters}
      onSearch={loadEvents}
      onRefresh={refreshData}
      onRetryFacetCounts={() => void retryFacetCounts()}
      refreshing={loading}
      onRemoveExclusionFilter={(id) => void handleRemoveExclusion(id)}
    />
  );

  // Center panel: Event list
  const centerPanel = (
    <Box style={{ display: 'flex', flexDirection: 'column', flex: 1, minHeight: 0 }}>
      {networkIngestion && networkIngestionNeedsReview && !ingestionWarningDismissed ? (
        <Alert
          variant="light"
          color="forensicYellow"
          icon={<IconAlertTriangle size={16} />}
          title="Network receiver diagnostics need review"
          withCloseButton
          closeButtonLabel="Dismiss network ingestion warning"
          onClose={() => setIngestionWarningDismissed(true)}
          m="xs"
          py="xs"
        >
          <Stack gap={3}>
            {networkIngestionHealth !== 'healthy' ? (
              <Text size="sm">
                {networkIngestionHealth === 'failed'
                  ? 'THOR Lens recorded a receiver error while collecting this case.'
                  : networkIngestionHealth === 'degraded'
                    ? 'Some received records need attention.'
                    : 'Receiver health could not be verified.'}
              </Text>
            ) : null}
            {networkRejectedRecords > 0 ? (
              <Text size="sm">
                {networkRejectedRecords.toLocaleString()} received {networkRejectedRecords === 1 ? 'record needs' : 'records need'} review.
              </Text>
            ) : null}
          </Stack>
        </Alert>
      ) : null}

      {meta && hasCurrentImportWarnings && !importWarningDismissed && (
        <Alert
          variant="light"
          color="forensicYellow"
          icon={<IconAlertTriangle size={16} />}
          title="Import completed with warnings"
          withCloseButton
          closeButtonLabel="Dismiss import warning"
          onClose={() => setImportWarningDismissed(true)}
          m="xs"
          py="xs"
        >
          <Group justify="space-between" gap="sm" align="flex-end">
            <span>
              <strong>{importRecordsNeedingReview}</strong>{' '}
              {importRecordsNeedingReview === 1 ? 'record needs' : 'records need'} review.{' '}
              {unparsedImportRecords > 0 && (
                <>
                  <strong>{unparsedImportRecords}</strong>{' '}
                  {unparsedImportRecords === 1 ? 'record could' : 'records could'} not be parsed,
                  but {unparsedImportRecords === 1 ? 'its' : 'their'} raw content was preserved as{' '}
                  {unparsedImportRecords === 1 ? 'an “Unparsed input record”' : '“Unparsed input records”'}.{' '}
                </>
              )}
              {recordsImportedWithWarnings > 0 && (
                <>
                  <strong>{recordsImportedWithWarnings}</strong>{' '}
                  {recordsImportedWithWarnings === 1 ? 'record was' : 'records were'} imported
                  with missing or invalid fields.{' '}
                </>
              )}
              No source records were discarded. Review{' '}
              <strong>{meta.parse_error_report || 'import_diagnostics.jsonl'}</strong> for details.
            </span>
            {unparsedImportRecords > 0 && (
              <Button
                size="compact-xs"
                variant="light"
                color="forensicYellow"
                onClick={showUnparsedEvidence}
                style={{ flexShrink: 0 }}
              >
                Show unparsed records
              </Button>
            )}
          </Group>
        </Alert>
      )}

      {/* Legacy cases imported before lossless fallback records were introduced. */}
      {meta && hasLegacyUnpreservedErrors && !importWarningDismissed && (
		<Alert
		  variant="light"
		  color="forensicRed"
		  icon={<IconAlertTriangle size={16} />}
		  title="This legacy import may have lost source records"
		  withCloseButton
		  closeButtonLabel="Dismiss legacy import warning"
		  onClose={() => setImportWarningDismissed(true)}
		  m="xs"
		  py="xs"
		>
		  {meta.parse_errors} source {meta.parse_errors === 1 ? 'record was' : 'records were'} not
		  imported or preserved. Review{' '}
		  {meta.parse_error_report || 'parse_errors.jsonl'} before relying on this legacy case.
		</Alert>
      )}

      {meta?.skipped_files && meta.skipped_files.length > 0 && (
        <Alert
          variant="light"
          color="forensicRed"
          icon={<IconAlertTriangle size={16} />}
          m="xs"
          py="xs"
        >
          {meta.skipped_files.length} input file(s) were skipped because their format could not be
          detected.
        </Alert>
      )}

      {/* Event load error alert */}
      {eventLoadError && (
        <Alert
          variant="light"
          color="forensicRed"
          icon={<IconAlertTriangle size={16} />}
          m="xs"
          py="xs"
        >
          {eventLoadError}
        </Alert>
      )}

      {/* Hidden events alert */}
      {hiddenEventsCount > 0 && (
        <Alert
          variant="light"
          color="forensicYellow"
          icon={<IconInfoCircle size={16} />}
          m="xs"
          py="xs"
        >
          <Group justify="space-between">
            <span>
              {hiddenEventsCount} evidence row(s) match your search but are hidden due to time range
              settings.
            </span>
            <Group gap="xs">
              <Button
                size="xs"
                variant="filled"
                color="forensicYellow"
                onClick={showHiddenEvents}
              >
                Show These Events
              </Button>
              <Button
                size="xs"
                variant="subtle"
                color="forensicYellow"
                onClick={() => setShowSettings(true)}
              >
                Change Settings
              </Button>
            </Group>
          </Group>
        </Alert>
      )}

      <EvidenceScopeBar
        meta={meta}
        totalEvents={totalEvents}
        shownEvents={events.length}
        loading={loading}
        filters={filters}
        exclusionFilters={exclusionFilters}
        hiddenEventsCount={hiddenEventsCount}
        compact={compactLayout}
        onClearAll={clearAllEvidenceFilters}
        onShowAssessments={showAssessmentEvidence}
        onShowDetections={showDetectionBearingEvidence}
        onShowUntimed={showUntimedEvidence}
        onShowScanActivity={showScanActivity}
        recordRoleSemanticsAvailable={recordRoleSemanticsAvailable}
        onOpenFilters={() => setFiltersDrawerOpen(true)}
      />

      <EventTable
        events={events}
        selectedEventId={selectedEvent?.event_id || null}
        loading={loading}
        loadingMore={loadingMore}
        hasMore={hasMore}
        filters={filters}
        sortMode={sortMode}
        exclusionFilters={exclusionFilters}
        onSelectEvent={selectEvent}
        onLoadMore={loadMoreEvents}
        onSortModeChange={setSortMode}
        caseStorageKey={meta?.case_name || null}
        multiHost={availableHostnames.length > 1}
        comparedHostnames={comparedHostnames}
        hostnameAvailable={availableHostnames.length > 0}
        semanticTimeAvailable={timeBasisSemanticsAvailable}
        recordRoleSemanticsAvailable={recordRoleSemanticsAvailable}
        observationTimeAvailable={observationTimeAvailable}
        observationFocused={
          filters.selectedRecordKinds.includes('message')
          || (
            filters.timeKindMode === 'include'
            && filters.selectedTimeKinds.includes('UNTIMED')
          )
        }
        standardLog={standardLog}
        onOpenContextMenu={openTableContextMenu}
      />
    </Box>
  );

  // Right panel: Detail pane (conditionally rendered)
  const rightPanel = showDetailPanel && selectedEvent && !inspectorMatchesSelection ? (
    <PendingDetailPane
      event={selectedEvent}
      error={eventDetailLoadError}
      onRetry={() => void loadEventDetail(selectedEvent.event_id)}
      onClose={closeDetailPanel}
    />
  ) : showDetailPanel && inspectedEvent ? (
    <DetailPane
      event={inspectedEvent}
      showScanStatus={standardLog || Boolean(networkIngestion)}
      comparedHostnames={comparedHostnames}
      tagInputRef={tagInputRef}
      onClose={closeDetailPanel}
      onAddTag={handleAddInspectedTag}
      onRemoveTag={handleRemoveInspectedTag}
      onAddComment={handleAddInspectedComment}
      onToggleBookmark={() => void handleToggleInspectedBookmark()}
      onShowRelatedLocation={(value) => {
        showRelatedByLocation(value);
        if (viewMode === 'case') setViewMode('timeline');
      }}
      onShowRelatedTime={(value) => {
        showRelatedByTime(value);
        if (viewMode === 'case') setViewMode('timeline');
      }}
      onShowRelatedElement={(value) => {
        showRelatedByElement(value);
        if (viewMode === 'case') setViewMode('timeline');
      }}
      parentEvent={inspectorParent}
      referenceTarget={inspectedEntry?.referenceTarget}
      onBack={inspectorParent ? inspectPreviousEvent : undefined}
      onRevealInTimeline={inspectorParent ? revealInspectedEvent : undefined}
      onSelectRelatedEvent={inspectRelatedEvent}
      onOpenContextMenu={(event, position) => openContextMenu(event, position.x, position.y)}
    />
  ) : undefined;

  const casePanel = (
    <CaseView
      selectedEventId={selectedEvent?.event_id || null}
      refreshVersion={caseRefreshVersion}
      onSelectEvent={selectEvent}
      onAnnotationsChanged={refreshTags}
      onOpenContextMenu={(event, position) => openContextMenu(event, position.x, position.y)}
    />
  );

  if (viewMode === 'case') {
    return (
      <Box style={{ display: 'flex', flexDirection: 'column', height: '100vh' }}>
        <Header
          meta={meta}
          mcpInfo={mcpInfo}
          onSettingsClick={() => setShowSettings(true)}
          onNavigateTimeline={navigateToTimeline}
          onNavigateCase={navigateToCase}
          onNavigateAgents={() => setViewMode('agents')}
          onNavigateOperations={navigateToOperations}
          onRefreshServiceState={refreshMCPInfo}
          onCloseCase={onCloseCase}
          currentView="case"
        />
        <LiveCaseStatus meta={meta} onReviewReceiver={navigateToOperations} />

        {compactLayout ? (
          <Box style={{ display: 'flex', flex: 1, minHeight: 0, overflow: 'hidden' }}>
            {casePanel}
          </Box>
        ) : (
          <ResizableLayout
            centerPanel={casePanel}
            rightPanel={rightPanel}
            defaultRightWidth={430}
            minRightWidth={340}
            maxRightWidth={720}
          />
        )}

        <CompactDetailDrawer
          opened={compactLayout && Boolean(rightPanel)}
          onClose={closeDetailPanel}
        >
          {rightPanel}
        </CompactDetailDrawer>

        <SettingsModal
          opened={showSettings}
          config={uiConfig}
          exclusionFilters={exclusionFilters}
          mcpInfo={mcpInfo}
          activeCaseName={meta?.case_name}
          onClose={() => setShowSettings(false)}
          onSave={saveSettings}
          onRemoveExclusionFilter={(id) => void handleRemoveExclusion(id)}
          onClearAllTags={() => void handleClearAllTags()}
        />

        <TextSelectionMenu
          onAddToExclusion={(pattern, filterType) => void handleAddExclusion(pattern, filterType)}
          onSearchFor={(text) => {
            setFilters((current) => ({ ...current, search: text }));
            setViewMode('timeline');
          }}
        />

        <EventContextMenu
          event={contextMenuState?.event || null}
          position={contextMenuState ? { x: contextMenuState.x, y: contextMenuState.y } : null}
          onClose={closeContextMenu}
          onShowRelatedLocation={(value) => {
            showRelatedByLocation(value);
            setViewMode('timeline');
          }}
          onShowRelatedTime={(value) => {
            showRelatedByTime(value);
            setViewMode('timeline');
          }}
          onShowRelatedElement={(value) => {
            showRelatedByElement(value);
            setViewMode('timeline');
          }}
        />

        {undoNotice ? (
          <UndoToast {...undoNotice} onDismiss={() => setUndoNotice(null)} />
        ) : null}
      </Box>
    );
  }

  // Show agent management page
  if (viewMode === 'agents') {
    return (
      <Box style={{ display: 'flex', flexDirection: 'column', height: '100vh' }}>
        <Header
          meta={meta}
          mcpInfo={mcpInfo}
          onSettingsClick={() => setShowSettings(true)}
          onNavigateTimeline={navigateToTimeline}
          onNavigateCase={navigateToCase}
          onNavigateAgents={() => setViewMode('agents')}
          onNavigateOperations={navigateToOperations}
          onRefreshServiceState={refreshMCPInfo}
          onCloseCase={onCloseCase}
          currentView="agents"
        />
        <LiveCaseStatus meta={meta} onReviewReceiver={navigateToOperations} />
        <AgentManagementPage onAnnotationsChanged={handleAgentAnnotationsChanged} />
        <SettingsModal
          opened={showSettings}
          config={uiConfig}
          exclusionFilters={exclusionFilters}
          mcpInfo={mcpInfo}
          activeCaseName={meta?.case_name}
          onClose={() => setShowSettings(false)}
          onSave={saveSettings}
          onRemoveExclusionFilter={(id) => void handleRemoveExclusion(id)}
          onClearAllTags={() => void handleClearAllTags()}
        />
        {undoNotice ? (
          <UndoToast
            {...undoNotice}
            onDismiss={() => setUndoNotice(null)}
          />
        ) : null}
      </Box>
    );
  }

  if (viewMode === 'operations') {
    return (
      <Box style={{ display: 'flex', flexDirection: 'column', height: '100vh' }}>
        <Header
          meta={meta}
          mcpInfo={mcpInfo}
          onSettingsClick={() => setShowSettings(true)}
          onNavigateTimeline={navigateToTimeline}
          onNavigateCase={navigateToCase}
          onNavigateAgents={() => setViewMode('agents')}
          onNavigateOperations={navigateToOperations}
          onRefreshServiceState={refreshMCPInfo}
          onCloseCase={onCloseCase}
          currentView="operations"
        />
        <LiveCaseStatus meta={meta} onReviewReceiver={navigateToOperations} />
        <ServiceOperationsView
          meta={meta}
          mcpInfo={mcpInfo}
          observedHostCount={observedHostCount}
          onRefreshServiceState={refreshMCPInfo}
        />
        <SettingsModal
          opened={showSettings}
          config={uiConfig}
          exclusionFilters={exclusionFilters}
          mcpInfo={mcpInfo}
          activeCaseName={meta?.case_name}
          onClose={() => setShowSettings(false)}
          onSave={saveSettings}
          onRemoveExclusionFilter={(id) => void handleRemoveExclusion(id)}
          onClearAllTags={() => void handleClearAllTags()}
        />
        {undoNotice ? (
          <UndoToast
            {...undoNotice}
            onDismiss={() => setUndoNotice(null)}
          />
        ) : null}
      </Box>
    );
  }

  return (
    <Box style={{ display: 'flex', flexDirection: 'column', height: '100vh' }}>
      {/* Header */}
      <Header
        meta={meta}
        mcpInfo={mcpInfo}
        onSettingsClick={() => setShowSettings(true)}
        onNavigateTimeline={navigateToTimeline}
        onNavigateCase={navigateToCase}
        onNavigateAgents={() => setViewMode('agents')}
        onNavigateOperations={navigateToOperations}
        onRefreshServiceState={refreshMCPInfo}
        onCloseCase={onCloseCase}
        currentView="timeline"
      />
      <LiveCaseStatus meta={meta} onReviewReceiver={navigateToOperations} />

      {/* Timeline Histogram */}
      <TimelineHistogram
        buckets={buckets}
        scoreBuckets={scoreBuckets}
        baselineBuckets={baselineBuckets}
        baselineScoreBuckets={baselineScoreBuckets}
        bucketSize={bucketSize}
        bucketSizeOverride={bucketSizeOverride}
        bucketSizeAvailability={bucketSizeAvailability}
        onBucketSizeChange={setBucketSizeOverride}
        onMaxBucketsChange={setHistogramMaxBuckets}
        histogramMode={histogramMode}
        onHistogramModeChange={setHistogramMode}
        loading={histogramLoading}
        error={histogramLoadError}
        onRetry={() => void retryHistogram()}
        from={filters.from}
        to={filters.to}
        onDateRangeChange={handleDateRangeChange}
        brushSelection={brushSelection}
        onBrushSelectionChange={handleBrushSelectionChange}
        canNavigateSelectionBack={timelineSelectionHistory.index > 0}
        canNavigateSelectionForward={
          timelineSelectionHistory.index < timelineSelectionHistory.entries.length - 1
        }
        onNavigateSelectionBack={() => navigateTimelineSelectionHistory(-1)}
        onNavigateSelectionForward={() => navigateTimelineSelectionHistory(1)}
        caseMinDate={meta ? caseRangeMinDate : null}
        caseMaxDate={caseRangeMaxDate || null}
        fullCaseRange={fullCaseRange}
        configuredRangeExcludedCount={configuredRangeExcludedCount}
        configuredRangeCountLoading={
          !histogramLoadError && (histogramLoading || !histogramRangeReady)
        }
        onReset={showFullCaseRange}
        availableHostnames={availableHostnames}
        comparedHostnames={comparedHostnames}
        onComparedHostnamesChange={setComparedHostnames}
      />

      {/* Main content area with resizable panels */}
      {compactLayout ? (
        <Box style={{ display: 'flex', flex: 1, minHeight: 0, overflow: 'hidden' }}>
          {centerPanel}
        </Box>
      ) : (
        <ResizableLayout
          leftPanel={leftPanel}
          centerPanel={centerPanel}
          rightPanel={rightPanel}
          defaultLeftWidth={240}
          defaultRightWidth={390}
          minLeftWidth={190}
          maxLeftWidth={420}
          minRightWidth={320}
          maxRightWidth={720}
        />
      )}

      <Drawer
        opened={compactLayout && filtersDrawerOpen}
        onClose={() => setFiltersDrawerOpen(false)}
        title="Filters"
        position="left"
        size="min(360px, 92vw)"
        closeButtonProps={{ 'aria-label': 'Close filters' }}
        styles={{
          content: { display: 'flex', flexDirection: 'column' },
          body: { display: 'flex', flex: 1, minHeight: 0, padding: 0 },
        }}
      >
        {leftPanel}
      </Drawer>

      <CompactDetailDrawer
        opened={compactLayout && Boolean(rightPanel)}
        onClose={closeDetailPanel}
      >
        {rightPanel}
      </CompactDetailDrawer>

      {/* Settings Modal */}
      <SettingsModal
        opened={showSettings}
        config={uiConfig}
        exclusionFilters={exclusionFilters}
        mcpInfo={mcpInfo}
        activeCaseName={meta?.case_name}
        onClose={() => setShowSettings(false)}
        onSave={saveSettings}
        onRemoveExclusionFilter={(id) => void handleRemoveExclusion(id)}
        onClearAllTags={() => void handleClearAllTags()}
      />

      {/* Keyboard hints - hidden when detail pane is shown to avoid covering tags */}
      <KeyboardHints visible={!showDetailPanel} />

      {/* Text selection context menu */}
      <TextSelectionMenu
        onAddToExclusion={(pattern, filterType) => void handleAddExclusion(pattern, filterType)}
        onSearchFor={(text) => setFilters((f) => ({ ...f, search: text }))}
      />

      <EventContextMenu
        event={contextMenuState?.event || null}
        position={
          contextMenuState
            ? {
                x: contextMenuState.x,
                y: contextMenuState.y,
              }
            : null
        }
        onClose={closeContextMenu}
        onShowRelatedLocation={showRelatedByLocation}
        onShowRelatedTime={showRelatedByTime}
        onShowRelatedElement={showRelatedByElement}
      />

      {undoNotice ? (
        <UndoToast
          {...undoNotice}
          onDismiss={() => setUndoNotice(null)}
        />
      ) : null}
    </Box>
  );
}

export default App;
