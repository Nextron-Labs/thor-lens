import { useId, useMemo, useRef, useCallback } from 'react';
import { ActionIcon, Box, Group, Button, Loader, Tooltip, Text } from '@mantine/core';
import { useLocalStorage, useMediaQuery } from '@mantine/hooks';
import {
  IconChevronDown,
  IconChevronUp,
  IconRefresh,
  IconInfoCircle,
} from '@tabler/icons-react';
import type { TimeBucket, ScoreBucket } from '../api/types';
import type {
  BucketSizeAvailability,
  BucketSizeOption,
  HistogramFit,
  HistogramMode,
  BrushSelection,
} from '../hooks/useAppState';
import { useBrushDrag, type BucketIndexRange } from '../hooks/useBrushDrag';
import { useHistogramWidth } from '../hooks/useHistogramWidth';
import { useKeyboardRange } from '../hooks/useKeyboardRange';
import { tourAnchor } from '../tour/tours';
import { usePresetAnchor } from '../hooks/usePresetAnchor';
import { useRovingFocus } from '../hooks/useRovingFocus';
import { formatUtcDateTime } from '../utils/eventTime';
import {
  HISTOGRAM_BAR_GAP,
  histogramBarsWidth,
  histogramBarWidth,
  maxBarsForWidth,
} from '../utils/histogramLayout';
import { toBarModel, type HistogramBarModel } from '../utils/histogramBarModel';
import { resolveComparedHostnames } from '../utils/hostBreakdown';
import { scoreBandColor, THOR_SCORE_BAND_LABELS, THOR_SCORE_LEGEND } from '../utils/thorScore';
import {
  bucketIndexesInRange,
  bucketSelectionRange,
  emptyCountBucket,
  emptyScoreBucket,
  timelineDateTimesEqual,
  withEmptyBuckets,
} from '../utils/timelineRange';
import { HistogramAxis } from './HistogramAxis';
import { HistogramBar } from './HistogramBar';
import { DateWindowStatus, HistogramFitStatus } from './DateWindowStatus';
import { BucketSizeSelect, RangePresets, SelectionButtons, ViewToggle } from './HistogramControls';
import { HostBreakdownLegend, HostBreakdownPicker, HostCountBadge } from './HistogramHostBreakdown';
import { HistogramResizeHandle } from './HistogramResizeHandle';
import './TimelineHistogram.css';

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
  // The newest observed evidence in the configured window, once it is known.
  latestEvidence?: string | null;
  // The configured date window, which Case range shows, as dates.
  configuredWindowDescription: string;
  // The axis fitted to the result, while it is.
  histogramFit: HistogramFit | null;
  // Whether the analyst can ask for a fitted axis again.
  fitOffered: boolean;
  onFitToResult: () => void;
  onShowCaseRange: () => void;
  fullCaseRange: boolean;
  configuredRangeExcludedCount: number | null;
  configuredRangeCountLoading: boolean;
  availableHostnames: string[];
  comparedHostnames: string[];
  onComparedHostnamesChange: (hostnames: string[]) => void;
  onReset: () => void;
}

// Below Mantine's sm breakpoint the chart and its controls take most of the
// first screen, and the event list starts under them.
const NARROW_SCREEN_QUERY = '(max-width: 47.99em)';

