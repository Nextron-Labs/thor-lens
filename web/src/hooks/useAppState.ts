import { useState, useEffect, useCallback, useRef } from 'react';
import * as api from '../api/client';
import type {
  EventSummary,
  EventDetail,
  TimeBucket,
  ScoreBucket,
  ExclusionFilter,
  EventsFilter,
  EventsResponse,
} from '../api/types';
import { isAbortError } from '../utils/abort';
import { shallowEqual } from '../utils/shallowEqual';
import { liveMetaSignature, useCaseBootstrap } from './useCaseBootstrap';
import { useFacetCounts } from './useFacetCounts';
import { usePagedList } from './usePagedList';
import { useTimelineFilters, type HistogramQuery } from './useTimelineFilters';

// The filter types and helpers the components import from here.
export {
  DEFAULT_FILTERS,
  calculateAutoBucketSize,
  calculateBucketSizeAvailability,
  estimateBucketCount,
} from './useTimelineFilters';
export type {
  BrushSelection,
  BucketSizeAvailability,
  BucketSizeOption,
  ConcreteBucketSize,
  EventSortMode,
  Filters,
  HistogramMode,
} from './useTimelineFilters';

const LIVE_CASE_REFRESH_INTERVAL_MS = 5_000;
const PAGE_SIZE = 100;
// The most events the server returns for one request.
const MAX_EVENTS_LIMIT = 2000;
// Requests limit events of the list filter from offset.
function fetchEventsPage(filter: EventsFilter, limit: number, offset: number, signal: AbortSignal) {
  return api.getEvents({ ...filter, limit, offset }, signal);
}

type TimelineQueryName = 'histogram' | 'list' | 'listAnnotations' | 'counts';

// Records that a Timeline query runs for key, and says whether it has to: it
// already ran for the same key when the Timeline is shown again and nothing
// it shows changed while it was hidden.
function claimTimelineQuery(
  ran: { current: Partial<Record<TimelineQueryName, string>> },
  query: TimelineQueryName,
  key: string,
): boolean {
  if (ran.current[query] === key) return false;
  ran.current[query] = key;
  return true;
}

export interface AppStateOptions {
  // The active case's directory name. It is known before /api/meta answers.
  caseName: string;
  // False while the Case, Agents or Operations view replaces the Timeline.
  timelineActive: boolean;
}

