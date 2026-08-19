import { useRef, useCallback, useEffect, useMemo, useState } from 'react';
import { Box, Alert, Group, Button, Drawer } from '@mantine/core';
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
import * as api from './api/client';
import type { EventDetail, EventSummary } from './api/types';
import { useAppState, DEFAULT_FILTERS, type Filters } from './hooks/useAppState';
import { useKeyboard, extractParentPath } from './hooks/useKeyboard';

type ViewMode = 'timeline' | 'case' | 'agents';

type TimelineSelectionSnapshot = {
  from: string | null;
  to: string | null;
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

const EMPTY_TIMELINE_SELECTION: TimelineSelectionSnapshot = { from: null, to: null };
const MAX_TIMELINE_SELECTION_HISTORY = 50;
const MAX_INSPECTOR_DEPTH = 25;
const TAG_FACET_REFRESH_INTERVAL_MS = 5000;

function formatUtcFilterDateTime(d: Date): string {
  return d.toISOString().slice(0, 19);
}

interface AppProps {
  onCloseCase: () => Promise<void>;
}

function App({ onCloseCase }: AppProps) {
  const [viewMode, setViewMode] = useState<ViewMode>('timeline');
  const compactLayout = useMediaQuery('(max-width: 68.75em)') ?? false;
  const [filtersDrawerOpen, setFiltersDrawerOpen] = useState(false);
  const [undoNotice, setUndoNotice] = useState<UndoNotice | null>(null);
  const [caseRefreshVersion, setCaseRefreshVersion] = useState(0);
  const [importWarningDismissed, setImportWarningDismissed] = useState(false);
  const [timelineSelectionHistory, setTimelineSelectionHistory] = useState<{
    entries: TimelineSelectionSnapshot[];
    index: number;
  }>({
    entries: [EMPTY_TIMELINE_SELECTION],
    index: 0,
  });
  const {
    meta,
    uiConfig,
    buckets,
    scoreBuckets,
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
    objectTypeCounts,
    objectTypeCountsReady,
    allTags,
    allTimeKinds,
    hiddenEventsCount,
    eventLoadError,
    loading,
    loadingMore,
    hasMore,
    showSettings,
    setShowSettings,
    showDetailPanel,
    setShowDetailPanel,
    filters,
    setFilters,
    sortMode,
    setSortMode,
    brushSelection,
    setBrushSelection,
    exclusionFilters,
    addExclusionFilter,
    removeExclusionFilter,
    selectEvent,
    selectNext,
    selectPrev,
    loadEvents,
    refreshTags,
    refreshData,
    loadMoreEvents,
    saveSettings,
    addTagToEvent,
    removeTagFromEvent,
    toggleBookmark,
    setHumanBookmark,
    setForceIncludeOutliers,
    clearAllTags,
  } = useAppState();

  const searchInputRef = useRef<HTMLInputElement>(null!);
  const tagInputRef = useRef<HTMLInputElement>(null!);
  const [contextMenuState, setContextMenuState] = useState<{
    event: EventSummary;
    x: number;
    y: number;
  } | null>(null);
  const [inspectorStack, setInspectorStack] = useState<InspectorEntry[]>([]);
  const inspectedEntry = inspectorStack[inspectorStack.length - 1];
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
    const detail = await api.getEventDetail(event.event_id);
    setInspectorStack((current) => {
      if (current[current.length - 1]?.event.event_id === detail.event_id) return current;
      const next = [...current, { event: detail, referenceTarget }];
      if (next.length <= MAX_INSPECTOR_DEPTH) return next;
      return [next[0], ...next.slice(-(MAX_INSPECTOR_DEPTH - 1))];
    });
    setShowDetailPanel(true);
  }, [setShowDetailPanel]);

  const inspectPreviousEvent = useCallback(() => {
    setInspectorStack((current) => current.length > 1 ? current.slice(0, -1) : current);
  }, []);

  const openContextMenu = useCallback((event: EventSummary, x: number, y: number) => {
    setContextMenuState({ event, x, y });
  }, []);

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
      entries: [EMPTY_TIMELINE_SELECTION],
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
    await addTagToEvent(eventId, normalizedTag);
    await refreshInspectedEvent(eventId);
    setCaseRefreshVersion((version) => version + 1);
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
      a.from === b.from && a.to === b.to,
    []
  );

  const pushTimelineSelectionHistory = useCallback(
    (selection: TimelineSelectionSnapshot) => {
      setTimelineSelectionHistory((previous) => {
        const current = previous.entries[previous.index] || EMPTY_TIMELINE_SELECTION;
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
      if (recordHistory) {
        pushTimelineSelectionHistory(selection);
      }
    },
    [setFilters, setBrushSelection, pushTimelineSelectionHistory]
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
      pushTimelineSelectionHistory(EMPTY_TIMELINE_SELECTION);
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
      pushTimelineSelectionHistory({ from, to });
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
      pushTimelineSelectionHistory(EMPTY_TIMELINE_SELECTION);
    },
    [resetFilters, setBrushSelection, pushTimelineSelectionHistory]
  );

  // Show hidden events by adjusting min date
  const showHiddenEvents = useCallback(() => {
    // Save current config with very old min date and large future days
    saveSettings({
      ...uiConfig,
      timeline_min_date: '1970-01-01T00:00:00Z',
      timeline_future_days: 3650, // ~10 years
    });
  }, [uiConfig, saveSettings]);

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
      onClearBrushSelection: () => setBrushSelection(null),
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
      setBrushSelection,
      addEntityToExclusion,
      addPathToExclusion,
      clearSearch,
    ]
  );

  useKeyboard(keyboardHandlers, viewMode === 'timeline');

  const handleDateRangeChange = useCallback(
    (from: string | null, to: string | null) => {
      applyTimelineSelection({ from, to });
    },
    [applyTimelineSelection]
  );

  const handleBrushSelectionChange = useCallback(
    (selection: { from: string; to: string } | null) => {
      if (selection) {
        applyTimelineSelection(selection);
      } else {
        applyTimelineSelection(EMPTY_TIMELINE_SELECTION);
      }
    },
    [applyTimelineSelection]
  );

  const clearAllEvidenceFilters = useCallback(() => {
    resetFilters();
    setBrushSelection(null);
    setTimelineSelectionHistory({
      entries: [EMPTY_TIMELINE_SELECTION],
      index: 0,
    });
  }, [resetFilters, setBrushSelection]);

  const showUntimedEvidence = useCallback(() => {
    resetFilters({
      selectedTimeKinds: ['UNTIMED'],
      timeKindMode: 'include',
    });
    setBrushSelection(null);
    setTimelineSelectionHistory({
      entries: [EMPTY_TIMELINE_SELECTION],
      index: 0,
    });
  }, [resetFilters, setBrushSelection]);

  const showUnparsedEvidence = useCallback(() => {
    resetFilters({
      selectedTypes: ['unparsed record'],
      objectTypeMode: 'include',
      selectedTimeKinds: ['UNTIMED'],
      timeKindMode: 'include',
    });
    setBrushSelection(null);
    setTimelineSelectionHistory({
      entries: [EMPTY_TIMELINE_SELECTION],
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

  // Left panel: Filters
  const leftPanel = (
    <FiltersPanel
      filters={filters}
      objectTypeCounts={objectTypeCounts}
      objectTypeCountsLoading={!objectTypeCountsReady}
      timeKindCounts={allTimeKinds}
      tagCounts={allTags}
      hostnames={meta?.hostnames || []}
      exclusionFilters={exclusionFilters}
      searchInputRef={searchInputRef}
      onFiltersChange={setFilters}
      onSearch={loadEvents}
      onRefresh={refreshData}
      refreshing={loading}
      onRemoveExclusionFilter={(id) => void handleRemoveExclusion(id)}
    />
  );

  // Center panel: Event list
  const centerPanel = (
    <Box style={{ display: 'flex', flexDirection: 'column', flex: 1, minHeight: 0 }}>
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
              {hiddenEventsCount} event(s) match your search but are hidden due to time range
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
        onShowUntimed={showUntimedEvidence}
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
        onOpenContextMenu={(event, position) => openContextMenu(event, position.x, position.y)}
      />
    </Box>
  );

  // Right panel: Detail pane (conditionally rendered)
  const rightPanel = showDetailPanel && inspectedEvent ? (
    <DetailPane
      event={inspectedEvent}
      tagInputRef={tagInputRef}
      onClose={closeDetailPanel}
      onAddTag={(tag) => void handleAddInspectedTag(tag)}
      onRemoveTag={(tag) => void handleRemoveInspectedTag(tag)}
      onAddComment={(comment) => void handleAddInspectedComment(comment)}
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
          onSettingsClick={() => setShowSettings(true)}
          onNavigateTimeline={navigateToTimeline}
          onNavigateCase={navigateToCase}
          onNavigateAgents={() => setViewMode('agents')}
          onCloseCase={onCloseCase}
          currentView="case"
        />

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
          opened={compactLayout && Boolean(showDetailPanel && inspectedEvent)}
          onClose={closeDetailPanel}
        >
          {rightPanel}
        </CompactDetailDrawer>

        <SettingsModal
          opened={showSettings}
          config={uiConfig}
          exclusionFilters={exclusionFilters}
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
          onSettingsClick={() => setShowSettings(true)}
          onNavigateTimeline={navigateToTimeline}
          onNavigateCase={navigateToCase}
          onNavigateAgents={() => setViewMode('agents')}
          onCloseCase={onCloseCase}
          currentView="agents"
        />
        <AgentManagementPage onAnnotationsChanged={handleAgentAnnotationsChanged} />
        <SettingsModal
          opened={showSettings}
          config={uiConfig}
          exclusionFilters={exclusionFilters}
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
        onSettingsClick={() => setShowSettings(true)}
        onNavigateTimeline={navigateToTimeline}
        onNavigateCase={navigateToCase}
        onNavigateAgents={() => setViewMode('agents')}
        onCloseCase={onCloseCase}
        currentView="timeline"
      />

      {/* Timeline Histogram */}
      <TimelineHistogram
        buckets={buckets}
        scoreBuckets={scoreBuckets}
        bucketSize={bucketSize}
        bucketSizeOverride={bucketSizeOverride}
        bucketSizeAvailability={bucketSizeAvailability}
        onBucketSizeChange={setBucketSizeOverride}
        onMaxBucketsChange={setHistogramMaxBuckets}
        histogramMode={histogramMode}
        onHistogramModeChange={setHistogramMode}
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
        onReset={() => applyTimelineSelection(EMPTY_TIMELINE_SELECTION)}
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
        opened={compactLayout && Boolean(showDetailPanel && inspectedEvent)}
        onClose={closeDetailPanel}
      >
        {rightPanel}
      </CompactDetailDrawer>

      {/* Settings Modal */}
      <SettingsModal
        opened={showSettings}
        config={uiConfig}
        exclusionFilters={exclusionFilters}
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
