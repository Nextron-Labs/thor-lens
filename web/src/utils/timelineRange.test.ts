import { describe, expect, it } from 'vitest';
import type { TimeBucket } from '../api/types';
import { parseAsUtc } from './eventTime';
import {
  bucketIndexesInRange,
  bucketSelectionRange,
  emptyCountBucket,
  emptyScoreBucket,
  formatBucketLabel,
  formatRangeDuration,
  formatUtcFilterDateTime,
  formatUtcInclusiveRangeEnd,
  getBucketEndTime,
  getBucketRangeEnd,
  getLogScaledHeightPercent,
  getPresetAnchor,
  lastDaysRange,
  lastMonthsRange,
  normalizeTimelineDateTime,
  parseUtcTimelineDateTime,
  timelineDateTimesEqual,
  withEmptyBuckets,
} from './timelineRange';

describe('formatBucketLabel', () => {
  it.each([
    ['minute', '2024-03-01T10:05:00Z', '2024-03-01 10:05 UTC'],
    ['hour', '2024-03-01T10:00:00Z', '2024-03-01 10:00 UTC'],
    ['day', '2024-03-01T00:00:00Z', '2024-03-01 UTC'],
    ['week', '2024-02-26T00:00:00Z', 'Week of 2024-02-26 UTC'],
    ['month', '2024-02-01T00:00:00Z', 'February 2024 UTC'],
    ['year', '2024-01-01T00:00:00Z', '2024 UTC'],
    // A size the chart does not know reads as a day.
    ['decade', '2024-03-01T00:00:00Z', '2024-03-01 UTC'],
  ])('names a %s bucket', (bucketSize, bucket, label) => {
    expect(formatBucketLabel(bucket, bucketSize)).toBe(label);
  });

  // Off UTC, JavaScript reads such a time in the local zone.
  it.each([
    ['hour', '2024-03-01 23:30:00', '2024-03-01 23:30 UTC'],
    ['month', '2024-02-01 00:00:00', 'February 2024 UTC'],
    ['year', '2024-01-01 00:00:00', '2024 UTC'],
  ])('reads a %s bucket time without a zone as UTC', (bucketSize, bucket, label) => {
    expect(formatBucketLabel(bucket, bucketSize)).toBe(label);
  });

  // The server never sends an unreadable bucket time; this is what the
  // formatters make of one.
  it.each([
    ['hour', 'soon'],
    ['day', 'soon UTC'],
    ['month', 'Invalid Date UTC'],
    ['year', 'NaN UTC'],
  ])('labels an unreadable %s bucket as %j', (bucketSize, label) => {
    expect(formatBucketLabel('soon', bucketSize)).toBe(label);
  });
});

describe('range strings', () => {
  it('formats a filter time to the second, in UTC', () => {
    expect(formatUtcFilterDateTime(new Date('2024-03-01T10:20:30.456Z'))).toBe('2024-03-01T10:20:30');
  });

  it('ends an inclusive range at the last nanosecond of its second', () => {
    expect(formatUtcInclusiveRangeEnd(new Date('2024-03-01T23:59:59.250Z'))).toBe('2024-03-01T23:59:59.999999999');
  });

  it.each([
    ['2024-03-01T10:20:30Z', '2024-03-01T10:20:30'],
    [' 2024-03-01 10:20:30 ', '2024-03-01T10:20:30'],
    ['2024-03-01T10:20:30.999999999', '2024-03-01T10:20:30'],
    // An offset is applied.
    ['2024-03-01T10:20:30+02:00', '2024-03-01T08:20:30'],
    ['2024-03-01T10:20:30-0530', '2024-03-01T15:50:30'],
    ['2024-03-01', '2024-03-01T00:00:00'],
    ['soon', 'soon'],
  ])('normalizes %j to %j', (value, normalized) => {
    expect(normalizeTimelineDateTime(value)).toBe(normalized);
  });

  it('parses a timeline time as UTC to the second', () => {
    expect(parseUtcTimelineDateTime('2024-03-01T10:20:30.999+02:00').toISOString()).toBe('2024-03-01T08:20:30.000Z');
    expect(parseUtcTimelineDateTime('2024-03-01').toISOString()).toBe('2024-03-01T00:00:00.000Z');
    expect(Number.isNaN(parseUtcTimelineDateTime('soon').getTime())).toBe(true);
  });

  // The histogram reads times as the rest of the UI does, to the second.
  it.each([
    '2024-03-01T10:20:30Z',
    '2024-03-01T10:20:30.999999999',
    ' 2024-03-01 10:20:30.5 ',
    '2024-03-01T10:20:30+02:00',
    '2024-03-01T10:20:30.25-0530',
    '2024-03-01',
  ])('parses %j at the second parseAsUtc reads', (value) => {
    expect(parseUtcTimelineDateTime(value).getTime()).toBe(Math.floor(parseAsUtc(value).getTime() / 1000) * 1000);
  });

  it.each([
    [null, null, true],
    ['', null, false],
    [null, '2024-03-01T10:00:00', false],
    ['2024-03-01T10:00:00Z', '2024-03-01 10:00:00.5', true],
    ['2024-03-01T10:00:00', '2024-03-01T10:00:01', false],
    ['2024-03-01T10:00:00+02:00', '2024-03-01T08:00:00', true],
    ['2024-03-01T10:00:00+02:00', '2024-03-01T10:00:00', false],
  ])('compares %j and %j to the second: %s', (left, right, equal) => {
    expect(timelineDateTimesEqual(left, right)).toBe(equal);
  });
});

