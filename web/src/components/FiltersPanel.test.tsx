// @vitest-environment jsdom
import { createRef, useState, type ComponentProps } from 'react';
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ExclusionFilter } from '../api/types';
import { DEFAULT_FILTERS, type Filters } from '../hooks/useAppState';
import { theme } from '../theme';
import { getThorScoreBand, scoreBandColor } from '../utils/thorScore';
import { FiltersPanel } from './FiltersPanel';

// Every facet section sits in one Collapse, so counting the Collapse renders
// counts facet section renders. The real Collapse still renders.
const renders = vi.hoisted(() => ({ page: 0, sections: 0 }));
vi.mock('@mantine/core', async (importOriginal) => {
  const mantine = await importOriginal<typeof import('@mantine/core')>();
  function CountingCollapse(props: ComponentProps<typeof mantine.Collapse>) {
    renders.sections += 1;
    return <mantine.Collapse {...props} />;
  }
  return { ...mantine, Collapse: Object.assign(CountingCollapse, mantine.Collapse) };
});

beforeAll(() => {
  // Mantine needs browser APIs that jsdom does not implement.
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: (query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    }),
  });
  window.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
});

afterEach(cleanup);

type PanelProps = Omit<ComponentProps<typeof FiltersPanel>, 'filters' | 'onFiltersChange' | 'onSearchChange'>;

const PROPS: PanelProps = {
  objectTypeCounts: { file: 1234, process: 56, registry: 0 },
  objectTypeCountsLoading: false,
  facetCountsLoading: false,
  facetCountsError: null,
  timeKindCounts: { CREATED: 3, MODIFIED: 10 },
  timeBasisCounts: { occurrence: 7, artifact: 2, none: 1, custom: 7 },
  recordKindCounts: { assessment: 9, message: 2, other_role: 1 },
  assessmentRoleAvailable: true,
  tagCounts: { triage: 2, dropper: 1234 },
  hostnames: ['host-a', 'host-b', '(unknown)'],
  hostnameCounts: { 'host-a': 5, 'host-b': 1200, 'host-c': 0 },
  scanStateCounts: { complete: 7, receiving: 2, partial: 2, bogus: 3 },
  comparedHostnames: ['host-a', 'host-b', 'host-c'],
  exclusionFilters: [
    { id: 4, pattern: 'C:\\Windows\\System32\\drivers\\etc\\very\\long\\folder\\hosts.txt', filter_type: 'path', created_at: '' },
    { id: 9, pattern: 'svchost.exe', filter_type: 'entity', created_at: '' },
  ],
  searchInputRef: createRef<HTMLInputElement>(),
  onSearch: () => {},
  onRefresh: () => {},
  onRetryFacetCounts: () => {},
  refreshing: false,
  onRemoveExclusionFilter: () => {},
};

// What each change of the filters changed.
let changes: Array<Partial<Filters>>;

beforeEach(() => {
  window.localStorage.clear();
  changes = [];
  renders.page = 0;
  renders.sections = 0;
});

// Holds the filters as App does, and counts its own renders: they stand for
// the renders of the rest of the page.
function Panel({ initial, props }: { initial: Filters; props: PanelProps }) {
  const [filters, setFilters] = useState(initial);
  renders.page += 1;
  const change = (next: Filters) => {
    changes.push(Object.fromEntries(Object.entries(next).filter(
      ([key, value]) => JSON.stringify(value) !== JSON.stringify(filters[key as keyof Filters]),
    )));
    setFilters(next);
  };
  // App applies a search text at once, keeping the other filters.
  const searchProps = { onSearchChange: (search: string) => change({ ...filters, search }) };
  return (
    <FiltersPanel
      {...props}
      {...searchProps}
      filters={filters}
      onFiltersChange={change}
    />
  );
}

function renderPanel(overrides: Partial<PanelProps> = {}, initial: Partial<Filters> = {}) {
  render(
    <MantineProvider theme={theme} env="test">
      <Panel initial={{ ...DEFAULT_FILTERS, ...initial }} props={{ ...PROPS, ...overrides }} />
    </MantineProvider>,
  );
}

const SECTION_TITLES = ['Object Types', 'Timeline meaning', 'Time Kind', 'Source scan status', 'Hosts', 'Tags', 'Exclusions'];

