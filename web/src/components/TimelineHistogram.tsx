import { useMemo, useState, useRef, useEffect, useCallback } from 'react';
import { ActionIcon, Box, Group, Button, Tooltip, Text, Stack, Select, SegmentedControl } from '@mantine/core';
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
import { getObjectTypeColor } from '../theme';
import { formatUtcDate, formatUtcDateTime } from '../utils/eventTime';
import { getThorScoreBand, THOR_SCORE_LEGEND, type ThorScoreBand } from '../utils/thorScore';

interface TimelineHistogramProps {
  buckets: TimeBucket[];
  scoreBuckets: ScoreBucket[];
  bucketSize: string;
  bucketSizeOverride: BucketSizeOption;
  bucketSizeAvailability: BucketSizeAvailability;
  onBucketSizeChange: (size: BucketSizeOption) => void;
  onMaxBucketsChange: (maxBuckets: number) => void;
  histogramMode: HistogramMode;
  onHistogramModeChange: (mode: HistogramMode) => void;
  from: string | null;
  to: string | null;
  onDateRangeChange: (from: string | null, to: string | null) => void;
  brushSelection: BrushSelection | null;
  onBrushSelectionChange: (selection: BrushSelection | null) => void;
  canNavigateSelectionBack: boolean;
  canNavigateSelectionForward: boolean;
  onNavigateSelectionBack: () => void;
  onNavigateSelectionForward: () => void;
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

function getBucketRangeEnd(bucketTime: string, bucketSize: string): Date {
  const date = parseUtcTimelineDateTime(bucketTime);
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
  date.setUTCSeconds(date.getUTCSeconds() - 1);
  return date;
}

function CountBucketTooltip({ bucket, bucketSize }: { bucket: TimeBucket; bucketSize: string }) {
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
        {bucket.total.toLocaleString()} event{bucket.total === 1 ? '' : 's'}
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
    </Stack>
  );
}

function ScoreBucketTooltip({ bucket, bucketSize }: { bucket: ScoreBucket; bucketSize: string }) {
  return (
    <Stack gap={4} miw={170}>
      <Text size="xs" fw={600} c="gray.0">
        {formatBucketLabel(bucket.bucket, bucketSize)}
      </Text>
      <Group gap="md" justify="space-between" wrap="nowrap">
        <Text size="xs" c="gray.3">Events</Text>
        <Text size="xs" c="gray.1" ff="monospace">
          {bucket.count.toLocaleString()}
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
      {bucket.max_score <= 0 && (
        <Text size="xs" c="gray.5">No positive score in this bucket</Text>
      )}
    </Stack>
  );
}

