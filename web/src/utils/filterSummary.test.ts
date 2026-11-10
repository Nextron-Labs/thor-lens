import { describe, expect, it } from 'vitest';
import { DEFAULT_FILTERS } from '../hooks/useAppState';
import { getActiveFilters } from './filterSummary';
import { scoreBandColor } from './thorScore';

describe('getActiveFilters minimum score', () => {
  const minScoreFilter = (minScore: number) => (
    getActiveFilters({ ...DEFAULT_FILTERS, minScore }, []).find((filter) => filter.key === 'min-score')
  );

  it('names the band a minimum starts, in the colour of the lowest band it keeps', () => {
    expect([10, 21, 40, 55, 60, 70, 81].map(minScoreFilter)).toEqual([
      { key: 'min-score', label: 'Minimum score', value: '10+', fullValue: '10+', color: scoreBandColor('unscored', 'token') },
      { key: 'min-score', label: 'Minimum score', value: '21+ (Info)', fullValue: '21+ (Info)', color: scoreBandColor('info', 'token') },
      { key: 'min-score', label: 'Minimum score', value: '40+ (Notice)', fullValue: '40+ (Notice)', color: scoreBandColor('notice', 'token') },
      { key: 'min-score', label: 'Minimum score', value: '55+', fullValue: '55+', color: scoreBandColor('notice', 'token') },
      { key: 'min-score', label: 'Minimum score', value: '60+ (Warning)', fullValue: '60+ (Warning)', color: scoreBandColor('warning', 'token') },
      { key: 'min-score', label: 'Minimum score', value: '70+', fullValue: '70+', color: scoreBandColor('warning', 'token') },
      { key: 'min-score', label: 'Minimum score', value: '81+ (Alert)', fullValue: '81+ (Alert)', color: scoreBandColor('alert', 'token') },
    ]);
  });

  it('has no minimum score filter at 0', () => {
    expect(minScoreFilter(0)).toBeUndefined();
  });
});
