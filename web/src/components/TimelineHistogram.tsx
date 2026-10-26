import { useMemo, useState, useRef, useEffect, useCallback } from 'react';
import { ActionIcon, Badge, Box, Group, Button, Loader, Tooltip, Text } from '@mantine/core';
import { useLocalStorage } from '@mantine/hooks';
import {
  IconRefresh,
  IconInfoCircle,
} from '@tabler/icons-react';
import type { TimeBucket, ScoreBucket } from '../api/types';
import type {
  BucketSizeAvailability,
  BucketSizeOption,
  HistogramMode,
  BrushSelection,
} from '../hooks/useAppState';
import { formatUtcDateTime } from '../utils/eventTime';
import {
  bucketIndexAtX,
  HISTOGRAM_BAR_GAP,
  HISTOGRAM_HORIZONTAL_PADDING,
  histogramBarsWidth,
  histogramBarWidth,
  maxBarsForWidth,
} from '../utils/histogramLayout';
import {
  comparedHostComposition,
  hostAccessibleSummary,
  resolveComparedHostnames,
} from '../utils/hostBreakdown';
import { getThorScoreColor, scoreBandColor, THOR_SCORE_LEGEND } from '../utils/thorScore';
import {
  bucketIndexesInRange,
  bucketSelectionRange,
  emptyCountBucket,
  emptyScoreBucket,
  formatBucketLabel,
  formatRangeDuration,
  getLogScaledHeightPercent,
  getPresetAnchor,
  timelineDateTimesEqual,
  withEmptyBuckets,
} from '../utils/timelineRange';
import { HistogramBar, HOST_BREAKDOWN_HEIGHT, type HistogramBarModel } from './HistogramBar';
import { BucketSizeSelect, RangePresets, SelectionButtons, ViewToggle } from './HistogramControls';
import { HostBreakdownLegend, HostBreakdownPicker, HostCountBadge } from './HistogramHostBreakdown';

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

const SCORE_COLOR_LEGEND = THOR_SCORE_LEGEND.map(({ band, label }) => ({
  color: scoreBandColor(band, 'css'),
  label,
}));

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
  const effectiveComparedHostnames = useMemo(
    () => resolveComparedHostnames(availableHostnames, comparedHostnames),
    [availableHostnames, comparedHostnames],
  );
  const comparedHostnameSet = useMemo(
    () => new Set(effectiveComparedHostnames),
    [effectiveComparedHostnames],
  );
  const comparisonHasOtherHosts = availableHostnames.some(
    (hostname) => !comparedHostnameSet.has(hostname),
  );
  const showHostBreakdown = histogramMode === 'count'
    && effectiveComparedHostnames.length > 0;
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
    setPresetAnchorTimestamp(getPresetAnchor(currentBuckets[currentBuckets.length - 1], bucketSize, caseMaxDate));
  }, [bucketSize, caseMaxDate, currentBuckets, from, to]);

  const presetAnchor = useMemo(
    () => presetAnchorTimestamp ? new Date(presetAnchorTimestamp) : new Date(),
    [presetAnchorTimestamp],
  );

  const barWidth = histogramBarWidth(currentBuckets.length, containerWidth);
  const barsWidth = histogramBarsWidth(currentBuckets.length, barWidth);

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
          color: getThorScoreColor(bucket.max_score || 0, 'css'),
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
        color: getThorScoreColor(bucket.max_score, 'css'),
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

  // Calculate bucket index from mouse X position
  const getBucketIndexFromMouseX = useCallback((e: React.MouseEvent) => {
    const container = histogramContainerRef.current;
    if (!container || currentBuckets.length === 0) return 0;

    const rect = container.getBoundingClientRect();
    return bucketIndexAtX(e.clientX - rect.left, rect.width, currentBuckets.length, barWidth);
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
    return bucketSelectionRange(startBucket.bucket, endBucket.bucket, bucketSize, from, to);
  }, [bucketSize, currentBuckets, from, to]);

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

  // The bars to mark: the dragged ones, or those a committed selection reaches
  // into.
  const dragRange = isDragging && dragStartIndex !== null && dragEndIndex !== null
    ? { startIdx: Math.min(dragStartIndex, dragEndIndex), endIdx: Math.max(dragStartIndex, dragEndIndex) }
    : null;
  const selectionRange = dragRange
    ?? (activeBrushSelection ? bucketIndexesInRange(currentBuckets, bucketSize, activeBrushSelection) : null);
  const hasSelection = selectionRange !== null || activeBrushSelection !== null;

  const histogramInteractive = !loading && !error;
  // The range shown under the axis: the dragged one, or the committed one.
  const currentSelection = histogramInteractive
    ? (dragRange && getSelectionTimes(dragRange.startIdx, dragRange.endIdx)) || activeBrushSelection
    : null;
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
          <HostCountBadge availableHostnames={availableHostnames} comparedHostnames={effectiveComparedHostnames} />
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

      <HostBreakdownLegend
        comparedHostnames={effectiveComparedHostnames}
        includeOther={comparisonHasOtherHosts}
        histogramMode={histogramMode}
      />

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
                  {formatRangeDuration(currentSelection.from, currentSelection.to)}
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
          <BucketSizeSelect
            bucketSize={bucketSize}
            bucketSizeOverride={bucketSizeOverride}
            bucketSizeAvailability={bucketSizeAvailability}
            onBucketSizeChange={onBucketSizeChange}
          />

          <ViewToggle
            histogramMode={histogramMode}
            onHistogramModeChange={(mode) => {
              setFocusedBucketIndex(0);
              onHistogramModeChange(mode);
            }}
          />

          <HostBreakdownPicker
            availableHostnames={availableHostnames}
            comparedHostnames={effectiveComparedHostnames}
            onComparedHostnamesChange={onComparedHostnamesChange}
          />

          <SelectionButtons
            canNavigateSelectionBack={canNavigateSelectionBack}
            canNavigateSelectionForward={canNavigateSelectionForward}
            onNavigateSelectionBack={onNavigateSelectionBack}
            onNavigateSelectionForward={onNavigateSelectionForward}
            hasSelection={Boolean(brushSelection)}
            onClearSelection={() => onBrushSelectionChange(null)}
          />
        </Group>

        <RangePresets
          presetAnchor={presetAnchor}
          onDateRangeChange={onDateRangeChange}
          onReset={onReset}
          caseRangeDescription={caseRangeDescription}
        />
      </Group>
    </Box>
  );
}