export function TimelineHistogram({
  buckets,
  scoreBuckets,
  bucketSize,
  bucketSizeOverride,
  bucketSizeAvailability,
  onBucketSizeChange,
  onMaxBucketsChange,
  histogramMode,
  onHistogramModeChange,
  from,
  to,
  onDateRangeChange,
  brushSelection,
  onBrushSelectionChange,
  canNavigateSelectionBack,
  canNavigateSelectionForward,
  onNavigateSelectionBack,
  onNavigateSelectionForward,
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
        const availableWidth = Math.max(0, width - HISTOGRAM_HORIZONTAL_PADDING);
        const maxBuckets = Math.max(
          1,
          Math.floor(
            (availableWidth + HISTOGRAM_BAR_GAP)
              / (MIN_HISTOGRAM_BAR_WIDTH + HISTOGRAM_BAR_GAP),
          ),
        );
        setContainerWidth(width);
        onMaxBucketsChange(maxBuckets);
      }
    });

    resizeObserver.observe(container);
    return () => resizeObserver.disconnect();
  }, [onMaxBucketsChange]);

  const maxCount = useMemo(
    () => Math.max(...buckets.map(b => b.total || 0), 1),
    [buckets]
  );

  const maxScoreSum = useMemo(
    () => Math.max(...scoreBuckets.map(b => b.sum_score || 0), 1),
    [scoreBuckets]
  );

  // Current buckets and bar count based on mode
  const currentBuckets = histogramMode === 'count' ? buckets : scoreBuckets;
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
    setPresetAnchorTimestamp(getBucketRangeEnd(lastBucket.bucket, bucketSize).toISOString());
  }, [bucketSize, currentBuckets, from, to]);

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
    onDateRangeChange(formatUtcFilterDateTime(start), formatUtcFilterDateTime(end));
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
    onDateRangeChange(formatUtcFilterDateTime(start), formatUtcFilterDateTime(end));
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

  // Get bucket end time based on bucket size
  const getBucketEndTime = useCallback((bucketTime: string): string => {
    return formatUtcFilterDateTime(getBucketRangeEnd(bucketTime, bucketSize));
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
    const contentWidth = currentBuckets.length * barWidth
      + (currentBuckets.length - 1) * gap;
    const contentLeft = padding + Math.max(0, (availableWidth - contentWidth) / 2);
    const x = e.clientX - rect.left - contentLeft;
    const index = Math.floor(x / (barWidth + gap));
    
    // Clamp to valid range
    return Math.max(0, Math.min(currentBuckets.length - 1, index));
  }, [currentBuckets.length, barWidth]);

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

    const fromTime = normalizeTimelineDateTime(startBucket.bucket);
    const toTime = getBucketEndTime(endBucket.bucket);

    return { from: fromTime, to: toTime };
  }, [currentBuckets, getBucketEndTime]);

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

  // Format duration for display
  const formatDuration = useCallback((fromStr: string, toStr: string): string => {
    const fromDate = parseUtcTimelineDateTime(fromStr);
    const toDate = parseUtcTimelineDateTime(toStr);
    const diffMs = toDate.getTime() - fromDate.getTime();
    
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

  const currentSelection = getCurrentSelectionTimes();
  const axisLabels = useMemo(() => {
    if (currentBuckets.length === 0) return [];
    const indices = Array.from(new Set([
      0,
      Math.floor((currentBuckets.length - 1) / 2),
      currentBuckets.length - 1,
    ]));
    return indices.map((index) => ({
      index,
      label: formatBucketLabel(currentBuckets[index].bucket, bucketSize),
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
              · {chartEventCount.toLocaleString()} dated {chartEventCount === 1 ? 'event' : 'events'}
            </Text>
          ) : null}
          <Tooltip
            label="Bars show all dated evidence in the selected range. Search, object type, score, hostname, tag, bookmark, comment, and exclusion filters apply only to the table below."
            multiline
            maw={340}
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
        </Group>
        <Group gap={8} visibleFrom="sm">
          <Text size="xs" c="dimmed">
            Height: {histogramMode === 'score' ? 'total score' : 'event volume'} (log)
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

      {/* Histogram with brush selection */}
      <Box
        ref={histogramContainerRef}
        onMouseDown={handleContainerMouseDown}
        onMouseMove={handleContainerMouseMove}
        onDoubleClick={handleDoubleClick}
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
          cursor: isDragging ? 'col-resize' : 'crosshair',
          userSelect: 'none',
        }}
      >
        {currentBuckets.length === 0 ? (
          <Text size="xs" c="dimmed">No data for selected range</Text>
        ) : histogramMode === 'count' ? (
          // Count mode: bar height is event count; color is highest severity in the bucket.
          buckets.map((bucket, i) => {
            const isInSelection = selectionRange && i >= selectionRange.startIdx && i <= selectionRange.endIdx;
            const hasSelection = selectionRange !== null || activeBrushSelection !== null;
            
            return (
              <Tooltip
                key={i}
                label={<CountBucketTooltip bucket={bucket} bucketSize={bucketSize} />}
                position="top"
                withArrow
                openDelay={100}
                color="dark.8"
                styles={{ tooltip: { border: '1px solid var(--mantine-color-dark-4)' } }}
              >
                <Box
                  ref={(node) => { bucketRefs.current[i] = node; }}
                  data-timeline-bucket={i}
                  role="button"
                  tabIndex={focusedBucketIndex === i ? 0 : -1}
                  aria-label={`${formatBucketLabel(bucket.bucket, bucketSize)}, ${bucket.total.toLocaleString()} events, highest score ${Math.round(bucket.max_score || 0)}`}
                  onFocus={() => setFocusedBucketIndex(i)}
                  onKeyDown={(event) => handleBucketKeyDown(event, i)}
                  style={{
                    width: barWidth,
                    flexShrink: 0,
                    height: `${getLogScaledHeightPercent(bucket.total, maxCount)}%`,
                    minHeight: 4,
                    background: getSeverityBarColor(bucket.max_score || 0),
                    borderRadius: '2px 2px 0 0',
                    opacity: hasSelection ? (isInSelection ? 1 : 0.3) : 0.8,
                    transition: isDragging ? 'none' : 'opacity 0.15s',
                    outline: isInSelection ? SELECTED_BAR_OUTLINE : 'none',
                  }}
                />
              </Tooltip>
            );
          })
        ) : (
          // Score mode: bar height is summed score; color is highest severity in the bucket.
          scoreBuckets.map((bucket, i) => {
            const isInSelection = selectionRange && i >= selectionRange.startIdx && i <= selectionRange.endIdx;
            const hasSelection = selectionRange !== null || activeBrushSelection !== null;
            return (
              <Tooltip
                key={i}
                label={<ScoreBucketTooltip bucket={bucket} bucketSize={bucketSize} />}
                position="top"
                withArrow
                openDelay={100}
                color="dark.8"
                styles={{ tooltip: { border: '1px solid var(--mantine-color-dark-4)' } }}
              >
                <Box
                  ref={(node) => { bucketRefs.current[i] = node; }}
                  data-timeline-bucket={i}
                  role="button"
                  tabIndex={focusedBucketIndex === i ? 0 : -1}
                  aria-label={`${formatBucketLabel(bucket.bucket, bucketSize)}, ${bucket.count.toLocaleString()} events, total score ${Math.round(bucket.sum_score).toLocaleString()}, highest score ${Math.round(bucket.max_score)}`}
                  onFocus={() => setFocusedBucketIndex(i)}
                  onKeyDown={(event) => handleBucketKeyDown(event, i)}
                  style={{
                    width: barWidth,
                    flexShrink: 0,
                    height: `${getLogScaledHeightPercent(bucket.sum_score, maxScoreSum)}%`,
                    minHeight: 4,
                    background: getSeverityBarColor(bucket.max_score),
                    borderRadius: '2px 2px 0 0',
                    opacity: hasSelection ? (isInSelection ? 1 : 0.3) : 0.8,
                    transition: isDragging ? 'none' : 'opacity 0.15s',
                    outline: isInSelection ? SELECTED_BAR_OUTLINE : 'none',
                  }}
                />
              </Tooltip>
            );
          })
        )}

        {/* Selection overlay with labels */}
        {currentSelection && (
          <Box
            style={{
              position: 'absolute',
              bottom: 0,
              left: 0,
              right: 0,
              pointerEvents: 'none',
            }}
          >
            {/* Selection info bar */}
            <Box
              style={{
                position: 'absolute',
                bottom: -24,
                left: '50%',
                transform: 'translateX(-50%)',
                display: 'flex',
                alignItems: 'center',
                gap: 8,
                background: 'var(--mantine-color-forensicBlue-9)',
                border: '1px solid var(--mantine-color-forensicBlue-5)',
                borderRadius: 4,
                padding: '2px 8px',
                whiteSpace: 'nowrap',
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
                  padding: '1px 6px',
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
          </Box>
        )}
      </Box>

      {axisLabels.length > 0 ? (
        <Group justify="space-between" gap="xs" px={4} mt={2} wrap="nowrap">
          {axisLabels.map(({ index, label }) => (
            <Text key={index} size="xs" c="dimmed" ff="monospace" truncate>
              {label}
            </Text>
          ))}
        </Group>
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
              onChange={(value) => onHistogramModeChange(value as HistogramMode)}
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

          <Group gap={2}>
            <Tooltip label="Back to previous selection" withArrow>
              <ActionIcon
                variant="subtle"
                size="lg"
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
                size="lg"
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
            >
              Case range
            </Button>
          </Group>
        </Stack>
      </Group>
    </Box>
  );
}
