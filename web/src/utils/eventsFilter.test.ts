import { describe, expect, it } from 'vitest';
import { DEFAULT_FILTERS, type Filters } from '../hooks/useAppState';
import { buildEventsFilter } from './eventsFilter';

describe('buildEventsFilter', () => {
  it('sends only the modes and the annotation lists for the default filters', () => {
    expect(buildEventsFilter(DEFAULT_FILTERS, {})).toStrictEqual({
      objectTypes: undefined,
      objectTypeMode: 'include',
      timeKinds: undefined,
      timeKindMode: 'include',
      timeBases: undefined,
      timeBasisMode: 'include',
      recordKinds: undefined,
      detectionBearing: undefined,
      search: undefined,
      tags: undefined,
      tagLogic: 'or',
      bookmarkedBy: [],
      taggedBy: [],
      commentedBy: [],
      minScore: undefined,
      hostnames: undefined,
      scanStates: undefined,
    });
  });

  it('maps every filter', () => {
    const filters: Filters = {
      from: '2026-05-01T00:00:00',
      to: '2026-05-02T00:00:00',
      search: 'mimikatz',
      selectedTypes: ['file'],
      objectTypeMode: 'exclude',
      selectedTimeKinds: ['MODIFIED'],
      timeKindMode: 'exclude',
      selectedTimeBases: ['event'],
      timeBasisMode: 'exclude',
      selectedRecordKinds: ['finding'],
      detectionBearing: true,
      selectedTags: ['a,b'],
      tagLogic: 'and',
      bookmarkedBy: ['human'],
      taggedBy: ['agent'],
      commentedBy: ['human', 'agent'],
      minScore: 60,
      selectedHostnames: ['host-1'],
      selectedScanStates: ['partial'],
    };

    expect(buildEventsFilter(filters, {})).toStrictEqual({
      objectTypes: ['file'],
      objectTypeMode: 'exclude',
      timeKinds: ['MODIFIED'],
      timeKindMode: 'exclude',
      timeBases: ['event'],
      timeBasisMode: 'exclude',
      recordKinds: ['finding'],
      detectionBearing: true,
      search: 'mimikatz',
      tags: ['a,b'],
      tagLogic: 'and',
      bookmarkedBy: ['human'],
      taggedBy: ['agent'],
      commentedBy: ['human', 'agent'],
      minScore: 60,
      hostnames: ['host-1'],
      scanStates: ['partial'],
    });
  });

  it('sends every spelling of a selected time kind', () => {
    const filter = (selectedTimeKinds: string[]) => (
      buildEventsFilter({ ...DEFAULT_FILTERS, selectedTimeKinds }, {}).timeKinds
    );
    expect(filter(['LAST_RUN', 'CREATED'])).toEqual(['LAST_RUN', 'LASTRUN', 'CREATED']);
    expect(filter(['LASTRUN'])).toEqual(['LAST_RUN', 'LASTRUN']);
    expect(filter(['UNTIMED', 'INVALID_OUT_OF_RANGE'])).toEqual(['UNTIMED', 'INVALID_OUT_OF_RANGE']);
  });

  it('takes the date window from the scope, not from the filters', () => {
    const filters = { ...DEFAULT_FILTERS, from: '2026-05-01T00:00:00', to: '2026-05-02T00:00:00' };

    expect(buildEventsFilter(filters, {})).not.toHaveProperty('from');
    expect(buildEventsFilter(filters, {
      from: '2026-05-01T06:00:00',
      to: undefined,
      minDate: '2000-01-01T00:00:00Z',
      maxDate: '2026-06-17T12:00:00',
      includeUntimed: false,
    })).toMatchObject({
      from: '2026-05-01T06:00:00',
      to: undefined,
      minDate: '2000-01-01T00:00:00Z',
      maxDate: '2026-06-17T12:00:00',
      includeUntimed: false,
    });
  });

  it('drops a minimum score of zero', () => {
    expect(buildEventsFilter({ ...DEFAULT_FILTERS, minScore: 0 }, {}).minScore).toBeUndefined();
  });
});