describe('getLogScaledHeightPercent', () => {
  it.each([
    [0, 10, 0],
    [-1, 10, 0],
    [5, 0, 0],
    [10, 10, 100],
    [1, 3, 50],
  ])('scales %d of %d to %d %%', (value, maxValue, percent) => {
    expect(getLogScaledHeightPercent(value, maxValue)).toBeCloseTo(percent);
  });
});

describe('getBucketRangeEnd', () => {
  it.each([
    ['minute', '2024-03-01T10:05:00Z', '2024-03-01T10:05:59.000Z'],
    ['hour', '2024-03-01T10:00:00Z', '2024-03-01T10:59:59.000Z'],
    ['day', '2024-03-01T00:00:00Z', '2024-03-01T23:59:59.000Z'],
    ['week', '2024-02-26T00:00:00Z', '2024-03-03T23:59:59.000Z'],
    ['month', '2024-02-01T00:00:00Z', '2024-02-29T23:59:59.000Z'],
    ['year', '2024-01-01T00:00:00Z', '2024-12-31T23:59:59.000Z'],
    ['decade', '2024-03-01T00:00:00Z', '2024-03-01T23:59:59.000Z'],
  ])('ends a %s bucket at its last second', (bucketSize, bucket, end) => {
    expect(getBucketRangeEnd(bucket, bucketSize).toISOString()).toBe(end);
  });

  it('writes the end as an inclusive range string', () => {
    expect(getBucketEndTime('2024-03-01T00:00:00Z', 'day')).toBe('2024-03-01T23:59:59.999999999');
  });

  // The end reaches the last nanosecond before the next bucket, across a leap
  // day and the turn of a year.
  it.each([
    ['minute', '2025-12-31T23:59:00Z', '2025-12-31T23:59:59.999999999'],
    ['hour', '2025-12-31T23:00:00Z', '2025-12-31T23:59:59.999999999'],
    ['day', '2026-03-14T00:00:00Z', '2026-03-14T23:59:59.999999999'],
    ['day', '2024-02-28T00:00:00Z', '2024-02-28T23:59:59.999999999'],
    ['day', '2024-02-29T00:00:00Z', '2024-02-29T23:59:59.999999999'],
    ['day', '2025-12-31T00:00:00Z', '2025-12-31T23:59:59.999999999'],
    ['week', '2024-02-26T00:00:00Z', '2024-03-03T23:59:59.999999999'],
    ['week', '2025-12-29T00:00:00Z', '2026-01-04T23:59:59.999999999'],
    ['month', '2023-02-01T00:00:00Z', '2023-02-28T23:59:59.999999999'],
    ['month', '2024-02-01T00:00:00Z', '2024-02-29T23:59:59.999999999'],
    ['month', '2025-12-01T00:00:00Z', '2025-12-31T23:59:59.999999999'],
    ['year', '2024-01-01T00:00:00Z', '2024-12-31T23:59:59.999999999'],
    ['year', '2025-01-01T00:00:00Z', '2025-12-31T23:59:59.999999999'],
  ])('ends the %s bucket of %s at %s', (bucketSize, bucket, end) => {
    expect(getBucketEndTime(bucket, bucketSize)).toBe(end);
  });
});