export function useAppState({ caseName, timelineActive }: AppStateOptions) {
  const {
    objectTypeCounts,
    objectTypeCountsReady,
    allTags,
    allTimeKinds,
    allTimeBases,
    allRecordKinds,
    hostnameCounts,
    scanStateCounts,
    facetCountsLoadError,
    loadFilteredCounts,
    refreshTags,
    metaRef,
    facetCountsAppliedRef,
    knownTagCountsRef,
    setAllTags,
    setHostnameCounts,
  } = useFacetCounts();
  const {
    meta,
    initialMetaSettled,
    bootstrapError,
    retryBootstrap,
    uiConfig,
    saveSettings,
    showSettings,
    setShowSettings,
    exclusionFilters,
    setExclusionFilters,
    setMeta,
    liveDataRevisionRef,
    liveMetaSignatureRef,
  } = useCaseBootstrap({
    metaRef,
    facetCountsAppliedRef,
    knownTagCountsRef,
    setAllTags,
    setHostnameCounts,
  });
  const {
    filters,
    setFilters,
    resetFilters,
    applySearch,
    sortMode,
    setSortMode,
    observationTimeAvailable,
    brushSelection,
    setBrushSelection,
    forceIncludeOutliers,
    setForceIncludeOutliers,
    histogramMode,
    setHistogramMode,
    bucketSize,
    bucketSizeOverride,
    bucketSizeAvailability,
    setBucketSizeOverride,
    setHistogramMaxBuckets,
    caseRangeMinDate,
    caseRangeMaxDate,
    histogramQuery,
    histogramRangeKey,
    countsFilter,
    listFilter,
    sortModeSettled,
    debouncedSearch,
    setDebouncedSearch,
  } = useTimelineFilters({ caseName, meta, initialMetaSettled, uiConfig });
  const [buckets, setBuckets] = useState<TimeBucket[]>([]);
  const [scoreBuckets, setScoreBuckets] = useState<ScoreBucket[]>([]);
  const [baselineBuckets, setBaselineBuckets] = useState<TimeBucket[]>([]);
  const [baselineScoreBuckets, setBaselineScoreBuckets] = useState<ScoreBucket[]>([]);
  const {
    items: events,
    hasMore,
    // No list has loaded yet: show the loader, not an empty result, until the
    // first query (which can wait for metadata, see sortModeSettled) answers.
    loading,
    loadingMore,
    error: eventLoadError,
    load: loadEventList,
    reload: reloadEventList,
    loadMore: loadMoreEventList,
    updateItems: updateEvents,
  } = usePagedList<EventsFilter, EventSummary, EventsResponse>({
    fetchPage: fetchEventsPage,
    pageSize: PAGE_SIZE,
    maxLimit: MAX_EVENTS_LIMIT,
  });
  const [totalEvents, setTotalEvents] = useState<number | null>(null);
  const [selectedEvent, setSelectedEvent] = useState<EventSummary | null>(null);
  const [eventDetail, setEventDetail] = useState<EventDetail | null>(null);
  const [eventDetailLoadError, setEventDetailLoadError] = useState<string | null>(null);
  const [hiddenEventsCount, setHiddenEventsCount] = useState(0);
  const [histogramLoadError, setHistogramLoadError] = useState<string | null>(null);
  const [loadedHistogramRangeKey, setLoadedHistogramRangeKey] = useState<string | null>(null);
  // The first histogram waits for the case load, which sizes its bars.
  const [histogramLoading, setHistogramLoading] = useState(true);
  const [showDetailPanel, setShowDetailPanel] = useState(false);
  const exclusionFilterKey = JSON.stringify(exclusionFilters);
  const eventDetailRequestId = useRef(0);
  const selectedEventRef = useRef<EventSummary | null>(null);
  const histogramAbortController = useRef<AbortController | null>(null);
  const liveMetaAbortController = useRef<AbortController | null>(null);
  const eventDetailAbortController = useRef<AbortController | null>(null);
  const timelineShownRef = useRef(timelineActive);
  // The key each Timeline query last ran for (claimTimelineQuery).
  const ranTimelineQueries = useRef<Partial<Record<TimelineQueryName, string>>>({});
  // Counts the case data revisions that arrived while the Timeline was hidden.
  const [hiddenDataRevisions, setHiddenDataRevisions] = useState(0);
  // Counts the annotation changes made while the Timeline was hidden.
  const [hiddenAnnotationChanges, setHiddenAnnotationChanges] = useState(0);

  useEffect(() => () => {
    histogramAbortController.current?.abort();
    liveMetaAbortController.current?.abort();
    eventDetailAbortController.current?.abort();
    histogramAbortController.current = null;
    liveMetaAbortController.current = null;
    eventDetailAbortController.current = null;
    // The aborted queries have to run again if the hook mounts again (as
    // StrictMode does in development).
    ranTimelineQueries.current = {};
  }, []);

  const clearSelection = useCallback(() => {
    selectedEventRef.current = null;
    eventDetailRequestId.current += 1;
    eventDetailAbortController.current?.abort();
    eventDetailAbortController.current = null;
    setSelectedEvent(null);
    setEventDetail(null);
    setEventDetailLoadError(null);
    setShowDetailPanel(false);
  }, []);

  const histogramRangeReady = loadedHistogramRangeKey === histogramRangeKey;

  // Loads the histogram of the query's mode, with the unfiltered baseline while
  // filters are active. preserveExisting keeps the current bars on screen until
  // the new ones arrive (live refresh).
  const loadHistogram = useCallback((query: HistogramQuery, preserveExisting = false) => {
    const load = async <T>(source: {
      fetch: (filter: EventsFilter, bucket: string, minDate: string, signal: AbortSignal) => Promise<T[]>;
      setData: (data: T[]) => void;
      setBaseline: (data: T[]) => void;
      failureLog: string;
      // Shown when the failure carries no message.
      failure: string;
    }) => {
      histogramAbortController.current?.abort();
      const controller = new AbortController();
      histogramAbortController.current = controller;
      setHistogramLoading(true);
      setHistogramLoadError(null);
      if (!preserveExisting) {
        source.setData([]);
        source.setBaseline([]);
      }
      try {
        const [data, baseline] = await Promise.all([
          source.fetch(query.filter, query.bucketSize, query.minDate, controller.signal),
          query.baseline
            ? source.fetch(query.baseline, query.bucketSize, query.minDate, controller.signal)
            : Promise.resolve([]),
        ]);
        if (controller.signal.aborted) return;
        source.setData(data || []);
        source.setBaseline(baseline || []);
        setLoadedHistogramRangeKey(query.rangeKey);
      } catch (err) {
        if (isAbortError(err)) return;
        if (histogramAbortController.current !== controller) return;
        console.error(source.failureLog, err);
        if (!preserveExisting) {
          source.setData([]);
          source.setBaseline([]);
          setLoadedHistogramRangeKey(null);
        }
        setHistogramLoadError(err instanceof Error ? err.message : source.failure);
      } finally {
        if (histogramAbortController.current === controller) {
          setHistogramLoading(false);
        }
      }
    };
    return query.mode === 'count'
      ? load({
          fetch: api.getBucketsByType,
          setData: setBuckets,
          setBaseline: setBaselineBuckets,
          failureLog: 'Failed to load buckets:',
          failure: 'Timeline counts could not be loaded.',
        })
      : load({
          fetch: api.getBucketsByScore,
          setData: setScoreBuckets,
          setBaseline: setBaselineScoreBuckets,
          failureLog: 'Failed to load score buckets:',
          failure: 'Timeline scores could not be loaded.',
        });
  }, []);

  // Load events (initial load) - uses brushSelection if set
  const loadEvents = useCallback(async (filter: EventsFilter) => {
    const selectedEventForFilter = selectedEventRef.current;
    const selectedEventId = selectedEventForFilter?.event_id;
    await loadEventList({
      ...filter,
      selectedEventId,
      selectedEventTs: selectedEventForFilter?.ts,
    }, {
      fallbackError: 'Failed to load events',
      onAnswer: (data, rows) => {
        if (selectedEventId) {
          const refreshedSelection = rows.find((event) => event.event_id === selectedEventId);
          if (refreshedSelection && selectedEventRef.current?.event_id === selectedEventId) {
            selectedEventRef.current = refreshedSelection;
            setSelectedEvent(refreshedSelection);
          }
        }
        setTotalEvents(typeof data.total === 'number' ? data.total : null);
        setHiddenEventsCount(data.hidden_by_time_range || 0);
        if (
          selectedEventId &&
          data.selected_event_matches === false &&
          selectedEventRef.current?.event_id === selectedEventId
        ) {
          clearSelection();
        }
      },
      onError: (err) => {
        console.error('Failed to load events:', err);
        setTotalEvents(null);
        setHiddenEventsCount(0);
      },
    });
  }, [clearSelection, loadEventList]);

  // Reloads the rows the list has loaded, at their offsets, for their current
  // annotations. The list keeps its length, so the table keeps its scroll
  // position. On a failure the rows stay; Refresh loads them again.
  const reloadLoadedEvents = useCallback(async (filter: EventsFilter) => {
    await reloadEventList(filter, {
      fallbackError: 'Failed to reload events',
      onAnswer: (data, rows) => {
        const refreshedSelection = rows.find((row) => row.event_id === selectedEventRef.current?.event_id);
        if (refreshedSelection) {
          selectedEventRef.current = refreshedSelection;
          setSelectedEvent(refreshedSelection);
        }
        setTotalEvents(typeof data.total === 'number' ? data.total : null);
        setHiddenEventsCount(data.hidden_by_time_range || 0);
      },
      onError: (err) => console.error('Failed to reload events:', err),
    });
  }, [reloadEventList]);

  // Load more events (infinite scroll) - uses brushSelection if set
  const loadMoreEvents = useCallback(async () => {
    await loadMoreEventList(listFilter, {
      fallbackError: 'Failed to load more events',
      onError: (err) => console.error('Failed to load more events:', err),
    });
  }, [listFilter, loadMoreEventList]);

  // Load event detail
  const loadEventDetail = useCallback(async (eventId: string) => {
    const requestId = eventDetailRequestId.current + 1;
    eventDetailRequestId.current = requestId;
    // A newer load (j/k key repeat, a live refresh) supersedes this one.
    eventDetailAbortController.current?.abort();
    const controller = new AbortController();
    eventDetailAbortController.current = controller;
    setEventDetailLoadError(null);
    try {
      const data = await api.getEventDetail(eventId, controller.signal);
      if (requestId === eventDetailRequestId.current) {
        setEventDetail(data);
      }
    } catch (err) {
      if (isAbortError(err)) return;
      console.error('Failed to load event detail:', err);
      if (requestId === eventDetailRequestId.current) {
        setEventDetail(null);
        setEventDetailLoadError(
          err instanceof Error ? err.message : 'Evidence details could not be loaded.',
        );
      }
    } finally {
      if (eventDetailAbortController.current === controller) {
        eventDetailAbortController.current = null;
      }
    }
  }, []);

  // Select an event
  const selectEvent = useCallback((event: EventSummary) => {
    selectedEventRef.current = event;
    setSelectedEvent(event);
    // Keep the current detail pane mounted until the next event is ready so
    // keyboard navigation does not repeatedly collapse and expand the layout.
    void loadEventDetail(event.event_id);
    setShowDetailPanel(true); // Auto-show detail pane when selecting an event
  }, [loadEventDetail]);

  // Navigate events
  const selectNext = useCallback(() => {
    const idx = events.findIndex(e => e.event_id === selectedEventRef.current?.event_id);
    if (idx < events.length - 1) {
      selectEvent(events[idx + 1]);
    }
  }, [events, selectEvent]);

  const selectPrev = useCallback(() => {
    const idx = events.findIndex(e => e.event_id === selectedEventRef.current?.event_id);
    if (idx > 0) {
      selectEvent(events[idx - 1]);
    }
  }, [events, selectEvent]);

  // The Timeline queries run only while the Timeline is shown, whenever their
  // request changes. Showing it again runs a query only if its request or the
  // case data changed while it was hidden: otherwise it keeps its loaded pages
  // and scroll position. Annotations changed meanwhile reload the loaded rows
  // in place, and the counts and the histogram only when an annotation filter
  // makes them depend on annotations. Only load the visible histogram mode.
  // The other mode is fetched when the user switches to it, avoiding a second
  // full aggregation on every range change. Saved exclusions apply on the
  // server: a change reloads the same requests.
  const timelineDataKey = `${exclusionFilterKey}|${hiddenDataRevisions}`;
  const annotationFiltered = filters.selectedTags.length > 0
    || filters.bookmarkedBy.length > 0
    || filters.taggedBy.length > 0
    || filters.commentedBy.length > 0;
  const aggregateDataKey = `${timelineDataKey}|${annotationFiltered ? hiddenAnnotationChanges : 0}`;
  // The histogram waits for the case load: the case's evidence range sizes
  // its bars, and the window size would be loaded only to be replaced. The
  // wait comes before the claim, so the first histogram after the case load
  // still runs.
  useEffect(() => {
    if (!timelineActive || !initialMetaSettled) return;
    if (!claimTimelineQuery(ranTimelineQueries, 'histogram', JSON.stringify([histogramQuery, aggregateDataKey]))) return;
    void loadHistogram(histogramQuery);
  }, [histogramQuery, aggregateDataKey, timelineActive, initialMetaSettled, loadHistogram]);

  useEffect(() => {
    if (!timelineActive || !sortModeSettled) return;
    const queryChanged = claimTimelineQuery(ranTimelineQueries, 'list', JSON.stringify([listFilter, timelineDataKey]));
    const annotationsChanged = claimTimelineQuery(ranTimelineQueries, 'listAnnotations', String(hiddenAnnotationChanges));
    if (queryChanged) {
      void loadEvents(listFilter);
    } else if (annotationsChanged) {
      void reloadLoadedEvents(listFilter);
    }
  }, [listFilter, timelineDataKey, hiddenAnnotationChanges, timelineActive, sortModeSettled, loadEvents, reloadLoadedEvents]);

  useEffect(() => {
    if (!timelineActive) return;
    if (!claimTimelineQuery(ranTimelineQueries, 'counts', JSON.stringify([countsFilter, aggregateDataKey]))) return;
    void loadFilteredCounts(countsFilter);
  }, [countsFilter, aggregateDataKey, timelineActive, loadFilteredCounts]);

  const retryHistogram = useCallback(async () => {
    await loadHistogram(histogramQuery);
  }, [histogramQuery, loadHistogram]);

  const retryFacetCounts = useCallback(async () => {
    await loadFilteredCounts(countsFilter);
  }, [countsFilter, loadFilteredCounts]);

  // Tag operations
  // Annotations changed, here or in another view. A hidden Timeline reloads
  // what shows them when it is shown again (see the query effects).
  const noteAnnotationsChanged = useCallback(() => {
    if (!timelineShownRef.current) setHiddenAnnotationChanges((count) => count + 1);
  }, []);

  // The other views can change annotations. When the Timeline is shown again,
  // reload the tag facet and the selected event (unless that event is already
  // loading because a pivot just selected it). Tag counts that changed without
  // a change noted here come from outside this page, such as an MCP client or
  // an agent run: they reload the rows too.
  useEffect(() => {
    const wasShown = timelineShownRef.current;
    timelineShownRef.current = timelineActive;
    if (!timelineActive || wasShown) return;
    const knownTagCounts = knownTagCountsRef.current;
    void refreshTags().then(() => {
      if (!shallowEqual(knownTagCounts, knownTagCountsRef.current)) {
        setHiddenAnnotationChanges((count) => count + 1);
      }
    });
    const selected = selectedEventRef.current;
    if (selected && !eventDetailAbortController.current) {
      void loadEventDetail(selected.event_id);
    }
  }, [timelineActive, loadEventDetail, refreshTags, knownTagCountsRef]);

  // Resolves to whether the tag was added; false when the event already had it.
  const addTagToEvent = useCallback(async (eventId: string, tag: string): Promise<boolean> => {
    const normalizedTag = tag.trim();
    if (!normalizedTag) return false;
    const created = await api.addTag(eventId, normalizedTag);
    if (created) noteAnnotationsChanged();
    if (selectedEventRef.current?.event_id === eventId) {
      await loadEventDetail(eventId);
    }
    await refreshTags();
    return created;
  }, [loadEventDetail, noteAnnotationsChanged, refreshTags]);

  const removeTagFromEvent = useCallback(async (eventId: string, tag: string) => {
    await api.removeTag(eventId, tag);
    noteAnnotationsChanged();
    if (selectedEventRef.current?.event_id === eventId) {
      await loadEventDetail(eventId);
    }
    await refreshTags();
  }, [loadEventDetail, noteAnnotationsChanged, refreshTags]);

  const clearAllTags = useCallback(async () => {
    const hadTagFilter = filters.selectedTags.length > 0 || filters.taggedBy.length > 0;
    await api.clearAllTags();
    noteAnnotationsChanged();
    // The server removes human-owned tags only. Agent tags and a protected
    // case-disposition tag can remain, so reload the authoritative facet.
    await refreshTags();
    setFilters((prev) => ({
      ...prev,
      selectedTags: [],
      taggedBy: [],
    }));
    if (selectedEvent) {
      await loadEventDetail(selectedEvent.event_id);
    }
    // Dropping an active tag filter changes listFilter, so the effect reloads
    // the list with the new filters. This closure still holds the old ones:
    // loading them then would abort that reload and refetch with the tag
    // filter. Without a tag filter nothing else reloads the rows' tags, except
    // that a hidden Timeline reloads them when it is shown.
    if (!hadTagFilter && timelineShownRef.current) {
      loadEvents(listFilter);
    }
  }, [
    filters.selectedTags,
    filters.taggedBy,
    selectedEvent,
    loadEventDetail,
    loadEvents,
    listFilter,
    noteAnnotationsChanged,
    refreshTags,
    setFilters,
  ]);

  // Exclusion filter operations
  // Resolves to the filter this call created, or undefined when the pattern was
  // already saved: that filter is not this call's to undo.
  const addExclusionFilter = useCallback(async (
    pattern: string,
    filterType: 'entity' | 'path' = 'entity',
  ): Promise<ExclusionFilter | undefined> => {
    const normalizedPattern = pattern.trim();
    if (!normalizedPattern) return;
    const added = await api.addExclusionFilter(normalizedPattern, filterType);
    const updatedFilters = await api.getExclusionFilters();
    setExclusionFilters(updatedFilters || []);
    // The exclusion key refreshes events, histogram data, and facet counts together.
    return added.created ? updatedFilters.find((filter) => filter.id === added.id) : undefined;
  }, [setExclusionFilters]);

  const removeExclusionFilter = useCallback(async (id: number): Promise<ExclusionFilter | undefined> => {
    const removedFilter = exclusionFilters.find((filter) => filter.id === id);
    await api.removeExclusionFilter(id);
    const updatedFilters = await api.getExclusionFilters();
    setExclusionFilters(updatedFilters || []);
    return removedFilter;
  }, [exclusionFilters, setExclusionFilters]);

  // Bookmark operations
  const setHumanBookmark = useCallback(async (eventId: string, bookmarked: boolean) => {
    if (bookmarked) {
      await api.setBookmark(eventId);
    } else {
      await api.deleteBookmark(eventId);
    }
    noteAnnotationsChanged();
    updateEvents((previousEvents) => previousEvents.map((event) => {
      if (event.event_id !== eventId) return event;
      const currentCategories = event.bookmark_categories || [];
      const bookmarkCategories = bookmarked
        ? [...new Set([...currentCategories, 'human' as const])]
        : currentCategories.filter((category) => category !== 'human');
      return {
        ...event,
        bookmarked: bookmarkCategories.length > 0,
        bookmark_categories: bookmarkCategories,
      };
    }));
    if (selectedEventRef.current?.event_id === eventId) {
      await loadEventDetail(eventId);
    }
  }, [loadEventDetail, noteAnnotationsChanged, updateEvents]);

  const toggleBookmark = useCallback(async () => {
    if (!selectedEvent) return;
    const detailMatchesSelection = eventDetail?.event_id === selectedEvent.event_id;
    const currentCategories = detailMatchesSelection
      ? eventDetail.bookmark_categories || []
      : selectedEvent.bookmark_categories || [];
    const previousState = currentCategories.includes('human');
    await setHumanBookmark(selectedEvent.event_id, !previousState);
    return {
      eventId: selectedEvent.event_id,
      previousState,
      nextState: !previousState,
    };
  }, [selectedEvent, eventDetail, setHumanBookmark]);

  // Enter in the search box applies the typed text without waiting. With
  // nothing pending it reruns the event query, as before.
  const submitSearch = useCallback(() => {
    if (filters.search !== debouncedSearch) {
      setDebouncedSearch(filters.search);
      return;
    }
    void loadEvents(listFilter);
  }, [debouncedSearch, filters.search, loadEvents, listFilter, setDebouncedSearch]);

  const refreshData = useCallback(async () => {
    const tasks: Promise<unknown>[] = [
      loadEvents(listFilter),
      loadFilteredCounts(countsFilter),
      loadHistogram(histogramQuery),
      refreshTags(),
    ];
    if (selectedEvent) {
      tasks.push(loadEventDetail(selectedEvent.event_id));
    }
    await Promise.all(tasks);
  }, [
    listFilter,
    countsFilter,
    histogramQuery,
    loadEvents,
    loadFilteredCounts,
    loadHistogram,
    refreshTags,
    selectedEvent,
    loadEventDetail,
  ]);

  const refreshLiveCaseData = useCallback(async () => {
    const tasks: Promise<unknown>[] = [];
    // A hidden Timeline reloads when it is shown again. The selected event
    // stays current: the Case view shows it in its detail pane.
    if (timelineActive) {
      tasks.push(loadEvents(listFilter), loadFilteredCounts(countsFilter));
      tasks.push(loadHistogram(histogramQuery, true));
    } else {
      setHiddenDataRevisions((count) => count + 1);
    }
    if (selectedEventRef.current) {
      tasks.push(loadEventDetail(selectedEventRef.current.event_id));
    }
    await Promise.all(tasks);
  }, [
    listFilter,
    countsFilter,
    histogramQuery,
    loadEventDetail,
    loadEvents,
    loadFilteredCounts,
    loadHistogram,
    timelineActive,
  ]);

  useEffect(() => {
    const lifecycle = meta?.ingestion?.lifecycle;
    if (!meta?.ingestion?.network_received || (lifecycle !== 'open' && lifecycle !== 'finalizing')) {
      return undefined;
    }

    let stopped = false;
    let timer: number | null = null;
    const schedule = (delay: number) => {
      if (stopped || document.hidden) return;
      timer = window.setTimeout(() => void poll(), delay);
    };
    const poll = async () => {
      if (stopped || document.hidden) return;
      const controller = new AbortController();
      liveMetaAbortController.current?.abort();
      liveMetaAbortController.current = controller;
      try {
        const nextMeta = await api.getMeta(controller.signal);
        if (stopped || controller.signal.aborted) return;
        const nextRevision = nextMeta.ingestion?.data_revision ?? nextMeta.data_version;
        const revisionChanged = nextRevision !== undefined
          && nextRevision !== liveDataRevisionRef.current;
        liveDataRevisionRef.current = nextRevision;
        const nextSignature = liveMetaSignature(nextMeta);
        if (nextSignature !== liveMetaSignatureRef.current) {
          liveMetaSignatureRef.current = nextSignature;
          metaRef.current = nextMeta;
          setMeta(nextMeta);
        }
        if (revisionChanged) {
          await refreshLiveCaseData();
        }
        const nextLifecycle = nextMeta.ingestion?.lifecycle;
        if (nextLifecycle === 'open' || nextLifecycle === 'finalizing') {
          schedule(LIVE_CASE_REFRESH_INTERVAL_MS);
        }
      } catch (error) {
        if (stopped || (error instanceof DOMException && error.name === 'AbortError')) return;
        console.warn('Failed to refresh live case metadata:', error);
        schedule(5_000);
      }
    };
    const handleVisibilityChange = () => {
      if (document.hidden) {
        if (timer !== null) window.clearTimeout(timer);
        liveMetaAbortController.current?.abort();
        return;
      }
      schedule(0);
    };

    document.addEventListener('visibilitychange', handleVisibilityChange);
    schedule(LIVE_CASE_REFRESH_INTERVAL_MS);
    return () => {
      stopped = true;
      if (timer !== null) window.clearTimeout(timer);
      liveMetaAbortController.current?.abort();
      document.removeEventListener('visibilitychange', handleVisibilityChange);
    };
  }, [
    meta?.case_name,
    meta?.ingestion?.lifecycle,
    meta?.ingestion?.network_received,
    refreshLiveCaseData,
    metaRef,
    liveDataRevisionRef,
    liveMetaSignatureRef,
    setMeta,
  ]);

  return {
    // Data
    meta,
    bootstrapError,
    retryBootstrap,
    uiConfig,
    buckets,
    scoreBuckets,
    baselineBuckets,
    baselineScoreBuckets,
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
    bucketSize,
    bucketSizeOverride,
    bucketSizeAvailability,
    setBucketSizeOverride,
    setHistogramMaxBuckets,
    histogramMode,
    setHistogramMode,
    
    // UI state
    loading,
    histogramLoading,
    loadingMore,
    hasMore,
    showSettings,
    setShowSettings,
    showDetailPanel,
    setShowDetailPanel,
    
    // Filters
    filters,
    setFilters,
    resetFilters,
    applySearch,
    submitSearch,
    sortMode,
    setSortMode,
    observationTimeAvailable,
    
    // Brush selection
    brushSelection,
    setBrushSelection,

    // Outlier handling
    forceIncludeOutliers,
    setForceIncludeOutliers,
    
    // Exclusion filters
    exclusionFilters,
    addExclusionFilter,
    removeExclusionFilter,
    
    // Actions
    selectEvent,
    selectNext,
    selectPrev,
    refreshTags,
    refreshData,
    retryHistogram,
    retryFacetCounts,
    loadMoreEvents,
    loadEventDetail,
    noteAnnotationsChanged,
    saveSettings,
    addTagToEvent,
    removeTagFromEvent,
    clearAllTags,
    toggleBookmark,
    setHumanBookmark,
  };
}