const SCORE_COLOR_LEGEND = THOR_SCORE_LEGEND.map(({ band, label }) => ({
  color: scoreBandColor(band, 'css'),
  label: band === 'unscored' ? label : `${label} (${THOR_SCORE_BAND_LABELS[band]})`,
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
  latestEvidence = null,
  configuredWindowDescription,
  histogramFit,
  fitOffered,
  onFitToResult,
  onShowCaseRange,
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
    getInitialValueInEffect: false,
  });
  // On a narrow screen the chart and its controls fold away behind a toggle,
  // folded until the viewer opens them. The browser remembers the choice.
  const narrowScreen = useMediaQuery(NARROW_SCREEN_QUERY, false, { getInitialValueInEffect: false }) ?? false;
  const [chartCollapsed, setChartCollapsed] = useLocalStorage({
    key: 'thor-lens:histogram-chart-collapsed:v1',
    defaultValue: true,
    getInitialValueInEffect: false,
  });
  const chartShown = !narrowScreen || !chartCollapsed;
  const chartId = useId();
  const histogramContainerRef = useRef<HTMLDivElement>(null);
  const containerWidth = useHistogramWidth(histogramContainerRef, onMaxBucketsChange, chartShown);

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
  const {
    tabbableBucketIndex,
    setFocusedBucketIndex,
    registerBucket,
    moveBucketFocus,
  } = useRovingFocus(currentBuckets.length, histogramMode);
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

  const presetAnchor = usePresetAnchor({
    latestEvidence,
    currentBuckets,
    bucketSize,
    caseMaxDate,
    from,
    to,
  });

  const barWidth = histogramBarWidth(currentBuckets.length, containerWidth);
  const barsWidth = histogramBarsWidth(currentBuckets.length, barWidth);

  const barModels = useMemo((): HistogramBarModel[] => {
    const options = {
      bucketSize,
      comparedHostnames: effectiveComparedHostnames,
      includeOther: comparisonHasOtherHosts,
    };
    if (histogramMode === 'count') {
      return displayCountBuckets.map((totalBucket) => toBarModel({
        mode: 'count',
        bucket: hasCountBaseline
          ? countBucketsByTime.get(totalBucket.bucket) || emptyCountBucket(totalBucket.bucket)
          : totalBucket,
        totalBucket,
      }, { ...options, maxValue: maxCount, hasBaseline: hasCountBaseline }));
    }
    return displayScoreBuckets.map((totalBucket) => toBarModel({
      mode: 'score',
      bucket: hasScoreBaseline
        ? scoreBucketsByTime.get(totalBucket.bucket) || emptyScoreBucket(totalBucket.bucket)
        : totalBucket,
      totalBucket,
    }, { ...options, maxValue: maxScoreSum, hasBaseline: hasScoreBaseline }));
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
  ]);

  const getSelectionTimes = useCallback((startIdx: number, endIdx: number) => {
    const startBucket = currentBuckets[startIdx];
    const endBucket = currentBuckets[endIdx];
    if (!startBucket || !endBucket) {
      return null;
    }
    return bucketSelectionRange(startBucket.bucket, endBucket.bucket, bucketSize, from, to);
  }, [bucketSize, currentBuckets, from, to]);

  const selectDraggedBars = useCallback(({ startIdx, endIdx }: BucketIndexRange) => {
    const selection = getSelectionTimes(startIdx, endIdx);
    if (selection) {
      onBrushSelectionChange(selection);
    }
  }, [getSelectionTimes, onBrushSelectionChange]);

  const { isDragging, dragRange, handleContainerMouseDown } = useBrushDrag({
    histogramContainerRef,
    currentBuckets,
    barWidth,
    onBrushEnd: selectDraggedBars,
  });
  const { keyRange, getKeyRange, extendKeyRange, clearKeyRange } = useKeyboardRange(currentBuckets);

  // Shift with a focus key marks bars; Enter or Space zooms into the marked
  // bars, or the focused one; Escape unmarks them, or clears the selection.
  const handleBucketKeyDown = useCallback((
    event: React.KeyboardEvent<HTMLDivElement>,
    index: number,
  ) => {
    const nextIndex = moveBucketFocus(event, index);
    if (nextIndex !== null) {
      if (event.shiftKey) extendKeyRange(index, nextIndex);
      else clearKeyRange();
      return;
    }

    const marked = getKeyRange();
    if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      const { startIdx, endIdx } = marked ?? { startIdx: index, endIdx: index };
      const selection = getSelectionTimes(startIdx, endIdx);
      clearKeyRange();
      if (selection) onBrushSelectionChange(selection);
    }

    if (event.key === 'Escape') {
      event.preventDefault();
      clearKeyRange();
      if (!marked) onBrushSelectionChange(null);
    }
  }, [clearKeyRange, extendKeyRange, getKeyRange, getSelectionTimes, moveBucketFocus, onBrushSelectionChange]);

  // Marked bars stay marked only while the focus stays on the bars, and a
  // drag replaces them.
  const handleChartBlur = useCallback((event: React.FocusEvent<HTMLDivElement>) => {
    if (!event.currentTarget.contains(event.relatedTarget)) clearKeyRange();
  }, [clearKeyRange]);
  const handleChartMouseDown = useCallback((event: React.MouseEvent) => {
    clearKeyRange();
    handleContainerMouseDown(event);
  }, [clearKeyRange, handleContainerMouseDown]);

  // Clear selection on double-click
  const handleDoubleClick = useCallback(() => {
    onBrushSelectionChange(null);
  }, [onBrushSelectionChange]);

  // The bars marked by a drag or from the keyboard, before they are selected.
  const markedRange = dragRange ?? keyRange;
  // The bars to mark: the dragged or marked ones, or those a committed
  // selection reaches into.
  const selectionRange = markedRange
    ?? (activeBrushSelection ? bucketIndexesInRange(currentBuckets, bucketSize, activeBrushSelection) : null);
  const hasSelection = selectionRange !== null || activeBrushSelection !== null;

  const histogramInteractive = !loading && !error;
  // The range shown under the axis: the dragged or marked one, or the
  // committed one.
  const currentSelection = histogramInteractive
    ? (markedRange && getSelectionTimes(markedRange.startIdx, markedRange.endIdx)) || activeBrushSelection
    : null;
  const caseRangeDescription = caseMinDate && caseMaxDate
    ? `${formatUtcDateTime(caseMinDate)} to ${formatUtcDateTime(caseMaxDate)}`
    : null;

  return (
    <Box
      px="md"
      py="xs"
      style={{
        background: 'var(--mantine-color-dark-7)',
        borderBottom: '1px solid var(--mantine-color-dark-5)',
      }}
      {...tourAnchor('timeline-histogram')}
    >
      <Group justify="space-between" gap="xs" mb={6}>
        <Group gap={5}>
          <Text component="h2" size="xs" fw={600} m={0}>Evidence over time</Text>
          {baselineVisible ? (
            <Text size="xs" c="dimmed">
              · {histogramFit
                ? `${chartEventCount.toLocaleString()} of ${histogramFit.selectedPoints.toLocaleString()} selected`
                : `${chartEventCount.toLocaleString()} selected / ${baselineEventCount.toLocaleString()} total`}
            </Text>
          ) : null}
          <Tooltip
            label="Colored bars reflect the active evidence filters; the muted baseline shows all timeline points on the same axis. When Host breakdown is active in Event volume, the strip inside each bar shows each selected host's proportional share; unselected hosts are grouped as Other. Assessments without timeline time and scan activity remain table-only, even when THOR observation times are available."
            multiline
            maw={390}
            withArrow
          >
            <ActionIcon
              size="xs"
              className="timeline-touch-target"
              variant="transparent"
              color="gray"
              aria-label="Explain timeline scope"
            >
              <IconInfoCircle size={13} />
            </ActionIcon>
          </Tooltip>
          {narrowScreen ? (
            <Button
              size="compact-xs"
              className="timeline-touch-target"
              variant="subtle"
              color="gray"
              rightSection={chartShown ? <IconChevronUp size={12} /> : <IconChevronDown size={12} />}
              aria-expanded={chartShown}
              aria-controls={chartId}
              onClick={() => setChartCollapsed(chartShown)}
            >
              {chartShown ? 'Hide chart' : 'Show chart'}
            </Button>
          ) : null}
          {chartShown ? (
            <HostCountBadge availableHostnames={availableHostnames} comparedHostnames={effectiveComparedHostnames} />
          ) : null}
          <DateWindowStatus
            fullCaseRange={fullCaseRange}
            from={from}
            to={to}
            caseRangeDescription={caseRangeDescription}
            configuredRangeCountLoading={configuredRangeCountLoading}
            configuredRangeExcludedCount={configuredRangeExcludedCount}
            error={error}
            onReset={onReset}
          />
          {chartShown ? (
            <HistogramFitStatus
              fittedRange={histogramFit && !loading
                ? `${histogramFit.from.slice(0, 10)} to ${histogramFit.to.slice(0, 10)}`
                : null}
              drawnPoints={chartEventCount}
              selectedPoints={histogramFit?.selectedPoints ?? 0}
              offered={fitOffered}
              onShowCaseRange={onShowCaseRange}
              onFitToResult={onFitToResult}
            />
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
                  role="img"
                  aria-label={`Highest score ${label}`}
                  style={{ width: 9, height: 9, borderRadius: 2, background: color }}
                />
              </Tooltip>
            ))}
          </Group>
        </Group>
      </Group>

      <Box id={chartId}>
        {chartShown ? (
          <>
          <HostBreakdownLegend
            comparedHostnames={effectiveComparedHostnames}
            includeOther={comparisonHasOtherHosts}
            histogramMode={histogramMode}
          />

          {/* Histogram with brush selection */}
          <Box
            ref={histogramContainerRef}
            onMouseDown={histogramInteractive ? handleChartMouseDown : undefined}
            onDoubleClick={histogramInteractive ? handleDoubleClick : undefined}
            onBlur={handleChartBlur}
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
                  className="timeline-touch-target"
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

          <HistogramAxis
            currentBuckets={currentBuckets}
            bucketSize={bucketSize}
            barWidth={barWidth}
            barsWidth={barsWidth}
            containerWidth={containerWidth}
            currentSelection={currentSelection}
          />

          {/* Resize handle */}
          <HistogramResizeHandle histogramHeight={histogramHeight} setHistogramHeight={setHistogramHeight} />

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
                onHistogramModeChange={onHistogramModeChange}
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
              onShowCaseRange={onShowCaseRange}
              configuredWindowDescription={configuredWindowDescription}
            />
          </Group>
          </>
        ) : null}
      </Box>
    </Box>
  );
}
