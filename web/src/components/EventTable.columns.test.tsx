// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest';
import type { EventSummary } from '../api/types';
import { DEFAULT_FILTERS } from '../hooks/useAppState';
import { getComparisonHostnameColor, theme } from '../theme';
import { scoreBandColor } from '../utils/thorScore';
import { EventTable } from './EventTable';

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
  Element.prototype.scrollIntoView = () => {};
});

const ALL_COLUMN_IDS = [
  'score', 'level', 'time', 'observed_at', 'hostname', 'type', 'time_kind',
  'time_basis', 'record_kind', 'module', 'title', 'entity', 'source', 'tags',
];

beforeEach(() => {
  window.localStorage.clear();
  // Every column shown, and the recommended columns already applied.
  window.localStorage.setItem('thor-lens:table-columns:v3:case', JSON.stringify(ALL_COLUMN_IDS));
  window.localStorage.setItem(
    'thor-lens:table-recommended-columns:v2:case',
    JSON.stringify(['multi-host', 'semantic-time', 'observation', 'standard-log', 'multi-host-compact']),
  );
});

afterEach(cleanup);

const PLAIN: EventSummary = {
  event_id: 'plain',
  ts: '2024-03-01T12:00:00Z',
  ts_precision: 'second',
  object_type: 'file',
  time_kind: '',
  title: 'Plain event',
  entity: 'C:\\Temp\\plain.exe',
  score: 0,
};

const RICH: EventSummary = {
  event_id: 'rich',
  ts: '2024-03-01T12:30:15Z',
  ts_precision: 'second',
  object_type: 'process',
  time_kind: 'CREATED',
  time_basis: 'none',
  record_kind: 'message',
  observed_at: '2024-03-02T08:00:00Z',
  hostname: 'host-b',
  level: 'Alert',
  module: 'ProcessCheck',
  title: 'Rich event',
  entity: 'C:\\Windows\\rich.exe',
  score: 72.6,
  bookmarked: true,
  comment_count: 3,
  scan_state: 'receiving',
  source_file: 'C:\\logs\\scan.jsonl',
  source_line: 12,
  tags: ['dropper', 'persistence', 'lateral'],
};

const ASSESSED: EventSummary = {
  event_id: 'assessed',
  ts: '2024-03-01T13:00:00Z',
  ts_precision: 'second',
  object_type: 'registry',
  time_kind: 'MODIFIED',
  time_basis: 'occurrence',
  record_kind: 'assessment',
  hostname: 'host-a',
  level: 'Notice',
  title: 'Assessed event',
  entity: 'HKLM\\Software\\Run',
  score: 45,
  comment_count: 0,
  scan_state: 'complete',
  source_file: '/var/log/thor.json',
  tags: ['triage'],
};

function renderTable(events: EventSummary[], hostnames?: string[]) {
  const noop = () => {};
  render(
    <MantineProvider theme={theme} env="test">
      <EventTable
        events={events}
        selectedEventId={null}
        loading={false}
        loadingMore={false}
        hasMore={false}
        filters={DEFAULT_FILTERS}
        sortMode="time-desc"
        exclusionFilters={[]}
        onSelectEvent={noop}
        onLoadMore={noop}
        onSortModeChange={noop}
        caseStorageKey="case"
        multiHost={false}
        comparedHostnames={['host-a', 'host-b']}
        hostnames={hostnames}
        hostnameAvailable
        semanticTimeAvailable
        recordRoleSemanticsAvailable
        observationTimeAvailable
        observationFocused={false}
        standardLog
      />
    </MantineProvider>,
  );
}

// What a cell shows: its texts, its tooltips, the colours and fonts it sets
// and its icons. Empty parts are left out.
function cellView(cell: HTMLElement) {
  const styled = [cell, ...cell.querySelectorAll<HTMLElement>('[style]')];
  const view = {
    text: [...cell.querySelectorAll('*')]
      .filter((element) => element.children.length === 0 && element.textContent)
      .map((element) => element.textContent),
    titles: [cell, ...cell.querySelectorAll('[title]')].map((element) => element.getAttribute('title')).filter((title) => title !== null),
    backgrounds: styled.map((element) => element.style.backgroundColor || element.style.background).filter(Boolean),
    colors: styled.map((element) => element.style.color).filter(Boolean),
    fonts: styled.map((element) => element.style.fontFamily).filter(Boolean),
    icons: [...cell.querySelectorAll('svg')]
      .map((icon) => [...icon.classList].find((name) => name.startsWith('tabler-icon-'))),
  };
  return Object.fromEntries(Object.entries(view).filter(([, value]) => value.length > 0));
}

