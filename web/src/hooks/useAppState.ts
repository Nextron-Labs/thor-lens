import { useState, useEffect, useCallback, useMemo, useRef } from 'react';
import { useLocalStorage } from '@mantine/hooks';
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
  ScanState,
} from '../api/types';
import { shallowEqual } from '../utils/shallowEqual';

export type ConcreteBucketSize = 'minute' | 'hour' | 'day' | 'week' | 'month' | 'year';
export type BucketSizeOption = 'auto' | ConcreteBucketSize;
export type BucketSizeAvailability = Record<ConcreteBucketSize, boolean>;
export type HistogramMode = 'count' | 'score';
export type EventSortMode =
  | 'time-asc'
  | 'time-desc'
  | 'observed-asc'
  | 'observed-desc'
  | 'score-desc'
  | 'score-asc';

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
  selectedTimeBases: string[];
  timeBasisMode: 'include' | 'exclude';
  selectedRecordKinds: string[];
  detectionBearing: boolean;
  selectedTags: string[];
  tagLogic: 'or' | 'and';
  bookmarkedBy: AnnotationCategory[];
  taggedBy: AnnotationCategory[];
  commentedBy: AnnotationCategory[];
  minScore: number;
  selectedHostnames: string[];
  selectedScanStates: ScanState[];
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
  selectedTimeBases: [],
  timeBasisMode: 'include',
  selectedRecordKinds: [],
  detectionBearing: false,
  selectedTags: [],
  tagLogic: 'or',
  bookmarkedBy: [],
  taggedBy: [],
  commentedBy: [],
  minScore: 0,
  selectedHostnames: [],
  selectedScanStates: [],
};

const OUTLIER_MIN_DATE = '1970-01-01T00:00:00Z';
const TIMESTAMP_NS_SAFE_MIN_DATE = '1678-01-01T00:00:00Z';
const DEFAULT_HISTOGRAM_MAX_BUCKETS = 400;
const LIVE_CASE_REFRESH_INTERVAL_MS = 5_000;
const SEARCH_DEBOUNCE_MS = 300;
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

function liveMetaSignature(meta: CaseMeta): string {
  return JSON.stringify({
    dataRevision: meta.ingestion?.data_revision ?? meta.data_version,
    lifecycle: meta.ingestion?.lifecycle,
    materializedRecords: meta.ingestion?.materialized_records,
    lastReceivedAt: meta.ingestion?.last_received_at,
    scans: (meta.ingestion?.scans ?? []).map((scan) => [
      scan.hostname,
      scan.scan_id,
      scan.state ?? scan.scan_state,
      scan.finish_observed,
      scan.last_received_at,
    ]),
  });
}

