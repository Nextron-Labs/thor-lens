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
  EventsFilter,
  EventsResponse,
  AnnotationCategory,
  ScanState,
} from '../api/types';
import { buildEventsFilter } from '../utils/eventsFilter';
import { parseAsUtc } from '../utils/eventTime';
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
const PAGE_SIZE = 100;
// The most events the server returns for one request.
const MAX_EVENTS_LIMIT = 2000;
const CONCRETE_BUCKET_SIZES: ConcreteBucketSize[] = [
  'minute',
  'hour',
  'day',
  'week',
  'month',
  'year',
];

// What one histogram load requests.
interface HistogramQuery {
  mode: HistogramMode;
  filter: EventsFilter;
  // The unfiltered totals the filtered bars are drawn against, while any
  // filter is active.
  baseline: EventsFilter | null;
  bucketSize: ConcreteBucketSize;
  minDate: string;
  // Marks the loaded histogram as the one for this range (histogramRangeReady).
  rangeKey: string;
}

// Returns the same object while the value's JSON stays the same, so an effect
// that depends on a query reruns when the request changes, and only then.
function useStableValue<T>(value: T): T {
  const key = JSON.stringify(value);
  return useMemo(() => JSON.parse(key) as T, [key]);
}

function isAbortError(error: unknown): boolean {
  return error instanceof DOMException && error.name === 'AbortError';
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

// "a", "a and b", "a, b and c".
function joinParts(parts: string[]): string {
  return parts.length > 1
    ? `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}`
    : parts[0];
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

function boundTime(value: string | undefined): number {
  return value ? parseAsUtc(value).getTime() : Number.NaN;
}

// The earlier or the later of two range bounds. A missing or unreadable bound
// gives way to the other one.
function earlierBound(left: string | undefined, right: string | undefined): string | undefined {
  if (!Number.isFinite(boundTime(right))) return left;
  if (!Number.isFinite(boundTime(left))) return right;
  return boundTime(right) < boundTime(left) ? right : left;
}

function laterBound(left: string | undefined, right: string | undefined): string | undefined {
  if (!Number.isFinite(boundTime(right))) return left;
  if (!Number.isFinite(boundTime(left))) return right;
  return boundTime(right) > boundTime(left) ? right : left;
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
  // Counts the case loads: retryBootstrap starts another.
  const [bootstrapAttempt, setBootstrapAttempt] = useState(0);
  const [bootstrapError, setBootstrapError] = useState<string | null>(null);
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
  // The first histogram waits for the case load, which sizes its bars.
  const [histogramLoading, setHistogramLoading] = useState(true);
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
  const selectedEventRef = useRef<EventSummary | null>(null);
  const eventListAbortController = useRef<AbortController | null>(null);
  const eventPageAbortController = useRef<AbortController | null>(null);
  const filteredCountsAbortController = useRef<AbortController | null>(null);
  const histogramAbortController = useRef<AbortController | null>(null);
  const liveMetaAbortController = useRef<AbortController | null>(null);
  const liveDataRevisionRef = useRef<number | undefined>(undefined);
  const liveMetaSignatureRef = useRef<string | undefined>(undefined);
  // The facet counts fall back to the metadata's totals. They read it here: a
  // metadata update alone must not reload them.
  const metaRef = useRef<CaseMeta | null>(null);
  // Set once a facet counts answer has applied. The case-wide hostname counts
  // of the case load only stand in until then.
  const facetCountsAppliedRef = useRef(false);
  const eventDetailAbortController = useRef<AbortController | null>(null);
  const tagRefreshAbortController = useRef<AbortController | null>(null);
  const timelineShownRef = useRef(timelineActive);
  // The key each Timeline query last ran for (claimTimelineQuery).
  const ranTimelineQueries = useRef<Partial<Record<TimelineQueryName, string>>>({});
  // Counts the case data revisions that arrived while the Timeline was hidden.
  const [hiddenDataRevisions, setHiddenDataRevisions] = useState(0);
  // Counts the annotation changes made while the Timeline was hidden.
  const [hiddenAnnotationChanges, setHiddenAnnotationChanges] = useState(0);
  // The offsets of the first and after the last row the list has loaded.
  const loadedRowsRef = useRef({ start: 0, end: 0 });
  // Set while a page loads, so a second call before the next render waits.
  const loadingMoreRef = useRef(false);
  // The tag counts this page last received.
  const knownTagCountsRef = useRef<Record<string, number>>({});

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
    tagRefreshAbortController.current?.abort();
    eventListAbortController.current = null;
    eventPageAbortController.current = null;
    filteredCountsAbortController.current = null;
    histogramAbortController.current = null;
    liveMetaAbortController.current = null;
    eventDetailAbortController.current = null;
    tagRefreshAbortController.current = null;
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
  // The bar size fits the range the bars can cover: an open side of the range
  // ends at the case's evidence inside the configured window, so a short case
  // opens with day or hour bars instead of the window's months or years. The
  // request keeps the window. Without metadata, or when no evidence lies in
  // the range, the window sizes the bars.
  const evidenceRangeFrom = filters.from
    || laterBound(histogramMinDate, meta?.min_ts ? caseRangeMinDate : undefined);
  const evidenceRangeTo = filters.to || earlierBound(histogramMaxDate, caseRangeMaxDate);
  const evidenceInRange = !(boundTime(evidenceRangeFrom) > boundTime(evidenceRangeTo));
  const histogramRangeFrom = (evidenceInRange
    ? evidenceRangeFrom
    : filters.from || histogramMinDate) || undefined;
  const histogramRangeTo = (evidenceInRange
    ? evidenceRangeTo
    : filters.to || histogramMaxDate || caseRangeMaxDate) || undefined;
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

  // The requests the Timeline sends. Typed search text applies after a pause.
  // The histogram covers the filter range; the event list and the facet
  // counts cover the brush selection when there is one.
  const queryFilters = { ...filters, search: debouncedSearch };
  const histogramFilter = buildEventsFilter(queryFilters, {
    from: filters.from || undefined,
    to: filters.to || histogramMaxDate,
  });
  const histogramQuery = useStableValue<HistogramQuery>({
    mode: histogramMode,
    filter: histogramFilter,
    baseline: histogramFiltersActive ? { from: histogramFilter.from, to: histogramFilter.to } : null,
    bucketSize,
    minDate: histogramMinDate,
    rangeKey: histogramRangeKey,
  });
  const listFrom = brushSelection?.from || filters.from || undefined;
  const listTo = brushSelection?.to || filters.to || undefined;
  const countsFilter = useStableValue(buildEventsFilter(queryFilters, {
    from: listFrom,
    to: listTo,
    minDate: effectiveMinDate,
    maxDate: effectiveMaxDate,
    includeUntimed: !listFrom && !listTo,
  }));
  const listFilter = useStableValue<EventsFilter>({
    ...countsFilter,
    sortBy: sortMode.startsWith('score')
      ? 'score'
      : sortMode.startsWith('observed') ? 'observation' : 'timestamp',
    sortDescending: sortMode.endsWith('desc'),
  });

  useEffect(() => {
    if (!bucketSizeOverrideIsValid) {
      setBucketSizeOverride('auto');
    }
  }, [bucketSizeOverrideIsValid]);

  // Load the case. Each answer applies on its own: a failed request keeps its
  // default (or the value of an earlier attempt). The tag and hostname counts
  // reload with the Timeline, so only the failures that leave the case
  // misrepresented are reported: no metadata, the default date window, or no
  // exclusions listed while the server applies them.
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    async function init() {
      const [metaResult, configResult, tagsResult, exclusionsResult, hostnameResult] = await Promise.allSettled([
        api.getMeta(signal),
        api.getConfig(signal),
        api.getAllTags(signal),
        api.getExclusionFilters(signal),
        api.getHostnameCounts(signal),
      ]);
      if (signal.aborted) return;
      if (metaResult.status === 'fulfilled') {
        const metaData = metaResult.value;
        liveDataRevisionRef.current = metaData.ingestion?.data_revision ?? metaData.data_version;
        liveMetaSignatureRef.current = liveMetaSignature(metaData);
        metaRef.current = metaData;
        setMeta(metaData);
      }
      if (configResult.status === 'fulfilled') setUiConfig(configResult.value);
      if (tagsResult.status === 'fulfilled') {
        knownTagCountsRef.current = tagsResult.value || {};
        setAllTags(knownTagCountsRef.current);
      }
      if (exclusionsResult.status === 'fulfilled') setExclusionFilters(exclusionsResult.value || []);
      if (hostnameResult.status === 'fulfilled' && !facetCountsAppliedRef.current) {
        setHostnameCounts(hostnameResult.value || {});
      }

      for (const result of [metaResult, configResult, tagsResult, exclusionsResult, hostnameResult]) {
        if (result.status === 'rejected') console.error('Failed to load initial data:', result.reason);
      }
      const failures = ([
        ['the case metadata', metaResult],
        ['the Timeline settings', configResult],
        ['the saved exclusion filters', exclusionsResult],
      ] as const).flatMap(([part, result]) => (result.status === 'rejected' ? [{ part, reason: result.reason }] : []));
      if (failures.length > 0) {
        const { reason } = failures[0];
        setBootstrapError(`Could not load ${joinParts(failures.map(({ part }) => part))}: ${
          reason instanceof Error ? reason.message : 'the request failed'
        }`);
      }
      setInitialMetaSettled(true);
    }
    void init();
    return () => controller.abort();
  }, [bootstrapAttempt]);

  // Loads the case again after a failure. The error clears while it loads.
  const retryBootstrap = useCallback(() => {
    setBootstrapError(null);
    setBootstrapAttempt((attempt) => attempt + 1);
  }, []);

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

  // Load filtered counts (uses brushSelection if set, otherwise main filters)
  const loadFilteredCounts = useCallback(async (filter: EventsFilter) => {
    filteredCountsAbortController.current?.abort();
    const controller = new AbortController();
    filteredCountsAbortController.current = controller;
    setObjectTypeCountsReady(false);
    
    try {
      const data = await api.getFilteredCounts(filter, controller.signal);
      if (controller.signal.aborted) return;
      setObjectTypeCounts(data.object_types || {});
      setAllTimeKinds(data.time_kinds || {});
      setAllTimeBases(data.time_bases || metaRef.current?.time_basis_counts || {});
      setAllRecordKinds(data.record_kinds || metaRef.current?.record_kind_counts || {});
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
        facetCountsAppliedRef.current = true;
        setObjectTypeCountsReady(true);
      }
    }
  }, []);

  // Load events (initial load) - uses brushSelection if set
  const loadEvents = useCallback(async (filter: EventsFilter) => {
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
        ...filter,
        selectedEventId,
        selectedEventTs: selectedEventForFilter?.ts,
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
      loadedRowsRef.current = { start: data.offset, end: data.offset + newEvents.length };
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
      loadedRowsRef.current = { start: 0, end: 0 };
      setEventLoadError(err instanceof Error ? err.message : 'Failed to load events');
    } finally {
      if (
        requestId === eventListRequestId.current &&
        eventListAbortController.current === controller
      ) {
        setLoading(false);
      }
    }
  }, [clearSelection]);

  // Reloads the rows the list has loaded, at their offsets, for their current
  // annotations. The list keeps its length, so the table keeps its scroll
  // position.
  const reloadLoadedEvents = useCallback(async (filter: EventsFilter) => {
    const { start, end } = loadedRowsRef.current;
    const count = Math.max(PAGE_SIZE, end - start);
    const requestId = eventListRequestId.current + 1;
    eventListRequestId.current = requestId;
    eventListAbortController.current?.abort();
    eventPageAbortController.current?.abort();
    const controller = new AbortController();
    eventListAbortController.current = controller;
    setLoading(true);
    setEventLoadError(null);
    try {
      const rows: EventSummary[] = [];
      const rowIDs = new Set<string>();
      let loaded = 0;
      let data: EventsResponse;
      for (;;) {
        data = await api.getEvents({
          ...filter,
          limit: Math.min(count - loaded, MAX_EVENTS_LIMIT),
          offset: start + loaded,
        }, controller.signal);
        const page = data.events || [];
        loaded += page.length;
        for (const row of page) {
          if (rowIDs.has(row.event_id)) continue;
          rowIDs.add(row.event_id);
          rows.push(row);
        }
        if (!data.has_more || page.length === 0 || loaded >= count) break;
      }
      if (requestId !== eventListRequestId.current) return;
      setEvents(rows);
      const refreshedSelection = rows.find((row) => row.event_id === selectedEventRef.current?.event_id);
      if (refreshedSelection) {
        selectedEventRef.current = refreshedSelection;
        setSelectedEvent(refreshedSelection);
      }
      setTotalEvents(typeof data.total === 'number' ? data.total : null);
      setHiddenEventsCount(data.hidden_by_time_range || 0);
      setHasMore(data.has_more);
      setCurrentOffset(start + loaded);
      loadedRowsRef.current = { start, end: start + loaded };
    } catch (err) {
      if (isAbortError(err)) return;
      if (requestId !== eventListRequestId.current) return;
      // The rows stay; Refresh loads them again.
      console.error('Failed to reload events:', err);
      setEventLoadError(err instanceof Error ? err.message : 'Failed to reload events');
    } finally {
      if (
        requestId === eventListRequestId.current &&
        eventListAbortController.current === controller
      ) {
        setLoading(false);
      }
    }
  }, []);

  // Load more events (infinite scroll) - uses brushSelection if set. A page
  // waits for the list: while it loads, the rows and offsets are the
  // previous query's.
  const loadMoreEvents = useCallback(async () => {
    if (loading || loadingMoreRef.current || !hasMore) return;
    
    eventPageAbortController.current?.abort();
    const controller = new AbortController();
    eventPageAbortController.current = controller;
    
    loadingMoreRef.current = true;
    setLoadingMore(true);
    setEventLoadError(null);
    try {
      const data = await api.getEvents({
        ...listFilter,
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
      loadedRowsRef.current = { ...loadedRowsRef.current, end: data.offset + newEvents.length };
    } catch (err) {
      if (isAbortError(err)) return;
      console.error('Failed to load more events:', err);
      setEventLoadError(err instanceof Error ? err.message : 'Failed to load more events');
    } finally {
      if (eventPageAbortController.current === controller) {
        loadingMoreRef.current = false;
        setLoadingMore(false);
      }
    }
  }, [listFilter, currentOffset, loading, hasMore]);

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
  // Reloads the tag facet; a newer reload aborts this one. A failure keeps the
  // current counts and only logs: the reload runs after tag writes that
  // succeeded and from the Refresh button, and neither should fail because of it.
  const refreshTags = useCallback(async () => {
    tagRefreshAbortController.current?.abort();
    const controller = new AbortController();
    tagRefreshAbortController.current = controller;
    try {
      const tags = await api.getAllTags(controller.signal);
      if (controller.signal.aborted) return;
      // The Timeline polls tags every 5 s: keep the previous object when the
      // counts are unchanged so the poll does not re-render the whole tree.
      const nextTags = tags || {};
      knownTagCountsRef.current = nextTags;
      setAllTags((previous) => (shallowEqual(previous, nextTags) ? previous : nextTags));
    } catch (err) {
      if (isAbortError(err)) return;
      console.warn('Failed to refresh Timeline tags:', err);
    } finally {
      if (tagRefreshAbortController.current === controller) {
        tagRefreshAbortController.current = null;
      }
    }
  }, []);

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
  }, [timelineActive, loadEventDetail, refreshTags]);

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
    noteAnnotationsChanged();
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
  }, [loadEventDetail, noteAnnotationsChanged]);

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
    void loadEvents(listFilter);
  }, [debouncedSearch, filters.search, loadEvents, listFilter]);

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
  }, [meta?.case_name, meta?.ingestion?.lifecycle, meta?.ingestion?.network_received, refreshLiveCaseData]);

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
