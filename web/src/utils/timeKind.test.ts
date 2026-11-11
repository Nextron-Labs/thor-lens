import { describe, expect, it } from 'vitest';
import { DEFAULT_FILTERS } from '../hooks/useAppState';
import { getActiveFilters } from './filterSummary';
import {
  canonicalTimeKind,
  expandTimeKinds,
  mergeTimeKindCounts,
  timeKindLabel,
  timeKindRawValues,
} from './timeKind';

describe('timeKindLabel', () => {
  it.each([
    ['MODIFIED', 'Modified'],
    ['IMAGE_ACCESSED', 'Image accessed'],
    ['LINK_INFO_CREATED', 'Link info created'],
    ['EVENT_TIME', 'Event time'],
    ['EVENT_TIME_NATIVE', 'Event time (native)'],
    ['LOG_TIME_EXTRACTED', 'Log time (extracted)'],
    ['LASTRUN', 'Last run'],
    ['LAST_RUN', 'Last run'],
    ['NEXTRUN', 'Next run'],
    ['START_TIMES', 'Start time'],
    ['EXECUTION_TIMES', 'Execution time'],
    ['DATE_ACCESS', 'Date accessed'],
    ['UNTIMED', 'Untimed'],
    ['INVALID_OUT_OF_RANGE', 'Out-of-range timestamp'],
    // Abbreviations stay upper case.
    ['MFT_FILE_NAME_CREATED', 'MFT file name created'],
    ['PE_INFO_CREATION_TIMESTAMP', 'PE info creation timestamp'],
    ['EXECUTABLE_USN_CHANGE_TIME', 'Executable USN change time'],
    ['OS_BUILD_TIME', 'OS build time'],
    // A value that is not an upper-case identifier shows as stored.
    ['(empty)', '(empty)'],
    ['Custom time', 'Custom time'],
    ['', ''],
  ])('%j reads %j', (kind, label) => {
    expect(timeKindLabel(kind)).toBe(label);
  });
});

describe('time kind spellings', () => {
  it('keeps one spelling of each time kind', () => {
    expect(['LASTRUN', 'LAST_RUN', 'NEXTRUN', 'MODIFIED'].map(canonicalTimeKind))
      .toEqual(['LAST_RUN', 'LAST_RUN', 'NEXTRUN', 'MODIFIED']);
    expect(timeKindRawValues('LASTRUN')).toEqual(['LAST_RUN', 'LASTRUN']);
    expect(timeKindRawValues('LAST_RUN')).toEqual(['LAST_RUN', 'LASTRUN']);
    expect(timeKindRawValues('MODIFIED')).toEqual(['MODIFIED']);
  });

  it('adds up the counts of the spellings of a time kind', () => {
    expect(mergeTimeKindCounts({ LASTRUN: 202, LAST_RUN: 108, NEXTRUN: 202, MODIFIED: 5 }))
      .toEqual({ LAST_RUN: 310, NEXTRUN: 202, MODIFIED: 5 });
    expect(mergeTimeKindCounts({ LASTRUN: 3 })).toEqual({ LAST_RUN: 3 });
    expect(mergeTimeKindCounts({})).toEqual({});
  });

  it('filters a time kind on all of its spellings, once each', () => {
    expect(expandTimeKinds(['LAST_RUN', 'CREATED'])).toEqual(['LAST_RUN', 'LASTRUN', 'CREATED']);
    expect(expandTimeKinds(['LASTRUN', 'LAST_RUN'])).toEqual(['LAST_RUN', 'LASTRUN']);
    expect(expandTimeKinds([])).toEqual([]);
  });
});

describe('the Time kinds filter chip', () => {
  it('names the selected time kinds by their labels', () => {
    const chip = (selectedTimeKinds: string[], timeKindMode: 'include' | 'exclude' = 'include') => (
      getActiveFilters({ ...DEFAULT_FILTERS, selectedTimeKinds, timeKindMode }, [])
        .find((filter) => filter.key === 'time-kinds')
    );
    expect(chip(['LAST_RUN', 'IMAGE_ACCESSED'], 'exclude')).toMatchObject({
      label: 'Time kinds excluded',
      value: 'Last run, Image accessed',
      fullValue: 'Last run, Image accessed',
    });
    // An older selection may hold two spellings of one time kind.
    expect(chip(['LASTRUN', 'LAST_RUN', 'EVENT_TIME_NATIVE'])).toMatchObject({
      label: 'Time kinds',
      value: 'Last run, Event time (native)',
    });
  });
});
