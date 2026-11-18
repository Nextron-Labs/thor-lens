import { useCallback, useEffect, useMemo, useState } from 'react';
import { useLocalStorage } from '@mantine/hooks';
import type { AnnotationCategory, EventsFilter, ScanState } from '../api/types';
import { NO_TIMELINE_TIME_KINDS } from '../utils/caseCoverage';
import { buildEventsFilter } from '../utils/eventsFilter';
import { parseAsUtc } from '../utils/eventTime';
import { withoutFilter } from '../utils/filterSummary';
import type { HistogramFitRange } from '../utils/histogramFit';
import type { CaseBootstrap } from './useCaseBootstrap';

export type TimelineFilters = ReturnType<typeof useTimelineFilters>;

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

// The order a case opens on until the analyst chooses one: the strongest
// evidence first. The newest timeline times are often future scheduled runs
// without a score.
export const DEFAULT_SORT_MODE: EventSortMode = 'score-desc';

// Earlier versions stored the time order for every case they opened, whether
// the analyst chose it or not. Only another stored order is known to be a
// choice.
function earlierSortChoice(scope: string): EventSortMode | undefined {
  try {
    const stored = JSON.parse(window.localStorage.getItem(`thor-lens:event-sort:v2:${scope}`) ?? 'null');
    return typeof stored === 'string' && stored !== 'time-desc' ? stored as EventSortMode : undefined;
  } catch {
    return undefined;
  }
}

// The axis the histogram fits its result to, while no range is set, and what
// the load of the whole date window that found it counted.
export interface HistogramFit extends HistogramFitRange {
  // The filters and the window it was found for.
  key: string;
  // The result's timeline points in the date window.
  selectedPoints: number;
  // All timeline points in the date window.
  windowPoints: number;
}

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

// What a pivot replaces and a step of the selection history over it returns
// to: everything the event list query depends on.
export interface TimelineView {
  filters: Filters;
  sortMode: EventSortMode;
  // The order is a time pivot's, not the analyst's stored choice.
  pivotSorted: boolean;
  brushSelection: BrushSelection | null;
  forceIncludeOutliers: boolean;
}

const OUTLIER_MIN_DATE = '1970-01-01T00:00:00Z';
const TIMESTAMP_NS_SAFE_MIN_DATE = '1678-01-01T00:00:00Z';
const DEFAULT_HISTOGRAM_MAX_BUCKETS = 400;
const SEARCH_DEBOUNCE_MS = 300;
const CONCRETE_BUCKET_SIZES: ConcreteBucketSize[] = [
  'minute',
  'hour',
  'day',
  'week',
  'month',
  'year',
];

