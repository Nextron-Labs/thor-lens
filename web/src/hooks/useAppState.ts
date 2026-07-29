import { useState, useEffect, useCallback, useMemo, useRef } from 'react';
import * as api from '../api/client';
import type {
  CaseMeta,
  UIConfig,
  EventSummary,
  EventDetail,
  TimeBucket,
  ScoreBucket,
  ExclusionFilter,
  AnnotationCategory,
} from '../api/types';

export type BucketSizeOption = 'auto' | 'minute' | 'hour' | 'day' | 'week' | 'month';
export type HistogramMode = 'count' | 'score';

// Brush selection for histogram sub-filtering
export interface BrushSelection {
  from: string;
  to: string;
}

export interface Filters {
  from: string | null;
  to: string | null;
  search: string;
  selectedTypes: string[];
  objectTypeMode: 'include' | 'exclude';
  selectedTimeKinds: string[];
  timeKindMode: 'include' | 'exclude';
  selectedTags: string[];
  tagLogic: 'or' | 'and';
  bookmarkedBy: AnnotationCategory[];
  taggedBy: AnnotationCategory[];
  commentedBy: AnnotationCategory[];
  minScore: number;
  selectedHostnames: string[];
}

export interface AppState {
  // Data
  meta: CaseMeta | null;
  uiConfig: UIConfig;
  buckets: TimeBucket[];
  events: EventSummary[];
  selectedEvent: EventSummary | null;
  eventDetail: EventDetail | null;
  allTags: Record<string, number>;
  allTimeKinds: Record<string, number>;
  hiddenEventsCount: number;
  eventLoadError: string | null;
  
  // UI state
  loading: boolean;
  showSettings: boolean;
  showDetailPanel: boolean;
  
  // Filters
  filters: Filters;
}

const DEFAULT_CONFIG: UIConfig = {
  timeline_min_date: '2000-01-01T00:00:00Z',
  timeline_future_days: 7,
};

export const DEFAULT_FILTERS: Filters = {
  from: null,
  to: null,
  search: '',
  selectedTypes: [],
  objectTypeMode: 'include',
  selectedTimeKinds: [],
  timeKindMode: 'include',
  selectedTags: [],
  tagLogic: 'or',
  bookmarkedBy: [],
  taggedBy: [],
  commentedBy: [],
  minScore: 0,
  selectedHostnames: [],
};

const OUTLIER_MIN_DATE = '1970-01-01T00:00:00Z';

