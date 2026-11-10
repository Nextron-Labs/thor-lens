import { describe, expect, it } from 'vitest';
import type { ScoreBucket, TimeBucket } from '../api/types';
import { toBarModel, type HistogramBarOptions } from './histogramBarModel';
import { scoreBandColor } from './thorScore';
import { emptyCountBucket } from './timelineRange';

const ALERT = scoreBandColor('alert', 'css');
const UNSCORED = scoreBandColor('unscored', 'css');

const TOTAL: TimeBucket = {
  bucket: '2024-03-01T00:00:00Z',
  total: 40,
  type_counts: { file: 40 },
  hostname_counts: { alpha: 20, beta: 15, gamma: 5 },
  max_score: 85,
};
const FILTERED: TimeBucket = { ...TOTAL, total: 10, hostname_counts: { alpha: 5, beta: 1, gamma: 4 } };

const OPTIONS: HistogramBarOptions = {
  bucketSize: 'day',
  maxValue: 200,
  hasBaseline: false,
  comparedHostnames: [],
  includeOther: true,
};

const pct = (value: number, max: number) => `${(Math.log1p(value) / Math.log1p(max)) * 100}%`;

describe('toBarModel', () => {
  it('draws a count bar from its total', () => {
    expect(toBarModel({ mode: 'count', bucket: TOTAL, totalBucket: TOTAL }, OPTIONS)).toEqual({
      mode: 'count',
      bucket: TOTAL,
      totalBucket: TOTAL,
      key: '2024-03-01T00:00:00Z',
      ariaLabel: '2024-03-01 UTC, 40 selected of 40 total timeline points, highest selected score 85, 3 hosts; largest contributor alpha with 20 timeline points, 50%',
      baselineHeight: pct(40, 200),
      baselineMinHeight: 4,
      baselineOpacity: 0,
      height: pct(40, 200),
      minHeight: 4,
      color: ALERT,
      hostStrip: [],
    });
  });

  it('draws the filtered count over the baseline with the compared hosts in a strip', () => {
    const model = toBarModel(
      { mode: 'count', bucket: FILTERED, totalBucket: TOTAL },
      { ...OPTIONS, hasBaseline: true, comparedHostnames: ['gamma', 'alpha'] },
    );

    expect(model.ariaLabel).toBe('2024-03-01 UTC, 10 selected of 40 total timeline points, highest selected score 85, host breakdown: gamma 4 timeline points, 40%; alpha 5 timeline points, 50%; Other hosts 1 timeline point, 10%');
    expect([model.baselineHeight, model.baselineOpacity, model.height, model.minHeight])
      .toEqual([pct(40, 200), 0.28, pct(10, 200), 8]);
    expect(model.hostStrip.map(({ key, count }) => [key, count])).toEqual([['gamma', 4], ['alpha', 5], ['__other__', 1]]);
  });

  it('draws the strip for one compared host', () => {
    const model = toBarModel({ mode: 'count', bucket: FILTERED, totalBucket: TOTAL }, { ...OPTIONS, comparedHostnames: ['alpha'] });

    expect(model.minHeight).toBe(8);
    expect(model.hostStrip.map(({ key, count }) => [key, count])).toEqual([['alpha', 5], ['__other__', 5]]);
  });

  it('leaves the hosts without timeline points out of the strip', () => {
    const model = toBarModel(
      { mode: 'count', bucket: { ...FILTERED, hostname_counts: { alpha: 10 } }, totalBucket: TOTAL },
      { ...OPTIONS, comparedHostnames: ['gamma', 'alpha'] },
    );

    expect(model.hostStrip.map(({ key }) => key)).toEqual(['alpha']);
  });

  it('names the first of tied hosts by name and rounds the shares', () => {
    const tied: TimeBucket = { ...TOTAL, total: 3, hostname_counts: { gamma: 1, beta: 1, alpha: 1 } };

    expect(toBarModel({ mode: 'count', bucket: tied, totalBucket: TOTAL }, OPTIONS).ariaLabel)
      .toBe('2024-03-01 UTC, 3 selected of 40 total timeline points, highest selected score 85, 3 hosts; largest contributor alpha with 1 timeline point, 33%');
    expect(toBarModel({ mode: 'count', bucket: tied, totalBucket: TOTAL }, { ...OPTIONS, comparedHostnames: ['beta'] }).ariaLabel)
      .toBe('2024-03-01 UTC, 3 selected of 40 total timeline points, highest selected score 85, host breakdown: beta 1 timeline point, 33%; Other hosts 2 timeline points, 67%');
  });

  it('says that an empty bucket has no host breakdown', () => {
    const empty = emptyCountBucket(TOTAL.bucket);

    expect(toBarModel({ mode: 'count', bucket: empty, totalBucket: TOTAL }, { ...OPTIONS, comparedHostnames: ['alpha'] }).ariaLabel)
      .toBe('2024-03-01 UTC, 0 selected of 40 total timeline points, highest selected score 0, no host breakdown available');
  });

  it('draws an empty bucket without a minimum height', () => {
    const empty = emptyCountBucket('2024-03-02T00:00:00Z');
    const model = toBarModel({ mode: 'count', bucket: empty, totalBucket: empty }, { ...OPTIONS, comparedHostnames: ['alpha'] });

    expect([model.height, model.minHeight, model.baselineMinHeight, model.color, model.hostStrip])
      .toEqual(['0%', 0, 0, UNSCORED, []]);
  });

  it('draws a score bar from its summed score, without a strip', () => {
    const total: ScoreBucket = { bucket: '2024-03-01T00:00:00Z', count: 40, sum_score: 600, max_score: 85, hostname_counts: { alpha: 20 } };
    const bucket: ScoreBucket = { ...total, count: 10, sum_score: 250.4, max_score: 84.6 };
    const model = toBarModel(
      { mode: 'score', bucket, totalBucket: total },
      { ...OPTIONS, maxValue: 900, hasBaseline: true, comparedHostnames: ['alpha'], includeOther: false },
    );

    expect(model).toMatchObject({
      mode: 'score',
      key: '2024-03-01T00:00:00Z',
      ariaLabel: '2024-03-01 UTC, 10 selected of 40 total timeline points, selected score 250, highest selected score 85, host distribution is based on timeline-point counts, host breakdown: alpha 20 timeline points, 100%',
      baselineHeight: pct(600, 900),
      baselineMinHeight: 4,
      baselineOpacity: 0.28,
      height: pct(250.4, 900),
      minHeight: 4,
      color: ALERT,
      hostStrip: [],
    });
  });
});