// The collapsible section headers: title, selection badge and whether open.
function sectionHeaders() {
  return screen.getAllByRole('button')
    .filter((button) => button.hasAttribute('aria-expanded'))
    .map((button) => [
      [...button.querySelectorAll('p')].map((text) => text.textContent).join(''),
      button.querySelector('.mantine-Badge-root')?.textContent ?? null,
      button.getAttribute('aria-expanded'),
    ]);
}

function sectionHeader(title: string) {
  const header = screen.getAllByRole('button')
    .find((button) => button.hasAttribute('aria-expanded') && button.querySelector('p')?.textContent === title);
  if (!header) throw new Error(`no section ${title}`);
  return header;
}

// Opens a section and returns its box.
function openSection(title: string) {
  const header = sectionHeader(title);
  if (header.getAttribute('aria-expanded') !== 'true') fireEvent.click(header);
  expect(header.getAttribute('aria-expanded')).toBe('true');
  return header.parentElement!;
}

// The checkboxes in a box: their texts, then [x] when checked and
// (disabled) when disabled.
function entries(box: HTMLElement) {
  return [...box.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')].map((input) => {
    const label = input.closest('.mantine-Checkbox-root')!.querySelector('label')!;
    const texts = [...label.querySelectorAll('p')].map((text) => text.textContent);
    return [texts.join(' '), input.checked ? ' [x]' : '', input.disabled ? ' (disabled)' : ''].join('');
  });
}

function checkbox(box: HTMLElement, text: string) {
  const input = [...box.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')].find((candidate) => (
    candidate.closest('.mantine-Checkbox-root')!.querySelector('label p')?.textContent === text
  ));
  if (!input) throw new Error(`no checkbox ${text}`);
  return input;
}

// The row of a value in its list: the mouse enters it over the box, the label
// or the count.
function row(box: HTMLElement, text: string) {
  return checkbox(box, text).closest<HTMLElement>('.mantine-Stack-root > *')!;
}

// The checkbox colour Mantine sets from the color prop.
const checkboxColor = (input: HTMLInputElement) => (
  input.closest<HTMLElement>('.mantine-Checkbox-root')!.style.getPropertyValue('--checkbox-color')
);

function segment(box: HTMLElement, label: string) {
  return within(box).getByRole('radio', { name: label });
}

