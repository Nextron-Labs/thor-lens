import { describe, expect, it } from 'vitest';
import { timedAssessmentPercent, timelinePointCount } from './caseCoverage';

describe('timedAssessmentPercent', () => {
  it.each([
    [9_999, 10_000, '99.9'],
    [999_600, 1_000_000, '99.9'],
    [999_999_999, 1_000_000_000, '99.9'],
    [10_000, 10_000, '100.0'],
    [2, 3, '66.6'],
    [1, 3, '33.3'],
    [29, 100, '29.0'],
    [7, 10, '70.0'],
    [1, 10_000, '0.0'],
    [0, 10, '0.0'],
  ])('shows %s of %s as %s', (timed, total, percent) => {
    expect(timedAssessmentPercent(timed, total)).toBe(percent);
  });

  it('shows no coverage without assessments', () => {
    expect(timedAssessmentPercent(0, 0)).toBe('0.0');
  });
});

describe('timelinePointCount', () => {
  it('takes the timed rows the metadata reports', () => {
    expect(timelinePointCount({ timeline_timed_rows: 0, timeline_rows: 10, untimed_rows: 2 })).toBe(0);
    expect(timelinePointCount({ timeline_timed_rows: 7, timeline_rows: 10, untimed_rows: 2 })).toBe(7);
  });

  it('subtracts the untimed rows in older metadata', () => {
    expect(timelinePointCount({ timeline_rows: 10, untimed_rows: 2 })).toBe(8);
    expect(timelinePointCount({ timeline_rows: 10 })).toBe(10);
    expect(timelinePointCount({ timeline_rows: 2, untimed_rows: 5 })).toBe(0);
    expect(timelinePointCount({})).toBe(0);
  });
});
