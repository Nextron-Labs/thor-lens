import { describe, expect, it } from 'vitest';
import { fitHistogramRange } from './histogramFit';

const month = (bucket: string, points: number) => ({ bucket: `${bucket}-01T00:00:00Z`, points });

// The months from the first to the last bar of a result, side by side.
const WINDOW = [month('2000-01', 1000), month('2026-08', 1000)];

describe('fitHistogramRange', () => {
  it('leaves out the few points that hold the axis open', () => {
    // On the Windows case, Min score 70+: 14 of 350 points lie years before
    // the other 336.
    const bars = [
      month('2012-02', 1),
      month('2024-04', 13),
      month('2026-01', 6),
      month('2026-07', 30),
      month('2026-08', 300),
    ];

    expect(fitHistogramRange(bars, WINDOW, 'month')).toEqual({
      from: '2026-01-01T00:00:00',
      to: '2026-08-31T23:59:59.999999999',
    });
  });

  it('keeps every point when the stretch that holds most is not much shorter', () => {
    // The last two bars hold the share, over 13 of the 25 months.
    const bars = [month('2020-01', 4), month('2021-01', 50), month('2022-01', 46)];

    expect(fitHistogramRange(bars, WINDOW, 'month')).toEqual({
      from: '2020-01-01T00:00:00',
      to: '2022-01-31T23:59:59.999999999',
    });
  });

  it('fits one bar', () => {
    expect(fitHistogramRange([month('2026-08', 3)], WINDOW, 'month')).toEqual({
      from: '2026-08-01T00:00:00',
      to: '2026-08-31T23:59:59.999999999',
    });
  });

  it('prefers the later of two equally short stretches', () => {
    // Day 1 and 2 hold 96 of the 100 points, and so do day 2 and 3.
    const day = (bucket: string, points: number) => ({ bucket: `${bucket}T00:00:00Z`, points });
    const bars = [day('2025-01-01', 2), day('2026-01-01', 2), day('2026-01-02', 94), day('2026-01-03', 2)];

    expect(fitHistogramRange(bars, WINDOW, 'day')).toEqual({
      from: '2026-01-02T00:00:00',
      to: '2026-01-03T23:59:59.999999999',
    });
  });

  it.each<[string, Array<{ bucket: string; points: number }>, Array<{ bucket: string }>]>([
    ['nothing to fit', [], WINDOW],
    ['bars without points', [month('2026-08', 0)], WINDOW],
    ['nothing drawn', [month('2026-08', 3)], []],
    ['the axis the chart draws already', WINDOW, WINDOW],
    ['an axis not clearly shorter', [month('2001-01', 500), month('2026-08', 500)], WINDOW],
    ['a bar whose time cannot be read', [{ bucket: 'soon', points: 3 }], WINDOW],
  ])('finds no fit for %s', (_, bars, drawn) => {
    expect(fitHistogramRange(bars, drawn, 'month')).toBeNull();
  });
});
