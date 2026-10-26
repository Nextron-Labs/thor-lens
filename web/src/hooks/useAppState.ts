import { useCallback } from 'react';
import * as api from '../api/client';
import type {
  ExclusionFilter,
} from '../api/types';
import { useCaseBootstrap } from './useCaseBootstrap';
import { useEventList } from './useEventList';
import { useFacetCounts } from './useFacetCounts';
import { useHistogramData } from './useHistogramData';
import { useLiveCaseRefresh } from './useLiveCaseRefresh';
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
  const {
    noteAnnotationsChanged,
    retryHistogram,
    retryFacetCounts,
    submitSearch,
    refreshData,
    timelineShownRef,
  } = useLiveCaseRefresh({
    timelineActive,
    metaRef,
    knownTagCountsRef,
    loadFilteredCounts,
    refreshTags,
    meta,
    setMeta,
    initialMetaSettled,
    exclusionFilters,
    liveDataRevisionRef,
    liveMetaSignatureRef,
    filters,
    debouncedSearch,
    setDebouncedSearch,
    sortModeSettled,
    histogramQuery,
    countsFilter,
    listFilter,
    loadHistogram,
    loadEvents,
    reloadLoadedEvents,
    loadEventDetail,
    selectedEvent,
    selectedEventRef,
    eventDetailAbortController,
  });
  // Tag operations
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
    timelineShownRef,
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
