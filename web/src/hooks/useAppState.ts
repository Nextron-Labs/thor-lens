import { useAnnotationActions } from './useAnnotationActions';
import { useCaseBootstrap } from './useCaseBootstrap';
import { useEventList } from './useEventList';
import { useFacetCounts } from './useFacetCounts';
import { useHistogramData } from './useHistogramData';
import { useLatestEvidence } from './useLatestEvidence';
import { useLiveCaseRefresh } from './useLiveCaseRefresh';
import { useTimelineFilters, type AddressedFilters } from './useTimelineFilters';

// The filter types and helpers the components import from here.
export {
  DEFAULT_FILTERS,
  DEFAULT_SORT_MODE,
  calculateAutoBucketSize,
  calculateBucketSizeAvailability,
  estimateBucketCount,
} from './useTimelineFilters';
export type {
  AddressedFilters,
  BrushSelection,
  BucketSizeAvailability,
  BucketSizeOption,
  ConcreteBucketSize,
  EventSortMode,
  Filters,
  HistogramFit,
  HistogramMode,
  TimelineView,
} from './useTimelineFilters';

export interface AppStateOptions {
  // Counts the changes of the case's muted rules, which change its scores.
  scoreRevision?: number;
  // The active case's directory name. It is known before /api/meta answers.
  caseName: string;
  // False while the Case, Agents or Operations view replaces the Timeline.
  timelineActive: boolean;
  // The filters the Timeline opens with (a reload or a link).
  initialFilters?: AddressedFilters;
}

// The Timeline's state, which App reads, composed of one hook per concern.
// Each hook reads what the hooks before it return. The facet counts come
// first because the case load fills them. React runs the effects in this
// order, so the case load's requests go out before the Timeline's queries.
export function useAppState({ caseName, timelineActive, initialFilters, scoreRevision = 0 }: AppStateOptions) {
  const {
    objectTypeCounts,
    objectTypeCountsReady,
    allTags,
    tagOrigins,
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
    setTagOrigins,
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
    reloadExclusionFilters,
    noteExclusionFiltersVersion,
    setExclusionFilters,
    setMeta,
    liveDataRevisionRef,
    liveMetaSignatureRef,
  } = useCaseBootstrap({
    metaRef,
    facetCountsAppliedRef,
    knownTagCountsRef,
    setAllTags,
    setTagOrigins,
    setHostnameCounts,
  });
  const {
    filters,
    setFilters,
    resetFilters,
    applySearch,
    removeFilter,
    sortMode,
    chosenSortMode,
    setSortMode,
    observationTimeAvailable,
    brushSelection,
    setBrushSelection,
    forceIncludeOutliers,
    setForceIncludeOutliers,
    histogramFit,
    histogramFitOffered,
    histogramFitEnabled,
    setHistogramFitEnabled,
    setFoundHistogramFit,
    histogramMode,
    setHistogramMode,
    bucketSize,
    bucketSizeOverride,
    bucketSizeAvailability,
    setBucketSizeOverride,
    setHistogramMaxBuckets,
    caseRangeMinDate,
    caseRangeMaxDate,
    configuredMinDate,
    configuredMaxDate,
    histogramQuery,
    histogramRangeKey,
    countsFilter,
    listFilter,
    sortModeSettled,
    debouncedSearch,
    setDebouncedSearch,
    timelineView,
    showTimelineView,
    showAddressedFilters,
  } = useTimelineFilters({ caseName, initialFilters, meta, initialMetaSettled, uiConfig, exclusionFilters });
  const {
    buckets,
    scoreBuckets,
    baselineBuckets,
    baselineScoreBuckets,
    histogramLoading,
    histogramLoadError,
    histogramRangeReady,
    loadHistogram,
  } = useHistogramData({ histogramRangeKey, onHistogramFit: setFoundHistogramFit });
  const {
    events,
    hasMore,
    hasEarlierEvents,
    loading,
    loadingMore,
    loadingEarlier,
    eventLoadError,
    totalEvents,
    hiddenEventsCount,
    selectedEvent,
    eventDetail,
    eventDetailLoadError,
    showDetailPanel,
    setShowDetailPanel,
    loadMoreEvents,
    loadEarlierEvents,
    loadEventDetail,
    showEventDetail,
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
    scoreRevision,
    metaRef,
    knownTagCountsRef,
    loadFilteredCounts,
    refreshTags,
    meta,
    setMeta,
    initialMetaSettled,
    exclusionFilters,
    reloadExclusionFilters,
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
  const {
    addTagToEvent,
    removeTagFromEvent,
    clearAllTags,
    mergeTags,
    undoTagMerge,
    addExclusionFilter,
    removeExclusionFilter,
    setHumanBookmark,
    setEventCommentCount,
    toggleBookmark,
  } = useAnnotationActions({
    refreshTags,
    exclusionFilters,
    setExclusionFilters,
    filters,
    setFilters,
    listFilter,
    selectedEvent,
    eventDetail,
    loadEventDetail,
    loadEvents,
    updateEvents,
    noteAnnotationsChanged,
    timelineShownRef,
  });

  const latestEvidence = useLatestEvidence({
    active: timelineActive,
    minDate: configuredMinDate,
    maxDate: configuredMaxDate,
    dataKey: meta
      ? `${meta.timeline_rows}|${meta.ingestion?.data_revision ?? meta.data_version ?? ''}`
      : null,
  });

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
    loadingEarlier,
    hasMore,
    hasEarlierEvents,
    showSettings,
    setShowSettings,
    showDetailPanel,
    setShowDetailPanel,
    
    // Filters
    filters,
    setFilters,
    resetFilters,
    applySearch,
    removeFilter,
    submitSearch,
    sortMode,
    chosenSortMode,
    setSortMode,
    observationTimeAvailable,
    timelineView,
    showTimelineView,
    showAddressedFilters,
    // The search text the queries use, which the address holds.
    debouncedSearch,

    // Brush selection
    brushSelection,
    setBrushSelection,

    // Outlier handling
    forceIncludeOutliers,
    setForceIncludeOutliers,

    // The axis the histogram fits to its result
    histogramFit,
    histogramFitOffered,
    histogramFitEnabled,
    setHistogramFitEnabled,
    configuredMinDate,
    configuredMaxDate,
    
    // Exclusion filters
    exclusionFilters,
    addExclusionFilter,
    removeExclusionFilter,
    noteExclusionFiltersVersion,
    
    // Actions
    selectEvent,
    selectNext,
    selectPrev,
    refreshTags,
    refreshData,
    retryHistogram,
    retryFacetCounts,
    loadMoreEvents,
    loadEarlierEvents,
    loadEventDetail,
    showEventDetail,
    noteAnnotationsChanged,
    saveSettings,
    addTagToEvent,
    removeTagFromEvent,
    clearAllTags,
    mergeTags,
    undoTagMerge,
    toggleBookmark,
    setHumanBookmark,
    setEventCommentCount,
  };
}