describe('bucketSelectionRange', () => {
  const select = (from: string | null, to: string | null) => (
    bucketSelectionRange('2024-03-01T00:00:00Z', '2024-03-03T00:00:00Z', 'day', from, to)
  );

  it('runs from the start of the first bucket to the end of the last', () => {
    expect(select(null, null)).toEqual({ from: '2024-03-01T00:00:00', to: '2024-03-03T23:59:59.999999999' });
  });

  it('keeps to the visible range when the bars reach past it', () => {
    expect(select('2024-03-01T12:00:00', '2024-03-03T06:00:00Z')).toEqual({ from: '2024-03-01T12:00:00', to: '2024-03-03T06:00:00Z' });
  });

  it('keeps the bucket bounds when the visible range is wider', () => {
    expect(select('2024-02-01T00:00:00', '2024-04-01T00:00:00')).toEqual({ from: '2024-03-01T00:00:00', to: '2024-03-03T23:59:59.999999999' });
  });

  it('lets the range bounds win a tie at second precision', () => {
    expect(select('2024-03-01T00:00:00.5', '2024-03-03T23:59:59.25')).toEqual({ from: '2024-03-01T00:00:00.5', to: '2024-03-03T23:59:59.25' });
  });

  it('keeps to the one bound of a visible range that has one', () => {
    expect(select('2024-03-01T06:00:00', null)).toEqual({ from: '2024-03-01T06:00:00', to: '2024-03-03T23:59:59.999999999' });
    expect(select(null, '2024-03-03T18:00:00')).toEqual({ from: '2024-03-01T00:00:00', to: '2024-03-03T18:00:00' });
  });

  // A range that starts and ends inside a week or a month draws the whole
  // bucket, which counts only the timeline points inside the range.
  it.each([
    ['week', '2024-02-26T00:00:00Z', '2024-03-04T00:00:00Z', '2024-03-01T00:00:00', '2024-03-06T23:59:59.999999999'],
    ['month', '2024-02-01T00:00:00Z', '2024-03-01T00:00:00Z', '2024-02-15T00:00:00', '2024-03-10T23:59:59.999999999'],
  ])('keeps a partial first and last %s to the visible range', (bucketSize, first, last, from, to) => {
    expect(bucketSelectionRange(first, last, bucketSize, from, to)).toEqual({ from, to });
    expect(bucketSelectionRange(first, first, bucketSize, from, to)).toEqual({ from, to: getBucketEndTime(first, bucketSize) });
    expect(bucketSelectionRange(last, last, bucketSize, from, to)).toEqual({ from: normalizeTimelineDateTime(last), to });
  });
});

