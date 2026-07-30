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

export type ConcreteBucketSize = 'minute' | 'hour' | 'day' | 'week' | 'month' | 'year';
export type BucketSizeOption = 'auto' | ConcreteBucketSize;
export type BucketSizeAvailability = Record<ConcreteBucketSize, boolean>;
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
const DEFAULT_HISTOGRAM_MAX_BUCKETS = 400;
const CONCRETE_BUCKET_SIZES: ConcreteBucketSize[] = [
  'minute',
  'hour',
  'day',
  'week',
  'month',
  'year',
];

function isAbortError(error: unknown): boolean {
  return error instanceof DOMException && error.name === 'AbortError';
}

function estimateBucketCount(from: string, to: string, bucketSize: ConcreteBucketSize): number {
  const start = new Date(from);
  const end = new Date(to);
  const durationMs = end.getTime() - start.getTime();
  if (!Number.isFinite(durationMs) || durationMs <= 0) return 1;

  switch (bucketSize) {
    case 'minute':
      return Math.ceil(durationMs / (60 * 1000));
    case 'hour':
      return Math.ceil(durationMs / (60 * 60 * 1000));
    case 'day':
      return Math.ceil(durationMs / (24 * 60 * 60 * 1000));
    case 'week':
      return Math.ceil(durationMs / (7 * 24 * 60 * 60 * 1000));
    case 'month':
      return Math.max(
        1,
        (end.getUTCFullYear() - start.getUTCFullYear()) * 12
          + end.getUTCMonth()
          - start.getUTCMonth()
          + 1,
      );
    case 'year':
      return Math.max(1, end.getUTCFullYear() - start.getUTCFullYear() + 1);
  }
}

function calculateBucketSizeAvailability(
  from: string | undefined,
  to: string | undefined,
  maxBuckets: number,
): BucketSizeAvailability {
  return Object.fromEntries(
    CONCRETE_BUCKET_SIZES.map((size) => [
      size,
      !from || !to || estimateBucketCount(from, to, size) <= maxBuckets,
    ]),
  ) as BucketSizeAvailability;
}

