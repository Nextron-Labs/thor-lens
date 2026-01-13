import { useState, useEffect, useCallback, useMemo } from 'react';
import * as api from '../api/client';
import type {
  CaseMeta,
  UIConfig,
  EventSummary,
  EventDetail,
  TimeBucket,
  ScoreBucket,
  ExclusionFilter,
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
  selectedTimeKinds: string[];
  selectedTags: string[];
  tagLogic: 'or' | 'and';
  bookmarked: boolean;
  tagged: boolean;
  minScore: number;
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

const DEFAULT_FILTERS: Filters = {
  from: null,
  to: null,
  search: '',
  selectedTypes: [],
  selectedTimeKinds: [],
  selectedTags: [],
  tagLogic: 'or',
  bookmarked: false,
  tagged: false,
  minScore: 0,
};

export function useAppState() {
  const [meta, setMeta] = useState<CaseMeta | null>(null);
  const [uiConfig, setUiConfig] = useState<UIConfig>(DEFAULT_CONFIG);
  const [buckets, setBuckets] = useState<TimeBucket[]>([]);
  const [scoreBuckets, setScoreBuckets] = useState<ScoreBucket[]>([]);
  const [histogramMode, setHistogramMode] = useState<HistogramMode>('count');
  const [events, setEvents] = useState<EventSummary[]>([]);
  const [selectedEvent, setSelectedEvent] = useState<EventSummary | null>(null);
  const [eventDetail, setEventDetail] = useState<EventDetail | null>(null);
  const [allTags, setAllTags] = useState<Record<string, number>>({});
  const [allTimeKinds, setAllTimeKinds] = useState<Record<string, number>>({});
  const [hiddenEventsCount, setHiddenEventsCount] = useState(0);
  const [loading, setLoading] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [hasMore, setHasMore] = useState(true);
  const [currentOffset, setCurrentOffset] = useState(0);
  const [showSettings, setShowSettings] = useState(false);
  const [showDetailPanel, setShowDetailPanel] = useState(false);
  const [filters, setFilters] = useState<Filters>(DEFAULT_FILTERS);
  const [bucketSizeOverride, setBucketSizeOverride] = useState<BucketSizeOption>('auto');
  const [brushSelection, setBrushSelection] = useState<BrushSelection | null>(null);
  const [exclusionFilters, setExclusionFilters] = useState<ExclusionFilter[]>([]);

  // Calculate bucket size based on date range (when auto)
  const autoBucketSize = useMemo(() => {
    if (!filters.from || !filters.to) return 'day';
    const from = new Date(filters.from);
    const to = new Date(filters.to);
    const durationMs = to.getTime() - from.getTime();
    const durationDays = durationMs / (1000 * 60 * 60 * 24);
    
    if (durationDays <= 1/24) return 'minute'; // 1 hour or less
    if (durationDays <= 1) return 'hour';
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
        uiConfig.timeline_min_date
      );
      setBuckets(data || []);
    } catch (err) {
      console.error('Failed to load buckets:', err);
    }
  }, [filters.from, filters.to, bucketSize, uiConfig.timeline_min_date]);

  // Load score buckets
  const loadScoreBuckets = useCallback(async () => {
    try {
      const data = await api.getBucketsByScore(
        filters.from || undefined,
        filters.to || undefined,
        bucketSize,
        uiConfig.timeline_min_date
      );
      setScoreBuckets(data || []);
    } catch (err) {
      console.error('Failed to load score buckets:', err);
    }
  }, [filters.from, filters.to, bucketSize, uiConfig.timeline_min_date]);

  // Load filtered counts (uses brushSelection if set, otherwise main filters)
  const loadFilteredCounts = useCallback(async () => {
    // When brush selection is active, use it for filtering; otherwise use main filters
    const fromDate = brushSelection?.from || filters.from || undefined;
    const toDate = brushSelection?.to || filters.to || undefined;
    
    try {
      const data = await api.getFilteredCounts(
        fromDate,
        toDate,
        uiConfig.timeline_min_date,
        maxDate
      );
      // Use functional update to avoid dependency on meta
      setMeta(prevMeta => prevMeta ? { ...prevMeta, object_type_counts: data.object_types || {} } : prevMeta);
      setAllTimeKinds(data.time_kinds || {});
    } catch (err) {
      console.error('Failed to load filtered counts:', err);
    }
  }, [filters.from, filters.to, brushSelection, uiConfig.timeline_min_date, maxDate]);

  const PAGE_SIZE = 100;

  // Load events (initial load) - uses brushSelection if set
  const loadEvents = useCallback(async () => {
    // When brush selection is active, use it for filtering; otherwise use main filters
    const fromDate = brushSelection?.from || filters.from || undefined;
    const toDate = brushSelection?.to || filters.to || undefined;
    
    setLoading(true);
    setCurrentOffset(0);
    try {
      const data = await api.getEvents({
        from: fromDate,
        to: toDate,
        minDate: uiConfig.timeline_min_date,
        maxDate,
        objectType: filters.selectedTypes.length === 1 ? filters.selectedTypes[0] : undefined,
        timeKinds: filters.selectedTimeKinds.length > 0 ? filters.selectedTimeKinds : undefined,
        search: filters.search || undefined,
        tags: filters.selectedTags.length > 0 ? filters.selectedTags : undefined,
        tagLogic: filters.tagLogic,
        bookmarked: filters.bookmarked,
        tagged: filters.tagged,
        minScore: filters.minScore > 0 ? filters.minScore : undefined,
        limit: PAGE_SIZE,
        offset: 0,
      });
      const newEvents = data.events || [];
      setEvents(newEvents);
      setHiddenEventsCount(data.hidden_by_time_range || 0);
      setHasMore(newEvents.length >= PAGE_SIZE);
      setCurrentOffset(newEvents.length);
    } catch (err) {
      console.error('Failed to load events:', err);
    } finally {
      setLoading(false);
    }
  }, [filters, brushSelection, uiConfig.timeline_min_date, maxDate]);

  // Load more events (infinite scroll) - uses brushSelection if set
  const loadMoreEvents = useCallback(async () => {
    if (loadingMore || !hasMore) return;
    
    // When brush selection is active, use it for filtering; otherwise use main filters
    const fromDate = brushSelection?.from || filters.from || undefined;
    const toDate = brushSelection?.to || filters.to || undefined;
    
    setLoadingMore(true);
    try {
      const data = await api.getEvents({
        from: fromDate,
        to: toDate,
        minDate: uiConfig.timeline_min_date,
        maxDate,
        objectType: filters.selectedTypes.length === 1 ? filters.selectedTypes[0] : undefined,
        timeKinds: filters.selectedTimeKinds.length > 0 ? filters.selectedTimeKinds : undefined,
        search: filters.search || undefined,
        tags: filters.selectedTags.length > 0 ? filters.selectedTags : undefined,
        tagLogic: filters.tagLogic,
        bookmarked: filters.bookmarked,
        tagged: filters.tagged,
        minScore: filters.minScore > 0 ? filters.minScore : undefined,
        limit: PAGE_SIZE,
        offset: currentOffset,
      });
      const newEvents = data.events || [];
      setEvents(prev => [...prev, ...newEvents]);
      setHasMore(newEvents.length >= PAGE_SIZE);
      setCurrentOffset(prev => prev + newEvents.length);
    } catch (err) {
      console.error('Failed to load more events:', err);
    } finally {
      setLoadingMore(false);
    }
  }, [filters, brushSelection, uiConfig.timeline_min_date, maxDate, currentOffset, loadingMore, hasMore]);

  // Load event detail
  const loadEventDetail = useCallback(async (eventId: string) => {
    try {
      const data = await api.getEventDetail(eventId);
      setEventDetail(data);
    } catch (err) {
      console.error('Failed to load event detail:', err);
    }
  }, []);

  // Select an event
  const selectEvent = useCallback((event: EventSummary) => {
    setSelectedEvent(event);
    loadEventDetail(event.event_id);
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
    minDate: uiConfig.timeline_min_date,
    futureDays: uiConfig.timeline_future_days,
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
    selectedTimeKinds: filters.selectedTimeKinds,
    selectedTags: filters.selectedTags,
    tagLogic: filters.tagLogic,
    bookmarked: filters.bookmarked,
    tagged: filters.tagged,
    minScore: filters.minScore,
    minDate: uiConfig.timeline_min_date,
    futureDays: uiConfig.timeline_future_days,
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
    const newState = !eventDetail?.bookmarked;
    if (newState) {
      await api.setBookmark(selectedEvent.event_id);
    } else {
      await api.deleteBookmark(selectedEvent.event_id);
    }
    // Update local state
    const idx = events.findIndex(e => e.event_id === selectedEvent.event_id);
    if (idx >= 0) {
      const updated = [...events];
      updated[idx] = { ...updated[idx], bookmarked: newState };
      setEvents(updated);
    }
    await loadEventDetail(selectedEvent.event_id);
  }, [selectedEvent, eventDetail, events, loadEventDetail]);

  // Set date range from bucket click
  const resetDateRange = useCallback(() => {
    setFilters(f => ({ ...f, from: null, to: null }));
    setBrushSelection(null);
  }, []);

  // Clear brush selection
  const clearBrushSelection = useCallback(() => {
    setBrushSelection(null);
  }, []);

  return {
    // Data
    meta,
    uiConfig,
    buckets,
    scoreBuckets,
    events,
    selectedEvent,
    eventDetail,
    allTags,
    allTimeKinds,
    hiddenEventsCount,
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
    
    // Exclusion filters
    exclusionFilters,
    addExclusionFilter,
    removeExclusionFilter,
    
    // Actions
    selectEvent,
    selectNext,
    selectPrev,
    loadEvents,
    loadMoreEvents,
    loadEventDetail,
    saveSettings,
    addTag,
    removeTag,
    addComment,
    toggleBookmark,
    resetDateRange,
  };
}