describe('bucketIndexesInRange', () => {
  const days = ['2024-03-01T00:00:00Z', '2024-03-02T00:00:00Z', '2024-03-03T00:00:00Z'].map((bucket) => ({ bucket }));
  const indexes = (from: string, to: string, buckets = days) => bucketIndexesInRange(buckets, 'day', { from, to });

  it.each([
    ['2024-03-02T00:00:00', '2024-03-02T23:59:59.999999999', { startIdx: 1, endIdx: 1 }],
    ['2024-03-01T12:00:00', '2024-03-03T00:00:01', { startIdx: 0, endIdx: 2 }],
    ['2024-02-01T00:00:00', '2024-03-01T00:00:01', { startIdx: 0, endIdx: 0 }],
    ['2024-03-03T23:00:00', '2024-04-01T00:00:00', { startIdx: 2, endIdx: 2 }],
  ])('finds the buckets that %s to %s reaches into', (from, to, expected) => {
    expect(indexes(from, to)).toEqual(expected);
  });

  it.each([
    ['before', '2024-02-01T00:00:00', '2024-03-01T00:00:00'],
    ['after', '2024-03-04T00:00:00', '2024-03-05T00:00:00'],
  ])('finds none for a selection %s the buckets', (_name, from, to) => {
    expect(indexes(from, to)).toBeNull();
  });

  it('finds none without buckets', () => {
    expect(indexes('2024-03-01T00:00:00', '2024-03-02T00:00:00', [])).toBeNull();
  });

  // Between two server buckets that the chart could not fill, the first bucket
  // after the selection comes after the last one before it: no bar is marked.
  // Both are read to the second, so a selection that starts in the last
  // second of a bucket does not reach into it.
  it('leaves out a bucket whose last second starts the selection', () => {
    expect(indexes('2024-03-01T23:59:59.5', '2024-03-02T12:00:00')).toEqual({ startIdx: 1, endIdx: 1 });
  });

  it('crosses over in a gap between buckets', () => {
    const gap = [{ bucket: '2024-03-01T00:00:00Z' }, { bucket: '2024-03-05T00:00:00Z' }];

    expect(indexes('2024-03-02T00:00:00', '2024-03-03T00:00:00', gap)).toEqual({ startIdx: 1, endIdx: 0 });
  });
});

describe('formatRangeDuration', () => {
  it.each([
    ['2024-03-02T00:00:00', '2024-03-02T00:00:00', '1 minute'],
    ['2024-03-02T00:00:00', '2024-03-02T00:01:59.999999999', '2 minutes'],
    ['2024-03-02T00:00:00', '2024-03-02T00:59:59', '1 hour'],
    ['2024-03-02T00:00:00', '2024-03-02T23:59:58', '23 hours'],
    ['2024-03-02T00:00:00', '2024-03-02T23:59:59.999999999', '1 day'],
    ['2024-03-01T00:00:00Z', '2024-03-30T23:59:59Z', '30 days'],
    ['2024-03-02T00:00:00+02:00', '2024-03-02T01:59:59Z', '4 hours'],
  ])('names %s to %s %j', (from, to, duration) => {
    expect(formatRangeDuration(from, to)).toBe(duration);
  });

  // One bar, as a click or Enter selects it. Weeks, months and years read in
  // days, which also name a selection of several bars exactly.
  it.each([
    ['minute', '2026-03-14T10:05:00Z', '1 minute'],
    ['hour', '2026-03-14T10:00:00Z', '1 hour'],
    ['day', '2026-03-14T00:00:00Z', '1 day'],
    ['week', '2026-03-09T00:00:00Z', '7 days'],
    ['month', '2026-02-01T00:00:00Z', '28 days'],
    ['month', '2024-02-01T00:00:00Z', '29 days'],
    ['month', '2026-03-01T00:00:00Z', '31 days'],
    ['year', '2025-01-01T00:00:00Z', '365 days'],
    ['year', '2024-01-01T00:00:00Z', '366 days'],
  ])('names one %s bar from %s %j', (bucketSize, bucket, duration) => {
    const { from, to } = bucketSelectionRange(bucket, bucket, bucketSize, null, null);

    expect(formatRangeDuration(from, to)).toBe(duration);
  });
});

describe('getPresetAnchor', () => {
  const lastBar = { bucket: '2024-03-01T00:00:00Z' };

  it('takes the latest timestamp inside the last bar', () => {
    expect(getPresetAnchor({ ...lastBar, latest_ts: '2024-03-12T10:00:00Z' }, 'month', '2024-03-20T00:00:00Z')).toBe('2024-03-12T10:00:00.000Z');
  });

  it('takes the latest case evidence inside the last bar', () => {
    expect(getPresetAnchor(lastBar, 'month', '2024-03-20T00:00:00Z')).toBe('2024-03-20T00:00:00.000Z');
  });

  // Off UTC, JavaScript reads such a time in the local zone.
  it('reads the latest timestamps without a zone as UTC', () => {
    expect(getPresetAnchor({ ...lastBar, latest_ts: '2024-03-12T00:30:00' }, 'month', null)).toBe('2024-03-12T00:30:00.000Z');
    expect(getPresetAnchor(lastBar, 'month', '2024-03-20 00:30:00')).toBe('2024-03-20T00:30:00.000Z');
  });

  it('takes the end of the last bar without evidence inside it', () => {
    expect(getPresetAnchor(lastBar, 'month', '2025-01-01T00:00:00Z')).toBe('2024-03-31T23:59:59.000Z');
    expect(getPresetAnchor(lastBar, 'month', null)).toBe('2024-03-31T23:59:59.000Z');
  });
});