export function useAppState() {
  const [meta, setMeta] = useState<CaseMeta | null>(null);
  const [uiConfig, setUiConfig] = useState<UIConfig>(DEFAULT_CONFIG);
  const [buckets, setBuckets] = useState<TimeBucket[]>([]);
  const [scoreBuckets, setScoreBuckets] = useState<ScoreBucket[]>([]);
  const [histogramMode, setHistogramMode] = useState<HistogramMode>('count');
  const [events, setEvents] = useState<EventSummary[]>([]);
  const [selectedEvent, setSelectedEvent] = useState<EventSummary | null>(null);
  const [eventDetail, setEventDetail] = useState<EventDetail | null>(null);
  const [objectTypeCounts, setObjectTypeCounts] = useState<Record<string, number>>({});
  const [objectTypeCountsReady, setObjectTypeCountsReady] = useState(false);
  const [allTags, setAllTags] = useState<Record<string, number>>({});
  const [allTimeKinds, setAllTimeKinds] = useState<Record<string, number>>({});
  const [hiddenEventsCount, setHiddenEventsCount] = useState(0);
  const [eventLoadError, setEventLoadError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [hasMore, setHasMore] = useState(true);
  const [currentOffset, setCurrentOffset] = useState(0);
  const [showSettings, setShowSettings] = useState(false);
  const [showDetailPanel, setShowDetailPanel] = useState(false);
  const [filters, setFilters] = useState<Filters>(DEFAULT_FILTERS);
  const [bucketSizeOverride, setBucketSizeOverride] = useState<BucketSizeOption>('auto');
  const [brushSelection, setBrushSelectionState] = useState<BrushSelection | null>(null);
  const [forceIncludeOutliers, setForceIncludeOutliers] = useState(false);
  const [exclusionFilters, setExclusionFilters] = useState<ExclusionFilter[]>([]);
  const eventListRequestId = useRef(0);
  const eventDetailRequestId = useRef(0);
  const selectedEventRef = useRef<EventSummary | null>(null);

  const clearSelection = useCallback(() => {
    selectedEventRef.current = null;
    eventDetailRequestId.current += 1;
    setSelectedEvent(null);
    setEventDetail(null);
    setShowDetailPanel(false);
  }, []);

  const setBrushSelection = useCallback((selection: BrushSelection | null) => {
    setBrushSelectionState(selection);
    if (!selection) {
      setForceIncludeOutliers(false);
    }
  }, [setForceIncludeOutliers]);

  // Calculate bucket size based on date range (when auto)
  const autoBucketSize = useMemo(() => {
    if (!filters.from || !filters.to) return 'day';
    const from = new Date(filters.from);
    const to = new Date(filters.to);
    const durationMs = to.getTime() - from.getTime();
    const durationDays = durationMs / (1000 * 60 * 60 * 24);
    
    if (durationDays <= 1/24) return 'minute'; // 1 hour or less
    if (durationDays < 30) return 'hour';
    if (durationDays <= 90) return 'day';
    if (durationDays <= 365) return 'week';
    return 'month';
  }, [filters.from, filters.to]);

  // Effective bucket size (either auto-calculated or user override)
  const bucketSize = bucketSizeOverride === 'auto' ? autoBucketSize : bucketSizeOverride;

  // Calculate max date based on future days
  const maxDate = useMemo(() => {
    if (uiConfig.timeline_future_days < 0) return undefined;
    const d = new Date();
    d.setDate(d.getDate() + uiConfig.timeline_future_days);
    return d.toISOString().slice(0, 19);
  }, [uiConfig.timeline_future_days]);

  const includeOutliers = useMemo(() => {
    const hasSearch = filters.search.trim().length > 0;
    const hasTags = filters.selectedTags.length > 0;
    const hasPinned =
      filters.bookmarkedBy.length > 0 ||
      filters.taggedBy.length > 0 ||
      filters.commentedBy.length > 0;
    const hasUntimedFilter =
      filters.timeKindMode === 'include' && filters.selectedTimeKinds.includes('UNTIMED');
    return hasSearch || hasTags || hasPinned || hasUntimedFilter || forceIncludeOutliers;
  }, [
    filters.search,
    filters.selectedTags,
    filters.bookmarkedBy,
    filters.taggedBy,
    filters.commentedBy,
    filters.timeKindMode,
    filters.selectedTimeKinds,
    forceIncludeOutliers,
  ]);

  const effectiveMinDate = useMemo(() => {
    if (includeOutliers || !uiConfig.timeline_min_date) return undefined;
    return uiConfig.timeline_min_date;
  }, [includeOutliers, uiConfig.timeline_min_date]);

  const effectiveMaxDate = useMemo(() => {
    if (includeOutliers || uiConfig.timeline_future_days < 0) return undefined;
    return maxDate;
  }, [includeOutliers, uiConfig.timeline_future_days, maxDate]);

  const bucketMinDate = useMemo(() => {
    if (includeOutliers || !uiConfig.timeline_min_date) return OUTLIER_MIN_DATE;
    return uiConfig.timeline_min_date;
  }, [includeOutliers, uiConfig.timeline_min_date]);

  // Load initial data
  useEffect(() => {
    async function init() {
      try {
        const [metaData, configData, tagsData, exclusionsData] = await Promise.all([
          api.getMeta(),
          api.getConfig(),
          api.getAllTags(),
          api.getExclusionFilters(),
        ]);
        setMeta(metaData);
        setUiConfig(configData);
        setAllTags(tagsData || {});
        setExclusionFilters(exclusionsData || []);
      } catch (err) {
        console.error('Failed to load initial data:', err);
      }
    }
    init();
  }, []);

  // Load buckets
  const loadBuckets = useCallback(async () => {
    try {
      const data = await api.getBucketsByType(
        filters.from || undefined,
        filters.to || undefined,
        bucketSize,
        bucketMinDate
      );
      setBuckets(data || []);
    } catch (err) {
      console.error('Failed to load buckets:', err);
    }
  }, [filters.from, filters.to, bucketSize, bucketMinDate]);

  // Load score buckets
  const loadScoreBuckets = useCallback(async () => {
    try {
      const data = await api.getBucketsByScore(
        filters.from || undefined,
        filters.to || undefined,
        bucketSize,
        bucketMinDate
      );
      setScoreBuckets(data || []);
    } catch (err) {
      console.error('Failed to load score buckets:', err);
    }
  }, [filters.from, filters.to, bucketSize, bucketMinDate]);

  // Load filtered counts (uses brushSelection if set, otherwise main filters)
  const loadFilteredCounts = useCallback(async () => {
    // When brush selection is active, use it for filtering; otherwise use main filters
    const fromDate = brushSelection?.from || filters.from || undefined;
    const toDate = brushSelection?.to || filters.to || undefined;
    const includeUntimed = !fromDate && !toDate;
    
    try {
      const data = await api.getFilteredCounts({
			from: fromDate,
			to: toDate,
			minDate: effectiveMinDate,
			maxDate: effectiveMaxDate,
			includeUntimed,
			bookmarkedBy: filters.bookmarkedBy,
			taggedBy: filters.taggedBy,
			commentedBy: filters.commentedBy,
			timeKinds: filters.selectedTimeKinds.length > 0 ? filters.selectedTimeKinds : undefined,
			timeKindMode: filters.timeKindMode,
      });
      setObjectTypeCounts(data.object_types || {});
      setAllTimeKinds(data.time_kinds || {});
    } catch (err) {
      console.error('Failed to load filtered counts:', err);
    } finally {
      setObjectTypeCountsReady(true);
    }
	}, [
		filters.from,
		filters.to,
		filters.bookmarkedBy,
		filters.taggedBy,
		filters.commentedBy,
		filters.selectedTimeKinds,
		filters.timeKindMode,
		brushSelection,
		effectiveMinDate,
		effectiveMaxDate,
	]);

  const PAGE_SIZE = 100;

  // Load events (initial load) - uses brushSelection if set
  const loadEvents = useCallback(async () => {
    // When brush selection is active, use it for filtering; otherwise use main filters
    const fromDate = brushSelection?.from || filters.from || undefined;
    const toDate = brushSelection?.to || filters.to || undefined;
    const includeUntimed = !fromDate && !toDate;
    const selectedEventForFilter = selectedEventRef.current;
    const selectedEventId = selectedEventForFilter?.event_id;
    
    const requestId = eventListRequestId.current + 1;
    eventListRequestId.current = requestId;
    setLoading(true);
    setEventLoadError(null);
    setCurrentOffset(0);
    try {
      const data = await api.getEvents({
        from: fromDate,
        to: toDate,
        minDate: effectiveMinDate,
        maxDate: effectiveMaxDate,
        includeUntimed,
        objectTypes: filters.selectedTypes.length > 0 ? filters.selectedTypes : undefined,
        objectTypeMode: filters.objectTypeMode,
        timeKinds: filters.selectedTimeKinds.length > 0 ? filters.selectedTimeKinds : undefined,
        timeKindMode: filters.timeKindMode,
        search: filters.search || undefined,
        tags: filters.selectedTags.length > 0 ? filters.selectedTags : undefined,
        tagLogic: filters.tagLogic,
        bookmarkedBy: filters.bookmarkedBy,
        taggedBy: filters.taggedBy,
        commentedBy: filters.commentedBy,
        minScore: filters.minScore > 0 ? filters.minScore : undefined,
        hostnames: filters.selectedHostnames.length > 0 ? filters.selectedHostnames : undefined,
        selectedEventId,
        limit: PAGE_SIZE,
        offset: 0,
      });
      if (requestId !== eventListRequestId.current) return;
      const newEvents = data.events || [];
      const selectedEventIsCurrent =
        selectedEventForFilter &&
        selectedEventRef.current?.event_id === selectedEventId;
      const selectedEventNeedsPinning =
        selectedEventIsCurrent &&
        data.selected_event_matches === true &&
        !newEvents.some((event) => event.event_id === selectedEventId);
      setEvents(selectedEventNeedsPinning ? [selectedEventForFilter, ...newEvents] : newEvents);
      setHiddenEventsCount(data.hidden_by_time_range || 0);
      setHasMore(newEvents.length >= PAGE_SIZE);
      setCurrentOffset(newEvents.length);
      if (
        selectedEventId &&
        data.selected_event_matches === false &&
        selectedEventRef.current?.event_id === selectedEventId
      ) {
        clearSelection();
      }
    } catch (err) {
      if (requestId !== eventListRequestId.current) return;
      console.error('Failed to load events:', err);
      setEvents([]);
      setHiddenEventsCount(0);
      setHasMore(false);
      setEventLoadError(err instanceof Error ? err.message : 'Failed to load events');
    } finally {
      if (requestId === eventListRequestId.current) {
        setLoading(false);
      }
    }
  }, [filters, brushSelection, effectiveMinDate, effectiveMaxDate, clearSelection]);

  // Load more events (infinite scroll) - uses brushSelection if set
  const loadMoreEvents = useCallback(async () => {
    if (loadingMore || !hasMore) return;
    
    // When brush selection is active, use it for filtering; otherwise use main filters
    const fromDate = brushSelection?.from || filters.from || undefined;
    const toDate = brushSelection?.to || filters.to || undefined;
    const includeUntimed = !fromDate && !toDate;
    
    setLoadingMore(true);
    setEventLoadError(null);
    try {
      const data = await api.getEvents({
        from: fromDate,
        to: toDate,
        minDate: effectiveMinDate,
        maxDate: effectiveMaxDate,
        includeUntimed,
        objectTypes: filters.selectedTypes.length > 0 ? filters.selectedTypes : undefined,
        objectTypeMode: filters.objectTypeMode,
        timeKinds: filters.selectedTimeKinds.length > 0 ? filters.selectedTimeKinds : undefined,
        timeKindMode: filters.timeKindMode,
        search: filters.search || undefined,
        tags: filters.selectedTags.length > 0 ? filters.selectedTags : undefined,
        tagLogic: filters.tagLogic,
        bookmarkedBy: filters.bookmarkedBy,
        taggedBy: filters.taggedBy,
        commentedBy: filters.commentedBy,
        minScore: filters.minScore > 0 ? filters.minScore : undefined,
        hostnames: filters.selectedHostnames.length > 0 ? filters.selectedHostnames : undefined,
        limit: PAGE_SIZE,
        offset: currentOffset,
      });
      const newEvents = data.events || [];
      setEvents(prev => {
        const loadedEventIDs = new Set(prev.map((event) => event.event_id));
        const uniqueNewEvents = newEvents.filter((event) => !loadedEventIDs.has(event.event_id));
        return [...prev, ...uniqueNewEvents];
      });
      setHasMore(newEvents.length >= PAGE_SIZE);
      setCurrentOffset(prev => prev + newEvents.length);
    } catch (err) {
      console.error('Failed to load more events:', err);
      setEventLoadError(err instanceof Error ? err.message : 'Failed to load more events');
    } finally {
      setLoadingMore(false);
    }
  }, [filters, brushSelection, effectiveMinDate, effectiveMaxDate, currentOffset, loadingMore, hasMore]);

  // Load event detail
  const loadEventDetail = useCallback(async (eventId: string) => {
    const requestId = eventDetailRequestId.current + 1;
    eventDetailRequestId.current = requestId;
    try {
      const data = await api.getEventDetail(eventId);
      if (requestId === eventDetailRequestId.current) {
        setEventDetail(data);
      }
    } catch (err) {
      console.error('Failed to load event detail:', err);
      if (requestId === eventDetailRequestId.current) {
        setEventDetail(null);
      }
    }
  }, []);

  // Select an event
  const selectEvent = useCallback((event: EventSummary) => {
    selectedEventRef.current = event;
    setSelectedEvent(event);
    setEventDetail(null);
    void loadEventDetail(event.event_id);
    setShowDetailPanel(true); // Auto-show detail pane when selecting an event
  }, [loadEventDetail]);

  // Navigate events
  const selectNext = useCallback(() => {
    const idx = events.findIndex(e => e.event_id === selectedEvent?.event_id);
    if (idx < events.length - 1) {
      selectEvent(events[idx + 1]);
    }
  }, [events, selectedEvent, selectEvent]);

  const selectPrev = useCallback(() => {
    const idx = events.findIndex(e => e.event_id === selectedEvent?.event_id);
    if (idx > 0) {
      selectEvent(events[idx - 1]);
    }
  }, [events, selectedEvent, selectEvent]);

  // Save settings
  const saveSettings = useCallback(async (newConfig: UIConfig) => {
    await api.saveConfig(newConfig);
    setUiConfig(newConfig);
    setShowSettings(false);
  }, []);

  // Reload data when filters/config change
  // Using a stable dependency to prevent infinite loops
  // Buckets use main filters only (not affected by brush selection)
  const bucketFilterKey = JSON.stringify({
    from: filters.from,
    to: filters.to,
    bucketMinDate,
    bucketSize: bucketSize,
  });

  // Events and counts use brush selection when active
  const eventFilterKey = JSON.stringify({
    from: filters.from,
    to: filters.to,
    brushFrom: brushSelection?.from,
    brushTo: brushSelection?.to,
    search: filters.search,
    selectedTypes: filters.selectedTypes,
    objectTypeMode: filters.objectTypeMode,
    selectedTimeKinds: filters.selectedTimeKinds,
    timeKindMode: filters.timeKindMode,
    selectedTags: filters.selectedTags,
    tagLogic: filters.tagLogic,
    bookmarkedBy: filters.bookmarkedBy,
    taggedBy: filters.taggedBy,
    commentedBy: filters.commentedBy,
    minScore: filters.minScore,
    selectedHostnames: filters.selectedHostnames,
    includeOutliers,
    minDate: effectiveMinDate,
    maxDate: effectiveMaxDate,
  });

  // Load buckets when main filters change (not brush selection)
  useEffect(() => {
    loadBuckets();
    loadScoreBuckets();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [bucketFilterKey]);

  // Load events and counts when any filter (including brush) changes
  useEffect(() => {
    loadEvents();
    loadFilteredCounts();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [eventFilterKey]);

  // Tag operations
  const addTag = useCallback(async (tag: string) => {
    if (!selectedEvent || !tag.trim()) return;
    await api.addTag(selectedEvent.event_id, tag.trim());
    await loadEventDetail(selectedEvent.event_id);
    const tags = await api.getAllTags();
    setAllTags(tags || {});
  }, [selectedEvent, loadEventDetail]);

  const removeTag = useCallback(async (tag: string) => {
    if (!selectedEvent) return;
    await api.removeTag(selectedEvent.event_id, tag);
    await loadEventDetail(selectedEvent.event_id);
    const tags = await api.getAllTags();
    setAllTags(tags || {});
  }, [selectedEvent, loadEventDetail]);

  const clearAllTags = useCallback(async () => {
    await api.clearAllTags();
    setAllTags({});
    setFilters((prev) => ({
      ...prev,
      selectedTags: [],
      taggedBy: [],
    }));
    if (selectedEvent) {
      await loadEventDetail(selectedEvent.event_id);
    }
    loadEvents();
  }, [selectedEvent, loadEventDetail, loadEvents]);

  // Comment operations
  const addComment = useCallback(async (comment: string) => {
    if (!selectedEvent || !comment.trim()) return;
    await api.addComment(selectedEvent.event_id, comment.trim());
    await loadEventDetail(selectedEvent.event_id);
  }, [selectedEvent, loadEventDetail]);

  // Exclusion filter operations
  const addExclusionFilter = useCallback(async (pattern: string, filterType: 'entity' | 'path' = 'entity') => {
    if (!pattern.trim()) return;
    await api.addExclusionFilter(pattern.trim(), filterType);
    const filters = await api.getExclusionFilters();
    setExclusionFilters(filters || []);
    // Reload events to apply the new filter
    loadEvents();
  }, [loadEvents]);

  const removeExclusionFilter = useCallback(async (id: number) => {
    await api.removeExclusionFilter(id);
    const filters = await api.getExclusionFilters();
    setExclusionFilters(filters || []);
    // Reload events to apply the filter removal
    loadEvents();
  }, [loadEvents]);

  // Bookmark operations
  const toggleBookmark = useCallback(async () => {
    if (!selectedEvent) return;
    const currentCategories = eventDetail?.bookmark_categories || [];
    const newState = !currentCategories.includes('human');
    if (newState) {
      await api.setBookmark(selectedEvent.event_id);
    } else {
      await api.deleteBookmark(selectedEvent.event_id);
    }
    // Update local state
    const idx = events.findIndex(e => e.event_id === selectedEvent.event_id);
    if (idx >= 0) {
      const updated = [...events];
      const bookmarkCategories = newState
        ? [...new Set([...currentCategories, 'human' as const])]
        : currentCategories.filter((category) => category !== 'human');
      updated[idx] = {
        ...updated[idx],
        bookmarked: bookmarkCategories.length > 0,
        bookmark_categories: bookmarkCategories,
      };
      setEvents(updated);
    }
    await loadEventDetail(selectedEvent.event_id);
  }, [selectedEvent, eventDetail, events, loadEventDetail]);

  // Set date range from bucket click
  const resetDateRange = useCallback(() => {
    setFilters(f => ({ ...f, from: null, to: null }));
    setBrushSelection(null);
  }, [setBrushSelection]);

  // Clear brush selection
  const clearBrushSelection = useCallback(() => {
    setBrushSelection(null);
  }, [setBrushSelection]);

  const refreshData = useCallback(async () => {
    const tasks: Promise<unknown>[] = [
      loadEvents(),
      loadFilteredCounts(),
      api.getAllTags().then((tags) => setAllTags(tags || {})),
    ];
    if (selectedEvent) {
      tasks.push(loadEventDetail(selectedEvent.event_id));
    }
    await Promise.all(tasks);
  }, [loadEvents, loadFilteredCounts, selectedEvent, loadEventDetail]);

  return {
    // Data
    meta,
    uiConfig,
    buckets,
    scoreBuckets,
    events,
    selectedEvent,
    eventDetail,
    objectTypeCounts,
    objectTypeCountsReady,
    allTags,
    allTimeKinds,
    hiddenEventsCount,
    eventLoadError,
    bucketSize,
    bucketSizeOverride,
    setBucketSizeOverride,
    histogramMode,
    setHistogramMode,
    
    // UI state
    loading,
    loadingMore,
    hasMore,
    showSettings,
    setShowSettings,
    showDetailPanel,
    setShowDetailPanel,
    
    // Filters
    filters,
    setFilters,
    
    // Brush selection
    brushSelection,
    setBrushSelection,
    clearBrushSelection,

    // Outlier handling
    setForceIncludeOutliers,
    
    // Exclusion filters
    exclusionFilters,
    addExclusionFilter,
    removeExclusionFilter,
    
    // Actions
    selectEvent,
    clearSelection,
    selectNext,
    selectPrev,
    loadEvents,
    refreshData,
    loadMoreEvents,
    loadEventDetail,
    saveSettings,
    addTag,
    removeTag,
    clearAllTags,
    addComment,
    toggleBookmark,
    resetDateRange,
  };
}
