import { memo, useMemo, useState, useRef, useEffect, useCallback } from 'react';
import { ActionIcon, Badge, Box, Group, Button, Loader, Tooltip, Text, Stack, Select, SegmentedControl, Popover, Checkbox, ScrollArea, TextInput } from '@mantine/core';
import { useLocalStorage } from '@mantine/hooks';
import {
  IconArrowLeft,
  IconArrowRight,
  IconRefresh,
  IconFlame,
  IconChartBar,
  IconInfoCircle,
  IconX,
} from '@tabler/icons-react';
import type { TimeBucket, ScoreBucket } from '../api/types';
import type {
  BucketSizeAvailability,
  BucketSizeOption,
  ConcreteBucketSize,
  HistogramMode,
  BrushSelection,
} from '../hooks/useAppState';
import {
  getComparisonHostnameColor,
  getObjectTypeColor,
  NEUTRAL_HOST_COLOR,
} from '../theme';
import { formatUtcDate, formatUtcDateTime } from '../utils/eventTime';
import { getThorScoreBand, THOR_SCORE_LEGEND, type ThorScoreBand } from '../utils/thorScore';

interface TimelineHistogramProps {
  buckets: TimeBucket[];
  scoreBuckets: ScoreBucket[];
  baselineBuckets: TimeBucket[];
  baselineScoreBuckets: ScoreBucket[];
  bucketSize: string;
  bucketSizeOverride: BucketSizeOption;
  bucketSizeAvailability: BucketSizeAvailability;
  onBucketSizeChange: (size: BucketSizeOption) => void;
  onMaxBucketsChange: (maxBuckets: number) => void;
  histogramMode: HistogramMode;
  onHistogramModeChange: (mode: HistogramMode) => void;
  loading: boolean;
  error: string | null;
  onRetry: () => void;
  from: string | null;
  to: string | null;
  onDateRangeChange: (from: string | null, to: string | null) => void;
  brushSelection: BrushSelection | null;
  onBrushSelectionChange: (selection: BrushSelection | null) => void;
  canNavigateSelectionBack: boolean;
  canNavigateSelectionForward: boolean;
  onNavigateSelectionBack: () => void;
  onNavigateSelectionForward: () => void;
  caseMinDate: string | null;
  caseMaxDate: string | null;
  fullCaseRange: boolean;
  configuredRangeExcludedCount: number | null;
  configuredRangeCountLoading: boolean;
  availableHostnames: string[];
  comparedHostnames: string[];
  onComparedHostnamesChange: (hostnames: string[]) => void;
  onReset: () => void;
}

const SCORE_BAND_BAR_COLORS = {
  unscored: 'var(--mantine-color-dark-3)',
  info: 'var(--mantine-color-forensicGreen-5)',
  notice: 'var(--mantine-color-forensicBlue-5)',
  warning: 'var(--mantine-color-forensicYellow-5)',
  alert: 'var(--mantine-color-red-6)',
} satisfies Record<ThorScoreBand, string>;

const SCORE_COLOR_LEGEND = THOR_SCORE_LEGEND.map(({ band, label }) => ({
  color: SCORE_BAND_BAR_COLORS[band],
  label,
}));

function getSeverityBarColor(score: number): string {
  return SCORE_BAND_BAR_COLORS[getThorScoreBand(score)];
}

const BUCKET_SIZE_OPTIONS: Array<{ value: BucketSizeOption; label: string }> = [
  { value: 'auto', label: 'Auto' },
  { value: 'minute', label: 'Minutes' },
  { value: 'hour', label: 'Hours' },
  { value: 'day', label: 'Days' },
  { value: 'week', label: 'Weeks' },
  { value: 'month', label: 'Months' },
  { value: 'year', label: 'Years' },
];

const BUCKET_SIZE_LABELS = Object.fromEntries(
  BUCKET_SIZE_OPTIONS.map(({ value, label }) => [value, label]),
) as Record<BucketSizeOption, string>;

const HISTOGRAM_HORIZONTAL_PADDING = 8;
const HISTOGRAM_BAR_GAP = 1;
const MIN_HISTOGRAM_BAR_WIDTH = 2;
const MAX_HISTOGRAM_BAR_WIDTH = 24;
const SELECTED_BAR_OUTLINE = '1px solid var(--mantine-color-gray-1)';
const MAX_COMPARED_HOSTS = 4;
const MAX_TOOLTIP_HOSTS = 5;
const HOST_BREAKDOWN_HEIGHT = 6;
// A bucket's type and host counts are only in its details: show them on
// keyboard focus and touch as well as on mouse hover.
const BUCKET_TOOLTIP_EVENTS = { hover: true, focus: true, touch: true };

type HostCountEntry = readonly [hostname: string, count: number];

function rankedHostCounts(counts: Record<string, number> | undefined): HostCountEntry[] {
  return Object.entries(counts || {})
    .filter(([, count]) => count > 0)
    .sort((left, right) => right[1] - left[1] || left[0].localeCompare(right[0]));
}

function hostAccessibleSummary(
  counts: Record<string, number> | undefined,
  comparedHostnames: string[] = [],
  includeOther = false,
): string {
  const entries = rankedHostCounts(counts);
  if (entries.length === 0) return 'no host breakdown available';
  const total = entries.reduce((sum, [, count]) => sum + count, 0);

  if (comparedHostnames.length > 0) {
    const breakdown = comparedHostComposition(counts, comparedHostnames, includeOther);
    return `host breakdown: ${breakdown.map((entry) => {
      const percentage = total > 0 ? Math.round((entry.count / total) * 100) : 0;
      return `${entry.label} ${entry.count.toLocaleString()} timeline ${entry.count === 1 ? 'point' : 'points'}, ${percentage}%`;
    }).join('; ')}`;
  }

  const [largestHost, largestCount] = entries[0];
  const percentage = total > 0 ? Math.round((largestCount / total) * 100) : 0;
  return `${entries.length} ${entries.length === 1 ? 'host' : 'hosts'}; largest contributor ${largestHost} with ${largestCount.toLocaleString()} timeline ${largestCount === 1 ? 'point' : 'points'}, ${percentage}%`;
}

function comparedHostComposition(
  counts: Record<string, number> | undefined,
  comparedHostnames: string[],
  includeOther: boolean,
): Array<{ key: string; label: string; count: number; color: string }> {
  const compared = new Set(comparedHostnames);
  const entries = comparedHostnames.map((hostname) => ({
    key: hostname,
    label: hostname,
    count: counts?.[hostname] || 0,
    color: getComparisonHostnameColor(hostname, comparedHostnames),
  }));
  if (includeOther) {
    const otherCount = Object.entries(counts || {}).reduce(
      (sum, [hostname, count]) => sum + (compared.has(hostname) ? 0 : count),
      0,
    );
    entries.push({
      key: '__other__',
      label: 'Other hosts',
      count: otherCount,
      color: NEUTRAL_HOST_COLOR,
    });
  }
  return entries;
}

function HostBreakdown({
  counts,
  comparedHostnames,
  includeOther = false,
  scoreMode = false,
}: {
  counts: Record<string, number> | undefined;
  comparedHostnames: string[];
  includeOther?: boolean;
  scoreMode?: boolean;
}) {
  const ranked = rankedHostCounts(counts);
  if (ranked.length === 0) return null;

  const total = ranked.reduce((sum, [, count]) => sum + count, 0);
  const explicitBreakdown = comparedHostnames.length > 0;
  const visible = explicitBreakdown
    ? comparedHostComposition(counts, comparedHostnames, includeOther)
    : ranked.slice(0, MAX_TOOLTIP_HOSTS).map(([hostname, count]) => ({
        key: hostname,
        label: hostname,
        count,
        color: NEUTRAL_HOST_COLOR,
      }));
  const remaining = explicitBreakdown ? 0 : ranked.length - visible.length;

  return (
    <Stack gap={3} mt={3}>
      <Text size="xs" c="gray.4">
        {scoreMode
          ? 'Timeline points by host (not score)'
          : explicitBreakdown
            ? 'Host breakdown (timeline-point share)'
            : `Hosts in bucket (${ranked.length})`}
      </Text>
      {visible.map((entry) => (
        <Group key={entry.key} gap="xs" justify="space-between" wrap="nowrap">
          <Group gap={6} wrap="nowrap" style={{ minWidth: 0 }}>
            <Box
              aria-hidden="true"
              style={{
                width: 8,
                height: 8,
                borderRadius: 2,
                background: entry.color,
                flexShrink: 0,
              }}
            />
            <Text size="xs" c="gray.2" ff="monospace" truncate>{entry.label}</Text>
          </Group>
          <Text size="xs" c="gray.3" ff="monospace">
            {entry.count.toLocaleString()} · {total > 0 ? Math.round((entry.count / total) * 100) : 0}%
          </Text>
        </Group>
      ))}
      {remaining > 0 ? (
        <Text size="xs" c="gray.5">+{remaining} other {remaining === 1 ? 'host' : 'hosts'}</Text>
      ) : null}
    </Stack>
  );
}