function calculateAutoBucketSize(availability: BucketSizeAvailability): ConcreteBucketSize {
  return CONCRETE_BUCKET_SIZES.find((size) => availability[size]) || 'year';
}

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
  const [histogramMaxBuckets, setHistogramMaxBuckets] = useState(DEFAULT_HISTOGRAM_MAX_BUCKETS);
  const [brushSelection, setBrushSelectionState] = useState<BrushSelection | null>(null);
  const [forceIncludeOutliers, setForceIncludeOutliers] = useState(false);
  const [exclusionFilters, setExclusionFilters] = useState<ExclusionFilter[]>([]);
  const eventListRequestId = useRef(0);
  const eventDetailRequestId = useRef(0);
  const selectedEventRef = useRef<EventSummary | null>(null);
  const eventListAbortController = useRef<AbortController | null>(null);
  const eventPageAbortController = useRef<AbortController | null>(null);
  const filteredCountsAbortController = useRef<AbortController | null>(null);
  const histogramAbortController = useRef<AbortController | null>(null);

  useEffect(() => () => {
    eventListAbortController.current?.abort();
    eventPageAbortController.current?.abort();
    filteredCountsAbortController.current?.abort();
    histogramAbortController.current?.abort();
  }, []);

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

  const histogramRangeFrom = filters.from || bucketMinDate || meta?.min_ts;
  const histogramRangeTo = filters.to || effectiveMaxDate || meta?.max_ts;

  const bucketSizeAvailability = useMemo(
    () => calculateBucketSizeAvailability(
      histogramRangeFrom,
      histogramRangeTo,
      histogramMaxBuckets,
    ),
    [histogramRangeFrom, histogramRangeTo, histogramMaxBuckets],
  );

  // Auto chooses the finest resolution that can be represented without
  // clipping bars outside the visible histogram.
  const autoBucketSize = useMemo(
    () => calculateAutoBucketSize(bucketSizeAvailability),
    [bucketSizeAvailability],
  );

  const bucketSizeOverrideIsValid = bucketSizeOverride === 'auto'
    || bucketSizeAvailability[bucketSizeOverride];
  const effectiveBucketSizeOverride = bucketSizeOverrideIsValid ? bucketSizeOverride : 'auto';

  // Use Auto immediately when a range change makes the manual choice invalid,
  // before any effect can issue an oversized histogram request.
  const bucketSize = effectiveBucketSizeOverride === 'auto'
    ? autoBucketSize
    : effectiveBucketSizeOverride;

  useEffect(() => {
    if (!bucketSizeOverrideIsValid) {
      setBucketSizeOverride('auto');
    }
  }, [bucketSizeOverrideIsValid]);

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
    histogramAbortController.current?.abort();
    const controller = new AbortController();
    histogramAbortController.current = controller;
    try {
      const data = await api.getBucketsByType(
        filters.from || undefined,
        filters.to || effectiveMaxDate,
        bucketSize,
        bucketMinDate,
        controller.signal,
      );
      if (controller.signal.aborted) return;
      setBuckets(data || []);
    } catch (err) {
      if (isAbortError(err)) return;
      console.error('Failed to load buckets:', err);
    }
  }, [filters.from, filters.to, effectiveMaxDate, bucketSize, bucketMinDate]);

  // Load score buckets
  const loadScoreBuckets = useCallback(async () => {
    histogramAbortController.current?.abort();
    const controller = new AbortController();
    histogramAbortController.current = controller;
    try {
      const data = await api.getBucketsByScore(
        filters.from || undefined,
        filters.to || effectiveMaxDate,
        bucketSize,
        bucketMinDate,
        controller.signal,
      );
      if (controller.signal.aborted) return;
      setScoreBuckets(data || []);
    } catch (err) {
      if (isAbortError(err)) return;
      console.error('Failed to load score buckets:', err);
    }
  }, [filters.from, filters.to, effectiveMaxDate, bucketSize, bucketMinDate]);

  // Load filtered counts (uses brushSelection if set, otherwise main filters)
  const loadFilteredCounts = useCallback(async () => {
    // When brush selection is active, use it for filtering; otherwise use main filters
    const fromDate = brushSelection?.from || filters.from || undefined;
    const toDate = brushSelection?.to || filters.to || undefined;
    const includeUntimed = !fromDate && !toDate;
    filteredCountsAbortController.current?.abort();
    const controller = new AbortController();
    filteredCountsAbortController.current = controller;
    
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
      }, controller.signal);
      if (controller.signal.aborted) return;
      setObjectTypeCounts(data.object_types || {});
      setAllTimeKinds(data.time_kinds || {});
    } catch (err) {
      if (isAbortError(err)) return;
      console.error('Failed to load filtered counts:', err);
    } finally {
      if (filteredCountsAbortController.current === controller) {
        setObjectTypeCountsReady(true);
      }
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
    eventListAbortController.current?.abort();
    eventPageAbortController.current?.abort();
    const controller = new AbortController();
    eventListAbortController.current = controller;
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
        selectedEventTs: selectedEventForFilter?.ts,
        limit: PAGE_SIZE,
        offset: 0,
      }, controller.signal);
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
      if (isAbortError(err)) return;
      if (requestId !== eventListRequestId.current) return;
      console.error('Failed to load events:', err);
      setEvents([]);
      setHiddenEventsCount(0);
      setHasMore(false);
      setEventLoadError(err instanceof Error ? err.message : 'Failed to load events');
    } finally {
      if (
        requestId === eventListRequestId.current &&
        eventListAbortController.current === controller
      ) {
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
    eventPageAbortController.current?.abort();
    const controller = new AbortController();
    eventPageAbortController.current = controller;
    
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
      }, controller.signal);
      if (controller.signal.aborted) return;
      const newEvents = data.events || [];
      setEvents(prev => {
        const loadedEventIDs = new Set(prev.map((event) => event.event_id));
        const uniqueNewEvents = newEvents.filter((event) => !loadedEventIDs.has(event.event_id));
        return [...prev, ...uniqueNewEvents];
      });
      setHasMore(newEvents.length >= PAGE_SIZE);
      setCurrentOffset(prev => prev + newEvents.length);
    } catch (err) {
      if (isAbortError(err)) return;
      console.error('Failed to load more events:', err);
      setEventLoadError(err instanceof Error ? err.message : 'Failed to load more events');
    } finally {
      if (eventPageAbortController.current === controller) {
        setLoadingMore(false);
      }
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
    // Keep the current detail pane mounted until the next event is ready so
    // keyboard navigation does not repeatedly collapse and expand the layout.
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
    bucketMaxDate: effectiveMaxDate,
    bucketSize,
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

  const countsFilterKey = JSON.stringify({
    from: filters.from,
    to: filters.to,
    brushFrom: brushSelection?.from,
    brushTo: brushSelection?.to,
    selectedTimeKinds: filters.selectedTimeKinds,
    timeKindMode: filters.timeKindMode,
    bookmarkedBy: filters.bookmarkedBy,
    taggedBy: filters.taggedBy,
    commentedBy: filters.commentedBy,
    minDate: effectiveMinDate,
    maxDate: effectiveMaxDate,
  });

  // Only load the visible histogram mode. The other mode is fetched when the
  // user switches to it, avoiding a second full aggregation on every range change.
  useEffect(() => {
    if (histogramMode === 'count') {
      void loadBuckets();
    } else {
      void loadScoreBuckets();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [bucketFilterKey, histogramMode]);

  // Event filters and facet-count filters are deliberately separate. Object
  // type, search, score, and hostname changes do not affect the facet query.
  useEffect(() => {
    void loadEvents();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [eventFilterKey]);

  useEffect(() => {
    void loadFilteredCounts();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [countsFilterKey]);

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
    bucketSizeAvailability,
    setBucketSizeOverride,
    setHistogramMaxBuckets,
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
