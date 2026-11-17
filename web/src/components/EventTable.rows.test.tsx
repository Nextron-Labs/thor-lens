// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest';
import type { EventSummary } from '../api/types';
import { DEFAULT_FILTERS } from '../hooks/useAppState';
import { theme } from '../theme';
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

beforeEach(() => {
  window.localStorage.clear();
  // The recommended columns already applied, so only these are shown.
  window.localStorage.setItem(
    'thor-lens:table-columns:v3:case',
    JSON.stringify(['score', 'time', 'observed_at', 'type', 'title', 'entity', 'source', 'tags']),
  );
  window.localStorage.setItem(
    'thor-lens:table-recommended-columns:v2:case',
    JSON.stringify(['multi-host', 'semantic-time', 'observation', 'standard-log', 'multi-host-compact']),
  );
});

afterEach(() => {
  cleanup();
  window.getSelection()?.removeAllRanges();
});

const PLAIN: EventSummary = {
  event_id: 'plain',
  ts: '2024-03-01T12:00:00Z',
  ts_precision: 'second',
  object_type: 'file',
  time_kind: 'MODIFIED',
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
  observed_at: '2024-03-02T08:00:00Z',
  title: 'Rich event',
  entity: 'cmd.exe /c "copy\ta b"\r\nexit',
  score: 72.6,
  bookmarked: true,
  comment_count: 3,
  scan_state: 'receiving',
  source_file: 'C:\\logs\\scan.jsonl',
  source_line: 12,
  tags: ['dropper', 'persistence', 'lateral'],
};

function renderTable(events: EventSummary[], selectedEventId: string | null = null) {
  const noop = () => {};
  render(
    <MantineProvider theme={theme} env="test">
      <EventTable
        events={events}
        selectedEventId={selectedEventId}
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
        comparedHostnames={[]}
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

const bodyRows = () => screen.getAllByRole('row').slice(1);

// A loaded runner takes longer than Vitest's 5 s default for these renders.
describe('EventTable row copy', { timeout: 15_000 }, () => {
  let writes: string[];

  beforeEach(() => {
    writes = [];
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: async (text: string) => { writes.push(text); } },
      configurable: true,
    });
  });

  afterEach(() => {
    delete (navigator as { clipboard?: unknown }).clipboard;
  });

  // The visible cells in column order, without the badges beside the title,
  // with every tag, and on one line as the row shows them.
  it.each([
    ['Ctrl', { ctrlKey: true }],
    ['Command', { metaKey: true }],
  ])('%s+C on a row copies its visible cells, separated by tabs', async (_, modifier) => {
    renderTable([PLAIN, RICH]);
    const row = bodyRows()[1];
    row.focus();

    const notPrevented = fireEvent.keyDown(row, { key: 'c', ...modifier });

    expect((await screen.findByRole('status')).textContent).toBe('Row copied');
    expect({ notPrevented, writes }).toEqual({
      notPrevented: false,
      writes: [[
        '73',
        '2024-03-01 12:30:15',
        '2024-03-02 08:00:00',
        'process',
        'Rich event',
        'cmd.exe /c "copy a b" exit',
        'scan.jsonl:12',
        'dropper, persistence, lateral',
      ].join('\t')],
    });
  });

  it('copies the placeholders a row shows for missing values', async () => {
    renderTable([PLAIN]);

    fireEvent.keyDown(bodyRows()[0], { key: 'c', ctrlKey: true });

    await screen.findByRole('status');
    expect(writes).toEqual([
      ['-', '2024-03-01 12:00:00', '-', 'file', 'Plain event', 'C:\\Temp\\plain.exe', '-', ''].join('\t'),
    ]);
  });

  // The browser copies the selected text itself.
  it('leaves Ctrl+C to the browser while text is selected', async () => {
    renderTable([PLAIN, RICH]);
    const row = bodyRows()[1];
    window.getSelection()!.selectAllChildren(within(row).getByText('Rich event'));

    const notPrevented = fireEvent.keyDown(row, { key: 'c', ctrlKey: true });

    await new Promise((resolve) => setTimeout(resolve, 0));
    expect({ notPrevented, writes, status: screen.queryByRole('status') })
      .toEqual({ notPrevented: true, writes: [], status: null });
  });

  it.each([
    ['Ctrl+Shift+C', { key: 'C', ctrlKey: true, shiftKey: true }],
    ['Ctrl+Alt+C', { key: 'c', ctrlKey: true, altKey: true }],
    ['c', { key: 'c' }],
  ])('leaves %s alone', async (_, init) => {
    renderTable([PLAIN]);

    fireEvent.keyDown(bodyRows()[0], init);

    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(writes).toEqual([]);
  });

  // navigator.clipboard is undefined outside a secure context, so the write
  // throws there.
  it('says so when the row could not be copied', async () => {
    delete (navigator as { clipboard?: unknown }).clipboard;
    renderTable([PLAIN]);

    fireEvent.keyDown(bodyRows()[0], { key: 'c', ctrlKey: true });

    expect((await screen.findByRole('alert')).textContent)
      .toBe('The row could not be copied. Select its text and copy it manually.');
  });
});

// What a cell shows only on hover, its title, a row with keyboard focus
// shows in place: its cells wrap instead of ending in an ellipsis.
describe('EventTable row with keyboard focus', { timeout: 15_000 }, () => {
  const wrapped = (row: HTMLElement) => [...row.querySelectorAll('td')].map((cell) => cell.style.whiteSpace);

  it('shows every value of the row in full', () => {
    renderTable([PLAIN, RICH]);
    const row = bodyRows()[1];
    expect(within(row).queryByText('lateral')).toBeNull();

    act(() => row.focus());

    expect(new Set(wrapped(row))).toEqual(new Set(['normal']));
    // Every tag, not two and +1, and why the event is marked live.
    expect(within(row).getByText('lateral')).toBeTruthy();
    expect(within(row).getByText(/source scan is still receiving data/)).toBeTruthy();
    expect(new Set(wrapped(bodyRows()[0]))).toEqual(new Set(['nowrap']));

    act(() => row.blur());
    expect(new Set(wrapped(row))).toEqual(new Set(['nowrap']));
  });

  it('keeps a clicked row on one line', () => {
    renderTable([PLAIN, RICH]);
    const row = bodyRows()[1];

    fireEvent.mouseDown(row);
    act(() => row.focus());
    fireEvent.click(row);

    expect(new Set(wrapped(row))).toEqual(new Set(['nowrap']));
    expect(within(row).queryByText('lateral')).toBeNull();
  });
});

describe('EventTable for assistive technology', { timeout: 15_000 }, () => {
  it('names the evidence table', () => {
    renderTable([PLAIN, RICH]);

    expect(screen.getByRole('table', { name: 'Evidence' })).toBe(screen.getAllByRole('row')[0].closest('table'));
  });

  // aria-selected belongs to the rows of a grid, and this table is no grid:
  // the arrow keys move between events, not cells. The selected row is the
  // event the details show.
  it('marks the selected row as the current event', () => {
    renderTable([PLAIN, RICH], 'rich');

    expect(bodyRows().map((row) => ({
      current: row.getAttribute('aria-current'),
      selected: row.getAttribute('aria-selected'),
    }))).toEqual([
      { current: null, selected: null },
      { current: 'true', selected: null },
    ]);
  });
});