describe('preset ranges', () => {
  const anchor = new Date('2024-03-01T05:00:00Z');

  it('covers whole UTC days up to the anchor day', () => {
    expect(lastDaysRange(anchor, 1)).toEqual({ from: '2024-03-01T00:00:00', to: '2024-03-01T23:59:59.999999999' });
    expect(lastDaysRange(anchor, 2)).toEqual({ from: '2024-02-29T00:00:00', to: '2024-03-01T23:59:59.999999999' });
  });

  it('counts months back from the anchor day', () => {
    expect(lastMonthsRange(anchor, 3)).toEqual({ from: '2023-12-01T00:00:00', to: '2024-03-01T23:59:59.999999999' });
  });

  // JavaScript moves a day that the earlier month does not have into the
  // month after it.
  it('rolls a missing day over into the next month', () => {
    expect(lastMonthsRange(new Date('2024-05-31T05:00:00Z'), 3).from).toBe('2024-03-02T00:00:00');
  });

  // The latest evidence is 2026-10-15 12:34:56 UTC, inside the last bar. A
  // week, month or year bar ends days to months later, and an hour or minute
  // bar earlier the same day: every preset ends on the day of the evidence.
  it.each([
    ['minute', '2026-10-15T12:34:00Z'],
    ['hour', '2026-10-15T12:00:00Z'],
    ['day', '2026-10-15T00:00:00Z'],
    ['week', '2026-10-12T00:00:00Z'],
    ['month', '2026-10-01T00:00:00Z'],
    ['year', '2026-01-01T00:00:00Z'],
  ])('end on the day of the latest evidence with %s bars', (bucketSize, lastBucket) => {
    const dayEnd = '2026-10-15T23:59:59.999999999';
    for (const lastBar of [{ bucket: lastBucket }, { bucket: lastBucket, latest_ts: '2026-10-15T12:34:56.123456789Z' }]) {
      const anchor = new Date(getPresetAnchor(lastBar, bucketSize, '2026-10-15T12:34:56Z'));

      expect(anchor.toISOString().slice(0, 19)).toBe('2026-10-15T12:34:56');
      expect(lastDaysRange(anchor, 2)).toEqual({ from: '2026-10-14T00:00:00', to: dayEnd });
      expect(lastDaysRange(anchor, 7)).toEqual({ from: '2026-10-09T00:00:00', to: dayEnd });
      expect(lastDaysRange(anchor, 30)).toEqual({ from: '2026-09-16T00:00:00', to: dayEnd });
      expect(lastMonthsRange(anchor, 3)).toEqual({ from: '2026-07-15T00:00:00', to: dayEnd });
    }
  });

  // A latest case timestamp past the last bar (a far-future outlier) gives
  // way to the end of the last bar.
  it('end on the day the last bar ends before an outlier', () => {
    const anchor = new Date(getPresetAnchor({ bucket: '2026-10-15T09:00:00Z' }, 'hour', '2099-01-01T00:00:00Z'));

    expect(lastDaysRange(anchor, 2)).toEqual({ from: '2026-10-14T00:00:00', to: '2026-10-15T23:59:59.999999999' });
  });
});

