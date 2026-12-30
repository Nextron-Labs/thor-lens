import { describe, expect, it } from 'vitest';
import { DEFAULT_FILTERS, type Filters } from '../hooks/useTimelineFilters';
import { documentTitle, formatUrlState, parseUrlState, type UrlState } from './urlState';

const EVENT_ID = '00000000000000ab';

function state(overrides: Partial<UrlState> = {}, filters: Partial<Filters> = {}): UrlState {
  return {
    caseName: 'case1',
    view: 'timeline',
    eventId: null,
    lane: null,
    operationsTab: null,
    systemSection: null,
    systemKey: null,
    rule: null,
    ruleHost: null,
    filters: { ...DEFAULT_FILTERS, ...filters },
    fullCase: false,
    ...overrides,
  };
}

describe('urlState', () => {
  it('keeps the open section of Operations, and only there', () => {
    expect(formatUrlState(state({ view: 'operations', operationsTab: 'connect' })))
      .toBe('?case=case1&view=operations&tab=connect');
    // The overview is the default, and other views have no sections.
    expect(formatUrlState(state({ view: 'operations', operationsTab: 'overview' }))).toBe('?case=case1&view=operations');
    expect(formatUrlState(state({ view: 'timeline', operationsTab: 'connect' }))).toBe('?case=case1&view=timeline');
    expect(parseUrlState('?case=case1&view=operations&tab=senders').operationsTab).toBe('senders');
    expect(parseUrlState('?case=case1&view=operations&tab=nowhere').operationsTab).toBeNull();
  });

  it('keeps the System view, its section, its system and the event whose details it shows', () => {
    const address = formatUrlState(state({ view: 'system', eventId: EVENT_ID }));
    expect(address).toBe(`?case=case1&view=system&event=${EVENT_ID}`);
    expect(parseUrlState(address)).toMatchObject({ view: 'system', eventId: EVENT_ID, systemSection: null, systemKey: null });

    const files = formatUrlState(state({ view: 'system', systemSection: 'files', systemKey: 'web01|S-1|' }));
    expect(files).toBe('?case=case1&view=system&section=files&system=web01%7CS-1%7C');
    expect(parseUrlState(files)).toMatchObject({ view: 'system', systemSection: 'files', systemKey: 'web01|S-1|' });
    // A list is a section like a tree.
    expect(parseUrlState('?case=case1&view=system&section=scheduled-tasks').systemSection).toBe('scheduled-tasks');
    // The process tree is the default, and other views have no section.
    expect(formatUrlState(state({ view: 'system', systemSection: 'processes' }))).toBe('?case=case1&view=system');
    expect(formatUrlState(state({ view: 'timeline', systemSection: 'registry', systemKey: 'a' }))).toBe('?case=case1&view=timeline');
    expect(parseUrlState('?case=case1&view=system&section=No%20Such').systemSection).toBeNull();
  });

  it('writes only what differs from the defaults, in a fixed order', () => {
    expect(formatUrlState(state())).toBe('?case=case1&view=timeline');
    expect(formatUrlState(state({ lane: 'actionable' }))).toBe('?case=case1&view=timeline');
    expect(formatUrlState(state(
      { view: 'case', eventId: EVENT_ID, lane: 'dismissed', fullCase: true },
      { search: 'cmd.exe /c', minScore: 60, selectedHostnames: ['host,1', 'host2'], tagLogic: 'and' },
    ))).toBe(
      `?case=case1&view=case&event=${EVENT_ID}&lane=dismissed&q=cmd.exe+%2Fc&min_score=60`
        + '&host=host%2C1&host=host2&tag_logic=and&full_case=1',
    );
  });

  it('reads back every filter it writes', () => {
    const written = state({ view: 'agents', eventId: EVENT_ID, lane: 'needs_review', fullCase: true }, {
      from: '2024-01-10T11:30:00',
      to: '2024-01-10T12:30:00.999999999',
      search: 'evil “quoted” & more',
      selectedTypes: ['file', 'process'],
      objectTypeMode: 'exclude',
      selectedTimeKinds: ['MODIFIED'],
      timeKindMode: 'exclude',
      selectedTimeBases: ['none'],
      timeBasisMode: 'exclude',
      selectedRecordKinds: ['assessment'],
      detectionBearing: true,
      selectedTags: ['a,b', 'c'],
      tagLogic: 'and',
      bookmarkedBy: ['human'],
      taggedBy: ['agent'],
      commentedBy: ['human', 'agent'],
      minScore: 81,
      selectedHostnames: ['WS-01'],
      selectedScanStates: ['partial', 'complete'],
    });

    expect(parseUrlState(formatUrlState(written))).toEqual(written);
  });

  it('ignores unknown parameters and values it cannot use', () => {
    expect(parseUrlState(
      '?view=bogus&lane=nowhere&event=XYZ&min_score=high&type_mode=sideways&tag_logic=xor'
        + '&bookmarked_by=robot&scan_state=lost&detection=yes&full_case=true&colour=red',
    )).toEqual({ ...state(), caseName: null, view: null });
    expect(parseUrlState('?min_score=101').filters.minScore).toBe(0);
    expect(parseUrlState('?min_score=-5').filters.minScore).toBe(0);
  });

  it('keeps only time bounds the server reads', () => {
    const bounds = (from: string, to = '') => {
      const { filters } = parseUrlState(`?from=${encodeURIComponent(from)}&to=${encodeURIComponent(to)}`);
      return [filters.from, filters.to];
    };
    expect(bounds('2024-01-10')).toEqual(['2024-01-10', null]);
    expect(bounds('2024-01-10T12:00:00+02:00')).toEqual(['2024-01-10T12:00:00+02:00', null]);
    expect(bounds('yesterday')).toEqual([null, null]);
    expect(bounds('2024-02-30')).toEqual([null, null]);
    expect(bounds('2024-01-10T24:00:00')).toEqual([null, null]);
    expect(bounds('1601-01-01')).toEqual([null, null]);
    // A range that ends before it starts is no range.
    expect(bounds('2024-01-11', '2024-01-10')).toEqual([null, null]);
  });

  it('names the shown event, the view and the case in the title', () => {
    expect(documentTitle('operations', 'case1')).toBe('Operations · case1 — THOR Lens');
    expect(documentTitle('system', 'case1', 'test.exe')).toBe('test.exe · System · case1 — THOR Lens');
    expect(documentTitle('timeline', 'case1', 'Suspicious file')).toBe('Suspicious file · Timeline · case1 — THOR Lens');
  });
});