// Each body row by column header.
function rowViews() {
  const headers = screen.getAllByRole('columnheader').map((header) => header.textContent);
  return screen.getAllByRole('row').slice(1).map((row) => {
    const cells = [...row.querySelectorAll<HTMLElement>('td')];
    expect(cells).toHaveLength(headers.length);
    return Object.fromEntries(cells.map((cell, index) => [headers[index], cellView(cell)]));
  });
}

const MONO = 'var(--mantine-font-family-monospace)';
const DIMMED = 'var(--mantine-color-dimmed)';

// A host's swatch colour as jsdom reports it.
function hostSwatch(hostname: string): string {
  const hex = getComparisonHostnameColor(hostname, ['host-a', 'host-b']);
  const value = Number.parseInt(hex.slice(1), 16);
  return `rgb(${value >> 16}, ${(value >> 8) & 0xff}, ${value & 0xff})`;
}

// A loaded runner takes longer than Vitest's 5 s default for these renders.
describe('EventTable columns', { timeout: 15_000 }, () => {
  it('shows a pointer on the rows, not on the headers, which do not sort', () => {
    renderTable([PLAIN]);

    expect(screen.getByRole('columnheader', { name: /^Title/ }).style.cursor).toBe('default');
    expect(screen.getByText('Plain event').closest('tr')?.style.cursor).toBe('pointer');
  });

  it('heads every column with its label, description, width and resize handle', () => {
    renderTable([PLAIN]);
    expect(screen.getAllByRole('columnheader').map((header) => {
      const handle = within(header).getByRole('separator');
      return [
        header.textContent,
        header.getAttribute('title'),
        header.style.width || null,
        header.style.paddingInline || null,
        handle.getAttribute('aria-label'),
        handle.getAttribute('aria-valuemin'),
        handle.getAttribute('aria-valuenow'),
      ];
    })).toEqual([
      ['Score', null, '50px', '4px', 'Resize Score column', '40', '50'],
      ['Level', null, '55px', null, 'Resize Level column', '50', '55'],
      [
        'Timeline Time (UTC)',
        'Incident or artifact time used for timeline placement. Observed only means THOR recorded when it assessed the element, but no timeline time is available.',
        '160px', null, 'Resize Timeline Time (UTC) column', '50', '160',
      ],
      [
        'Observed (UTC)',
        'When THOR observed or assessed the element. This scan time does not determine incident timeline placement.',
        '160px', null, 'Resize Observed (UTC) column', '50', '160',
      ],
      ['Host', null, '110px', null, 'Resize Host column', '50', '110'],
      ['Type', null, '95px', null, 'Resize Type column', '50', '95'],
      [
        'Time Kind',
        'The kind of timeline timestamp. UNTIMED means no suitable timeline time; a THOR observation time may still be available.',
        '100px', null, 'Resize Time Kind column', '50', '100',
      ],
      ['Time Basis', null, '90px', null, 'Resize Time Basis column', '50', '90'],
      ['Role', null, '100px', null, 'Resize Role column', '50', '100'],
      ['Module', null, '95px', null, 'Resize Module column', '50', '95'],
      ['Title', null, '220px', null, 'Resize Title column', '50', '220'],
      // The entity column takes the remaining width.
      ['Entity', null, null, null, 'Resize Entity column', '50', '450'],
      ['Source', null, '150px', null, 'Resize Source column', '50', '150'],
      ['Tags', null, '90px', null, 'Resize Tags column', '50', '90'],
    ]);
  });

  it('shows a timestamp with its seconds at the default width, and in full on hover', () => {
    window.localStorage.setItem('thor-lens:table-columns:v3:case', JSON.stringify(['time', 'observed_at', 'title']));
    renderTable([RICH]);

    // 19 characters of 11 px monospace and the cell's padding.
    expect(screen.getByRole('columnheader', { name: /^Timeline Time/ }).style.width).toBe('160px');
    expect(screen.getByRole('columnheader', { name: /^Observed/ }).style.width).toBe('160px');
    const [time, observed] = rowViews().map((row) => [row['Timeline Time (UTC)'], row['Observed (UTC)']])[0];
    expect(time.titles).toEqual(['2024-03-01T12:30:15.000Z']);
    expect(observed.titles).toEqual(['2024-03-02T08:00:00.000Z']);
  });

  it('ends a type or time kind that does not fit in an ellipsis, and names it on hover', () => {
    window.localStorage.setItem('thor-lens:table-columns:v3:case', JSON.stringify(['type', 'time_kind', 'title']));
    const long = { ...RICH, object_type: 'PowerShell module analysis cache module entry', time_kind: 'INVALID_OUT_OF_RANGE' };
    renderTable([long]);

    const [cells] = rowViews();
    expect(cells.Type.titles).toEqual(['PowerShell module analysis cache module entry']);
    expect(cells['Time Kind'].titles).toEqual(['INVALID_OUT_OF_RANGE']);
    const badge = screen.getByText(long.object_type).closest<HTMLElement>('.mantine-Badge-root')!;
    expect(badge.style.maxWidth).toBe('100%');
    const kind = screen.getByText('INVALID_OUT_OF_RANGE');
    expect([kind.style.overflow, kind.style.textOverflow]).toEqual(['hidden', 'ellipsis']);
  });

  it('keeps column widths stored by an earlier version, and widens the old time default', () => {
    window.localStorage.setItem('thor-lens:table-columns:v3:case', JSON.stringify(['time', 'observed_at', 'type', 'time_kind', 'title', 'entity']));
    // An earlier version's widths: the old defaults of the time columns, a
    // resized title, and no type width at all.
    window.localStorage.setItem('thor-lens:table-column-widths:v3:case', JSON.stringify({
      time: 125, observed_at: 140, time_kind: 75, title: 300, entity: 450,
    }));
    renderTable([PLAIN]);

    expect(screen.getAllByRole('columnheader').map((header) => [header.textContent, header.style.width || null])).toEqual([
      ['Timeline Time (UTC)', '160px'],
      ['Observed (UTC)', '140px'],
      ['Type', '95px'],
      ['Time Kind', '100px'],
      ['Title', '300px'],
      ['Entity', null],
    ]);
  });

  it('gives each resize handle a target of at least 24 px each way', () => {
    renderTable([PLAIN]);
    for (const handle of screen.getAllByRole('separator')) {
      expect([handle.style.width, handle.style.minHeight]).toEqual(['24px', '24px']);
    }
  });

  it('describes the time columns in the columns menu, where the keyboard reaches them', () => {
    renderTable([PLAIN]);
    fireEvent.click(screen.getByRole('button', { name: 'Columns' }));
    const item = screen.getAllByRole('menuitem').find((menuItem) => menuItem.textContent?.startsWith('Time Kind'));
    expect(item?.textContent).toContain('UNTIMED means no suitable timeline time');
  });

  it('lists the available columns in the columns menu', () => {
    renderTable([PLAIN]);
    fireEvent.click(screen.getByRole('button', { name: 'Columns' }));
    expect(screen.getAllByRole('menuitem').map((item) => item.querySelector('label')?.textContent)).toEqual([
      'Score', 'Level', 'Timeline Time (UTC)', 'Observed (UTC)', 'Host', 'Type', 'Time Kind',
      'Time Basis', 'Role', 'Module', 'Title', 'Entity', 'Source', 'Tags',
    ]);
  });

  it('renders every cell of a row under its header', () => {
    renderTable([PLAIN, RICH, ASSESSED]);
    const [plain, rich, assessed] = rowViews();

    expect(plain).toEqual({
      Score: { text: ['-'], colors: [DIMMED] },
      Level: { text: ['-'], colors: [DIMMED] },
      'Timeline Time (UTC)': { text: ['2024-03-01 12:00:00'], titles: ['2024-03-01T12:00:00.000Z'], colors: [DIMMED], fonts: [MONO] },
      'Observed (UTC)': { text: ['-'], colors: [DIMMED], fonts: [MONO] },
      Host: { text: ['-'], colors: [DIMMED], fonts: [MONO] },
      Type: { text: ['file'], titles: ['file'], backgrounds: ['rgb(123, 223, 249)'], colors: ['rgb(0, 0, 0)'] },
      'Time Kind': { text: ['-'], colors: [DIMMED] },
      'Time Basis': { text: ['-'] },
      Role: { text: ['-'], colors: [DIMMED] },
      Module: { text: ['-'], colors: [DIMMED] },
      Title: { text: ['Plain event'] },
      Entity: { text: ['C:\\Temp\\plain.exe'], titles: ['C:\\Temp\\plain.exe'], colors: [DIMMED] },
      Source: { text: ['-'], titles: ['-'], colors: [DIMMED], fonts: [MONO] },
      Tags: {},
    });

    expect(rich).toEqual({
      Score: { text: ['73'], backgrounds: [scoreBandColor('warning', 'css')], colors: ['rgb(0, 0, 0)'] },
      Level: { text: ['Alert'], colors: [scoreBandColor('alert', 'css')] },
      'Timeline Time (UTC)': { text: ['2024-03-01 12:30:15'], titles: ['2024-03-01T12:30:15.000Z'], colors: [DIMMED], fonts: [MONO] },
      'Observed (UTC)': { text: ['2024-03-02 08:00:00'], titles: ['2024-03-02T08:00:00.000Z'], colors: [DIMMED], fonts: [MONO] },
      Host: {
        text: ['host-b'],
        titles: ['host-b'],
        backgrounds: [hostSwatch('host-b')],
        colors: [DIMMED],
        fonts: [MONO],
      },
      Type: { text: ['process'], titles: ['process'], backgrounds: ['rgb(131, 206, 145)'], colors: ['rgb(0, 0, 0)'] },
      'Time Kind': { text: ['CREATED'], titles: ['CREATED'], colors: [DIMMED] },
      'Time Basis': { text: ['No timeline time'], titles: ['none'], colors: [DIMMED] },
      Role: { text: ['Scan activity'], colors: [DIMMED] },
      Module: { text: ['ProcessCheck'], titles: ['ProcessCheck'], colors: [DIMMED] },
      Title: {
        text: ['3', 'Live', 'Rich event'],
        colors: ['var(--mantine-color-forensicYellow-4)'],
        icons: ['tabler-icon-star-filled', 'tabler-icon-message-circle'],
      },
      Entity: { text: ['C:\\Windows\\rich.exe'], titles: ['C:\\Windows\\rich.exe'], colors: [DIMMED] },
      Source: { text: ['scan.jsonl:12'], titles: ['scan.jsonl:12'], colors: [DIMMED], fonts: [MONO] },
      Tags: { text: ['dropper', 'persistence', '+1'], colors: [DIMMED] },
    });

    expect(assessed).toEqual({
      Score: { text: ['45'], backgrounds: [scoreBandColor('notice', 'css')], colors: ['rgb(0, 0, 0)'] },
      Level: { text: ['Notice'], colors: [scoreBandColor('notice', 'css')] },
      'Timeline Time (UTC)': { text: ['2024-03-01 13:00:00'], titles: ['2024-03-01T13:00:00.000Z'], colors: [DIMMED], fonts: [MONO] },
      'Observed (UTC)': { text: ['-'], colors: [DIMMED], fonts: [MONO] },
      Host: {
        text: ['host-a'],
        titles: ['host-a'],
        backgrounds: [hostSwatch('host-a')],
        colors: [DIMMED],
        fonts: [MONO],
      },
      Type: { text: ['registry'], titles: ['registry'], backgrounds: ['rgb(104, 167, 227)'], colors: ['rgb(0, 0, 0)'] },
      'Time Kind': { text: ['MODIFIED'], titles: ['MODIFIED'], colors: [DIMMED] },
      'Time Basis': { text: ['Occurred'], titles: ['occurrence'] },
      Role: { text: ['Assessment'], colors: [DIMMED] },
      Module: { text: ['-'], colors: [DIMMED] },
      Title: { text: ['Assessed event'] },
      Entity: { text: ['HKLM\\Software\\Run'], titles: ['HKLM\\Software\\Run'], colors: [DIMMED] },
      Source: { text: ['thor.json'], titles: ['thor.json'], colors: [DIMMED], fonts: [MONO] },
      Tags: { text: ['triage'] },
    });
  });

  it('shows only the visible columns, in table order', () => {
    window.localStorage.setItem('thor-lens:table-columns:v3:case', JSON.stringify(['tags', 'entity', 'score']));
    renderTable([RICH]);
    expect(screen.getAllByRole('columnheader').map((header) => header.textContent)).toEqual(['Score', 'Entity', 'Tags']);
    expect(rowViews()).toEqual([{
      Score: { text: ['73'], backgrounds: [scoreBandColor('warning', 'css')], colors: ['rgb(0, 0, 0)'] },
      Entity: { text: ['C:\\Windows\\rich.exe'], titles: ['C:\\Windows\\rich.exe'], colors: [DIMMED] },
      Tags: { text: ['dropper', 'persistence', '+1'], colors: [DIMMED] },
    }]);
  });

  it('splits a host name after the words it shares with another host, and names it in full on hover', () => {
    window.localStorage.setItem('thor-lens:table-columns:v3:case', JSON.stringify(['hostname']));
    const hosts = ['colossus', 'winsrv-19-col-1', 'winsrv-25-col-1'];
    renderTable(
      hosts.map((hostname, index) => ({ ...PLAIN, event_id: `host-${index}`, hostname })),
      hosts,
    );
    // The shared words give way first, to their ellipsis; the tail stays.
    expect(rowViews().map(({ Host }) => [Host.text, Host.titles])).toEqual([
      [['colossus'], ['colossus']],
      [['winsrv-', '19-col-1'], ['winsrv-19-col-1']],
      [['winsrv-', '25-col-1'], ['winsrv-25-col-1']],
    ]);
    const [head, tail] = screen.getAllByText('winsrv-')[0].parentElement!.children as HTMLCollectionOf<HTMLElement>;
    expect([head.style.flexShrink, head.style.minWidth, head.style.textOverflow]).toEqual(['1000000', '1ch', 'ellipsis']);
    expect([tail.style.flexShrink, tail.style.minWidth, tail.style.textOverflow]).toEqual(['1', '0px', 'ellipsis']);
  });
});