function formatBucketLabel(bucket: string, bucketSize: string): string {
  try {
    const d = new Date(bucket);
    switch (bucketSize) {
      case 'minute':
      case 'hour':
        return formatUtcDateTime(bucket, false);
      case 'week':
        return `Week of ${formatUtcDate(bucket)} UTC`;
      case 'month':
        return `${d.toLocaleDateString('en-US', {
          year: 'numeric',
          month: 'long',
          timeZone: 'UTC',
        })} UTC`;
      case 'year':
        return `${d.getUTCFullYear()} UTC`;
      default:
        return `${formatUtcDate(bucket)} UTC`;
    }
  } catch {
    return bucket;
  }
}

function formatUtcFilterDateTime(d: Date): string {
  return d.toISOString().slice(0, 19);
}

// Range ends are inclusive and the server compares them at nanosecond
// precision. THOR timestamps carry fractional seconds, so a range that ends in
// a given second must reach that second's last nanosecond.
function formatUtcInclusiveRangeEnd(lastSecond: Date): string {
  return `${formatUtcFilterDateTime(lastSecond)}.999999999`;
}

function normalizeTimelineDateTime(value: string): string {
  const trimmed = value.trim().replace(' ', 'T');
  return trimmed.replace(/(?:Z|[+-]\d{2}:?\d{2})$/, '').slice(0, 19);
}

function parseUtcTimelineDateTime(value: string): Date {
  return new Date(`${normalizeTimelineDateTime(value)}Z`);
}

function timelineDateTimesEqual(left: string | null, right: string | null): boolean {
  if (!left || !right) return left === right;
  return normalizeTimelineDateTime(left) === normalizeTimelineDateTime(right);
}

function getLogScaledHeightPercent(value: number, maxValue: number): number {
  if (value <= 0 || maxValue <= 0) return 0;
  return (Math.log1p(value) / Math.log1p(maxValue)) * 100;
}

// How many bars of the minimum width fit a chart this wide.
function maxBarsForWidth(width: number): number {
  const availableWidth = Math.max(0, width - HISTOGRAM_HORIZONTAL_PADDING);
  return Math.max(
    1,
    Math.floor(
      (availableWidth + HISTOGRAM_BAR_GAP)
        / (MIN_HISTOGRAM_BAR_WIDTH + HISTOGRAM_BAR_GAP),
    ),
  );
}

// The start of the bucket after the one that starts at `start`.
function getNextBucketStart(start: Date, bucketSize: string): Date {
  const date = new Date(start);
  switch (bucketSize) {
    case 'minute':
      date.setUTCMinutes(date.getUTCMinutes() + 1);
      break;
    case 'hour':
      date.setUTCHours(date.getUTCHours() + 1);
      break;
    case 'week':
      date.setUTCDate(date.getUTCDate() + 7);
      break;
    case 'month':
      date.setUTCMonth(date.getUTCMonth() + 1);
      break;
    case 'year':
      date.setUTCFullYear(date.getUTCFullYear() + 1);
      break;
    default:
      date.setUTCDate(date.getUTCDate() + 1);
  }
  return date;
}

function getBucketRangeEnd(bucketTime: string, bucketSize: string): Date {
  const date = getNextBucketStart(parseUtcTimelineDateTime(bucketTime), bucketSize);
  date.setUTCSeconds(date.getUTCSeconds() - 1);
  return date;
}

function emptyCountBucket(bucket: string): TimeBucket {
  return { bucket, total: 0, type_counts: {}, hostname_counts: {}, max_score: 0 };
}

function emptyScoreBucket(bucket: string): ScoreBucket {
  return { bucket, max_score: 0, sum_score: 0, count: 0, hostname_counts: {} };
}

// The start of the bucket that holds `time`, as the server buckets it: in UTC,
// with weeks from Monday.
function getBucketStart(time: Date, bucketSize: string): Date {
  const date = new Date(time);
  date.setUTCSeconds(0, 0);
  switch (bucketSize) {
    case 'minute':
      break;
    case 'hour':
      date.setUTCMinutes(0);
      break;
    case 'week':
      date.setUTCHours(0, 0);
      date.setUTCDate(date.getUTCDate() - ((date.getUTCDay() + 6) % 7));
      break;
    case 'month':
      date.setUTCHours(0, 0);
      date.setUTCDate(1);
      break;
    case 'year':
      date.setUTCHours(0, 0);
      date.setUTCMonth(0, 1);
      break;
    default:
      date.setUTCHours(0, 0);
  }
  return date;
}

// The server returns only the buckets that hold timeline points. The chart
// draws the empty buckets between them too, and from the start to the end of
// a range the investigator set, so each bar keeps its place in time and a
// quiet stretch shows as one. When the bars would not fit the chart, or a
// bucket time cannot be read, it draws the server's buckets.
function withEmptyBuckets<T extends { bucket: string }>(
  buckets: T[],
  bucketSize: string,
  maxBars: number,
  emptyBucket: (bucket: string) => T,
  rangeFrom: string | null,
  rangeTo: string | null,
): T[] {
  if (buckets.length === 0) return buckets;
  const times = buckets.map((bucket) => parseUtcTimelineDateTime(bucket.bucket).getTime());
  if (!times.every(Number.isFinite)) return buckets;
  const rangeBucket = (value: string | null) => (
    value ? getBucketStart(parseUtcTimelineDateTime(value), bucketSize).getTime() : Number.NaN
  );
  const fromBucket = rangeBucket(rangeFrom);
  const toBucket = rangeBucket(rangeTo);
  const firstSlot = Number.isFinite(fromBucket) ? Math.min(times[0], fromBucket) : times[0];
  const lastBucket = times[times.length - 1];
  const lastSlot = Number.isFinite(toBucket) ? Math.max(lastBucket, toBucket) : lastBucket;

  const filled: T[] = [];
  let slot = new Date(firstSlot);
  let index = 0;
  while (index < buckets.length || slot.getTime() <= lastSlot) {
    if (filled.length >= maxBars) return buckets;
    if (index < buckets.length && times[index] <= slot.getTime()) {
      filled.push(buckets[index]);
      slot = getNextBucketStart(new Date(times[index]), bucketSize);
      index += 1;
    } else {
      filled.push(emptyBucket(slot.toISOString().replace('.000Z', 'Z')));
      slot = getNextBucketStart(slot, bucketSize);
    }
  }
  return filled.length === buckets.length ? buckets : filled;
}

function CountBucketTooltip({
  bucket,
  totalBucket,
  bucketSize,
  comparedHostnames,
  includeOther,
}: {
  bucket: TimeBucket;
  totalBucket: TimeBucket;
  bucketSize: string;
  comparedHostnames: string[];
  includeOther: boolean;
}) {
  const typeCounts = Object.entries(bucket.type_counts || {})
    .sort(([, left], [, right]) => right - left);
  const visibleTypes = typeCounts.slice(0, 5);
  const remainingTypes = typeCounts.length - visibleTypes.length;

  return (
    <Stack gap={4} miw={190}>
      <Text size="xs" fw={600} c="gray.0">
        {formatBucketLabel(bucket.bucket, bucketSize)}
      </Text>
      <Text size="xs" c="gray.3">
        {totalBucket.total !== bucket.total
          ? `${bucket.total.toLocaleString()} selected / ${totalBucket.total.toLocaleString()} total`
          : `${bucket.total.toLocaleString()} timeline point${bucket.total === 1 ? '' : 's'}`}
      </Text>
      <Group gap="md" justify="space-between" wrap="nowrap">
        <Text size="xs" c="gray.3">Highest score</Text>
        <Text size="xs" c="gray.1" ff="monospace">
          {Math.round(bucket.max_score || 0)}
        </Text>
      </Group>
      {visibleTypes.map(([type, count]) => (
        <Group key={type} gap="xs" justify="space-between" wrap="nowrap">
          <Group gap={6} wrap="nowrap" style={{ minWidth: 0 }}>
            <Box
              style={{
                width: 8,
                height: 8,
                flexShrink: 0,
                borderRadius: 2,
                background: getObjectTypeColor(type),
              }}
            />
            <Text size="xs" c="gray.2" truncate>
              {type}
            </Text>
          </Group>
          <Text size="xs" c="gray.3" ff="monospace">
            {count.toLocaleString()}
          </Text>
        </Group>
      ))}
      {remainingTypes > 0 && (
        <Text size="xs" c="gray.5">
          +{remainingTypes} more object type{remainingTypes === 1 ? '' : 's'}
        </Text>
      )}
      <HostBreakdown
        counts={bucket.hostname_counts}
        comparedHostnames={comparedHostnames}
        includeOther={includeOther}
      />
    </Stack>
  );
}