// What one histogram load requests.
export interface HistogramQuery {
  mode: HistogramMode;
  filter: EventsFilter;
  // The unfiltered totals the filtered bars are drawn against, while any
  // filter is active.
  baseline: EventsFilter | null;
  // Set while this query covers the whole date window and may find a shorter
  // axis for the result (HistogramFit.key).
  fitKey: string | null;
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

// The filters an address holds (utils/urlState.ts), which a reload, a link
// or Back and Forward show.
export type AddressedFilters = Pick<TimelineView, 'filters' | 'forceIncludeOutliers'>;

type TimelineFiltersOptions = {
  // The active case's directory name. It is known before /api/meta answers.
  caseName: string;
  // The filters the Timeline opens with; the defaults when absent.
  initialFilters?: AddressedFilters;
} & Pick<CaseBootstrap, 'meta' | 'initialMetaSettled' | 'uiConfig' | 'exclusionFilters'>;

// The histogram's range of filters that set one at both ends.
function rangeOf(filters: Filters): BrushSelection | null {
  return filters.from && filters.to ? { from: filters.from, to: filters.to } : null;
}

// The Timeline's filters, sort, brush selection and histogram controls, and
// the requests they make: the histogram query and the filters of the facet
// counts and of the event list.
export function useTimelineFilters({
  caseName,
  initialFilters,
  meta,
  initialMetaSettled,
  uiConfig,
  exclusionFilters,
}: TimelineFiltersOptions) {
  const [histogramMode, setHistogramMode] = useState<HistogramMode>('count');
  const [filters, setFilters] = useState<Filters>(initialFilters?.filters ?? DEFAULT_FILTERS);
  // Read the stored sort before the first query. Metadata names the same case
  // as the directory unless it was renamed, so the key normally stays the same
  // when /api/meta answers.
  const sortStorageScope = encodeURIComponent(meta?.case_name || caseName);
  // Without a default value nothing is stored until the analyst chooses, so
  // that a later default reaches every case the analyst left alone.
  const earlierSortMode = useMemo(() => earlierSortChoice(sortStorageScope), [sortStorageScope]);
  const [storedSortMode, setSortMode] = useLocalStorage<EventSortMode | undefined>({
    key: `thor-lens:event-sort:v3:${sortStorageScope}`,
    defaultValue: earlierSortMode,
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
  const observationSortStored = storedSortMode?.startsWith('observed') ?? false;
  const chosenSortMode: EventSortMode = !storedSortMode || (observationSortStored && !observationTimeAvailable)
    ? DEFAULT_SORT_MODE
    : storedSortMode;
  // A time pivot's order. It lasts until a reset or until the analyst chooses
  // an order, and it is not stored: reopening the case keeps the analyst's own.
  const [pivotSortMode, setPivotSortMode] = useState<EventSortMode | null>(null);
  const sortMode = pivotSortMode ?? chosenSortMode;
  // Until /api/meta has answered, a stored observation sort is not known to be
  // usable. The event list waits for it instead of querying the time order first.
  const sortModeSettled = initialMetaSettled || !observationSortStored;
  // The search text every query uses. Typing applies after a pause; Enter,
  // filter resets and search pivots apply theirs at once (submitSearch,
  // resetFilters, applySearch), so no query pairs a stale search with the
  // current filters or another search's date window.
  const [debouncedSearch, setDebouncedSearch] = useState(filters.search);
  const [bucketSizeOverride, setBucketSizeOverride] = useState<BucketSizeOption>('auto');
  const [histogramMaxBuckets, setHistogramMaxBuckets] = useState(DEFAULT_HISTOGRAM_MAX_BUCKETS);
  const [brushSelection, setBrushSelectionState] = useState<BrushSelection | null>(() => rangeOf(filters));
  const [forceIncludeOutliers, setForceIncludeOutliers] = useState(initialFilters?.forceIncludeOutliers ?? false);
  // Whether the histogram fits its axis to the result. Case range turns it off.
  const [histogramFitEnabled, setHistogramFitEnabled] = useState(true);
  const [foundHistogramFit, setFoundHistogramFit] = useState<HistogramFit | null>(null);

  useEffect(() => {
    if (filters.search === debouncedSearch) return undefined;
    const timer = window.setTimeout(() => setDebouncedSearch(filters.search), SEARCH_DEBOUNCE_MS);
    return () => window.clearTimeout(timer);
  }, [filters.search, debouncedSearch]);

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
      filters.timeKindMode === 'include'
      && filters.selectedTimeKinds.some((kind) => NO_TIMELINE_TIME_KINDS.includes(kind));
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
  const configuredMinDate = uiConfig.timeline_min_date || OUTLIER_MIN_DATE;
  const histogramMinDate = forceIncludeOutliers ? caseRangeMinDate : configuredMinDate;
  const histogramMaxDate = forceIncludeOutliers ? caseRangeMaxDate : maxDate;
  // The requests the Timeline sends use the debounced search text.
  const queryFilters = { ...filters, search: debouncedSearch };
  // The axis fits the result while no range is set. A case still receiving
  // data keeps the whole window: its result grows at both ends. A range or the
  // full case range is what the analyst asked to see.
  const lifecycle = meta?.ingestion?.lifecycle;
  const caseStillReceiving = Boolean(meta?.ingestion?.network_received)
    && (lifecycle === 'open' || lifecycle === 'finalizing');
  const histogramFitOffered = !filters.from && !filters.to && !forceIncludeOutliers && !caseStillReceiving;
  const histogramFitKey = JSON.stringify([
    buildEventsFilter(queryFilters, {}),
    configuredMinDate,
    maxDate,
    exclusionFilters,
  ]);
  const histogramFit = histogramFitOffered && histogramFitEnabled && foundHistogramFit?.key === histogramFitKey
    ? foundHistogramFit
    : null;
  // The bar size fits the range the bars can cover: an open side of the range
  // ends at the case's evidence inside the configured window, so a short case
  // opens with day or hour bars instead of the window's months or years. The
  // request keeps the window. Without metadata, or when no evidence lies in
  // the range, the window sizes the bars.
  const evidenceRangeFrom = filters.from
    || histogramFit?.from
    || laterBound(histogramMinDate, meta?.min_ts ? caseRangeMinDate : undefined);
  const evidenceRangeTo = filters.to
    || histogramFit?.to
    || earlierBound(histogramMaxDate, caseRangeMaxDate);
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
    from: filters.from || histogramFit?.from || null,
    to: filters.to || histogramFit?.to || histogramMaxDate,
    minDate: histogramMinDate,
    bucketSize,
  });

  // The requests the Timeline sends. Typed search text applies after a pause.
  // The histogram covers the filter range, or the axis fitted to its result;
  // the event list and the facet counts cover the brush selection when there
  // is one.
  const histogramFilter = buildEventsFilter(queryFilters, {
    from: filters.from || histogramFit?.from || undefined,
    to: filters.to || histogramFit?.to || histogramMaxDate,
  });
  const histogramQuery = useStableValue<HistogramQuery>({
    mode: histogramMode,
    filter: histogramFilter,
    baseline: histogramFiltersActive ? { from: histogramFilter.from, to: histogramFilter.to } : null,
    fitKey: histogramFitOffered && histogramFitEnabled && !histogramFit ? histogramFitKey : null,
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

  // Resets and pivots set a complete search text: apply it at once, together
  // with the other filters.
  const resetFilters = useCallback((overrides: Partial<Filters> = {}) => {
    const next = { ...DEFAULT_FILTERS, ...overrides };
    setFilters(next);
    setDebouncedSearch(next.search);
    setPivotSortMode(null);
  }, []);

  const applySearch = useCallback((search: string) => {
    setFilters((current) => ({ ...current, search }));
    setDebouncedSearch(search);
  }, []);

  // An active-filter chip's remove control: clears that one filter as the
  // filters panel does. A removed search applies at once.
  const removeFilter = useCallback((key: string) => {
    setFilters((current) => withoutFilter(current, key));
    if (key === 'search') setDebouncedSearch('');
  }, []);

  const chooseSortMode = useCallback((mode: EventSortMode) => {
    setPivotSortMode(null);
    setSortMode(mode);
  }, [setSortMode]);

  const pivotSorted = pivotSortMode !== null;
  const timelineView = useMemo<TimelineView>(() => ({
    filters,
    sortMode,
    pivotSorted,
    brushSelection,
    forceIncludeOutliers,
  }), [filters, sortMode, pivotSorted, brushSelection, forceIncludeOutliers]);

  // Shows the filters of an address that Back or Forward returned to. The
  // address holds no order, so the analyst's own returns.
  const showAddressedFilters = useCallback((view: AddressedFilters) => {
    resetFilters(view.filters);
    setBrushSelectionState(rangeOf(view.filters));
    setForceIncludeOutliers(view.forceIncludeOutliers);
  }, [resetFilters]);

  // Shows a pivot's view or the one a step over it returns to, at once.
  const showTimelineView = useCallback((view: TimelineView) => {
    resetFilters(view.filters);
    if (view.pivotSorted) setPivotSortMode(view.sortMode);
    else setSortMode(view.sortMode);
    setBrushSelectionState(view.brushSelection);
    setForceIncludeOutliers(view.forceIncludeOutliers);
  }, [resetFilters, setSortMode]);

  return {
    filters,
    setFilters,
    resetFilters,
    applySearch,
    removeFilter,
    sortMode,
    chosenSortMode,
    setSortMode: chooseSortMode,
    timelineView,
    showTimelineView,
    showAddressedFilters,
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
    configuredMaxDate: maxDate,
    // The requests, and what the query effects and Enter in the search box
    // read besides.
    histogramQuery,
    histogramRangeKey,
    countsFilter,
    listFilter,
    sortModeSettled,
    debouncedSearch,
    setDebouncedSearch,
  };
}