// A loaded runner takes longer than Vitest's 5 s default for these renders.
describe('FiltersPanel facet sections', { timeout: 15_000 }, () => {
  it('shows each section with its badge, open or closed', () => {
    renderPanel({}, {
      selectedTypes: ['file', 'process'],
      selectedRecordKinds: ['assessment'],
      selectedTimeBases: ['artifact'],
      detectionBearing: true,
      selectedTimeKinds: ['CREATED'],
      selectedScanStates: ['receiving'],
      selectedHostnames: ['host-a'],
      selectedTags: ['dropper'],
    });
    expect(sectionHeaders()).toEqual([
      ['Object Types', '2', 'false'],
      ['Timeline meaning', '3', 'false'],
      ['Time Kind', '1', 'false'],
      ['Source scan status', '1', 'true'],
      ['Hosts', '1', 'true'],
      ['Tags', '1', 'true'],
      ['Exclusions', '2', 'false'],
    ]);
  });

  it('shows no badge without a selection and hides the sections without values', () => {
    renderPanel();
    expect(sectionHeaders()).toEqual(SECTION_TITLES.map((title) => [
      title,
      title === 'Exclusions' ? '2' : null,
      String(title === 'Source scan status' || title === 'Hosts' || title === 'Tags'),
    ]));
    cleanup();

    renderPanel({
      objectTypeCounts: {},
      timeKindCounts: {},
      timeBasisCounts: { none: 3 },
      recordKindCounts: { '(empty)': 4 },
      assessmentRoleAvailable: false,
      tagCounts: {},
      hostnames: ['host-a', '(unknown)'],
      hostnameCounts: {},
      scanStateCounts: { bogus: 1 },
      exclusionFilters: [],
    });
    expect(sectionHeaders()).toEqual([['Object Types', null, 'false']]);
    expect(screen.queryByText('Tags')).toBeNull();
  });

  it('opens and closes a section from its header', () => {
    renderPanel();
    const header = sectionHeader('Hosts');
    fireEvent.click(header);
    expect(header.getAttribute('aria-expanded')).toBe('false');
    fireEvent.click(header);
    expect(header.getAttribute('aria-expanded')).toBe('true');
  });

  it('lists the object types by count, and sends their selection, mode and clearing', () => {
    renderPanel({}, { selectedTypes: ['gone'] });
    const box = openSection('Object Types');
    expect(entries(box)).toEqual(['file 1,234', 'process 56', 'gone 0 [x]', 'registry 0']);
    expect(within(box).getByText('Filter')).toBeTruthy();

    fireEvent.click(checkbox(box, 'process'));
    fireEvent.click(checkbox(box, 'gone'));
    fireEvent.click(segment(box, 'Exclude'));
    fireEvent.click(within(box).getByRole('button', { name: 'Clear' }));
    expect(changes).toEqual([
      { selectedTypes: ['gone', 'process'] },
      { selectedTypes: ['process'] },
      { objectTypeMode: 'exclude' },
      { selectedTypes: [] },
    ]);
    expect(within(box).queryByRole('button', { name: 'Clear' })).toBeNull();
  });

  it('shows a loader until the object type counts arrive', () => {
    renderPanel({ objectTypeCounts: {}, objectTypeCountsLoading: true });
    const box = openSection('Object Types');
    expect(within(box).getByLabelText('Loading object type counts')).toBeTruthy();
    expect(entries(box)).toEqual([]);
  });

  it('lists the time kinds by label and sends their selection, mode and clearing', () => {
    renderPanel();
    const box = openSection('Time Kind');
    expect(entries(box)).toEqual(['Modified 10', 'Created 3']);

    fireEvent.click(checkbox(box, 'Created'));
    fireEvent.click(segment(box, 'Exclude'));
    fireEvent.click(segment(box, 'Include'));
    fireEvent.click(within(box).getByRole('button', { name: 'Clear' }));
    expect(changes).toEqual([
      { selectedTimeKinds: ['CREATED'] },
      { timeKindMode: 'exclude' },
      { timeKindMode: 'include' },
      { selectedTimeKinds: [] },
    ]);
  });

  it('lists the spellings of a time kind as one entry with their combined count', () => {
    renderPanel({
      timeKindCounts: { LASTRUN: 202, LAST_RUN: 108, IMAGE_ACCESSED: 250, EVENT_TIME_NATIVE: 4, UNTIMED: 9 },
    });
    const box = openSection('Time Kind');
    expect(entries(box)).toEqual([
      'Last run 310',
      'Image accessed 250',
      'Untimed 9',
      'Event time (native) 4',
    ]);
    expect(within(box).getByText(/^Untimed rows have no usable timestamp/)).toBeTruthy();

    fireEvent.click(checkbox(box, 'Last run'));
    expect(entries(box)[0]).toBe('Last run 310 [x]');
    fireEvent.click(checkbox(box, 'Last run'));
    expect(changes).toEqual([
      { selectedTimeKinds: ['LAST_RUN'] },
      { selectedTimeKinds: [] },
    ]);
  });

  it('shows a time kind selected under another spelling as its entry', () => {
    renderPanel({ timeKindCounts: { LASTRUN: 2, MODIFIED: 1 } }, { selectedTimeKinds: ['LASTRUN'] });
    const box = openSection('Time Kind');
    expect(entries(box)).toEqual(['Last run 2 [x]', 'Modified 1']);
    expect(sectionHeader('Time Kind').querySelector('.mantine-Badge-root')?.textContent).toBe('1');

    fireEvent.click(checkbox(box, 'Last run'));
    expect(changes).toEqual([{ selectedTimeKinds: [] }]);
  });

  it('names the stored time kinds of an entry in its tooltip', async () => {
    renderPanel({ timeKindCounts: { LASTRUN: 2, LAST_RUN: 3, IMAGE_ACCESSED: 4 } });
    const box = openSection('Time Kind');

    fireEvent.mouseEnter(row(box, 'Image accessed'));
    expect((await screen.findByRole('tooltip')).textContent).toBe('Stored as IMAGE_ACCESSED');
    fireEvent.mouseLeave(row(box, 'Image accessed'));
    await waitFor(() => expect(screen.queryByRole('tooltip')).toBeNull());

    fireEvent.mouseEnter(row(box, 'Last run'));
    expect((await screen.findByRole('tooltip')).textContent).toBe('Stored as LAST_RUN or LASTRUN');
  });

  it('lists the record roles and time bases by label and sends their selection', () => {
    renderPanel();
    const box = openSection('Timeline meaning');
    expect(entries(box)).toEqual([
      'Assessment evidence 9',
      'Scan activity 2',
      'other_role 1',
      'Detection-bearing only Assessments with THOR detection reasons',
      'custom 7',
      'Occurred activity 7',
      'Artifact timestamp 2',
      'No timeline time 1',
    ]);
    expect(within(box).getByText('Record role')).toBeTruthy();
    expect(within(box).getByText('Timestamp basis')).toBeTruthy();

    fireEvent.click(checkbox(box, 'Scan activity'));
    fireEvent.click(checkbox(box, 'Artifact timestamp'));
    fireEvent.click(segment(box, 'Exclude'));
    fireEvent.click(within(box).getByRole('button', { name: 'Clear' }));
    expect(changes).toEqual([
      { selectedRecordKinds: ['message'] },
      { selectedTimeBases: ['artifact'] },
      { timeBasisMode: 'exclude' },
      { selectedRecordKinds: [], selectedTimeBases: [] },
    ]);
  });

  it('narrows the record roles to assessments while detection-bearing is on', () => {
    renderPanel({}, { selectedRecordKinds: ['message'] });
    const box = openSection('Timeline meaning');

    fireEvent.click(checkbox(box, 'Detection-bearing only'));
    expect(entries(box).slice(0, 4)).toEqual([
      'Assessment evidence 9 [x] (disabled)',
      'Scan activity 2 (disabled)',
      'other_role 1 (disabled)',
      'Detection-bearing only Assessments with THOR detection reasons [x]',
    ]);
    fireEvent.click(checkbox(box, 'Detection-bearing only'));
    fireEvent.click(checkbox(box, 'Scan activity'));
    fireEvent.click(checkbox(box, 'Detection-bearing only'));
    fireEvent.click(within(box).getByRole('button', { name: 'Clear' }));
    expect(changes).toEqual([
      { selectedRecordKinds: ['assessment'], detectionBearing: true },
      { detectionBearing: false },
      { selectedRecordKinds: ['assessment', 'message'] },
      { selectedRecordKinds: ['assessment'], detectionBearing: true },
      { selectedRecordKinds: [], detectionBearing: false },
    ]);
  });

  it('offers detection-bearing only when the case has the assessment role', () => {
    renderPanel({ assessmentRoleAvailable: false });
    expect(entries(openSection('Timeline meaning'))).toEqual([
      'Assessment evidence 9',
      'Scan activity 2',
      'other_role 1',
      'custom 7',
      'Occurred activity 7',
      'Artifact timestamp 2',
      'No timeline time 1',
    ]);
  });

  it('describes a labelled value in a tooltip', async () => {
    renderPanel();
    const meaning = openSection('Timeline meaning');
    fireEvent.mouseEnter(row(meaning, 'Scan activity'));
    expect((await screen.findByRole('tooltip')).textContent)
      .toBe('A message about the scan itself, not an incident-timeline event.');
    fireEvent.mouseLeave(row(meaning, 'Scan activity'));

    fireEvent.mouseEnter(row(meaning, 'custom'));
    expect((await screen.findByRole('tooltip')).textContent).toBe('custom');
  });

  it('lists the known source scan states and sends their selection and clearing', () => {
    renderPanel();
    const box = openSection('Source scan status');
    expect(entries(box)).toEqual(['Complete 7', 'Partial 2', 'Receiving 2']);
    expect(['Complete', 'Partial', 'Receiving'].map((state) => checkboxColor(checkbox(box, state)))).toEqual([
      'var(--mantine-color-forensicBlue-filled)',
      'var(--mantine-color-orange-filled)',
      'var(--mantine-color-cyan-filled)',
    ]);

    fireEvent.click(checkbox(box, 'Receiving'));
    fireEvent.click(checkbox(box, 'Complete'));
    fireEvent.click(checkbox(box, 'Receiving'));
    fireEvent.click(within(box).getByRole('button', { name: 'Clear' }));
    expect(changes).toEqual([
      { selectedScanStates: ['receiving'] },
      { selectedScanStates: ['receiving', 'complete'] },
      { selectedScanStates: ['complete'] },
      { selectedScanStates: [] },
    ]);
  });

  it('lists the counted hosts with their colours and sends their selection and clearing', () => {
    renderPanel();
    const box = openSection('Hosts');
    expect(entries(box)).toEqual(['host-b 1,200', 'host-a 5', 'host-c 0']);
    expect([...box.querySelectorAll<HTMLElement>('[aria-hidden="true"][style]')]
      .map((swatch) => swatch.style.background)).toHaveLength(3);

    fireEvent.click(checkbox(box, 'host-c'));
    fireEvent.click(within(box).getByRole('button', { name: 'Clear' }));
    expect(changes).toEqual([{ selectedHostnames: ['host-c'] }, { selectedHostnames: [] }]);
  });

  it('lists the tags in their order with raw counts and sends their selection, logic and clearing', () => {
    renderPanel();
    const tags = openSection('Tags');
    expect(entries(tags)).toEqual(['triage 2', 'dropper 1234']);

    fireEvent.click(checkbox(tags, 'dropper'));
    fireEvent.click(segment(tags, 'AND'));
    fireEvent.click(checkbox(tags, 'dropper'));
    fireEvent.click(checkbox(tags, 'triage'));
    fireEvent.click(within(tags).getByRole('button', { name: 'Clear' }));
    expect(changes).toEqual([
      { selectedTags: ['dropper'] },
      { tagLogic: 'and' },
      { selectedTags: [] },
      { selectedTags: ['triage'] },
      { selectedTags: [] },
    ]);
  });

  it('sends the annotation filters by origin', () => {
    renderPanel();
    const showOnly = screen.getByText('Show Only').parentElement!;
    expect([...showOnly.querySelectorAll('input')].map((input) => input.getAttribute('aria-label'))).toEqual([
      'Bookmarked (Human)', 'Tagged (Human)', 'Commented (Human)',
      'Bookmarked (AI)', 'Tagged (AI)', 'Commented (AI)',
    ]);

    fireEvent.click(screen.getByLabelText('Tagged (AI)'));
    fireEvent.click(screen.getByLabelText('Tagged (Human)'));
    fireEvent.click(screen.getByLabelText('Commented (Human)'));
    fireEvent.click(screen.getByLabelText('Tagged (AI)'));
    expect(changes).toEqual([
      { taggedBy: ['agent'] },
      { taggedBy: ['agent', 'human'] },
      { commentedBy: ['human'] },
      { taggedBy: ['human'] },
    ]);
  });

  it('lists the exclusions and removes one', () => {
    const onRemoveExclusionFilter = vi.fn();
    renderPanel({ onRemoveExclusionFilter });
    const box = openSection('Exclusions');
    expect([...box.querySelectorAll('[title]')].map((pattern) => [pattern.getAttribute('title'), pattern.textContent])).toEqual([
      ['C:\\Windows\\System32\\drivers\\etc\\very\\long\\folder\\hosts.txt', 'C:\\Windows\\Syste...folder\\hosts.txt'],
      ['svchost.exe', 'svchost.exe'],
    ]);

    fireEvent.click(within(box).getByRole('button', { name: 'Remove exclusion svchost.exe' }));
    expect(onRemoveExclusionFilter).toHaveBeenCalledWith(9);
  });

  // An exclusion hides evidence from every view, so the panel says who saved
  // each one, and an agent's stands apart from the analyst's.
  it('says who saved each exclusion and marks the agents\'', () => {
    renderPanel({
      exclusionFilters: [
        {
          id: 3, pattern: 'winlogon.exe {F4819BED', filter_type: 'entity', created_at: '2026-11-14T10:02:11Z',
          origin: 'agent', client: 'claude-code', run_id: '3f2a9c1b-77aa-4e00-9d1c-0123456789ab', scenario_id: 'triage',
        } as ExclusionFilter,
        { id: 2, pattern: 'svchost.exe', filter_type: 'entity', created_at: '2026-11-13T08:00:00Z', origin: 'agent' } as ExclusionFilter,
        {
          id: 1, pattern: 'C:\\Temp', filter_type: 'path', created_at: '2026-11-12T07:30:00Z', origin: 'analyst', client: 'web',
        } as ExclusionFilter,
        { id: 0, pattern: 'noise', filter_type: 'entity', created_at: '2026-01-01T00:00:00Z', origin: 'unknown' } as ExclusionFilter,
      ],
    });
    const box = openSection('Exclusions');
    const rows = within(box).getAllByRole('listitem');
    expect(rows.map((row) => within(row).getByText(/^(Added by|Origin not recorded)/).textContent)).toEqual([
      'Added by agent · claude-code · run 3f2a9c1b · 2026-11-14 10:02:11 UTC',
      'Added by agent · client not named · 2026-11-13 08:00:00 UTC',
      'Added by analyst · web · 2026-11-12 07:30:00 UTC',
      'Origin not recorded · 2026-01-01 00:00:00 UTC',
    ]);
    expect(rows.map((row) => within(row).queryByRole('img', { name: 'Saved by an agent' }) !== null))
      .toEqual([true, true, false, false]);
  });
});

