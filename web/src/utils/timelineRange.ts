import type { ScoreBucket, TimeBucket } from '../api/types';
import type { BrushSelection } from '../hooks/useAppState';
import { formatUtcDate, formatUtcDateTime, parseAsUtc } from './eventTime';

// The timeline histogram's time arithmetic: bucket labels and bounds in UTC,
// the range strings it sends to the server, and the empty buckets it draws
// between the ones the server returns.

export function formatBucketLabel(bucket: string, bucketSize: string): string {
  try {
    const d = parseAsUtc(bucket);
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

// A time as a range string, or the trimmed text when it is not a time.
export function normalizeTimelineDateTime(value: string): string {
  const date = parseUtcTimelineDateTime(value);
  return Number.isNaN(date.getTime()) ? value.trim() : formatUtcFilterDateTime(date);
}

// The histogram reads a time as the rest of the UI does (parseAsUtc: without
// a zone it is UTC, an offset is applied), to the second.
export function parseUtcTimelineDateTime(value: string): Date {
  const date = parseAsUtc(value);
  date.setUTCMilliseconds(0);
  return date;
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

// The inclusive end of a bucket as a range string.
export function getBucketEndTime(bucketTime: string, bucketSize: string): string {
  return formatUtcInclusiveRangeEnd(getBucketRangeEnd(bucketTime, bucketSize));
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

// The range from the start of one bucket to the end of another.
export function bucketSelectionRange(
  startBucket: string,
  endBucket: string,
  bucketSize: string,
  from: string | null,
  to: string | null,
): BrushSelection {
  // The first and last bars can reach past the active range while counting
  // only the events inside it, so keep the selection to that range: a
  // selection never widens the view. The range bound wins a tie at second
  // precision because bucket starts are whole seconds and bucket ends reach
  // the last nanosecond of their second.
  const bucketFrom = normalizeTimelineDateTime(startBucket);
  const bucketTo = getBucketEndTime(endBucket, bucketSize);
  const fromTime = from
    && parseUtcTimelineDateTime(from).getTime() >= parseUtcTimelineDateTime(bucketFrom).getTime()
    ? from
    : bucketFrom;
  const toTime = to
    && parseUtcTimelineDateTime(to).getTime() <= parseUtcTimelineDateTime(bucketTo).getTime()
    ? to
    : bucketTo;

  return { from: fromTime, to: toTime };
}

// The first and the last of the buckets that a selection reaches into, or null
// when it reaches into none.
export function bucketIndexesInRange(
  buckets: Array<{ bucket: string }>,
  bucketSize: string,
  selection: BrushSelection,
): { startIdx: number; endIdx: number } | null {
  const brushFrom = parseUtcTimelineDateTime(selection.from).getTime();
  const brushTo = parseUtcTimelineDateTime(selection.to).getTime();

  let startIdx = -1;
  let endIdx = -1;

  for (let i = 0; i < buckets.length; i++) {
    const bucketTime = parseUtcTimelineDateTime(buckets[i].bucket).getTime();
    const bucketEnd = parseUtcTimelineDateTime(getBucketEndTime(buckets[i].bucket, bucketSize)).getTime();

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
  return null;
}

// How long a range lasts. The end is inclusive through its last second, so
// the span runs to the start of the next one: one day bar reads "1 day".
export function formatRangeDuration(fromStr: string, toStr: string): string {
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
}

// The time the range presets count back from, given the last bar.
export function getPresetAnchor(
  lastBucket: { bucket: string; latest_ts?: string },
  bucketSize: string,
  caseMaxDate: string | null,
): string {
  // A week, month or year bar can end long after the latest evidence, so
  // count back from the latest timestamp inside the last bar. Without it,
  // use the case's latest timestamp unless it lies beyond the last bar (a
  // far-future outlier), which keeps the end of the last bar.
  const latestInBucket = lastBucket.latest_ts ? parseAsUtc(lastBucket.latest_ts).getTime() : Number.NaN;
  const lastBucketEnd = getBucketRangeEnd(lastBucket.bucket, bucketSize).getTime();
  const latestEvidence = caseMaxDate ? parseAsUtc(caseMaxDate).getTime() : Number.NaN;
  let anchor = lastBucketEnd;
  if (Number.isFinite(latestInBucket)) {
    anchor = latestInBucket;
  } else if (Number.isFinite(latestEvidence)) {
    anchor = Math.min(lastBucketEnd, latestEvidence);
  }
  return new Date(anchor).toISOString();
}

// Presets use complete UTC calendar days relative to the latest case evidence.
function presetRangeEnd(presetAnchor: Date): Date {
  return new Date(Date.UTC(
    presetAnchor.getUTCFullYear(),
    presetAnchor.getUTCMonth(),
    presetAnchor.getUTCDate(),
    23,
    59,
    59,
  ));
}

export function lastDaysRange(presetAnchor: Date, days: number): BrushSelection {
  const end = presetRangeEnd(presetAnchor);
  const start = new Date(end);
  start.setUTCDate(start.getUTCDate() - (days - 1));
  start.setUTCHours(0, 0, 0, 0);
  return { from: formatUtcFilterDateTime(start), to: formatUtcInclusiveRangeEnd(end) };
}

export function lastMonthsRange(presetAnchor: Date, months: number): BrushSelection {
  const end = presetRangeEnd(presetAnchor);
  const start = new Date(end);
  start.setUTCMonth(start.getUTCMonth() - months);
  start.setUTCHours(0, 0, 0, 0);
  return { from: formatUtcFilterDateTime(start), to: formatUtcInclusiveRangeEnd(end) };
}
