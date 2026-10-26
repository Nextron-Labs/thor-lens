import { useState, useEffect, useCallback, useRef } from 'react';
import * as api from '../api/client';
import type {
  ExclusionFilter,
} from '../api/types';
import { shallowEqual } from '../utils/shallowEqual';
import { liveMetaSignature, useCaseBootstrap } from './useCaseBootstrap';
import { useEventList } from './useEventList';
import { useFacetCounts } from './useFacetCounts';
import { useHistogramData } from './useHistogramData';
import { useTimelineFilters } from './useTimelineFilters';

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
  const {
    buckets,
    scoreBuckets,
    baselineBuckets,
    baselineScoreBuckets,
    histogramLoading,
    histogramLoadError,
    histogramRangeReady,
    loadHistogram,
  } = useHistogramData({ histogramRangeKey });
  const {
    events,
    hasMore,
    loading,
    loadingMore,
    eventLoadError,
    totalEvents,
    hiddenEventsCount,
    selectedEvent,
    eventDetail,
    eventDetailLoadError,
    showDetailPanel,
    setShowDetailPanel,
    loadMoreEvents,
    loadEventDetail,
    selectEvent,
    selectNext,
    selectPrev,
    loadEvents,
    reloadLoadedEvents,
    updateEvents,
    selectedEventRef,
    eventDetailAbortController,
  } = useEventList({ listFilter });
  const exclusionFilterKey = JSON.stringify(exclusionFilters);
  const liveMetaAbortController = useRef<AbortController | null>(null);
  const timelineShownRef = useRef(timelineActive);
  // The key each Timeline query last ran for (claimTimelineQuery).
  const ranTimelineQueries = useRef<Partial<Record<TimelineQueryName, string>>>({});
  // Counts the case data revisions that arrived while the Timeline was hidden.
  const [hiddenDataRevisions, setHiddenDataRevisions] = useState(0);
  // Counts the annotation changes made while the Timeline was hidden.
  const [hiddenAnnotationChanges, setHiddenAnnotationChanges] = useState(0);

  useEffect(() => () => {
    liveMetaAbortController.current?.abort();
    liveMetaAbortController.current = null;
    // The aborted queries have to run again if the hook mounts again (as
    // StrictMode does in development).
    ranTimelineQueries.current = {};
  }, []);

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
  }, [timelineActive, loadEventDetail, refreshTags, knownTagCountsRef, selectedEventRef, eventDetailAbortController]);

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
  }, [loadEventDetail, noteAnnotationsChanged, refreshTags, selectedEventRef]);

  const removeTagFromEvent = useCallback(async (eventId: string, tag: string) => {
    await api.removeTag(eventId, tag);
    noteAnnotationsChanged();
    if (selectedEventRef.current?.event_id === eventId) {
      await loadEventDetail(eventId);
    }
    await refreshTags();
  }, [loadEventDetail, noteAnnotationsChanged, refreshTags, selectedEventRef]);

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
  }, [loadEventDetail, noteAnnotationsChanged, updateEvents, selectedEventRef]);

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
    selectedEventRef,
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