function ScoreBucketTooltip({
  bucket,
  totalBucket,
  bucketSize,
  comparedHostnames,
  includeOther,
}: {
  bucket: ScoreBucket;
  totalBucket: ScoreBucket;
  bucketSize: string;
  comparedHostnames: string[];
  includeOther: boolean;
}) {
  return (
    <Stack gap={4} miw={170}>
      <Text size="xs" fw={600} c="gray.0">
        {formatBucketLabel(bucket.bucket, bucketSize)}
      </Text>
      <Group gap="md" justify="space-between" wrap="nowrap">
        <Text size="xs" c="gray.3">{totalBucket.count !== bucket.count ? 'Selected / total' : 'Timeline points'}</Text>
        <Text size="xs" c="gray.1" ff="monospace">
          {totalBucket.count !== bucket.count
            ? `${bucket.count.toLocaleString()} / ${totalBucket.count.toLocaleString()}`
            : bucket.count.toLocaleString()}
        </Text>
      </Group>
      <Group gap="md" justify="space-between" wrap="nowrap">
        <Text size="xs" c="gray.3">Score sum</Text>
        <Text size="xs" c="gray.1" ff="monospace">
          {Math.round(bucket.sum_score).toLocaleString()}
        </Text>
      </Group>
      <Group gap="md" justify="space-between" wrap="nowrap">
        <Text size="xs" c="gray.3">Highest score</Text>
        <Text size="xs" c="gray.1" ff="monospace">
          {Math.round(bucket.max_score)}
        </Text>
      </Group>
      {getThorScoreBand(bucket.max_score) === 'unscored' && (
        <Text size="xs" c="gray.5">No score above 20 in this bucket</Text>
      )}
      <HostBreakdown
        counts={bucket.hostname_counts}
        comparedHostnames={comparedHostnames}
        includeOther={includeOther}
        scoreMode
      />
    </Stack>
  );
}

// What one bar shows. It depends only on the loaded buckets and the display
// options, so dragging a selection or moving focus does not rebuild it.
type HistogramBarModel = {
  key: string;
  ariaLabel: string;
  baselineHeight: string;
  baselineMinHeight: number;
  baselineOpacity: number;
  height: string;
  minHeight: number;
  color: string;
  hostStrip: Array<{ key: string; count: number; color: string }>;
} & (
  | { mode: 'count'; bucket: TimeBucket; totalBucket: TimeBucket }
  | { mode: 'score'; bucket: ScoreBucket; totalBucket: ScoreBucket }
);

interface HistogramBarProps {
  model: HistogramBarModel;
  index: number;
  width: number;
  tabbable: boolean;
  selected: boolean;
  dimmed: boolean;
  dragging: boolean;
  bucketSize: string;
  comparedHostnames: string[];
  includeOther: boolean;
  registerBucket: (index: number, node: HTMLDivElement | null) => void;
  onFocusBucket: (index: number) => void;
  onBucketKeyDown: (event: React.KeyboardEvent<HTMLDivElement>, index: number) => void;
}

// A histogram can hold more than a thousand bars. Each one re-renders only when
// its own props change, such as entering the selection or becoming tabbable.
const HistogramBar = memo(function HistogramBar({
  model,
  index,
  width,
  tabbable,
  selected,
  dimmed,
  dragging,
  bucketSize,
  comparedHostnames,
  includeOther,
  registerBucket,
  onFocusBucket,
  onBucketKeyDown,
}: HistogramBarProps) {
  return (
    <Tooltip
      label={model.mode === 'count' ? (
        <CountBucketTooltip
          bucket={model.bucket}
          totalBucket={model.totalBucket}
          bucketSize={bucketSize}
          comparedHostnames={comparedHostnames}
          includeOther={includeOther}
        />
      ) : (
        <ScoreBucketTooltip
          bucket={model.bucket}
          totalBucket={model.totalBucket}
          bucketSize={bucketSize}
          comparedHostnames={comparedHostnames}
          includeOther={includeOther}
        />
      )}
      position="top"
      withArrow
      openDelay={100}
      events={BUCKET_TOOLTIP_EVENTS}
      color="dark.8"
      styles={{ tooltip: { border: '1px solid var(--mantine-color-dark-4)' } }}
    >
      <Box
        ref={(node) => registerBucket(index, node)}
        data-timeline-bucket={index}
        role="button"
        tabIndex={tabbable ? 0 : -1}
        aria-label={model.ariaLabel}
        onFocus={() => onFocusBucket(index)}
        onKeyDown={(event) => onBucketKeyDown(event, index)}
        style={{
          width,
          flexShrink: 0,
          height: '100%',
          position: 'relative',
          opacity: selected ? 1 : dimmed ? 0.3 : 0.8,
          transition: dragging ? 'none' : 'opacity 0.15s',
        }}
      >
        <Box
          aria-hidden="true"
          style={{
            position: 'absolute',
            left: 0,
            right: 0,
            bottom: 0,
            height: model.baselineHeight,
            minHeight: model.baselineMinHeight,
            background: 'var(--mantine-color-dark-3)',
            opacity: model.baselineOpacity,
            borderRadius: '2px 2px 0 0',
          }}
        />
        <Box
          style={{
            position: 'absolute',
            left: 0,
            right: 0,
            bottom: 0,
            height: model.height,
            minHeight: model.minHeight,
            background: model.color,
            borderRadius: '2px 2px 0 0',
            outline: selected ? SELECTED_BAR_OUTLINE : 'none',
            overflow: 'hidden',
          }}
        >
          {model.hostStrip.length > 0 ? (
            <Box
              aria-hidden="true"
              style={{
                position: 'absolute',
                left: 0,
                right: 0,
                bottom: 0,
                height: HOST_BREAKDOWN_HEIGHT,
                display: 'flex',
              }}
            >
              {model.hostStrip.map((entry) => (
                <Box key={entry.key} style={{ flex: entry.count, background: entry.color }} />
              ))}
            </Box>
          ) : null}
        </Box>
      </Box>
    </Tooltip>
  );
});

