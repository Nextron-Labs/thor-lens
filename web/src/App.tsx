import {
  useRef,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useState,
  type ComponentProps,
} from 'react';
import { Box, Alert, Group, Button, CloseButton, Drawer, Loader, Stack, Text } from '@mantine/core';
import { useMediaQuery } from '@mantine/hooks';
import { IconAlertTriangle, IconInfoCircle } from '@tabler/icons-react';
import { TimelineHistogram } from './components/TimelineHistogram';
import { FiltersPanel } from './components/FiltersPanel';
import { EventTable } from './components/EventTable';
import { DetailPane } from './components/DetailPane';
import { KeyboardHints } from './components/KeyboardHints';
import { ResizableLayout } from './components/ResizableLayout';
import { TextSelectionMenu } from './components/TextSelectionMenu';
import { EventContextMenu } from './components/EventContextMenu';
import { AgentManagementPage } from './components/AgentManagementPage';
import { EventInvestigationModal } from './components/EventInvestigationModal';
import { useMutedReasons } from './hooks/useMutedReasons';
import { distinctHosts, MutedReasonsContext, type MutedReasonsControl } from './utils/mutedReasons';
import { CaseView, type CaseRunFilter } from './components/CaseView';
import { CompactDetailDrawer } from './components/CompactDetailDrawer';
import { CaseWarnings } from './components/CaseWarnings';
import { EvidenceScopeBar } from './components/EvidenceScopeBar';
import { ExclusionConfirmModal, type ExclusionRequest } from './components/ExclusionConfirmModal';
import { PageShell, type UndoNotice } from './components/PageShell';
import { ServiceOperationsView } from './components/ServiceOperationsView';
import type { SystemTreeReveal } from './components/SystemPathTree';
import { SystemView } from './components/SystemView';
import { RulesView } from './components/RulesView';
import { ViewRouter, WhileShown } from './components/ViewRouter';
import { RoleAlert } from './components/RoleAlert';
import * as api from './api/client';
import type {
  AgentRun,
  CaseDecision,
  CaseLane,
  Comment,
  EventDetail,
  EventSummary,
  MCPInfo,
  RuleRef,
  ServerAppState,
} from './api/types';
import {
  DEFAULT_FILTERS,
  DEFAULT_SORT_MODE,
  useAppState,
  type EventSortMode,
  type Filters,
  type TimelineView,
} from './hooks/useAppState';
import { useExclusionHiddenRows } from './hooks/useExclusionHiddenRows';
import { useHostComparison } from './hooks/useHostComparison';
import { useInspectorStack } from './hooks/useInspectorStack';
import { useKeyboard, extractParentPath } from './hooks/useKeyboard';
import { useUrlHistory } from './hooks/useUrlHistory';
import { shallowEqual } from './utils/shallowEqual';
import { hasMeaningfulFacetValue } from './utils/facets';
import { NO_TIMELINE_TIME_KINDS, rowsWithoutTimelineTime, timelinePointCount } from './utils/caseCoverage';
import { formatUtcFilterDateTime } from './utils/timelineRange';
import { formatUtcDateTime } from './utils/eventTime';
import { caseDecisionLabel, currentCaseDecision } from './utils/caseDecision';
import { clearedFiltersSummary, quotedSearch } from './utils/filterSummary';
import { fileTreePathOf } from './utils/systemTree';
import { tourAnchor } from './tour/tours';
import {
  DEFAULT_CASE_LANE,
  DEFAULT_SYSTEM_SECTION,
  documentTitle,
  filterParams,
  formatUrlState,
  parseUrlState,
  type UrlState,
} from './utils/urlState';
import { DEFAULT_OPERATIONS_TAB, type OperationsTab } from './utils/operationsTabs';

export type ViewMode = 'timeline' | 'case' | 'system' | 'rules' | 'agents' | 'operations';

type TimelineSelectionSnapshot = {
  from: string | null;
  to: string | null;
  includeOutliers: boolean;
};

// A step of the selection history. A pivot replaces the whole view, so a step
// over the entry it added swaps the whole view; the other steps change only the
// selection.
type TimelineHistoryEntry = TimelineSelectionSnapshot & {
  pivot?: {
    before: TimelineView;
    selectedBefore: EventSummary | null;
    after: TimelineView;
    // The event a time pivot selects.
    seed: EventSummary | null;
  };
};