describe('withEmptyBuckets', () => {
  const at = (...buckets: string[]): TimeBucket[] => buckets.map((bucket) => ({
    bucket,
    total: 1,
    type_counts: {},
    max_score: 0,
  }));
  const fill = (buckets: TimeBucket[], bucketSize: string, from: string | null = null, to: string | null = null, maxBars = 100) => (
    withEmptyBuckets(buckets, bucketSize, maxBars, emptyCountBucket, from, to)
  );
  const times = (buckets: TimeBucket[]) => buckets.map((bucket) => `${bucket.bucket} ${bucket.total}`);

  it('draws the empty buckets between the server buckets', () => {
    expect(times(fill(at('2024-03-01T00:00:00Z', '2024-03-03T00:00:00Z'), 'day'))).toEqual([
      '2024-03-01T00:00:00Z 1',
      '2024-03-02T00:00:00Z 0',
      '2024-03-03T00:00:00Z 1',
    ]);
  });

  it('returns the same array when there is nothing to fill', () => {
    const none: TimeBucket[] = [];
    const adjacent = at('2024-03-01T00:00:00Z', '2024-03-02T00:00:00Z');

    expect(fill(none, 'day')).toBe(none);
    expect(fill(adjacent, 'day')).toBe(adjacent);
  });

  it('extends to the buckets that hold the ends of a range, with weeks from Monday', () => {
    // 2024-03-01 is a Friday; 2024-03-13 a Wednesday.
    expect(times(fill(at('2024-03-04T00:00:00Z'), 'week', '2024-03-01T12:00:00', '2024-03-13T00:00:00'))).toEqual([
      '2024-02-26T00:00:00Z 0',
      '2024-03-04T00:00:00Z 1',
      '2024-03-11T00:00:00Z 0',
    ]);
  });

  it('draws the empty buckets across a leap day and the turn of a year', () => {
    expect(times(fill(at('2024-02-28T00:00:00Z', '2024-03-01T00:00:00Z'), 'day'))).toEqual([
      '2024-02-28T00:00:00Z 1',
      '2024-02-29T00:00:00Z 0',
      '2024-03-01T00:00:00Z 1',
    ]);
    expect(times(fill(at('2025-11-01T00:00:00Z', '2026-02-01T00:00:00Z'), 'month'))).toEqual([
      '2025-11-01T00:00:00Z 1',
      '2025-12-01T00:00:00Z 0',
      '2026-01-01T00:00:00Z 0',
      '2026-02-01T00:00:00Z 1',
    ]);
    expect(times(fill(at('2025-12-22T00:00:00Z', '2026-01-05T00:00:00Z'), 'week'))).toEqual([
      '2025-12-22T00:00:00Z 1',
      '2025-12-29T00:00:00Z 0',
      '2026-01-05T00:00:00Z 1',
    ]);
  });

  it('never cuts off a server bucket outside the range', () => {
    expect(times(fill(at('2024-03-01T00:00:00Z', '2024-03-05T00:00:00Z'), 'day', '2024-03-02T00:00:00', '2024-03-03T00:00:00'))).toEqual([
      '2024-03-01T00:00:00Z 1',
      '2024-03-02T00:00:00Z 0',
      '2024-03-03T00:00:00Z 0',
      '2024-03-04T00:00:00Z 0',
      '2024-03-05T00:00:00Z 1',
    ]);
  });

  it('keeps the server buckets when the filled ones exceed the bar limit or a time is unreadable', () => {
    const spread = at('2024-03-01T00:00:00Z', '2024-03-04T00:00:00Z');
    const unreadable = at('2024-03-01T00:00:00Z', 'soon');

    expect(fill(spread, 'day', null, null, 3)).toBe(spread);
    expect(fill(spread, 'day', null, null, 4)).toHaveLength(4);
    expect(fill(unreadable, 'day')).toBe(unreadable);
  });

  it('fills score buckets with empty score buckets', () => {
    const scored = [
      { ...emptyScoreBucket('2024-03-01T10:00:00Z'), count: 2 },
      { ...emptyScoreBucket('2024-03-01T12:00:00Z'), count: 3 },
    ];

    expect(withEmptyBuckets(scored, 'hour', 10, emptyScoreBucket, null, null)).toEqual([
      scored[0],
      { bucket: '2024-03-01T11:00:00Z', max_score: 0, sum_score: 0, count: 0, hostname_counts: {} },
      scored[1],
    ]);
  });

  it('makes empty count buckets', () => {
    expect(emptyCountBucket('2024-03-01T00:00:00Z')).toEqual({
      bucket: '2024-03-01T00:00:00Z', total: 0, type_counts: {}, hostname_counts: {}, max_score: 0,
    });
  });
});