export function TimelineHistogram({
  buckets,
  scoreBuckets,
  baselineBuckets,
  baselineScoreBuckets,
  bucketSize,
  bucketSizeOverride,
  bucketSizeAvailability,
  onBucketSizeChange,
  onMaxBucketsChange,
  histogramMode,
  onHistogramModeChange,
  loading,
  error,
  onRetry,
  from,
  to,
  onDateRangeChange,
  brushSelection,
  onBrushSelectionChange,
  canNavigateSelectionBack,
  canNavigateSelectionForward,
  onNavigateSelectionBack,
  onNavigateSelectionForward,
  caseMinDate,
  caseMaxDate,
  fullCaseRange,
  configuredRangeExcludedCount,
  configuredRangeCountLoading,
  availableHostnames,
  comparedHostnames,
  onComparedHostnamesChange,
  onReset,
}: TimelineHistogramProps) {
  const [histogramHeight, setHistogramHeight] = useLocalStorage({
    key: 'thor-lens:histogram-height:v1',
    defaultValue: 120,
  });
  const [isResizing, setIsResizing] = useState(false);
  const [containerWidth, setContainerWidth] = useState(800);
  const [focusedBucketIndex, setFocusedBucketIndex] = useState(0);
  const [presetAnchorTimestamp, setPresetAnchorTimestamp] = useState<string | null>(null);
  const [hostComparisonOpened, setHostComparisonOpened] = useState(false);
  const [hostComparisonSearch, setHostComparisonSearch] = useState('');
  const histogramContainerRef = useRef<HTMLDivElement>(null);
  const bucketRefs = useRef<Array<HTMLDivElement | null>>([]);
  
  // Brush selection state
  const [isDragging, setIsDragging] = useState(false);
  const [dragStartIndex, setDragStartIndex] = useState<number | null>(null);
  const [dragEndIndex, setDragEndIndex] = useState<number | null>(null);
  
  // Track container width for responsive bar sizing
  useEffect(() => {
    const container = histogramContainerRef.current;
    if (!container) return;

    const resizeObserver = new ResizeObserver((entries) => {
      for (const entry of entries) {
        const width = entry.contentRect.width;
        setContainerWidth(width);
        onMaxBucketsChange(maxBarsForWidth(width));
      }
    });

    resizeObserver.observe(container);
    return () => resizeObserver.disconnect();
  }, [onMaxBucketsChange]);

  const countBucketsByTime = useMemo(
    () => new Map(buckets.map((bucket) => [bucket.bucket, bucket])),
    [buckets],
  );
  const scoreBucketsByTime = useMemo(
    () => new Map(scoreBuckets.map((bucket) => [bucket.bucket, bucket])),
    [scoreBuckets],
  );
  const maxBars = maxBarsForWidth(containerWidth);
  const displayCountBuckets = useMemo(
    () => withEmptyBuckets(
      baselineBuckets.length > 0 ? baselineBuckets : buckets,
      bucketSize,
      maxBars,
      emptyCountBucket,
      from,
      to,
    ),
    [baselineBuckets, bucketSize, buckets, from, maxBars, to],
  );
  const displayScoreBuckets = useMemo(
    () => withEmptyBuckets(
      baselineScoreBuckets.length > 0 ? baselineScoreBuckets : scoreBuckets,
      bucketSize,
      maxBars,
      emptyScoreBucket,
      from,
      to,
    ),
    [baselineScoreBuckets, bucketSize, from, maxBars, scoreBuckets, to],
  );
  const hasCountBaseline = baselineBuckets.length > 0;
  const hasScoreBaseline = baselineScoreBuckets.length > 0;

  const maxCount = useMemo(
    () => Math.max(...displayCountBuckets.map(b => b.total || 0), 1),
    [displayCountBuckets],
  );

  const maxScoreSum = useMemo(
    () => Math.max(...displayScoreBuckets.map(b => b.sum_score || 0), 1),
    [displayScoreBuckets],
  );

  // Current buckets and bar count based on mode
  const currentBuckets = histogramMode === 'count' ? displayCountBuckets : displayScoreBuckets;
  const effectiveComparedHostnames = useMemo(() => {
    if (availableHostnames.length <= 1) return [];
    const available = new Set(availableHostnames);
    return [...new Set(comparedHostnames)]
      .filter((hostname) => available.has(hostname))
      .slice(0, MAX_COMPARED_HOSTS);
  }, [availableHostnames, comparedHostnames]);
  const comparedHostnameSet = useMemo(
    () => new Set(effectiveComparedHostnames),
    [effectiveComparedHostnames],
  );
  const comparisonHasOtherHosts = availableHostnames.some(
    (hostname) => !comparedHostnameSet.has(hostname),
  );
  const showHostBreakdown = histogramMode === 'count'
    && effectiveComparedHostnames.length > 0;
  const filteredComparisonHostnames = useMemo(() => {
    const query = hostComparisonSearch.trim().toLowerCase();
    if (!query) return availableHostnames;
    return availableHostnames.filter((hostname) => hostname.toLowerCase().includes(query));
  }, [availableHostnames, hostComparisonSearch]);
  const toggleComparedHostname = useCallback((hostname: string, checked: boolean) => {
    if (checked) {
      if (effectiveComparedHostnames.length >= MAX_COMPARED_HOSTS) return;
      onComparedHostnamesChange([...effectiveComparedHostnames, hostname]);
      return;
    }
    onComparedHostnamesChange(
      effectiveComparedHostnames.filter((candidate) => candidate !== hostname),
    );
  }, [effectiveComparedHostnames, onComparedHostnamesChange]);
  const tabbableBucketIndex = currentBuckets.length === 0
    ? 0
    : Math.min(focusedBucketIndex, currentBuckets.length - 1);

  useEffect(() => {
    bucketRefs.current.length = currentBuckets.length;
    setFocusedBucketIndex((current) => (
      currentBuckets.length === 0 ? 0 : Math.min(current, currentBuckets.length - 1)
    ));
  }, [currentBuckets.length]);

  useEffect(() => {
    setFocusedBucketIndex(0);
  }, [histogramMode]);
  // Once a brush selection becomes the visible range, it is no longer an
  // active selection within the chart. Keeping it highlighted would outline
  // every newly loaded bucket after zooming.
  const activeBrushSelection = useMemo(() => {
    if (!brushSelection) return null;
    if (
      timelineDateTimesEqual(brushSelection.from, from) &&
      timelineDateTimesEqual(brushSelection.to, to)
    ) {
      return null;
    }
    return brushSelection;
  }, [brushSelection, from, to]);
  const chartEventCount = useMemo(
    () => histogramMode === 'count'
      ? buckets.reduce((sum, bucket) => sum + (bucket.total || 0), 0)
      : scoreBuckets.reduce((sum, bucket) => sum + (bucket.count || 0), 0),
    [buckets, histogramMode, scoreBuckets],
  );
  const baselineEventCount = useMemo(
    () => histogramMode === 'count'
      ? displayCountBuckets.reduce((sum, bucket) => sum + (bucket.total || 0), 0)
      : displayScoreBuckets.reduce((sum, bucket) => sum + (bucket.count || 0), 0),
    [displayCountBuckets, displayScoreBuckets, histogramMode],
  );
  const baselineVisible = histogramMode === 'count' ? hasCountBaseline : hasScoreBaseline;

  const bucketSizeOptions = useMemo(
    () => BUCKET_SIZE_OPTIONS.map((option) => {
      if (option.value === 'auto') {
        const automaticUnit = BUCKET_SIZE_LABELS[bucketSize as BucketSizeOption] || bucketSize;
        return { ...option, label: `Auto · ${automaticUnit}` };
      }
      const disabled = !bucketSizeAvailability[option.value as ConcreteBucketSize];
      return {
        ...option,
        disabled,
        label: disabled ? `${option.label} — zoom in` : option.label,
      };
    }),
    [bucketSize, bucketSizeAvailability],
  );

  const handleResizeStart = (e: React.MouseEvent) => {
    e.preventDefault();
    const startY = e.clientY;
    const startHeight = histogramHeight;

    const handleMove = (moveEvent: MouseEvent) => {
      const delta = moveEvent.clientY - startY;
      setHistogramHeight(Math.max(40, Math.min(300, startHeight + delta)));
    };

    const handleUp = () => {
      setIsResizing(false);
      document.removeEventListener('mousemove', handleMove);
      document.removeEventListener('mouseup', handleUp);
    };

    setIsResizing(true);
    document.addEventListener('mousemove', handleMove);
    document.addEventListener('mouseup', handleUp);
  };

  const adjustHistogramHeight = useCallback((delta: number) => {
    setHistogramHeight((height) => Math.max(40, Math.min(300, height + delta)));
  }, [setHistogramHeight]);

  useEffect(() => {
    if (from || to || currentBuckets.length === 0) return;
    const lastBucket = currentBuckets[currentBuckets.length - 1];
    // A week, month or year bar can end long after the latest evidence, so
    // count back from the latest timestamp inside the last bar. Without it,
    // use the case's latest timestamp unless it lies beyond the last bar (a
    // far-future outlier), which keeps the end of the last bar.
    const latestInBucket = lastBucket.latest_ts ? new Date(lastBucket.latest_ts).getTime() : Number.NaN;
    const lastBucketEnd = getBucketRangeEnd(lastBucket.bucket, bucketSize).getTime();
    const latestEvidence = caseMaxDate ? new Date(caseMaxDate).getTime() : Number.NaN;
    let anchor = lastBucketEnd;
    if (Number.isFinite(latestInBucket)) {
      anchor = latestInBucket;
    } else if (Number.isFinite(latestEvidence)) {
      anchor = Math.min(lastBucketEnd, latestEvidence);
    }
    setPresetAnchorTimestamp(new Date(anchor).toISOString());
  }, [bucketSize, caseMaxDate, currentBuckets, from, to]);

  const presetAnchor = useMemo(
    () => presetAnchorTimestamp ? new Date(presetAnchorTimestamp) : new Date(),
    [presetAnchorTimestamp],
  );

  // Presets use complete UTC calendar days relative to the latest case evidence.
  const setLastDays = (days: number) => {
    const end = new Date(Date.UTC(
      presetAnchor.getUTCFullYear(),
      presetAnchor.getUTCMonth(),
      presetAnchor.getUTCDate(),
      23,
      59,
      59,
    ));
    const start = new Date(end);
    start.setUTCDate(start.getUTCDate() - (days - 1));
    start.setUTCHours(0, 0, 0, 0);
    onDateRangeChange(formatUtcFilterDateTime(start), formatUtcInclusiveRangeEnd(end));
  };

  const setLast3Months = () => {
    const end = new Date(Date.UTC(
      presetAnchor.getUTCFullYear(),
      presetAnchor.getUTCMonth(),
      presetAnchor.getUTCDate(),
      23,
      59,
      59,
    ));
    const start = new Date(end);
    start.setUTCMonth(start.getUTCMonth() - 3);
    start.setUTCHours(0, 0, 0, 0);
    onDateRangeChange(formatUtcFilterDateTime(start), formatUtcInclusiveRangeEnd(end));
  };

  // Calculate bar width based on bucket count and container width
  // Bars should scale proportionally with available space
  const barWidth = useMemo(() => {
    const count = currentBuckets.length;
    if (count === 0) return 16;
    
    // Available width minus gaps (1px per gap)
    const availableWidth = containerWidth - HISTOGRAM_HORIZONTAL_PADDING;
    const gaps = (count - 1) * HISTOGRAM_BAR_GAP;
    const widthPerBar = (availableWidth - gaps) / count;
    
    // Clamp between 2px and 24px
    return Math.max(
      MIN_HISTOGRAM_BAR_WIDTH,
      Math.min(MAX_HISTOGRAM_BAR_WIDTH, widthPerBar),
    );
  }, [currentBuckets.length, containerWidth]);
  // The width the bars take up, centred in the chart.
  const barsWidth = currentBuckets.length * barWidth
    + Math.max(0, currentBuckets.length - 1) * HISTOGRAM_BAR_GAP;

  const barModels = useMemo((): HistogramBarModel[] => {
    if (histogramMode === 'count') {
      // Count mode: bar height is event count; color is highest severity in the bucket.
      return displayCountBuckets.map((totalBucket) => {
        const bucket = hasCountBaseline
          ? countBucketsByTime.get(totalBucket.bucket) || emptyCountBucket(totalBucket.bucket)
          : totalBucket;
        return {
          mode: 'count',
          bucket,
          totalBucket,
          key: totalBucket.bucket,
          ariaLabel: `${formatBucketLabel(totalBucket.bucket, bucketSize)}, ${bucket.total.toLocaleString()} selected of ${totalBucket.total.toLocaleString()} total timeline points, highest selected score ${Math.round(bucket.max_score || 0)}, ${hostAccessibleSummary(bucket.hostname_counts, effectiveComparedHostnames, comparisonHasOtherHosts)}`,
          baselineHeight: `${getLogScaledHeightPercent(totalBucket.total, maxCount)}%`,
          baselineMinHeight: totalBucket.total > 0 ? 4 : 0,
          baselineOpacity: hasCountBaseline ? 0.28 : 0,
          height: `${getLogScaledHeightPercent(bucket.total, maxCount)}%`,
          minHeight: bucket.total > 0
            ? (showHostBreakdown ? HOST_BREAKDOWN_HEIGHT + 2 : 4)
            : 0,
          color: getSeverityBarColor(bucket.max_score || 0),
          hostStrip: showHostBreakdown
            ? comparedHostComposition(
                bucket.hostname_counts,
                effectiveComparedHostnames,
                comparisonHasOtherHosts,
              ).filter((entry) => entry.count > 0)
            : [],
        };
      });
    }
    // Score mode: bar height is summed score; color is highest severity in the bucket.
    return displayScoreBuckets.map((totalBucket) => {
      const bucket = hasScoreBaseline
        ? scoreBucketsByTime.get(totalBucket.bucket) || emptyScoreBucket(totalBucket.bucket)
        : totalBucket;
      return {
        mode: 'score',
        bucket,
        totalBucket,
        key: totalBucket.bucket,
        ariaLabel: `${formatBucketLabel(totalBucket.bucket, bucketSize)}, ${bucket.count.toLocaleString()} selected of ${totalBucket.count.toLocaleString()} total timeline points, selected score ${Math.round(bucket.sum_score).toLocaleString()}, highest selected score ${Math.round(bucket.max_score)}, host distribution is based on timeline-point counts, ${hostAccessibleSummary(bucket.hostname_counts, effectiveComparedHostnames, comparisonHasOtherHosts)}`,
        baselineHeight: `${getLogScaledHeightPercent(totalBucket.sum_score, maxScoreSum)}%`,
        baselineMinHeight: totalBucket.count > 0 ? 4 : 0,
        baselineOpacity: hasScoreBaseline ? 0.28 : 0,
        height: `${getLogScaledHeightPercent(bucket.sum_score, maxScoreSum)}%`,
        minHeight: bucket.count > 0 ? 4 : 0,
        color: getSeverityBarColor(bucket.max_score),
        hostStrip: [],
      };
    });
  }, [
    bucketSize,
    comparisonHasOtherHosts,
    countBucketsByTime,
    displayCountBuckets,
    displayScoreBuckets,
    effectiveComparedHostnames,
    hasCountBaseline,
    hasScoreBaseline,
    histogramMode,
    maxCount,
    maxScoreSum,
    scoreBucketsByTime,
    showHostBreakdown,
  ]);

  const registerBucket = useCallback((index: number, node: HTMLDivElement | null) => {
    bucketRefs.current[index] = node;
  }, []);

  // Get bucket end time based on bucket size
  const getBucketEndTime = useCallback((bucketTime: string): string => {
    return formatUtcInclusiveRangeEnd(getBucketRangeEnd(bucketTime, bucketSize));
  }, [bucketSize]);

  // Calculate bucket index from mouse X position, accounting for centered bars
  // when a short range does not need the full histogram width.
  const getBucketIndexFromMouseX = useCallback((e: React.MouseEvent) => {
    const container = histogramContainerRef.current;
    if (!container || currentBuckets.length === 0) return 0;
    
    const rect = container.getBoundingClientRect();
    const padding = HISTOGRAM_HORIZONTAL_PADDING / 2;
    const gap = HISTOGRAM_BAR_GAP;
    const availableWidth = rect.width - HISTOGRAM_HORIZONTAL_PADDING;
    const contentLeft = padding + Math.max(0, (availableWidth - barsWidth) / 2);
    const x = e.clientX - rect.left - contentLeft;
    const index = Math.floor(x / (barWidth + gap));
    
    // Clamp to valid range
    return Math.max(0, Math.min(currentBuckets.length - 1, index));
  }, [currentBuckets.length, barWidth, barsWidth]);

  // Handle brush selection mouse events - now works on container level
  const handleContainerMouseDown = useCallback((e: React.MouseEvent) => {
    // Only start brush on left mouse button
    if (e.button !== 0) return;
    e.preventDefault();
    
    const index = getBucketIndexFromMouseX(e);
    setIsDragging(true);
    setDragStartIndex(index);
    setDragEndIndex(index);
  }, [getBucketIndexFromMouseX]);

  const handleContainerMouseMove = useCallback((e: React.MouseEvent) => {
    if (isDragging) {
      setDragEndIndex(getBucketIndexFromMouseX(e));
    }
  }, [isDragging, getBucketIndexFromMouseX]);

  const getSelectionTimes = useCallback((startIdx: number, endIdx: number) => {
    const startBucket = currentBuckets[startIdx];
    const endBucket = currentBuckets[endIdx];
    if (!startBucket || !endBucket) {
      return null;
    }

    // The first and last bars can reach past the active range while counting
    // only the events inside it, so keep the selection to that range: a
    // selection never widens the view. The range bound wins a tie at second
    // precision because bucket starts are whole seconds and bucket ends reach
    // the last nanosecond of their second.
    const bucketFrom = normalizeTimelineDateTime(startBucket.bucket);
    const bucketTo = getBucketEndTime(endBucket.bucket);
    const fromTime = from
      && parseUtcTimelineDateTime(from).getTime() >= parseUtcTimelineDateTime(bucketFrom).getTime()
      ? from
      : bucketFrom;
    const toTime = to
      && parseUtcTimelineDateTime(to).getTime() <= parseUtcTimelineDateTime(bucketTo).getTime()
      ? to
      : bucketTo;

    return { from: fromTime, to: toTime };
  }, [currentBuckets, from, getBucketEndTime, to]);

  const handleBucketKeyDown = useCallback((
    event: React.KeyboardEvent<HTMLDivElement>,
    index: number,
  ) => {
    let nextIndex = index;
    if (event.key === 'ArrowRight') nextIndex = Math.min(currentBuckets.length - 1, index + 1);
    if (event.key === 'ArrowLeft') nextIndex = Math.max(0, index - 1);
    if (event.key === 'Home') nextIndex = 0;
    if (event.key === 'End') nextIndex = currentBuckets.length - 1;

    if (nextIndex !== index) {
      event.preventDefault();
      setFocusedBucketIndex(nextIndex);
      bucketRefs.current[nextIndex]?.focus();
      return;
    }

    if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      const selection = getSelectionTimes(index, index);
      if (selection) onBrushSelectionChange(selection);
    }

    if (event.key === 'Escape') {
      event.preventDefault();
      onBrushSelectionChange(null);
    }
  }, [currentBuckets.length, getSelectionTimes, onBrushSelectionChange]);

  const handleBrushEnd = useCallback(() => {
    if (isDragging && dragStartIndex !== null && dragEndIndex !== null) {
      const startIdx = Math.min(dragStartIndex, dragEndIndex);
      const endIdx = Math.max(dragStartIndex, dragEndIndex);

      const selection = getSelectionTimes(startIdx, endIdx);
      if (selection) {
        onBrushSelectionChange(selection);
      }
    }
    
    setIsDragging(false);
    setDragStartIndex(null);
    setDragEndIndex(null);
  }, [isDragging, dragStartIndex, dragEndIndex, getSelectionTimes, onBrushSelectionChange]);

  // Clear selection on double-click
  const handleDoubleClick = useCallback(() => {
    onBrushSelectionChange(null);
  }, [onBrushSelectionChange]);

  // Calculate which buckets are selected
  const getSelectionRange = useCallback(() => {
    // If actively dragging, use drag indices
    if (isDragging && dragStartIndex !== null && dragEndIndex !== null) {
      return {
        startIdx: Math.min(dragStartIndex, dragEndIndex),
        endIdx: Math.max(dragStartIndex, dragEndIndex),
      };
    }
    
    // If we have a brush selection, find matching bucket indices
    if (activeBrushSelection && currentBuckets.length > 0) {
      const brushFrom = parseUtcTimelineDateTime(activeBrushSelection.from).getTime();
      const brushTo = parseUtcTimelineDateTime(activeBrushSelection.to).getTime();
      
      let startIdx = -1;
      let endIdx = -1;
      
      for (let i = 0; i < currentBuckets.length; i++) {
        const bucketTime = parseUtcTimelineDateTime(currentBuckets[i].bucket).getTime();
        const bucketEnd = parseUtcTimelineDateTime(getBucketEndTime(currentBuckets[i].bucket)).getTime();
        
        if (startIdx === -1 && bucketEnd > brushFrom) {
          startIdx = i;
        }
        if (bucketTime < brushTo) {
          endIdx = i;
        }
      }
      
      if (startIdx !== -1 && endIdx !== -1) {
        return { startIdx, endIdx };
      }
    }
    
    return null;
  }, [isDragging, dragStartIndex, dragEndIndex, activeBrushSelection, currentBuckets, getBucketEndTime]);

  const selectionRange = getSelectionRange();
  const hasSelection = selectionRange !== null || activeBrushSelection !== null;

  // Format duration for display. The end is inclusive through its last second,
  // so the span runs to the start of the next one: one day bar reads "1 day".
  const formatDuration = useCallback((fromStr: string, toStr: string): string => {
    const fromDate = parseUtcTimelineDateTime(fromStr);
    const toDate = parseUtcTimelineDateTime(toStr);
    const diffMs = toDate.getTime() + 1000 - fromDate.getTime();
    
    const minutes = Math.floor(diffMs / 60000);
    const hours = Math.floor(minutes / 60);
    const days = Math.floor(hours / 24);
    
    if (days > 0) {
      return days === 1 ? '1 day' : `${days} days`;
    }
    if (hours > 0) {
      return hours === 1 ? '1 hour' : `${hours} hours`;
    }
    return minutes <= 1 ? '1 minute' : `${minutes} minutes`;
  }, []);

  // Get current brush selection times (from drag or committed selection)
  const getCurrentSelectionTimes = useCallback(() => {
    if (isDragging && dragStartIndex !== null && dragEndIndex !== null) {
      const startIdx = Math.min(dragStartIndex, dragEndIndex);
      const endIdx = Math.max(dragStartIndex, dragEndIndex);
      const selection = getSelectionTimes(startIdx, endIdx);
      if (selection) {
        return selection;
      }
    }
    return activeBrushSelection;
  }, [isDragging, dragStartIndex, dragEndIndex, getSelectionTimes, activeBrushSelection]);

  const histogramInteractive = !loading && !error;
  const currentSelection = histogramInteractive ? getCurrentSelectionTimes() : null;
  const caseRangeAvailable = Boolean(caseMinDate && caseMaxDate);
  const caseRangeDescription = caseMinDate && caseMaxDate
    ? `${formatUtcDateTime(caseMinDate)} to ${formatUtcDateTime(caseMaxDate)}`
    : null;
  const configuredDateWindowActive = !fullCaseRange && !from && !to;
  // The first and last bar are named at the edges of the bars, the middle one
  // at their centre (the axis columns), and a single bar at its centre.
  const axisLabels = useMemo(() => {
    if (currentBuckets.length === 0) return [];
    const last = currentBuckets.length - 1;
    const middle = Math.floor(last / 2);
    const placed = last === 0
      ? [{ index: 0, column: 2, align: 'center' as const }]
      : [
          { index: 0, column: 1, align: 'left' as const },
          ...(middle > 0 ? [{ index: middle, column: 2, align: 'center' as const }] : []),
          { index: last, column: 3, align: 'right' as const },
        ];
    return placed.map((placement) => ({
      ...placement,
      label: formatBucketLabel(currentBuckets[placement.index].bucket, bucketSize),
    }));
  }, [currentBuckets, bucketSize]);

  // Add global mouse up listener to handle drag ending outside component
  useEffect(() => {
    const handleGlobalMouseUp = () => {
      if (isDragging) {
        handleBrushEnd();
      }
    };

    document.addEventListener('mouseup', handleGlobalMouseUp);
    return () => document.removeEventListener('mouseup', handleGlobalMouseUp);
  }, [isDragging, handleBrushEnd]);

  return (
    <Box
      px="md"
      py="xs"
      style={{
        background: 'var(--mantine-color-dark-7)',
        borderBottom: '1px solid var(--mantine-color-dark-5)',
      }}
    >
      <Group justify="space-between" gap="xs" mb={6}>
        <Group gap={5}>
          <Text size="xs" fw={600}>Evidence over time</Text>
          {chartEventCount > 0 ? (
            <Text size="xs" c="dimmed">
              · {baselineVisible
                ? `${chartEventCount.toLocaleString()} selected / ${baselineEventCount.toLocaleString()} total`
                : `${chartEventCount.toLocaleString()} timeline ${chartEventCount === 1 ? 'point' : 'points'}`}
            </Text>
          ) : baselineVisible ? (
            <Text size="xs" c="dimmed">· 0 selected / {baselineEventCount.toLocaleString()} total</Text>
          ) : null}
          <Tooltip
            label="Colored bars reflect the active evidence filters; the muted baseline preserves the full timeline context. When Host breakdown is active in Event volume, the strip inside each bar shows each selected host's proportional share; unselected hosts are grouped as Other. Assessments without timeline time and scan activity remain table-only, even when THOR observation times are available."
            multiline
            maw={390}
            withArrow
          >
            <ActionIcon
              size="xs"
              variant="transparent"
              color="gray"
              aria-label="Explain timeline scope"
            >
              <IconInfoCircle size={13} />
            </ActionIcon>
          </Tooltip>
          {availableHostnames.length > MAX_COMPARED_HOSTS ? (
            <Tooltip
              label={effectiveComparedHostnames.length > 0
                ? `The footer strip in each event-volume bar highlights ${effectiveComparedHostnames.length} selected ${effectiveComparedHostnames.length === 1 ? 'host' : 'hosts'}; all remaining hosts are grouped as Other.`
                : `${availableHostnames.length} hosts are in this case. Select up to four hosts to show their proportional share inside the event-volume bars.`}
              multiline
              maw={360}
              withArrow
            >
              <Badge size="sm" variant="outline" color="gray" tt="none">
                {effectiveComparedHostnames.length > 0
                  ? `${effectiveComparedHostnames.length} / ${availableHostnames.length} hosts highlighted`
                  : `${availableHostnames.length} hosts · no breakdown`}
              </Badge>
            </Tooltip>
          ) : null}
          {fullCaseRange && caseRangeDescription ? (
            <Tooltip label={`Full case range: ${caseRangeDescription}`} withArrow>
              <Badge size="sm" variant="light" color="forensicBlue" tt="none">
                Full case range
              </Badge>
            </Tooltip>
          ) : configuredDateWindowActive && caseRangeAvailable && configuredRangeCountLoading ? (
            <Group gap={4} wrap="nowrap" role="status" aria-live="polite">
              <Loader size={10} color="forensicBlue" />
              <Text size="xs" c="dimmed">Checking date-window scope…</Text>
            </Group>
          ) : configuredDateWindowActive && caseRangeAvailable && configuredRangeExcludedCount !== null ? (
            configuredRangeExcludedCount > 0 ? (
              <Tooltip
                label={`${configuredRangeExcludedCount.toLocaleString()} timeline points lie outside the configured date window. Show the full case range: ${caseRangeDescription}.`}
                withArrow
                multiline
                maw={360}
              >
                <Button
                  size="compact-xs"
                  variant="light"
                  color="forensicYellow"
                  onClick={onReset}
                  aria-label={`${configuredRangeExcludedCount.toLocaleString()} timeline points outside the configured date window. Show full case range.`}
                >
                  {configuredRangeExcludedCount.toLocaleString()} outside date window · Show full case
                </Button>
              </Tooltip>
            ) : (
              <Tooltip label="All timeline points are inside the configured date window" withArrow>
                <Badge size="sm" variant="outline" color="gray" tt="none">
                  Configured window covers full case
                </Badge>
              </Tooltip>
            )
          ) : configuredDateWindowActive && caseRangeAvailable && error ? (
            <Tooltip
              label={`The exact outside-window count is unavailable because the timeline failed to load. Show the full case range: ${caseRangeDescription}.`}
              withArrow
              multiline
              maw={360}
            >
              <Button
                size="compact-xs"
                variant="light"
                color="forensicYellow"
                onClick={onReset}
              >
                Configured date window · Show full case
              </Button>
            </Tooltip>
          ) : configuredDateWindowActive && caseRangeAvailable ? (
            <Tooltip
              label={`An exact outside-window count is unavailable for the current view. Show the full usable case range: ${caseRangeDescription}.`}
              withArrow
              multiline
              maw={360}
            >
              <Button
                size="compact-xs"
                variant="light"
                color="forensicYellow"
                onClick={onReset}
                aria-label="Configured date window active. Show full case range."
              >
                Configured date window · Show full case
              </Button>
            </Tooltip>
          ) : null}
        </Group>
        <Group gap={8} visibleFrom="sm">
          <Text size="xs" c="dimmed">
            Height: {histogramMode === 'score' ? 'total score' : 'timeline-point volume'} (log)
          </Text>
          <Text size="xs" c="dimmed">Color: highest score</Text>
          <Group gap={4}>
            {SCORE_COLOR_LEGEND.map(({ color, label }) => (
              <Tooltip key={label} label={`Highest score ${label}`} withArrow>
                <Box
                  aria-label={`Highest score ${label}`}
                  style={{ width: 9, height: 9, borderRadius: 2, background: color }}
                />
              </Tooltip>
            ))}
          </Group>
        </Group>
      </Group>

      {effectiveComparedHostnames.length > 0 ? (
        <Group gap="xs" mb={5} wrap="wrap" aria-label="Host breakdown legend">
          <Text size="xs" c="dimmed">Host breakdown:</Text>
          {effectiveComparedHostnames.map((hostname) => (
            <Group key={hostname} gap={5} wrap="nowrap">
              <Box
                aria-hidden="true"
                style={{
                  width: 8,
                  height: 8,
                  borderRadius: 2,
                  background: getComparisonHostnameColor(hostname, effectiveComparedHostnames),
                }}
              />
              <Text size="xs" ff="monospace" maw={180} truncate title={hostname}>{hostname}</Text>
            </Group>
          ))}
          {comparisonHasOtherHosts ? (
            <Group gap={5} wrap="nowrap">
              <Box
                aria-hidden="true"
                style={{ width: 8, height: 8, borderRadius: 2, background: NEUTRAL_HOST_COLOR }}
              />
              <Text size="xs" c="dimmed">Other hosts</Text>
            </Group>
          ) : null}
          {histogramMode === 'score' ? (
            <Text size="xs" c="dimmed">· proportional host shares are shown in Event volume</Text>
          ) : (
            <Text size="xs" c="dimmed">· strip shows share within each bar</Text>
          )}
        </Group>
      ) : null}

      {/* Histogram with brush selection */}
      <Box
        ref={histogramContainerRef}
        onMouseDown={histogramInteractive ? handleContainerMouseDown : undefined}
        onMouseMove={histogramInteractive ? handleContainerMouseMove : undefined}
        onDoubleClick={histogramInteractive ? handleDoubleClick : undefined}
        style={{
          height: histogramHeight,
          background: 'var(--mantine-color-dark-6)',
          borderRadius: 'var(--mantine-radius-sm)',
          display: 'flex',
          alignItems: 'flex-end',
          justifyContent: 'center',
          gap: HISTOGRAM_BAR_GAP,
          padding: 4,
          overflow: 'hidden',
          position: 'relative',
          cursor: histogramInteractive ? (isDragging ? 'col-resize' : 'crosshair') : 'default',
          userSelect: 'none',
        }}
      >
        {error ? (
          <Group
            h="100%"
            justify="center"
            gap="xs"
            px="xs"
            wrap="nowrap"
            role="alert"
            style={{ minWidth: 0 }}
          >
            <Text size="xs" c="forensicYellow.3" truncate title={error}>
              Timeline could not be loaded
            </Text>
            <Button
              size="compact-xs"
              variant="light"
              color="forensicYellow"
              leftSection={<IconRefresh size={12} />}
              onClick={onRetry}
              style={{ flexShrink: 0 }}
            >
              Retry
            </Button>
          </Group>
        ) : loading && currentBuckets.length === 0 ? (
          <Group h="100%" justify="center" gap="xs" role="status" aria-live="polite">
            <Loader size={13} color="forensicBlue" />
            <Text size="xs" c="dimmed">Loading timeline…</Text>
          </Group>
        ) : currentBuckets.length === 0 ? (
          <Text size="xs" c="dimmed">No timeline points match the active filters</Text>
        ) : (
          barModels.map((model, i) => {
            const selected = selectionRange !== null
              && i >= selectionRange.startIdx
              && i <= selectionRange.endIdx;
            return (
              <HistogramBar
                key={model.key}
                model={model}
                index={i}
                width={barWidth}
                tabbable={tabbableBucketIndex === i}
                selected={selected}
                dimmed={hasSelection && !selected}
                dragging={isDragging}
                bucketSize={bucketSize}
                comparedHostnames={effectiveComparedHostnames}
                includeOther={comparisonHasOtherHosts}
                registerBucket={registerBucket}
                onFocusBucket={setFocusedBucketIndex}
                onBucketKeyDown={handleBucketKeyDown}
              />
            );
          })
        )}
      </Box>

      {/* The axis row has the chart's padding and centres its labels the way
          the chart centres its bars, in a box at least as wide as the bars.
          A selection's range and length show over the labels: the chart
          clips anything drawn outside it. */}
      {axisLabels.length > 0 ? (
        <Box
          style={{
            position: 'relative',
            display: 'flex',
            justifyContent: 'center',
            padding: `0 ${HISTOGRAM_HORIZONTAL_PADDING / 2}px`,
            marginTop: 2,
          }}
        >
          <Box
            style={{
              display: 'grid',
              gridTemplateColumns: 'minmax(0, 1fr) minmax(0, auto) minmax(0, 1fr)',
              columnGap: 8,
              minWidth: Math.min(barsWidth, containerWidth),
              maxWidth: '100%',
            }}
          >
            {axisLabels.map(({ index, label, column, align }) => (
              <Text
                key={index}
                size="xs"
                c="dimmed"
                ff="monospace"
                truncate
                style={{
                  gridColumn: column,
                  textAlign: align,
                  // With an even number of bars the centre lies between two:
                  // the middle label moves under the centre of the one it names.
                  ...(column === 2 && currentBuckets.length % 2 === 0
                    ? { position: 'relative', left: -(barWidth + HISTOGRAM_BAR_GAP) / 2 }
                    : null),
                }}
              >
                {label}
              </Text>
            ))}
          </Box>
          {currentSelection ? (
            <Box
              style={{
                position: 'absolute',
                top: '50%',
                left: '50%',
                transform: 'translate(-50%, -50%)',
                display: 'flex',
                alignItems: 'center',
                gap: 8,
                background: 'var(--mantine-color-forensicBlue-9)',
                border: '1px solid var(--mantine-color-forensicBlue-5)',
                borderRadius: 4,
                padding: '0 8px',
                whiteSpace: 'nowrap',
                pointerEvents: 'none',
                zIndex: 10,
              }}
            >
              <Text size="xs" ff="monospace" c="forensicBlue.2">
                {formatUtcDateTime(currentSelection.from, false)}
              </Text>
              <Box
                style={{
                  background: 'var(--mantine-color-forensicBlue-5)',
                  borderRadius: 4,
                  padding: '0 6px',
                }}
              >
                <Text size="xs" fw={600} c="white">
                  {formatDuration(currentSelection.from, currentSelection.to)}
                </Text>
              </Box>
              <Text size="xs" ff="monospace" c="forensicBlue.2">
                {formatUtcDateTime(currentSelection.to, false)}
              </Text>
            </Box>
          ) : null}
        </Box>
      ) : null}

      {/* Resize handle */}
      <Box
        onMouseDown={handleResizeStart}
        role="separator"
        aria-label="Resize timeline height"
        aria-orientation="horizontal"
        aria-valuemin={40}
        aria-valuemax={300}
        aria-valuenow={histogramHeight}
        tabIndex={0}
        onKeyDown={(event) => {
          if (event.key === 'ArrowUp') {
            event.preventDefault();
            adjustHistogramHeight(-10);
          }
          if (event.key === 'ArrowDown') {
            event.preventDefault();
            adjustHistogramHeight(10);
          }
        }}
        style={{
          height: 4,
          background: isResizing ? 'var(--mantine-color-forensicBlue-5)' : 'var(--mantine-color-dark-5)',
          cursor: 'ns-resize',
          borderRadius: 2,
          marginTop: 2,
          transition: 'background 0.2s',
        }}
        onMouseEnter={(e) => !isResizing && (e.currentTarget.style.background = 'var(--mantine-color-forensicBlue-5)')}
        onMouseLeave={(e) => !isResizing && (e.currentTarget.style.background = 'var(--mantine-color-dark-5)')}
      />

      {/* Timeline controls */}
      <Group mt="xs" gap="xs" align="flex-end" justify="space-between">
        <Group gap="xs" align="flex-end">
          <Stack gap={2}>
            <Text size="xs" c="dimmed">Bar size</Text>
            <Select
              aria-label="Bar size"
              value={bucketSizeOverride}
              onChange={(value) => onBucketSizeChange((value || 'auto') as BucketSizeOption)}
              data={bucketSizeOptions}
              size="xs"
              allowDeselect={false}
              styles={{
                input: {
                  width: 150,
                  fontSize: 12,
                },
              }}
            />
          </Stack>

          <Stack gap={2}>
            <Text size="xs" c="dimmed">View</Text>
            <SegmentedControl
              value={histogramMode}
              onChange={(value) => {
                setFocusedBucketIndex(0);
                onHistogramModeChange(value as HistogramMode);
              }}
              data={[
                {
                  label: (
                    <Group gap={4} wrap="nowrap">
                      <IconChartBar size={12} />
                      <span>Event volume</span>
                    </Group>
                  ),
                  value: 'count',
                },
                {
                  label: (
                    <Group gap={4} wrap="nowrap">
                      <IconFlame size={12} />
                      <span>Total score</span>
                    </Group>
                  ),
                  value: 'score',
                },
              ]}
              size="xs"
              color={histogramMode === 'score' ? 'forensicYellow' : 'forensicBlue'}
            />
          </Stack>

          {availableHostnames.length > 1 ? (
            <Stack gap={2}>
              <Group gap={4} wrap="nowrap">
                <Text size="xs" c="dimmed">Host breakdown</Text>
                <Tooltip
                  label="Select up to four hosts to show their proportional share in the footer strip of each event-volume bar. Unselected hosts are grouped as Other."
                  multiline
                  maw={360}
                  withArrow
                >
                  <IconInfoCircle size={12} color="var(--mantine-color-dimmed)" />
                </Tooltip>
              </Group>
              <Popover
                opened={hostComparisonOpened}
                onChange={(opened) => {
                  setHostComparisonOpened(opened);
                  if (!opened) setHostComparisonSearch('');
                }}
                position="bottom-start"
                width={330}
                shadow="md"
                withArrow
                withinPortal
              >
                <Popover.Target>
                  <Button
                    variant="default"
                    size="xs"
                    onClick={() => setHostComparisonOpened((opened) => !opened)}
                    aria-label={`Choose hosts for breakdown. ${effectiveComparedHostnames.length} of ${availableHostnames.length} hosts selected.`}
                    aria-expanded={hostComparisonOpened}
                    style={{ width: 190, justifyContent: 'space-between' }}
                  >
                    <Group gap={6} wrap="nowrap">
                      {effectiveComparedHostnames.slice(0, MAX_COMPARED_HOSTS).map((hostname) => (
                        <Box
                          key={hostname}
                          aria-hidden="true"
                          style={{
                            width: 7,
                            height: 7,
                            borderRadius: 2,
                            background: getComparisonHostnameColor(
                              hostname,
                              effectiveComparedHostnames,
                            ),
                          }}
                        />
                      ))}
                      <Text size="xs" truncate>
                        {effectiveComparedHostnames.length > 0
                          ? `${effectiveComparedHostnames.length} selected`
                          : 'Select up to 4'}
                      </Text>
                    </Group>
                  </Button>
                </Popover.Target>
                <Popover.Dropdown>
                  <Stack gap="xs">
                    <Box>
                      <Text size="sm" fw={600}>Host breakdown</Text>
                      <Text size="xs" c="dimmed">
                        Select up to four named hosts. Each event-volume bar shows their
                        proportional share; unselected hosts are grouped as Other.
                      </Text>
                    </Box>
                    <TextInput
                      value={hostComparisonSearch}
                      onChange={(event) => setHostComparisonSearch(event.currentTarget.value)}
                      placeholder="Search hosts"
                      aria-label="Search hosts for breakdown"
                      size="xs"
                      autoFocus
                    />
                    <ScrollArea.Autosize mah={220} type="auto">
                      <Stack gap={4}>
                        {filteredComparisonHostnames.length > 0 ? (
                          filteredComparisonHostnames.map((hostname) => {
                            const checked = comparedHostnameSet.has(hostname);
                            const disabled = !checked
                              && effectiveComparedHostnames.length >= MAX_COMPARED_HOSTS;
                            return (
                              <Checkbox
                                key={hostname}
                                checked={checked}
                                disabled={disabled}
                                onChange={(event) => toggleComparedHostname(
                                  hostname,
                                  event.currentTarget.checked,
                                )}
                                label={(
                                  <Group gap={6} wrap="nowrap">
                                    <Box
                                      aria-hidden="true"
                                      style={{
                                        width: 8,
                                        height: 8,
                                        borderRadius: 2,
                                        background: checked
                                          ? getComparisonHostnameColor(
                                            hostname,
                                            effectiveComparedHostnames,
                                          )
                                          : NEUTRAL_HOST_COLOR,
                                      }}
                                    />
                                    <Text size="xs" ff="monospace" truncate>{hostname}</Text>
                                  </Group>
                                )}
                                size="xs"
                              />
                            );
                          })
                        ) : (
                          <Text size="xs" c="dimmed">No matching host</Text>
                        )}
                      </Stack>
                    </ScrollArea.Autosize>
                    <Group justify="space-between" gap="xs">
                      <Text size="xs" c="dimmed">
                        {effectiveComparedHostnames.length} / {MAX_COMPARED_HOSTS} selected
                      </Text>
                      <Button
                        variant="subtle"
                        color="gray"
                        size="compact-xs"
                        disabled={effectiveComparedHostnames.length === 0}
                        onClick={() => onComparedHostnamesChange([])}
                      >
                        Clear
                      </Button>
                    </Group>
                  </Stack>
                </Popover.Dropdown>
              </Popover>
            </Stack>
          ) : null}

          <Group gap={2}>
            <Tooltip label="Back to previous selection" withArrow>
              <ActionIcon
                variant="subtle"
                size={30}
                color="gray"
                disabled={!canNavigateSelectionBack}
                onClick={onNavigateSelectionBack}
                aria-label="Back to previous selection"
              >
                <IconArrowLeft size={16} />
              </ActionIcon>
            </Tooltip>
            <Tooltip label="Forward to next selection" withArrow>
              <ActionIcon
                variant="subtle"
                size={30}
                color="gray"
                disabled={!canNavigateSelectionForward}
                onClick={onNavigateSelectionForward}
                aria-label="Forward to next selection"
              >
                <IconArrowRight size={16} />
              </ActionIcon>
            </Tooltip>
          </Group>

          {brushSelection && (
            <Button
              variant="subtle"
              size="xs"
              color="gray"
              leftSection={<IconX size={14} />}
              onClick={() => onBrushSelectionChange(null)}
            >
              Clear Selection
            </Button>
          )}
        </Group>

        <Stack gap={2}>
          <Text size="xs" c="dimmed">Range</Text>
          <Group gap={4}>
            <Button
              variant="subtle"
              size="xs"
              color="gray"
              onClick={() => setLastDays(2)}
            >
              Last 2 days
            </Button>
            <Button
              variant="subtle"
              size="xs"
              color="gray"
              onClick={() => setLastDays(7)}
            >
              Last 7 days
            </Button>
            <Button
              variant="subtle"
              size="xs"
              color="gray"
              onClick={() => setLastDays(30)}
            >
              Last 30 days
            </Button>
            <Button
              variant="subtle"
              size="xs"
              color="gray"
              onClick={setLast3Months}
            >
              Last 3 months
            </Button>
            <Button
              variant="subtle"
              size="xs"
              color="gray"
              leftSection={<IconRefresh size={14} />}
              onClick={onReset}
              disabled={!caseRangeAvailable}
              aria-label={caseRangeDescription
                ? `Show full case range from ${caseRangeDescription}`
                : 'Full case range is not available yet'}
            >
              Case range
            </Button>
          </Group>
        </Stack>
      </Group>
    </Box>
  );
}
