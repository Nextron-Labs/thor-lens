import { describe, expect, it } from 'vitest';
import type { ExclusionFilter } from '../api/types';
import { DEFAULT_FILTERS, type Filters } from '../hooks/useAppState';
import { getActiveFilters, withoutFilter } from './filterSummary';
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

describe('getActiveFilters date range', () => {
  const rangeValue = (from: string | null, to: string | null) => (
    getActiveFilters({ ...DEFAULT_FILTERS, from, to }, []).find((filter) => filter.key === 'time-range')?.value
  );

  // Dates alone while the range covers whole UTC days: it starts at 00:00 and
  // its inclusive end is in the last second of a day, as the presets and the
  // day bars set it. Any other range shows its times, to the minute, or to the
  // second when both ends are in the same minute. A day both ends share is
  // written once.
  it.each<[string, string | null, string | null, string]>([
    ['whole days', '2026-07-28T00:00:00', '2026-08-03T23:59:59.999999999', '2026-07-28 → 2026-08-03 UTC'],
    ['one whole day', '2026-08-03T00:00:00', '2026-08-03T23:59:59.999999999', '2026-08-03 UTC'],
    ['an hour bar', '2026-08-03T10:00:00', '2026-08-03T10:59:59.999999999', '2026-08-03 10:00 → 10:59 UTC'],
    ['a time pivot', '2026-08-03T18:34:01', '2026-08-03T19:34:01', '2026-08-03 18:34 → 19:34 UTC'],
    ['a range over midnight', '2026-08-02T22:00:00', '2026-08-03T01:59:59.999999999', '2026-08-02 22:00 → 2026-08-03 01:59 UTC'],
    ['hour bars over days', '2026-08-01T10:00:00', '2026-08-03T14:59:59.999999999', '2026-08-01 10:00 → 2026-08-03 14:59 UTC'],
    ['an end at midnight', '2026-08-03T00:00:00', '2026-08-04T00:00:00', '2026-08-03 00:00 → 2026-08-04 00:00 UTC'],
    ['a minute bar', '2026-08-03T10:42:00', '2026-08-03T10:42:59.999999999', '2026-08-03 10:42:00 → 10:42:59 UTC'],
    ['times with an offset', '2026-08-03T12:00:00+02:00', '2026-08-03T13:00:00Z', '2026-08-03 10:00 → 13:00 UTC'],
    ['a start at midnight', '2026-08-03T00:00:00', null, 'from 2026-08-03 UTC'],
    ['a later start', '2026-08-03T10:00:00', null, 'from 2026-08-03 10:00 UTC'],
    ['an end of day', null, '2026-08-03T23:59:59.999999999', 'through 2026-08-03 UTC'],
    ['an earlier end', null, '2026-08-03T10:59:59.999999999', 'through 2026-08-03 10:59 UTC'],
  ])('shows %s', (_, from, to, expected) => {
    expect(rangeValue(from, to)).toBe(expected);
  });
});

describe('withoutFilter', () => {
  const EVERY_FILTER: Filters = {
    from: '2026-08-03T10:00:00',
    to: '2026-08-03T10:59:59.999999999',
    search: 'payload',
    selectedTypes: ['file'],
    objectTypeMode: 'exclude',
    selectedTimeKinds: ['MODIFIED'],
    timeKindMode: 'exclude',
    selectedTimeBases: ['occurrence'],
    timeBasisMode: 'exclude',
    selectedRecordKinds: ['assessment'],
    detectionBearing: true,
    selectedTags: ['cobalt-strike'],
    tagLogic: 'and',
    bookmarkedBy: ['human'],
    taggedBy: ['agent'],
    commentedBy: ['human'],
    minScore: 60,
    selectedHostnames: ['host1'],
    selectedScanStates: ['partial'],
  };
  const EXCLUSIONS: ExclusionFilter[] = [
    { id: 1, pattern: 'C:\\Temp', filter_type: 'path', created_at: '2026-01-01T00:00:00Z' },
  ];
  const chips = (filters: Filters) => getActiveFilters(filters, EXCLUSIONS).map((filter) => filter.key);
  const EVERY_CHIP = chips(EVERY_FILTER);

  it('starts from a chip for every filter', () => {
    expect(EVERY_CHIP).toEqual([
      'time-range', 'search', 'object-types', 'time-kinds', 'time-bases', 'record-kinds', 'detection-bearing',
      'hostnames', 'scan-states', 'min-score', 'tags', 'bookmarked-by', 'tagged-by', 'commented-by', 'exclusions',
    ]);
  });

  // Detection-bearing evidence is assessment evidence: the role takes the
  // scope with it.
  it.each(EVERY_CHIP.filter((key) => !['time-range', 'exclusions'].includes(key)))('removes only %s', (key) => {
    expect(chips(withoutFilter(EVERY_FILTER, key))).toEqual(EVERY_CHIP.filter((other) => (
      other !== key && !(key === 'record-kinds' && other === 'detection-bearing')
    )));
  });

  it('keeps the include or exclude modes and the tag logic, as the panel\'s Clear does', () => {
    expect(withoutFilter(EVERY_FILTER, 'object-types')).toEqual({ ...EVERY_FILTER, selectedTypes: [] });
    expect(withoutFilter(EVERY_FILTER, 'tags')).toEqual({ ...EVERY_FILTER, selectedTags: [] });
  });

  it.each(['time-range', 'exclusions'])('leaves %s to the brush selection and the panel', (key) => {
    expect(withoutFilter(EVERY_FILTER, key)).toBe(EVERY_FILTER);
  });
});
