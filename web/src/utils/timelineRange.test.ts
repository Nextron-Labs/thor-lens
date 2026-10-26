import { describe, expect, it } from 'vitest';
import type { TimeBucket } from '../api/types';
import {
  emptyCountBucket,
  emptyScoreBucket,
  formatBucketLabel,
  formatUtcFilterDateTime,
  formatUtcInclusiveRangeEnd,
  getBucketRangeEnd,
  getLogScaledHeightPercent,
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

  it('reads a bucket time without a zone as UTC', () => {
    expect(formatBucketLabel('2024-03-01 23:30:00', 'hour')).toBe('2024-03-01 23:30 UTC');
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
    // An offset is dropped, not applied.
    ['2024-03-01T10:20:30+02:00', '2024-03-01T10:20:30'],
    ['2024-03-01T10:20:30-0530', '2024-03-01T10:20:30'],
    ['2024-03-01', '2024-03-01'],
  ])('normalizes %j to %j', (value, normalized) => {
    expect(normalizeTimelineDateTime(value)).toBe(normalized);
  });

  it('parses a timeline time as UTC to the second', () => {
    expect(parseUtcTimelineDateTime('2024-03-01T10:20:30.999+02:00').toISOString()).toBe('2024-03-01T10:20:30.000Z');
    expect(parseUtcTimelineDateTime('2024-03-01').toISOString()).toBe('2024-03-01T00:00:00.000Z');
    expect(Number.isNaN(parseUtcTimelineDateTime('soon').getTime())).toBe(true);
  });

  it.each([
    [null, null, true],
    ['', null, false],
    [null, '2024-03-01T10:00:00', false],
    ['2024-03-01T10:00:00Z', '2024-03-01 10:00:00.5', true],
    ['2024-03-01T10:00:00', '2024-03-01T10:00:01', false],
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