// The tags of the Windows test case that agents spelled several ways, and
// tags of each origin.
const MANY_TAGS = {
  benign: 3,
  'cobalt-strike': 140,
  cobaltstrike: 10,
  'cobaltstrike-indicator': 1,
  'compromised-host': 9,
  'host-compromised': 8,
  reviewed: 2,
};
const ORIGINS = {
  benign: 'human',
  'cobalt-strike': 'both',
  cobaltstrike: 'agent',
  'cobaltstrike-indicator': 'agent',
  'compromised-host': 'agent',
  'host-compromised': 'agent',
  reviewed: 'human',
} as const;

describe('FiltersPanel tags', { timeout: 15_000 }, () => {
  const tagSearch = () => screen.getByLabelText<HTMLInputElement>('Search tags');
  const searchTags = (text: string) => fireEvent.change(tagSearch(), { target: { value: text } });
  // The tag names listed, without their counts.
  const listedTags = () => entries(openSection('Tags')).map((entry) => entry.split(' ')[0]);

  it('collapses the Tags section and keeps the choice for this viewer', () => {
    renderPanel();
    expect(sectionHeader('Tags').getAttribute('aria-expanded')).toBe('true');
    fireEvent.click(sectionHeader('Tags'));
    expect(sectionHeader('Tags').getAttribute('aria-expanded')).toBe('false');
    expect(window.localStorage.getItem('thor-lens:filters-tags-expanded:v1')).toBe('false');
    cleanup();

    renderPanel();
    expect(sectionHeader('Tags').getAttribute('aria-expanded')).toBe('false');
    fireEvent.click(sectionHeader('Tags'));
    expect(window.localStorage.getItem('thor-lens:filters-tags-expanded:v1')).toBe('true');
  });

  it('narrows the list as the tag search is typed, ignoring case and separators', () => {
    renderPanel({ tagCounts: MANY_TAGS });
    expect(listedTags()).toEqual(Object.keys(MANY_TAGS));

    searchTags('COBALT');
    expect(listedTags()).toEqual(['cobalt-strike', 'cobaltstrike', 'cobaltstrike-indicator']);
    expect(screen.getByText('3 of 7 tags')).toBeTruthy();
    searchTags('cobalt strike');
    expect(listedTags()).toEqual(['cobalt-strike', 'cobaltstrike', 'cobaltstrike-indicator']);
    searchTags('host_compromised');
    expect(listedTags()).toEqual(['host-compromised']);
    searchTags('nothing like it');
    expect(listedTags()).toEqual([]);
    expect(screen.getByText('No tag matches “nothing like it”.')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Clear tag search' }));
    expect(tagSearch().value).toBe('');
    expect(listedTags()).toEqual(Object.keys(MANY_TAGS));
    // Searching the list is not a filter of the evidence.
    expect(changes).toEqual([]);
  });

  it('keeps the selected tags listed while the search hides others', () => {
    renderPanel({ tagCounts: MANY_TAGS }, { selectedTags: ['reviewed', 'gone'] });
    searchTags('cobalt');
    const box = openSection('Tags');
    expect(entries(box)).toEqual([
      'cobalt-strike 140',
      'cobaltstrike 10',
      'cobaltstrike-indicator 1',
      'reviewed 2 [x]',
      'gone 0 [x]',
    ]);
    fireEvent.click(checkbox(box, 'gone'));
    expect(changes).toEqual([{ selectedTags: ['reviewed'] }]);
  });

  it('marks whether a human, AI or both added each tag', () => {
    renderPanel({ tagCounts: MANY_TAGS, tagOrigins: ORIGINS });
    const box = openSection('Tags');
    const origins = [...box.querySelectorAll('input[type="checkbox"]')].map((input) => {
      const label = input.closest('.mantine-Checkbox-root')!.querySelector('label')!;
      return [label.querySelector('p')!.textContent, within(label).getByRole('img').getAttribute('aria-label')];
    });
    expect(origins).toEqual([
      ['benign', 'Tagged by a human'],
      ['cobalt-strike', 'Tagged by a human and by AI'],
      ['cobaltstrike', 'Tagged by AI'],
      ['cobaltstrike-indicator', 'Tagged by AI'],
      ['compromised-host', 'Tagged by AI'],
      ['host-compromised', 'Tagged by AI'],
      ['reviewed', 'Tagged by a human'],
    ]);
  });

  it('lists the tags of one origin only, without changing the filters', () => {
    renderPanel({ tagCounts: MANY_TAGS, tagOrigins: ORIGINS }, { selectedTags: ['compromised-host'] });
    const box = openSection('Tags');
    fireEvent.click(within(box).getByRole('radio', { name: 'Human' }));
    expect(listedTags()).toEqual(['benign', 'cobalt-strike', 'compromised-host', 'reviewed']);
    fireEvent.click(within(box).getByRole('radio', { name: 'AI' }));
    expect(listedTags()).toEqual(['cobalt-strike', 'cobaltstrike', 'cobaltstrike-indicator', 'compromised-host', 'host-compromised']);
    searchTags('host');
    expect(listedTags()).toEqual(['compromised-host', 'host-compromised']);
    fireEvent.click(within(box).getByRole('radio', { name: 'All' }));
    searchTags('');
    expect(listedTags()).toEqual(Object.keys(MANY_TAGS));
    expect(changes).toEqual([]);
  });

  it('offers the origin choice only when the tags have more than one origin', () => {
    const agentOnly = Object.fromEntries(Object.keys(MANY_TAGS).map((tag) => [tag, 'agent'] as const));
    renderPanel({ tagCounts: MANY_TAGS, tagOrigins: agentOnly });
    expect(within(openSection('Tags')).queryByRole('radio', { name: 'Human' })).toBeNull();
    cleanup();

    // One tag that both added is enough: Human lists it alone.
    renderPanel({ tagCounts: MANY_TAGS, tagOrigins: { ...agentOnly, 'cobalt-strike': 'both' } });
    fireEvent.click(within(openSection('Tags')).getByRole('radio', { name: 'Human' }));
    expect(listedTags()).toEqual(['cobalt-strike']);
    cleanup();

    // Without origins, from a server that does not send them, nothing is marked.
    renderPanel({ tagCounts: MANY_TAGS });
    const box = openSection('Tags');
    expect(within(box).queryByRole('radio', { name: 'AI' })).toBeNull();
    expect(within(box).queryAllByRole('img')).toEqual([]);
  });
});

describe('FiltersPanel search box', { timeout: 15_000 }, () => {
  const searchBox = () => screen.getByLabelText<HTMLInputElement>('Search evidence');
  const type = (text: string) => fireEvent.change(searchBox(), { target: { value: text } });

  it('renders neither the page nor the facet sections while typing, and applies the text once after a pause', async () => {
    renderPanel();
    const before = { ...renders };

    type('c');
    type('cm');
    type('cmd');
    expect(searchBox().value).toBe('cmd');
    expect(renders).toEqual(before);
    expect(changes).toEqual([]);

    await waitFor(() => expect(changes).toEqual([{ search: 'cmd' }]));
    expect(renders.page).toBe(before.page + 1);
  });

  it('applies the typed text on Enter at once, and searches again on Enter with nothing typed', () => {
    const onSearch = vi.fn();
    renderPanel({ onSearch });

    type('cmd');
    fireEvent.keyDown(searchBox(), { key: 'Enter' });
    expect(changes).toEqual([{ search: 'cmd' }]);
    expect(onSearch).not.toHaveBeenCalled();

    fireEvent.keyDown(searchBox(), { key: 'Enter' });
    expect(changes).toEqual([{ search: 'cmd' }]);
    expect(onSearch).toHaveBeenCalledTimes(1);
  });

  it('applies the typed text when it loses the focus', () => {
    renderPanel();
    type('cmd');
    expect(changes).toEqual([]);
    fireEvent.blur(searchBox());
    expect(changes).toEqual([{ search: 'cmd' }]);
  });

  it('clears the box and the search at once', () => {
    renderPanel({}, { search: 'cmd' });
    expect(searchBox().value).toBe('cmd');

    fireEvent.click(screen.getByRole('button', { name: 'Clear search' }));
    expect(searchBox().value).toBe('');
    expect(changes).toEqual([{ search: '' }]);
    expect(screen.queryByRole('button', { name: 'Clear search' })).toBeNull();
  });

  // Resets and pivots set the search text from outside the panel.
  it('shows a search text set elsewhere', () => {
    let setFilters: (filters: Filters) => void = () => {};
    function Pivoting() {
      const [filters, set] = useState(DEFAULT_FILTERS);
      setFilters = set;
      const searchProps = { onSearchChange: (search: string) => set({ ...filters, search }) };
      return <FiltersPanel {...PROPS} {...searchProps} filters={filters} onFiltersChange={set} />;
    }
    render(<MantineProvider theme={theme} env="test"><Pivoting /></MantineProvider>);

    act(() => setFilters({ ...DEFAULT_FILTERS, search: 'evil.exe' }));
    expect(searchBox().value).toBe('evil.exe');
    act(() => setFilters(DEFAULT_FILTERS));
    expect(searchBox().value).toBe('');
  });

  it('keeps what is typed while the text it applied comes back', async () => {
    // Applies each search text only when the test lets it.
    const pending: Array<() => void> = [];
    function Delayed() {
      const [filters, set] = useState(DEFAULT_FILTERS);
      const searchProps = {
        onSearchChange: (search: string) => pending.push(() => set((current) => ({ ...current, search }))),
      };
      return (
        <>
          <FiltersPanel {...PROPS} {...searchProps} filters={filters} onFiltersChange={set} />
          <output aria-label="Applied search">{filters.search}</output>
        </>
      );
    }
    render(<MantineProvider theme={theme} env="test"><Delayed /></MantineProvider>);
    const applied = () => screen.getByLabelText('Applied search').textContent;

    type('cmd');
    await waitFor(() => expect(pending).toHaveLength(1));
    type('cmd.exe');
    act(() => pending.shift()!());
    expect(applied()).toBe('cmd');
    expect(searchBox().value).toBe('cmd.exe');

    await waitFor(() => expect(pending).toHaveLength(1));
    act(() => pending.shift()!());
    expect(applied()).toBe('cmd.exe');
    expect(searchBox().value).toBe('cmd.exe');
  });
});

describe('FiltersPanel minimum score', { timeout: 15_000 }, () => {
  // The Min score box: its heading row, slider and shortcuts.
  function minScoreBox() {
    return screen.getByText('Min Score').parentElement!.parentElement!;
  }
  function shortcuts() {
    return within(minScoreBox()).getAllByRole('button').map((button) => [
      button.textContent,
      button.getAttribute('aria-label'),
      button.getAttribute('aria-pressed'),
    ]);
  }

  it('offers one shortcut at the start of each score band, named by the band', () => {
    renderPanel({}, { minScore: 40 });
    expect(shortcuts()).toEqual([
      ['0+', 'Minimum score 0+: everything', 'false'],
      ['21+', 'Minimum score 21+: Info and above', 'false'],
      ['40+', 'Minimum score 40+: Notice and above', 'true'],
      ['60+', 'Minimum score 60+: Warning and above', 'false'],
      ['81+', 'Minimum score 81+: Alert', 'false'],
    ]);
    // Each shortcut is a band start, and every band has one.
    const values = shortcuts().map(([text]) => Number.parseInt(text!, 10));
    for (const value of values.slice(1)) expect(getThorScoreBand(value)).not.toBe(getThorScoreBand(value - 1));
    expect(values.map(getThorScoreBand)).toEqual(['unscored', 'info', 'notice', 'warning', 'alert']);
    expect(within(minScoreBox()).getByText('40+ (Notice)')).toBeTruthy();

    fireEvent.click(within(minScoreBox()).getByRole('button', { name: /Alert/ }));
    expect(changes).toEqual([{ minScore: 81 }]);
  });

  it('keeps a minimum score between two shortcuts', () => {
    renderPanel({}, { minScore: 55 });
    expect(shortcuts().map(([, , pressed]) => pressed)).toEqual(['false', 'false', 'false', 'false', 'false']);
    expect(screen.getByRole('slider').getAttribute('aria-valuenow')).toBe('55');
    expect(within(minScoreBox()).getByText('55+')).toBeTruthy();
  });

  it('steps the slider one score at a time, so it reaches every band start', () => {
    renderPanel({}, { minScore: 80 });
    fireEvent.keyDown(screen.getByRole('slider'), { key: 'ArrowRight' });
    expect(changes).toEqual([{ minScore: 81 }]);
  });

  it('colours the selected shortcut and the slider by the band of the minimum', () => {
    renderPanel({}, { minScore: 60 });
    const pressed = within(minScoreBox()).getByRole('button', { pressed: true });
    expect(pressed.style.getPropertyValue('--button-bg')).toBe(scoreBandColor('warning', 'css'));
    expect(minScoreBox().querySelector<HTMLElement>('.mantine-Slider-root')!.style.getPropertyValue('--slider-color'))
      .toBe(scoreBandColor('warning', 'css'));
  });
});
