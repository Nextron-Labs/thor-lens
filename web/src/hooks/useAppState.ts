import { useState, useEffect, useCallback, useMemo, useRef } from 'react';
import { useDebouncedValue, useLocalStorage } from '@mantine/hooks';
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
export type EventSortMode = 'time-asc' | 'time-desc' | 'score-desc' | 'score-asc';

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
  const [totalEvents, setTotalEvents] = useState<number | null>(null);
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
  const [sortMode, setSortMode] = useLocalStorage<EventSortMode>({
    key: 'thor-lens:event-sort:v1',
    defaultValue: 'time-desc',
  });
  const [debouncedSearch] = useDebouncedValue(filters.search, 300);
  const [bucketSizeOverride, setBucketSizeOverride] = useState<BucketSizeOption>('auto');
  const [histogramMaxBuckets, setHistogramMaxBuckets] = useState(DEFAULT_HISTOGRAM_MAX_BUCKETS);
  const [brushSelection, setBrushSelectionState] = useState<BrushSelection | null>(null);
  const [forceIncludeOutliers, setForceIncludeOutliers] = useState(false);
  const [exclusionFilters, setExclusionFilters] = useState<ExclusionFilter[]>([]);
  const eventListRequestId = useRef(0);
  const eventDetailRequestId = useRef(0);
  const tagRefreshRequestId = useRef(0);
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
    tagRefreshRequestId.current += 1;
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

  // Table filters can deliberately include matching outliers, but they must not
  // change the timeline's case scope. Only an explicit timeline range or the
  // configured timeline bounds should determine the histogram domain.
  const histogramMinDate = uiConfig.timeline_min_date || OUTLIER_MIN_DATE;
  const histogramMaxDate = uiConfig.timeline_future_days < 0 ? undefined : maxDate;
  const histogramRangeFrom = filters.from || histogramMinDate || meta?.min_ts;
  const histogramRangeTo = filters.to || histogramMaxDate || meta?.max_ts;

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
        filters.to || histogramMaxDate,
        bucketSize,
        histogramMinDate,
        controller.signal,
      );
      if (controller.signal.aborted) return;
      setBuckets(data || []);
    } catch (err) {
      if (isAbortError(err)) return;
      console.error('Failed to load buckets:', err);
    }
  }, [filters.from, filters.to, histogramMaxDate, bucketSize, histogramMinDate]);

  // Load score buckets
  const loadScoreBuckets = useCallback(async () => {
    histogramAbortController.current?.abort();
    const controller = new AbortController();
    histogramAbortController.current = controller;
    try {
      const data = await api.getBucketsByScore(
        filters.from || undefined,
        filters.to || histogramMaxDate,
        bucketSize,
        histogramMinDate,
        controller.signal,
      );
      if (controller.signal.aborted) return;
      setScoreBuckets(data || []);
    } catch (err) {
      if (isAbortError(err)) return;
      console.error('Failed to load score buckets:', err);
    }
  }, [filters.from, filters.to, histogramMaxDate, bucketSize, histogramMinDate]);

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
        sortBy: sortMode.startsWith('score') ? 'score' : 'timestamp',
        sortDescending: sortMode === 'time-desc' || sortMode === 'score-desc',
        limit: PAGE_SIZE,
        offset: 0,
      }, controller.signal);
      if (requestId !== eventListRequestId.current) return;
      const newEvents = data.events || [];
      setEvents(newEvents);
      setTotalEvents(typeof data.total === 'number' ? data.total : null);
      setHiddenEventsCount(data.hidden_by_time_range || 0);
      setHasMore(data.has_more);
      setCurrentOffset(data.offset + newEvents.length);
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
      setTotalEvents(null);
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
  }, [filters, brushSelection, effectiveMinDate, effectiveMaxDate, sortMode, clearSelection]);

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
        sortBy: sortMode.startsWith('score') ? 'score' : 'timestamp',
        sortDescending: sortMode === 'time-desc' || sortMode === 'score-desc',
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
      setHasMore(data.has_more);
      setCurrentOffset(data.offset + newEvents.length);
    } catch (err) {
      if (isAbortError(err)) return;
      console.error('Failed to load more events:', err);
      setEventLoadError(err instanceof Error ? err.message : 'Failed to load more events');
    } finally {
      if (eventPageAbortController.current === controller) {
        setLoadingMore(false);
      }
    }
  }, [filters, brushSelection, effectiveMinDate, effectiveMaxDate, sortMode, currentOffset, loadingMore, hasMore]);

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
    histogramMinDate,
    histogramMaxDate,
    bucketSize,
  });

  // Events and counts use brush selection when active
  const eventFilterKey = JSON.stringify({
    from: filters.from,
    to: filters.to,
    brushFrom: brushSelection?.from,
    brushTo: brushSelection?.to,
    search: debouncedSearch,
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
    sortMode,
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
  const refreshTags = useCallback(async () => {
    const requestId = tagRefreshRequestId.current + 1;
    tagRefreshRequestId.current = requestId;
    const tags = await api.getAllTags();
    if (requestId === tagRefreshRequestId.current) {
      setAllTags(tags || {});
    }
  }, []);

  const addTagToEvent = useCallback(async (eventId: string, tag: string) => {
    const normalizedTag = tag.trim();
    if (!normalizedTag) return;
    await api.addTag(eventId, normalizedTag);
    if (selectedEventRef.current?.event_id === eventId) {
      await loadEventDetail(eventId);
    }
    await refreshTags();
  }, [loadEventDetail, refreshTags]);

  const removeTagFromEvent = useCallback(async (eventId: string, tag: string) => {
    await api.removeTag(eventId, tag);
    if (selectedEventRef.current?.event_id === eventId) {
      await loadEventDetail(eventId);
    }
    await refreshTags();
  }, [loadEventDetail, refreshTags]);

  const addTag = useCallback(async (tag: string) => {
    if (!selectedEvent) return;
    await addTagToEvent(selectedEvent.event_id, tag);
  }, [selectedEvent, addTagToEvent]);

  const removeTag = useCallback(async (tag: string) => {
    if (!selectedEvent) return;
    await removeTagFromEvent(selectedEvent.event_id, tag);
  }, [selectedEvent, removeTagFromEvent]);

  const clearAllTags = useCallback(async () => {
    await api.clearAllTags();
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
    loadEvents();
  }, [selectedEvent, loadEventDetail, loadEvents, refreshTags]);

  // Comment operations
  const addComment = useCallback(async (comment: string) => {
    if (!selectedEvent || !comment.trim()) return;
    await api.addComment(selectedEvent.event_id, comment.trim());
    await loadEventDetail(selectedEvent.event_id);
  }, [selectedEvent, loadEventDetail]);

  // Exclusion filter operations
  const addExclusionFilter = useCallback(async (
    pattern: string,
    filterType: 'entity' | 'path' = 'entity',
  ): Promise<ExclusionFilter | undefined> => {
    const normalizedPattern = pattern.trim();
    if (!normalizedPattern) return;
    const created = await api.addExclusionFilter(normalizedPattern, filterType);
    const updatedFilters = await api.getExclusionFilters();
    setExclusionFilters(updatedFilters || []);
    // Reload events to apply the new filter
    void loadEvents();
    return updatedFilters.find((filter) => filter.id === created.id);
  }, [loadEvents]);

  const removeExclusionFilter = useCallback(async (id: number): Promise<ExclusionFilter | undefined> => {
    const removedFilter = exclusionFilters.find((filter) => filter.id === id);
    await api.removeExclusionFilter(id);
    const updatedFilters = await api.getExclusionFilters();
    setExclusionFilters(updatedFilters || []);
    // Reload events to apply the filter removal
    void loadEvents();
    return removedFilter;
  }, [exclusionFilters, loadEvents]);

  // Bookmark operations
  const setHumanBookmark = useCallback(async (eventId: string, bookmarked: boolean) => {
    if (bookmarked) {
      await api.setBookmark(eventId);
    } else {
      await api.deleteBookmark(eventId);
    }
    setEvents((previousEvents) => previousEvents.map((event) => {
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
  }, [loadEventDetail]);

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
      refreshTags(),
    ];
    if (selectedEvent) {
      tasks.push(loadEventDetail(selectedEvent.event_id));
    }
    await Promise.all(tasks);
  }, [loadEvents, loadFilteredCounts, refreshTags, selectedEvent, loadEventDetail]);

  return {
    // Data
    meta,
    uiConfig,
    buckets,
    scoreBuckets,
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
    sortMode,
    setSortMode,
    effectiveMinDate,
    effectiveMaxDate,
    includeOutliers,
    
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
    refreshTags,
    refreshData,
    loadMoreEvents,
    loadEventDetail,
    saveSettings,
    addTag,
    removeTag,
    addTagToEvent,
    removeTagFromEvent,
    clearAllTags,
    addComment,
    toggleBookmark,
    setHumanBookmark,
    resetDateRange,
  };
}
