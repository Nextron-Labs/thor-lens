import type { ScoreBucket, TimeBucket } from '../api/types';
import { formatUtcDate, formatUtcDateTime } from './eventTime';

// The timeline histogram's time arithmetic: bucket labels and bounds in UTC,
// the range strings it sends to the server, and the empty buckets it draws
// between the ones the server returns.

export function formatBucketLabel(bucket: string, bucketSize: string): string {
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

export function formatUtcFilterDateTime(d: Date): string {
  return d.toISOString().slice(0, 19);
}

// Range ends are inclusive and the server compares them at nanosecond
// precision. THOR timestamps carry fractional seconds, so a range that ends in
// a given second must reach that second's last nanosecond.
export function formatUtcInclusiveRangeEnd(lastSecond: Date): string {
  return `${formatUtcFilterDateTime(lastSecond)}.999999999`;
}

export function normalizeTimelineDateTime(value: string): string {
  const trimmed = value.trim().replace(' ', 'T');
  return trimmed.replace(/(?:Z|[+-]\d{2}:?\d{2})$/, '').slice(0, 19);
}

export function parseUtcTimelineDateTime(value: string): Date {
  return new Date(`${normalizeTimelineDateTime(value)}Z`);
}

export function timelineDateTimesEqual(left: string | null, right: string | null): boolean {
  if (!left || !right) return left === right;
  return normalizeTimelineDateTime(left) === normalizeTimelineDateTime(right);
}

export function getLogScaledHeightPercent(value: number, maxValue: number): number {
  if (value <= 0 || maxValue <= 0) return 0;
  return (Math.log1p(value) / Math.log1p(maxValue)) * 100;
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

export function getBucketRangeEnd(bucketTime: string, bucketSize: string): Date {
  const date = getNextBucketStart(parseUtcTimelineDateTime(bucketTime), bucketSize);
  date.setUTCSeconds(date.getUTCSeconds() - 1);
  return date;
}

export function emptyCountBucket(bucket: string): TimeBucket {
  return { bucket, total: 0, type_counts: {}, hostname_counts: {}, max_score: 0 };
}

export function emptyScoreBucket(bucket: string): ScoreBucket {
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
export function withEmptyBuckets<T extends { bucket: string }>(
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
