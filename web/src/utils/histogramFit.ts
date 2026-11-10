import { getBucketEndTime, getBucketRangeEnd, normalizeTimelineDateTime, parseUtcTimelineDateTime } from './timelineRange';

// The share of a result's timeline points the fitted axis has to hold. A few
// old or future timestamps then do not hold the axis open: one file from 2012
// would otherwise keep every bar of an incident in 2026 a few pixels wide.
const FIT_SHARE = 0.95;
// Leaving points off the axis has to pay: the stretch that holds FIT_SHARE has
// to be at most this part of the stretch from the first bar to the last one.
// Otherwise the axis holds every point of the result.
const FIT_TRIM_LIMIT = 0.5;
// An axis that is not clearly shorter than the one drawn already is not worth
// asking for finer bars.
const FIT_MIN_NARROWING = 0.9;

export interface HistogramFitRange {
  from: string;
  to: string;
}

// The stretch a bar covers, in milliseconds since the epoch.
function barSpans(bars: ReadonlyArray<{ bucket: string }>, bucketSize: string) {
  return bars.map(({ bucket }) => ({
    start: parseUtcTimelineDateTime(bucket).getTime(),
    end: getBucketRangeEnd(bucket, bucketSize).getTime(),
  }));
}

// The first and the last index of the shortest run of bars that holds `needed`
// points. Of two equally short runs it keeps the later one.
function shortestRunHolding(
  points: number[],
  spans: Array<{ start: number; end: number }>,
  needed: number,
): [number, number] {
  let best: [number, number] = [0, points.length - 1];
  let first = 0;
  let held = 0;
  points.forEach((count, last) => {
    held += count;
    while (held - points[first] >= needed) {
      held -= points[first];
      first += 1;
    }
    if (
      held >= needed
      && spans[last].end - spans[first].start <= spans[best[1]].end - spans[best[0]].start
    ) {
      best = [first, last];
    }
  });
  return best;
}

/**
 * The range the histogram's axis fits a result to, or null when no shorter
 * axis than the drawn one is worth another request. `bars` are the result's
 * bars with their timeline points and `drawn` the bars the chart would draw
 * instead: the unfiltered baseline, when there is one.
 */
export function fitHistogramRange(
  bars: ReadonlyArray<{ bucket: string; points: number }>,
  drawn: ReadonlyArray<{ bucket: string }>,
  bucketSize: string,
): HistogramFitRange | null {
  const heldBars = bars.filter(({ points }) => points > 0);
  if (heldBars.length === 0 || drawn.length === 0) return null;
  const spans = barSpans(heldBars, bucketSize);
  const drawnSpans = barSpans(drawn, bucketSize);
  if (![...spans, ...drawnSpans].every(({ start, end }) => Number.isFinite(start) && Number.isFinite(end))) {
    return null;
  }

  const points = heldBars.map((bar) => bar.points);
  const total = points.reduce((sum, count) => sum + count, 0);
  const lastBar = heldBars.length - 1;
  const [runFirst, runLast] = shortestRunHolding(points, spans, FIT_SHARE * total);
  const spanOf = (first: number, last: number) => spans[last].end - spans[first].start;
  const trim = spanOf(runFirst, runLast) <= FIT_TRIM_LIMIT * spanOf(0, lastBar);
  const [first, last] = trim ? [runFirst, runLast] : [0, lastBar];

  const drawnSpan = drawnSpans[drawnSpans.length - 1].end - drawnSpans[0].start;
  if (spanOf(first, last) > FIT_MIN_NARROWING * drawnSpan) return null;
  return {
    from: normalizeTimelineDateTime(heldBars[first].bucket),
    to: getBucketEndTime(heldBars[last].bucket, bucketSize),
  };
}
