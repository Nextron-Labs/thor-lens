// The timeline histogram's geometry: bars between 2 and 24 px wide with 1 px
// gaps, centred in a chart with 4 px of padding on each side.

export const HISTOGRAM_HORIZONTAL_PADDING = 8;
export const HISTOGRAM_BAR_GAP = 1;
const MIN_HISTOGRAM_BAR_WIDTH = 2;
const MAX_HISTOGRAM_BAR_WIDTH = 24;

// How many bars of the minimum width fit a chart this wide.
export function maxBarsForWidth(width: number): number {
  const availableWidth = Math.max(0, width - HISTOGRAM_HORIZONTAL_PADDING);
  return Math.max(
    1,
    Math.floor(
      (availableWidth + HISTOGRAM_BAR_GAP)
        / (MIN_HISTOGRAM_BAR_WIDTH + HISTOGRAM_BAR_GAP),
    ),
  );
}

// Calculate bar width based on bucket count and container width
// Bars should scale proportionally with available space
export function histogramBarWidth(count: number, containerWidth: number): number {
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
}

// The width the bars take up, centred in the chart.
export function histogramBarsWidth(count: number, barWidth: number): number {
  return count * barWidth
    + Math.max(0, count - 1) * HISTOGRAM_BAR_GAP;
}

// The bar at `x` px from the left edge of a chart this wide. The chart
// centres its bars: a short range leaves room on both sides, and more bars
// than fit overflow both edges alike.
export function bucketIndexAtX(x: number, chartWidth: number, count: number, barWidth: number): number {
  const padding = HISTOGRAM_HORIZONTAL_PADDING / 2;
  const gap = HISTOGRAM_BAR_GAP;
  const availableWidth = chartWidth - HISTOGRAM_HORIZONTAL_PADDING;
  const contentLeft = padding + (availableWidth - histogramBarsWidth(count, barWidth)) / 2;
  const index = Math.floor((x - contentLeft) / (barWidth + gap));

  // Clamp to valid range
  return Math.max(0, Math.min(count - 1, index));
}