export function estimateBucketCount(from: string, to: string, bucketSize: ConcreteBucketSize): number {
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

export function calculateBucketSizeAvailability(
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

export function calculateAutoBucketSize(availability: BucketSizeAvailability): ConcreteBucketSize {
  return CONCRETE_BUCKET_SIZES.find((size) => availability[size]) || 'year';
}

export interface AppStateOptions {
  // The active case's directory name. It is known before /api/meta answers.
  caseName: string;
  // False while the Case, Agents or Operations view replaces the Timeline.
  timelineActive: boolean;
}

export function useAppState({ caseName, timelineActive }: AppStateOptions) {
  const [meta, setMeta] = useState<CaseMeta | null>(null);
  const [initialMetaSettled, setInitialMetaSettled] = useState(false);
  const [uiConfig, setUiConfig] = useState<UIConfig>(DEFAULT_CONFIG);
  const [buckets, setBuckets] = useState<TimeBucket[]>([]);
  const [scoreBuckets, setScoreBuckets] = useState<ScoreBucket[]>([]);
  const [baselineBuckets, setBaselineBuckets] = useState<TimeBucket[]>([]);
  const [baselineScoreBuckets, setBaselineScoreBuckets] = useState<ScoreBucket[]>([]);
  const [histogramMode, setHistogramMode] = useState<HistogramMode>('count');
  const [events, setEvents] = useState<EventSummary[]>([]);
  const [totalEvents, setTotalEvents] = useState<number | null>(null);
  const [selectedEvent, setSelectedEvent] = useState<EventSummary | null>(null);
  const [eventDetail, setEventDetail] = useState<EventDetail | null>(null);
  const [eventDetailLoadError, setEventDetailLoadError] = useState<string | null>(null);
  const [objectTypeCounts, setObjectTypeCounts] = useState<Record<string, number>>({});
  const [objectTypeCountsReady, setObjectTypeCountsReady] = useState(false);
  const [allTags, setAllTags] = useState<Record<string, number>>({});
  const [allTimeKinds, setAllTimeKinds] = useState<Record<string, number>>({});
  const [allTimeBases, setAllTimeBases] = useState<Record<string, number>>({});
  const [allRecordKinds, setAllRecordKinds] = useState<Record<string, number>>({});
  const [hostnameCounts, setHostnameCounts] = useState<Record<string, number>>({});
  const [scanStateCounts, setScanStateCounts] = useState<Record<string, number>>({});
  const [hiddenEventsCount, setHiddenEventsCount] = useState(0);
  const [eventLoadError, setEventLoadError] = useState<string | null>(null);
  const [histogramLoadError, setHistogramLoadError] = useState<string | null>(null);
  const [loadedHistogramRangeKey, setLoadedHistogramRangeKey] = useState<string | null>(null);
  const [facetCountsLoadError, setFacetCountsLoadError] = useState<string | null>(null);
  // No list has loaded yet: show the loader, not an empty result, until the
  // first query (which can wait for metadata, see sortModeSettled) answers.
  const [loading, setLoading] = useState(true);
  const [histogramLoading, setHistogramLoading] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [hasMore, setHasMore] = useState(true);
  const [currentOffset, setCurrentOffset] = useState(0);
  const [showSettings, setShowSettings] = useState(false);
  const [showDetailPanel, setShowDetailPanel] = useState(false);
  const [filters, setFilters] = useState<Filters>(DEFAULT_FILTERS);
  // Read the stored sort before the first query. Metadata names the same case
  // as the directory unless it was renamed, so the key normally stays the same
  // when /api/meta answers.
  const sortStorageScope = encodeURIComponent(meta?.case_name || caseName);
  const [storedSortMode, setSortMode] = useLocalStorage<EventSortMode>({
    key: `thor-lens:event-sort:v2:${sortStorageScope}`,
    defaultValue: 'time-desc',
    getInitialValueInEffect: false,
  });
  const observationTimeAvailable = Boolean(
    meta
    && (
      (meta.observation_only_rows || 0) > 0
      || meta.source_format === 'thor_log'
      || meta.source_format === 'mixed'
    ),
  );
  // Sort preferences are case-scoped. Until metadata confirms that the case
  // contains observation timestamps, never issue an observation sort: classic
  // Audit Trail rows do not have that field and would otherwise all compare as
  // null after opening a standard-log case in the same browser.
  const sortMode: EventSortMode = storedSortMode.startsWith('observed')
    && !observationTimeAvailable
    ? 'time-desc'
    : storedSortMode;
  // Until /api/meta has answered, a stored observation sort is not known to be
  // usable. The event list waits for it instead of querying the time order first.
  const sortModeSettled = initialMetaSettled || !storedSortMode.startsWith('observed');
  // The search text every query uses. Typing applies after a pause; Enter,
  // filter resets and search pivots apply theirs at once (submitSearch,
  // resetFilters, applySearch), so no query pairs a stale search with the
  // current filters or another search's date window.
  const [debouncedSearch, setDebouncedSearch] = useState(DEFAULT_FILTERS.search);
  const [bucketSizeOverride, setBucketSizeOverride] = useState<BucketSizeOption>('auto');
  const [histogramMaxBuckets, setHistogramMaxBuckets] = useState(DEFAULT_HISTOGRAM_MAX_BUCKETS);
  const [brushSelection, setBrushSelectionState] = useState<BrushSelection | null>(null);
  const [forceIncludeOutliers, setForceIncludeOutliers] = useState(false);
  const [exclusionFilters, setExclusionFilters] = useState<ExclusionFilter[]>([]);
  const exclusionFilterKey = JSON.stringify(exclusionFilters);
  const eventListRequestId = useRef(0);
  const eventDetailRequestId = useRef(0);
  const tagRefreshRequestId = useRef(0);
  const selectedEventRef = useRef<EventSummary | null>(null);
  const eventListAbortController = useRef<AbortController | null>(null);
  const eventPageAbortController = useRef<AbortController | null>(null);
  const filteredCountsAbortController = useRef<AbortController | null>(null);
  const histogramAbortController = useRef<AbortController | null>(null);
  const liveMetaAbortController = useRef<AbortController | null>(null);
  const liveDataRevisionRef = useRef<number | undefined>(undefined);
  const liveMetaSignatureRef = useRef<string | undefined>(undefined);
  const eventDetailAbortController = useRef<AbortController | null>(null);
  const timelineShownRef = useRef(timelineActive);

  useEffect(() => {
    if (filters.search === debouncedSearch) return undefined;
    const timer = window.setTimeout(() => setDebouncedSearch(filters.search), SEARCH_DEBOUNCE_MS);
    return () => window.clearTimeout(timer);
  }, [filters.search, debouncedSearch]);

  useEffect(() => () => {
    eventListAbortController.current?.abort();
    eventPageAbortController.current?.abort();
    filteredCountsAbortController.current?.abort();
    histogramAbortController.current?.abort();
    liveMetaAbortController.current?.abort();
    eventDetailAbortController.current?.abort();
    eventListAbortController.current = null;
    eventPageAbortController.current = null;
    filteredCountsAbortController.current = null;
    histogramAbortController.current = null;
    liveMetaAbortController.current = null;
    eventDetailAbortController.current = null;
    tagRefreshRequestId.current += 1;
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
    const hasSearch = debouncedSearch.trim().length > 0;
    const hasTags = filters.selectedTags.length > 0;
    const hasPinned =
      filters.bookmarkedBy.length > 0 ||
      filters.taggedBy.length > 0 ||
      filters.commentedBy.length > 0;
    const hasUntimedFilter =
      filters.timeKindMode === 'include' && filters.selectedTimeKinds.includes('UNTIMED');
    const hasObservationOnlyFilter = filters.selectedRecordKinds.includes('message');
    const hasDetectionFilter = filters.detectionBearing;
    const hasNonTimelineBasisFilter = filters.timeBasisMode === 'include'
      && filters.selectedTimeBases.includes('none');
    return hasSearch
      || hasTags
      || hasPinned
      || hasUntimedFilter
      || hasObservationOnlyFilter
      || hasDetectionFilter
      || hasNonTimelineBasisFilter
      || forceIncludeOutliers;
  }, [
    debouncedSearch,
    filters.selectedTags,
    filters.bookmarkedBy,
    filters.taggedBy,
    filters.commentedBy,
    filters.timeKindMode,
    filters.selectedTimeKinds,
    filters.selectedRecordKinds,
    filters.detectionBearing,
    filters.timeBasisMode,
    filters.selectedTimeBases,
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

  const metadataMinDate = meta?.min_ts;
  const metadataMinYear = metadataMinDate
    ? new Date(metadataMinDate).getUTCFullYear()
    : Number.NaN;
  // Some legacy metadata used the Windows FILETIME epoch (1601) as the
  // minimum. DuckDB TIMESTAMP_NS cannot represent it, and it is not usable
  // forensic timeline evidence. Use a storage-safe lower bound for those
  // legacy cases while preserving valid metadata bounds verbatim.
  const caseRangeMinDate = metadataMinDate
    && Number.isFinite(metadataMinYear)
    && metadataMinYear > 1677
    ? metadataMinDate
    : TIMESTAMP_NS_SAFE_MIN_DATE;
  const caseRangeMaxDate = meta?.max_ts || undefined;

  // Table filters can deliberately include matching outliers without changing
  // the timeline domain. The explicit full-case action is the exception: it
  // uses the authoritative case bounds from metadata for both views.
  const histogramMinDate = forceIncludeOutliers
    ? caseRangeMinDate
    : uiConfig.timeline_min_date || OUTLIER_MIN_DATE;
  const histogramMaxDate = forceIncludeOutliers
    ? caseRangeMaxDate
    : uiConfig.timeline_future_days < 0 ? undefined : maxDate;
  const histogramRangeFrom = filters.from || histogramMinDate || meta?.min_ts;
  const histogramRangeTo = filters.to || histogramMaxDate || meta?.max_ts;
  const histogramFiltersActive = Boolean(
    debouncedSearch
      || filters.selectedTypes.length
      || filters.selectedTimeKinds.length
      || filters.selectedTimeBases.length
      || filters.selectedRecordKinds.length
      || filters.detectionBearing
      || filters.selectedTags.length
      || filters.bookmarkedBy.length
      || filters.taggedBy.length
      || filters.commentedBy.length
      || filters.minScore > 0
      || filters.selectedHostnames.length
      || filters.selectedScanStates.length,
  );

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

  // Keep range readiness separate from the generic loading flag. Effects run
  // after render, so this prevents a stale full-case aggregation from briefly
  // being presented as the configured-window total (and vice versa).
  const histogramRangeKey = JSON.stringify({
    mode: histogramMode,
    from: filters.from,
    to: filters.to || histogramMaxDate,
    minDate: histogramMinDate,
    bucketSize,
  });
  const histogramRangeReady = loadedHistogramRangeKey === histogramRangeKey;

  useEffect(() => {
    if (!bucketSizeOverrideIsValid) {
      setBucketSizeOverride('auto');
    }
  }, [bucketSizeOverrideIsValid]);

  // Load initial data
  useEffect(() => {
    async function init() {
      try {
        const [metaData, configData, tagsData, exclusionsData, hostnameData] = await Promise.all([
          api.getMeta(),
          api.getConfig(),
          api.getAllTags(),
          api.getExclusionFilters(),
          api.getHostnameCounts(),
        ]);
        liveDataRevisionRef.current = metaData.ingestion?.data_revision ?? metaData.data_version;
        liveMetaSignatureRef.current = liveMetaSignature(metaData);
        setMeta(metaData);
        setUiConfig(configData);
        setAllTags(tagsData || {});
        setExclusionFilters(exclusionsData || []);
        setHostnameCounts(hostnameData || {});
      } catch (err) {
        console.error('Failed to load initial data:', err);
      } finally {
        setInitialMetaSettled(true);
      }
    }
    init();
  }, []);

  // Load buckets
  const loadBuckets = useCallback(async (preserveExisting = false) => {
    histogramAbortController.current?.abort();
    const controller = new AbortController();
    histogramAbortController.current = controller;
    setHistogramLoading(true);
    setHistogramLoadError(null);
    if (!preserveExisting) {
      setBuckets([]);
      setBaselineBuckets([]);
    }
    try {
      const activeFilter = {
          from: filters.from || undefined,
          to: filters.to || histogramMaxDate,
          objectTypes: filters.selectedTypes.length > 0 ? filters.selectedTypes : undefined,
          objectTypeMode: filters.objectTypeMode,
          timeKinds: filters.selectedTimeKinds.length > 0 ? filters.selectedTimeKinds : undefined,
          timeKindMode: filters.timeKindMode,
          timeBases: filters.selectedTimeBases.length > 0 ? filters.selectedTimeBases : undefined,
          timeBasisMode: filters.timeBasisMode,
          recordKinds: filters.selectedRecordKinds.length > 0 ? filters.selectedRecordKinds : undefined,
          detectionBearing: filters.detectionBearing || undefined,
          search: debouncedSearch || undefined,
          tags: filters.selectedTags.length > 0 ? filters.selectedTags : undefined,
          tagLogic: filters.tagLogic,
          bookmarkedBy: filters.bookmarkedBy,
          taggedBy: filters.taggedBy,
          commentedBy: filters.commentedBy,
          minScore: filters.minScore > 0 ? filters.minScore : undefined,
          hostnames: filters.selectedHostnames.length > 0 ? filters.selectedHostnames : undefined,
          scanStates: filters.selectedScanStates.length > 0 ? filters.selectedScanStates : undefined,
      };
      const [data, baseline] = await Promise.all([
        api.getBucketsByType(activeFilter, bucketSize, histogramMinDate, controller.signal),
        histogramFiltersActive
          ? api.getBucketsByType(
              { from: filters.from || undefined, to: filters.to || histogramMaxDate },
              bucketSize,
              histogramMinDate,
              controller.signal,
            )
          : Promise.resolve([]),
      ]);
      if (controller.signal.aborted) return;
      setBuckets(data || []);
      setBaselineBuckets(baseline || []);
      setLoadedHistogramRangeKey(histogramRangeKey);
    } catch (err) {
      if (isAbortError(err)) return;
      if (histogramAbortController.current !== controller) return;
      console.error('Failed to load buckets:', err);
      if (!preserveExisting) {
        setBuckets([]);
        setBaselineBuckets([]);
        setLoadedHistogramRangeKey(null);
      }
      setHistogramLoadError(
        err instanceof Error ? err.message : 'Timeline counts could not be loaded.',
      );
    } finally {
      if (histogramAbortController.current === controller) {
        setHistogramLoading(false);
      }
    }
  }, [filters, debouncedSearch, histogramMaxDate, bucketSize, histogramMinDate, histogramFiltersActive, histogramRangeKey]);

  // Load score buckets
  const loadScoreBuckets = useCallback(async (preserveExisting = false) => {
    histogramAbortController.current?.abort();
    const controller = new AbortController();
    histogramAbortController.current = controller;
    setHistogramLoading(true);
    setHistogramLoadError(null);
    if (!preserveExisting) {
      setScoreBuckets([]);
      setBaselineScoreBuckets([]);
    }
    try {
      const activeFilter = {
          from: filters.from || undefined,
          to: filters.to || histogramMaxDate,
          objectTypes: filters.selectedTypes.length > 0 ? filters.selectedTypes : undefined,
          objectTypeMode: filters.objectTypeMode,
          timeKinds: filters.selectedTimeKinds.length > 0 ? filters.selectedTimeKinds : undefined,
          timeKindMode: filters.timeKindMode,
          timeBases: filters.selectedTimeBases.length > 0 ? filters.selectedTimeBases : undefined,
          timeBasisMode: filters.timeBasisMode,
          recordKinds: filters.selectedRecordKinds.length > 0 ? filters.selectedRecordKinds : undefined,
          detectionBearing: filters.detectionBearing || undefined,
          search: debouncedSearch || undefined,
          tags: filters.selectedTags.length > 0 ? filters.selectedTags : undefined,
          tagLogic: filters.tagLogic,
          bookmarkedBy: filters.bookmarkedBy,
          taggedBy: filters.taggedBy,
          commentedBy: filters.commentedBy,
          minScore: filters.minScore > 0 ? filters.minScore : undefined,
          hostnames: filters.selectedHostnames.length > 0 ? filters.selectedHostnames : undefined,
          scanStates: filters.selectedScanStates.length > 0 ? filters.selectedScanStates : undefined,
      };
      const [data, baseline] = await Promise.all([
        api.getBucketsByScore(activeFilter, bucketSize, histogramMinDate, controller.signal),
        histogramFiltersActive
          ? api.getBucketsByScore(
              { from: filters.from || undefined, to: filters.to || histogramMaxDate },
              bucketSize,
              histogramMinDate,
              controller.signal,
            )
          : Promise.resolve([]),
      ]);
      if (controller.signal.aborted) return;
      setScoreBuckets(data || []);
      setBaselineScoreBuckets(baseline || []);
      setLoadedHistogramRangeKey(histogramRangeKey);
    } catch (err) {
      if (isAbortError(err)) return;
      if (histogramAbortController.current !== controller) return;
      console.error('Failed to load score buckets:', err);
      if (!preserveExisting) {
        setScoreBuckets([]);
        setBaselineScoreBuckets([]);
        setLoadedHistogramRangeKey(null);
      }
      setHistogramLoadError(
        err instanceof Error ? err.message : 'Timeline scores could not be loaded.',
      );
    } finally {
      if (histogramAbortController.current === controller) {
        setHistogramLoading(false);
      }
    }
  }, [filters, debouncedSearch, histogramMaxDate, bucketSize, histogramMinDate, histogramFiltersActive, histogramRangeKey]);

  // Load filtered counts (uses brushSelection if set, otherwise main filters)
  const loadFilteredCounts = useCallback(async () => {
    // When brush selection is active, use it for filtering; otherwise use main filters
    const fromDate = brushSelection?.from || filters.from || undefined;
    const toDate = brushSelection?.to || filters.to || undefined;
    const includeUntimed = !fromDate && !toDate;
    filteredCountsAbortController.current?.abort();
    const controller = new AbortController();
    filteredCountsAbortController.current = controller;
    setObjectTypeCountsReady(false);
    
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
        timeBases: filters.selectedTimeBases.length > 0 ? filters.selectedTimeBases : undefined,
        timeBasisMode: filters.timeBasisMode,
        recordKinds: filters.selectedRecordKinds.length > 0 ? filters.selectedRecordKinds : undefined,
        detectionBearing: filters.detectionBearing || undefined,
        objectTypes: filters.selectedTypes.length > 0 ? filters.selectedTypes : undefined,
        objectTypeMode: filters.objectTypeMode,
        search: debouncedSearch || undefined,
        tags: filters.selectedTags.length > 0 ? filters.selectedTags : undefined,
        tagLogic: filters.tagLogic,
        minScore: filters.minScore > 0 ? filters.minScore : undefined,
        hostnames: filters.selectedHostnames.length > 0 ? filters.selectedHostnames : undefined,
        scanStates: filters.selectedScanStates.length > 0 ? filters.selectedScanStates : undefined,
      }, controller.signal);
      if (controller.signal.aborted) return;
      setObjectTypeCounts(data.object_types || {});
      setAllTimeKinds(data.time_kinds || {});
      setAllTimeBases(data.time_bases || meta?.time_basis_counts || {});
      setAllRecordKinds(data.record_kinds || meta?.record_kind_counts || {});
      setHostnameCounts(data.hostnames || {});
      setScanStateCounts(data.scan_states || {});
      setFacetCountsLoadError(null);
    } catch (err) {
      if (isAbortError(err)) return;
      if (filteredCountsAbortController.current !== controller) return;
      console.error('Failed to load filtered counts:', err);
      const clearVisibleCounts = (current: Record<string, number>) => Object.fromEntries(
        Object.keys(current).map((key) => [key, 0]),
      );
      setObjectTypeCounts(clearVisibleCounts);
      setAllTimeKinds(clearVisibleCounts);
      setAllTimeBases(clearVisibleCounts);
      setAllRecordKinds(clearVisibleCounts);
      setHostnameCounts(clearVisibleCounts);
      setScanStateCounts(clearVisibleCounts);
      setFacetCountsLoadError(
        err instanceof Error ? err.message : 'Filter counts could not be loaded.',
      );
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
		filters.selectedTimeBases,
		filters.timeBasisMode,
		filters.selectedRecordKinds,
		filters.detectionBearing,
		filters.selectedTypes,
		filters.objectTypeMode,
		debouncedSearch,
		filters.selectedTags,
		filters.tagLogic,
		filters.minScore,
		filters.selectedHostnames,
		filters.selectedScanStates,
		brushSelection,
		effectiveMinDate,
		effectiveMaxDate,
		meta?.time_basis_counts,
		meta?.record_kind_counts,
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
        timeBases: filters.selectedTimeBases.length > 0 ? filters.selectedTimeBases : undefined,
        timeBasisMode: filters.timeBasisMode,
        recordKinds: filters.selectedRecordKinds.length > 0 ? filters.selectedRecordKinds : undefined,
        detectionBearing: filters.detectionBearing || undefined,
        search: debouncedSearch || undefined,
        tags: filters.selectedTags.length > 0 ? filters.selectedTags : undefined,
        tagLogic: filters.tagLogic,
        bookmarkedBy: filters.bookmarkedBy,
        taggedBy: filters.taggedBy,
        commentedBy: filters.commentedBy,
        minScore: filters.minScore > 0 ? filters.minScore : undefined,
        hostnames: filters.selectedHostnames.length > 0 ? filters.selectedHostnames : undefined,
        scanStates: filters.selectedScanStates.length > 0 ? filters.selectedScanStates : undefined,
        selectedEventId,
        selectedEventTs: selectedEventForFilter?.ts,
        sortBy: sortMode.startsWith('score')
          ? 'score'
          : sortMode.startsWith('observed') ? 'observation' : 'timestamp',
        sortDescending: sortMode.endsWith('desc'),
        limit: PAGE_SIZE,
        offset: 0,
      }, controller.signal);
      if (requestId !== eventListRequestId.current) return;
      const newEvents = data.events || [];
      setEvents(newEvents);
      if (selectedEventId) {
        const refreshedSelection = newEvents.find((event) => event.event_id === selectedEventId);
        if (refreshedSelection && selectedEventRef.current?.event_id === selectedEventId) {
          selectedEventRef.current = refreshedSelection;
          setSelectedEvent(refreshedSelection);
        }
      }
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
  }, [filters, debouncedSearch, brushSelection, effectiveMinDate, effectiveMaxDate, sortMode, clearSelection]);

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
        timeBases: filters.selectedTimeBases.length > 0 ? filters.selectedTimeBases : undefined,
        timeBasisMode: filters.timeBasisMode,
        recordKinds: filters.selectedRecordKinds.length > 0 ? filters.selectedRecordKinds : undefined,
        detectionBearing: filters.detectionBearing || undefined,
        search: debouncedSearch || undefined,
        tags: filters.selectedTags.length > 0 ? filters.selectedTags : undefined,
        tagLogic: filters.tagLogic,
        bookmarkedBy: filters.bookmarkedBy,
        taggedBy: filters.taggedBy,
        commentedBy: filters.commentedBy,
        minScore: filters.minScore > 0 ? filters.minScore : undefined,
        hostnames: filters.selectedHostnames.length > 0 ? filters.selectedHostnames : undefined,
        scanStates: filters.selectedScanStates.length > 0 ? filters.selectedScanStates : undefined,
        sortBy: sortMode.startsWith('score')
          ? 'score'
          : sortMode.startsWith('observed') ? 'observation' : 'timestamp',
        sortDescending: sortMode.endsWith('desc'),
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
  }, [filters, debouncedSearch, brushSelection, effectiveMinDate, effectiveMaxDate, sortMode, currentOffset, loadingMore, hasMore]);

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
    exclusions: exclusionFilterKey,
    from: filters.from,
    to: filters.to,
    histogramMinDate,
    histogramMaxDate,
    bucketSize,
    search: debouncedSearch,
    selectedTypes: filters.selectedTypes,
    objectTypeMode: filters.objectTypeMode,
    selectedTimeKinds: filters.selectedTimeKinds,
    timeKindMode: filters.timeKindMode,
    selectedTimeBases: filters.selectedTimeBases,
    timeBasisMode: filters.timeBasisMode,
    selectedRecordKinds: filters.selectedRecordKinds,
    detectionBearing: filters.detectionBearing,
    selectedTags: filters.selectedTags,
    tagLogic: filters.tagLogic,
    bookmarkedBy: filters.bookmarkedBy,
    taggedBy: filters.taggedBy,
    commentedBy: filters.commentedBy,
    minScore: filters.minScore,
    selectedHostnames: filters.selectedHostnames,
    selectedScanStates: filters.selectedScanStates,
  });

  // Events and counts use brush selection when active
  const eventFilterKey = JSON.stringify({
    exclusions: exclusionFilterKey,
    from: filters.from,
    to: filters.to,
    brushFrom: brushSelection?.from,
    brushTo: brushSelection?.to,
    search: debouncedSearch,
    selectedTypes: filters.selectedTypes,
    objectTypeMode: filters.objectTypeMode,
    selectedTimeKinds: filters.selectedTimeKinds,
    timeKindMode: filters.timeKindMode,
    selectedTimeBases: filters.selectedTimeBases,
    timeBasisMode: filters.timeBasisMode,
    selectedRecordKinds: filters.selectedRecordKinds,
    detectionBearing: filters.detectionBearing,
    selectedTags: filters.selectedTags,
    tagLogic: filters.tagLogic,
    bookmarkedBy: filters.bookmarkedBy,
    taggedBy: filters.taggedBy,
    commentedBy: filters.commentedBy,
    minScore: filters.minScore,
    selectedHostnames: filters.selectedHostnames,
    selectedScanStates: filters.selectedScanStates,
    sortMode,
    includeOutliers,
    minDate: effectiveMinDate,
    maxDate: effectiveMaxDate,
  });

  const countsFilterKey = JSON.stringify({
    exclusions: exclusionFilterKey,
    from: filters.from,
    to: filters.to,
    brushFrom: brushSelection?.from,
    brushTo: brushSelection?.to,
    selectedTimeKinds: filters.selectedTimeKinds,
    timeKindMode: filters.timeKindMode,
    selectedTimeBases: filters.selectedTimeBases,
    timeBasisMode: filters.timeBasisMode,
    selectedRecordKinds: filters.selectedRecordKinds,
    detectionBearing: filters.detectionBearing,
    selectedTypes: filters.selectedTypes,
    objectTypeMode: filters.objectTypeMode,
    search: debouncedSearch,
    selectedTags: filters.selectedTags,
    tagLogic: filters.tagLogic,
    minScore: filters.minScore,
    selectedHostnames: filters.selectedHostnames,
    selectedScanStates: filters.selectedScanStates,
    bookmarkedBy: filters.bookmarkedBy,
    taggedBy: filters.taggedBy,
    commentedBy: filters.commentedBy,
    minDate: effectiveMinDate,
    maxDate: effectiveMaxDate,
  });

  // The Timeline queries run only while the Timeline is shown. Showing it again
  // reruns these effects once, so it never displays data from before it was
  // hidden. Only load the visible histogram mode. The other mode is fetched when the
  // user switches to it, avoiding a second full aggregation on every range change.
  useEffect(() => {
    if (!timelineActive) return;
    if (histogramMode === 'count') {
      void loadBuckets();
    } else {
      void loadScoreBuckets();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [bucketFilterKey, histogramMode, timelineActive]);

  useEffect(() => {
    if (!timelineActive || !sortModeSettled) return;
    void loadEvents();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [eventFilterKey, timelineActive, sortModeSettled]);

  useEffect(() => {
    if (!timelineActive) return;
    void loadFilteredCounts();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [countsFilterKey, timelineActive]);

  const retryHistogram = useCallback(async () => {
    if (histogramMode === 'count') {
      await loadBuckets();
    } else {
      await loadScoreBuckets();
    }
  }, [histogramMode, loadBuckets, loadScoreBuckets]);

  const retryFacetCounts = useCallback(async () => {
    await loadFilteredCounts();
  }, [loadFilteredCounts]);

  // Tag operations
  const refreshTags = useCallback(async () => {
    const requestId = tagRefreshRequestId.current + 1;
    tagRefreshRequestId.current = requestId;
    const tags = await api.getAllTags();
    if (requestId === tagRefreshRequestId.current) {
      // The Timeline polls tags every 5 s: keep the previous object when the
      // counts are unchanged so the poll does not re-render the whole tree.
      const nextTags = tags || {};
      setAllTags((previous) => (shallowEqual(previous, nextTags) ? previous : nextTags));
    }
  }, []);

  // The other views can change annotations. When the Timeline is shown again,
  // reload the tag facet and the selected event with the list (unless that
  // event is already loading because a pivot just selected it).
  useEffect(() => {
    const wasShown = timelineShownRef.current;
    timelineShownRef.current = timelineActive;
    if (!timelineActive || wasShown) return;
    void refreshTags().catch((err: unknown) => {
      console.warn('Failed to refresh Timeline tags:', err);
    });
    const selected = selectedEventRef.current;
    if (selected && !eventDetailAbortController.current) {
      void loadEventDetail(selected.event_id);
    }
  }, [timelineActive, loadEventDetail, refreshTags]);

  // Resolves to whether the tag was added; false when the event already had it.
  const addTagToEvent = useCallback(async (eventId: string, tag: string): Promise<boolean> => {
    const normalizedTag = tag.trim();
    if (!normalizedTag) return false;
    const created = await api.addTag(eventId, normalizedTag);
    if (selectedEventRef.current?.event_id === eventId) {
      await loadEventDetail(eventId);
    }
    await refreshTags();
    return created;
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
    const hadTagFilter = filters.selectedTags.length > 0 || filters.taggedBy.length > 0;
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
    // Dropping an active tag filter changes eventFilterKey, so the effect
    // reloads the list with the new filters. This closure still holds the old
    // ones: calling it then would abort that reload and refetch with the tag
    // filter. Without a tag filter nothing else reloads the rows' tags.
    if (!hadTagFilter) {
      loadEvents();
    }
  }, [filters.selectedTags, filters.taggedBy, selectedEvent, loadEventDetail, loadEvents, refreshTags]);

  // Comment operations
  const addComment = useCallback(async (comment: string) => {
    if (!selectedEvent || !comment.trim()) return;
    await api.addComment(selectedEvent.event_id, comment.trim());
    await loadEventDetail(selectedEvent.event_id);
  }, [selectedEvent, loadEventDetail]);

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
  }, []);

  const removeExclusionFilter = useCallback(async (id: number): Promise<ExclusionFilter | undefined> => {
    const removedFilter = exclusionFilters.find((filter) => filter.id === id);
    await api.removeExclusionFilter(id);
    const updatedFilters = await api.getExclusionFilters();
    setExclusionFilters(updatedFilters || []);
    return removedFilter;
  }, [exclusionFilters]);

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

  // Resets and pivots set a complete search text: apply it at once, together
  // with the other filters.
  const resetFilters = useCallback((overrides: Partial<Filters> = {}) => {
    const next = { ...DEFAULT_FILTERS, ...overrides };
    setFilters(next);
    setDebouncedSearch(next.search);
  }, []);

  const applySearch = useCallback((search: string) => {
    setFilters((current) => ({ ...current, search }));
    setDebouncedSearch(search);
  }, []);

  // Enter in the search box applies the typed text without waiting. With
  // nothing pending it reruns the event query, as before.
  const submitSearch = useCallback(() => {
    if (filters.search !== debouncedSearch) {
      setDebouncedSearch(filters.search);
      return;
    }
    void loadEvents();
  }, [debouncedSearch, filters.search, loadEvents]);

  const refreshData = useCallback(async () => {
    const tasks: Promise<unknown>[] = [
      loadEvents(),
      loadFilteredCounts(),
      histogramMode === 'count' ? loadBuckets() : loadScoreBuckets(),
      refreshTags(),
    ];
    if (selectedEvent) {
      tasks.push(loadEventDetail(selectedEvent.event_id));
    }
    await Promise.all(tasks);
  }, [loadEvents, loadFilteredCounts, histogramMode, loadBuckets, loadScoreBuckets, refreshTags, selectedEvent, loadEventDetail]);

  const refreshLiveCaseData = useCallback(async () => {
    const tasks: Promise<unknown>[] = [];
    // A hidden Timeline reloads when it is shown again. The selected event
    // stays current: the Case view shows it in its detail pane.
    if (timelineActive) {
      tasks.push(loadEvents(), loadFilteredCounts());
      tasks.push(histogramMode === 'count' ? loadBuckets(true) : loadScoreBuckets(true));
    }
    if (selectedEventRef.current) {
      tasks.push(loadEventDetail(selectedEventRef.current.event_id));
    }
    await Promise.all(tasks);
  }, [histogramMode, loadBuckets, loadEventDetail, loadEvents, loadFilteredCounts, loadScoreBuckets, timelineActive]);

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
  }, [meta?.case_name, meta?.ingestion?.lifecycle, meta?.ingestion?.network_received, refreshLiveCaseData]);

  return {
    // Data
    meta,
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
    effectiveMinDate,
    effectiveMaxDate,
    includeOutliers,
    
    // Brush selection
    brushSelection,
    setBrushSelection,
    clearBrushSelection,

    // Outlier handling
    forceIncludeOutliers,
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
    retryHistogram,
    retryFacetCounts,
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