type FilterPreset = {
  filters?: Partial<Filters>;
  // Leaves the sort order unchanged when undefined.
  sort?: EventSortMode;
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

// The histogram selection an address holds.
function addressedSelection(address: Pick<UrlState, 'filters' | 'fullCase'>): TimelineSelectionSnapshot {
  return { from: address.filters.from, to: address.filters.to, includeOutliers: address.fullCase };
}
const TAG_FACET_REFRESH_INTERVAL_MS = 5000;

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

// A notice above the views, until it is dismissed.
interface CaseNotice {
  id: number;
  message: string;
}

interface AppProps {
  activeCaseName: string;
  caseActivationID: string;
  initialView?: Extract<ViewMode, 'timeline' | 'operations'>;
  // What the address asked for when the page loaded or the case opened: the
  // view, the shown event, the Case lane and the filters (utils/urlState.ts).
  initialUrlState?: UrlState;
  // Why this tab shows what it shows, such as a link to another case.
  notice?: string;
  onCloseCase: (caseActivationID: string) => Promise<void>;
  onSwitchCase: (caseActivationID: string, caseName: string) => Promise<void>;
  onServiceCaseChanged: (appState: ServerAppState) => void;
}

function App({
  activeCaseName,
  caseActivationID,
  initialView = 'timeline',
  initialUrlState,
  notice: initialNotice,
  onCloseCase,
  onSwitchCase,
  onServiceCaseChanged,
}: AppProps) {
  const [viewMode, setViewMode] = useState<ViewMode>(initialUrlState?.view ?? initialView);
  const [caseLane, setCaseLane] = useState<CaseLane>(initialUrlState?.lane ?? DEFAULT_CASE_LANE);
  const [operationsTab, setOperationsTab] = useState<OperationsTab>(
    initialUrlState?.operationsTab ?? DEFAULT_OPERATIONS_TAB,
  );
  const [notice, setNotice] = useState<CaseNotice | null>(
    initialNotice ? { id: 0, message: initialNotice } : null,
  );
  const timelineShown = viewMode === 'timeline';
  const caseShown = viewMode === 'case';
  const systemShown = viewMode === 'system';
  const rulesShown = viewMode === 'rules';
  // The rule the Rules view shows, and the host it is narrowed to.
  const [shownRule, setShownRule] = useState<RuleRef | null>(initialUrlState?.rule ?? null);
  const [ruleHost, setRuleHost] = useState<string | null>(initialUrlState?.ruleHost ?? null);
  // Each time the Rules view is opened it lists the rules again.
  const [rulesVisit, setRulesVisit] = useState(0);
  // Counts the requests to show the muted rules alone, from the status bar
  // and the Reasons tab.
  const [mutedRulesRequest, setMutedRulesRequest] = useState(0);
  const [rulesWasShown, setRulesWasShown] = useState(rulesShown);
  if (rulesShown !== rulesWasShown) {
    setRulesWasShown(rulesShown);
    if (rulesShown) setRulesVisit((visit) => visit + 1);
  }
  // What the System view shows: the section (a tree or a list), the system (null: the one with the
  // highest score), the process event its process tree is about, and the
  // entry its file or registry tree is asked to show.
  const [systemSection, setSystemSection] = useState<string>(initialUrlState?.systemSection ?? DEFAULT_SYSTEM_SECTION);
  const [systemKey, setSystemKey] = useState<string | null>(initialUrlState?.systemKey ?? null);
  const [processFocusId, setProcessFocusId] = useState<string | null>(
    initialUrlState?.view === 'system' ? initialUrlState.eventId : null,
  );
  const [systemReveal, setSystemReveal] = useState<SystemTreeReveal | null>(null);
  // The event whose AI investigation dialog is open.
  const [investigatedEvent, setInvestigatedEvent] = useState<EventDetail | null>(null);
  // Each time the System view is opened it lists the systems again.
  const [systemVisit, setSystemVisit] = useState(0);
  const [systemWasShown, setSystemWasShown] = useState(systemShown);
  if (systemShown !== systemWasShown) {
    setSystemWasShown(systemShown);
    if (systemShown) setSystemVisit((visit) => visit + 1);
  }
  const compactLayout = useMediaQuery('(max-width: 68.75em)') ?? false;
  // From this width the histogram's controls stay on one row beside the details
  // at their default width, so the details can take the full height without
  // pushing the event list down. Read at once: a change of layout remounts the
  // panels.
  const fullHeightDetails = useMediaQuery('(min-width: 90em)', false, { getInitialValueInEffect: false }) ?? false;
  const [filtersDrawerOpen, setFiltersDrawerOpen] = useState(false);
  // `/` opens the compact layout's filter drawer with the search box focused,
  // and `t` or the event menu's Tag… opens closed details with the tag field
  // of the event (by ID) focused.
  const [searchFocusRequested, setSearchFocusRequested] = useState(false);
  const [tagFocusEventId, setTagFocusEventId] = useState<string | null>(null);
  // The scope bar's hidden-rows count opens the filters' Exclusions section;
  // each request is a new number.
  const [exclusionsRevealRequest, setExclusionsRevealRequest] = useState(0);
  // An exclusion asked for and not yet confirmed or cancelled.
  const [exclusionRequest, setExclusionRequest] = useState<ExclusionRequest | null>(null);
  const [undoNotice, setUndoNotice] = useState<UndoNotice | null>(null);
  const [caseRefreshVersion, setCaseRefreshVersion] = useState(0);
  // The rules the case leaves out of its scores.
  const mutedReasons = useMutedReasons();
  const [importWarningDismissed, setImportWarningDismissed] = useState(false);
  const [ingestionWarningDismissed, setIngestionWarningDismissed] = useState(false);
  const [mcpInfo, setMCPInfo] = useState<MCPInfo | undefined>();
  const serviceStateRequestIDRef = useRef(0);
  const [timelineSelectionHistory, setTimelineSelectionHistory] = useState<{
    entries: TimelineHistoryEntry[];
    index: number;
  }>(() => ({
    entries: [initialUrlState ? addressedSelection(initialUrlState) : CONFIGURED_TIMELINE_SELECTION],
    index: 0,
  }));
  const {
    meta,
    bootstrapError,
    retryBootstrap,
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
    hasEarlierEvents,
    loadingEarlier,
    loadEarlierEvents,
    totalEvents,
    selectedEvent,
    eventDetail,
    eventDetailLoadError,
    objectTypeCounts,
    objectTypeCountsReady,
    allTags,
    tagOrigins,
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
    latestEvidence,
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
    resetFilters,
    applySearch,
    removeFilter,
    submitSearch,
    sortMode,
    chosenSortMode,
    setSortMode,
    timelineView: currentView,
    showTimelineView,
    showAddressedFilters,
    debouncedSearch,
    observationTimeAvailable,
    brushSelection,
    setBrushSelection,
    exclusionFilters,
    addExclusionFilter,
    removeExclusionFilter,
    noteExclusionFiltersVersion,
    selectEvent: selectTimelineEvent,
    selectNext: selectNextTimelineEvent,
    selectPrev: selectPrevTimelineEvent,
    refreshTags,
    refreshData,
    retryHistogram,
    retryFacetCounts,
    loadMoreEvents,
    loadEventDetail,
    showEventDetail,
    saveSettings,
    addTagToEvent,
    removeTagFromEvent,
    toggleBookmark,
    setHumanBookmark,
    forceIncludeOutliers,
    setForceIncludeOutliers,
    histogramFit,
    histogramFitOffered,
    histogramFitEnabled,
    setHistogramFitEnabled,
    configuredMinDate,
    configuredMaxDate,
    clearAllTags,
    mergeTags,
    undoTagMerge,
    noteAnnotationsChanged,
    setEventCommentCount,
  } = useAppState({
    caseName: activeCaseName,
    timelineActive: timelineShown,
    scoreRevision: mutedReasons.revision,
    initialFilters: initialUrlState && {
      filters: initialUrlState.filters,
      forceIncludeOutliers: initialUrlState.fullCase,
    },
  });
  const exclusionHiddenRows = useExclusionHiddenRows(exclusionFilters, meta?.timeline_rows, timelineShown);

  // A hidden Timeline's histogram measures no width. Keep the bucket count it
  // last had room for, so that hiding it changes neither its query nor a
  // chosen bucket size.
  const timelineShownRef = useRef(timelineShown);
  useLayoutEffect(() => {
    timelineShownRef.current = timelineShown;
  }, [timelineShown]);
  const handleMaxBucketsChange = useCallback((maxBuckets: number) => {
    if (timelineShownRef.current) setHistogramMaxBuckets(maxBuckets);
  }, [setHistogramMaxBuckets]);

  const {
    inspectorMatchesSelection,
    inspectedEntry,
    inspectedEvent,
    inspectorParent,
    invalidateInspection,
    refreshInspectedEvent,
    inspectRelatedEvent,
    inspectPreviousEvent,
    inspectSelectedEvent,
  } = useInspectorStack(selectedEvent, eventDetail, setDetailPanelVisible);

  // The event an address asked to show, while its details load (a reload,
  // a link, Back or Forward). The address keeps it meanwhile.
  const [addressedEventId, setAddressedEventId] = useState<string | null>(
    initialUrlState?.eventId ?? null,
  );
  const addressedEventRequestRef = useRef(0);
  const cancelAddressedEvent = useCallback(() => {
    addressedEventRequestRef.current += 1;
    setAddressedEventId(null);
  }, []);

  // An analyst's view change, selection or pivot adds a history entry; any
  // other change of what the address holds replaces the current one.
  const showAddressRef = useRef<(search: string) => void>(() => {});
  const requestHistoryEntry = useUrlHistory(useMemo(() => formatUrlState({
    caseName: activeCaseName,
    view: viewMode,
    eventId: addressedEventId ?? (showDetailPanel ? selectedEvent?.event_id ?? null : null),
    lane: caseLane,
    operationsTab,
    systemSection,
    systemKey,
    rule: shownRule,
    ruleHost,
    filters: { ...filters, search: debouncedSearch },
    fullCase: forceIncludeOutliers,
  }), [
    activeCaseName,
    addressedEventId,
    caseLane,
    debouncedSearch,
    filters,
    forceIncludeOutliers,
    operationsTab,
    ruleHost,
    selectedEvent?.event_id,
    showDetailPanel,
    shownRule,
    systemKey,
    systemSection,
    viewMode,
  ]), (search) => showAddressRef.current(search));

  // Invalidate pending drill-downs at the start of a navigation action, even
  // before React commits the new row or panel visibility.
  const selectEvent = useCallback((event: EventSummary) => {
    invalidateInspection();
    cancelAddressedEvent();
    requestHistoryEntry();
    selectTimelineEvent(event);
  }, [cancelAddressedEvent, invalidateInspection, requestHistoryEntry, selectTimelineEvent]);

  // The Case view's j and k move the selection as the Timeline's do: the
  // address replaces its entry instead of adding one for each key.
  const moveToEvent = useCallback((event: EventSummary) => {
    invalidateInspection();
    cancelAddressedEvent();
    selectTimelineEvent(event);
  }, [cancelAddressedEvent, invalidateInspection, selectTimelineEvent]);

  const selectNext = useCallback(() => {
    invalidateInspection();
    selectNextTimelineEvent();
  }, [invalidateInspection, selectNextTimelineEvent]);

  const selectPrev = useCallback(() => {
    invalidateInspection();
    selectPrevTimelineEvent();
  }, [invalidateInspection, selectPrevTimelineEvent]);

  const setShowDetailPanel = useCallback((visible: boolean) => {
    if (!visible) {
      invalidateInspection();
      cancelAddressedEvent();
    }
    setDetailPanelVisible(visible);
  }, [cancelAddressedEvent, invalidateInspection, setDetailPanelVisible]);

  // Shows the event an address names, without a history entry of its own:
  // a loaded row at once, another one once its details load. An event that
  // no longer loads leaves the details closed.
  const showAddressedEvent = useCallback((eventId: string | null) => {
    cancelAddressedEvent();
    if (!eventId) {
      setShowDetailPanel(false);
      return;
    }
    if (selectedEvent?.event_id === eventId) {
      setDetailPanelVisible(true);
      return;
    }
    const loaded = events.find((event) => event.event_id === eventId);
    if (loaded) {
      invalidateInspection();
      selectTimelineEvent(loaded);
      return;
    }
    const request = addressedEventRequestRef.current;
    setAddressedEventId(eventId);
    void api.getEventDetail(eventId).then((detail) => {
      if (request !== addressedEventRequestRef.current) return;
      setAddressedEventId(null);
      invalidateInspection();
      selectTimelineEvent(detail);
      showEventDetail(detail);
    }, (error: unknown) => {
      if (request !== addressedEventRequestRef.current) return;
      console.warn('The event of the address could not be loaded:', error);
      setAddressedEventId(null);
    });
  }, [
    cancelAddressedEvent,
    events,
    invalidateInspection,
    selectTimelineEvent,
    selectedEvent?.event_id,
    setDetailPanelVisible,
    setShowDetailPanel,
    showEventDetail,
  ]);

  // The event of the address the page opened with.
  const initialEventIdRef = useRef(initialUrlState?.eventId ?? null);
  useEffect(() => {
    const eventId = initialEventIdRef.current;
    initialEventIdRef.current = null;
    if (eventId) showAddressedEvent(eventId);
    // Once, when the case opens.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  useEffect(() => () => {
    addressedEventRequestRef.current += 1;
  }, []);

  // Selection can also be cleared by a data refresh. Invalidate those changes
  // before asynchronous work can attach to the newly committed inspector.
  useLayoutEffect(() => {
    invalidateInspection();
    return invalidateInspection;
  }, [invalidateInspection, selectedEvent?.event_id, showDetailPanel, viewMode]);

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
    // The same poll shows exclusions saved in another tab or over MCP within
    // 5 s, without a request of its own.
    noteExclusionFiltersVersion(appState.exclusion_filters_version);
  }, [activeCaseName, caseActivationID, onServiceCaseChanged, noteExclusionFiltersVersion]);

  // A request refused because the case changed reads the service state at
  // once, so that the page says where the case went without waiting.
  useEffect(() => api.onCaseAPIConflict(() => {
    void refreshMCPInfo().catch((error: unknown) => {
      console.warn('Could not load the service state after a refused request:', error);
    });
  }), [refreshMCPInfo]);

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
  const { comparedHostnames, setComparedHostnames } = useHostComparison(meta, availableHostnames);

  const searchInputRef = useRef<HTMLInputElement>(null!);
  const tagInputRef = useRef<HTMLInputElement>(null!);
  const [contextMenuState, setContextMenuState] = useState<{
    event: EventSummary;
    x: number;
    y: number;
  } | null>(null);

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

  // A tag field focus request ends when the details close or another event
  // is selected than the one it is for.
  useEffect(() => {
    if (!showDetailPanel) setTagFocusEventId(null);
  }, [showDetailPanel]);
  useEffect(() => {
    setTagFocusEventId((eventId) => (eventId === selectedEvent?.event_id ? eventId : null));
  }, [selectedEvent?.event_id]);

  const closeFiltersDrawer = useCallback(() => {
    setFiltersDrawerOpen(false);
    setSearchFocusRequested(false);
    setExclusionsRevealRequest(0);
  }, []);

  const showExclusions = useCallback(() => {
    if (compactLayout) setFiltersDrawerOpen(true);
    setExclusionsRevealRequest((request) => request + 1);
  }, [compactLayout]);

  // Opening the Case view from another view closes the evidence details.
  // The System view's process tree is about the process whose details are
  // shown.
  const navigate = useCallback((view: ViewMode) => {
    requestHistoryEntry();
    if (view === 'case' && viewMode !== 'case') setShowDetailPanel(false);
    if (view === 'system' && viewMode !== 'system' && showDetailPanel) {
      const shown = inspectedEvent ?? selectedEvent;
      if (shown?.object_type.trim().toLowerCase() === 'process') setProcessFocusId(shown.event_id);
    }
    setViewMode(view);
  }, [inspectedEvent, requestHistoryEntry, selectedEvent, setShowDetailPanel, showDetailPanel, viewMode]);
  // Open full tree in the details of a process.
  const openProcesses = useCallback((eventId: string) => {
    setProcessFocusId(eventId);
    setSystemSection('processes');
    requestHistoryEntry();
    setViewMode('system');
  }, [requestHistoryEntry]);
  // System in the details: the System view at the event's place in the
  // process, file or registry tree of its scan.
  const systemRevealToken = useRef(0);
  const openInSystem = useCallback(async (event: EventDetail, tree?: 'files') => {
    try {
      const location = await api.getSystemLocation(event.event_id, tree);
      if (!location.kind) {
        setNotice({ id: Date.now(), message: 'This event has no place in the process, file system or registry tree of its system.' });
        return;
      }
      requestHistoryEntry();
      setSystemKey(location.system);
      setSystemSection(location.kind);
      if (location.kind === 'processes') {
        setProcessFocusId(event.event_id);
      } else if (location.path) {
        systemRevealToken.current += 1;
        setSystemReveal({
          kind: location.kind,
          path: location.path,
          displayPath: location.display_path,
          token: systemRevealToken.current,
        });
      }
      setViewMode('system');
    } catch (error) {
      setNotice({
        id: Date.now(),
        message: error instanceof Error ? error.message : 'The event could not be located in its system.',
      });
    }
  }, [requestHistoryEntry]);
  // A file path in a list of the System view: the file tree at that path.
  const showPathInFileTree = useCallback((displayPath: string) => {
    const path = fileTreePathOf(displayPath);
    if (!path) return;
    requestHistoryEntry();
    systemRevealToken.current += 1;
    setSystemReveal({ kind: 'files', path, displayPath, token: systemRevealToken.current });
    setSystemSection('files');
  }, [requestHistoryEntry]);
  // A rule and a host of the Rules view are places an analyst returns to
  // with Back.
  const showRule = useCallback((rule: RuleRef | null) => {
    requestHistoryEntry();
    setShownRule(rule);
  }, [requestHistoryEntry]);
  const showRuleHost = useCallback((host: string | null) => {
    requestHistoryEntry();
    setRuleHost(host);
  }, [requestHistoryEntry]);
  // Rules view in the Reasons tab: the rule in the Rules view.
  const openRule = useCallback((rule: RuleRef) => {
    requestHistoryEntry();
    setShownRule({ kind: rule.kind, name: rule.name });
    setViewMode('rules');
  }, [requestHistoryEntry]);
  // Muted rules in the status bar: the Rules view with the muted rules
  // alone, at the first of them.
  const openMutedRules = useCallback(() => {
    requestHistoryEntry();
    setShownRule(null);
    setMutedRulesRequest((request) => request + 1);
    setViewMode('rules');
  }, [requestHistoryEntry]);
  // A section of a system is a place an analyst returns to with Back.
  const showSystemSection = useCallback((section: string) => {
    requestHistoryEntry();
    setSystemSection(section);
  }, [requestHistoryEntry]);
  // A row of the process tree: its event opens in the details.
  const selectProcess = useCallback((event: EventDetail) => {
    setProcessFocusId(event.event_id);
    selectEvent(event);
  }, [selectEvent]);
  const showTimeline = useCallback(() => navigate('timeline'), [navigate]);
  // A section of Operations is a place an analyst returns to with Back.
  const showOperationsTab = useCallback((tab: OperationsTab) => {
    requestHistoryEntry();
    setOperationsTab(tab);
  }, [requestHistoryEntry]);

  // The agent run whose items the Case view shows, until the analyst clears it.
  const [caseRunFilter, setCaseRunFilter] = useState<CaseRunFilter | null>(null);
  const clearCaseRunFilter = useCallback(() => setCaseRunFilter(null), []);
  // View in Case opens a fresh Case view: the default lane, every annotation
  // type and category, newest first, whatever the analyst left it on, so
  // that a lane or filter chosen earlier does not hide the run's items.
  const [caseViewKey, setCaseViewKey] = useState(0);
  const viewRunInCase = useCallback((run: AgentRun) => {
    setCaseRunFilter({ runId: run.run_id, label: run.scenario_name });
    setCaseViewKey((key) => key + 1);
    setCaseLane(DEFAULT_CASE_LANE);
    navigate('case');
  }, [navigate]);

  const handleAgentAnnotationsChanged = useCallback(async () => {
    setCaseRefreshVersion((version) => version + 1);
    noteAnnotationsChanged();
    await refreshTags();
  }, [noteAnnotationsChanged, refreshTags]);

  // The Case view reloads its own cards after a decision.
  const handleCaseAnnotationsChanged = useCallback(async () => {
    noteAnnotationsChanged();
    await refreshTags();
  }, [noteAnnotationsChanged, refreshTags]);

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

  // Back or Forward: show what the entry's address holds. An entry of another
  // case, which this tab showed before a switch, shows nothing of it.
  const showAddress = useCallback((search: string) => {
    const address = parseUrlState(search);
    if (address.caseName && address.caseName !== activeCaseName) {
      setNotice({
        id: Date.now(),
        message: `That page was for case “${address.caseName}”, which is not open in this tab. Case “${activeCaseName}” stays open.`,
      });
      return;
    }
    setViewMode(address.view ?? initialView);
    if (address.view === 'system') {
      if (address.eventId) setProcessFocusId(address.eventId);
      setSystemSection(address.systemSection ?? DEFAULT_SYSTEM_SECTION);
      if (address.systemKey) setSystemKey(address.systemKey);
    }
    if (address.view === 'rules') {
      setShownRule(address.rule);
      setRuleHost(address.ruleHost);
    }
    setCaseLane(address.lane ?? DEFAULT_CASE_LANE);
    setOperationsTab(address.operationsTab ?? DEFAULT_OPERATIONS_TAB);
    const shownFilters = filterParams({ ...filters, search: debouncedSearch }, forceIncludeOutliers).toString();
    if (filterParams(address.filters, address.fullCase).toString() !== shownFilters) {
      showAddressedFilters({ filters: address.filters, forceIncludeOutliers: address.fullCase });
      setTimelineSelectionHistory({ entries: [addressedSelection(address)], index: 0 });
    }
    showAddressedEvent(address.eventId);
  }, [
    activeCaseName,
    debouncedSearch,
    filters,
    forceIncludeOutliers,
    initialView,
    showAddressedEvent,
    showAddressedFilters,
  ]);
  useLayoutEffect(() => {
    showAddressRef.current = showAddress;
  }, [showAddress]);

  // The title names the shown event, the view and the case.
  const titledEvent = (timelineShown || caseShown || systemShown || rulesShown) && showDetailPanel ? selectedEvent : null;
  const title = documentTitle(viewMode, activeCaseName, titledEvent && (titledEvent.title || titledEvent.entity));
  useEffect(() => {
    document.title = title;
  }, [title]);
  useEffect(() => () => {
    document.title = 'THOR Lens';
  }, []);

  // A write that failed takes the notice slot: it names the write and the
  // server's reason, and stays until it is dismissed or replaced.
  const reportFailure = useCallback((write: string, error: unknown) => {
    console.error(`${write}:`, error);
    const reason = error instanceof Error ? error.message : String(error);
    setUndoNotice({ id: Date.now(), message: `${write}: ${reason}` });
  }, []);

  const showUndo = useCallback((message: string, onUndo: () => Promise<void>) => {
    const id = Date.now();
    setUndoNotice({
      id,
      message,
      onUndo: () => onUndo().catch((error: unknown) => reportFailure('Undo failed', error)),
    });
    return id;
  }, [reportFailure]);

  // An annotation write reloads the event's details with one request: the
  // inspected entries of the event show them, and so does the Timeline when
  // it is the selected event. The write itself succeeded, so a failed reload
  // only leaves the details as they were (Refresh loads them again); it is
  // not reported as a failed write, which an analyst would then repeat.
  const refreshAnnotatedEvent = useCallback(async (eventId: string) => {
    try {
      const detail = await refreshInspectedEvent(eventId);
      showEventDetail(detail);
      return detail;
    } catch (error) {
      console.error('Failed to reload the evidence details after an annotation change:', error);
      return undefined;
    }
  }, [refreshInspectedEvent, showEventDetail]);

  // A change of the muted rules changes the scores of the whole case. The
  // Timeline reruns its queries and the System view reads its sections again
  // (both by mutedReasons.revision); the Case view and the shown details are
  // read again here.
  const inspectedEventId = inspectedEvent?.event_id;
  const {
    reasons: mutedList,
    paused: mutedPaused,
    find: findMuted,
    mute: muteReason,
    unmute: unmuteReason,
    setPaused: setMutedPaused,
  } = mutedReasons;
  // The hosts of the case, each once: with several, a rule can be muted on one.
  const caseHosts = useMemo(() => distinctHosts(availableHostnames), [availableHostnames]);
  const mutedReasonsControl = useMemo<MutedReasonsControl>(() => {
    const afterChange = () => {
      setCaseRefreshVersion((version) => version + 1);
      if (inspectedEventId) void refreshAnnotatedEvent(inspectedEventId);
    };
    return {
      reasons: mutedList,
      paused: mutedPaused,
      hosts: caseHosts,
      find: findMuted,
      mute: async (identity, host) => {
        await muteReason(identity, host);
        afterChange();
      },
      unmute: async (reason) => {
        await unmuteReason(reason);
        afterChange();
      },
      setPaused: async (paused) => {
        await setMutedPaused(paused);
        afterChange();
      },
      openList: openMutedRules,
      showRule: openRule,
    };
  }, [caseHosts, findMuted, inspectedEventId, muteReason, mutedList, mutedPaused, openMutedRules, openRule, refreshAnnotatedEvent, setMutedPaused, unmuteReason]);

  const handleToggleBookmark = useCallback(async () => {
    const change = await toggleBookmark().catch((error: unknown) => {
      reportFailure('Analyst bookmark could not be changed', error);
      return undefined;
    });
    if (!change) return;
    await refreshAnnotatedEvent(change.eventId);
    setCaseRefreshVersion((version) => version + 1);
    showUndo(
      change.nextState ? 'Analyst bookmark added' : 'Analyst bookmark removed',
      async () => {
        await setHumanBookmark(change.eventId, change.previousState);
        await refreshAnnotatedEvent(change.eventId);
        setCaseRefreshVersion((version) => version + 1);
      },
    );
  }, [refreshAnnotatedEvent, reportFailure, setHumanBookmark, showUndo, toggleBookmark]);

  const handleAddInspectedTag = useCallback(async (tag: string) => {
    const eventId = inspectedEvent?.event_id;
    const normalizedTag = tag.trim();
    if (!eventId || !normalizedTag) return;
    const created = await addTagToEvent(eventId, normalizedTag);
    await refreshAnnotatedEvent(eventId);
    setCaseRefreshVersion((version) => version + 1);
    // Re-adding a tag the event already has changes nothing; undoing it would
    // remove the existing tag.
    if (!created) return;
    showUndo(`Tag “${normalizedTag}” added`, async () => {
      await removeTagFromEvent(eventId, normalizedTag);
      await refreshAnnotatedEvent(eventId);
      setCaseRefreshVersion((version) => version + 1);
    });
  }, [addTagToEvent, inspectedEvent?.event_id, refreshAnnotatedEvent, removeTagFromEvent, showUndo]);

  const handleRemoveInspectedTag = useCallback(async (tag: string) => {
    const eventId = inspectedEvent?.event_id;
    if (!eventId) return;
    await removeTagFromEvent(eventId, tag);
    await refreshAnnotatedEvent(eventId);
    setCaseRefreshVersion((version) => version + 1);
    showUndo(`Tag “${tag}” removed`, async () => {
      await addTagToEvent(eventId, tag);
      await refreshAnnotatedEvent(eventId);
      setCaseRefreshVersion((version) => version + 1);
    });
  }, [addTagToEvent, inspectedEvent?.event_id, refreshAnnotatedEvent, removeTagFromEvent, showUndo]);

  // A comment write reloads the event's details, whose comments the Comments
  // tab counts, and gives the event's row the same count.
  const refreshCommentedEvent = useCallback(async (eventId: string) => {
    noteAnnotationsChanged();
    const detail = await refreshAnnotatedEvent(eventId);
    if (detail) setEventCommentCount(eventId, detail.comments?.length ?? 0);
    setCaseRefreshVersion((version) => version + 1);
  }, [noteAnnotationsChanged, refreshAnnotatedEvent, setEventCommentCount]);

  const handleAddInspectedComment = useCallback(async (comment: string) => {
    const eventId = inspectedEvent?.event_id;
    const normalizedComment = comment.trim();
    if (!eventId || !normalizedComment) return;
    await api.addComment(eventId, normalizedComment);
    await refreshCommentedEvent(eventId);
  }, [inspectedEvent?.event_id, refreshCommentedEvent]);

  // A deletion the server refuses throws to the details, which show why.
  const handleDeleteInspectedComment = useCallback(async (comment: Comment) => {
    const eventId = comment.event_id;
    await api.deleteComment(eventId, comment.id);
    await refreshCommentedEvent(eventId);
    showUndo('Comment deleted', async () => {
      await api.restoreComment(eventId, comment.id);
      await refreshCommentedEvent(eventId);
    });
  }, [refreshCommentedEvent, showUndo]);

  // The details' bookmark button, b while they are open, and the event
  // menu's Bookmark toggle the analyst bookmark of the event they show; Undo
  // and the reloaded details are that event's too.
  const toggleEventBookmark = useCallback(async (event: EventSummary) => {
    const eventId = event.event_id;
    const previousState = event.bookmark_categories?.includes('human') || false;
    try {
      await setHumanBookmark(eventId, !previousState);
    } catch (error) {
      reportFailure('Analyst bookmark could not be changed', error);
      return;
    }
    await refreshAnnotatedEvent(eventId);
    setCaseRefreshVersion((version) => version + 1);
    showUndo(
      previousState ? 'Analyst bookmark removed' : 'Analyst bookmark added',
      async () => {
        await setHumanBookmark(eventId, previousState);
        await refreshAnnotatedEvent(eventId);
        setCaseRefreshVersion((version) => version + 1);
      },
    );
  }, [refreshAnnotatedEvent, reportFailure, setHumanBookmark, showUndo]);

  const handleToggleInspectedBookmark = useCallback(async () => {
    if (inspectedEvent) await toggleEventBookmark(inspectedEvent);
  }, [inspectedEvent, toggleEventBookmark]);

  // The analyst's case verdict from the inspector; a failed write is shown
  // there. Undo returns the decision the event had before.
  const handleSetInspectedCaseDisposition = useCallback(async (decision: CaseDecision | null) => {
    if (!inspectedEvent) return;
    const eventId = inspectedEvent.event_id;
    const previous = currentCaseDecision(inspectedEvent.case_disposition);
    const write = (next: CaseDecision | null | undefined) => (
      next ? api.setCaseDisposition(eventId, next) : api.restoreCaseEvent(eventId)
    );
    const refresh = async () => {
      noteAnnotationsChanged();
      await refreshTags();
      await refreshAnnotatedEvent(eventId);
      setCaseRefreshVersion((version) => version + 1);
    };
    await write(decision);
    await refresh();
    const message = decision
      ? `Verdict: ${caseDecisionLabel(decision)}`
      : previous?.disposition === 'dismissed' ? 'Restored to case' : 'Confirmation withdrawn';
    showUndo(message, async () => {
      await write(previous);
      await refresh();
    });
  }, [inspectedEvent, noteAnnotationsChanged, refreshAnnotatedEvent, refreshTags, showUndo]);

  const handleClearAllTags = useCallback(async () => {
    try {
      await clearAllTags();
    } catch (error) {
      reportFailure('Tags could not be cleared', error);
      return;
    }
    setCaseRefreshVersion((version) => version + 1);
  }, [clearAllTags, reportFailure]);

  // A merge the server refuses throws to the merge dialog, which shows why.
  const handleMergeTags = useCallback(async (sources: string[], target: string) => {
    const merge = await mergeTags(sources, target);
    setCaseRefreshVersion((version) => version + 1);
    const merged = merge.sources.length === 1 ? `Tag “${merge.sources[0]}”` : `${merge.sources.length} tags`;
    showUndo(`${merged} merged into “${merge.target}”`, async () => {
      await undoTagMerge(merge.merge_id);
      setCaseRefreshVersion((version) => version + 1);
    });
  }, [mergeTags, showUndo, undoTagMerge]);

  const handleAddExclusion = useCallback(async (
    pattern: string,
    filterType: 'entity' | 'path' = 'entity',
  ) => {
    const exclusion = filterType === 'path' ? 'Path exclusion' : 'Entity exclusion';
    const created = await addExclusionFilter(pattern, filterType).catch((error: unknown) => {
      reportFailure(`${exclusion} could not be added`, error);
      return undefined;
    });
    // undefined when the pattern was already saved: there is nothing to undo.
    if (!created) return;
    showUndo(
      `${exclusion} added`,
      async () => {
        await removeExclusionFilter(created.id);
      },
    );
  }, [addExclusionFilter, removeExclusionFilter, reportFailure, showUndo]);

  const handleRemoveExclusion = useCallback(async (id: number) => {
    const removed = await removeExclusionFilter(id).catch((error: unknown) => {
      reportFailure('Exclusion could not be removed', error);
      return undefined;
    });
    if (!removed) return;
    showUndo(
      'Exclusion removed',
      async () => {
        await addExclusionFilter(removed.pattern, removed.filter_type);
      },
    );
  }, [addExclusionFilter, removeExclusionFilter, reportFailure, showUndo]);

  const selectionsEqual = useCallback(
    (a: TimelineSelectionSnapshot, b: TimelineSelectionSnapshot) =>
      a.from === b.from
      && a.to === b.to
      && a.includeOutliers === b.includeOutliers,
    []
  );

  const pushTimelineSelectionHistory = useCallback(
    (selection: TimelineHistoryEntry) => {
      setTimelineSelectionHistory((previous) => {
        const current = previous.entries[previous.index] || CONFIGURED_TIMELINE_SELECTION;
        if (!selection.pivot && selectionsEqual(current, selection)) {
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

  // Counts the views a pivot showed: the table brings the selected row of each
  // into view.
  const [pivotViewsShown, setPivotViewsShown] = useState(0);
  const pivotNoticeIdRef = useRef<number | null>(null);
  // A notice's Undo runs long after the render that made it.
  const selectedEventIdRef = useRef(selectedEvent?.event_id);
  useLayoutEffect(() => {
    selectedEventIdRef.current = selectedEvent?.event_id;
  }, [selectedEvent?.event_id]);

  const showPivotView = useCallback(
    (view: TimelineView, selected: EventSummary | null) => {
      showTimelineView(view);
      if (selected && selected.event_id !== selectedEventIdRef.current) selectEvent(selected);
      // The compact layout's details cover the table.
      if (compactLayout) setShowDetailPanel(false);
      setPivotViewsShown((count) => count + 1);
    },
    [compactLayout, selectEvent, setShowDetailPanel, showTimelineView]
  );

  const navigateTimelineSelectionHistory = useCallback(
    (direction: -1 | 1) => {
      const { entries, index } = timelineSelectionHistory;
      const nextIndex = index + direction;
      if (nextIndex < 0 || nextIndex >= entries.length) {
        return;
      }

      setTimelineSelectionHistory((previous) => ({ ...previous, index: nextIndex }));
      const pivot = entries[direction < 0 ? index : nextIndex].pivot;
      if (!pivot) {
        applyTimelineSelection(entries[nextIndex], { recordHistory: false });
        return;
      }
      if (direction < 0) showPivotView(pivot.before, pivot.selectedBefore);
      else showPivotView(pivot.after, pivot.seed);
      // A pivot's notice no longer describes what is shown.
      setUndoNotice((notice) => (notice?.id === pivotNoticeIdRef.current ? null : notice));
    },
    [timelineSelectionHistory, applyTimelineSelection, showPivotView]
  );

  // Replaces the view with a pivot's, says so, and adds it to the selection
  // history: Back there or Undo on the notice return to the view before it. The
  // view already shown only brings its selected row back into view.
  const pivotTo = useCallback(
    (selection: TimelineSelectionSnapshot, after: TimelineView, seed: EventSummary | null, shows: string) => {
      requestHistoryEntry();
      const before = currentView;
      const selectedBefore = selectedEvent;
      if (JSON.stringify(after) !== JSON.stringify(before)) {
        const entry: TimelineHistoryEntry = { ...selection, pivot: { before, selectedBefore, after, seed } };
        pushTimelineSelectionHistory(entry);
        const cleared = clearedFiltersSummary(before.filters, after.filters);
        pivotNoticeIdRef.current = showUndo(
          `Showing ${shows}.${cleared ? ` Cleared ${cleared}.` : ''}`,
          async () => {
            setTimelineSelectionHistory((previous) => {
              const at = previous.entries.indexOf(entry);
              return at > 0 ? { ...previous, index: at - 1 } : previous;
            });
            showPivotView(before, selectedBefore);
          },
        );
      }
      showPivotView(after, seed);
    },
    [currentView, pushTimelineSelectionHistory, requestHistoryEntry, selectedEvent, showPivotView, showUndo]
  );

  // A search pivot keeps the order and leaves a selected range.
  const showRelatedBySearch = useCallback(
    (search: string, shows: string) => {
      pivotTo(
        CONFIGURED_TIMELINE_SELECTION,
        {
          ...currentView,
          filters: { ...DEFAULT_FILTERS, search },
          brushSelection: null,
          forceIncludeOutliers: false,
        },
        null,
        shows,
      );
    },
    [currentView, pivotTo]
  );

  const showRelatedByLocation = useCallback(
    (parentPath: string) => {
      if (!parentPath) return;
      showRelatedBySearch(parentPath, `evidence matching the location ${quotedSearch(parentPath)}`);
    },
    [showRelatedBySearch]
  );

  // A time pivot reads the seed's surroundings in order. Oldest first is also
  // the order in which the server centers the first page on the selected event.
  const showRelatedByTime = useCallback(
    (seed: EventSummary) => {
      const eventTime = new Date(seed.ts);
      if (Number.isNaN(eventTime.getTime())) return;
      const start = new Date(eventTime.getTime() - 30 * 60 * 1000);
      const end = new Date(eventTime.getTime() + 30 * 60 * 1000);
      const from = formatUtcFilterDateTime(start);
      const to = formatUtcFilterDateTime(end);
      pivotTo(
        { from, to, includeOutliers: true },
        {
          filters: { ...DEFAULT_FILTERS, from, to },
          sortMode: 'time-asc',
          // An analyst's own oldest-first order stays theirs.
          pivotSorted: currentView.sortMode !== 'time-asc' || currentView.pivotSorted,
          brushSelection: { from, to },
          forceIncludeOutliers: true,
        },
        seed,
        `±30 min around ${formatUtcDateTime(seed.ts)}, oldest first`,
      );
    },
    [currentView.pivotSorted, currentView.sortMode, pivotTo]
  );

  const showRelatedByElement = useCallback(
    (value: string) => {
      const searchValue = value.trim();
      if (!searchValue) return;
      showRelatedBySearch(searchValue, `evidence matching ${quotedSearch(searchValue)}`);
    },
    [showRelatedBySearch]
  );

  const showFullCaseRange = useCallback(() => {
    applyTimelineSelection(FULL_CASE_TIMELINE_SELECTION);
  }, [applyTimelineSelection]);

  // The configured date window, the whole of it: the axis no longer fits the
  // result, and outliers stay out until Show full case asks for them.
  const showCaseRange = useCallback(() => {
    setHistogramFitEnabled(false);
    applyTimelineSelection(CONFIGURED_TIMELINE_SELECTION);
  }, [applyTimelineSelection, setHistogramFitEnabled]);

  // Search results can reveal evidence outside the configured date window.
  // Keep that expansion local to this view instead of rewriting user settings.
  const showHiddenEvents = showFullCaseRange;

  // A saved exclusion hides rows in every view, every tab, later sessions
  // and the AI runs: every way of adding one asks first, with the rows the
  // pattern hides (ExclusionConfirmModal). Only a confirmed one is saved.
  const requestExclusion = useCallback((pattern: string, filterType: 'entity' | 'path') => {
    const trimmed = pattern.trim();
    if (trimmed) setExclusionRequest({ pattern: trimmed, filterType });
  }, []);

  const confirmExclusion = useCallback((request: ExclusionRequest) => {
    setExclusionRequest(null);
    void handleAddExclusion(request.pattern, request.filterType);
  }, [handleAddExclusion]);

  // Shift+F and Shift+P exclude the selected event's entity or its parent
  // path, the event menu's Exclude entity and Exclude path the menu event's.
  const excludeEntityOf = useCallback((event: EventSummary) => {
    if (event.entity) {
      requestExclusion(event.entity, 'entity');
    }
  }, [requestExclusion]);

  const excludePathOf = useCallback((event: EventSummary) => {
    const parentPath = extractParentPath(event.entity);
    if (parentPath && parentPath !== event.entity) {
      requestExclusion(parentPath, 'path');
    }
  }, [requestExclusion]);

  // t and the event menu's Tag…: the tag field of the event's details. An
  // event the details do not show is selected first, and a referenced event
  // above the selected one is left; its details open with the field focused.
  const focusTagOf = useCallback((event: EventSummary) => {
    const eventId = event.event_id;
    if (inspectedEvent?.event_id === eventId) {
      if (showDetailPanel && tagInputRef.current) {
        tagInputRef.current.focus();
        return;
      }
    } else if (selectedEvent?.event_id === eventId) {
      if (inspectedEvent) inspectSelectedEvent();
    } else {
      selectEvent(event);
    }
    setTagFocusEventId(eventId);
    setShowDetailPanel(true);
  }, [inspectSelectedEvent, inspectedEvent, selectEvent, selectedEvent?.event_id, setShowDetailPanel, showDetailPanel]);

  // Clear search
  const clearSearch = useCallback(() => {
    applySearch('');
  }, [applySearch]);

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
      onFocusSearch: () => {
        if (compactLayout && !filtersDrawerOpen) {
          setSearchFocusRequested(true);
          setFiltersDrawerOpen(true);
          return;
        }
        searchInputRef.current?.focus();
      },
      onFocusTag: () => {
        const event = inspectedEvent ?? selectedEvent;
        if (event) focusTagOf(event);
      },
      onOpenDetail: () => setShowDetailPanel(true),
      onCloseDetail: () => setShowDetailPanel(false),
      onClearBrushSelection: () => applyTimelineSelection(
        forceIncludeOutliers
          ? FULL_CASE_TIMELINE_SELECTION
          : CONFIGURED_TIMELINE_SELECTION,
      ),
      onAddEntityToExclusion: () => {
        if (selectedEvent) excludeEntityOf(selectedEvent);
      },
      onAddPathToExclusion: () => {
        if (selectedEvent) excludePathOf(selectedEvent);
      },
      onClearSearch: clearSearch,
    }),
    [
      selectNext,
      selectPrev,
      showDetailPanel,
      inspectedEvent,
      selectedEvent,
      handleToggleBookmark,
      handleToggleInspectedBookmark,
      compactLayout,
      filtersDrawerOpen,
      focusTagOf,
      setShowDetailPanel,
      applyTimelineSelection,
      forceIncludeOutliers,
      excludeEntityOf,
      excludePathOf,
      clearSearch,
    ]
  );

  useKeyboard(keyboardHandlers, timelineShown);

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
    // A fitted axis loads less than the date window. The load that found it
    // counted the window.
    if (histogramFit) return histogramFit.windowPoints;
    if (histogramMode === 'count') {
      const countBuckets = baselineBuckets.length > 0 ? baselineBuckets : buckets;
      return countBuckets.reduce((total, bucket) => total + (bucket.total || 0), 0);
    }
    const countBuckets = baselineScoreBuckets.length > 0
      ? baselineScoreBuckets
      : scoreBuckets;
    return countBuckets.reduce((total, bucket) => total + (bucket.count || 0), 0);
  }, [baselineBuckets, baselineScoreBuckets, buckets, histogramFit, histogramMode, scoreBuckets]);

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
    const totalTimelinePoints = timelinePointCount(meta);
    const metadataMinYear = new Date(meta.min_ts ?? '').getUTCFullYear();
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

  // A preset replaces every filter, clears the brush selection (which also
  // leaves the full case range) and starts a new selection history.
  const applyFilterPreset = useCallback(({ filters: presetFilters = {}, sort }: FilterPreset) => {
    resetFilters(presetFilters);
    if (sort) setSortMode(sort);
    setBrushSelection(null);
    setTimelineSelectionHistory({
      entries: [CONFIGURED_TIMELINE_SELECTION],
      index: 0,
    });
  }, [resetFilters, setBrushSelection, setSortMode]);

  const clearAllEvidenceFilters = useCallback(() => {
    applyFilterPreset({
      sort: chosenSortMode.startsWith('observed') ? DEFAULT_SORT_MODE : undefined,
    });
  }, [applyFilterPreset, chosenSortMode]);

  const showUntimedEvidence = useCallback(() => {
    applyFilterPreset({
      filters: {
        selectedTimeKinds: NO_TIMELINE_TIME_KINDS,
        timeKindMode: 'include',
        ...(recordRoleSemanticsAvailable
          ? { selectedRecordKinds: ['assessment'] }
          : {}),
      },
      sort: observationTimeAvailable ? 'observed-desc' : 'score-desc',
    });
  }, [applyFilterPreset, observationTimeAvailable, recordRoleSemanticsAvailable]);

  const showAssessmentEvidence = useCallback(() => {
    applyFilterPreset({
      filters: { selectedRecordKinds: ['assessment'] },
      sort: 'time-desc',
    });
  }, [applyFilterPreset]);

  const showDetectionBearingEvidence = useCallback(() => {
    applyFilterPreset({
      filters: {
        selectedRecordKinds: ['assessment'],
        detectionBearing: true,
      },
      sort: 'score-desc',
    });
  }, [applyFilterPreset]);

  const showScanActivity = useCallback(() => {
    applyFilterPreset({
      filters: { selectedRecordKinds: ['message'] },
      sort: 'observed-desc',
    });
  }, [applyFilterPreset]);

  const showUnparsedEvidence = useCallback(() => {
    applyFilterPreset({
      filters: {
        selectedTypes: ['unparsed record'],
        objectTypeMode: 'include',
        selectedTimeKinds: ['UNTIMED'],
        timeKindMode: 'include',
      },
    });
  }, [applyFilterPreset]);

  const networkIngestion = meta?.ingestion?.network_received ? meta.ingestion : null;

  // Top panel: Timeline histogram
  const histogramPanel = (
    <TimelineHistogram
      buckets={buckets}
      scoreBuckets={scoreBuckets}
      baselineBuckets={baselineBuckets}
      baselineScoreBuckets={baselineScoreBuckets}
      bucketSize={bucketSize}
      bucketSizeOverride={bucketSizeOverride}
      bucketSizeAvailability={bucketSizeAvailability}
      onBucketSizeChange={setBucketSizeOverride}
      onMaxBucketsChange={handleMaxBucketsChange}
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
      latestEvidence={latestEvidence}
      configuredWindowDescription={
        `${configuredMinDate.slice(0, 10)} to ${configuredMaxDate?.slice(0, 10) ?? 'the latest evidence'}`
      }
      histogramFit={histogramFit}
      fitOffered={histogramFitOffered && !histogramFitEnabled}
      onFitToResult={() => setHistogramFitEnabled(true)}
      onShowCaseRange={showCaseRange}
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
      tagOrigins={tagOrigins}
      hostnames={meta?.hostnames || []}
      hostnameCounts={hostnameCounts}
      scanStateCounts={networkIngestion ? scanStateCounts : {}}
      comparedHostnames={comparedHostnames}
      exclusionFilters={exclusionFilters}
      exclusionsRevealRequest={exclusionsRevealRequest}
      searchInputRef={searchInputRef}
      autoFocusSearch={searchFocusRequested}
      onFiltersChange={setFilters}
      onSearchChange={applySearch}
      onSearch={submitSearch}
      onRefresh={refreshData}
      onRetryFacetCounts={() => void retryFacetCounts()}
      refreshing={loading}
      onRemoveExclusionFilter={(id) => void handleRemoveExclusion(id)}
      onMergeTags={handleMergeTags}
    />
  );

  // Center panel: Event list
  const centerPanel = (
    <Box style={{ display: 'flex', flexDirection: 'column', flex: 1, minHeight: 0 }} {...tourAnchor('timeline-table')}>
      <CaseWarnings
        meta={meta}
        importWarningDismissed={importWarningDismissed}
        ingestionWarningDismissed={ingestionWarningDismissed}
        onDismissImportWarning={() => setImportWarningDismissed(true)}
        onDismissIngestionWarning={() => setIngestionWarningDismissed(true)}
        onShowUnparsedRecords={showUnparsedEvidence}
      />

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
        untimedRowsInView={
          filters.selectedTimeKinds.length === 0 && objectTypeCountsReady && !facetCountsLoadError
            ? rowsWithoutTimelineTime(allTimeKinds)
            : null
        }
        loading={loading}
        filters={filters}
        exclusionFilters={exclusionFilters}
        exclusionHiddenRows={exclusionHiddenRows}
        onShowExclusions={showExclusions}
        hiddenEventsCount={hiddenEventsCount}
        compact={compactLayout}
        onClearAll={clearAllEvidenceFilters}
        onRemoveFilter={removeFilter}
        onClearRange={() => handleBrushSelectionChange(null)}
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
        hasEarlier={hasEarlierEvents}
        loadingEarlier={loadingEarlier}
        revealRequest={pivotViewsShown}
        filters={filters}
        sortMode={sortMode}
        exclusionFilters={exclusionFilters}
        onSelectEvent={selectEvent}
        onLoadMore={loadMoreEvents}
        onLoadEarlier={loadEarlierEvents}
        onSortModeChange={setSortMode}
        caseStorageKey={meta?.case_name || null}
        multiHost={availableHostnames.length > 1}
        comparedHostnames={comparedHostnames}
        hostnames={availableHostnames}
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
      autoFocusTag={tagFocusEventId === inspectedEvent.event_id}
      onClose={closeDetailPanel}
      onAddTag={handleAddInspectedTag}
      onRemoveTag={handleRemoveInspectedTag}
      onAddComment={handleAddInspectedComment}
      onDeleteComment={handleDeleteInspectedComment}
      onToggleBookmark={() => void handleToggleInspectedBookmark()}
      onSetCaseDisposition={handleSetInspectedCaseDisposition}
      onShowRelatedLocation={(value) => {
        showRelatedByLocation(value);
        if (viewMode !== 'timeline') navigate('timeline');
      }}
      onShowRelatedTime={() => {
        showRelatedByTime(inspectedEvent);
        if (viewMode !== 'timeline') navigate('timeline');
      }}
      onShowRelatedElement={(value) => {
        showRelatedByElement(value);
        if (viewMode !== 'timeline') navigate('timeline');
      }}
      parentEvent={inspectorParent}
      referenceTarget={inspectedEntry?.referenceTarget}
      onBack={inspectorParent ? inspectPreviousEvent : undefined}
      onRevealInTimeline={inspectorParent ? revealInspectedEvent : undefined}
      onSelectRelatedEvent={inspectRelatedEvent}
      onOpenProcesses={systemShown && systemSection === 'processes' ? undefined : openProcesses}
      onShowInSystem={() => void openInSystem(inspectedEvent)}
      onShowImageInFileTree={() => void openInSystem(inspectedEvent, 'files')}
      onInvestigate={() => setInvestigatedEvent(inspectedEvent)}
      onOpenContextMenu={(event, position) => openContextMenu(event, position.x, position.y)}
    />
  ) : undefined;

  const casePanel = (
    <CaseView
      key={caseViewKey}
      selectedEventId={selectedEvent?.event_id || null}
      lane={caseLane}
      onLaneChange={setCaseLane}
      refreshVersion={caseRefreshVersion}
      onSelectEvent={selectEvent}
      onMoveToEvent={moveToEvent}
      onAnnotationsChanged={handleCaseAnnotationsChanged}
      onOpenContextMenu={(event, position) => openContextMenu(event, position.x, position.y)}
      runFilter={caseRunFilter}
      onClearRunFilter={clearCaseRunFilter}
    />
  );

  const shellProps: Omit<ComponentProps<typeof PageShell>, 'currentView' | 'children'> = {
    meta,
    caseLoadError: bootstrapError,
    onRetryCaseLoad: retryBootstrap,
    mcpInfo,
    uiConfig,
    exclusionFilters,
    settingsOpen: showSettings,
    undoNotice,
    onNavigate: navigate,
    onRefreshServiceState: refreshMCPInfo,
    onCloseCase,
    onSwitchCase,
    onSettingsOpenChange: setShowSettings,
    onSaveSettings: saveSettings,
    onRemoveExclusionFilter: (id) => void handleRemoveExclusion(id),
    onClearAllTags: () => void handleClearAllTags(),
    onDismissUndo: () => setUndoNotice(null),
    mutedRules: { count: mutedReasons.reasons.length, paused: mutedReasons.paused },
    onOpenMutedRules: openMutedRules,
  };

  const detailsShown = timelineShown || caseShown || systemShown || rulesShown;
  const filtersDrawerShown = compactLayout && timelineShown && filtersDrawerOpen;

  const timelineHistogram = <WhileShown shown={timelineShown}>{histogramPanel}</WhileShown>;
  // Only the shown view holds the details.
  const timelineDetails = {
    rightPanel: timelineShown ? rightPanel : undefined,
    rightPanelLabel: 'Evidence details',
    defaultRightWidth: 390,
    minRightWidth: 320,
    maxRightWidth: 720,
  };
  const timelineFiltersAndEvents = {
    leftPanel: <WhileShown shown={timelineShown}>{leftPanel}</WhileShown>,
    centerPanel: <WhileShown shown={timelineShown}>{centerPanel}</WhileShown>,
    leftPanelLabel: 'Filters',
    defaultLeftWidth: 240,
    minLeftWidth: 190,
    maxLeftWidth: 420,
  };

  const timelineView = (
    <>
      {/* Main content area with resizable panels. */}
      {compactLayout ? (
        <>
          {timelineHistogram}
          {/* A column: the event list takes the screen's width and scrolls sideways. */}
          <Box style={{ display: 'flex', flexDirection: 'column', flex: 1, minHeight: 0, overflow: 'hidden' }}>
            <WhileShown shown={timelineShown}>{centerPanel}</WhileShown>
          </Box>
        </>
      ) : fullHeightDetails ? (
        <ResizableLayout
          centerPanel={(
            <>
              {timelineHistogram}
              <ResizableLayout {...timelineFiltersAndEvents} />
            </>
          )}
          {...timelineDetails}
        />
      ) : (
        <>
          {timelineHistogram}
          <ResizableLayout {...timelineFiltersAndEvents} {...timelineDetails} />
        </>
      )}

      {/* Keyboard hints - hidden when detail pane is shown to avoid covering tags */}
      <WhileShown shown={timelineShown}>
        <KeyboardHints visible={!showDetailPanel} />
      </WhileShown>
    </>
  );

  const caseView = compactLayout ? (
    <Box style={{ display: 'flex', flex: 1, minHeight: 0, overflow: 'hidden' }}>
      <WhileShown shown={caseShown}>{casePanel}</WhileShown>
    </Box>
  ) : (
    <ResizableLayout
      centerPanel={<WhileShown shown={caseShown}>{casePanel}</WhileShown>}
      rightPanel={caseShown ? rightPanel : undefined}
      rightPanelLabel="Evidence details"
      defaultRightWidth={430}
      minRightWidth={340}
      maxRightWidth={720}
    />
  );

  const systemPanel = (
    <WhileShown shown={systemShown}>
      <SystemView
        section={systemSection}
        onSectionChange={showSystemSection}
        systemKey={systemKey}
        onSystemChange={setSystemKey}
        focusEventId={processFocusId}
        reveal={systemReveal}
        visit={systemVisit}
        scoreRevision={mutedReasons.revision}
        standardLog={standardLog}
        onShowPath={showPathInFileTree}
        onSelectProcess={selectProcess}
        onSelectEvent={selectEvent}
      />
    </WhileShown>
  );
  const systemView = compactLayout ? (
    <Box style={{ display: 'flex', flex: 1, minHeight: 0, overflow: 'hidden' }}>
      {systemPanel}
    </Box>
  ) : (
    <ResizableLayout
      centerPanel={systemPanel}
      rightPanel={systemShown ? rightPanel : undefined}
      rightPanelLabel="Evidence details"
      defaultRightWidth={430}
      minRightWidth={340}
      maxRightWidth={720}
    />
  );

  const rulesPanel = (
    <WhileShown shown={rulesShown}>
      <RulesView
        rule={shownRule}
        onRuleChange={showRule}
        host={ruleHost}
        onHostChange={showRuleHost}
        visit={rulesVisit}
        mutedOnlyRequest={mutedRulesRequest}
        scoreRevision={mutedReasons.revision}
        selectedEventId={showDetailPanel ? selectedEvent?.event_id ?? null : null}
        onSelectEvent={selectEvent}
      />
    </WhileShown>
  );
  const rulesView = compactLayout ? (
    <Box style={{ display: 'flex', flex: 1, minHeight: 0, overflow: 'hidden' }}>
      {rulesPanel}
    </Box>
  ) : (
    <ResizableLayout
      centerPanel={rulesPanel}
      rightPanel={rulesShown ? rightPanel : undefined}
      rightPanelLabel="Evidence details"
      defaultRightWidth={430}
      minRightWidth={340}
      maxRightWidth={720}
    />
  );

  return (
    <MutedReasonsContext.Provider value={mutedReasonsControl}>
    <PageShell currentView={viewMode} {...shellProps}>
      {notice ? (
        <RoleAlert
          key={notice.id}
          role="status"
          variant="light"
          color="forensicYellow"
          icon={<IconInfoCircle size={16} />}
          m="xs"
          py="xs"
          withCloseButton
          closeButtonLabel="Dismiss notice"
          onClose={() => setNotice(null)}
        >
          {notice.message}
        </RoleAlert>
      ) : null}

      <EventInvestigationModal
        event={investigatedEvent}
        onClose={() => setInvestigatedEvent(null)}
        onStarted={() => {
          setInvestigatedEvent(null);
          navigate('agents');
        }}
      />

      <ViewRouter
        view={viewMode}
        timeline={timelineView}
        caseView={caseView}
        system={systemView}
        rules={rulesView}
        agents={(
          <AgentManagementPage
            onAnnotationsChanged={handleAgentAnnotationsChanged}
            onViewRunInCase={viewRunInCase}
          />
        )}
        operations={(
          <ServiceOperationsView
            meta={meta}
            mcpInfo={mcpInfo}
            observedHostCount={observedHostCount}
            onRefreshServiceState={refreshMCPInfo}
            onShowTimeline={showTimeline}
            tab={operationsTab}
            onTabChange={showOperationsTab}
          />
        )}
      />

      <Drawer
        opened={filtersDrawerShown}
        onClose={closeFiltersDrawer}
        // Its root stays mounted while it is closed. While it is open,
        // useKeyboard keeps only the shortcuts for its search box.
        data-filters-drawer={filtersDrawerShown || undefined}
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
        opened={compactLayout && detailsShown && Boolean(rightPanel)}
        onClose={closeDetailPanel}
      >
        {rightPanel}
      </CompactDetailDrawer>

      {detailsShown ? (
        <>
          {/* Text selection context menu */}
          <TextSelectionMenu
            onAddToExclusion={requestExclusion}
            onSearchFor={(text) => {
              requestHistoryEntry();
              applySearch(text);
              setViewMode('timeline');
            }}
          />

          {/* A pivot from the Case view shows its result in the Timeline. */}
          <EventContextMenu
            event={contextMenuState?.event || null}
            position={contextMenuState ? { x: contextMenuState.x, y: contextMenuState.y } : null}
            onClose={closeContextMenu}
            onShowRelatedLocation={(value) => {
              showRelatedByLocation(value);
              navigate('timeline');
            }}
            onShowRelatedTime={() => {
              if (contextMenuState) showRelatedByTime(contextMenuState.event);
              navigate('timeline');
            }}
            onShowRelatedElement={(value) => {
              showRelatedByElement(value);
              navigate('timeline');
            }}
            onToggleBookmark={(event) => void toggleEventBookmark(event)}
            onTag={focusTagOf}
            onExcludeEntity={excludeEntityOf}
            onExcludePath={excludePathOf}
          />
        </>
      ) : null}

      <ExclusionConfirmModal
        request={exclusionRequest}
        onCancel={() => setExclusionRequest(null)}
        onConfirm={confirmExclusion}
      />
    </PageShell>
    </MutedReasonsContext.Provider>
  );
}

export default App;
