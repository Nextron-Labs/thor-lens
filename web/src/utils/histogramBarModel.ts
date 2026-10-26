import type { ScoreBucket, TimeBucket } from '../api/types';
import { comparedHostComposition, hostAccessibleSummary } from './hostBreakdown';
import { getThorScoreColor } from './thorScore';
import { formatBucketLabel, getLogScaledHeightPercent } from './timelineRange';

// What the timeline histogram draws for one bucket: the bar's label for a
// screen reader, its height over the baseline, its colour and its host strip.

export const HOST_BREAKDOWN_HEIGHT = 6;

// A bar's buckets: the one the active filters select, and the one of the
// unfiltered baseline behind it (the same bucket when there is no baseline).
export type HistogramBarBuckets =
  | { mode: 'count'; bucket: TimeBucket; totalBucket: TimeBucket }
  | { mode: 'score'; bucket: ScoreBucket; totalBucket: ScoreBucket };

// What one bar shows. It depends only on the loaded buckets and the display
// options, so dragging a selection or moving focus does not rebuild it.
export type HistogramBarModel = {
  key: string;
  ariaLabel: string;
  baselineHeight: string;
  baselineMinHeight: number;
  baselineOpacity: number;
  height: string;
  minHeight: number;
  color: string;
  hostStrip: Array<{ key: string; count: number; color: string }>;
} & HistogramBarBuckets;

// What the bars of one chart share.
export interface HistogramBarOptions {
  bucketSize: string;
  // The value of a full-height bar: the largest total in count mode, the
  // largest summed score in score mode.
  maxValue: number;
  // Whether a muted baseline stands behind the bars.
  hasBaseline: boolean;
  comparedHostnames: string[];
  // Whether the case has hosts besides the compared ones.
  includeOther: boolean;
}

// A count bar is as tall as its timeline points and shows the compared hosts
// in a strip. A score bar is as tall as its summed score. Both take the colour
// of their highest score.
export function toBarModel(buckets: HistogramBarBuckets, options: HistogramBarOptions): HistogramBarModel {
  const { bucketSize, maxValue, hasBaseline, comparedHostnames, includeOther } = options;
  const label = formatBucketLabel(buckets.totalBucket.bucket, bucketSize);
  const hostSummary = hostAccessibleSummary(buckets.bucket.hostname_counts, comparedHostnames, includeOther);
  const baselineOpacity = hasBaseline ? 0.28 : 0;

  if (buckets.mode === 'count') {
    const { bucket, totalBucket } = buckets;
    const showHostBreakdown = comparedHostnames.length > 0;
    return {
      ...buckets,
      key: totalBucket.bucket,
      ariaLabel: `${label}, ${bucket.total.toLocaleString()} selected of ${totalBucket.total.toLocaleString()} total timeline points, highest selected score ${Math.round(bucket.max_score || 0)}, ${hostSummary}`,
      baselineHeight: `${getLogScaledHeightPercent(totalBucket.total, maxValue)}%`,
      baselineMinHeight: totalBucket.total > 0 ? 4 : 0,
      baselineOpacity,
      height: `${getLogScaledHeightPercent(bucket.total, maxValue)}%`,
      minHeight: bucket.total > 0
        ? (showHostBreakdown ? HOST_BREAKDOWN_HEIGHT + 2 : 4)
        : 0,
      color: getThorScoreColor(bucket.max_score || 0, 'css'),
      hostStrip: showHostBreakdown
        ? comparedHostComposition(
            bucket.hostname_counts,
            comparedHostnames,
            includeOther,
          ).filter((entry) => entry.count > 0)
        : [],
    };
  }

  const { bucket, totalBucket } = buckets;
  return {
    ...buckets,
    key: totalBucket.bucket,
    ariaLabel: `${label}, ${bucket.count.toLocaleString()} selected of ${totalBucket.count.toLocaleString()} total timeline points, selected score ${Math.round(bucket.sum_score).toLocaleString()}, highest selected score ${Math.round(bucket.max_score)}, host distribution is based on timeline-point counts, ${hostSummary}`,
    baselineHeight: `${getLogScaledHeightPercent(totalBucket.sum_score, maxValue)}%`,
    baselineMinHeight: totalBucket.count > 0 ? 4 : 0,
    baselineOpacity,
    height: `${getLogScaledHeightPercent(bucket.sum_score, maxValue)}%`,
    minHeight: bucket.count > 0 ? 4 : 0,
    color: getThorScoreColor(bucket.max_score, 'css'),
    hostStrip: [],
  };
}
